# Choosing an integration

PBSSR executes a trusted JavaScript `fetch(Request, context) -> Response` entry in
Goja (or arbitrary JS entrypoints via `pbssr/runtime`'s `Runtime.Call` / `Runtime.Run`, with `pbssr/fetch` as a bolt-on `runtime.Module`). React and PocketBase are optional. It is an SSR runtime with adapters, not a
replacement build system or a drop-in deployment adapter for every web framework.

## Supported toolchain versions

This table lists the versions declared by the repository and exercised by its fixtures and CI configuration. A version outside a tested line may work, but it is not covered by the compatibility claims in this document.

| Toolchain | Supported declaration | Exercised in this repository |
| --- | --- | --- |
| Go | 1.27 or later; each Go module declares `go 1.27.0` | Local documentation verification on Go 1.27.0 (darwin/arm64); CI uses `go-version-file` in module `go.mod` files and runs the race suite, plus macOS CGO=1 and Windows CGO=0 jobs |
| Node.js | `engines.node >=20` in the `pbssr` npm package; build and development only | CI uses Node 24; local verification uses Node 24.18.0. Deployed Go binaries and prebuilt-bundle tests do not require Node |
| pnpm | `11.9.0` (`packageManager`) | CI and repository scripts use pnpm 11.9.0 with frozen lockfiles |
| Vite | peer dependency `>=5.0.0 <9.0.0` | CI matrix runs Vite 5, 6, 7, and 8; repository lockfiles and local verification use Vite 6.4.6 |
| React and React DOM | optional peer dependency `>=18.0.0 <20.0.0` | `examples/ssr-fixtures`, `examples/react-vite`, and `examples/routing` lock React 19.3.1; `examples/tanstack-router` locks React 19.3.0 |
| Svelte | Sync and async fixtures pin `svelte` 5.61.1 and `@sveltejs/vite-plugin-svelte` 6.2.4; Vite 6.4.6 | `examples/ssr-fixtures` builds Svelte server entries and Vite client assets |
| Solid | Fixtures pin `solid-js` 1.9.21 and `vite-plugin-solid` 2.11.10; Vite 6.4.6 | `examples/ssr-fixtures` builds Solid sync, async (`renderToStringAsync`), and streaming (`renderToStream`) server entries with server conditions and Vite client assets |
| React Email | optional peer dependency `>=5.0.0` | Root workspace and email fixtures lock `react-email` 6.11.19 |
| TypeScript | Fixture toolchain, not an npm peer dependency | Repository fixtures lock TypeScript 5.9.3 |
| PocketBase | `pbssr/pocketbase` module requires `github.com/pocketbase/pocketbase v0.40.4` | Adapter and email delivery fixtures use PocketBase 0.40.4 |
| Optional mailer examples | Pinned in the external `examples/email-delivery` module | `github.com/wneessen/go-mail` v0.8.2 and `github.com/resend/resend-go/v3` v3.17.0 |
| Repository test tooling | Private workspace; not a public support requirement | Vitest 4.1.12, jsdom 26.1.0, and Vite 6.4.6 |

## Versioned compatibility report

Report version: pre-release `v0.1.0` (unreleased). Status values are `Tested`, `Experimental`, `Partial`, and `Unsupported`. The report covers the current repository snapshot; no published package or standalone repository is claimed yet.

| Area | Version exercised | Status | Fixture and verification evidence |
| --- | --- | --- | --- |
| Core Go runtime, `net/http` `Site` and `Handler`, `ResponseCache`, `pbssr-check` | Go 1.27.0; Goja `v0.0.0-20261117132507-c18a77e471d9` | Tested | `pbssr` Go tests and race suite; `examples/vanilla`, `examples/react-vite`, `examples/routing`, and `examples/ssr-fixtures` |
| Vite build, native dev, library mode, and immutable generation publication | Vite 5, 6, 7, 8; locked 6.4.6 | Tested | CI Vite matrix; `js-test/vite.test.ts`, `js-test/email.test.ts`; `pbssr()` explicit `ssr`/`email`/`library` target bundle tests |
| Plain JavaScript SSR and native HTML forms | Vite-free `examples/vanilla` bundle | Tested | `examples/vanilla` Go tests and embedded binary smoke test |
| React 19 rendering, streaming, and hydration | React 19.3.1 (fixtures), 19.3.0 (TanStack example) | Tested | `examples/ssr-fixtures`, `examples/react-vite`, `examples/routing`, `js-test/react.test.ts`, and Chromium hydration tests |
| Preact SSR | Preact 10.29.8, preact-render-to-string 6.8.3 | Tested | `examples/ssr-fixtures` and `js-test/react.test.ts`; client hydration remains application-owned |
| Vue 3 SSR | Vue 3.5.47, `@vue/server-renderer` 3.5.47 | Tested | `examples/ssr-fixtures`; client hydration remains application-owned |
| Svelte 5 sync SSR | `svelte` 5.61.1, `@sveltejs/vite-plugin-svelte` 6.2.4, Vite 6.4.6 | Tested | `examples/ssr-fixtures` Svelte server/client builds, Goja render, and Chromium hydration, head/CSS markers, CSP nonce, and interaction checks. The server build maps Svelte's Node-only dynamic imports to runtime globals (`globalThis.AsyncLocalStorage` and `globalThis.crypto`) |
| Svelte 5 async SSR | `svelte` 5.61.1, `pbssr/asynccontext` | Experimental | `examples/ssr-fixtures` `/async` route with an `experimental.async` component, awaited `render()`, Goja render, and Chromium hydration and interaction checks. Requires the `pbssr/asynccontext` module (or another provider of `globalThis.AsyncLocalStorage`); the test also verifies the error without it |
| Svelte 5 streaming SSR | `svelte` 5.61.1 | Unsupported | `svelte/server` 5.61.1 exports only `render`; no streaming server API is available in this fixture setup |
| Solid 1.x sync SSR | `solid-js` 1.9.21, `vite-plugin-solid` 2.11.10, Vite 6.4.6 | Tested | `examples/ssr-fixtures` Solid server/client builds with server conditions, `renderToString` and `generateHydrationScript` with a nonce, Goja render, and Chromium hydration, head/CSS markers, CSP, and interaction checks |
| Solid async and streaming SSR | `solid-js` 1.9.21, Vite 6.4.6 | Experimental | `examples/ssr-fixtures` Solid `renderToStringAsync` and `renderToStream` routes with `createResource`/`Suspense`, a positive-delay async loader, Goja render, streaming output, and Chromium hydration and interaction checks. SolidStart and Node deployment adapters remain unsupported |
| PocketBase adapter | PocketBase 0.40.4 | Tested | `pbssr/pocketbase` Go tests and `examples/email-delivery` |
| Email rendering and offline delivery recipes | `react-email` 6.11.19; go-mail 0.8.2; PocketBase 0.40.4; Resend SDK 3.17.0 | Tested | `pbssr/email` tests and `examples/email-delivery` offline MIME and fake delivery tests |
| Built-in Web Platform APIs (Fetch, Streams, URL, encoding, crypto, Intl) | PBSSR Goja runtime and pinned WPT revision | Partial | `runtime/testdata/wpt/README.md` records the pinned suite inventory, 40 expected failures and exclusions; common Intl formats work, full DOM and ECMA-402 CLDR parity do not |
| Optional `pbssr/nodejs` (`Buffer`, `util`, `url`, restricted `require`, opt-in `AsyncLocalStorage`) | `goja_nodejs` pinned in `pbssr/nodejs/go.mod`; `AsyncLocalStorage` exposes `run`/`getStore` only | Experimental | `pbssr/nodejs` tests; full Node APIs and the rest of `async_hooks` are unsupported |
| Optional `pbssr/asynccontext` | Minimal `AsyncLocalStorage` with `run`/`getStore` | Experimental | `pbssr/asynccontext` differential tests and runtime async-context tests; not an isolation boundary |
| TanStack Router SSR | `@tanstack/react-router` 1.170.46, Query 5.104.1, `@tanstack/react-router-ssr-query` 1.167.3 | Experimental | `examples/tanstack-router` Goja and Chromium checks; full-document hydration works, progressive streaming remains experimental |
| PocketBase JSVM hooks (`BindJSVM`, `RegisterJSVM`) | PocketBase 0.40.4 JSVM bindings | Experimental | `pbssr/pocketbase` tests; custom Go binary required; `$app` queries run synchronously without per-call context |
| Full TanStack Start, Nuxt, SvelteKit, SolidStart, and Astro deployment adapters | Not implemented | Unsupported | No deployment adapters in this repository |
| React Server Components | Not implemented | Unsupported | No RSC support or fixture |
| Custom PBSSR routing or server-functions RPC | Not implemented | Unsupported | Routing remains application-owned; [docs/routing.md](docs/routing.md) shows an app-owned route table |
| Full Node.js compatibility (`fs`, `net`, `node:stream`, full `node:async_hooks`) | Not implemented | Unsupported | Goja is not a Node runtime; see the optional adapter limits above |
| Full browser DOM and ECMA-402 CLDR parity | Not implemented | Unsupported | Use a browser for locale-sensitive rendering and hydration verification |
| Executing untrusted third-party JavaScript | Not supported | Unsupported | PBSSR runs trusted application bundles and extensions in the Go process; Goja does not provide an isolation boundary for untrusted code |

## Compatibility matrix

| Capability | Status | Notes |
| --- | --- | --- |
| Standalone Go (`net/http` `Site` & `Handler`) | Tested | Rooted static FS access, `Warmup`, `Stream`, `Fallback`, and `SiteConfig.Handler` |
| PocketBase adapter (`RegisterSite`, `Handler`, `NewRouterHandler`) | Tested | Catch-all route guard, collection invalidation, shutdown |
| Plain JS SSR | Tested | Zero-bundler `examples/vanilla`, native form actions, live disk reload |
| React 19 (`renderToString` & `renderToReadableStream` + `mountReact`) | Tested | `<Suspense>` streaming, head hoisting, and bootstrap hydration |
| Preact SSR | Tested | Bundled HTML rendering, API subrequests, POST actions, cookies, redirects |
| Vue 3 SSR | Tested | `@vue/server-renderer`, escaped HTML, per-request app creation |
| Svelte 5 sync SSR | Tested | `svelte/server` `render()`, Vite client/server builds, head and CSS markers, CSP nonce, and Chromium hydration through `mountDocument` from `pbssr/client`; server build maps Node-only dynamic imports to runtime globals |
| Svelte 5 async SSR | Experimental | Awaited `render()` with an `experimental.async` component and `pbssr/asynccontext` enabled, verified in Goja and Chromium; the render fails with `async_local_storage_unavailable` when the ASL module is absent |
| Svelte 5 streaming SSR | Unsupported | `svelte/server` 5.61.1 exports only `render`; no streaming server API |
| Solid 1.x sync SSR | Tested | Server conditions select `solid-js/web` server rendering; `renderToString` and `generateHydrationScript` with a nonce, Vite client/server builds, head and CSS markers, and Chromium hydration through `mountDocument` from `pbssr/client` |
| Solid async and streaming SSR | Experimental | `renderToStringAsync` and `renderToStream` with `createResource`/`Suspense` and a positive-delay timer loader, verified in Goja and Chromium for `/async` and `/stream`; SolidStart remains unsupported |
| Vite 5-8 build, native dev & library mode | Tested | Rollup (Vite 5-7) and Rolldown (Vite 8), fast Node dev mode (`dev: { mode: 'node' }`, default) and native Goja `dev: { mode: 'native' }`, explicit `ssr` customization (`plugins`, `conditions`, `nativeModules`, `polyfills`, fail-fast stubs), explicit `library` target (`kind: "library"`), `email` target, and per-target immutable generation publication with atomic manifest pointers plus generation-pinned Go readers |
| `ResponseCache` (LRU/TTL/SWR/singleflight) | Tested | Coalescing, stale-while-revalidate, `Purge`, conservative `Vary` policy |
| Embedded assets (`embed.FS` / `fs.FS`) | Tested | `PublicFS` and `BundleFS` without runtime disk files |
| `pbssr-check` CLI | Tested | SSR and `"kind": "library"` manifest validation, bundle smoke tests, `-fixture` JSON subrequests, stage-labeled errors |
| Optional `pbssr/nodejs` (`Buffer`, `util`, `url`, restricted `require`, opt-in `node:async_hooks`) | Experimental | Shared `require.Registry` with trusted `FS`/`SourceLoader` overrides; opt-in `EnableAsyncLocalStorage` exposes minimal `AsyncLocalStorage` (`run`/`getStore` only; requires `nodejs.New`). Node differential tests cover the declared Buffer/`util.format`/`domainToASCII`/`domainToUnicode`/URL getter subset only; `node:url` mutation/port origin, `util.format('%%')`, and Buffer numeric/species slice behavior remain limited |
| Optional `pbssr/asynccontext` (`AsyncLocalStorage`) | Experimental | Minimal `run`/`getStore` wired into Goja Promises, execution-scoped timers (zero-delay, positive delays, and intervals), `MessageChannel`, and `DispatchAsync`/`fetch`; generation-tagged against cross-run resurrection; **not** a security isolation boundary |
| TanStack Router SSR (v1.170.46) | Experimental | `createRequestHandler` + full-document hydration and `@tanstack/react-router-ssr-query` verified in the standalone Goja/Chromium example with a `node:stream` build stub; progressive HTML streaming remains experimental |
| PocketBase JSVM hooks (`BindJSVM`, `RegisterJSVM`) | Experimental | Custom Go binary required; `$app` queries run synchronously without per-call context |
| Full TanStack Start / Nuxt / SvelteKit / SolidStart / Astro deployment adapters | Unsupported | Deferred for v0.1.0 |
| React Server Components (RSC) | Unsupported | Deferred for v0.1.0 |
| Custom PBSSR routing or server-functions RPC | Unsupported | Deferred for v0.1.0; routing remains app-owned (see [docs/routing.md](docs/routing.md)) |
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
| Svelte 5 | Sync and async `render()` (with `pbssr/asynccontext`), Vite client/server builds, head/CSS markers, CSP nonce, and Chromium hydration and interactions through `pbssr/client` | Streaming SSR, SvelteKit, router, and application state policy |
| Solid 1.x | Sync `renderToString` plus async `renderToStringAsync` and streaming `renderToStream` with `createResource`/`Suspense` and positive-delay timers, Vite server conditions and client build, and Chromium hydration and interactions through `pbssr/client` | SolidStart, router, and application state policy |
| Other component frameworks | No integration fixture yet | A proven build/render/hydration adapter |
| Full framework servers | No Nuxt/SvelteKit/SolidStart/Astro deployment adapter | Framework-specific output and runtime integration |

The framework fixtures establish server rendering. `pbssr/react` adds a shared
React mount/hydration lifecycle exercised by package tests and Place App's React/
TanStack hydration tests. Application router and state policy remain app-owned. See `examples/ssr-fixtures/src/vue-app.ts` for Vue's server entry
and `build.mjs` for its compile-time feature flags. The Svelte 5 and Solid 1 fixtures
build their client assets and server entries with Vite from
`examples/ssr-fixtures/src/svelte` and `src/solid`; both hydrate through
`mountDocument` from `pbssr/client`. Svelte async SSR uses the minimal
`pbssr/asynccontext` module for `AsyncLocalStorage`; Solid async and streaming SSR
exercise `renderToStringAsync` and `renderToStream` with a positive-delay
`createResource` loader and `Suspense`.

## Pick an onboarding path

The [quickstarts](docs/getting-started.md) walk through a standalone `net/http` app, adding PBSSR to an existing Go app, runtime-only invocation, email rendering, and PocketBase.

**HTML and native forms:** start with [the vanilla app](examples/vanilla/README.md).
Run `go run . -dev`, edit the JavaScript/HTML, and refresh. It requires neither Node
nor a frontend build. Keep mutable application data in your Go backend; create JS
request state inside `fetch`.

**A component app:** start from [the React + Vite starter](examples/react-vite/README.md) or write a server entry exporting the same fetch contract, build it with the Vite plugin, and mount `pbssr.NewSite`, `pbssr.Handler`, or `pocketbase.RegisterSite`. The [routing recipe](docs/routing.md) shows a multi-page app with shared route definitions, per-route loaders, and client navigation.
`pbssr/server` provides document assembly, head extraction, and script-context bootstrap
serialization. `pbssr/react` mounts React apps; `pbssr/client` supports
other frameworks through render/hydrate callbacks. You still own asset references,
request-scoped stores, routing, and which data is safe to serialize. The Vite plugin
outputs client assets to `dist/client/` and private server artifacts to `dist/server/`,
includes dev SSR middleware (`dev: { mode: 'node' }`, default, via `configureServer`, with
optional `dev.context(req)` and automatic resolution of root-relative `fetch('/api/...')` +
same-origin cookies through Vite's `server.proxy`) for executing the server entry during `vite dev`,
though it is not a framework HMR/router adapter. See [Vite dev (Node) vs production (Goja)](DOCS.md#vite-dev-node-vs-production-goja) for runtime differences between `vite dev` and Goja, and run `pbssr-check` on the built bundle. Vite 5-8 are exercised in CI. Target
ES2020 and bundle dependencies into one IIFE.

**An existing Go server:** mount APIs, assets, and SSR on separate mux routes using
`pbssr.Handler`, or use `pbssr.NewSite` for a framework-agnostic `net/http` handler
covering static assets, SSR pages, and `index.html` fallback (with optional `Warmup`
in production and static serving scoped to `clientDir` via `fs.Sub`). `pbssr.Handler` accepts
per-request `FetchOptions` and guards against recursive SSR subrequests. Expose only
client assets through your static handler; do not publicly serve the server bundle or
its sourcemaps. `Fetch` and `ServeFetch` are the universal Go runtime contract.

**PocketBase hosting:** `RegisterSite` delegates rooted static FS checks, private-path checks,
`Cache-Control` rules, option preparation, and fallback detection to core `*pbssr.Site`,
while owning template loading, bounded rendering, optional `Warmup`, `OnReady func(*Site)`,
optional collection-change cache invalidation, and shutdown. Override `Page` only for
application-specific policy, using `site.ServePage(re, opts)` (or `site.ServeShell` /
`site.Fetch`) to retain the shared template injection, cache, and request privacy behavior. See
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
| Timers | Execution-scoped `setTimeout`, `setInterval`, `setImmediate`, and `MessageChannel` run only inside the active render or stream execution: zero-delay callbacks use a FIFO queue, delayed callbacks use a min-heap ordered by `(dueTime, insertionSeq)`, and equal deadlines fire in insertion order. `NaN`, `±Infinity`, and nonpositive delays become `0`; finite delays above `2147483647` ms clamp to `2147483647` ms. Callback arguments are preserved; non-function handlers return `0` without evaluating strings. Intervals re-arm at `now + interval` after the callback finishes, with no catch-up bursts, and only while the execution is still active and uncancelled. Positive-delay and interval timers created during bundle initialization/warmup are discarded; existing zero-delay initialization callbacks remain eligible for the first run. Unawaited timers never extend a completed execution, and run end, cancellation, reload, validation, disposal, and shutdown clear all remaining timers. `AbortSignal.timeout(ms)` uses the same positive-delay timer and aborts in-flight Fetch subrequests. No persistent event loop, detached JS tasks/`waitUntil`, Node timer handles (`ref`/`unref`), per-timer goroutines, or public clock API; host Go services own detached background work. |
| Cancellation | Render context cancellation interrupts JS and cancels backend contexts. `AbortController` cancels individual fetch calls. Go handlers and direct host bindings must cooperate with context cancellation to stop their own work. |
| Node APIs | Optional `nodejs` module supplies selected compatibility APIs, plus opt-in minimal `AsyncLocalStorage` (`run`/`getStore` only; `enterWith`, `exit`, `disable`, `bind`, `snapshot`, and `AsyncResource` are unsupported). A portable Node-vs-Goja differential contract checks the declared Buffer/`util`/`url` subset and ALS; it is a scoped check, not Node parity. `AsyncLocalStorage` is **not** a security isolation boundary; authenticated/private requests still require fresh VMs. This is not a complete Node runtime; Node-only frameworks need an adapter or may be incompatible. |
| Intl | Partial Gregorian/Latin-digit formatting, common numeric date layouts and localized names; not full ECMA-402/CLDR parity. Calendars, numbering systems, date-style punctuation, and unsupported locales can differ from browsers. |
| Hydration | Serialize the same data, clock, locale, and timezone used by the server. Verify formatted output in a browser; do not assume identical Intl output for every locale/option. |
| Web API verification | Scoped pinned [web-platform-tests](https://github.com/web-platform-tests/wpt/tree/5cd8e3fa0a6c4ca11fa565f7c0956802c8e0045d) and local contract coverage for URL, Streams, Abort, Fetch, Headers, Request, and Response in Goja: 1,883 executed cases (1,830 upstream + 53 local), 1,843 passed, 40 pinned expected failures, 0 skipped. Shared Node-vs-Goja differential and seeded JS/Go property tests cover declared Web APIs; see the [suite inventory, failure baseline, exclusions, and differential scope](runtime/testdata/wpt/README.md). This is not a universal browser/Node compliance claim. |

Node is used to build component bundles and run frontend tests; it is not needed to
execute a built bundle in production. The minimal plain-JS starter skips it entirely.

## Pooling, caching, and resource limits

- HTTP renders use `FetchOptions.Policy` (`RenderPolicy`):
  `Visibility: Auto|Public|Private`, `Isolation: IsolationFresh|IsolationAllowPooled`,
  and `Cache: CachePolicyAuto|CachePolicyBypass`. The zero value is private, fresh and
  cache-denied. `Visibility: Public` with the default `IsolationFresh` and
  `CachePolicyAuto` is cache eligible (a hit skips VM creation and a miss uses a fresh
  VM). Adding `Policy.Isolation = IsolationAllowPooled` permits VM reuse for
  audited public workloads without coupling to caching. A pooled VM retains
  module closures and mutations to existing objects despite cleanup of new
  globals, storage, timers, and pending work.
- Application context needs a separate `ContextIsPublic` assertion and a
  `CachePartition` to enter the shared cache. Credentials, private host
  classification, mutating methods, restrictive host headers, and invalid
  policy enums fail closed or take precedence over Public and custom cache
  keys. `Policy.Cache = CachePolicyBypass` skips lookup/coalescing/storage while
  preserving the applicable VM isolation choice and never grants pooling.
- `SiteConfig.FallbackOn5xx` and `HandlerOptions.FallbackOn5xx` are boolean
  (default false). Status fallback is strictly limited to buffered 5xx SSR
  responses; intentional 2xx JSON/text/XML responses pass through unchanged.
  HTTP error mapping, commitment and fallback eligibility are shared across
  Handler, Site and PocketBase, with redacted public errors and no fallback
  after commitment, on client cancellation, or for denied/disallowed paths.
- **Pre-release API changes (#232, #244).** `FetchOptions` now nests
  `Policy RenderPolicy` and removes `Visibility`, `Sensitive`,
  `AllowPooledVM`, `FreshVM`, and `BypassCache`. `runtime.RunOptions` and
  `runtime.CallOptions` remove the redundant `FreshVM` field; the zero value is
  fresh and `AllowPooledVM` is the single pooling opt-in. `SiteConfig.FallbackOn5xx`
  is a boolean instead of `*bool`, and status fallback is strictly buffered 5xx
  (2xx JSON/text/XML no longer falls back). PocketBase maps missing bundles to
  503 instead of 404, matching Handler and Site.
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
  returns an error even on a would-be hit. Explicit dev reload compares entry
  bytes; fixed and byte-backed bundles need only a revision read after
  publication. A new revision retires previous entries, misses and refreshes
  together.
- [Runtime entries](DOCS.md#bundle-byte-limits) over 16 MiB fail to load.
  External maps over 16 MiB lose diagnostic mapping. Custom filesystems
  must support reading through `Open`, even if they implement `ReadFile`.
- `PoolSize` bounds idle retention. Set `MaxConcurrent` to bound active VM creation.
  `MaxIdleTime` evicts on later acquisition, not through a background reaper.
- On `runtime.Config`, `fetch.Config`, renderer `Config`, `SiteConfig`,
  `email.Config`, and `CacheConfig`, zero selects the documented default,
  positive values set an explicit bound, and negative values fail
  `ValidateConfig()`/`Validate(ctx)`/`NewSite` unless the field explicitly
  documents a named sentinel (`runtime.NoTimeout`, `runtime.Unlimited`, or
  `runtime.FailFast`). Negative bounds are never silently replaced with
  defaults. The opt-ins apply to Fetch and extensions.
  - `MaxPendingAsync` defaults to 32 unsettled tasks per run, including queued
    completions and rejects negative bounds. Canceling a task frees its pending slot immediately.
  - `MaxAsyncWorkers` defaults to 256 workers per runtime. Canceled workers
    occupy slots until they return. [Dispatch](ARCHITECTURE.md#async-extensions)
    refuses excess work immediately. Fetch rejects its promise.
  - `MaxPendingTimers` defaults to 4096 active timers per VM, counting
    zero-delay, delayed, and interval timers together. Overflow throws a JS
    TypeError. Clearing a timer or firing a non-interval timer frees its slot
    immediately; an active interval keeps one slot across firings. Bundle
    initialization zero-delay timers can run during the first request. Run exit
    drops remaining callbacks before cleanup hooks.
  - `MaxTimerTicks` defaults to 4096 cumulative timer callbacks per execution,
    covering zero-delay, delayed, and interval callbacks. Exceeding it returns
    `runtime.ErrTimerTickLimit` (`pbssr: timer tick limit reached`). The counter
    resets at run start/end; `DrainZeroTimers` respects the same cumulative
    budget.
- `RenderTimeout` (`runtime.NoTimeout` disables) sets a deadline. Native code must honor cancellation. HTTP request-body reads
  happen before that timer; configure HTTP server read deadlines too. Buffered
  response size checks happen after JS body collection, so they are not heap quotas.
- `Warmup(ctx, n)`/`SiteConfig.Warmup` pre-initialize reusable VMs only for
  workloads opting into `AllowPooledVM`/`IsolationAllowPooled`. `Validate(ctx)`
  compiles and caches the program per revision without retaining idle VMs.
  `email.Renderer` always uses fresh VMs and exposes no `Warmup`; use
  `Validate`/`ValidateTemplates`. A single-use preinitialized VM pool is
  deferred post-v0.1.
- Extension modules may declare narrow capabilities via the optional
  `runtime.CapabilityProvider` interface (for example
  `pbssr/asynccontext` -> `node.async_local_storage.run` partial and
  `pbssr/nodejs` -> its installed subsets). Manifest `requires` entries use
  plain IDs for required `supported` status or the explicit `<id>.partial`
  suffix to accept partial support; the v2 manifest layout is unchanged.
  Module global registrations fail fast on conflicts unless the module declares
  intentional core overrides via `runtime.GlobalOverrideProvider`.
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
