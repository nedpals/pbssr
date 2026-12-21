# Host with PocketBase

`github.com/nedpals/pbssr/pocketbase` is a separate Go module that adapts `pbssr.Site` and `pbssr/email` to PocketBase's router, request events, record hooks, and lifecycle. It keeps your single PocketBase binary while serving server-rendered HTML and dynamic metadata, with `fetch('/api/...')` running in-process through PocketBase's router and collection rules. It is tested against PocketBase `v0.40.4`; see [GoDoc](https://pkg.go.dev/github.com/nedpals/pbssr/pocketbase) for complete exported types.

For a complete runnable project, see the [PocketBase + React starter](../../examples/pocketbase-react/README.md). It seeds a public `posts` collection, renders list and detail pages with per-record titles and Open Graph tags, and invalidates cached SSR pages through PocketBase record hooks in a single embedded binary.

## Register a managed site (`RegisterSite`)

`RegisterSite` mounts a built frontend on a PocketBase app, reads `dist/server/ssr/pbssr-manifest.json`, serves static files from `dist/client/`, keeps `dist/server/` private, and shuts down the site on `app.OnTerminate()`.

```go
package main

import (
	"log"
	"time"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/fetch"
	pbadapter "github.com/nedpals/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase"
)

func main() {
	app := pocketbase.New()

	allow, err := fetch.AllowRoutes("GET /api/collections/posts/records")
	if err != nil {
		log.Fatal(err)
	}
	cachePages, err := pbssr.AllowCacheRoutes("/posts")
	if err != nil {
		log.Fatal(err)
	}
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicDir:             "./web/dist", // or PublicFS: embeddedDist
		Cache:                 &pbssr.CacheConfig{Allow: cachePages, TTL: 30 * time.Second, StaleWhileRevalidate: 2 * time.Minute},
		InvalidateCollections: []string{"posts"},
		Renderer: pbssr.Config{
			Fetch: fetch.Config{AllowFetch: allow},
		},
		OnReady: func(site *pbadapter.Site) {
			// Retain site to inspect site.Renderer().Stats() or call site.Cache().Purge(ctx).
		},
	})

	if err := app.Start(); err != nil {
		log.Fatal(err)
	}
}
```

How `RegisterSite` integrates with PocketBase:

- **Dev and production behavior:** When `Dev` is derived from `app.IsDev()`, disk builds reload per request and caching is disabled. In production (or with `PublicFS`), the bundle is fixed at startup.
- **Canonical origin:** When no origin is configured, the site uses the scheme and authority of PocketBase's Application URL (before falling back to `TrustedProxy` or `http://127.0.0.1`).
- **In-process API access:** Subrequests route through PocketBase's full router via `NewRouterHandler`, so collection rules and auth middleware still run. You must still grant allowed routes in `Renderer.Fetch.AllowFetch`.
- **Authentication:** `re.Auth != nil` always bypasses shared caching. It selects the fresh `Private` branch under `pbssr.Auto()`. Explicit `pbssr.Pooled()` reuses VMs even for authenticated requests. Configure startup warmup on `pbssr.PoolConfig`.
- **Cache invalidation:** `InvalidateCollections` purges the site's `ResponseCache` after successful record creates, updates, or deletes on the named collections, passing `event.Context` and logging a warning if `Purge` fails so committed DB writes are not rolled back.
- **Burst queuing and logging:** Like `pbssr.NewSite`, `RegisterSite` defaults zero `AcquireTimeout` to `2s` (use `runtime.FailFast` for immediate `503` with `Retry-After: 1`). JavaScript console warnings and errors go to `app.Logger()`.
- **Route registration order:** Register custom PocketBase API routes before calling `RegisterSite`. If an existing route already owns the root `GET` or methodless catch-all, PBSSR logs a warning and skips registering the root site. A conflicting catch-all at a configured `MountPath` returns a startup error.
- **Lifecycle:** `app.OnTerminate()` drains active renders, cache refreshes, and dev generation renderers with a bounded context. `Site.Close()` and `Site.Shutdown(ctx)` are also callable directly; `Renderer()`, `Cache()`, and `StaticFS()` return borrowed references, and closing never closes a caller-supplied `PublicFS`.

## Handle explicit page routes (`SiteConfig.Routes`)

Use `SiteConfig.Routes` for pages that need Go-side policy before rendering. Register routes on the PocketBase router group and wrap each handler with `site.Handle`. Your callback can redirect, call `site.ServeShell`, or return `render(opts)`:

```go
package main

import (
	"github.com/nedpals/pbssr"
	pbadapter "github.com/nedpals/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"
)

func registerLogin(routes *router.RouterGroup[*core.RequestEvent], site *pbadapter.Site) {
	routes.GET("/login", site.Handle(func(re *core.RequestEvent, render pbadapter.RenderPage) error {
		return render(pbssr.FetchOptions{})
	}))
}
```

`site.Handle` rejects private artifact paths and recursive SSR subrequests before calling your handler. `render(opts)` uses the same `ServePage` pipeline as the catch-all, supplying `context.template` and forwarding `Content-Type` on body-bearing methods.

- Use `SiteConfig.Page` for catch-all page checks. Without `Cache.Allow`, catch-all routes bypass the cache.
- For a route outside `Allow`, check access and publication status in the database first. Call `site.ServeCachedPage(re, opts)` for public records or `site.ServePage(re, opts)` for private records the caller may read.
- To run policy across both explicit routes and the catch-all, attach PocketBase middleware to the site group inside `Routes`.
- PocketBase preserves the HTTP status of any `router.ApiError` returned by an `Options` callback or middleware.
- Page fallback (`Fallback`, `FallbackToShell`, `FallbackOn5xx`, `Stream`) and response header merge rules match [`net/http` hosting](net-http.md#page-fallback).

## Mount multiple frontends

Call `RegisterSite` once per build and set `MountPath` for each prefixed frontend. Go routes inside `Routes` are relative to their site's mount prefix, so the same `registerLogin` function works on both sites:

```go
pbadapter.RegisterSite(app, pbadapter.SiteConfig{
	PublicDir: "./main/dist",
	Routes:    registerLogin,
})
pbadapter.RegisterSite(app, pbadapter.SiteConfig{
	MountPath: "/console",
	PublicDir: "./console/dist",
	Routes:    registerLogin,
})
```

| Public URL | Handling |
| --- | --- |
| `/login` | Main site's `/login` handler and SSR bundle |
| `/console/login` | Console site's `/login` handler and SSR bundle |
| `/console/assets/app.js` | Console build's `assets/app.js` |
| `/api/collections/...` | Shared PocketBase API |

Build the console frontend with Vite's `base: '/console/'` and configure its frontend router for that base path. Its SSR entry still sees the full public path (`/console/login`) in `request.url`. Each site gets its own renderer, cache, static root, and fallback shell.

PocketBase reserves `/api` and `/_` (and PBSSR reserves `.vite` and `server`). With `AllowMissingBuild: true`, a missing build directory at a prefixed mount returns `404` under that prefix, while a missing root build skips root site registration.

## Email and low-level adapters

- **PocketBase mailer:** Use `pbadapter.NewMailer` to render `pbssr/email` templates into PocketBase `mailer.Message` values and send through `app.NewMailClient()`. See the [PocketBase mailer recipe](../runtime/email.md#pocketbase-mailer-v0404).
- **`pocketbase.NewRouterHandler(app, e)`:** Lazily builds `e.Router.BuildMux()` once for zero-TCP in-process subrequests.
- **`pocketbase.Handler(renderer, opts)`:** Wraps a `*pbssr.Renderer` for a single PocketBase route with `Origin`, `Options func(*core.RequestEvent) (pbssr.FetchOptions, error)`, `Cache`, `Stream`, `OnError`, `Fallback`, and `FallbackOn5xx`.
- **`pocketbase.BindJSVM(app)`:** `Runtime.OnInitVM` hook that binds `$app` and PocketBase's `jsvm` helpers (`BindCore`, `BindDbx`, `BindSecurity`, `BindApis`, `FieldMapper`) inside SSR VMs. Requires a custom Go executable.
- **`pocketbase.RegisterJSVM(vm, renderer)`:** Exposes `$ssr.fetch(e, opts)`, `$ssr.isSubrequest(e)`, and `$ssr.stats()` inside `pb_hooks/*.pb.js` VMs in a custom Go executable.

## Next steps

- [PocketBase + React starter](../../examples/pocketbase-react/README.md) for a runnable single-binary example with seeded records, SSR pages, metadata, and cache invalidation.
- [Configure `fetch()` and canonical origins](fetch-and-origins.md) for route grants and `TrustedProxy`.
- [Caching, privacy, and VM isolation](caching-and-isolation.md) for `Execution` and `ResponseCache`.
- [Deploy a PBSSR application](../deployment.md) for embedding `dist/` and building static binaries.
