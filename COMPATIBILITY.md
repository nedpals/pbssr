# Choosing an integration

PBSSR executes a trusted JavaScript `fetch(Request, context) -> Response` entry in
Goja (or arbitrary JS entrypoints via `pbssr/runtime`'s `Runtime.Call` / `Runtime.Run`, with `pbssr/fetch` as a bolt-on `runtime.Module`). React and PocketBase are optional. It is an SSR runtime with adapters, not a
replacement build system or a drop-in deployment adapter for every web framework.

## Compatibility matrix

| Capability | Status | Notes |
| --- | --- | --- |
| Standalone Go (`net/http` `Site` & `Handler`) | Tested | Static FS isolation, `Warmup`, `Stream`, `Fallback`, and `SiteConfig.Handler` |
| PocketBase adapter (`RegisterSite`, `Handler`, `NewRouterHandler`) | Tested | Catch-all route guard, `FreshOnAuth`, collection invalidation, shutdown |
| Plain JS SSR | Tested | Zero-bundler `examples/vanilla`, native form actions, live disk reload |
| React 19 (`renderToString` & `renderToReadableStream` + `mountReact`) | Tested | `<Suspense>` streaming, head hoisting, and bootstrap hydration |
| Preact SSR | Tested | Bundled HTML rendering, API subrequests, POST actions, cookies, redirects |
| Vue 3 SSR | Tested | `@vue/server-renderer`, escaped HTML, per-request app creation |
| Vite 5-8 build, native dev & library mode | Tested | Rollup (Vite 5-7) and Rolldown (Vite 8), fast Node `devSsr` and native Goja `dev: { mode: 'native' }`, explicit `ssr` customization (`plugins`, `conditions`, `nativeModules`, `polyfills`, fail-fast stubs), `pbssrLibrary` (`kind: "library"`), and immutable generation publication with atomic manifest pointers plus generation-pinned Go readers |
| `ResponseCache` (LRU/TTL/SWR/singleflight) | Tested | Coalescing, stale-while-revalidate, `Purge`, conservative `Vary` policy |
| Embedded assets (`embed.FS` / `fs.FS`) | Tested | `PublicFS` and `BundleFS` without runtime disk files |
| `pbssr-check` CLI | Tested | SSR and `"kind": "library"` manifest validation, bundle smoke tests, `-fixture` JSON subrequests, stage-labeled errors |
| Optional `pbssr/nodejs` (`Buffer`, `util`, `url`, restricted `require`, opt-in `node:async_hooks`) | Experimental | Shared `require.Registry` with trusted `FS`/`SourceLoader` overrides; opt-in `EnableAsyncLocalStorage` exposes minimal `AsyncLocalStorage` (`run`/`getStore` only; requires `nodejs.New`). Node differential tests cover the declared Buffer/`util.format`/`domainToASCII`/`domainToUnicode`/URL getter subset only; `node:url` mutation/port origin, `util.format('%%')`, and Buffer numeric/species slice behavior remain limited |
| Optional `pbssr/asynccontext` (`AsyncLocalStorage`) | Experimental | Minimal `run`/`getStore` wired into Goja Promises, zero-delay timers, `MessageChannel`, and `TryDispatchAsync`/`fetch`; generation-tagged against cross-run resurrection; **not** a security isolation boundary |
| TanStack Router SSR (v1.170.46) | Experimental | `createRequestHandler` + full-document hydration and `@tanstack/react-router-ssr-query` verified in the standalone Goja/Chromium example with a `node:stream` build stub; progressive HTML streaming remains experimental |
| PocketBase JSVM hooks (`BindJSVM`, `RegisterJSVM`) | Experimental | Custom Go binary required; `$app` queries run synchronously without per-call context |
| Full TanStack Start / Nuxt / SvelteKit / Astro deployment adapters | Unsupported | Deferred for v0.1.0 |
| React Server Components (RSC) | Unsupported | Deferred for v0.1.0 |
| Custom PBSSR routing or server-functions RPC | Unsupported | Deferred for v0.1.0; routing remains app-owned |
| Full Node.js compatibility (`fs`, `net`, `node:stream`, full `node:async_hooks`) | Unsupported | Deferred for v0.1.0; Goja is not a Node runtime (`enterWith`/`exit`/`bind`/`snapshot`/`AsyncResource`/`createHook` are unsupported) |
| Full browser DOM / ECMA-402 CLDR parity | Unsupported | Deferred for v0.1.0; verify locale-sensitive formatting in a browser |
| Executing untrusted third-party JavaScript | Unsupported | Goja is not a security sandbox for untrusted code |

## What is exercised in this repository

| Integration | Evidence | What you still supply |
| --- | --- | --- |
| Plain JS + Go | Runnable `examples/vanilla`, native form actions, binary embedding, live disk reload | Application routes and data |
| Preact | Bundled HTML rendering, API subrequests, POST actions, cookies, redirects | Client build and hydration if needed |
| React 19 | String rendering, Suspense streaming, pooling, shared hydration tests and Place App browser checks | Application router/state policy and client assets |
| Vue 3 | Bundled `@vue/server-renderer`, escaped HTML, per-request app creation in a reused VM | Client build, router, hydration, compiler flags |
| Other component frameworks | No integration fixture yet | A proven build/render/hydration adapter |
| Full framework servers | No Nuxt/SvelteKit/Astro deployment adapter | Framework-specific output and runtime integration |

The framework fixtures establish server rendering. `pbssr/react` adds a shared
React mount/hydration lifecycle exercised by package tests and Place App's React/
TanStack hydration tests. Application router and state policy remain app-owned. See `examples/ssr-fixtures/src/vue-app.ts` for Vue's server entry
and `build.mjs` for its compile-time feature flags.

## Pick an onboarding path

**HTML and native forms:** start with [the vanilla app](examples/vanilla/README.md).
Run `go run . -dev`, edit the JavaScript/HTML, and refresh. It requires neither Node
nor a frontend build. Keep mutable application data in your Go backend; create JS
request state inside `fetch`.

**A component app:** start from [the React + Vite starter](examples/react-vite/README.md) or write a server entry exporting the same fetch contract, build it with the Vite plugin, and mount `pbssr.NewSite`, `pbssr.Handler`, or `pocketbase.RegisterSite`.
`pbssr/server` provides document assembly, head extraction, and safe bootstrap
serialization. `pbssr/react` mounts React apps; `pbssr/client` supports
other frameworks through render/hydrate callbacks. You still own asset references,
request-scoped stores, routing, and which data is safe to serialize. The Vite plugin
outputs client assets to `dist/client/` and private server artifacts to `dist/server/`,
includes dev SSR middleware (`devSsr: true` by default via `configureServer`, with optional
`devContext(req)` and automatic resolution of root-relative `fetch('/api/...')` + same-origin
cookies through Vite's `server.proxy`) for executing the server entry during `vite dev`,
though it is not a framework HMR/router adapter. See [Vite dev (Node) vs production (Goja)](DOCS.md#vite-dev-node-vs-production-goja) for runtime differences between `vite dev` and Goja, and run `pbssr-check` on the built bundle. Vite 5-8 are exercised in CI. Target
ES2020 and bundle dependencies into one IIFE.

**An existing Go server:** mount APIs, assets, and SSR on separate mux routes using
`pbssr.Handler`, or use `pbssr.NewSite` for a framework-agnostic `net/http` handler
covering static assets, SSR pages, and `index.html` fallback (with optional `Warmup`
in production and automatic `clientDir` isolation via `fs.Sub`). `pbssr.Handler` accepts
per-request `FetchOptions` and guards against recursive SSR subrequests. Expose only
client assets through your static handler; do not publicly serve the server bundle or
its sourcemaps. `Fetch` and `ServeFetch` are the universal Go runtime contract.

**PocketBase hosting:** `RegisterSite` delegates static FS isolation, private-path checks,
`Cache-Control` rules, option preparation, and fallback detection to core `*pbssr.Site`,
while owning template loading, bounded rendering, optional `Warmup`, `OnReady func(*Site)`,
optional collection-change cache invalidation, and shutdown. Override `Page` only for
application-specific policy, using `site.ServePage(re, opts)` (or `site.ServeShell` /
`site.Fetch`) to retain the shared template injection, cache, and isolation behavior. See
the README's complete hosting example.

**PocketBase JS hooks:** `$ssr` requires `RegisterJSVM` registration in a custom Go
executable. Installing an npm package does not add SSR to a stock PocketBase binary.
`BindJSVM` exposes the supplied host app directly: fetch allowlists do not restrict
those Go bindings, and application authorization remains the host's responsibility.

## Runtime contract and limits

| Surface | Contract |
| --- | --- |
| `fetch()` | In-process dispatch requires `AllowFetch` and a handler. Outbound HTTP(S) requires `AllowOutboundFetch`, including with a custom transport. `DisableOutboundFetch` takes precedence. PBSSR checks each followed redirect and drops credentials when the origin changes. The built-in transport connects directly to checked IPs. |
| Headers | Incoming headers are hidden by default. `RequestHeaders` exposes selected values to JS; `SubrequestHeaders` forwards selected values to backend calls. `RegisterSite` exposes Content-Type for native forms by default; lower-level callers select it explicitly. |
| Context | JSON-serializable data copied into the VM per request; not arbitrary Go objects. Use `OnInitVM` for trusted host bindings. |
| Forms | URL-encoded and multipart bodies; multipart file bytes are preserved. Invalid/unsupported content types reject. Request bodies are buffered, not streamed uploads. |
| Timers | Zero-delay timers run on the render loop. Positive delays and repeating intervals are not a wall-clock scheduler. Avoid timer-based retry/sleep and positive-delay `AbortSignal.timeout` in SSR code. |
| Cancellation | Render context cancellation interrupts JS and cancels backend contexts. `AbortController` cancels individual fetch calls. Go handlers and direct host bindings must cooperate with context cancellation to stop their own work. |
| Node APIs | Optional `nodejs` module supplies selected compatibility APIs, plus opt-in minimal `AsyncLocalStorage` (`run`/`getStore` only; `enterWith`, `exit`, `disable`, `bind`, `snapshot`, and `AsyncResource` are unsupported). A portable Node-vs-Goja differential contract checks the declared Buffer/`util`/`url` subset and ALS; it is a scoped check, not Node parity. `AsyncLocalStorage` is **not** a security isolation boundary; authenticated/private requests still require fresh VMs. This is not a complete Node runtime; Node-only frameworks need an adapter or may be incompatible. |
| Intl | Partial Gregorian/Latin-digit formatting, common numeric date layouts and localized names; not full ECMA-402/CLDR parity. Calendars, numbering systems, date-style punctuation, and unsupported locales can differ from browsers. |
| Hydration | Serialize the same data, clock, locale, and timezone used by the server. Verify formatted output in a browser; do not assume identical Intl output for every locale/option. |
| Web API verification | Scoped pinned [web-platform-tests](https://github.com/web-platform-tests/wpt/tree/5cd8e3fa0a6c4ca11fa565f7c0956802c8e0045d) and local contract coverage for URL, Streams, Abort, Fetch, Headers, Request, and Response in Goja: 1,883 executed cases (1,830 upstream + 53 local), 1,843 passed, 40 pinned expected failures, 0 skipped. Shared Node-vs-Goja differential and seeded JS/Go property tests cover declared Web APIs; see the [suite inventory, failure baseline, exclusions, and differential scope](runtime/testdata/wpt/README.md). This is not a universal browser/Node compliance claim. |

Node is used to build component bundles and run frontend tests; it is not needed to
execute a built bundle in production. The minimal plain-JS starter skips it entirely.

## Pooling, caching, and resource limits

- HTTP renders use fresh VMs by default. `Visibility: Public` can permit a
  cache hit. Adding `AllowPooledVM: true` permits VM reuse for audited public
  workloads. A pooled VM retains module closures and mutations to existing
  objects despite cleanup of new globals, storage, timers, and pending work.
- Application context needs a separate `ContextIsPublic` assertion and a
  `CachePartition` to enter the shared cache. Credentials, private host
  classification, and restrictive host headers take precedence over Public
  and custom cache keys. `FreshVM` bypasses the cache and forces a fresh render.
  `BypassCache` keeps the otherwise applicable VM choice.
- ResponseCache uses application TTLs. Positive numeric freshness directives
  do not set the TTL. Choose a suitable TTL or bypass the cache. Only 200, 301
  and 308 qualify. This drops the previous default of caching 404. Custom keys
  now extend the mandatory key. Use `ResponseCache.Key` for exact invalidation.
- A waiter receives a coalesced response only after it passes the [sharing and
  storage checks](DOCS.md#caching-and-singleflight). Rejected or invalidated
  work can finish for its initiator. Waiters render independently. Canceling a
  waiter leaves the original render running. Close cancels cache-owned work.
- Refresh errors retain stale data within the grace window. A rejected refresh
  evicts the entry and prevents overlapping work for that key from publishing.
  Already served stale responses cannot be recalled.
- Cache lookups check the runtime source. Cold starts and reloads can run
  initialization hooks in a validation VM before rendering. A rejected build
  returns an error even on a would-be hit. The renderer detects changes by
  modification time or size. Set `FixedBundle` to skip checks after publication.
  A new revision retires previous entries, misses and refreshes together.
- [Runtime entries](DOCS.md#bundle-byte-limits) over 16 MiB fail to load.
  External maps over 16 MiB lose diagnostic mapping. Custom filesystems
  must support reading through `Open`, even if they implement `ReadFile`.
- `PoolSize` bounds idle retention. Set `MaxConcurrent` to bound active VM creation.
  `MaxIdleTime` evicts on later acquisition, not through a background reaper.
- On both `runtime.Config` and renderer `Config`, nonpositive values select
  the defaults for these three limits. They apply to Fetch and extensions.
  - `MaxPendingAsync` defaults to 32 unsettled tasks per run, including queued
    completions. Canceling a task frees its pending slot immediately.
  - `MaxAsyncWorkers` defaults to 256 workers per runtime. Canceled workers
    occupy slots until they return. [Dispatch](ARCHITECTURE.md#async-extensions)
    refuses excess work immediately. Fetch rejects its promise.
  - `MaxPendingTimers` defaults to 4096 queued zero-delay timers per VM.
    Overflow throws a JS TypeError. Clearing a timer frees its slot. Bundle
    initialization timers can run during the first request. Run exit drops
    remaining callbacks before cleanup hooks. `MaxTimerTicks` still controls
    how many callbacks one drain can execute.
- `RenderTimeout` sets a deadline. Native code must honor cancellation. HTTP request-body reads
  happen before that timer; configure HTTP server read deadlines too. Buffered
  response size checks happen after JS body collection, so they are not heap quotas.
- Configure HTTP write deadlines for streaming. After headers are sent, failures
  are observable through `HandlerOptions.OnError`, but a fallback cannot replace
  the partial response. Streaming bypasses ResponseCache.
- HTTP deadline, process-memory and aggregate admission limits belong to the host;
  per-Site `MaxConcurrent` and `AcquireTimeout` bound each renderer. Current
  defaults fit measured consumer workloads in the [performance baseline](PERFORMANCE-BASELINE.md#consumer-resource-limits).

## Before publishing separately

Update module/import paths and release versions, replace local
Go/npm dependencies with published versions, and test an external consumer without
local replacements before publishing standalone releases.
