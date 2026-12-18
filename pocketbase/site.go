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
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/internal/httpcontract"
	"github.com/nedpals/playground/pbssr/runtime"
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
	// OnReady is called with the initialized *Site inside OnServe after routes and hooks are prepared.
	OnReady func(*Site)
	// Renderer overrides bounded site defaults (including the default 2s AcquireTimeout;
	// set runtime.FailFast (-1) to fail immediately when all slots are busy; other negative values fail validation).
	// Source defaults to the SSR manifest entry (server/ssr/pbssr-manifest.json).
	// Logger defaults to forwarding error/warn to app.Logger().
	Renderer pbssr.Config
	// Cache enables production caching. Set Cache.Allow for catch-all routes.
	// ServeCachedPage explicitly opts in after a visibility check.
	Cache *pbssr.CacheConfig
	// InvalidateCollections purges the site's cache after successful record changes.
	InvalidateCollections []string
	// Origin sets the default public origin (e.g. "https://example.com").
	// Precedence: SiteConfig.Origin > SiteConfig.Handler.Origin > app.Settings().Meta.AppURL.
	Origin string
	// Handler configures the default page handler. When Handler.Options is nil,
	// PocketBase authentication bypasses shared caching.
	// Precedence & policy:
	//   - The selected renderer Fetch handler (if non-nil) takes precedence over the default NewRouterHandler(app, e).
	//   - When Handler.Stream is true, streaming bypasses Cache and FallbackOn5xx.
	//   - Handler.FallbackOn5xx enables status fallback strictly for buffered 5xx pages.
	Handler HandlerOptions
	// FallbackToShell allows the built-in 200 shell fallback on GET and HEAD.
	// It handles render errors and, with Handler.FallbackOn5xx, eligible buffered responses.
	// Handler.Fallback takes precedence.
	FallbackToShell bool
	// Page overrides document handling for application-specific auth/SEO policy.
	Page func(*core.RequestEvent, *Site) error
	// IsPage optionally identifies missing paths that should render a document.
	// The default accepts HTML navigations and extensionless paths.
	IsPage func(*http.Request) bool
	// AllowMethods restricts which HTTP methods can reach the page handler.
	// Defaults to GET and HEAD.
	AllowMethods []string
	// Observer receives structured decision events across all site domains
	// (isolation, cache, fetch, fallback, and runtime lifecycle) outside locks.
	Observer pbssr.DecisionObserver
}

// Site wraps a core *pbssr.Site with PocketBase-aware helpers.
// Use Close only when managing a Site outside RegisterSite.
type Site struct {
	core         *pbssr.Site
	origin       string
	onError      func(*core.RequestEvent, error)
	fallback     func(*core.RequestEvent, error) error
	observer     pbssr.DecisionObserver
	allowMethods []string
}

// Renderer returns the underlying SSR Renderer. The reference is borrowed from
// this Site; closing or shutting down the Site closes the returned Renderer.
func (s *Site) Renderer() *pbssr.Renderer {
	return s.core.Renderer()
}

// Cache returns the site's ResponseCache, or nil when caching is disabled or in
// dev mode. The reference is borrowed from this Site; closing or shutting down
// the Site closes the returned cache.
func (s *Site) Cache() *pbssr.ResponseCache {
	return s.core.Cache()
}

// Observer returns the site's configured decision observer, if any.
func (s *Site) Observer() pbssr.DecisionObserver {
	if s == nil {
		return nil
	}
	return s.observer
}

// Template reads the current template in development and a fixed copy in production.
func (s *Site) Template() (string, error) {
	return s.core.Template()
}

// ServeShell serves the frontend-built fallback document with Cache-Control: no-store.
func (s *Site) ServeShell(re *core.RequestEvent, status int) error {
	return s.core.ServeShellForRequest(re.Response, re.Request, status)
}

// Fetch applies the site's cache policy, including the render policy's
// isolation and cache settings.
func (s *Site) Fetch(req *http.Request, opts pbssr.FetchOptions) (*http.Response, error) {
	return s.core.Fetch(req, opts)
}

// Close stops new work, cancels cached background work, and starts draining
// renderer resources. It is idempotent.
func (s *Site) Close() error {
	return s.core.Close()
}

// Shutdown stops new work and waits for cached work, dev generation renderers,
// and the underlying Renderer to drain, respecting ctx's deadline. It closes
// only Site-owned disk static roots and never a host-borrowed PublicFS.
func (s *Site) Shutdown(ctx context.Context) error {
	return s.core.Shutdown(ctx)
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

// ServeCachedPage opts a visibility-checked page into the site cache.
// Authenticated requests always bypass shared caching.
func (s *Site) ServeCachedPage(re *core.RequestEvent, opts pbssr.FetchOptions) error {
	return s.servePage(re, opts, true)
}

// ServePage renders an SSR page request, injecting the HTML template into opts.Context,
// forwarding Content-Type on body-bearing methods only, applying Cache/Fallback, and streaming the response.
// PocketBase authentication selects the private branch of pbssr.Auto().
func (s *Site) ServePage(re *core.RequestEvent, opts pbssr.FetchOptions) error {
	return s.servePage(re, opts, false)
}
func (s *Site) servePage(re *core.RequestEvent, opts pbssr.FetchOptions, cached bool) error {
	if pbssr.IsSubrequest(re.Request) {
		return router.NewNotFoundError("", nil)
	}
	if opts.Origin == "" && s.origin == "" {
		opts.Origin = resolveAppOrigin(re.App)
	}

	req := eventRequest(re)
	if cached {
		req = httpcontract.CachedPage.With(req)
	}
	res, committed, err := s.core.RenderPageResponse(re.Response, req, opts)
	if err != nil {
		if committed {
			s.reportPageError(re, err)
			runtime.EmitDecision(requestEventContext(re), s.observer, pbssr.DecisionEvent{
				Event:   pbssr.EventFallbackDecision,
				Outcome: "skipped",
				Reason:  "headers_committed",
				Method:  reqMethod(re.Request),
			})
			return nil
		}
		if handled, fallbackErr := s.tryPageFallback(re, err, "render_error", 0); handled {
			return fallbackErr
		}
		return handleRenderError(re, err, nil)
	}
	if res == nil {
		return nil
	}
	defer res.Body.Close()
	if s.core.ShouldFallback(res) {
		err := &pbssr.PageStatusError{StatusCode: res.StatusCode, ContentType: res.Header.Get("Content-Type")}
		if handled, fallbackErr := s.tryPageFallback(re, err, "status_5xx", res.StatusCode); handled {
			return fallbackErr
		}
	}
	if err := pbssr.WritePageResponse(re.Response, re.Request, res); err != nil {
		s.reportPageError(re, err)
		runtime.EmitDecision(requestEventContext(re), s.observer, pbssr.DecisionEvent{
			Event:   pbssr.EventFallbackDecision,
			Outcome: "skipped",
			Reason:  "headers_committed",
			Method:  reqMethod(re.Request),
		})
	}
	return nil
}

func (s *Site) reportPageError(re *core.RequestEvent, err error) {
	logSSRError(re.App, re.Request, err)
	if s.onError != nil {
		s.onError(re, err)
	}
}

func (s *Site) fallbackDenied(re *core.RequestEvent) bool {
	if re == nil || re.Request == nil || pbssr.IsSubrequest(re.Request) {
		reason := "invalid_request"
		if re != nil && re.Request != nil {
			reason = "subrequest"
		}
		runtime.EmitDecision(requestEventContext(re), s.observer, pbssr.DecisionEvent{
			Event:   pbssr.EventFallbackDecision,
			Outcome: "denied",
			Reason:  reason,
			Method:  reqMethod(reqOf(re)),
		})
		return true
	}
	if _, ok := s.core.SitePath(re.Request); !ok {
		runtime.EmitDecision(requestEventContext(re), s.observer, pbssr.DecisionEvent{
			Event:   pbssr.EventFallbackDecision,
			Outcome: "denied",
			Reason:  "private_path",
			Method:  reqMethod(re.Request),
		})
		return true
	}
	if !s.methodAllowed(re.Request.Method) {
		runtime.EmitDecision(requestEventContext(re), s.observer, pbssr.DecisionEvent{
			Event:   pbssr.EventFallbackDecision,
			Outcome: "skipped",
			Reason:  "method_not_allowed",
			Method:  reqMethod(re.Request),
		})
		return true
	}
	return false
}

func reqOf(re *core.RequestEvent) *http.Request {
	if re == nil {
		return nil
	}
	return re.Request
}

func (s *Site) methodAllowed(method string) bool {
	if len(s.allowMethods) == 0 {
		return method == http.MethodGet || method == http.MethodHead
	}
	for _, allowed := range s.allowMethods {
		if allowed == method {
			return true
		}
	}
	return false
}

func (s *Site) tryPageFallback(re *core.RequestEvent, err error, triggerReason string, upstreamStatus int) (bool, error) {
	s.reportPageError(re, err)
	if re.Written() {
		runtime.EmitDecision(requestEventContext(re), s.observer, pbssr.DecisionEvent{
			Event:   pbssr.EventFallbackDecision,
			Outcome: "skipped",
			Reason:  "headers_committed",
			Method:  reqMethod(re.Request),
		})
		return true, nil
	}
	if s.fallbackDenied(re) {
		return false, nil
	}
	disp := httpcontract.Classify(err, re.Request)
	if disp.Action == httpcontract.ActionIgnoreCanceled {
		runtime.EmitDecision(requestEventContext(re), s.observer, pbssr.DecisionEvent{
			Event:   pbssr.EventFallbackDecision,
			Outcome: "skipped",
			Reason:  disp.DenialReason,
			Method:  reqMethod(re.Request),
		})
		return true, nil
	}
	var apiErr *router.ApiError
	if errors.As(err, &apiErr) {
		runtime.EmitDecision(requestEventContext(re), s.observer, pbssr.DecisionEvent{
			Event:      pbssr.EventFallbackDecision,
			Outcome:    "denied",
			Reason:     apiErrorFallbackReason(apiErr),
			StatusCode: apiErr.Status,
			Method:     reqMethod(re.Request),
		})
		return true, apiErr
	}
	if disp.Action == httpcontract.ActionDeny {
		runtime.EmitDecision(requestEventContext(re), s.observer, pbssr.DecisionEvent{
			Event:      pbssr.EventFallbackDecision,
			Outcome:    "denied",
			Reason:     disp.DenialReason,
			StatusCode: disp.StatusCode,
			Method:     reqMethod(re.Request),
		})
		return false, nil
	}
	if s.fallback != nil {
		runtime.EmitDecision(requestEventContext(re), s.observer, pbssr.DecisionEvent{
			Event:      pbssr.EventFallbackDecision,
			Outcome:    "served",
			Reason:     triggerReason,
			StatusCode: upstreamStatus,
			Method:     reqMethod(re.Request),
		})
		httpcontract.PrivateResponse(re.Response.Header())
		fallbackErr := s.fallback(re, err)
		if fallbackErr != nil && re.Written() {
			s.reportPageError(re, fallbackErr)
			return true, nil
		}
		return true, fallbackErr
	}
	handled, shellErr := s.core.TryServeFallbackShell(re.Response, re.Request)
	if handled && shellErr != nil {
		s.reportPageError(re, shellErr)
	}
	return handled, nil
}

func logSSRError(app core.App, req *http.Request, err error) {
	if app == nil || err == nil {
		return
	}
	if errors.Is(err, context.Canceled) {
		return
	}
	attrs := renderErrorAttrs(app, req, err)
	if errors.Is(err, pbssr.ErrBundleNotFound) || errors.Is(err, fs.ErrNotExist) {
		if app.IsDev() {
			app.Logger().Warn("pbssr bundle not found", attrs...)
		}
		return
	}
	if errors.Is(err, pbssr.ErrBusy) {
		app.Logger().Debug("pbssr renderer busy", attrs...)
		return
	}
	app.Logger().Error("pbssr render failed", attrs...)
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
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		// Keep invalid host configuration visible to the renderer's origin validation.
		return raw
	}
	return u.Scheme + "://" + u.Host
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
		if rcfg.Runtime.Logger == nil && app != nil {
			rcfg.Runtime.Logger = defaultJSLogger(app, "pbssr")
		}

		origin := config.Origin
		if origin == "" {
			origin = config.Handler.Origin
		}
		if origin == "" {
			origin = resolveAppOrigin(app)
		}

		observer := config.Observer
		if observer == nil {
			observer = config.Handler.Observer
		}

		coreSite, err := pbssr.NewSite(pbssr.SiteConfig{
			MountPath:         mount,
			PublicDir:         config.PublicDir,
			PublicFS:          config.PublicFS,
			Dev:               app.IsDev(),
			AllowMissingBuild: config.AllowMissingBuild,

			Renderer:        rcfg,
			Handler:         NewRouterHandler(app, e),
			Cache:           config.Cache,
			Origin:          origin,
			Stream:          config.Handler.Stream,
			FallbackToShell: config.FallbackToShell,
			FallbackOn5xx:   config.Handler.FallbackOn5xx,
			IsPage:          config.IsPage,
			AllowMethods:    config.AllowMethods,
			Observer:        observer,
		})
		if err != nil {
			return err
		}

		allowMethods := config.AllowMethods
		if len(allowMethods) == 0 {
			allowMethods = []string{http.MethodGet, http.MethodHead}
		}
		site := &Site{
			core:         coreSite,
			origin:       origin,
			onError:      config.Handler.OnError,
			fallback:     config.Handler.Fallback,
			observer:     coreSite.Observer(),
			allowMethods: append([]string(nil), allowMethods...),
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
					if err := cache.Purge(event.Context); err != nil {
						app.Logger().Warn("pbssr cache purge", "error", err)
					}
					return nil
				})
			}
		}

		app.OnTerminate().BindFunc(func(event *core.TerminateEvent) error {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := site.Shutdown(ctx); err != nil && app != nil {
				app.Logger().Warn("pbssr site shutdown", "error", err)
			}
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
		var fetchOpts pbssr.FetchOptions
		if opts.Options != nil {
			var err error
			fetchOpts, err = opts.Options(re)
			if err != nil {
				if !re.Written() {
					httpcontract.PrivateResponse(re.Response.Header())
				}
				site.reportPageError(re, err)
				emitOptionsErrorFallback(site.observer, re, err)
				if re.Written() || httpcontract.Classify(err, re.Request).Action == httpcontract.ActionIgnoreCanceled {
					return nil
				}
				return handleRenderError(re, err, nil)
			}
		}
		return site.ServePage(re, fetchOpts)
	}
}
