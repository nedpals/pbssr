# Host with `net/http`

Use `pbssr.NewSite` to serve a complete frontend build (static assets, SSR pages, and optional fallback shell), or `pbssr.Handler` to add SSR to a single route prefix in an existing Go server. Exported struct fields and defaults are documented in [GoDoc](https://pkg.go.dev/github.com/nedpals/pbssr).

## Serve a full site (`pbssr.NewSite`)

`pbssr.NewSite` reads the split `dist/` layout produced by `pbssr/vite`, serves public assets from `dist/client/`, keeps `dist/server/` private, and routes page requests to the SSR renderer.

```go
allow, err := fetch.AllowRoutes("GET /api/posts")
if err != nil {
	log.Fatal(err)
}

site, err := pbssr.NewSite(pbssr.SiteConfig{
	PublicDir:    "./web/dist", // or PublicFS: embeddedDist
	Dev:          devMode,
	Origin:       "https://example.com",
	Handler:      apiMux,
	Renderer:     pbssr.Config{Fetch: fetch.Config{AllowFetch: allow}},
	Stream:       false, // set true to stream ReadableStream chunks (bypasses Cache)
	Cache:        &pbssr.CacheConfig{TTL: 30 * time.Second, StaleWhileRevalidate: 2 * time.Minute},
	Options: func(r *http.Request) (pbssr.FetchOptions, error) {
		// Opt public routes into caching; omit or return pbssr.Private for private routes.
		return pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}}, nil
	},
	AllowMethods: []string{"GET", "HEAD"}, // add "POST" for native HTML form actions
})
if err != nil {
	log.Fatal(err)
}
defer site.Close()

mux.Handle("/", site)
```

Key behaviors of `Site`:

- **In-process API target:** `SiteConfig.Handler` provides the default target for in-process `fetch()` calls when `Renderer.Fetch.Handler` is unset. Route grants in `AllowFetch` are still required.
- **Fresh VMs and private by default:** Page renders default to `Visibility: pbssr.Auto` (private, cache bypassed, fresh VM). Configuring `SiteConfig.Cache` allocates a cache, and routes only use it when `Options` (or `site.Handle`) returns `Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}`. Set `SiteConfig.Warmup` only when pre-warming pooled VMs for audited public routes that also set `IsolationAllowPooled`.
- **Burst queuing:** When `Renderer.Runtime.AcquireTimeout` is zero, `NewSite` defaults it to `2s` (bounded by the request context and `RenderTimeout`) so brief bursts wait for a render slot instead of failing immediately. Set `AcquireTimeout: runtime.FailFast` (`-1`) to return HTTP `503` with `Retry-After: 1` immediately when all slots are busy.
- **Streaming:** Setting `Stream: true` flushes `ReadableStream` chunks incrementally through `Renderer.ServeFetch` and bypasses `ResponseCache`. Stream errors before headers commit can run the configured fallback; post-commit errors are reported through `OnError`.
- **Development logging:** When `Dev: true` and `OnError` is `nil`, `Site` logs SSR errors through `Runtime.Logger` (or `slog.Default()`).
- **Static asset defaults:** `/index.html`, `/sw.js`, and `/manifest.webmanifest` are served with `Cache-Control: no-cache`. `/assets/*` is served with `Cache-Control: public, max-age=31536000, immutable`. Directory paths in `StaticFS` fall through to SSR so they do not shadow frontend routes.
- **Lifecycle and ownership:** `Renderer()`, `Cache()`, and `StaticFS()` return borrowed references. `Close()` rejects new work and starts draining resources; `Shutdown(ctx)` waits for in-flight renders, cache background refreshes, and dev generation renderers within `ctx`'s deadline. Closing a `Site` closes only a site-owned disk static root, never a caller-supplied `PublicFS`. Both `Close` and `Shutdown` are idempotent; call `Shutdown` again with a fresh context if a deadline expires.

## Mount under a prefix in an existing Go app

When an existing server should host a complete frontend under a prefix such as `/console`, build the frontend with Vite's matching `base` and pass `MountPath` to `NewSite`:

```ts
// console/vite.config.ts
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr } from 'pbssr/vite';

export default defineConfig({
  base: '/console/',
  plugins: [react(), pbssr()],
});
```

```go
package app

import (
	"net/http"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/fetch"
)

func mountConsole(mux *http.ServeMux, api http.Handler) (*pbssr.Site, error) {
	allow, err := fetch.AllowRoutes("GET /api/console/summary")
	if err != nil {
		return nil, err
	}
	console, err := pbssr.NewSite(pbssr.SiteConfig{
		MountPath: "/console",
		PublicDir: "./console/dist",
		Origin:    "https://example.com",
		Handler:   api,
		Renderer: pbssr.Config{
			Fetch: fetch.Config{AllowFetch: allow},
		},
	})
	if err != nil {
		return nil, err
	}
	mux.Handle("/console/", console)
	return console, nil
}
```

PBSSR resolves `/console/assets/app.js` as `assets/app.js` inside the console build, while passing the full public URL (such as `https://example.com/console/settings`) in `request.url`. The console SSR entry can still fetch `/api/console/summary` at the origin root. Create one `Site` per frontend build and close each one on shutdown. See [multiple mounts](../deployment.md#5-multiple-mounts) for wiring multiple builds together.

## Handle specific page routes in Go (`site.Handle`)

Register `site` as the catch-all and use `site.Handle` on routes that need Go-side headers, auth checks, or per-route render policies before rendering. The callback can write its own response (such as a redirect) or call `render(opts)`:

```go
mux.Handle("GET /login", site.Handle(func(w http.ResponseWriter, r *http.Request, render pbssr.RenderPage) {
	w.Header().Set("Cache-Control", "no-store")
	_ = render(pbssr.FetchOptions{
		Policy: pbssr.RenderPolicy{Cache: pbssr.CachePolicyBypass},
	})
}))
```

Use the full public path prefix (for example `"GET /console/login"`) when registering explicit routes on a plain `http.ServeMux`.

## Single-route adapter (`pbssr.Handler`)

Use `pbssr.Handler` when your application already serves its own static files and needs SSR on one route prefix. `pbssr.Handler` does not serve static files or inject a template automatically; pass `context.template` in `Options` or return a complete HTML `Response` from the bundle.

```go
package app

import (
	"io/fs"
	"log"
	"net/http"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/fetch"
	"github.com/nedpals/pbssr/runtime"
)

func mountPages(mux *http.ServeMux, distFS fs.FS, api http.Handler, template string, cache *pbssr.ResponseCache) (*pbssr.Renderer, error) {
	allow, err := fetch.AllowRoutes("GET /api/summary")
	if err != nil {
		return nil, err
	}
	renderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFS(distFS, "server/ssr/entry-server.cjs"),
		},
		Fetch: fetch.Config{Handler: api, AllowFetch: allow},
	})
	mux.Handle("/pages/", pbssr.Handler(renderer, pbssr.HandlerOptions{
		Origin:        "https://example.com",
		Cache:         cache,
		Stream:        false, // set true to stream ReadableStream chunks incrementally (bypasses Cache)
		FallbackOn5xx: true,  // route buffered 5xx SSR responses through OnError and Fallback
		Options: func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{
				Policy:  pbssr.RenderPolicy{Visibility: pbssr.Private},
				Context: map[string]any{"template": template},
			}, nil
		},
		OnError: func(req *http.Request, err error) {
			log.Printf("SSR %s: %v", req.URL.Path, err)
		},
	}))
	return renderer, nil
}
```

Keep the server bundle and its source maps outside any directory served as public static files.

## Page fallback

By default, `Site` and `Handler` preserve the status, headers, and body of every valid SSR response and return generic redacted HTTP errors on render failures. Errors from an `Options` callback go to the adapter's error path; authorize requests in host middleware or in the page handler before rendering.

Configure `Fallback` in `SiteConfig`, `HandlerOptions`, or `pocketbase.SiteConfig.Handler` to handle pre-commit render failures. To serve the built `index.html` automatically on `GET` and `HEAD` when rendering fails, set `FallbackToShell: true` on `SiteConfig`. A custom `Fallback` callback takes precedence over the built-in shell. The built-in shell responds with HTTP `200` and `Cache-Control: no-store` (or a tighter host policy) and adds `X-PBSSR-Fallback: 1` when `Dev: true`.

In buffered mode, set `FallbackOn5xx: true` (default `false`) to also route buffered `5xx` SSR responses through `OnError` and `Fallback`. The callback receives a `*pbssr.PageStatusError`. Intentional `2xx` JSON, text, or XML responses always pass through unchanged. `Options` errors, authorization denials, disallowed methods, private artifact paths, and client cancellations never invoke fallback. Streaming sends the SSR status directly; once headers commit, adapters report later failures without writing a fallback.

Call `site.ServeShell` directly on deliberate SPA routes with the status code you want. The static `/index.html` route remains available for PWA precaching.

## Response header ownership

Frontend entries can set headers on their returned `Response` (or on the `headers` field of a page object returned to `createRequestHandler`):

```ts
export default function fetch() {
  return new Response('<!doctype html><title>Preview</title><main>Preview</main>', {
    headers: {
      'Content-Type': 'text/html; charset=utf-8',
      'X-Robots-Tag': 'noindex',
    },
  });
}
```

Set host headers on `http.ResponseWriter` (or `re.Response.Header()` in PocketBase) before rendering. Both the `net/http` and PocketBase adapters apply the same merge rules to buffered and streamed responses:

| Header | Result |
| --- | --- |
| Browser security and access-control headers | Host values take precedence when present, including CSP, HSTS, frame restrictions, referrer policy, permissions policy, and cross-origin policies. |
| `Cache-Control` | Private renders use `private, no-store`. When host and frontend policies differ on public responses, PBSSR keeps the tighter freshness bound for simple policies and falls back to a non-storable policy when they conflict. |
| `Vary` | Field names merge case-insensitively; `*` takes precedence over individual field names. |
| `Set-Cookie` | Distinct values are preserved on separate lines, host values first. |
| Connection and trailer fields | The Go host owns hop-by-hop headers, fields listed in `Connection`, and trailers; frontend values for these are discarded. |
| `Content-Length` | Derived for buffered bodies (including fixed-size `HEAD` responses). Streams use Go's framing. `HEAD`, `204`, `205`, and `304` send no body. |
| Other headers | Valid frontend values replace existing values for the same field. |

PBSSR discards frontend headers with invalid names or values. When writing a custom buffered adapter, pass the result of `Renderer.Fetch` to `pbssr.WritePageResponse(w, req, res)` and close `res.Body` in the caller. Middleware that writes before calling a renderer can implement `Written() bool` on its response writer so PBSSR detects prior commitment.

The outgoing `Cache-Control` header governs HTTP caching. To bypass PBSSR's in-memory response cache for a request, set `Policy.Cache: pbssr.CachePolicyBypass` as described in [caching and isolation](caching-and-isolation.md).

## Next steps

- [Configure `fetch()` and canonical origins](fetch-and-origins.md) for route grants, outbound calls, and `TrustedProxy`.
- [Caching, privacy, and VM isolation](caching-and-isolation.md) to configure `ResponseCache` and `RenderPolicy`.
- [Limits, deadlines, and HTTP errors](../runtime/limits-and-errors.md) for the complete error-to-status table and server timeouts.
