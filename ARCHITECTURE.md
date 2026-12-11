# Architecture and reliability evaluation

## Audit of the original `place-app` implementation

The prototype in `place-app/server/pbssr` proved that a React 19 + TanStack Router + TanStack Query bundle can render inside Goja with in-process PocketBase subrequests, context cancellation (`vm.Interrupt`), and XSS-safe JSON escaping. Several assumptions held for `place-app` specifically but broke down as a general SSR runtime:

1. `sync.Pool` VM retention: Go's garbage collector clears `sync.Pool` on every GC cycle, forcing cold re-evaluation of the full JS bundle under memory pressure and leaving no way to warm up, cap idle count, evict idle VMs, or recycle VMs after a fixed number of renders.
2. Unconditional `window = globalThis`: Setting `window` on the server breaks `typeof window === 'undefined'` SSR checks used across React, Vue, Svelte, Preact, and browser UI libraries, causing runtime crashes when client-only guards think they are in a browser.
3. Broken `instanceof` on Go-backed constructors: `URL`, `URLSearchParams`, `TextEncoder`, and `TextDecoder` returned plain `vm.NewObject()` instances without binding constructor prototypes, so `new URL(...) instanceof URL` evaluated to `false`.
4. Shared storage map: `localStorage` and `sessionStorage` wrote to the same Go map (`ctx.storage`) and omitted `key(index)`.
5. GET/HEAD and UTF-8 string-only `Fetch`: `Renderer.Fetch` rejected `POST`/`PUT`/`PATCH`/`DELETE`, `Request` rejected any body, `Response` rejected anything except strings or `null`, and `http.go` forced `.text()`, corrupting binary responses and blocking Web Streams frameworks.
6. Synchronous subrequests and missing body/redirect handling: `fetch()` blocked the VM goroutine (so `Promise.all` ran sequentially), `fetch(new Request(url, { body }))` dropped the body, passing `Uint8Array` or `FormData` called `.String()`, redirects were never followed, and subrequest counts were unbounded.
7. Event-loop and Web API gaps: `drainZeroTimers` stopped after a hardcoded 128 ticks without checking `ctx.Err()` or promise settlement, `await` ignored custom thenables, `structuredClone` used `JSON.parse(JSON.stringify(...))`, `TextEncoder.encodeInto` miscounted UTF-16 code units, `TextDecoder` ignored `fatal`, BOM stripping, and `{ stream: true }`, `Intl` was a minimal English-only JS stub with no IANA timezones, and `ReadableStream`/`WritableStream`/`TransformStream`/`Blob`/`File`/`DOMException`/`EventTarget`/`crypto.subtle` were absent.
8. Bundler and deployment coupling: `pbssr` only loaded bundles from disk paths (no `embed.FS` or `[]byte`), had no `OnInitVM` hook for attaching PocketBase JSVM bindings, had no response cache or singleflight coalescing, and `pb-ssr.ts` hardcoded Vite 8 `rolldownOptions`.

## Changes in the extracted `pbssr`

### Pool, isolation, and caching

`pbssr` is layered into a general-purpose Goja runtime package (`pbssr/runtime`), a bolt-on Web Fetch module (`pbssr/fetch`), and the root HTTP/SSR adapter (`pbssr`):

- **`pbssr/runtime`** (`runtime.Runtime`, `runtime.VM`, `runtime.Module`): Owns bundle loading/reloading (`BundlePath`/`BuildDir`, `BundleFS`, `BundleBytes`), the bounded VM channel pool (`PoolSize`, `MaxRendersPerVM`, `MaxIdleTime`, `Warmup`, `Close`, `Stats`), `Run`/`Call`/`CallWithOptions` execution, the single-threaded `Await` event loop (`DrainZeroTimers` + `DispatchAsync`), global cleanup (`snapshotGlobals`/`cleanGlobals`), and core Web platform APIs.
- **`pbssr/fetch`** (`fetch.Module`, `fetch.New`, `fetch.Enable`, `fetch.WithRequest`): A bolt-on `runtime.Module` that installs `fetch()`, `Headers`, `FormData`, `Request`, `Response`, and `location` on pooled VMs, reading per-request `RequestScope` (`Location`, `SubrequestHeaders`, `Handler`) from `context.Context`.
- **Root `pbssr`** (`Renderer`, `Site`, `ResponseCache`, `Handler`): Attaches `fetch.New(...)` (plus any custom `Config.Modules`) to an underlying `*runtime.Runtime` (exposed via `Renderer.Runtime()`), adapts HTTP `Fetch`/`ServeFetch`, and aliases `Stats` and sentinel errors (`ErrBundleNotFound`, `ErrBusy`, `ErrClosed`, `ErrRequestBodyTooLarge`, `ErrResponseBodyTooLarge`, `ErrFetchLimitExceeded`) to their canonical definitions in `pbssr/runtime` and `pbssr/fetch`.

`Renderer` uses `runtime.Runtime`'s bounded channel pool with production-safe defaults (`RenderTimeout: 3s`, `MaxConcurrent: max(2, min(8, GOMAXPROCS))`, `MaxRendersPerVM: 500`, `MaxIdleTime: 5m`, `MaxFetchCount: 32`, `MaxFetchResponseBytes`/`MaxResponseBodyBytes: 8 MiB`, `AllowJSCredentials: false`; negative values opt out to unlimited). Idle VMs survive Go GC cycles, `MaxRendersPerVM` bounds long-term JS heap growth from module-level caches, `MaxIdleTime` reclaims VMs after traffic spikes, and `Close()` drains idle VMs and rejects new work with `ErrClosed`.

`pbssr.NewSite(SiteConfig)` builds on `Renderer` and `ResponseCache` to provide a framework-agnostic `net/http` `Site` (`ServeHTTP`, `ServePage`, `ServeShell`, `Fetch`, `StaticFS`, and production `Warmup`). `SiteConfig.Handler` sets the in-process `fetch()` target (with `Renderer.Handler` taking precedence if both are set), and `SiteConfig.Stream` enables incremental chunked streaming via `Renderer.ServeFetch` while bypassing `ResponseCache`. When `server/pbssr-manifest.json` specifies `clientDir`, `NewSite` isolates static serving via `fs.Sub(files, clientDir)` so private server artifacts remain structurally outside the static FS.

To limit cross-request leakage in pooled VMs, `newVM` snapshots the baseline property keys on `globalThis` right after evaluating the bundle, and `reset()` deletes any own properties added to `globalThis` during a render (opt out with `DisableGlobalCleanup`). Callers that need strict isolation for authenticated requests can set `FetchOptions.FreshVM = true` (or `pocketbase.FreshOnAuth`) to run a single-use VM and discard it immediately.

Bundle loading accepts disk paths (`BundlePath` / `BuildDir`), `fs.FS` (`BundleFS`), or in-memory bytes (`BundleBytes`). `Config.OnInitVM` runs after Web API installation and before bundle execution so hosts can inject custom Go helpers or PocketBase's `jsvm` bindings.

`pbssr.ResponseCache` adds bounded LRU/TTL caching, singleflight coalescing for concurrent misses on the same key, and Stale-While-Revalidate background refreshes without external dependencies.

### Parallel subrequests and incremental streaming

In-process `fetch()` lives in `pbssr/fetch`, split across `module.go` (module registration and `location`), `fetch.go` (JS bindings, request validation, and `VM.DispatchAsync` dispatch), `transport.go` (in-process handler dispatch, SSRF-safe outbound dialer, and redirect validation), and `body.go` / `formdata.go` (request body and FormData serialization). It validates the URL, headers, body, and policy on the VM goroutine, then dispatches on a Go goroutine: same-origin requests hit `Config.Handler` (or `RequestScope.Handler`) in-process, while cross-origin `http`/`https` requests use `Config.Transport` (`http.RoundTripper`, defaulting to an SSRF-safe public dialer that rejects loopback/private/link-local IPs unless `DisableOutboundFetch` is set). Redirects are followed hop by hop with policy re-checks and cross-origin credential stripping. `VM.Await` runs a single-threaded Goja event loop multiplexing zero-delay timers (`setTimeout(..., 0)`, `setImmediate`, `MessageChannel`) and async completions (`asyncDone`), so `Promise.all([fetch('/a'), fetch('/b'), fetch('/c')])` executes subrequests concurrently in Go while Goja itself is touched only on one goroutine. Any fire-and-forget subrequests left running when a render finishes or cancels are canceled immediately via the derived per-run `SubContext()`.

`Renderer.Fetch` handles `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE`, and `OPTIONS` with bounded request bodies (`MaxRequestBodyBytes`, default 1 MiB) and response bodies (`MaxResponseBodyBytes`), reading raw bytes so binary payloads and buffered `ReadableStream` responses stay intact. `Renderer.ServeFetch` streams `ReadableStream` responses directly to an `http.ResponseWriter` chunk by chunk, calling `http.Flusher.Flush()` after each chunk. React 19 `renderToReadableStream` flushes its initial `<Suspense>` shell to the client before slow async subrequests finish.

### Web platform, Go-backed `Intl`, and `crypto.subtle`

All Go-backed constructors (`URL`, `URLSearchParams`, `TextEncoder`, `TextDecoder`, and `Intl.*`) preserve `instanceof`. `window` is omitted by default and available behind `Config.ExposeWindow` for legacy browser-assumed bundles. `localStorage` and `sessionStorage` use separate per-request maps cleared on reset.

`pbssr/runtime/intl.go` replaces the JS fallback with Go-backed `Intl.DateTimeFormat` (real IANA `timeZone` via `time.LoadLocation` including DST, `dateStyle`/`timeStyle`, `formatToParts`), `Intl.NumberFormat` (CLDR grouping, currencies, percent, compact notation via `golang.org/x/text/number` and `currency`), `Intl.Collator` (`golang.org/x/text/collate`), `Intl.PluralRules` (cardinal and ordinal CLDR rules via `golang.org/x/text/feature/plural`), `Intl.ListFormat`, and `Intl.Locale` (`language.Parse` and RTL text direction). `pbssr/runtime/crypto.go` adds `crypto.subtle.digest` (`SHA-1`, `SHA-256`, `SHA-384`, `SHA-512`) and `HMAC` `importKey`/`sign`/`verify` using Go's standard `crypto` packages.

`pbssr/runtime/shims.go` embeds its core Web API shims and the pinned [web-streams-polyfill](https://github.com/MattiasBuelens/web-streams-polyfill) distribution. The upstream implementation supplies `ReadableStream`, `WritableStream`, and `TransformStream` for both direct runtime calls and HTTP rendering. The local `streams.js` adds `TextEncoderStream` and `TextDecoderStream`. The separate Fetch module embeds its `Headers`, `FormData`, `Request`, `Response`, and `fetch` shims. The packages compile these scripts once at initialization.

### PocketBase Goja integration

The core `pbssr.Site` owns mount validation and resolves a site-relative path
for static lookups and private-path checks. It passes the original public URL
to SSR. In standalone Go, the caller registers the site and its `Handle`
callbacks in a `net/http` mux.

`pbssr/pocketbase` is a separate Go module. `RegisterSite` creates one core site
per frontend and mounts it in a PocketBase router group. The group registers
site-relative routes using PocketBase request events. In-process API calls
reach the full PocketBase router through `NewRouterHandler` by default.

An explicit page uses `Site.Handle` to apply Go policy before rendering.
Both catch-alls call the core site's `ResolveRequest` to select an asset,
a page, or an HTTP error. `RenderPageResponse` prepares the render options,
decides when a buffered response needs a fallback, and records whether a
stream has committed. PocketBase writes files and buffered responses
through its request event and formats its own errors.

The lower-level `Handler` wraps a renderer for use directly in a PocketBase
route. `BindJSVM` installs PocketBase bindings in SSR VMs, and `RegisterJSVM`
exposes `$ssr.fetch`, `$ssr.isSubrequest`, and `$ssr.stats` in `pb_hooks` VMs.

### Optional `goja_nodejs` integration

`pbssr/nodejs` lives in its own Go module and hooks into `Config.OnInitVM` (which runs before bundle execution and before `snapshotGlobals()`, so enabled globals survive `cleanGlobals()` across pooled renders). It shares one `require.Registry` across pooled VMs with a locked-down default `SourceLoader` (denying host file reads unless `Options.FS` or a custom `SourceLoader` is provided), enables `Buffer` (which subclasses `Uint8Array` and interoperates with `pbssr`'s `extractBytes`, `TextDecoder`, `crypto.subtle`, `Blob`, and `fetch`), and exposes `util` and `url` via `require()`. It overrides `process` and `node:process` on the registry so host `os.Environ()` cannot leak even when another package in the same binary imports `goja_nodejs/process`, and leaves `goja_nodejs/eventloop` out because `eventloop` constructs its own `*goja.Runtime` and blocks on non-zero timers that conflict with SSR pooling and timeouts.

### Vite Environment API assessment

`pbssr/vite` keeps its `closeBundle` secondary `build()` orchestration for v0.1.0 instead of adopting Vite's Environment API (`environments.ssr` / `createBuilder`). The current approach runs identically across Vite 5, 6, 7, and 8 (covering both Rollup and Rolldown), whereas Vite 5 predates the Environment API. Migrating to `environments.ssr` and `createBuilder` is deferred until Vite 5 support is dropped and a prototype proves simpler plugin inheritance for the ES2020 IIFE server bundle.

## Remaining limitations of Goja SSR

Goja is a pure-Go ECMAScript interpreter without a JIT compiler. Several constraints remain inherent to the engine and bundle model:

- Module-scoped JS singletons on pooled VMs: `reset()` clears Web Storage, timers, and new properties added to `globalThis`, so stray global writes do not leak, but JS module-scoped closures (`let cache = ...` or a shared store created at module load time) persist across pooled renders. Create request state inside `fetch()`, or set `FetchOptions.FreshVM = true` on authenticated routes.
- Memory scales linearly with `PoolSize`: Each pooled `*goja.Runtime` holds its own JS heap for the bundle (~1.45 MiB per VM for the minimal React 19 fixture, and higher for large router/editor bundles). Size `PoolSize` and `MaxConcurrent` to container RAM and configure `MaxRendersPerVM` and `MaxIdleTime`.
- Non-blocking delayed timers: Timers with `delay > 0` are ignored so background timers (such as TanStack Query's 5-minute `gcTime`) do not stall SSR. Code that waits on a real wall-clock `setTimeout(fn, 50)` delay to settle a render promise fails with an unsettled promise error.
- Direct `$app` cancellation: Subrequests through `fetch()` receive the render `context.Context` and cancel promptly on `RenderTimeout`, while direct `$app` queries bound via `pocketbase.BindJSVM` run synchronously in Go until the query returns because PocketBase's `core.App` query helpers do not accept a per-call context.
- ES2020 target and partial Web/Node surface: Bundles must target ES2020 (or earlier) as self-contained IIFEs without Node-only built-ins (`fs`, `net`, `node:stream`, `AsyncLocalStorage`). Browser APIs like `WeakRef`, `CompressionStream`, and `Intl.Segmenter` are not implemented, and `Intl.DateTimeFormat` ships localized month/weekday names for common languages with English fallback.
- Trusted bundles only: Goja is not a security sandbox for untrusted code. `RenderTimeout`, `MaxConcurrent`, `AllowFetch`, `AllowJSCredentials` (`false` by default), `MaxFetchCount`, and buffer limits bound accidental bugs and runaway renders in first-party bundles.

## Public integration contract

The JavaScript integrations now ship as one root npm package, `pbssr`, with isolated
`/vite`, `/server`, `/client`, `/react`, and `/react-server` entry points. Only `/vite`
loads Node build APIs, and only `/react` and `/react-server` load React. The Go runtime and optional
PocketBase/Node compatibility modules remain Go dependencies.

The runtime accepts callable Fetch handlers as well as fetch-export objects. An
existing framework can own its complete Response; document assembly and PBSSR's
bootstrap envelope are optional helpers. `createRequestHandler` assembles returned
page objects but passes framework-owned Responses through. Templates support
Vite's `<!--ssr-outlet-->` convention as well as the older empty-root div. Browser
mounting supports stateless native hydration, validated application bootstrap, and
explicit hydration/client-render modes.

The build outputs public client assets to `dist/client/` and private server artifacts to
`dist/server/`, generating a minimal versioned PBSSR host descriptor (`server/pbssr-manifest.json`:
`version`, `clientDir`, `entry`, `globalName`, `template`) without requiring `.vite/` manifests or
`server/template.html`. Core `pbssr.Site` and PocketBase `RegisterSite` consume the
descriptor instead of repeating bundle/template/global names, isolating static serving
to `clientDir` via `fs.Sub` while preserving support for legacy flat builds. `PublicFS`
allows a complete build to be embedded in a Go binary, while disk builds retain development
reloads. Application-specific auth, serialization allowlists, routing, and privacy policies
stay explicit.

This is interoperability at the Fetch/build/hydration seams, not emulation of every
metaframework. Framework-owned route manifests, serialization, server functions,
Node APIs, worker execution contexts, and lifecycle hooks need actual adapters and
versioned Goja fixtures. In particular, TanStack Router's official SSR facilities
are a better future seam than extending Place App's manual router glue, but their
transitive Node/serialization dependencies must be validated first. See
[FRAMEWORK-CONTRACTS.md](FRAMEWORK-CONTRACTS.md) for primary sources and the migration
assessment. PBSSR does not claim drop-in Nitro, SvelteKit, or TanStack Start support.
