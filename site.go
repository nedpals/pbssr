package pbssr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// SiteConfig configures a framework-agnostic net/http Site hosting a built frontend.
type SiteConfig struct {
	// MountPath is the public path prefix for this site's build. Empty and "/" mount at the root.
	// Register the site on this path in your HTTP router. SSR sees the original request URL.
	MountPath string
	// PublicDir is the directory containing the built client/server assets.
	// Used when PublicFS is nil.
	PublicDir string
	// PublicFS optionally supplies an fs.FS (such as embed.FS) instead of reading from disk.
	PublicFS fs.FS
	// Dev enables development mode: reloads bundles/templates from disk on each request
	// (when PublicFS is nil) and disables response caching.
	Dev bool
	// AllowMissingBuild allows NewSite to succeed before the build directory or index.html exists.
	AllowMissingBuild bool
	// Warmup pre-initializes up to Warmup VMs in NewSite when Warmup > 0 and Dev is false.
	Warmup int
	// Renderer overrides bounded defaults for the underlying SSR Renderer.
	// FixedBundle is forced to PublicFS != nil || !Dev, and BuildDir is never set when PublicFS != nil.
	// If Renderer.Handler is non-nil, it takes precedence over SiteConfig.Handler.
	Renderer Config
	// Handler handles in-process same-origin API subrequests issued via fetch() during SSR.
	// Used when Renderer.Handler is nil.
	Handler http.Handler
	// Stream enables incremental streaming via Renderer.ServeFetch, flushing ReadableStream
	// chunks as they arrive. Streaming bypasses ResponseCache, and FallbackOn5xx cannot
	// replace an already-committed stream.
	Stream bool
	// Cache enables production response caching. Ignored when Dev is true or Stream is true.
	Cache *CacheConfig
	// Origin is the default public origin passed in FetchOptions when Options does not set one.
	Origin string
	// Options optionally builds per-request FetchOptions.
	Options func(*http.Request) (FetchOptions, error)
	// IsPage optionally decides whether a non-static request path should be rendered as an SSR page.
	// Defaults to "/" or requests with Accept: text/html or extensionless paths.
	IsPage func(*http.Request) bool
	// AllowMethods restricts which HTTP methods can reach ServePage.
	// Defaults to GET and HEAD.
	AllowMethods []string
	// Fallback handles page render errors (or 5xx/non-HTML responses when FallbackOn5xx is enabled)
	// before headers are committed. When nil, ServeShell(w, 200) is used if available.
	Fallback func(http.ResponseWriter, *http.Request, error)
	// FallbackOn5xx falls back to Fallback/ServeShell when the SSR bundle returns status >= 500
	// or a non-HTML 2xx body. Defaults to true.
	FallbackOn5xx *bool
	// OnError observes page render errors and fallback triggers.
	OnError func(*http.Request, error)
}

// Site hosts a built frontend (static assets + SSR pages + SPA shell fallback) over net/http.
type Site struct {
	cfg           SiteConfig
	renderer      *Renderer
	cache         *ResponseCache
	files         fs.FS
	staticFS      fs.FS
	staticRoot    *os.Root
	closeOnce     sync.Once
	closeErr      error
	template      string
	templateErr   error
	templatePath  string
	shell         string
	shellErr      error
	shellPath     string
	privateBundle string
	allowMethods  []string
	fallbackOn5xx bool
}

// NewSite constructs a Site from a built frontend directory or fs.FS.
func NewSite(cfg SiteConfig) (*Site, error) {
	mount, err := NormalizeMountPath(cfg.MountPath)
	if err != nil {
		return nil, err
	}
	cfg.MountPath = mount
	files := cfg.PublicFS
	if files == nil {
		if cfg.PublicDir == "" {
			if !cfg.AllowMissingBuild {
				return nil, errors.New("pbssr: SiteConfig requires PublicDir or PublicFS")
			}
		} else {
			info, err := os.Stat(cfg.PublicDir)
			if err != nil {
				if !cfg.AllowMissingBuild || !errors.Is(err, fs.ErrNotExist) {
					return nil, fmt.Errorf("pbssr: public directory: %w", err)
				}
			} else if !info.IsDir() {
				return nil, errors.New("pbssr: public path is not a directory")
			} else {
				files = os.DirFS(cfg.PublicDir)
			}
		}
	}

	templatePath := "index.html"
	clientDir := ""
	var manifest *BuildManifest
	if files != nil {
		var err error
		manifest, err = LoadBuildManifest(files)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if manifest != nil {
			templatePath = manifest.Template
			if manifest.ClientDir != "" && manifest.ClientDir != "." {
				clientDir = manifest.ClientDir
			}
		}
	}

	staticFS := files
	var staticRoot *os.Root
	defer func() {
		if staticRoot != nil {
			_ = staticRoot.Close()
		}
	}()
	if files != nil && clientDir != "" {
		var sub fs.FS
		var err error
		if cfg.PublicFS == nil {
			staticRoot, err = openClientRoot(cfg.PublicDir, clientDir, manifest.Entry)
			if err == nil {
				sub = staticRoot.FS()
			}
		} else {
			sub, err = fs.Sub(files, clientDir)
		}
		if err != nil {
			if !cfg.AllowMissingBuild || !errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("pbssr: client directory %q: %w", clientDir, err)
			}
			staticFS = nil
		} else {
			staticFS = sub
		}
	}

	var templateBytes []byte
	var templateErr error
	if files != nil {
		templateBytes, templateErr = fs.ReadFile(files, templatePath)
		if templateErr != nil && !(cfg.AllowMissingBuild && errors.Is(templateErr, fs.ErrNotExist)) {
			return nil, fmt.Errorf("pbssr: template %q: %w", templatePath, templateErr)
		}
	} else {
		templateErr = fs.ErrNotExist
	}

	shellPath := "index.html"
	if clientDir != "" {
		shellPath = path.Join(clientDir, "index.html")
	}
	var shellBytes []byte
	shellErr := fs.ErrNotExist
	if files != nil {
		shellBytes, shellErr = fs.ReadFile(files, shellPath)
		if shellErr != nil && templateErr == nil {
			shellBytes = templateBytes
			shellErr = nil
			shellPath = templatePath
		}
	}

	rcfg := cfg.Renderer
	if rcfg.Handler == nil && cfg.Handler != nil {
		rcfg.Handler = cfg.Handler
	}
	useManifestEntry := rcfg.BundlePath == "" && rcfg.BuildDir == "" && rcfg.BundleFS == nil && len(rcfg.BundleBytes) == 0
	if cfg.PublicFS != nil {
		// Never set BuildDir when PublicFS is provided.
		rcfg.BuildDir = ""
		if useManifestEntry {
			rcfg.BundleFS = files
			if manifest != nil {
				rcfg.BundlePath = manifest.Entry
			} else {
				rcfg.BundlePath = "server/entry-server.cjs"
			}
		}
	} else {
		if rcfg.BuildDir == "" && cfg.PublicDir != "" {
			rcfg.BuildDir = cfg.PublicDir
		}
		if rcfg.BundlePath == "" {
			if manifest != nil && useManifestEntry && cfg.PublicDir != "" {
				rcfg.BundlePath = filepath.Join(cfg.PublicDir, filepath.FromSlash(manifest.Entry))
			} else if rcfg.BuildDir != "" {
				rcfg.BundlePath = filepath.Join(rcfg.BuildDir, "server", "entry-server.cjs")
			}
		}
	}
	if manifest != nil && useManifestEntry && rcfg.GlobalName == "" {
		rcfg.GlobalName = manifest.GlobalName
	}
	rcfg.FixedBundle = cfg.PublicFS != nil || !cfg.Dev
	// BundleFS and BundleBytes are trusted caller inputs; only a disk bundle
	// can overlap the disk-backed public root.
	if staticRoot != nil && rcfg.BundleFS == nil && len(rcfg.BundleBytes) == 0 && rcfg.BundlePath != "" {
		bundle, err := resolveBuildPath(rcfg.BundlePath)
		if err != nil {
			return nil, fmt.Errorf("pbssr: resolve renderer bundle: %w", err)
		}
		bundle, err = filepath.Abs(bundle)
		if err != nil {
			return nil, fmt.Errorf("pbssr: resolve renderer bundle: %w", err)
		}
		if pathWithin(staticRoot.Name(), bundle) {
			return nil, fmt.Errorf("pbssr: renderer bundle overlaps client directory")
		}
	}

	privateBundle := ""
	if cfg.PublicFS != nil && useManifestEntry {
		privateBundle = strings.TrimPrefix(filepath.ToSlash(rcfg.BundlePath), "/")
	} else if cfg.PublicDir != "" && rcfg.BundlePath != "" {
		if rel, err := filepath.Rel(cfg.PublicDir, rcfg.BundlePath); err == nil {
			relSlash := filepath.ToSlash(rel)
			if fs.ValidPath(relSlash) {
				privateBundle = relSlash
			}
		}
	}

	renderer := New(rcfg)
	if cfg.Warmup > 0 && !cfg.Dev {
		warmCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		warmErr := renderer.Warmup(warmCtx, cfg.Warmup)
		cancel()
		if warmErr != nil && !(cfg.AllowMissingBuild && errors.Is(warmErr, ErrBundleNotFound)) {
			_ = renderer.Close()
			return nil, warmErr
		}
	}

	var cache *ResponseCache
	if cfg.Cache != nil && !cfg.Dev {
		cache = NewResponseCache(renderer, *cfg.Cache)
	}

	allowMethods := cfg.AllowMethods
	if len(allowMethods) == 0 {
		allowMethods = []string{http.MethodGet, http.MethodHead}
	}
	fallbackOn5xx := true
	if cfg.FallbackOn5xx != nil {
		fallbackOn5xx = *cfg.FallbackOn5xx
	}

	site := &Site{
		cfg:           cfg,
		renderer:      renderer,
		cache:         cache,
		files:         files,
		staticFS:      staticFS,
		staticRoot:    staticRoot,
		template:      string(templateBytes),
		templateErr:   templateErr,
		templatePath:  templatePath,
		shell:         string(shellBytes),
		shellErr:      shellErr,
		shellPath:     shellPath,
		privateBundle: privateBundle,
		allowMethods:  allowMethods,
		fallbackOn5xx: fallbackOn5xx,
	}
	staticRoot = nil // ownership transferred to Site
	return site, nil
}

// Renderer returns the underlying SSR Renderer.
func (s *Site) Renderer() *Renderer {
	return s.renderer
}

// Cache returns the site's ResponseCache, or nil when caching is disabled or in Dev mode.
func (s *Site) Cache() *ResponseCache {
	return s.cache
}

// StaticFS returns the filesystem exposed for public static assets.
func (s *Site) StaticFS() fs.FS {
	return s.staticFS
}

// Close cancels cached work and closes the underlying Renderer.
func (s *Site) Close() error {
	s.closeOnce.Do(func() {
		if s.cache != nil {
			_ = s.cache.Close()
		}
		s.closeErr = s.renderer.Close()
		if s.staticRoot != nil {
			s.closeErr = errors.Join(s.closeErr, s.staticRoot.Close())
		}
	})
	return s.closeErr
}

// Template returns the HTML template, reloading from disk in Dev mode when PublicFS is nil.
func (s *Site) Template() (string, error) {
	if s.cfg.Dev && s.cfg.PublicFS == nil && s.files != nil {
		data, err := fs.ReadFile(s.files, s.templatePath)
		return string(data), err
	}
	return s.template, s.templateErr
}

// Shell returns index.html, reloading from disk only when Dev && PublicFS == nil.
func (s *Site) Shell() (string, error) {
	if s.cfg.Dev && s.cfg.PublicFS == nil && s.files != nil {
		data, err := fs.ReadFile(s.files, s.shellPath)
		return string(data), err
	}
	return s.shell, s.shellErr
}

// ServeShell writes index.html with Cache-Control: no-store, reloading from disk only when Dev && PublicFS == nil.
func (s *Site) ServeShell(w http.ResponseWriter, status int) error {
	shell, err := s.Shell()
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	setShellCacheControl(w.Header())
	w.WriteHeader(status)
	if status != http.StatusNoContent && status != http.StatusNotModified {
		_, err := io.WriteString(w, shell)
		return err
	}
	return nil
}

func setShellCacheControl(headers http.Header) {
	if headers.Get("Cache-Control") != privateCacheControl {
		headers.Set("Cache-Control", "no-store")
	}
}

func (s *Site) serveShellForRequest(w http.ResponseWriter, req *http.Request, status int) error {
	shell, err := s.Shell()
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	setShellCacheControl(w.Header())
	w.WriteHeader(status)
	if (req == nil || req.Method != http.MethodHead) && status != http.StatusNoContent && status != http.StatusNotModified {
		_, err := io.WriteString(w, shell)
		return err
	}
	return nil
}

// Fetch executes an SSR fetch through the site's cache (if enabled) or renderer directly.
func (s *Site) Fetch(req *http.Request, opts FetchOptions) (*http.Response, error) {
	return s.fetch(req, opts, EvaluateRequestPrivacy(req, opts))
}

func (s *Site) fetch(req *http.Request, opts FetchOptions, decision RequestPrivacyDecision) (*http.Response, error) {
	if s.cache != nil {
		res, _, err := s.cache.fetchWithStatus(req, opts, decision)
		return res, err
	}
	return s.renderer.fetch(req, opts, decision)
}

func (s *Site) isMethodAllowed(method string) bool {
	return slices.Contains(s.allowMethods, method)
}

func isBodyBearingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func isHTMLContentType(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml+xml")
}

func (s *Site) reportError(req *http.Request, err error) {
	if s.cfg.OnError != nil {
		s.cfg.OnError(req, err)
		return
	}
	if !s.cfg.Dev || err == nil {
		return
	}
	reqPath := ""
	if req != nil && req.URL != nil {
		reqPath = req.URL.Path
	}
	if s.renderer != nil && s.renderer.cfg.Logger != nil {
		s.renderer.cfg.Logger("error", "pbssr dev SSR error", "path", reqPath, "error", err)
		return
	}
	slog.Default().Error("pbssr dev SSR error", "path", reqPath, "error", err)
}

func (s *Site) handleError(w http.ResponseWriter, req *http.Request, err error) {
	s.reportError(req, err)
	if s.cfg.Fallback != nil {
		s.cfg.Fallback(w, req, err)
		return
	}
	if s.cfg.Dev {
		w.Header().Set("X-PBSSR-Fallback", "1")
	}
	if shellErr := s.serveShellForRequest(w, req, http.StatusOK); shellErr == nil {
		return
	}
	if s.cfg.Dev {
		w.Header().Del("X-PBSSR-Fallback")
	}
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrBusy), errors.Is(err, ErrClosed), errors.Is(err, ErrBundleNotFound), errors.Is(err, fs.ErrNotExist):
		code = http.StatusServiceUnavailable
	case errors.Is(err, ErrRequestBodyTooLarge):
		code = http.StatusRequestEntityTooLarge
	case errors.Is(err, context.DeadlineExceeded):
		code = http.StatusGatewayTimeout
	case errors.Is(err, ErrResponseBodyTooLarge):
		code = http.StatusBadGateway
	}
	http.Error(w, http.StatusText(code), code)
}

// NormalizeMountPath validates a literal public path for mounting a site.
// It returns an empty string for the root and removes the trailing slash from other mounts.
func NormalizeMountPath(configured string) (string, error) {
	mount := strings.TrimSuffix(configured, "/")
	if mount == "" {
		return "", nil
	}
	publicPath := url.URL{Path: mount}
	if !strings.HasPrefix(mount, "/") || path.Clean(mount) != mount || publicPath.EscapedPath() != mount {
		return "", fmt.Errorf("pbssr: invalid site mount path %q", configured)
	}
	return mount, nil
}

// SitePath returns the cleaned, site-relative path for a request.
// It rejects paths outside the mount, private artifacts, and recursive SSR subrequests.
// It leaves the original request URL intact for SSR and application code.
func (s *Site) SitePath(req *http.Request) (string, bool) {
	if req == nil || req.URL == nil || IsSubrequest(req) {
		return "", false
	}
	requestPath := req.URL.Path
	mount := s.cfg.MountPath
	if mount != "" {
		if requestPath == mount {
			requestPath = "/"
		} else if relative, ok := strings.CutPrefix(requestPath, mount+"/"); ok {
			requestPath = "/" + relative
		} else {
			return "", false
		}
	}
	clean := path.Clean(requestPath)
	if s.IsPrivatePath(clean) {
		return "", false
	}
	return clean, true
}

// IsPrivatePath reports whether a cleaned URL path targets private server/build artifacts or API routes.
func (s *Site) IsPrivatePath(cleanPath string) bool {
	relative := strings.TrimPrefix(cleanPath, "/")
	first, _, _ := strings.Cut(relative, "/")
	return strings.EqualFold(first, "server") || first == "api" || first == "_" || first == ".vite" ||
		(s.privateBundle != "" && (relative == s.privateBundle || relative == s.privateBundle+".map"))
}

// StaticCacheControl returns the Cache-Control header value for a cleaned static asset path, or "".
func (s *Site) StaticCacheControl(cleanPath string) string {
	switch {
	case cleanPath == "/index.html" || cleanPath == "/sw.js" || cleanPath == "/manifest.webmanifest":
		return "no-cache"
	case strings.HasPrefix(cleanPath, "/assets/"):
		return "public, max-age=31536000, immutable"
	default:
		return ""
	}
}

// SiteRoute describes how a site's catch-all handles a request.
type SiteRoute struct {
	Path       string // cleaned, site-relative URL path
	StaticFile string // file relative to StaticFS, or empty for a page
	Status     int    // 200 for an accepted asset or page, otherwise the rejection status
}

// ResolveRequest applies the site's static-file and page routing rules without
// writing a response. A static file takes precedence over the page policy.
func (s *Site) ResolveRequest(req *http.Request) SiteRoute {
	clean, ok := s.SitePath(req)
	if !ok {
		return SiteRoute{Status: http.StatusNotFound}
	}
	route := SiteRoute{Path: clean, Status: http.StatusOK}
	relative := strings.TrimPrefix(clean, "/")
	if s.staticFS != nil && relative != "" && fs.ValidPath(relative) {
		if info, err := fs.Stat(s.staticFS, relative); err == nil && !info.IsDir() {
			if req.Method != http.MethodGet && req.Method != http.MethodHead {
				route.Status = http.StatusMethodNotAllowed
				return route
			}
			route.StaticFile = relative
			return route
		}
	}

	if !s.isMethodAllowed(req.Method) {
		route.Status = http.StatusMethodNotAllowed
		return route
	}
	isPage := clean == "/" || strings.Contains(req.Header.Get("Accept"), "text/html") || !strings.Contains(path.Base(clean), ".")
	if s.cfg.IsPage != nil {
		isPage = s.cfg.IsPage(req)
	}
	if !isPage {
		route.Status = http.StatusNotFound
	}
	return route
}

// PreparePageOptions resolves default Origin, injects the HTML template into Context
// (plus the "site-template" CachePartition when Context is nil), and forwards Content-Type
// only on body-bearing HTTP methods.
func (s *Site) PreparePageOptions(req *http.Request, opts FetchOptions) (FetchOptions, error) {
	if opts.Origin == "" {
		opts.Origin = s.cfg.Origin
	}

	tpl, err := s.Template()
	if err != nil {
		return opts, err
	}

	switch ctx := opts.Context.(type) {
	case nil:
		opts.Context = map[string]any{"template": tpl}
		opts.ContextIsPublic = true
		if s.cache != nil && opts.CachePartition == "" {
			opts.CachePartition = "site-template"
		}
	case map[string]any:
		cloned := make(map[string]any, len(ctx)+1)
		maps.Copy(cloned, ctx)
		if _, exists := cloned["template"]; !exists {
			cloned["template"] = tpl
		}
		opts.Context = cloned
	case map[string]string:
		cloned := make(map[string]any, len(ctx)+1)
		for k, v := range ctx {
			cloned[k] = v
		}
		if _, exists := cloned["template"]; !exists {
			cloned["template"] = tpl
		}
		opts.Context = cloned
	}

	// Forward Content-Type only on body-bearing methods so GET/HEAD cache keys are never polluted.
	if req != nil && isBodyBearingMethod(req.Method) {
		if ct := req.Header.Get("Content-Type"); ct != "" {
			headers := opts.RequestHeaders.Clone()
			if headers == nil {
				headers = make(http.Header, 1)
			}
			if headers.Get("Content-Type") == "" {
				headers.Set("Content-Type", ct)
			}
			opts.RequestHeaders = headers
		}
	}
	return opts, nil
}

// ShouldFallback reports whether an SSR response should trigger the site's error/shell fallback.
func (s *Site) ShouldFallback(res *http.Response) bool {
	if !s.fallbackOn5xx || res == nil {
		return false
	}
	nonHTML := res.StatusCode >= 200 && res.StatusCode < 300 && res.StatusCode != http.StatusNoContent &&
		res.Header.Get("Content-Type") != "" && !isHTMLContentType(res.Header.Get("Content-Type"))
	return res.StatusCode >= 500 || nonHTML
}

// RenderPage serves the current request using the site's page rendering policy.
type RenderPage func(FetchOptions) error

// Handle wraps an explicit net/http page route. The callback can write a response
// directly or call render, which writes the page or fallback through ServePage.
// The HTTP router selects the route and its methods.
func (s *Site) Handle(handle func(w http.ResponseWriter, req *http.Request, render RenderPage)) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if _, ok := s.SitePath(req); !ok {
			http.NotFound(w, req)
			return
		}
		handle(w, req, func(opts FetchOptions) error {
			return s.ServePage(w, req, opts)
		})
	}
}

// RenderPageResponse prepares the page and runs SSR for an HTTP adapter.
// A buffered response is returned to the caller, which must close its body.
// Streaming writes directly to w. committed reports whether the stream started,
// so the caller can choose a fallback only while it can still write a response.
func (s *Site) RenderPageResponse(w http.ResponseWriter, req *http.Request, opts FetchOptions) (res *http.Response, committed bool, err error) {
	if w == nil && s.cfg.Stream {
		return nil, false, errors.New("pbssr: streaming requires a non-nil ResponseWriter")
	}
	var hostHeaders http.Header
	if w != nil {
		hostHeaders = w.Header()
	}
	decision := evaluateRequestPrivacy(req, opts, hostHeaders)
	decision.ApplyResponseHeaders(hostHeaders)
	opts, err = s.PreparePageOptions(req, opts)
	if err != nil {
		return nil, false, err
	}

	if s.cfg.Stream {
		tracked := &responseTracker{ResponseWriter: w}
		err := s.renderer.serveFetch(tracked, req, opts, decision)
		return nil, tracked.committed, err
	}

	res, err = s.fetch(req, opts, decision)
	if err != nil {
		return nil, false, err
	}
	if s.ShouldFallback(res) {
		_ = res.Body.Close()
		return nil, false, fmt.Errorf("pbssr: SSR returned status %d (%s)", res.StatusCode, res.Header.Get("Content-Type"))
	}
	return res, false, nil
}

// ServePage renders an SSR page request, injecting the HTML template into opts.Context,
// forwarding Content-Type on body-bearing methods only, applying Cache/Fallback, and streaming the response.
func (s *Site) ServePage(w http.ResponseWriter, req *http.Request, opts FetchOptions) error {
	res, committed, err := s.RenderPageResponse(w, req, opts)
	if err != nil {
		if committed {
			s.reportError(req, err)
		} else {
			s.handleError(w, req, err)
		}
		return err
	}
	if res == nil {
		return nil
	}
	defer res.Body.Close()

	CopyPageHeaders(w.Header(), res.Header)
	w.WriteHeader(res.StatusCode)
	if req.Method != http.MethodHead && res.StatusCode != http.StatusNoContent && res.StatusCode != http.StatusNotModified {
		if _, copyErr := io.Copy(w, res.Body); copyErr != nil {
			s.reportError(req, copyErr)
			return copyErr
		}
	}
	return nil
}

// ServeHTTP serves static assets and SSR pages while blocking subrequests and private server artifacts.
func (s *Site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	route := s.ResolveRequest(r)
	switch route.Status {
	case http.StatusNotFound:
		http.NotFound(w, r)
		return
	case http.StatusMethodNotAllowed:
		http.Error(w, http.StatusText(route.Status), route.Status)
		return
	}

	if route.StaticFile != "" {
		s.serveStatic(w, r, route)
		return
	}

	opts := FetchOptions{Origin: s.cfg.Origin}
	if s.cfg.Options != nil {
		var err error
		opts, err = s.cfg.Options(r)
		if err != nil {
			evaluateRequestPrivacy(r, opts, w.Header()).ApplyResponseHeaders(w.Header())
			s.handleError(w, r, err)
			return
		}
	}
	_ = s.ServePage(w, r, opts)
}

func (s *Site) serveStatic(w http.ResponseWriter, r *http.Request, route SiteRoute) {
	if cc := s.StaticCacheControl(route.Path); cc != "" {
		w.Header().Set("Cache-Control", cc)
	}
	if route.Path != "/index.html" {
		http.ServeFileFS(w, r, s.staticFS, route.StaticFile)
		return
	}

	if f, err := s.staticFS.Open(route.StaticFile); err == nil {
		defer f.Close()
		if info, err := f.Stat(); err == nil && !info.IsDir() {
			if rs, ok := f.(io.ReadSeeker); ok {
				http.ServeContent(w, r, route.StaticFile, info.ModTime(), rs)
			} else if data, err := io.ReadAll(f); err == nil {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				if r.Method != http.MethodHead {
					_, _ = w.Write(data)
				}
			}
			return
		}
	}
	http.ServeFileFS(w, r, s.staticFS, route.StaticFile)
}
