package pocketbase

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
	"github.com/pocketbase/pocketbase/tools/router"
)

// SiteConfig hosts a built frontend alongside PocketBase's API and admin routes.
type SiteConfig struct {
	// PublicDir defaults to ./pb_public. Server bundles under server/ stay private.
	PublicDir string
	// PublicFS optionally supplies an embed.FS or other build filesystem instead of disk.
	PublicFS fs.FS
	// AllowMissingBuild allows API/static development before the directory or index.html exists.
	AllowMissingBuild bool
	// Renderer overrides bounded site defaults. Source defaults to PublicDir/server/entry-server.cjs.
	// Site subrequest credentials always come from the host, not JavaScript-supplied auth headers.
	Renderer pbssr.Config
	// Cache enables production response caching; development always renders fresh.
	Cache *pbssr.CacheConfig
	// InvalidateCollections purges the site's cache after successful record changes.
	InvalidateCollections []string
	// Handler configures the default page handler. Context must return nil or map[string]any;
	// the site adds its index.html template as context.template automatically.
	Handler HandlerOptions
	// Page overrides document handling for application-specific auth/SEO policy.
	Page func(*core.RequestEvent, *Site) error
	// IsPage optionally identifies missing paths that should render a document.
	// The default accepts HTML navigations and extensionless paths.
	IsPage func(*http.Request) bool
}

// Site owns a renderer, optional cache, and the frontend template's lifecycle.
// Use Fetch with per-request policy; use Close only when managing it outside RegisterSite.
type Site struct {
	renderer      *pbssr.Renderer
	cache         *pbssr.ResponseCache
	files         fs.FS
	template      string
	shell         string
	shellErr      error
	templateErr   error
	templatePath  string
	dev           bool
	privateBundle string
}

// Template reads the current template in development and a fixed copy in production.
func (s *Site) Template() (string, error) {
	if !s.dev {
		return s.template, s.templateErr
	}
	data, err := fs.ReadFile(s.files, s.templatePath)
	return string(data), err
}

// ServeShell serves the frontend-built fallback document without constructing head tags.
func (s *Site) ServeShell(re *core.RequestEvent, status int) error {
	if !s.dev && s.shellErr != nil {
		return s.shellErr
	}
	shell := s.shell
	if s.dev {
		data, err := fs.ReadFile(s.files, "index.html")
		if err != nil {
			return err
		}
		shell = string(data)
	}
	re.Response.Header().Set("Cache-Control", "no-store")
	return re.HTML(status, shell)
}

// Fetch applies the site's cache policy, including FreshVM and BypassCache overrides.
func (s *Site) Fetch(req *http.Request, opts pbssr.FetchOptions) (*http.Response, error) {
	if s.cache != nil {
		return s.cache.Fetch(req, opts)
	}
	return s.renderer.Fetch(req, opts)
}

// Close cancels cached work before releasing renderer resources. It is idempotent.
func (s *Site) Close() error {
	if s.cache != nil {
		_ = s.cache.Close()
	}
	return s.renderer.Close()
}

// RegisterSite installs static/document routing and owns shutdown and cache invalidation.
// Register API routes before this hook. Application policy can override Page while
// retaining bounded rendering, cache lifecycle, and private server artifacts.
func RegisterSite(app core.App, config SiteConfig) {
	if config.PublicDir == "" {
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
		templatePath := "index.html"
		manifest, err := pbssr.LoadBuildManifest(files)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if manifest != nil {
			templatePath = manifest.Template
		}
		template, err := fs.ReadFile(files, templatePath)
		if err != nil && !(config.AllowMissingBuild && errors.Is(err, fs.ErrNotExist)) {
			return fmt.Errorf("pbssr/pocketbase: template %q: %w", templatePath, err)
		}
		templateErr := err
		cfg := config.Renderer
		useManifestEntry := cfg.BundlePath == "" && cfg.BuildDir == "" && cfg.BundleFS == nil && len(cfg.BundleBytes) == 0
		embeddedSource := config.PublicFS != nil && useManifestEntry
		if embeddedSource {
			cfg.BundleFS = files
		}
		if cfg.BuildDir == "" {
			cfg.BuildDir = config.PublicDir
		}
		if cfg.BundlePath == "" {
			if manifest != nil && useManifestEntry {
				if embeddedSource {
					cfg.BundlePath = manifest.Entry
				} else {
					cfg.BundlePath = filepath.Join(config.PublicDir, filepath.FromSlash(manifest.Entry))
				}
			} else if embeddedSource {
				cfg.BundlePath = "server/entry-server.cjs"
			} else {
				cfg.BundlePath = filepath.Join(cfg.BuildDir, "server", "entry-server.cjs")
			}
		}
		if manifest != nil && useManifestEntry && cfg.GlobalName == "" {
			cfg.GlobalName = manifest.GlobalName
		}
		if cfg.Handler == nil {
			cfg.Handler = NewRouterHandler(app, e)
		}
		cfg.FixedBundle = !app.IsDev()
		cfg.HostCredentialsOnly = true
		if cfg.RenderTimeout == 0 {
			cfg.RenderTimeout = 3 * time.Second
		}
		if cfg.MaxConcurrent == 0 {
			cfg.MaxConcurrent = max(2, min(8, runtime.GOMAXPROCS(0)))
		}
		if cfg.PoolSize == 0 {
			cfg.PoolSize = cfg.MaxConcurrent
		}
		if cfg.MaxRendersPerVM == 0 {
			cfg.MaxRendersPerVM = 500
		}
		if cfg.MaxIdleTime == 0 {
			cfg.MaxIdleTime = 5 * time.Minute
		}
		if cfg.MaxFetchResponseBytes == 0 {
			cfg.MaxFetchResponseBytes = 8 << 20
		}
		if cfg.MaxResponseBodyBytes == 0 {
			cfg.MaxResponseBodyBytes = 8 << 20
		}
		if cfg.MaxFetchCount == 0 {
			cfg.MaxFetchCount = 32
		}
		shell, shellErr := fs.ReadFile(files, "index.html")
		site := &Site{shell: string(shell), shellErr: shellErr, renderer: pbssr.New(cfg), files: files, template: string(template), templateErr: templateErr, templatePath: templatePath, dev: app.IsDev()}
		if embeddedSource {
			site.privateBundle = cfg.BundlePath
		}
		if relative, err := filepath.Rel(config.PublicDir, cfg.BundlePath); err == nil && fs.ValidPath(filepath.ToSlash(relative)) {
			site.privateBundle = filepath.ToSlash(relative)
		}
		if config.Cache != nil && !app.IsDev() {
			site.cache = pbssr.NewResponseCache(site.renderer, *config.Cache)
		}
		if site.cache != nil && len(config.InvalidateCollections) > 0 {
			for _, bind := range []func(...string) *hook.TaggedHook[*core.RecordEvent]{app.OnRecordAfterCreateSuccess, app.OnRecordAfterUpdateSuccess, app.OnRecordAfterDeleteSuccess} {
				bind(config.InvalidateCollections...).BindFunc(func(event *core.RecordEvent) error {
					if err := event.Next(); err != nil {
						return err
					}
					site.cache.Purge()
					return nil
				})
			}
		}
		app.OnTerminate().BindFunc(func(event *core.TerminateEvent) error { _ = site.Close(); return event.Next() })
		options := config.Handler
		options.Cache = site.cache
		if options.RequestHeaders == nil {
			options.RequestHeaders = func(re *core.RequestEvent) http.Header {
				if value := re.Request.Header.Get("Content-Type"); value != "" {
					return http.Header{"Content-Type": {value}}
				}
				return nil
			}
		}
		if options.FreshVMFunc == nil {
			options.FreshVMFunc = FreshOnAuth
		}
		if options.Context == nil && options.CachePartition == nil {
			options.CachePartition = func(*core.RequestEvent) string { return "site-template" }
		}
		originalContext := options.Context
		options.Context = func(re *core.RequestEvent) (any, error) {
			template, err := site.Template()
			if err != nil {
				return nil, err
			}
			context := map[string]any{"template": template}
			if originalContext != nil {
				data, err := originalContext(re)
				if err != nil {
					return nil, err
				}
				if data != nil {
					fields, ok := data.(map[string]any)
					if !ok {
						return nil, errors.New("pbssr/pocketbase: site Context must return map[string]any")
					}
					for key, value := range fields {
						if key != "template" {
							context[key] = value
						}
					}
				}
			}
			return context, nil
		}
		defaultPage := Handler(site.renderer, options)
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
			if re.Request.Method != http.MethodGet && re.Request.Method != http.MethodHead {
				if config.IsPage != nil && !config.IsPage(re.Request) {
					return router.NewNotFoundError("", nil)
				}
				return page(re)
			}
			if clean == "/"+site.templatePath {
				re.Response.Header().Set("Cache-Control", "no-cache")
				return re.FileFS(files, site.templatePath)
			}
			_, statErr := fs.Stat(files, relative)
			isPage := strings.Contains(re.Request.Header.Get("Accept"), "text/html") || !strings.Contains(path.Base(clean), ".")
			if config.IsPage != nil {
				isPage = config.IsPage(re.Request)
			}
			if clean == "/" || (errors.Is(statErr, fs.ErrNotExist) && isPage) {
				return page(re)
			}
			switch {
			case clean == "/sw.js" || clean == "/manifest.webmanifest":
				re.Response.Header().Set("Cache-Control", "no-cache")
			case strings.HasPrefix(clean, "/assets/"):
				re.Response.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			return static(re)
		})
		return e.Next()
	})
}
