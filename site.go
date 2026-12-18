package pbssr

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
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
	"unicode/utf8"

	"github.com/nedpals/playground/pbssr/internal/httpcontract"
	"github.com/nedpals/playground/pbssr/runtime"
)

const defaultSiteAcquireTimeout = 2 * time.Second

// SiteConfig configures a framework-agnostic net/http Site hosting a built frontend.
type SiteConfig struct {
	// MountPath is the public path prefix for this site's build. Empty and "/" mount at the root.
	// Register the site on this path in your HTTP router. SSR sees the original request URL.
	MountPath string
	// PublicDir is the directory containing the built client/server assets.
	// Used when PublicFS is nil.
	PublicDir string
	// PublicFS optionally supplies a trusted fs.FS (such as embed.FS) instead of reading from disk.
	PublicFS fs.FS
	// Dev enables development mode: reloads bundles/templates from disk on each request
	// (when PublicFS is nil) and disables response caching.
	Dev bool
	// AllowMissingBuild allows NewSite to succeed before the build directory or index.html exists.
	AllowMissingBuild bool
	// Renderer overrides bounded defaults for the underlying SSR Renderer.
	// When Renderer.Runtime.AcquireTimeout is zero, Site defaults it to 2s so
	// short concurrent bursts queue briefly; set
	// runtime.FailFast (-1) to fail immediately, and other negative values fail
	// validation. Runtime.Bundle retains its own reload policy. When no source is set,
	// Site selects the manifest entry and fixes it for embedded or production
	// builds. The selected Fetch policy uses SiteConfig.Handler if it has no
	// handler of its own.
	Renderer Config
	// Handler handles in-process same-origin API subrequests issued via fetch() during SSR.
	// Used when the selected Fetch policy has no handler.
	Handler http.Handler
	// Stream enables incremental streaming via Renderer.ServeFetch, flushing ReadableStream
	// chunks as they arrive. Streaming bypasses ResponseCache and FallbackOn5xx.
	Stream bool
	// Cache enables production caching. Set Cache.Allow for catch-all routes.
	// ServeCachedPage explicitly opts in after a visibility check. Dev and Stream bypass caching.
	Cache *CacheConfig
	// Origin is the default public origin passed in FetchOptions when Options does not set one.
	Origin string
	// Options optionally builds per-request FetchOptions. Errors bypass page fallback.
	Options func(*http.Request) (FetchOptions, error)
	// IsPage optionally decides whether a non-static request path should be rendered as an SSR page.
	// Defaults to "/" or requests with Accept: text/html or extensionless paths.
	IsPage func(*http.Request) bool
	// AllowMethods restricts which HTTP methods can reach ServePage.
	// Defaults to GET and HEAD.
	AllowMethods []string
	// Fallback handles render errors before commitment. It takes precedence over FallbackToShell.
	// FallbackOn5xx also enables it for eligible buffered responses.
	Fallback func(http.ResponseWriter, *http.Request, error)
	// FallbackToShell allows the built-in 200 shell fallback on GET and HEAD.
	// It handles render errors and, with FallbackOn5xx, eligible buffered responses.
	FallbackToShell bool
	// FallbackOn5xx enables fallback strictly for buffered responses with
	// StatusCode >= 500. Non-HTML 2xx SSR responses pass through. Defaults to false.
	FallbackOn5xx bool
	// OnError observes page render errors and fallback triggers.
	OnError func(*http.Request, error)
	// Observer receives structured decision events across all site domains
	// (isolation, cache, fetch, fallback, and runtime lifecycle) outside locks.
	Observer DecisionObserver
}

// siteLifecycleState is the explicit Site shutdown state machine:
// open admits new work; closing rejects new work and owns resource shutdown;
// closed has completed Close or a successful full Shutdown.
type siteLifecycleState int32

const (
	siteStateOpen siteLifecycleState = iota
	siteStateClosing
	siteStateClosed
)

// Site hosts a built frontend (static assets + SSR pages + SPA shell fallback) over net/http.
type Site struct {
	cfg              SiteConfig
	renderer         *Renderer
	cache            *ResponseCache
	observer         DecisionObserver
	files            fs.FS
	staticFS         fs.FS
	clientDir        string
	staticRoot       *os.Root
	lifecycleMu      sync.RWMutex
	lifecycle        siteLifecycleState
	shutdownOnce     sync.Once
	shutdownInitErr  error
	devRenderers     []*Renderer
	template         string
	templateErr      error
	templatePath     string
	shell            string
	shellErr         error
	shellPath        string
	privateBundle    string
	manifestRequires []string
	allowMethods     []string
	fallbackOn5xx    bool

	shellSubstitutionErr error

	devGens siteGenerationCache
}

// ValidateConfig checks Site fields and composed Renderer configuration.
// Site defaults a zero Renderer.Runtime.AcquireTimeout to 2s; use runtime.FailFast (-1) for
// explicit immediate failure instead of another negative value.
func (cfg SiteConfig) ValidateConfig() error {
	if cfg.Cache != nil {
		if err := cfg.Cache.ValidateConfig(); err != nil {
			return err
		}
	}
	return cfg.Renderer.ValidateConfig()
}

func (cfg SiteConfig) rendererConfig(manifest *BuildManifest) rendererConfig {
	c := cfg.Renderer
	if c.Observer == nil {
		c.Observer = cfg.Observer
	}
	r := c.runtimeConfig()
	if r.AcquireTimeout == 0 {
		r.AcquireTimeout = defaultSiteAcquireTimeout
	}
	if !hasSource(r) {
		entry := "server/ssr/entry-server.cjs"
		if manifest != nil {
			entry = manifest.EffectiveEntry()
			if r.GlobalName == "" {
				r.GlobalName = manifest.EffectiveGlobal()
			}
		}
		if cfg.PublicFS != nil {
			r.Bundle = runtime.BundleFS(cfg.PublicFS, entry)
		} else if cfg.PublicDir != "" {
			r.Bundle = runtime.BundleFile(filepath.Join(cfg.PublicDir, filepath.FromSlash(entry)))
			if cfg.Dev {
				r.Bundle = r.Bundle.WithDevReload()
			}
		}
	}
	effective := c.normalize(r)
	effective.cfgErr = cfg.ValidateConfig()
	if effective.Fetch.Handler == nil {
		effective.Fetch.Handler = cfg.Handler
	}
	return effective
}

// NewSite constructs a Site from a built frontend directory or fs.FS.
// Invalid or contradictory limits fail here before any filesystem or bundle
// work begins.
func NewSite(cfg SiteConfig) (*Site, error) {
	if err := cfg.ValidateConfig(); err != nil {
		return nil, err
	}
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
			if manifest.EffectiveKind() != ManifestKindSSR {
				return nil, fmt.Errorf("pbssr: build manifest %q has kind %q (expected %q)", SSRManifestPath, manifest.EffectiveKind(), ManifestKindSSR)
			}
			templatePath = manifest.EffectiveTemplate()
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
			staticRoot, err = openClientRoot(cfg.PublicDir, clientDir, manifest.EffectiveEntry())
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
	var shellSubstitutionErr error
	if files != nil {
		shellBytes, shellErr = fs.ReadFile(files, shellPath)
		if shellErr != nil && templateErr == nil {
			shellSubstitutionErr = shellErr
			shellBytes = templateBytes
			shellErr = nil
			shellPath = templatePath
		}
	}

	effective := cfg.rendererConfig(manifest)
	diskBundle := effective.Runtime.Bundle.FilePath()
	if staticRoot != nil && diskBundle != "" {
		for _, candidate := range []string{diskBundle, diskBundle + ".map"} {
			resolved, err := resolveBuildPath(candidate)
			if err != nil {
				return nil, fmt.Errorf("pbssr: resolve renderer bundle: %w", err)
			}
			resolved, err = filepath.Abs(resolved)
			if err != nil {
				return nil, fmt.Errorf("pbssr: resolve renderer bundle: %w", err)
			}
			if pathWithin(staticRoot.Name(), resolved) {
				return nil, fmt.Errorf("pbssr: renderer bundle or source map overlaps client directory")
			}
		}
	}

	privateBundle := effective.Runtime.Bundle.FSPath()
	if privateBundle == "" && manifest != nil {
		privateBundle = manifest.EffectiveEntry()
	}
	if clientDir != "" {
		privateBundle = strings.TrimPrefix(privateBundle, clientDir+"/")
	}

	if cfg.PublicFS == nil && files != nil && clientDir == "" {
		if !cfg.AllowMissingBuild || manifest != nil {
			return nil, errors.New("pbssr: disk builds require server/ssr/pbssr-manifest.json with clientDir")
		}
		// A directory that exists before its first build has no manifest yet.
		staticFS = nil
	}

	renderer := newRenderer(effective)
	cfg.Renderer = Config{} // Do not retain shadowed sources or caller-owned byte slices.
	var manifestRequires []string
	if manifest != nil && len(manifest.Requires) > 0 {
		manifestRequires = slices.Clone(manifest.Requires)
		if err := renderer.ValidateCapabilities(manifestRequires); err != nil {
			_ = renderer.Close()
			return nil, err
		}
	}
	if !cfg.Dev {
		warmCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		warmErr := renderer.warmup(warmCtx, 0, true)
		cancel()
		if warmErr != nil && !(cfg.AllowMissingBuild && errors.Is(warmErr, ErrBundleNotFound)) {
			_ = renderer.Close()
			return nil, warmErr
		}
	}

	allowMethods := cfg.AllowMethods
	if len(allowMethods) == 0 {
		allowMethods = []string{http.MethodGet, http.MethodHead}
	}
	fallbackOn5xx := cfg.FallbackOn5xx

	var cache *ResponseCache
	if cfg.Cache != nil && !cfg.Dev {
		cacheCfg := *cfg.Cache
		if cacheCfg.Observer == nil {
			cacheCfg.Observer = renderer.Observer()
		}
		cacheCfg.ArtifactIdentity = computeSiteArtifactIdentity(
			cacheCfg.ArtifactIdentity,
			string(templateBytes),
			string(shellBytes),
			manifestRequires,
			clientDir,
			cfg.MountPath,
			cfg.Origin,
			cfg.FallbackToShell,
			fallbackOn5xx,
			allowMethods,
		)
		cache = NewResponseCache(renderer, cacheCfg)
	}
	observer := cfg.Observer
	if observer == nil {
		observer = renderer.Observer()
	}

	site := &Site{
		cfg:              cfg,
		renderer:         renderer,
		cache:            cache,
		observer:         observer,
		files:            files,
		staticFS:         staticFS,
		clientDir:        clientDir,
		staticRoot:       staticRoot,
		template:         string(templateBytes),
		templateErr:      templateErr,
		templatePath:     templatePath,
		shell:            string(shellBytes),
		shellErr:         shellErr,
		shellPath:        shellPath,
		privateBundle:    privateBundle,
		manifestRequires: manifestRequires,
		allowMethods:     allowMethods,
		fallbackOn5xx:    fallbackOn5xx,

		shellSubstitutionErr: shellSubstitutionErr,
	}
	staticRoot = nil // ownership transferred to Site
	return site, nil
}

func computeSiteArtifactIdentity(
	explicit, template, shell string,
	manifestRequires []string,
	clientDir, mountPath, origin string,
	fallbackToShell, fallbackOn5xx bool,
	allowMethods []string,
) string {
	h := sha256.New()
	writeScopeField(h, "pbssr-site-artifact-v1")
	writeScopeField(h, explicit)
	writeScopeField(h, template)
	writeScopeField(h, shell)
	writeScopeField(h, clientDir)
	writeScopeField(h, mountPath)
	writeScopeField(h, origin)

	var flags [2]byte
	if fallbackToShell {
		flags[0] = 1
	}
	if fallbackOn5xx {
		flags[1] = 1
	}
	h.Write(flags[:])

	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(manifestRequires)))
	h.Write(lenBuf[:])
	for _, req := range manifestRequires {
		writeScopeField(h, req)
	}
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(allowMethods)))
	h.Write(lenBuf[:])
	for _, m := range allowMethods {
		writeScopeField(h, m)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ValidateConfig reports configuration validation errors for the Site and its
// underlying Renderer.
func (s *Site) ValidateConfig() error {
	if s == nil {
		return nil
	}
	if err := s.cfg.ValidateConfig(); err != nil {
		return err
	}
	return s.renderer.ValidateConfig()
}

// Validate checks the configured page assets and SSR entry without making
// a request. AllowMissingBuild defers missing files at construction only.
func (s *Site) Validate(ctx context.Context) error {
	if err := s.ValidateConfig(); err != nil {
		return err
	}
	if err := s.closedError(); err != nil {
		return err
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	var devManifest *BuildManifest
	var template string
	var err error
	if s.cfg.Dev && s.cfg.PublicFS == nil && s.files != nil {
		devManifest, err = s.loadDevManifest()
		if err != nil {
			return err
		}
		if devManifest != nil {
			if err := requireSSRManifest(devManifest); err != nil {
				return err
			}
			data, readErr := fs.ReadFile(s.files, devManifest.EffectiveTemplate())
			template, err = string(data), readErr
		} else {
			data, readErr := fs.ReadFile(s.files, s.templatePath)
			template, err = string(data), readErr
		}
	} else {
		template, err = s.template, s.templateErr
	}
	if err != nil {
		return fmt.Errorf("pbssr: template %q: %w", s.templatePath, err)
	}
	if !utf8.ValidString(template) || strings.TrimSpace(template) == "" {
		return fmt.Errorf("pbssr: template %q must contain non-empty UTF-8 text", s.templatePath)
	}
	if s.clientDir != "" {
		if s.staticFS == nil {
			return fmt.Errorf("pbssr: client directory %q: %w", s.clientDir, fs.ErrNotExist)
		}
		info, err := fs.Stat(s.staticFS, ".")
		if s.staticRoot != nil && errors.Is(err, fs.ErrClosed) {
			return ErrClosed
		}
		if err != nil {
			return fmt.Errorf("pbssr: client directory %q: %w", s.clientDir, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("pbssr: client path %q is not a directory", s.clientDir)
		}
	}
	if s.cfg.FallbackToShell && s.cfg.Fallback == nil {
		// TryServeFallbackShell cannot serve a substituted SSR template.
		if s.shellSubstitutionErr != nil {
			return fmt.Errorf("pbssr: fallback shell %q: %w", path.Join(s.clientDir, "index.html"), s.shellSubstitutionErr)
		}
		shell, err := s.Shell()
		if err != nil {
			return fmt.Errorf("pbssr: fallback shell %q: %w", s.shellPath, err)
		}
		if !utf8.ValidString(shell) || strings.TrimSpace(shell) == "" {
			return fmt.Errorf("pbssr: fallback shell %q must contain non-empty UTF-8 text", s.shellPath)
		}
	}
	requires := s.manifestRequires
	renderer := s.renderer
	if devManifest != nil {
		requires = devManifest.Requires
		if devManifest.Generation != nil {
			gen, genErr := s.acquireDevGeneration(devManifest)
			if genErr != nil {
				return genErr
			}
			defer s.devGens.release(gen)
			renderer = gen.renderer
		}
	}
	if err := renderer.ValidateCapabilities(requires); err != nil {
		return err
	}
	return renderer.Validate(ctx)
}

// Renderer returns the underlying SSR Renderer. The reference is borrowed from
// this Site: ownership is not transferred, and closing or shutting down the
// Site closes the returned Renderer.
func (s *Site) Renderer() *Renderer {
	return s.renderer
}

// Cache returns the site's ResponseCache, or nil when caching is disabled or in
// Dev mode. The reference is borrowed from this Site: ownership is not
// transferred, and closing or shutting down the Site closes the returned cache.
func (s *Site) Cache() *ResponseCache {
	return s.cache
}

// Observer returns the site's configured decision observer, if any.
func (s *Site) Observer() DecisionObserver {
	if s == nil {
		return nil
	}
	return s.observer
}

func (s *Site) emit(ctx context.Context, ev DecisionEvent) {
	if s == nil {
		return
	}
	runtime.EmitDecision(ctx, s.observer, ev)
}

// StaticFS returns the filesystem exposed for public static assets. The
// reference is borrowed from this Site or the host: closing the Site closes
// only a Site-owned disk root opened from PublicDir and never closes
// host-supplied PublicFS.
func (s *Site) StaticFS() fs.FS {
	return s.staticFS
}

func (s *Site) currentLifecycle() siteLifecycleState {
	s.lifecycleMu.RLock()
	state := s.lifecycle
	s.lifecycleMu.RUnlock()
	return state
}

func (s *Site) closedError() error {
	if s.currentLifecycle() != siteStateOpen {
		return ErrClosed
	}
	return nil
}

func (s *Site) markClosed() {
	s.lifecycleMu.Lock()
	if s.lifecycle == siteStateClosing {
		s.lifecycle = siteStateClosed
	}
	s.lifecycleMu.Unlock()
}

// initiateShutdown transitions open -> closing once. It stops new Site work,
// cancels cache background work, closes the underlying renderer(s), and
// closes only the Site-owned static root. Component draining happens in
// Close/Shutdown so a Shutdown context deadline applies without blocking
// initiation.
func (s *Site) initiateShutdown() error {
	s.shutdownOnce.Do(func() {
		s.lifecycleMu.Lock()
		s.lifecycle = siteStateClosing
		s.lifecycleMu.Unlock()

		if s.cache != nil {
			s.cache.beginClose()
		}
		devRenderers := s.devGens.close()

		s.lifecycleMu.Lock()
		s.devRenderers = devRenderers
		s.lifecycleMu.Unlock()

		var errs []error
		if s.renderer != nil {
			if err := s.renderer.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		for _, renderer := range devRenderers {
			if renderer == nil || renderer == s.renderer {
				continue
			}
			if err := renderer.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if s.staticRoot != nil {
			if err := s.staticRoot.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		s.shutdownInitErr = errors.Join(errs...)
	})
	return s.shutdownInitErr
}

func (s *Site) shutdownRenderers() []*Renderer {
	s.lifecycleMu.RLock()
	defer s.lifecycleMu.RUnlock()
	return slices.Clone(s.devRenderers)
}

// Close stops new Site work, cancels cache background work and waits for the
// cache drain, starts draining the underlying Renderer and dev generation
// renderers, and closes only a Site-owned disk static root. Active renders may
// finish asynchronously; use Shutdown(ctx) to wait for them. Close is
// idempotent and safe under concurrent/repeated calls.
func (s *Site) Close() error {
	if s == nil {
		return nil
	}
	initErr := s.initiateShutdown()
	var cacheErr error
	if s.cache != nil {
		cacheErr = s.cache.Close()
	}
	s.markClosed()
	return errors.Join(initErr, cacheErr)
}

// Shutdown stops new Site work, cancels and drains the ResponseCache
// (including background SWR refreshes), drains dev generation renderers, shuts
// down the underlying Renderer respecting ctx's deadline, and closes only a
// Site-owned disk static root (never host-borrowed PublicFS). On deadline
// expiry it requests cancellation of active operations, returns ctx.Err(), and
// leaves cleanup draining; call Shutdown again with a fresh context to wait
// for completion. Shutdown is idempotent and safe under concurrent/repeated
// calls.
func (s *Site) Shutdown(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	initErr := s.initiateShutdown()
	var errs []error
	if initErr != nil {
		errs = append(errs, initErr)
	}
	if s.cache != nil {
		errs = append(errs, s.cache.Shutdown(ctx))
	}
	for _, renderer := range s.shutdownRenderers() {
		if renderer == nil || renderer == s.renderer {
			continue
		}
		errs = append(errs, renderer.Shutdown(ctx))
	}
	if s.renderer != nil {
		errs = append(errs, s.renderer.Shutdown(ctx))
	}
	err := errors.Join(errs...)
	if err == nil {
		s.markClosed()
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
		return ctxErr
	}
	return err
}

// Template returns the HTML template, reloading from disk in Dev mode when PublicFS is nil.
// When the active manifest carries a generation, the immutable generation template is read.
func (s *Site) Template() (string, error) {
	if s.cfg.Dev && s.cfg.PublicFS == nil && s.files != nil {
		manifest, err := s.loadDevManifest()
		if err != nil {
			return "", err
		}
		if manifest != nil {
			if err := requireSSRManifest(manifest); err != nil {
				return "", err
			}
			data, readErr := fs.ReadFile(s.files, manifest.EffectiveTemplate())
			return string(data), readErr
		}
		data, readErr := fs.ReadFile(s.files, s.templatePath)
		return string(data), readErr
	}
	return s.template, s.templateErr
}

func (s *Site) templateForRequest(req *http.Request) (string, error) {
	if req != nil {
		if pin, ok := req.Context().Value(siteGenerationPinKey{}).(*siteGenerationPin); ok && pin != nil && pin.manifest != nil {
			data, err := fs.ReadFile(s.files, pin.manifest.EffectiveTemplate())
			return string(data), err
		}
	}
	return s.Template()
}

// Shell returns index.html, reloading from disk only when Dev && PublicFS == nil.
// When the active generation manifest's template is the shell, read that immutable
// generation template so fallback output matches the pinned SSR revision.
func (s *Site) Shell() (string, error) {
	if s.cfg.Dev && s.cfg.PublicFS == nil && s.files != nil {
		manifest, err := s.loadDevManifest()
		if err != nil {
			return "", err
		}
		if manifest != nil && manifest.Generation != nil && manifest.Template == s.shellPath {
			data, readErr := fs.ReadFile(s.files, manifest.EffectiveTemplate())
			return string(data), readErr
		}
		data, readErr := fs.ReadFile(s.files, s.shellPath)
		return string(data), readErr
	}
	return s.shell, s.shellErr
}

// ServeShell writes index.html with Cache-Control: no-store, reloading from disk only when Dev && PublicFS == nil.
func (s *Site) ServeShell(w http.ResponseWriter, status int) error {
	return s.ServeShellForRequest(w, nil, status)
}

// ServeShellForRequest writes the fallback document, accounting for HEAD.
func (s *Site) ServeShellForRequest(w http.ResponseWriter, req *http.Request, status int) error {
	shell, err := s.Shell()
	if err != nil {
		return err
	}
	return writeShell(w, req, status, shell)
}

func writeShell(w http.ResponseWriter, req *http.Request, status int, shell string) error {
	headers := http.Header{"Content-Type": {"text/html; charset=utf-8"}, "Cache-Control": {"no-store"}}
	return WritePageResponse(w, req, &http.Response{
		StatusCode: status, Header: headers, ContentLength: int64(len(shell)),
		Body: io.NopCloser(strings.NewReader(shell)),
	})
}

// Fetch uses the site cache only for routes selected by CacheConfig.Allow.
func (s *Site) Fetch(req *http.Request, opts FetchOptions) (*http.Response, error) {
	if err := s.closedError(); err != nil {
		return nil, err
	}
	pinnedReq, release, err := s.pinGenerationRequest(req)
	if err != nil {
		return nil, err
	}
	defer release()
	req = pinnedReq
	resolved, err := s.resolveFetchOptions(req, opts)
	if err != nil {
		return nil, err
	}
	resolved, err = prepareResolvedFetchOptions(resolved)
	if err != nil {
		return nil, err
	}
	decision := decide(req, resolved.FetchOptions, nil)
	if canProceedToFetch(req) {
		s.rendererForRequest(req).selectExecution(req, resolved, &decision)
	}
	return s.fetch(req, resolved, decision)
}

func (s *Site) resolveFetchOptions(req *http.Request, opts FetchOptions) (resolvedFetchOptions, error) {
	if opts.Origin == "" {
		opts.Origin = s.cfg.Origin
	}
	return s.rendererForRequest(req).resolveFetchOptions(req, opts)
}

func (s *Site) fetch(req *http.Request, opts resolvedFetchOptions, decision requestDecision) (*http.Response, error) {
	if s.cache != nil {
		if !decision.explicitPage && s.cache.cfg.Allow == nil && decision.bypass == "" {
			decision.bypass = "route_denied"
		}
		res, _, err := s.cache.fetchResolvedWithStatus(req, opts, decision)
		return res, err
	}
	return s.rendererForRequest(req).fetchResolved(req, opts, decision)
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
	if s.renderer != nil && s.renderer.cfg.Runtime.Logger != nil {
		s.renderer.cfg.Runtime.Logger("error", "pbssr dev SSR error", "path", reqPath, "error", err)
		return
	}
	slog.Default().Error("pbssr dev SSR error", "path", reqPath, "error", err)
}

// TryServeFallbackShell applies the built-in shell policy for HTTP adapters.
// The caller must authorize the page before attempting fallback.
// handled reports whether the shell response was committed.
func (s *Site) TryServeFallbackShell(w http.ResponseWriter, req *http.Request) (handled bool, err error) {
	return s.tryServeFallbackShell(w, req, "")
}

func (s *Site) tryServeFallbackShell(w http.ResponseWriter, req *http.Request, triggerReason string) (handled bool, err error) {
	if responseCommitted(w) {
		s.emit(requestContext(req), DecisionEvent{
			Event:   EventFallbackDecision,
			Outcome: "skipped",
			Reason:  "headers_committed",
			Method:  reqMethod(req),
		})
		return false, errResponseCommitted
	}
	if !s.cfg.FallbackToShell || s.shellSubstitutionErr != nil {
		s.emit(requestContext(req), DecisionEvent{
			Event:   EventFallbackDecision,
			Outcome: "skipped",
			Reason:  "no_shell",
			Method:  reqMethod(req),
		})
		return false, nil
	}
	if req == nil || IsSubrequest(req) {
		reason := "invalid_request"
		if req != nil {
			reason = "subrequest"
		}
		s.emit(requestContext(req), DecisionEvent{
			Event:   EventFallbackDecision,
			Outcome: "denied",
			Reason:  reason,
			Method:  reqMethod(req),
		})
		return false, nil
	}
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		s.emit(requestContext(req), DecisionEvent{
			Event:   EventFallbackDecision,
			Outcome: "skipped",
			Reason:  "method_not_allowed",
			Method:  reqMethod(req),
		})
		return false, nil
	}
	shell, err := s.Shell()
	if err != nil {
		s.emit(requestContext(req), DecisionEvent{
			Event:   EventFallbackDecision,
			Outcome: "skipped",
			Reason:  "shell_unavailable",
			Method:  reqMethod(req),
		})
		return false, err
	}
	if s.cfg.Dev {
		w.Header().Set("X-PBSSR-Fallback", "1")
	}
	tracked := &responseTracker{ResponseWriter: w}
	err = writeShell(tracked, req, http.StatusOK, shell)
	if tracked.Written() {
		var reasons []string
		if triggerReason != "" {
			reasons = []string{"explicit_shell", triggerReason}
		}
		s.emit(requestContext(req), DecisionEvent{
			Event:      EventFallbackDecision,
			Outcome:    "served",
			Reason:     "explicit_shell",
			Reasons:    reasons,
			StatusCode: http.StatusOK,
			Method:     reqMethod(req),
		})
	} else {
		s.emit(requestContext(req), DecisionEvent{
			Event:   EventFallbackDecision,
			Outcome: "skipped",
			Reason:  "shell_write_failed",
			Method:  reqMethod(req),
		})
	}
	return tracked.Written(), err
}

func (s *Site) fallbackDenied(req *http.Request) bool {
	if req == nil || IsSubrequest(req) {
		reason := "invalid_request"
		if req != nil {
			reason = "subrequest"
		}
		s.emit(requestContext(req), DecisionEvent{
			Event:   EventFallbackDecision,
			Outcome: "denied",
			Reason:  reason,
			Method:  reqMethod(req),
		})
		return true
	}
	if _, ok := s.SitePath(req); !ok {
		s.emit(requestContext(req), DecisionEvent{
			Event:   EventFallbackDecision,
			Outcome: "denied",
			Reason:  "private_path",
			Method:  reqMethod(req),
		})
		return true
	}
	if !s.isMethodAllowed(req.Method) {
		s.emit(requestContext(req), DecisionEvent{
			Event:   EventFallbackDecision,
			Outcome: "skipped",
			Reason:  "method_not_allowed",
			Method:  reqMethod(req),
		})
		return true
	}
	return false
}

func (s *Site) tryFallback(w http.ResponseWriter, req *http.Request, err error, triggerReason string, upstreamStatus int) bool {
	s.reportError(req, err)
	if responseCommitted(w) {
		s.emit(requestContext(req), DecisionEvent{
			Event:   EventFallbackDecision,
			Outcome: "skipped",
			Reason:  "headers_committed",
			Method:  reqMethod(req),
		})
		return true
	}
	if s.fallbackDenied(req) {
		return false
	}
	disp := httpcontract.Classify(err, req)
	switch disp.Action {
	case httpcontract.ActionIgnoreCanceled:
		s.emit(requestContext(req), DecisionEvent{
			Event:   EventFallbackDecision,
			Outcome: "skipped",
			Reason:  disp.DenialReason,
			Method:  reqMethod(req),
		})
		return true
	case httpcontract.ActionDeny:
		s.emit(requestContext(req), DecisionEvent{
			Event:      EventFallbackDecision,
			Outcome:    "denied",
			Reason:     disp.DenialReason,
			StatusCode: disp.StatusCode,
			Method:     reqMethod(req),
		})
		return false
	}
	if s.cfg.Fallback != nil {
		s.emit(requestContext(req), DecisionEvent{
			Event:      EventFallbackDecision,
			Outcome:    "served",
			Reason:     triggerReason,
			StatusCode: upstreamStatus,
			Method:     reqMethod(req),
		})
		s.cfg.Fallback(w, req, err)
		return true
	}
	handled, shellErr := s.tryServeFallbackShell(w, req, triggerReason)
	if handled && shellErr != nil {
		s.reportError(req, shellErr)
	}
	return handled
}

func writeSiteError(w http.ResponseWriter, req *http.Request, err error) {
	writeHTTPError(w, httpcontract.Classify(err, req))
}

// NormalizeMountPath validates a literal public path for mounting a site.
// It returns an empty string for the root and removes the trailing slash from other mounts.
func NormalizeMountPath(configured string) (string, error) {
	mount := strings.TrimSuffix(configured, "/")
	if mount == "" {
		return "", nil
	}
	publicPath := url.URL{Path: mount}
	if mount == "/" || !strings.HasPrefix(mount, "/") || path.Clean(mount) != mount || publicPath.EscapedPath() != mount {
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
		info, err := fs.Stat(s.staticFS, relative)
		if err == nil && !info.IsDir() {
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
	renderer := s.rendererForRequest(req)

	// Forward Content-Type only on body-bearing methods. Check the resulting
	// header set before making a copy or loading the template.
	if req != nil && isBodyBearingMethod(req.Method) && opts.RequestHeaders.Get("Content-Type") == "" {
		if ct := req.Header.Get("Content-Type"); ct != "" {
			left := byteLimit(renderer.cfg.MaxRequestHeaderBytes)
			if !left.takeHeaders(opts.RequestHeaders, "Content-Type") || !left.takeHeader("Content-Type", ct) {
				renderer.emitIsolationDenied(req, "request_headers_too_large", http.StatusRequestHeaderFieldsTooLarge)
				return opts, rejectRequestBody(req, ErrRequestHeadersTooLarge)
			}
			headers := opts.RequestHeaders.Clone()
			if headers == nil {
				headers = make(http.Header, 1)
			}
			headers.Set("Content-Type", ct)
			opts.RequestHeaders = headers
		}
	}

	tpl, err := s.templateForRequest(req)
	if err != nil {
		return opts, err
	}

	switch ctx := opts.Context.(type) {
	case nil:
		opts.Context = map[string]any{"template": tpl}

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

	// Template injection and header forwarding may change mutable inputs after
	// an earlier snapshot; let the execution path prepare the final snapshot.
	opts.prepared = nil
	return opts, nil
}

// PageStatusError describes a buffered response selected by a page-status fallback policy.
// Render errors carry their original error instead.
type PageStatusError struct {
	StatusCode  int
	ContentType string
}

func (e *PageStatusError) Error() string {
	return fmt.Sprintf("pbssr: SSR returned status %d (%s)", e.StatusCode, e.ContentType)
}

// ShouldFallback reports whether a buffered SSR response is eligible for
// status fallback. Only 5xx responses qualify when FallbackOn5xx is enabled.
func (s *Site) ShouldFallback(res *http.Response) bool {
	return s.fallbackOn5xx && res != nil && res.StatusCode >= http.StatusInternalServerError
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
		tracked := &responseTracker{ResponseWriter: w}
		handle(tracked, req, func(opts FetchOptions) error {
			return s.ServePage(tracked, req, opts)
		})
	}
}

// RenderPageResponse prepares the page and runs SSR for an HTTP adapter.
// A buffered response is returned to the caller, which must close its body
// and apply the page-status fallback policy if desired.
// Streaming writes directly to w. committed reports whether the stream started,
// so the caller can choose a fallback only while it can still write a response.
func (s *Site) RenderPageResponse(w http.ResponseWriter, req *http.Request, opts FetchOptions) (res *http.Response, committed bool, err error) {
	if err := s.closedError(); err != nil {
		return nil, false, err
	}
	if w == nil && s.cfg.Stream {
		return nil, false, errors.New("pbssr: streaming requires a non-nil ResponseWriter")
	}
	if responseCommitted(w) {
		return nil, true, errResponseCommitted
	}
	// A visibility check authorizes only this render. Subrequests and host
	// callbacks may inherit the context, but must make their own decision.
	explicitPage := httpcontract.CachedPage.IsSet(req)
	if explicitPage {
		req = req.WithContext(context.WithValue(req.Context(), httpcontract.CachedPage, false))
	}
	pinnedReq, release, err := s.pinGenerationRequest(req)
	if err != nil {
		return nil, false, err
	}
	defer release()
	req = pinnedReq
	renderer := s.rendererForRequest(req)
	var hostHeaders http.Header
	if w != nil {
		hostHeaders = w.Header()
	}
	decision := decide(req, opts, hostHeaders)
	decision.explicitPage = explicitPage

	resolved, err := s.resolveFetchOptions(req, opts)
	if err != nil {
		return nil, false, err
	}
	resolved.FetchOptions, err = s.PreparePageOptions(req, resolved.FetchOptions)
	if err != nil {
		return nil, false, err
	}
	resolved, err = prepareResolvedFetchOptions(resolved)
	if err != nil {
		httpcontract.PrivateResponse(hostHeaders)
		return nil, false, err
	}
	if canProceedToFetch(req) {
		renderer.selectExecution(req, resolved, &decision)
	}

	if s.cfg.Stream {
		if s.cache != nil {
			s.cache.streamBypass(req)
		}
		tracked := &responseTracker{ResponseWriter: w}
		err := renderer.serveFetchResolved(tracked, req, resolved, decision)
		return nil, tracked.Written(), err
	}

	res, err = s.fetch(req, resolved, decision)
	return res, false, err
}

// ServeCachedPage explicitly opts this page into caching after the host has
// checked visibility. It skips the site route allowlist. All mandatory cache
// checks still apply. Without a cache it behaves like ServePage.
func (s *Site) ServeCachedPage(w http.ResponseWriter, req *http.Request, opts FetchOptions) error {
	return s.ServePage(w, httpcontract.CachedPage.With(req), opts)
}

// ServePage caches only routes selected by CacheConfig.Allow. It renders an
// SSR page, injecting the HTML template into opts.Context,
// forwarding Content-Type on body-bearing methods only, applying Cache/Fallback, and streaming the response.
func (s *Site) ServePage(w http.ResponseWriter, req *http.Request, opts FetchOptions) error {
	res, committed, err := s.RenderPageResponse(w, req, opts)
	if err != nil {
		if committed {
			s.reportError(req, err)
			s.emit(requestContext(req), DecisionEvent{
				Event:   EventFallbackDecision,
				Outcome: "skipped",
				Reason:  "headers_committed",
				Method:  reqMethod(req),
			})
		} else if !s.tryFallback(w, req, err, "render_error", 0) {
			writeSiteError(w, req, err)
		}
		return err
	}
	if res == nil {
		return nil
	}
	defer res.Body.Close()

	if s.ShouldFallback(res) {
		err := &PageStatusError{StatusCode: res.StatusCode, ContentType: res.Header.Get("Content-Type")}
		if s.tryFallback(w, req, err, "status_5xx", res.StatusCode) {
			return err
		}
	}
	if err := WritePageResponse(w, req, res); err != nil {
		s.reportError(req, err)
		s.emit(requestContext(req), DecisionEvent{
			Event:   EventFallbackDecision,
			Outcome: "skipped",
			Reason:  "headers_committed",
			Method:  reqMethod(req),
		})
		return err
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
			if !responseCommitted(w) {
				httpcontract.PrivateResponse(w.Header())
			}
			s.reportError(r, err)
			if responseCommitted(w) {
				s.emit(requestContext(r), DecisionEvent{
					Event:   EventFallbackDecision,
					Outcome: "skipped",
					Reason:  "headers_committed",
					Method:  reqMethod(r),
				})
			} else if disp := httpcontract.Classify(err, r); disp.Action == httpcontract.ActionIgnoreCanceled {
				s.emit(requestContext(r), DecisionEvent{
					Event:   EventFallbackDecision,
					Outcome: "skipped",
					Reason:  disp.DenialReason,
					Method:  reqMethod(r),
				})
			} else {
				s.emit(requestContext(r), DecisionEvent{
					Event:   EventFallbackDecision,
					Outcome: "denied",
					Reason:  "options_error",
					Method:  reqMethod(r),
				})
				writeSiteError(w, r, err)
			}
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
