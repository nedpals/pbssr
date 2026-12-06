# pbssr documentation

Reference guide for **pbssr** (Peanut Butter Sandwich Spread Renderer, aka PocketBase SSR).

## Contents

1. [How pbssr works](#how-pbssr-works)
2. [Go runtime API](#go-runtime-api)
3. [fetch() routing, outbound transport, and security](#fetch-routing-outbound-transport-and-security)
4. [Web Platform, Streams, and optional Node APIs](#web-platform-streams-and-optional-node-apis)
5. [Hosting sites with net/http](#hosting-sites-with-nethttp)
6. [Caching and singleflight](#caching-and-singleflight)
7. [PocketBase integration](#pocketbase-integration)
8. [JavaScript and Vite integration](#javascript-and-vite-integration)
9. [Selective SSR and PWA integration](#selective-ssr-and-pwa-integration)
10. [Deterministic hydration](#deterministic-hydration)
11. [Checking bundles and deploying](#checking-bundles-and-deploying)

## How pbssr works

`pbssr` splits your frontend build into two sibling directories under `dist/`:

```text
dist/
├── client/                      # Public static assets (index.html, JS, CSS, icons, sw.js)
└── server/
    ├── entry-server.cjs         # Self-contained ES2020 IIFE bundle for Goja
    └── pbssr-manifest.json      # Small versioned host descriptor
```

`server/pbssr-manifest.json` connects the Vite build to Go:

```json
{
  "version": 1,
  "clientDir": "client",
  "entry": "server/entry-server.cjs",
  "globalName": "__PB_SSR__",
  "template": "client/index.html"
}
```

When a request hits `pbssr.Site` or `pocketbase.RegisterSite`:

1. Static files are served from `fs.Sub(rootFS, "client")`, so `dist/server/` is physically outside the static filesystem and cannot be served publicly.
2. Page requests (default `GET` and `HEAD` for `/` or unmatched non-file paths) enter the SSR renderer.
3. The renderer checks out an initialized Goja VM from its bounded channel pool (or creates a single-use VM when `FreshVM` is true) and calls your bundle's Fetch entry: `fetch(request, context) -> Response`.
4. Any `fetch()` calls made during rendering run concurrently on Go goroutines while Goja stays single-threaded on the render goroutine.
5. On completion, the VM's timers, storage maps, and stray `globalThis` additions are cleared before the VM returns to the pool. If rendering fails or returns a 5xx response, the site serves `client/index.html` with `Cache-Control: no-store`.

Legacy flat builds without `clientDir` remain supported, with `/server`, `/.vite`, and configured bundle/sourcemap paths blocked from static serving.

## Go runtime API

Create a reusable renderer with `pbssr.New(pbssr.Config{...})`:

```go
renderer := pbssr.New(pbssr.Config{
	BuildDir:    "dist",        // or BundlePath, BundleFS, or BundleBytes
	FixedBundle: true,          // false in dev to reload when mtime/size changes
	Handler:     apiMux,        // same-origin in-process fetch() target
})
defer renderer.Close()

if err := renderer.Warmup(ctx, 2); err != nil {
	return err
}
```

### Production-safe defaults

Zero values in `pbssr.Config` select bounded production defaults. Pass a negative number to disable a numeric limit.

| Field | Default | Meaning |
| --- | --- | --- |
| `RenderTimeout` | `3s` | Per-render deadline; cancels Goja and active subrequests |
| `MaxConcurrent` | `max(2, min(8, GOMAXPROCS))` | Active render concurrency cap |
| `PoolSize` | `MaxConcurrent` | Max idle initialized VMs kept warm across GC cycles |
| `MaxRendersPerVM` | `500` | Recycles pooled VMs to bound JS module-cache heap growth |
| `MaxIdleTime` | `5m` | Evicts idle VMs on subsequent acquisition |
| `MaxFetchCount` | `32` | Max `fetch()` calls per render |
| `MaxFetchResponseBytes` | `8 MiB` | Max buffered bytes per subrequest response |
| `MaxRequestBodyBytes` | `1 MiB` | Max buffered incoming HTTP body for `Fetch`/`ServeFetch` |
| `MaxResponseBodyBytes` | `8 MiB` | Max SSR response body size |
| `AllowJSCredentials` | `false` | Rejects JS-supplied `Cookie` and `Authorization` on same-origin subrequests |
| `ExposeWindow` | `false` | Keeps `typeof window === 'undefined'` so libraries detect SSR properly |

### Executing renders

Use `Fetch` for buffered responses (needed when inspecting status/headers or wrapping in `ResponseCache`) and `ServeFetch` to flush `ReadableStream` chunks incrementally to an `http.ResponseWriter`:

```go
res, err := renderer.Fetch(req, pbssr.FetchOptions{
	Origin:            "https://example.com",
	Context:           map[string]any{"template": htmlTemplate},
	RequestHeaders:    selectedClientHeaders,
	SubrequestHeaders: forwardAuthHeaders,
	FreshVM:           isAuthenticated,
})
if err != nil {
	return err
}
defer res.Body.Close()

// Incremental streaming (React 19 renderToReadableStream, etc.):
err = renderer.ServeFetch(w, req, pbssr.FetchOptions{
	Origin:  "https://example.com",
	Context: map[string]any{"template": htmlTemplate},
})
```

### Error sentinels and stats

Check errors with `errors.Is`:

- `pbssr.ErrBundleNotFound`: bundle file missing on disk or in `BundleFS`.
- `pbssr.ErrBusy`: all `MaxConcurrent` render slots are in use (and `AcquireTimeout` elapsed).
- `pbssr.ErrClosed`: renderer was closed via `Close()`.
- `pbssr.ErrRequestBodyTooLarge` / `pbssr.ErrResponseBodyTooLarge`: body limit exceeded.
- `pbssr.ErrFetchLimitExceeded`: render exceeded `MaxFetchCount`.

Call `renderer.Stats()` to inspect `ActiveRenders`, `IdleVMs`, `TotalRenders`, `VMCreations`, `VMRecycles`, `VMEvictions`, and `BundleReloads`.

## fetch() routing, outbound transport, and security

`pbssr` automatically decides how to execute each `fetch()` call made inside JavaScript:

1. Same-origin and relative URLs (`/api/posts` or `https://example.com/api/posts`) dispatch in-process to `Config.Handler` (or `FetchOptions.Handler`). `pbssr.IsSubrequest(r)` returns `true` on these requests so route adapters block recursive SSR loops.
2. Cross-origin `http://` and `https://` URLs (`https://api.stripe.com/...`) dispatch through `Config.Transport` (`http.RoundTripper`).

### SSRF-safe default outbound transport

When `Config.Transport` is `nil`, `pbssr` uses a shared default `*http.Transport` (cloned from `http.DefaultTransport`) whose `net.Dialer.Control` hook checks every resolved IP address right before opening a socket and rejects:

- loopback (`127.0.0.0/8`, `::1`)
- private networks (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `fc00::/7`)
- link-local and cloud metadata (`169.254.0.0/16`, `fe80::/10`)
- multicast, interface-local, unspecified, and IPv4-mapped IPv6 equivalents

Checking inside `Dialer.Control` prevents DNS rebinding attacks. Public `https://` APIs work out of the box, while accidental SSRF to internal networks or cloud metadata fails at dial time.

### Customizing or disabling outbound fetch

```go
renderer := pbssr.New(pbssr.Config{
	Handler: apiMux,

	// Option A: lock down to same-origin only
	DisableOutboundFetch: true,

	// Option B: allowlist specific external hosts
	AllowOutboundFetch: func(r *http.Request) bool {
		return r.URL.Scheme == "https" && r.URL.Host == "api.cms.example"
	},

	// Option C: supply a custom http.RoundTripper (e.g. otelhttp, custom TLS, or tests)
	Transport: customRoundTripper,
})
```

### Security invariants

- Incoming `req.Header` values are never exposed to JS automatically; pass `FetchOptions.RequestHeaders` explicitly.
- `FetchOptions.SubrequestHeaders` (such as an auth cookie) are forwarded only to same-origin `Handler` calls and never attached to cross-origin outbound requests.
- `AllowFetch` applies to same-origin requests; `AllowOutboundFetch` applies to cross-origin requests.
- Redirects are followed hop by hop inside `pbssr` (up to 5 hops, honoring `redirect: 'follow' | 'manual' | 'error'`). Every redirect target is re-validated against same-origin/outbound policy, and `Authorization` and `Cookie` headers are stripped whenever a redirect crosses origins.
- `MaxFetchResponseBytes`, `MaxFetchCount`, `RenderTimeout`, and JS `AbortSignal` apply to both same-origin and outbound requests.

## Web Platform, Streams, and optional Node APIs

### Built-in Web APIs

| Surface | APIs |
| --- | --- |
| Fetch and URL | `fetch` (including `ReadableStream` request bodies), `Request` (`redirect`, `clone()`), `Response` (`clone()`, `json()`, `redirect()`, `error()`, `bytes()`, `formData()`), `Headers` (`getSetCookie()`), `URL` (`canParse()`, `parse()`), `URLSearchParams`, `FormData` (URL-encoded and binary-preserving multipart), `Blob`, `File` |
| Web Streams | `ReadableStream` (`from()`, `tee()`, `pipeTo()`, `pipeThrough()`, `for await...of` via `Symbol.asyncIterator`), `WritableStream`, `TransformStream`, `TextEncoderStream` (split UTF-16 surrogate pairs), `TextDecoderStream` (streaming UTF-8, `fatal`, `ignoreBOM`) |
| Core platform | `TextEncoder`, `TextDecoder`, `AbortController`, `AbortSignal`, `Event`, `CustomEvent`, `EventTarget`, `DOMException`, `MessageChannel`, `structuredClone`, `queueMicrotask`, `atob`/`btoa`, `performance.now()`, `console`, per-request `localStorage` and `sessionStorage` |
| Go-backed `Intl` and `crypto` | `Intl.DateTimeFormat` (real IANA `timeZone` via `time.LoadLocation`), `Intl.NumberFormat`, `Intl.Collator`, `Intl.PluralRules`, `Intl.ListFormat`, `Intl.Locale`, `crypto.getRandomValues`, `crypto.randomUUID`, `crypto.subtle` (`digest` SHA-1/256/384/512, HMAC `importKey`/`sign`/`verify`) |

### Optional `pbssr/nodejs` module

Add selected Node compatibility APIs via `Config.OnInitVM` without adding `goja_nodejs` to the core module:

```go
renderer := pbssr.New(pbssr.Config{
	BundleFS:   bundleFS,
	BundlePath: "server/entry-server.cjs",
	OnInitVM: nodejs.Chain(
		nodejs.Init(nodejs.Options{
			FS:  bundleFS, // omit to disable filesystem require()
			Env: map[string]string{"PUBLIC_APP_NAME": "MyApp"},
		}),
		pbadapter.BindJSVM(app),
	),
})
```

`nodejs.Init` shares one mutex-safe `require.Registry` across pooled VMs, enables global `Buffer` plus `require("buffer")`, `require("util")`, and `require("url")` (including `node:` prefixes), blocks host filesystem reads unless `FS` or `SourceLoader` is set, and keeps host `os.Environ()` isolated.

## Hosting sites with net/http

### Full site handler (`pbssr.NewSite`)

```go
site, err := pbssr.NewSite(pbssr.SiteConfig{
	PublicDir:    "./web/dist", // or PublicFS: embeddedDist
	Dev:          devMode,
	Origin:       "https://example.com",
	Warmup:       2,
	Handler:      apiMux, // same-origin fetch() target when Renderer.Handler is nil
	Stream:       false,  // set true to stream ReadableStream chunks (bypasses Cache)
	Cache:        &pbssr.CacheConfig{TTL: 30 * time.Second, StaleWhileRevalidate: 2 * time.Minute},
	AllowMethods: []string{"GET", "HEAD"}, // add "POST" for native HTML form actions
})
if err != nil {
	log.Fatal(err)
}
defer site.Close()

mux.Handle("/", site)
```

`SiteConfig.Handler` sets the in-process `fetch()` target; if `Renderer.Handler` is also set, `Renderer.Handler` takes precedence. Setting `Stream: true` uses `Renderer.ServeFetch` to flush chunks incrementally and bypasses `ResponseCache`. If a streamed render fails before headers are sent, `Site` runs `Fallback` (or `ServeShell`); once the stream commits, `Site` reports the error through `OnError` because the partial response cannot be replaced. When `Dev: true` and `OnError` is `nil`, `Site` logs SSR errors through `Renderer.Logger` (or `slog.Default()`).

`Site` exposes `ServeHTTP`, `ServePage`, `ServeShell`, `Fetch`, `Template`, `Shell`, `StaticFS`, `IsPrivatePath`, `StaticCacheControl`, `PreparePageOptions`, `ShouldFallback`, `Renderer`, `Cache`, and `Close`.

Static asset defaults: `/index.html`, `/sw.js`, and `/manifest.webmanifest` are served with `Cache-Control: no-cache`; `/assets/*` is served with `Cache-Control: public, max-age=31536000, immutable`. Directory paths in `StaticFS` fall through to SSR so they do not shadow frontend routes.

### Single-route adapter (`pbssr.Handler`)

Mount SSR on one prefix alongside existing `net/http` handlers:

```go
mux.Handle("/pages/", pbssr.Handler(renderer, pbssr.HandlerOptions{
	Origin:        "https://example.com",
	Cache:         cache,
	Stream:        false, // set true to stream ReadableStream chunks incrementally (bypasses Cache)
	FallbackOn5xx: true,  // set true to invoke OnError and Fallback on buffered 5xx responses
	Options: func(req *http.Request) (pbssr.FetchOptions, error) {
		return pbssr.FetchOptions{Context: map[string]any{"template": tpl}}, nil
	},
	OnError: func(req *http.Request, err error) {
		log.Printf("SSR %s: %v", req.URL.Path, err)
	},
}))
```

Set `FallbackOn5xx: true` in buffered mode when you want 5xx SSR responses to route through `OnError` and `Fallback` instead of passing through directly.

## Caching and singleflight

Wrap any `*pbssr.Renderer` in `pbssr.ResponseCache` for bounded LRU/TTL caching, singleflight coalescing of concurrent misses, and background stale-while-revalidate refreshes:

```go
cache := pbssr.NewResponseCache(renderer, pbssr.CacheConfig{
	TTL:                  30 * time.Second,
	StaleWhileRevalidate: 2 * time.Minute,
	MaxEntries:           1000,
	MaxBytes:             64 << 20,
})
defer cache.Close()

res, status, err := cache.FetchWithStatus(req, opts) // HIT, STALE, MISS, COALESCED, BYPASS
```

Default safety rules:

- Caches only anonymous `GET` and `HEAD` requests without `Cookie`, `Authorization`, `RequestHeaders`, or `SubrequestHeaders`.
- Bypasses responses carrying `Set-Cookie`, `Cache-Control: no-store`, `Cache-Control: no-cache`, `Cache-Control: private`, or `Vary` headers outside the permitted set (`Accept-Encoding`, `Cookie`, `Authorization`). `Vary: *` and other headers such as `Accept-Language` or `Origin` are rejected so shared cache entries cannot leak across variants.
- `FreshVM`, `BypassCache`, and per-request `Handler` overrides always bypass caching and coalescing.
- Requests with non-nil `Context` bypass the cache unless `CachePartition` explicitly names a shared public cache partition (for example `"site-template"` or `"tenant-a:en"`).
- `cache.Purge()` invalidates entries and prevents older in-flight renders from writing stale results back.

## PocketBase integration

The `pbssr/pocketbase` sub-module integrates `pbssr` without adding PocketBase to core `pbssr`.

### Managed hosting (`RegisterSite`)

```go
pbadapter.RegisterSite(app, pbadapter.SiteConfig{
	PublicDir:             "./web/dist", // or PublicFS: embeddedDist
	Warmup:                2,
	Cache:                 &pbssr.CacheConfig{TTL: 30 * time.Second, StaleWhileRevalidate: 2 * time.Minute},
	InvalidateCollections: []string{"routes", "media"},
	OnReady: func(site *pbadapter.Site) {
		// Inspect site.Renderer().Stats() or retain site for manual site.Cache().Purge()
	},
})
```

Defaults handled automatically by `RegisterSite`:

- Reads `server/pbssr-manifest.json` and isolates static files to `dist/client/` via `fs.Sub`.
- Defaults `Origin` from `app.Settings().Meta.AppURL`.
- Forwards JS `error` and `warn` logs to `app.Logger()`.
- Uses `FreshOnAuth(re)` so authenticated requests run in single-use VMs.
- Sets `FixedBundle = PublicFS != nil || !app.IsDev()`, reloading disk builds in dev and locking bundles in production or embedded executables.
- Allows `GET` and `HEAD` for page routes by default (configure `AllowMethods` to include `POST` for native HTML forms).
- Falls back to `site.ServeShell(re, 200)` on SSR errors, 5xx responses, or non-HTML 2xx bodies.
- Closes the cache and VM pool cleanly on `app.OnTerminate()`.
- Logs a warning and skips registration if `GET /{path...}` is already registered on the PocketBase router; register API routes before `RegisterSite` and register `RegisterSite` before any other catch-all route.

### Custom route policy with `Site.ServePage`

Override `Page` when your app needs Go-side auth redirects, visibility checks, or custom response headers, then delegate rendering to `site.ServePage`:

```go
pbadapter.RegisterSite(app, pbadapter.SiteConfig{
	PublicDir: "./web/dist",
	Page: func(re *core.RequestEvent, site *pbadapter.Site) error {
		re.Response.Header().Set("Cache-Control", "no-store")
		re.Response.Header().Add("Vary", "Cookie")

		return site.ServePage(re, pbssr.FetchOptions{
			CachePartition: "public-v1",
			Context:        map[string]any{"auth": session}, // template injected automatically
			FreshVM:        session != nil,
			BypassCache:    session != nil,
		})
	},
})
```

`ServePage` injects `template` into `Context`, forwards `Content-Type` on body-bearing methods only (so `GET` requests with `Content-Type` do not bust the cache), preserves pre-set `Cache-Control` and `Vary` headers, logs errors by severity, and falls back to `ServeShell` on errors or 5xx responses.

### Low-level PocketBase adapters

- `pocketbase.NewRouterHandler(app, e)`: lazily builds `e.Router.BuildMux()` once for zero-TCP in-process subrequests.
- `pocketbase.Handler(renderer, opts)`: route handler accepting `Origin`, `Options func(*core.RequestEvent) (pbssr.FetchOptions, error)`, `Cache`, `Stream`, `OnError`, `Fallback`, and `FallbackOn5xx`.
- `pocketbase.BindJSVM(app)`: `Config.OnInitVM` hook attaching `$app` and PocketBase's `jsvm` bindings (`BindCore`, `BindDbx`, `BindSecurity`, `BindApis`, `FieldMapper`) directly inside SSR VMs.
- `pocketbase.RegisterJSVM(vm, renderer)`: exposes `$ssr.fetch(e, opts)`, `$ssr.isSubrequest(e)`, and `$ssr.stats()` inside `pb_hooks/*.pb.js`.

## JavaScript and Vite integration

One npm package (`pbssr`) exposes five isolated subpaths. React and Vite are optional peer dependencies loaded only through their subpaths.

### `pbssr/vite`

```ts
import { defineConfig } from 'vite';
import { pbssr } from 'pbssr/vite';

export default defineConfig({
  plugins: [
    pbssr({
      entry: 'src/entry-server.tsx',           // auto-probes src/entry-server.{tsx,ts,jsx,js}
      clientOnlyPackages: ['mapbox-gl'],       // stubbed in both vite dev SSR and production build
      clientStubs: {
        'browser-sdk': 'export const init = () => {}; export default {};',
      },
      devSsr: true,                            // live SSR middleware in vite dev
      devContext: (req) => ({ requestId: req.headers['x-request-id'] }),
      enforceBoundaries: true,                 // reject server imports in browser and Node built-ins in SSR
    }),
  ],
});
```

During `vite build`, the plugin emits client assets to `dist/client/`, builds a single ES2020 IIFE SSR bundle to `dist/server/entry-server.cjs` (supporting both Vite 5-7 Rollup and Vite 8 Rolldown), and writes `dist/server/pbssr-manifest.json`. Because `dist/server/` sits outside `dist/client/`, PWA and Workbox plugins never see private server files. With `enforceBoundaries: true` (the default), client builds fail fast if browser code imports `pbssr/server`, `pbssr/react-server`, `pbssr/vite`, or `server-only`, and SSR builds fail fast if an unstubbed Node.js built-in is imported.

During `vite dev`, the plugin intercepts HTML navigations, runs `server.transformIndexHtml` and `server.ssrLoadModule`, merges `devContext(req)` with `{ template }`, resolves root-relative `fetch('/api/...')` calls against the dev server origin (through Vite's `server.proxy`) with same-origin cookies, and falls back to the SPA shell on errors.

### Vite dev (Node) vs production (Goja)

Because `vite dev` runs your server entry in Node while production runs the compiled bundle in Goja, code that passes in dev can still fail in production. Keep these differences in mind:

| Dimension | Vite dev (Node) | Production (Goja) |
| --- | --- | --- |
| JS engine | V8 with JIT compilation | Pure-Go ECMAScript interpreter (no JIT) |
| Syntax target | Native Node ESM (ES2022+) | Compiled ES2020 IIFE bundle |
| Node built-ins | Full Node standard library | Disabled by default; `Buffer`, `util`, and `url` require `pbssr/nodejs` |
| Timers | Real wall-clock `setTimeout` and `setInterval` | Microtasks and `delay <= 0` drain; `delay > 0` timers are ignored |
| `Intl` / CLDR | Full ICU data from Node | Go-backed `Intl` with common locales and English month/weekday fallback |
| `fetch` routing | Resolves root-relative URLs to Vite `server.proxy` over loopback | In-process `http.Handler` for same-origin; SSRF-safe transport for outbound |
| Error behavior | Logs error and falls back to the SPA shell | `Fallback` / `ServeShell` (with `X-PBSSR-Fallback: 1` when `Dev: true`), plus `OnError` hook |

Run `pbssr-check` against `dist/` before deploying to verify the compiled ES2020 bundle in real Goja rather than relying on `vite dev` alone. See [Checking bundles and deploying](#checking-bundles-and-deploying).

### `pbssr/server`

- `createRequestHandler(render, options?)`: wraps a function returning a `Response`, a `DocumentPage` (`{ html, headHtml?, bootstrap?, status?, headers? }`), or a `StreamDocumentPage` (`{ stream, headHtml?, bootstrap?, status?, headers? }`). Raw `Response` objects pass through untouched.
- `renderDocument(template, page, options?)`: assembles HTML into `<div id="root"></div>` or Vite's `<!--ssr-outlet-->` and safely serializes `bootstrap` into `<script id="__PB_SSR_DATA__" type="application/json">`. When `index.html` has no head marker and `headHtml` is non-empty, `headHtml` is injected right before `</head>`. You can also wrap static fallback tags in `<!--pbssr-head-->...<!--/pbssr-head-->` in `index.html` so SPA and offline shells ship default metadata while SSR replaces the entire block with route-specific tags.
- `renderDocumentStream(template, page, options?)`: splits `template` around the root/outlet, flushes the `<head>` and Vite CSS/JS prefix immediately, pipes chunks from `page.stream` with backpressure and cancellation propagation, then appends closing tags and the serialized bootstrap script.
- `extractHoistedHeadTags(rawHtml)`, `extractTemplateAssets(template)`, `serializeBootstrap(value)`, `escapeHtml(value)`.
- `extractTemplateAssets(template)` parses Vite's built or dev-transformed `context.template` HTML into `{ scripts, stylesheets, modulePreloads, inlineScripts }`, letting full-document renderers (such as TanStack Router or `renderReactStream`) inject Vite's hashed client assets without a custom manifest parser.

### `pbssr/react-server`

- `renderReactPage(app, options?)`: runs `renderToString` and extracts React 19's hoisted `<title>`, `<meta>`, and `<link>` elements into `headHtml` (marked with `data-pbssr-head`).
- `renderReactPageStream(app, options?)`: runs `renderToReadableStream` and returns a `StreamDocumentPage` so React 19 `<Suspense>` streams directly into Vite's `index.html` via `createRequestHandler`.
- `renderReactStream(app, options?)`: runs `renderToReadableStream` and returns a raw streaming `Response` for full-document `<html>` React trees.

```tsx
// Streaming React 19 <Suspense> into Vite's index.html
import { createRequestHandler } from 'pbssr/server';
import { renderReactPageStream } from 'pbssr/react-server';
import { App } from './App';

export default createRequestHandler(async () => ({
  ...(await renderReactPageStream(<App />)),
  headHtml: '<title data-pbssr-head>Streaming App</title>',
}));
```

### `pbssr/client` and `pbssr/react`

- `mountReact(app, options?)` (`pbssr/react`): accepts either a static `ReactNode` or a `(bootstrap) => ReactNode` factory, checks `hasRenderedMarkup(root)` (ignoring unreplaced `<!--ssr-outlet-->` comments and whitespace), parses and validates `__PB_SSR_DATA__` (calling `onBootstrapError` or `console.warn` when rejected in `auto` mode), awaits `prepare(bootstrap)`, removes `[data-pbssr-head]` tags right before mount, and calls `hydrateRoot` or `createRoot`. Skips any wrapper component when `onMounted` is omitted.
- `mountDocument(options)` (`pbssr/client`): framework-agnostic version accepting `hydrate(root, bootstrap)` and `render(root)` callbacks for Vue, Preact, or custom renderers.

## Selective SSR and PWA integration

Applications often mix rendering modes across routes while sharing one build and service worker:

- **Public SSR:** anonymous `GET`/`HEAD` routes render full HTML and use `ResponseCache` with `CachePartition` when `Context` is shared.
- **Authenticated SSR:** routes with a user session set `FreshVM: true` and `BypassCache: true` (for example via `pocketbase.FreshOnAuth(re)`) so each request runs in an isolated VM and never enters the shared cache.
- **Metadata-only (`headOnly`) rendering:** private or interactive routes can pass a flag in `Context` (or handle the route in `entry-server.tsx`) to emit `<title>` and `<meta>` tags with an empty root shell, letting the client mount the full UI.
- **Client-only SPA shells:** `site.ServeShell` (or `SiteConfig.IsPage` / `SiteConfig.Fallback`) serves `client/index.html` with `Cache-Control: no-store` when SSR is skipped or fails.
- **Native HTML form actions:** add `"POST"` to `AllowMethods` so non-JS form submissions reach `entry-server.tsx` and return redirects or validation HTML.
- **Offline PWA navigation:** configure your service worker to use `NetworkOnly` for navigation requests with an offline fallback to precached `/index.html`. Never cache private SSR HTML in the service worker; `pbssr` serves `/index.html` with `Cache-Control: no-cache` and SSR fallbacks with `Cache-Control: no-store`.

## Deterministic hydration

React and other client hydrators compare the server-rendered DOM against the first client render. Keep these sources of drift aligned:

- **Clock skew and relative timestamps:** capture a single server `now` timestamp in `bootstrap` and pass it into relative-time formatters and dehydrated query timestamps (`dataUpdatedAt`) so SSR and the initial client pass compute the same strings and staleness.
- **Locale and `Intl` differences:** `pbssr` uses Go-backed `Intl` for common Gregorian/Latin formatting, but unsupported locales or specialized options can still differ from browsers. Pass the resolved locale and timezone explicitly and verify formatted output in a browser.
- **Auth session handoff:** serialize only the sanitized session fields needed for the first render into `bootstrap`, and use the same fields when initializing the client store before hydration.
- **Query cache freshness:** dehydrate query results into `bootstrap` and hydrate the query client inside `prepare` before `hydrateRoot` runs so the first client render sees the same data without triggering an immediate refetch mismatch.
- **Offline and browser storage restoration:** defer reading IndexedDB, `localStorage`, or offline queues until `onMounted` when hydrating, because those values do not exist on the server.
- **Module-level request state:** pooled VMs keep module-level variables across renders. Create stores, routers, and query clients inside `fetch()`, never at module scope.

## TanStack Router SSR (experimental)

`@tanstack/react-router/ssr/server` (`createRequestHandler`, `defaultRenderHandler`, `defaultStreamHandler`) and `@tanstack/react-router/ssr/client` (`RouterClient`) execute in Goja when `node:stream` is stubbed at bundle time (TanStack's server barrel imports `node:stream` for Node's `renderToPipeableStream` fallback, which Goja never invokes under `worker`/`browser` conditions).

1. Stub `node:stream` in `vite.config.ts`:

```ts
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr } from 'pbssr/vite';

export default defineConfig({
  plugins: [
    react(),
    pbssr({
      clientStubs: {
        'node:stream': 'export const Readable = {}; export const PassThrough = {};',
      },
    }),
  ],
});
```

2. Pass Vite's client assets from `context.template` into your router context in `src/entry-server.tsx`:

```tsx
import { extractTemplateAssets } from 'pbssr/server';
import { createRequestHandler, defaultRenderHandler } from '@tanstack/react-router/ssr/server';
import { createAppRouter } from './router';

export default {
  fetch(request: Request, context: { template?: string }) {
    const assets = context.template ? extractTemplateAssets(context.template) : undefined;
    const handler = createRequestHandler({
      request,
      createRouter: () => createAppRouter({ assets }),
    });
    return handler(defaultRenderHandler);
  },
};
```

3. Render `assets.stylesheets`, `assets.modulePreloads`, `assets.inlineScripts`, and `assets.scripts` in your root route alongside `<HeadContent />` and `<Scripts />`, configure TanStack Query with a positive `staleTime` (using router `dehydrate` / `hydrate` options so queries do not refetch immediately on mount), and hydrate in `src/main.tsx` with `hydrateRoot(document, <RouterClient router={router} />)`. See [FRAMEWORK-CONTRACTS.md](FRAMEWORK-CONTRACTS.md) for the verified fixture and caveats.

For a framework-owned full document, export its `Response` directly: do not pass it
through `renderDocument` or extract its head tags. The root layout owns `<html>`,
`<head>`, `<body>`, `<HeadContent />`, and `<Scripts />`; the client hydrates `document`.
Keep `client/index.html` as a separate empty-root shell when offline navigation or
SSR fallback needs client rendering. Place App demonstrates this arrangement in
[`src/entry-server.tsx`](../place-app/web/src/entry-server.tsx) and
[`src/app/Document.tsx`](../place-app/web/src/app/Document.tsx).

## Checking bundles and deploying

Smoke-test any built `dist/` directory inside real Goja before shipping:

```sh
go run ./cmd/pbssr-check -dir /path/to/web/dist -url https://example.com/health -fixture ./fixtures.json
```

`-dir` reads `server/pbssr-manifest.json`, loads `server/entry-server.cjs` and `client/index.html` into `context.template`, executes one or more `GET` requests in Goja (repeatable or comma-separated `-url`), and verifies HTTP 200 within 3 seconds (override with `-status`, `-timeout`, `-bundle`, or `-template`). Pass `-compile-only` to validate the manifest and initialize the bundle in Goja without rendering a route.

`pbssr-check` reports:

- Render duration and response byte count on success (`PASS: Goja rendered HTTP 200 (... bytes, ...ms)`).
- Stage-labeled failures (`manifest:`, `bundle:`, `fixture:`, `render:`, `status:`) so CI logs pinpoint where a check failed.
- Console `error` and `warn` messages forwarded to stderr as `[console.error]` and `[console.warn]`.
- Optional `-fixture <path>` JSON mapping of URL paths (exact request URI or path) to `{ "status", "headers", "body" }` responses for in-process `fetch()` subrequests, with outbound fetch disabled when a fixture file is active.

To ship a single static binary with zero runtime files on disk, embed `dist/` in Go:

```go
//go:embed all:web/dist
var embeddedDist embed.FS

distFS, _ := fs.Sub(embeddedDist, "web/dist")
pbadapter.RegisterSite(app, pbadapter.SiteConfig{
	PublicFS: distFS,
	Warmup:   2,
})
```

Compile with `CGO_ENABLED=0 go build -tags timetzdata .` so Go-backed `Intl` timezones work even in minimal Alpine or scratch containers.

## Contributing and license

See [CONTRIBUTING.md](CONTRIBUTING.md) for development setup and test guidelines. `pbssr` is released under the [MIT License](LICENSE).
