# pbssr

`pbssr` executes trusted JavaScript server-rendering bundles inside [Goja](https://github.com/dop251/goja) with no external Node.js process. The core Go module depends only on Goja, `golang.org/x/text` (already required by Goja), and the Go standard library.

## Try it without React, Node, or a bundler

```sh
cd pbssr/examples/vanilla
go run . -dev
```

Open <http://localhost:8080>, edit the JavaScript or HTML, and refresh to execute it
in Goja. The [vanilla starter](examples/vanilla/README.md) includes a Go API, native
forms, private server assets, and an embedded production executable.

See [Compatibility and integration paths](COMPATIBILITY.md) for framework evidence,
runtime limits, cache/isolation policy, and the remaining work toward turnkey setup.

## Layout

```text
pbssr/
├── context.go, renderer.go, http.go, fetch.go   # bounded VM pool, parallel fetch(), ServeFetch streaming
├── url.go, webapi.go, webapi_shims.go           # Web Platform APIs, Web Streams, Blob/File, structuredClone
├── intl.go, crypto.go, cache.go                 # Go-backed Intl + IANA TZ, crypto.subtle, ResponseCache
├── nodejs/                                      # optional goja_nodejs adapter (Buffer, require, util, url, console)
├── pocketbase/                                  # PocketBase OnServe handler, direct $app binding, pb_hooks bridge
├── js/                                          # one npm package: server/client/react/react-server/vite subpaths
├── js-test/                                     # browser hydration and Vite-to-Goja integration tests
└── examples/ssr-fixtures/                       # Bundled React 19, Preact, and Vue 3 integration tests
```

## Quick start (standalone Go)

Create a renderer pointing at an IIFE bundle (on disk, in an `fs.FS` such as `embed.FS`, or in memory via `BundleBytes`), wire your `http.Handler` for same-origin `fetch()` subrequests, and call `Fetch` (buffered) or `ServeFetch` (incremental chunked streaming):

```go
renderer := pbssr.New(pbssr.Config{
	BuildDir:    "dist",
	FixedBundle: true,
	Handler:     apiMux,
})
defer renderer.Close()

if err := renderer.Warmup(ctx, 2); err != nil {
	return err // fail startup when the bundle cannot initialize
}

// Buffered response (inspect status/headers or wrap in ResponseCache):
res, err := renderer.Fetch(req, pbssr.FetchOptions{
	Origin:            "https://example.com",
	Context:           map[string]any{"template": htmlTemplate},
	SubrequestHeaders: forwardCookies,
	FreshVM:           isAuthenticated, // optional single-use VM isolation
})

// Or stream ReadableStream chunks incrementally to http.ResponseWriter:
err = renderer.ServeFetch(w, req, pbssr.FetchOptions{
	Origin: "https://example.com",
})
```

`pbssr.New` is production-safe by default: `RenderTimeout` (`3s`), `MaxConcurrent` (`max(2, min(8, GOMAXPROCS))`), `PoolSize` (`MaxConcurrent`), `MaxRendersPerVM` (`500`), `MaxIdleTime` (`5m`), `MaxFetchCount` (`32`), `MaxFetchResponseBytes` (`8 MiB`), `MaxRequestBodyBytes` (`1 MiB`), `MaxResponseBodyBytes` (`8 MiB`), and `AllowJSCredentials: false`. Pass negative values to opt out of numeric limits to unlimited.

Always check `err` before writing the HTTP response and close `res.Body` when done. Missing bundles return `pbssr.ErrBundleNotFound`, exhausted concurrency slots return `pbssr.ErrBusy`, closed renderers return `pbssr.ErrClosed`, and oversized payloads return `pbssr.ErrRequestBodyTooLarge` or `pbssr.ErrResponseBodyTooLarge`.

## Mounting a Go HTTP route or full `net/http` site

Use `Handler` to add one SSR route to an existing `net/http` application, or `pbssr.NewSite(pbssr.SiteConfig{...})` for a complete framework-agnostic `http.Handler` that serves static assets, SSR pages, and `index.html` shell fallback. Keep APIs and static assets on separate routes when using `Handler`; both adapters prevent recursive SSR subrequests.

```go
mux.Handle("/pages/", pbssr.Handler(renderer, pbssr.HandlerOptions{
    Origin: "https://example.com",
    Options: func(req *http.Request) (pbssr.FetchOptions, error) {
        return pbssr.FetchOptions{Context: map[string]string{"siteName": "Example"}}, nil
    },
    OnError: func(req *http.Request, err error) { log.Printf("SSR %s: %v", req.URL.Path, err) },
}))

site, err := pbssr.NewSite(pbssr.SiteConfig{
    PublicDir: "dist",
    Origin:    "https://example.com",
    Renderer:  pbssr.Config{Handler: apiMux},
})
```

`Site` exposes `ServeHTTP`, `ServePage`, `ServeShell`, `Fetch`, `Template`, `Renderer`, `Cache`, and `Close`, and reads `server/pbssr-manifest.json` automatically. For `Handler`, `Stream: true` flushes chunks and bypasses `Cache`. `Fallback` handles failures only before headers are sent; `OnError` also observes failures after a stream commits.
The default error handler hides JavaScript stacks and returns 503 for unavailable
bundles/capacity, 413 for oversized requests, and 504 for render deadlines.

## Caching and singleflight

Wrap any `Renderer` in `pbssr.ResponseCache` to coalesce concurrent requests for the same URL and serve cached public responses straight from memory:

```go
cache := pbssr.NewResponseCache(renderer, pbssr.CacheConfig{
	TTL:                  30 * time.Second,
	StaleWhileRevalidate: 2 * time.Minute,
	MaxEntries:           1000,
	MaxBytes:             64 << 20,
})
defer cache.Close()

res, status, err := cache.FetchWithStatus(req, opts)
```

By default, `ResponseCache` caches only anonymous `GET` and `HEAD` requests (bypassing requests with `Cookie`, `Authorization`, `RequestHeaders`, or `SubrequestHeaders`) and skips responses with `Set-Cookie`, `Cache-Control: no-store`, `Cache-Control: no-cache`, `Cache-Control: private`, or `Vary: *`. Requests with `FreshVM`, `BypassCache`, or a per-request `Handler` bypass the default cache. Context-bearing requests also bypass it unless `CachePartition` explicitly identifies shared public render inputs. Use a distinct partition for each tenant, locale, or build variant; never put personalized context in a shared public partition. `BypassCache` and `FreshVM` also bypass custom cache keys and request coalescing.

## JavaScript bundle contract

Package the server entry and its dependencies into a single IIFE assigned to `globalThis.__PB_SSR__` (configurable via `Config.GlobalName`) targeting `es2020`. The bundle may export a default request-handler function, a default object with a `fetch` method, or a named `fetch` function. Existing framework request handlers can own the entire `Response`:

```ts
export default {
  async fetch(request: Request, context: { template: string }) {
    const url = new URL(request.url);
    const [posts, stats] = await Promise.all([
      fetch('/api/posts').then((r) => r.json()),
      fetch('/api/stats').then((r) => r.json()),
    ]);
    return new Response(`<h1>${url.pathname} (${posts.items.length}/${stats.total})</h1>`, {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' },
    });
  },
};
```

In-process `fetch()` dispatches on Go goroutines, so `Promise.all` runs same-origin subrequests concurrently while Goja stays single-threaded. `Fetch` and `ServeFetch` support `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE`, and `OPTIONS`, bounded request bodies (default 1 MiB), binary and UTF-8 `Response` bodies, and `ReadableStream` responses (including React 19 `renderToReadableStream` with `<Suspense>`).

Incoming `req.Header` values are never exposed to JavaScript automatically. Pass `FetchOptions.RequestHeaders` to expose selected headers on the JS `Request` and `FetchOptions.SubrequestHeaders` to forward headers (such as an auth cookie) to in-process `fetch()` calls.

## PocketBase integration

For a frontend using `pbssr/server`, the complete hosting setup can be:

```go
app := pocketbase.New()
pbadapter.RegisterSite(app, pbadapter.SiteConfig{
    PublicDir: "./web/dist",
})
if err := app.Start(); err != nil { log.Fatal(err) }
```

The Vite plugin writes a minimal `server/pbssr-manifest.json` (`version`, `entry`, `globalName`, `template`). `RegisterSite` reads it automatically, so those paths do not have to be repeated in Go and no separate `server/template.html` or `.vite/` manifest is required. Existing builds without a descriptor retain the legacy defaults.
Set `PublicFS` to an `embed.FS` rooted at the built output to host the template,
client assets, descriptor, and JS bundle entirely inside the Go executable. Disk
paths and a separate runtime frontend directory are then unnecessary.

`RegisterSite` owns bounded renderer configuration, in-process API routing, static
files, private server artifacts, the `index.html` template (`context.template`),
and shutdown. By default, `Origin` falls back to `app.Settings().Meta.AppURL`, `Renderer.Logger` forwards `error`/`warn` to `app.Logger()`, `AllowMethods` defaults to `GET` and `HEAD`, and `Fallback` serves `site.ServeShell(re, 200)` (including on 5xx or non-HTML 2xx responses via `FallbackOn5xx`). Development reloads the bundle/template and disables response caching; production keeps them fixed. Optional `Cache` and `InvalidateCollections` configure cache lifecycle; the default template-only context can be publicly cached, while custom context needs an explicit partition. Authenticated request events use fresh VMs by default (`FreshOnAuth`). `AllowMissingBuild` allows API/static development before a full build.

Use `Page` for application-specific auth/SEO decisions with `site.ServePage(re, opts)` (or `site.ServeShell` / `site.Fetch`) to retain the shared template injection, cache, and isolation policy. `Handler.Options` may return custom `pbssr.FetchOptions`; `ServePage` inserts its own template when `Context` does not already set one. `IsPage` can customize document route detection.
`/api`, `/_`, `/server`, `.vite`, and the configured server bundle/sourcemap are protected
from the static frontend handler. Existing API routes remain on PocketBase's router.

For custom integration at a lower level:

The `pbssr/pocketbase` sub-module integrates `pbssr` with PocketBase in three ways without adding PocketBase to the core `pbssr` dependency tree:

1. In-process `OnServe` SSR handler using `pocketbase.NewRouterHandler(app, e)` and `pocketbase.Handler(renderer, opts)` with automatic `pbssr.IsSubrequest` recursion protection, `Options func(*core.RequestEvent) (pbssr.FetchOptions, error)`, optional `Cache`, `Stream`, `OnError`, `Fallback`, `FallbackOn5xx`, and `pocketbase.FreshOnAuth(re)` to isolate authenticated requests in a single-use VM.
2. Direct PocketBase Goja bindings inside SSR VMs via `Config.OnInitVM: pocketbase.BindJSVM(app)`, which attaches `$app`, `jsvm.BindCore`, `jsvm.BindDbx`, `jsvm.BindSecurity`, `jsvm.BindApis`, and `jsvm.FieldMapper{}` so bundles can query collections in-process without HTTP serialization.
3. Calling `pbssr` from `pb_hooks/*.pb.js` via `pocketbase.RegisterJSVM(vm, renderer)` inside `jsvm.Config.OnInit`, exposing `$ssr.fetch(e, opts)`, `$ssr.isSubrequest(e)`, and `$ssr.stats()`.

```go
app.OnServe().BindFunc(func(e *core.ServeEvent) error {
	renderer := pbssr.New(pbssr.Config{
		BuildDir:    publicDir,
		FixedBundle: !app.IsDev(),
		Handler:     pbadapter.NewRouterHandler(app, e),
		OnInitVM:    pbadapter.BindJSVM(app),
	})
	cache := pbssr.NewResponseCache(renderer, pbssr.CacheConfig{
		TTL:                  30 * time.Second,
		StaleWhileRevalidate: 2 * time.Minute,
	})
	e.Router.GET("/pages/{path...}", pbadapter.Handler(renderer, pbadapter.HandlerOptions{
		Origin: os.Getenv("PUBLIC_ORIGIN"),
		Cache:  cache,
		Options: func(re *core.RequestEvent) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{FreshVM: pbadapter.FreshOnAuth(re)}, nil
		},
		Fallback: serveSPAShell,
	}))
	return e.Next()
})
```

## Optional `goja_nodejs` integration

The `pbssr/nodejs` sub-module wraps [goja_nodejs](https://github.com/dop251/goja_nodejs) as an `OnInitVM` hook while keeping `goja_nodejs` out of the core `pbssr` module:

```go
renderer := pbssr.New(pbssr.Config{
	BundleFS:   bundleFS,
	BundlePath: "server/entry-server.cjs",
	OnInitVM: nodejs.Chain(
		nodejs.Init(nodejs.Options{
			FS:  bundleFS, // omit to disable filesystem require() completely
			Env: map[string]string{"PUBLIC_APP_NAME": "MyApp"},
		}),
		pbadapter.BindJSVM(app),
	),
})
```

By default, `nodejs.Init` shares a single mutex-safe `require.Registry` across pooled VMs, enables global `Buffer` plus `require("buffer")`, `require("util")`, and `require("url")` (including `node:` prefixes), denies arbitrary host filesystem reads unless `Options.FS` or `Options.SourceLoader` is set, and keeps `pbssr`'s `URL`/`URLSearchParams`, `console`, non-blocking timers, and sandboxed `process.env` intact. `goja_nodejs/process` (which exposes host `os.Environ()`) and `goja_nodejs/eventloop` (which owns its own Goja runtime and blocks on non-zero timers) are intentionally not enabled.

## Vite plugin

`pbssr/vite` from the single root npm package provides dev SSR middleware (`devSsr: true` by default via `configureServer`), sets `process.env.NODE_ENV` from the Vite mode, emits the Goja-compatible IIFE SSR bundle alongside the client build, and detects Vite 5-7 (`rollupOptions`) vs Vite 8 (`rolldownOptions`) automatically:

```ts
import { pbssr } from 'pbssr/vite';

export default defineConfig({
  plugins: [
    pbssr({
      entry: 'src/entry-server.tsx',
      clientOnlyPackages: ['mapbox-gl'],
      clientStubs: {
        'browser-sdk': 'export const init = () => {}; export default {};',
      },
    }),
  ],
});
```

## Shared document and hydration helpers

The root npm package is `pbssr`. Use one version for all JavaScript integration:
`pbssr/vite`, `pbssr/server`, `pbssr/client`, `pbssr/react`, and `pbssr/react-server`.
Vite and React are optional peers loaded only through their subpaths. The Go host
remains a Go module; the old separate JS package directories have been consolidated.


[`pbssr`](WEB.md) assembles documents, serializes bootstrap data safely,
extracts hoisted head tags, and coordinates browser mounting. Its server/client
entries have no framework dependency. The optional React adapter selects hydration
or client rendering after application state preparation, then notifies the app
when the root commits. Place App uses it while retaining auth/router/query policy.

## Check a built bundle in Goja

From `pbssr/`, smoke-test a trusted bundle before deployment:

```sh
go run ./cmd/pbssr-check -dir /absolute/path/to/dist -url https://example.com/health
# Or specify explicit paths:
go run ./cmd/pbssr-check -bundle /absolute/path/to/dist/server/entry-server.cjs -template /absolute/path/to/dist/index.html -url https://example.com/health
```

With `-dir`, `pbssr-check` reads `server/pbssr-manifest.json` automatically (falling back to `server/entry-server.cjs` and `index.html`) and passes the loaded HTML as `context.template`. It executes a GET request, checks that the entry returns a real `Response`, and expects HTTP 200 within three seconds. Use `-status` or `-timeout` to override those checks. It provides no backend handler; choose a self-contained health route. Apps needing backend data should use integration tests with their actual Go handler. Vite plugin tests use this command to execute their built bundle in Goja.

## Benchmarks and memory

Measured on Apple M3 (`go test -bench=. -benchmem -benchtime=200ms ./...`):

| Benchmark | Time / op | Alloc / op | Allocs / op |
| --- | ---: | ---: | ---: |
| `BenchmarkReact19CachedHit` (`ResponseCache` hit) | 395 ns | 672 B | 8 |
| `BenchmarkRenderParallel` (parallel pool, minimal bundle) | 4.3 µs | 10.6 KiB | 318 |
| `BenchmarkRenderWarmPool` (minimal bundle) | 12.9 µs | 11.9 KiB | 342 |
| `BenchmarkServeFetchStreaming` (incremental `ServeFetch`) | 85.0 µs | 97.1 KiB | 1,446 |
| `BenchmarkFetchStreamingResponse` (buffered `ReadableStream`) | 93.5 µs | 106.1 KiB | 1,619 |
| `BenchmarkFetchDocumentWarmPool` (with subrequest) | 101.2 µs | 103.9 KiB | 1,532 |
| `BenchmarkFetchParallelSubrequests` (3 concurrent subrequests) | 132.8 µs | 137.8 KiB | 2,010 |
| `BenchmarkColdVMInit` (fresh VM + Web APIs + `Intl`) | 195.8 µs | 388.6 KiB | 5,210 |
| `BenchmarkPreactRenderWarm` (Preact 10 + `fetch`) | 274.1 µs | 240.6 KiB | 3,563 |
| `BenchmarkReact19RenderToStringWarm` (React 19 + `fetch`) | 364.0 µs | 302.0 KiB | 3,781 |
| `BenchmarkReact19RenderToReadableStreamWarm` (React 19 `<Suspense>` + `use()`) | 604.8 µs | 498.8 KiB | 7,894 |
| `BenchmarkReact19ServeFetchStreamingWarm` (React 19 incremental streaming) | 692.7 µs | 541.9 KiB | 9,583 |

Measured Go heap footprint for the React 19 `renderToString` fixture (`TestReact19MemoryPerVMAndSustainedLoad`): 4 warm pooled VMs added 5.78 MiB of `HeapAlloc` (1.45 MiB per VM), remaining flat at 7.40 MiB after 480 renders and 8 VM recycles (`MaxRendersPerVM: 50`). Larger application bundles with routers and rich-text editors will take proportionally more RAM per pooled VM.

## Running tests

Run every module, plugin, and framework fixture from a checkout with Go 1.27+
(the PocketBase adapter requires it), Node 24, and pnpm 11.9.0:

```sh
./pbssr/scripts/check.sh
```

CI runs the Go race detector, required React/Preact/Vue fixtures, and Vite 5–8
builds whose output is executed in Goja. `PBSSR_REQUIRE_FIXTURES=1` makes missing
fixture dependencies fail instead of silently skipping integration tests. The
pnpm workspaces explicitly allow esbuild's install script.

For individual checks:


```bash
cd pbssr && go test -race ./...
cd pbssr/nodejs && go test -race ./...
cd pbssr/pocketbase && go test -race ./...
cd pbssr && pnpm install && pnpm run typecheck && pnpm test
cd pbssr/examples/ssr-fixtures && pnpm install && pnpm run build && go test -race ./...
```

See [ARCHITECTURE.md](ARCHITECTURE.md) for the audit of the original `place-app/server/pbssr` prototype, design trade-offs, and remaining Goja limits.
