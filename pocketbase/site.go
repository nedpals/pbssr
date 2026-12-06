package pocketbase

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nedpals/playground/pbssr"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
	"github.com/pocketbase/pocketbase/tools/router"
)

// SiteConfig hosts a built frontend alongside PocketBase's API and admin routes.
type SiteConfig struct {
	// PublicDir defaults to ./pb_public when PublicFS is nil. Server bundles under server/ stay private.
	PublicDir string
	// PublicFS optionally supplies an embed.FS or other build filesystem instead of disk.
	PublicFS fs.FS
	// AllowMissingBuild allows API/static development before the directory or index.html exists.
	AllowMissingBuild bool
	// Renderer overrides bounded site defaults. Source defaults to PublicDir/server/entry-server.cjs.
	// Logger defaults to forwarding error/warn to app.Logger().
	Renderer pbssr.Config
	// Cache enables production response caching; development always renders fresh.
	Cache *pbssr.CacheConfig
	// InvalidateCollections purges the site's cache after successful record changes.
	InvalidateCollections []string
	// Origin sets the default public origin (e.g. "https://example.com").
	// When empty, it defaults from app.Settings().Meta.AppURL if valid http/https.
	Origin string
	// Handler configures the default page handler. When Handler.Options is nil,
	// FreshVM defaults to FreshOnAuth(re).
	Handler HandlerOptions
	// Page overrides document handling for application-specific auth/SEO policy.
	Page func(*core.RequestEvent, *Site) error
	// IsPage optionally identifies missing paths that should render a document.
	// The default accepts HTML navigations and extensionless paths.
	IsPage func(*http.Request) bool
	// AllowMethods restricts which HTTP methods can reach the page handler.
	// Defaults to GET and HEAD.
	AllowMethods []string
}

// Site wraps a core *pbssr.Site with PocketBase-aware helpers.
// Use Close only when managing a Site outside RegisterSite.
type Site struct {
	core          *pbssr.Site
	origin        string
	privateBundle string
	onError       func(*core.RequestEvent, error)
	fallback      func(*core.RequestEvent, error) error
	fallbackOn5xx bool
}

// Renderer returns the underlying SSR Renderer.
func (s *Site) Renderer() *pbssr.Renderer {
	return s.core.Renderer()
}

// Cache returns the site's ResponseCache, or nil when caching is disabled or in dev mode.
func (s *Site) Cache() *pbssr.ResponseCache {
	return s.core.Cache()
}

// Template reads the current template in development and a fixed copy in production.
func (s *Site) Template() (string, error) {
	return s.core.Template()
}

// ServeShell serves the frontend-built fallback document with Cache-Control: no-store.
func (s *Site) ServeShell(re *core.RequestEvent, status int) error {
	shell, err := s.core.Shell()
	if err != nil {
		return err
	}
	re.Response.Header().Set("Cache-Control", "no-store")
	if re.Request != nil && re.Request.Method == http.MethodHead {
		re.Response.Header().Set("Content-Type", "text/html; charset=utf-8")
		return re.NoContent(status)
	}
	return re.HTML(status, shell)
}

// Fetch applies the site's cache policy, including FreshVM and BypassCache overrides.
func (s *Site) Fetch(req *http.Request, opts pbssr.FetchOptions) (*http.Response, error) {
	return s.core.Fetch(req, opts)
}

// Close cancels cached work before releasing renderer resources. It is idempotent.
func (s *Site) Close() error {
	return s.core.Close()
}

// ServePage renders an SSR page request, injecting the HTML template into opts.Context,
// forwarding Content-Type on body-bearing methods only, applying Cache/Fallback, and streaming the response.
// Callers retain full control over opts.FreshVM.
func (s *Site) ServePage(re *core.RequestEvent, opts pbssr.FetchOptions) error {
	if pbssr.IsSubrequest(re.Request) {
		return router.NewNotFoundError("", nil)
	}
	if opts.Origin == "" {
		if s.origin != "" {
			opts.Origin = s.origin
		} else {
			opts.Origin = resolveAppOrigin(re.App)
		}
	}

	tpl, err := s.Template()
	if err != nil {
		return s.handlePageError(re, err)
	}

	switch ctx := opts.Context.(type) {
	case nil:
		opts.Context = map[string]any{"template": tpl}
		if s.Cache() != nil && opts.CachePartition == "" {
			opts.CachePartition = "site-template"
		}
	case map[string]any:
		cloned := maps.Clone(ctx)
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
	if isBodyBearingMethod(re.Request.Method) {
		if ct := re.Request.Header.Get("Content-Type"); ct != "" {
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

	res, err := s.Fetch(re.Request, opts)
	if err != nil {
		return s.handlePageError(re, err)
	}
	defer res.Body.Close()

	if s.fallbackOn5xx {
		nonHTML := res.StatusCode >= 200 && res.StatusCode < 300 && res.StatusCode != http.StatusNoContent &&
			res.Header.Get("Content-Type") != "" && !isHTMLContentType(res.Header.Get("Content-Type"))
		if res.StatusCode >= 500 || nonHTML {
			fbErr := fmt.Errorf("pbssr/pocketbase: SSR returned status %d (%s)", res.StatusCode, res.Header.Get("Content-Type"))
			return s.handlePageError(re, fbErr)
		}
	}

	return writeSSRResponse(re, res)
}

func (s *Site) handlePageError(re *core.RequestEvent, err error) error {
	logSSRError(re.App, re.Request, err)
	if s.onError != nil {
		s.onError(re, err)
	}
	if s.fallback != nil {
		return s.fallback(re, err)
	}
	if shellErr := s.ServeShell(re, http.StatusOK); shellErr == nil {
		return nil
	}
	return handleRenderError(re, err, nil)
}

func logSSRError(app core.App, req *http.Request, err error) {
	if app == nil || err == nil {
		return
	}
	if errors.Is(err, pbssr.ErrBundleNotFound) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, context.Canceled) {
		return
	}
	reqPath := ""
	if req != nil && req.URL != nil {
		reqPath = req.URL.Path
	}
	if errors.Is(err, pbssr.ErrBusy) {
		app.Logger().Debug("pbssr busy, falling back", "path", reqPath, "error", err)
		return
	}
	app.Logger().Error("pbssr render failed", "path", reqPath, "error", err)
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

func resolveAppOrigin(app core.App) string {
	if app == nil || app.Settings() == nil {
		return ""
	}
	raw := strings.TrimSpace(app.Settings().Meta.AppURL)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func resolveOrigin(configured string, app core.App) string {
	if configured != "" {
		return configured
	}
	return resolveAppOrigin(app)
}

// RegisterSite installs static/document routing and owns shutdown and cache invalidation.
// Register API routes before this hook. Application policy can override Page while
// retaining bounded rendering, cache lifecycle, and private server artifacts.
func RegisterSite(app core.App, config SiteConfig) {
	if config.PublicFS == nil && config.PublicDir == "" {
		config.PublicDir = "./pb_public"
	}
	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		if e.Router.HasRoute(http.MethodGet, "/{path...}") {
			return e.Next()
		}

		files := config.PublicFS
		if files == nil {
			info, err := os.Stat(config.PublicDir)
			if err != nil {
				if config.AllowMissingBuild && errors.Is(err, fs.ErrNotExist) {
					return e.Next()
				}
				return fmt.Errorf("pbssr/pocketbase: public directory: %w", err)
			}
			if !info.IsDir() {
				return errors.New("pbssr/pocketbase: public path is not a directory")
			}
			files = os.DirFS(config.PublicDir)
		}

		rcfg := config.Renderer
		if rcfg.Handler == nil {
			rcfg.Handler = NewRouterHandler(app, e)
		}
		if rcfg.Logger == nil && app != nil {
			rcfg.Logger = func(level string, args ...any) {
				switch level {
				case "error":
					app.Logger().Error("pbssr", "args", args)
				case "warn":
					app.Logger().Warn("pbssr", "args", args)
				}
			}
		}
		if config.PublicFS != nil {
			rcfg.BuildDir = ""
		}

		origin := resolveOrigin(config.Origin, app)
		if origin == "" {
			origin = config.Handler.Origin
		}

		coreSite, err := pbssr.NewSite(pbssr.SiteConfig{
			PublicDir:         config.PublicDir,
			PublicFS:          config.PublicFS,
			Dev:               app.IsDev(),
			AllowMissingBuild: config.AllowMissingBuild,
			Renderer:          rcfg,
			Cache:             config.Cache,
			Origin:            origin,
		})
		if err != nil {
			return err
		}

		privateBundle := detectPrivateBundle(files, config)
		site := &Site{
			core:          coreSite,
			origin:        origin,
			privateBundle: privateBundle,
			onError:       config.Handler.OnError,
			fallback:      config.Handler.Fallback,
			fallbackOn5xx: true,
		}

		if cache := site.Cache(); cache != nil && len(config.InvalidateCollections) > 0 {
			for _, bind := range []func(...string) *hook.TaggedHook[*core.RecordEvent]{
				app.OnRecordAfterCreateSuccess,
				app.OnRecordAfterUpdateSuccess,
				app.OnRecordAfterDeleteSuccess,
			} {
				bind(config.InvalidateCollections...).BindFunc(func(event *core.RecordEvent) error {
					if err := event.Next(); err != nil {
						return err
					}
					cache.Purge()
					return nil
				})
			}
		}

		app.OnTerminate().BindFunc(func(event *core.TerminateEvent) error {
			_ = site.Close()
			return event.Next()
		})

		allowMethods := config.AllowMethods
		if len(allowMethods) == 0 {
			allowMethods = []string{http.MethodGet, http.MethodHead}
		}

		defaultPage := buildDefaultPageHandler(site, config.Handler)
		page := func(re *core.RequestEvent) error {
			if config.Page != nil {
				return config.Page(re, site)
			}
			return defaultPage(re)
		}

		static := apis.Static(files, false)
		e.Router.Any("/{path...}", func(re *core.RequestEvent) error {
			if pbssr.IsSubrequest(re.Request) {
				return router.NewNotFoundError("", nil)
			}
			clean := path.Clean(re.Request.URL.Path)
			relative := strings.TrimPrefix(clean, "/")
			first, _, _ := strings.Cut(relative, "/")
			if strings.EqualFold(first, "server") || first == "api" || first == "_" || first == ".vite" ||
				(site.privateBundle != "" && (relative == site.privateBundle || relative == site.privateBundle+".map")) {
				return router.NewNotFoundError("", nil)
			}
			if clean == "/index.html" && (re.Request.Method == http.MethodGet || re.Request.Method == http.MethodHead) {
				re.Response.Header().Set("Cache-Control", "no-cache")
				return re.FileFS(files, "index.html")
			}

			if relative != "" && fs.ValidPath(relative) {
				if info, statErr := fs.Stat(files, relative); statErr == nil && !info.IsDir() {
					if re.Request.Method != http.MethodGet && re.Request.Method != http.MethodHead {
						return router.NewApiError(http.StatusMethodNotAllowed, http.StatusText(http.StatusMethodNotAllowed), nil)
					}
					switch {
					case clean == "/sw.js" || clean == "/manifest.webmanifest":
						re.Response.Header().Set("Cache-Control", "no-cache")
					case strings.HasPrefix(clean, "/assets/"):
						re.Response.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					}
					return static(re)
				}
			}

			if !slices.Contains(allowMethods, re.Request.Method) {
				return router.NewApiError(http.StatusMethodNotAllowed, http.StatusText(http.StatusMethodNotAllowed), nil)
			}

			isPage := clean == "/" || strings.Contains(re.Request.Header.Get("Accept"), "text/html") || !strings.Contains(path.Base(clean), ".")
			if config.IsPage != nil {
				isPage = config.IsPage(re.Request)
			}
			if !isPage {
				return router.NewNotFoundError("", nil)
			}
			return page(re)
		})
		return e.Next()
	})
}

func buildDefaultPageHandler(site *Site, opts HandlerOptions) func(*core.RequestEvent) error {
	if opts.Stream {
		streamOpts := opts
		streamOpts.Origin = site.origin
		streamOpts.Cache = site.Cache()
		streamOpts.FallbackOn5xx = true
		if streamOpts.Fallback == nil {
			streamOpts.Fallback = func(re *core.RequestEvent, err error) error {
				logSSRError(re.App, re.Request, err)
				if shellErr := site.ServeShell(re, http.StatusOK); shellErr == nil {
					return nil
				}
				return handleRenderError(re, err, nil)
			}
		}
		origOptions := streamOpts.Options
		streamOpts.Options = func(re *core.RequestEvent) (pbssr.FetchOptions, error) {
			var fetchOpts pbssr.FetchOptions
			if origOptions != nil {
				var err error
				fetchOpts, err = origOptions(re)
				if err != nil {
					return pbssr.FetchOptions{}, err
				}
			} else {
				fetchOpts.FreshVM = FreshOnAuth(re)
			}
			if fetchOpts.Origin == "" {
				fetchOpts.Origin = site.origin
			}
			tpl, err := site.Template()
			if err != nil {
				return pbssr.FetchOptions{}, err
			}
			switch ctx := fetchOpts.Context.(type) {
			case nil:
				fetchOpts.Context = map[string]any{"template": tpl}
			case map[string]any:
				cloned := maps.Clone(ctx)
				if _, exists := cloned["template"]; !exists {
					cloned["template"] = tpl
				}
				fetchOpts.Context = cloned
			}
			return fetchOpts, nil
		}
		return Handler(site.Renderer(), streamOpts)
	}

	return func(re *core.RequestEvent) error {
		fetchOpts := pbssr.FetchOptions{
			Origin:  site.origin,
			FreshVM: FreshOnAuth(re),
		}
		if opts.Options != nil {
			var err error
			fetchOpts, err = opts.Options(re)
			if err != nil {
				return site.handlePageError(re, err)
			}
			if fetchOpts.Origin == "" {
				fetchOpts.Origin = site.origin
			}
		}
		return site.ServePage(re, fetchOpts)
	}
}

func detectPrivateBundle(files fs.FS, config SiteConfig) string {
	bundlePath := config.Renderer.BundlePath
	if bundlePath == "" && config.Renderer.BundleFS == nil && len(config.Renderer.BundleBytes) == 0 && files != nil {
		if manifest, err := pbssr.LoadBuildManifest(files); err == nil && manifest != nil {
			if config.PublicFS != nil {
				bundlePath = manifest.Entry
			} else if config.PublicDir != "" {
				bundlePath = filepath.Join(config.PublicDir, filepath.FromSlash(manifest.Entry))
			}
		}
	}
	if config.PublicFS != nil {
		rel := strings.TrimPrefix(filepath.ToSlash(bundlePath), "/")
		if fs.ValidPath(rel) {
			return rel
		}
		return ""
	}
	if config.PublicDir != "" && bundlePath != "" {
		if rel, err := filepath.Rel(config.PublicDir, bundlePath); err == nil {
			relSlash := filepath.ToSlash(rel)
			if fs.ValidPath(relSlash) {
				return relSlash
			}
		}
	}
	return ""
}
