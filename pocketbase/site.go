package pocketbase

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/nedpals/playground/pbssr"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
	"github.com/pocketbase/pocketbase/tools/router"
)

// SiteConfig hosts a built frontend alongside PocketBase's API and admin routes.
type SiteConfig struct {
	// MountPath is the public path for this frontend. Empty and "/" mount at the root.
	// A frontend mounted below the root must be built for that public base path.
	MountPath string
	// Routes registers site-relative routes before the site's catch-all.
	Routes func(*router.RouterGroup[*core.RequestEvent], *Site)
	// PublicDir defaults to ./pb_public when PublicFS is nil. Server bundles under server/ stay private.
	PublicDir string
	// PublicFS optionally supplies an embed.FS or other build filesystem instead of disk.
	PublicFS fs.FS
	// AllowMissingBuild allows API/static development before the directory or index.html exists.
	AllowMissingBuild bool
	// Warmup pre-initializes up to Warmup VMs on serve when Warmup > 0 and app.IsDev() is false.
	Warmup int
	// OnReady is called with the initialized *Site inside OnServe after routes and hooks are prepared.
	OnReady func(*Site)
	// Renderer overrides bounded site defaults. Source defaults to PublicDir/server/entry-server.cjs.
	// Logger defaults to forwarding error/warn to app.Logger().
	Renderer pbssr.Config
	// Cache enables production response caching; development always renders fresh.
	Cache *pbssr.CacheConfig
	// InvalidateCollections purges the site's cache after successful record changes.
	InvalidateCollections []string
	// Origin sets the default public origin (e.g. "https://example.com").
	// Precedence: SiteConfig.Origin > SiteConfig.Handler.Origin > app.Settings().Meta.AppURL.
	Origin string
	// Handler configures the default page handler. When Handler.Options is nil,
	// PocketBase authentication remains private even when Options returns Public.
	// Precedence & policy:
	//   - Renderer.Handler (if non-nil) takes precedence over the default NewRouterHandler(app, e).
	//   - When Handler.Stream is true, streaming bypasses Cache and FallbackOn5xx cannot
	//     replace an already-committed stream.
	//   - In buffered mode, Site.ServePage defaults FallbackOn5xx to true via pbssr.SiteConfig;
	//     Handler.FallbackOn5xx applies when calling pocketbase.Handler directly.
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
	core     *pbssr.Site
	origin   string
	onError  func(*core.RequestEvent, error)
	fallback func(*core.RequestEvent, error) error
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
	if re.Response.Header().Get("Cache-Control") != "private, no-store" {
		re.Response.Header().Set("Cache-Control", "no-store")
	}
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

// RenderPage serves the current request using the site's page rendering policy.
type RenderPage = pbssr.RenderPage

// Handle builds a PocketBase page handler that can short-circuit in Go or render
// through this site. The handler supplies the FetchOptions for its render.
func (s *Site) Handle(handle func(*core.RequestEvent, RenderPage) error) func(*core.RequestEvent) error {
	return func(re *core.RequestEvent) error {
		if _, ok := s.core.SitePath(re.Request); !ok {
			return router.NewNotFoundError("", nil)
		}
		return handle(re, func(opts pbssr.FetchOptions) error {
			return s.ServePage(re, opts)
		})
	}
}

// ServePage renders an SSR page request, injecting the HTML template into opts.Context,
// forwarding Content-Type on body-bearing methods only, applying Cache/Fallback, and streaming the response.
// PocketBase authentication is a mandatory private signal.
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

	opts.Sensitive = opts.Sensitive || re.Auth != nil
	res, committed, err := s.core.RenderPageResponse(re.Response, re.Request, opts)
	if err != nil {
		if !committed {
			return s.handlePageError(re, err)
		}
		if re.App != nil {
			re.App.Logger().Error("pbssr stream failed after headers sent", "path", re.Request.URL.Path, "error", err)
		}
		if s.onError != nil {
			s.onError(re, err)
		}
		return nil
	}
	if res == nil {
		return nil
	}
	defer res.Body.Close()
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
	isDev := re.App != nil && re.App.IsDev()
	if isDev {
		re.Response.Header().Set("X-PBSSR-Fallback", "1")
	}
	if shellErr := s.ServeShell(re, http.StatusOK); shellErr == nil {
		return nil
	}
	if isDev {
		re.Response.Header().Del("X-PBSSR-Fallback")
	}
	return handleRenderError(re, err, nil)
}

func logSSRError(app core.App, req *http.Request, err error) {
	if app == nil || err == nil {
		return
	}
	if errors.Is(err, context.Canceled) {
		return
	}
	reqPath := ""
	if req != nil && req.URL != nil {
		reqPath = req.URL.Path
	}
	if errors.Is(err, pbssr.ErrBundleNotFound) || errors.Is(err, fs.ErrNotExist) {
		if app.IsDev() {
			app.Logger().Warn("pbssr bundle not found, falling back to shell", "path", reqPath, "error", err)
		}
		return
	}
	if errors.Is(err, pbssr.ErrBusy) {
		app.Logger().Debug("pbssr busy, falling back", "path", reqPath, "error", err)
		return
	}
	app.Logger().Error("pbssr render failed", "path", reqPath, "error", err)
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
		mount, err := pbssr.NormalizeMountPath(config.MountPath)
		if err != nil {
			return err
		}
		first, _, _ := strings.Cut(strings.TrimPrefix(mount, "/"), "/")
		if first == "api" || first == "_" || first == ".vite" || strings.EqualFold(first, "server") {
			return fmt.Errorf("pbssr: reserved PocketBase site mount path %q", config.MountPath)
		}
		const catchAll = "/{path...}"
		pattern := mount + catchAll
		if e.Router.HasRoute("", pattern) || e.Router.HasRoute(http.MethodGet, pattern) {
			if mount != "" {
				return fmt.Errorf("pbssr: catch-all already registered at %q", mount)
			}
			if e.Router.HasRoute(http.MethodGet, pattern) {
				pattern = http.MethodGet + " " + pattern
			}
			app.Logger().Warn("pbssr: RegisterSite skipped because " + pattern + " is already registered; register PBSSR before conflicting catch-all routes")
			return e.Next()
		}

		if config.PublicFS == nil {
			info, err := os.Stat(config.PublicDir)
			if err != nil {
				if config.AllowMissingBuild && errors.Is(err, fs.ErrNotExist) {
					if mount != "" {
						e.Router.Group(mount).Any(catchAll, func(*core.RequestEvent) error {
							return router.NewNotFoundError("", nil)
						})
					}
					return e.Next()
				}
				return fmt.Errorf("pbssr/pocketbase: public directory: %w", err)
			}
			if !info.IsDir() {
				return errors.New("pbssr/pocketbase: public path is not a directory")
			}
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
			MountPath:         mount,
			PublicDir:         config.PublicDir,
			PublicFS:          config.PublicFS,
			Dev:               app.IsDev(),
			AllowMissingBuild: config.AllowMissingBuild,
			Warmup:            config.Warmup,
			Renderer:          rcfg,
			Cache:             config.Cache,
			Origin:            origin,
			Stream:            config.Handler.Stream,
			IsPage:            config.IsPage,
			AllowMethods:      config.AllowMethods,
		})
		if err != nil {
			return err
		}

		site := &Site{
			core:     coreSite,
			origin:   origin,
			onError:  config.Handler.OnError,
			fallback: config.Handler.Fallback,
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

		routes := e.Router.Group(mount)
		if config.Routes != nil {
			config.Routes(routes, site)
		}
		bindSiteCatchAll(routes, site, config)
		if config.OnReady != nil {
			config.OnReady(site)
		}
		return e.Next()
	})
}

func bindSiteCatchAll(routes *router.RouterGroup[*core.RequestEvent], site *Site, config SiteConfig) {
	defaultPage := buildDefaultPageHandler(site, config.Handler)
	page := func(re *core.RequestEvent) error {
		if config.Page != nil {
			return config.Page(re, site)
		}
		return defaultPage(re)
	}

	staticFS := site.core.StaticFS()
	var static func(*core.RequestEvent) error
	if staticFS != nil {
		static = apis.Static(staticFS, false)
	}
	routes.Any("/{path...}", func(re *core.RequestEvent) error {
		route := site.core.ResolveRequest(re.Request)
		if staticFS != nil && route.Path == "/index.html" && (re.Request.Method == http.MethodGet || re.Request.Method == http.MethodHead) {
			re.Response.Header().Set("Cache-Control", site.core.StaticCacheControl(route.Path))
			return re.FileFS(staticFS, "index.html")
		}
		switch route.Status {
		case http.StatusNotFound:
			return router.NewNotFoundError("", nil)
		case http.StatusMethodNotAllowed:
			return router.NewApiError(route.Status, http.StatusText(route.Status), nil)
		}
		if route.StaticFile != "" {
			if cc := site.core.StaticCacheControl(route.Path); cc != "" {
				re.Response.Header().Set("Cache-Control", cc)
			}
			return static(re)
		}
		return page(re)
	})
}

func buildDefaultPageHandler(site *Site, opts HandlerOptions) func(*core.RequestEvent) error {
	return func(re *core.RequestEvent) error {
		fetchOpts := pbssr.FetchOptions{Origin: site.origin}
		if opts.Options != nil {
			var err error
			fetchOpts, err = opts.Options(re)
			if err != nil {
				input := eventFetchOptions(re, fetchOpts)
				pbssr.EvaluateRequestPrivacy(re.Request, input).ApplyResponseHeaders(re.Response.Header())
				return site.handlePageError(re, err)
			}
			if fetchOpts.Origin == "" {
				fetchOpts.Origin = site.origin
			}
		}
		return site.ServePage(re, fetchOpts)
	}
}
