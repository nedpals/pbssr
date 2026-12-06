package pocketbase

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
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
	// FreshVM defaults to FreshOnAuth(re).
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

	opts, err := s.core.PreparePageOptions(re.Request, opts)
	if err != nil {
		return s.handlePageError(re, err)
	}

	res, err := s.Fetch(re.Request, opts)
	if err != nil {
		return s.handlePageError(re, err)
	}
	defer res.Body.Close()

	if s.core.ShouldFallback(res) {
		fbErr := fmt.Errorf("pbssr/pocketbase: SSR returned status %d (%s)", res.StatusCode, res.Header.Get("Content-Type"))
		return s.handlePageError(re, fbErr)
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
			if app != nil {
				app.Logger().Warn("pbssr: RegisterSite skipped because GET /{path...} is already registered; register PBSSR before conflicting catch-all routes")
			}
			return e.Next()
		}

		if config.PublicFS == nil {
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
			Warmup:            config.Warmup,
			Renderer:          rcfg,
			Cache:             config.Cache,
			Origin:            origin,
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
		if config.OnReady != nil {
			config.OnReady(site)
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

		staticFS := site.core.StaticFS()
		var static func(*core.RequestEvent) error
		if staticFS != nil {
			static = apis.Static(staticFS, false)
		}
		e.Router.Any("/{path...}", func(re *core.RequestEvent) error {
			if pbssr.IsSubrequest(re.Request) {
				return router.NewNotFoundError("", nil)
			}
			clean := path.Clean(re.Request.URL.Path)
			if site.core.IsPrivatePath(clean) {
				return router.NewNotFoundError("", nil)
			}
			if staticFS != nil && clean == "/index.html" && (re.Request.Method == http.MethodGet || re.Request.Method == http.MethodHead) {
				re.Response.Header().Set("Cache-Control", site.core.StaticCacheControl("/index.html"))
				return re.FileFS(staticFS, "index.html")
			}

			relative := strings.TrimPrefix(clean, "/")
			if staticFS != nil && relative != "" && fs.ValidPath(relative) {
				if info, statErr := fs.Stat(staticFS, relative); statErr == nil && !info.IsDir() {
					if re.Request.Method != http.MethodGet && re.Request.Method != http.MethodHead {
						return router.NewApiError(http.StatusMethodNotAllowed, http.StatusText(http.StatusMethodNotAllowed), nil)
					}
					if cc := site.core.StaticCacheControl(clean); cc != "" {
						re.Response.Header().Set("Cache-Control", cc)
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
			return site.core.PreparePageOptions(re.Request, fetchOpts)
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
