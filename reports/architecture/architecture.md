# Architecture and reliability evaluation

## Audit of the original `place-app` implementation

The prototype in `place-app/server/pbssr` proved that a React 19 + TanStack Router + TanStack Query bundle can render inside Goja with in-process PocketBase subrequests, context cancellation (`vm.Interrupt`), and escaped bootstrap JSON for its script context. Several assumptions held for `place-app` specifically but broke down as a general SSR runtime:

1. `sync.Pool` VM retention: Go's garbage collector clears `sync.Pool` on every GC cycle, forcing cold re-evaluation of the full JS bundle under memory pressure and leaving no way to warm up, cap idle count, evict idle VMs, or recycle VMs after a fixed number of renders.
2. Unconditional `window = globalThis`: Setting `window` on the server breaks `typeof window === 'undefined'` SSR checks used across React, Vue, Svelte, Preact, and browser UI libraries, causing runtime crashes when client-only guards think they are in a browser.
3. Broken `instanceof` on Go-backed constructors: `URL`, `URLSearchParams`, `TextEncoder`, and `TextDecoder` returned plain `vm.NewObject()` instances without binding constructor prototypes, so `new URL(...) instanceof URL` evaluated to `false`.
4. Shared storage map: `localStorage` and `sessionStorage` wrote to the same Go map (`ctx.storage`) and omitted `key(index)`.
5. GET/HEAD and UTF-8 string-only `Fetch`: `Renderer.Fetch` rejected `POST`/`PUT`/`PATCH`/`DELETE`, `Request` rejected any body, `Response` rejected anything except strings or `null`, and `http.go` forced `.text()`, corrupting binary responses and blocking Web Streams frameworks.
6. Synchronous subrequests and missing body/redirect handling: `fetch()` blocked the VM goroutine (so `Promise.all` ran sequentially), `fetch(new Request(url, { body }))` dropped the body, passing `Uint8Array` or `FormData` called `.String()`, redirects were never followed, and subrequest counts were unbounded.
7. Event-loop and Web API gaps: `drainZeroTimers` stopped after a hardcoded 128 ticks without checking `ctx.Err()` or promise settlement, `await` ignored custom thenables, `structuredClone` used `JSON.parse(JSON.stringify(...))`, `TextEncoder.encodeInto` miscounted UTF-16 code units, `TextDecoder` ignored `fatal`, BOM stripping, and `{ stream: true }`, `Intl` was a minimal English-only JS stub with no IANA timezones, and `ReadableStream`/`WritableStream`/`TransformStream`/`Blob`/`File`/`DOMException`/`EventTarget`/`crypto.subtle` were absent.
8. Bundler and deployment coupling: `pbssr` only loaded bundles from disk paths (no `embed.FS` or `[]byte`), had no `OnInitVM` hook for attaching PocketBase JSVM bindings, had no response cache or singleflight coalescing, and `pb-ssr.ts` hardcoded Vite 8 `rolldownOptions`.

## Changes in the extracted `pbssr`

### VM pool, state separation, and caching

`pbssr` is layered into a general-purpose Goja runtime package (`pbssr/runtime`), a bolt-on Web Fetch module (`pbssr/fetch`), and the root HTTP/SSR adapter (`pbssr`):

- **`pbssr/runtime`** (`runtime.Runtime`, `runtime.VM`, `runtime.Module`): Owns [bundle loading and reloading](../../guides/runtime/lifecycle-and-bundles.md), the bounded VM channel pool (`PoolSize`, `MaxRendersPerVM`, `MaxIdleTime`, `Warmup`, `Close`, `Shutdown`, `Stats`), `Run`/`Call`/`CallWithOptions` execution, the single-threaded `Await` multiplexer (execution-scoped zero-delay/delayed/interval timer scheduler + `DispatchAsync`), global cleanup (`snapshotGlobals`/`cleanGlobals`), and core Web platform APIs.
- **`pbssr/fetch`** (`fetch.Module`, `fetch.New`, `fetch.Enable`, `fetch.WithRequest`): A bolt-on `runtime.Module` that installs `fetch()`, `Headers`, `FormData`, `Request`, `Response`, and `location` on pooled VMs, reading per-request `RequestScope` (`Location`, `SubrequestHeaders`, `Handler`) from `context.Context`.
- **Root `pbssr`** (`Renderer`, `Site`, `ResponseCache`, `Handler`): Attaches `fetch.New(...)` (plus any custom `Runtime.Modules`) to an underlying `*runtime.Runtime` (exposed via `Renderer.Runtime()`), adapts HTTP `Fetch`/`ServeFetch`, and aliases `Stats` and sentinel errors (`ErrBundleNotFound`, `ErrBusy`, `ErrClosed`, `ErrRequestBodyTooLarge`, `ErrResponseBodyTooLarge`, `ErrFetchLimitExceeded`) to their canonical definitions in `pbssr/runtime` and `pbssr/fetch`.

`Renderer` uses `runtime.Runtime`'s bounded channel pool with the following defaults (`RenderTimeout: 3s`, `MaxConcurrent: max(2, min(8, GOMAXPROCS))`, `MaxRendersPerVM: 500`, `MaxIdleTime: 5m`, `MaxFetchCount: 32`, `MaxFetchResponseBytes`/`MaxResponseBodyBytes: 8 MiB`, `AllowJSCredentials: false`). Idle VMs survive Go GC cycles, `MaxRendersPerVM` limits reuse, `MaxIdleTime` reclaims VMs after traffic spikes, and `Close()` detaches idle VMs and rejects new work with `ErrClosed`.

`pbssr.NewSite(SiteConfig)` builds on `Renderer` and `ResponseCache` to provide a framework-agnostic `net/http` `Site` (`ServeHTTP`, `ServePage`, `ServeShell`, `Fetch`, `StaticFS`, `Validate`, `Close`, `Shutdown`, and production `Warmup`). `NewSite` validates configuration before filesystem work. `SiteConfig.Handler` sets the in-process `fetch()` target (with `Renderer.Fetch.Handler` taking precedence if both are set), and `SiteConfig.Stream` enables incremental chunked streaming via `Renderer.ServeFetch` while bypassing `ResponseCache`. Disk builds require `server/ssr/pbssr-manifest.json` with `clientDir`; `NewSite` opens that directory as an `os.Root`. For a caller-supplied filesystem, `NewSite` scopes static serving via `fs.Sub(files, clientDir)`, or serves the supplied filesystem as provided when `clientDir` is omitted. Make sure a supplied filesystem blocks reads outside its intended client assets. `Renderer()`, `Cache()`, and `StaticFS()` are borrowed references; closing or shutting down a Site closes the underlying Renderer and cache, and closes only a Site-owned disk root, never a host-supplied `PublicFS`.

After the bundle loads, `initVM` records the enumerable keys on `globalThis`. Between renders, `reset()` tries to remove new enumerable keys unless you set `DisableGlobalCleanup`. HTTP renders and direct runtime calls use a single-use VM by default. Direct calls can opt in with `RunOptions.AllowPooledVM` or `CallOptions.AllowPooledVM`. The HTTP `RenderPolicy` permits reuse only for public renders that explicitly set `Isolation: IsolationAllowPooled`; the zero value defaults to a fresh VM, and isolation is independent from response cache eligibility. Go process state remains shared. See the [security guide](../../guides/security.md).

`Runtime.OnInitVM` runs after Web API installation and before bundle execution so hosts can inject custom Go helpers or PocketBase's `jsvm` bindings.

`pbssr.ResponseCache` adds bounded LRU/TTL caching, singleflight coalescing for concurrent misses on the same key, and Stale-While-Revalidate background refreshes without external dependencies.

### Ownership and lifetime layers

Keep these six lifetimes separate; sharing one must not imply sharing another:

1. **Compilation:** bundle source bytes become a validated Goja program for a configured global name. Compilation is keyed by source digest and contains no request data. A reload or changed source can produce a new candidate; only a validated candidate publishes.
2. **VM / build generation:** each published runtime revision owns a bounded pool of initialized Goja VMs. A pooled VM retains its module-scope closures and JS heap across runs; run cleanup clears execution timers/tasks/storage and removes stray enumerable globals, which is not heap isolation. Reload, supersede, recycle, idle expiry and close discard or drain VMs from the old generation. Active owners finish on their original revision and dispose their VM on return.
3. **Request / app instance:** every actual render prepares independent, bounded, JSON-compatible inputs and creates its own application objects inside `fetch()` (for example `createApp(initial)` creating a store, router and query client). The request scope covers the VM run, active/sub contexts, lazy response stream pulls, execution-scoped timers/async tasks and optional ALS propagation until response consumption finishes or the request cancels. A cache hit skips VM acquisition and app construction completely.
4. **Backend / data cache:** databases, PocketBase records, remote APIs and application caches owned by the host. PBSSR does not discover dependencies or invalidate them automatically; the host changes/forwards data and explicitly invalidates response cache keys, partitions or prefixes when public data changes.
5. **Shared response cache:** each renderer/site owns its `ResponseCache`. Entries, in-flight work and SWR refreshes are scoped to the canonical key (method, resolved origin, URL/path/query, `CachePartition`, `KeyFunc` variant, `Accept-Encoding` values) and the runtime publication revision. Hits bypass VM acquisition and rendering. The prepared input snapshot used for key/privacy decisions is the same snapshot used for miss rendering and permitted SWR refresh. Only audited public GET/HEAD responses that pass mandatory privacy, status, Vary, Set-Cookie and size checks are shared.
6. **Browser state:** the client has its own JavaScript heap and may keep its own app instance, stores and router. Host-only `FetchOptions.Context` is the second argument to the JavaScript `fetch(request, context)` entry and is never automatically injected into HTML or browser bootstrap. Applications explicitly choose what becomes browser-visible bootstrap data.

### Prepared request inputs and request-owned stream scope

`FetchOptions.Context` is snapshotted to bounded JSON (currently 1 MiB) once per prepared execution, and mutable header sets are cloned in the same step. Caller maps/structs can therefore be mutated after preparation without racing with rendering or a background SWR refresh. Invalid or unrepresentable values (channels, functions, NaN, cycles, unsupported types) fail closed before VM acquisition, cache lookup or rendering rather than silently dropping context or changing privacy/cacheability. Cache `KeyFunc` callbacks receive a defensive copy of the serialized snapshot as `json.RawMessage`; rendering and refresh read the immutable snapshot directly. Standard Fetch `Request` semantics are preserved for method, canonical URL, optionally selected request headers and body. Incoming headers remain opt-in and host-only context stays separate from explicit browser bootstrap.

`ServeFetch` and buffered `Fetch` read lazy `ReadableStream` pulls while the VM run is still active. The stream reader has explicit `open` → `reading` → `completed`/`failed` → `canceled` transitions; cleanup cancels best effort on stream error, overflow, writer failure, panic, timeout or disconnect, releases the reader lock, and ends with the run. Lazy pulls and cancel callbacks therefore execute with the run's `activeCtx`/`subCtx`, execution-scoped timers and `DispatchAsync` slots available. When the run ends, all unawaited timers are dropped, derived contexts are canceled and queued worker completions are discarded; no request-owned JS callback survives into the next pooled run. There is no `waitUntil` or detached JS task facility: Go workers must honor their context and own resources the request no longer needs, while returned completions are owner-only and optional.

Optional ALS (`pbssr/asynccontext`, or `nodejs.New(nodejs.Options{EnableAsyncLocalStorage: true})`) propagates a run-scoped store through Goja Promise jobs, timers, host callbacks and `DispatchAsync` completions with generation-tagged snapshots. The `StreamContextProvider` extension also lets the runtime restore the most recent run-scoped frame around host-driven lazy stream pulls and cancellation within the same run; it is cleared at run start/end, reset, recycle and dispose, so expired tokens are inert and stale request access does not survive into another run. ALS remains context propagation only, not an authorization or heap-isolation boundary.

### Safe module-scope definitions and request-scoped objects

Safe at module scope: immutable function definitions, frozen constants, shared framework/library definitions, compiled template functions and dependency imports. Request-specific state belongs in objects created per execution in the entry handler, for example:

```ts
export function createApp(initial: InitialState) {
  const authStore = createStore<AuthState>(() => ({ user: initial.user }));
  const queryClient = new QueryClient();
  const router = createAppRouter({ authStore, queryClient, initial });
  return { authStore, queryClient, router };
}

export default async function fetch(request: Request, context: RenderContext) {
  const app = createApp(context.initial);
  return renderApplication(request, app);
}
```

Do not keep request data, auth/session objects, per-tenant caches or mutable request counters in module-scope `let`/objects/arrays, on `globalThis`, or in third-party/native extensions that retain inputs or results. Clearing globals or using ALS is not a reset helper or a sandbox. The negative-control test in `request_scope_test.go` deliberately keeps a mutable singleton: fresh VMs reset it per request, while pooled VMs observe its increment and previous seed across runs. This is why `IsolationAllowPooled` is opt-in only for audited public, stateless or request-scoped bundles, and why authenticated/private requests always run fresh and are never shared.

### VM ownership and lifecycle

A VM has one owner at a time. Register hooks in `Module.InitVM` and keep state specific to that VM in the hook closures. Modules can initialize different VMs concurrently. PBSSR calls hooks outside pool locks. Only the owner may use Goja or VM methods. A `DispatchAsync` worker must use Go data and return any Goja work as a completion for the owner.

1. PBSSR installs core APIs, runs modules in order, calls `OnInitVM`, evaluates the bundle, snapshots globals and resolves the entry. Register `OnDispose` as soon as you acquire each resource. Even a failure partway through a module runs the disposers registered so far. Warmup stops after initialization and attempts to pool the VM.
2. Each run installs its context and task queue, then calls `OnRunStart(ctx)` hooks in registration order. The first error or panic skips the remaining starts and the run callback.
3. Once the run context is installed, every exit cancels pending tasks and the subcontext, drops queued results and timers, then calls **all** `OnRunEnd` hooks in reverse registration order. End hooks must tolerate a skipped or incomplete start. The run context remains available through end and reset. Async dispatch is closed during cleanup.
4. On successful pooled runs still eligible for reuse, `OnReset` hooks run in reverse registration order before PBSSR clears storage and stray globals. A full pool, reload or close can still prevent return after reset.
5. Discarding a VM runs `OnDispose` hooks once in reverse registration order. This includes failed initialization, fresh runs, errors, timeouts, recycling, idle eviction and retirement. A successful reload detaches the old idle pool. Active owners finish on their original bundle and dispose their VMs on return. A failed load or initialization leaves the previous pool in place.

PBSSR converts initialization, run and hook panics to errors. After a cleanup panic PBSSR runs the remaining hooks in that phase and discards the VM. The owning operation reports errors, including disposal failures. Cancellation takes precedence over execution errors. `Shutdown` reports panics from idle disposal initiated by `Close`.

### Publishing a runtime bundle

The runtime serializes source checks and compilation. Concurrent owners can initialize separate VMs from the same candidate program. The first successful owner publishes it after resolving the configured global, before any run hook or callback. A later source observation can supersede a pending candidate, even when the source returns to the active bytes. Superseded candidates cannot publish. A superseded warmup stops quietly, while a run or validation that loses publication reports an error.

[Startup validation](../../guides/runtime/lifecycle-and-bundles.md#startup-validation-and-warmup) and adapter-owned publication checks verify callable exports in the same initializing VM outside pool locks before that owner can publish, without creating a duplicate validation VM. `pbssr.Renderer` (including `Site` and `ResponseCache`) and `email.Renderer` construct their runtimes with `runtime.NewWithEntryCheck` so `Run`, `Call`, `Warmup`, `CheckedRevision`, reload, and explicit `Validate` all enforce the owning layer's callable contract before swapping the revision . Standalone `runtime.New` retains generic global-only publication checks, and `Runtime.ValidateEntry` keeps its additional requirements local to the validating owner. A failed entry check cannot replace the current revision, advance the cache revision, or drain the standby pool.

Publication and close use the same lock as pool transfers. Initialization and disposal run outside both the load and pool locks. The publishing owner drains the detached pool after the swap. A cleanup failure is reported to that owner and leaves the new revision active. See the [revision tests](../../runtime/revision_test.go) and [shutdown barriers](../../runtime/shutdown_test.go).

### Async extensions

Use `VM.DispatchAsync` on the VM owner. Copy input into Go values first, including any slices backed by JS buffers. The worker must honor its context, close resources such as response bodies itself and leave all VM access to the returned completion. A worker can outlive both the request and the VM. A completion can be discarded, so cleanup that must happen belongs in the worker. Both the returned cancel handle and all VM/Goja operations are owner-only; although the cancel handle has type `context.CancelFunc`, it is not goroutine-safe.

```go
promise, resolve, reject := v.Goja().NewPromise()
cancel, err := v.DispatchAsync(func(ctx context.Context) func() {
    value, err := store.Get(ctx, key)
    return func() {
        if err != nil {
            _ = reject(v.Goja().NewGoError(err))
            return
        }
        _ = resolve(value)
    }
})
if err != nil {
    _ = reject(v.Goja().NewGoError(err))
} else {
    // Optional. Register only with a signal delivered on the owner.
    registerCancel(cancel)
}
return v.Goja().ToValue(promise)
```

Admission never waits. Refusal returns `(nil, err)` without launching work, where err preserves `errors.Is`/`errors.As` for `ErrNoActiveRun`, the run context error, `ErrPendingAsyncLimit`, or `ErrAsyncWorkerLimit`. There is no panicking variant. Fetch uses `DispatchAsync` and rejects the promise so callers can handle saturation cleanly.

Each run owns a distinct queue. Its identity tags workers and cancel handles with their generation. Only the owner settles tasks, either by canceling or by taking a result in `Await`. Settlement releases the pending slot before invoking any completion. A live worker panic reaches the owner through the same queue. Calling cancel twice is safe. Cancel suppresses a queued completion but leaves promise rejection to the binding. Detach signal listeners at run end and ignore retained listeners once the captured `SubContext().Done()` closes.

The [limits](../verification/compatibility.md) count a worker until it exits, even across cancellation, VM disposal or bundle reload. [Async tests](../../runtime/async_test.go) hold workers across those boundaries and exercise concurrent admission.

### Optional async context (`AsyncContextProvider` and `AsyncLocalStorage`)

`pbssr/runtime` owns a single optional Goja `AsyncContextTracker` adapter per VM behind `VM.SetAsyncContextProvider(runtime.AsyncContextProvider)`. Registering a second provider on the same VM fails with `runtime.ErrDuplicateAsyncContextProvider` rather than silently overwriting the first.

- **Boundary coverage:** The runtime captures and restores provider snapshots under exclusive VM ownership across Goja Promise / microtask jobs (via `SetAsyncContextTracker`), execution-scoped timers (`setTimeout` including positive delays, `setInterval`, `setImmediate`, and `MessageChannel` `postMessage` delivery), and `DispatchAsync` completion callbacks (including `pbssr/fetch` subrequests and async extensions).
- **Generation-tagged snapshots:** Every captured snapshot carries the VM's monotonic run generation (`runGen`). Run entry, run exit, reset, cancellation, recycle, and disposal advance or invalidate the generation and unwind any unbalanced tracker frames so expired snapshots from a prior or canceled run are discarded rather than resurrected into a subsequent pooled run.
- **Minimal `AsyncLocalStorage` (`pbssr/asynccontext` and `pbssr/nodejs`):** `pbssr/asynccontext` builds immutable copy-on-write frame maps keyed by per-instance storage IDs, implementing only `new AsyncLocalStorage()`, `run(store, callback, ...args)`, and `getStore()`. `pbssr/nodejs` exposes `node:async_hooks` and `async_hooks` (`{ AsyncLocalStorage }`) opt-in via `nodejs.New(nodejs.Options{EnableAsyncLocalStorage: true})` and rejects `nodejs.Init` with `nodejs.ErrAsyncLocalStorageRequiresModule`. Unsupported Node `async_hooks` APIs (`enterWith`, `exit`, `disable`, `AsyncLocalStorage.bind`, `AsyncLocalStorage.snapshot`, `AsyncResource`, `createHook`, `executionAsyncId`) remain omitted.
- **Not an isolation boundary:** `AsyncLocalStorage` propagates context within a single VM execution; it does **not** isolate module-scoped closures or heap state across requests. Authenticated or private requests still require fresh VMs (see [guides/security.md](../../guides/security.md)).

### Closing a runtime

`Close()` rejects new work, wakes slot waiters with `ErrClosed` and starts idle disposal without waiting for active owners. It is safe to call repeatedly, including from a hook.

`Shutdown(ctx)` calls `Close` and waits for admitted runs, validations, warmups, idle disposal and `DispatchAsync` workers to exit. Resource-owning wrappers expose consistent methods: `Renderer.Close/Shutdown(ctx)`, `Site.Close/Shutdown(ctx)`, `email.Renderer.Close/Shutdown(ctx)`, `pocketbase.Site.Close/Shutdown(ctx)`, and `ResponseCache.Close/Shutdown(ctx)`. `Site.Shutdown(ctx)` stops new work, cancels/drains cache background SWR refreshes, drains dev generation renderers, shuts down the underlying Renderer respecting `ctx`, and closes only Site-owned static roots. `Runtime()`, `Renderer()`, `Cache()`, and `StaticFS()` are borrowed references without ownership transfer. Call `Shutdown` outside owned operations to avoid waiting on yourself. If the grace period expires, PBSSR requests cancellation of active VM work, interrupts JavaScript and returns the caller's context error. Call `Shutdown` again with a new context to wait for completion.

Go code must cooperate with cancellation. Initialization and disposal hooks have no run context and must bound their own work. A worker can outlive run cleanup and VM disposal, so it must own any resources it still needs. The runtime cannot stop arbitrary Go calls or track goroutines started independently by an extension.

### Parallel subrequests and incremental streaming

The Fetch module lives in `pbssr/fetch`. `fetch.go` handles JS bindings and async dispatch. `target.go` validates and normalizes the HTTP(S) target before `transport.go` checks the route or destination policy on each hop. In-process dispatch requires `AllowFetch` and a handler. Outbound dispatch requires `AllowOutboundFetch` and the built-in transport in `outbound.go` checks resolved addresses at connection time. A custom `http.RoundTripper` owns the connection checks. Origin changes discard application headers and context values. `VM.Await` runs a single-threaded Goja multiplexer across due zero-delay and delayed timers, repeating intervals, ready `asyncDone` completions, and `activeCtx.Done()`, using one lazily allocated/reset Go deadline timer for the nearest heap deadline. `Promise.all([fetch('/a'), fetch('/b'), fetch('/c')])` therefore executes subrequests concurrently in Go while Goja itself is touched only on one goroutine. The per-run `SubContext()` signals cancellation to remaining subrequests.

`Renderer.Fetch` handles `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE`, and `OPTIONS` with bounded request bodies (`MaxRequestBodyBytes`, default 1 MiB) and response bodies (`MaxResponseBodyBytes`), reading raw bytes so binary payloads and buffered `ReadableStream` responses stay intact. `Renderer.ServeFetch` streams `ReadableStream` responses directly to an `http.ResponseWriter` chunk by chunk, calling `http.Flusher.Flush()` after each chunk. React 19 `renderToReadableStream` flushes its initial `<Suspense>` shell to the client before slow async subrequests finish. Both buffered and streaming readers stay inside the active VM run across lazy pulls; the stream scope and ALS restore behavior are described in [Prepared request inputs and request-owned stream scope](#prepared-request-inputs-and-request-owned-stream-scope).

### Web platform, Go-backed `Intl`, and `crypto.subtle`

All Go-backed constructors (`URL`, `URLSearchParams`, `TextEncoder`, `TextDecoder`, and `Intl.*`) preserve `instanceof`. `window` is omitted by default and available behind `Runtime.ExposeWindow` for browser-assumed bundles. `localStorage` and `sessionStorage` use separate per-request maps cleared on reset.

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

`pbssr/nodejs` lives in its own Go module and provides `nodejs.New(Options) runtime.Module` for `runtime.Config.Modules` (while retaining `nodejs.Init(Options)` as the raw `*goja.Runtime` `OnInitVM` escape hatch). The module implements optional `runtime.CapabilityProvider` (declaring its installed subsets such as `node.require`, `node.buffer`, `node.util`, `node.url`, `node.console`, and conditional `node.url.global` / `node.async_local_storage.run`, without claiming full Node compatibility) and `runtime.GlobalOverrideProvider` for configured URL/console replacements. Module global registrations are checked deterministically: accidental duplicate/conflicting globals or core overwrites fail with `runtime.ErrGlobalConflict` unless explicitly declared; capability metadata is inspection only and never Fetch/host authorization. Both run before bundle execution and before `snapshotGlobals()`, so enabled globals survive `cleanGlobals()` across pooled renders. Each `nodejs.New`/`nodejs.Init` call builds its own per-runtime `require.Registry` (never an ambient global registry), defensively clones `Options.Env` and `Options.NativeModules` at construction, rejects duplicate `require()` installation on the same VM (`ErrDuplicateRegistry`), and blocks filesystem loading by default. It enables `Buffer` (which subclasses `Uint8Array` and interoperates with `pbssr`'s `extractBytes`, `TextDecoder`, `crypto.subtle`, `Blob`, and `fetch`), exposes `util` and `url` via `require()`, and registers custom named native imports via `Options.NativeModules`. The default registry overrides `process` and `node:process` to restrict environment access and rejects conflicting overrides unless the caller supplies an explicit `Options.Registry`. The adapter leaves `goja_nodejs/eventloop` out because `eventloop` constructs its own `*goja.Runtime` and blocks on non-zero timers that conflict with SSR pooling and timeouts. See [guides/runtime/extensions.md](../../guides/runtime/extensions.md) for the full extension authoring contract and named native import bundler bridge.

### Vite Environment API assessment

`pbssr/vite` keeps its `closeBundle` secondary `build()` orchestration for v0.1.0 instead of adopting Vite's Environment API (`environments.ssr` / `createBuilder`). The current approach runs identically across Vite 5, 6, 7, and 8 (covering both Rollup and Rolldown), whereas Vite 5 predates the Environment API. Migrating to `environments.ssr` and `createBuilder` is deferred until Vite 5 support is dropped and a prototype proves simpler plugin inheritance for the ES2020 IIFE server bundle.

## Remaining limitations of Goja SSR

Goja is a pure-Go ECMAScript interpreter without a JIT compiler. Several constraints remain inherent to the engine and bundle model:

- Module-scoped JS singletons on pooled VMs: `reset()` clears Web Storage and timers and attempts to remove new enumerable globals, but JS module-scoped closures (`let cache = ...` or a shared store created at module load time) persist across pooled renders. Create request state inside `fetch()` via an app factory as shown above; see the negative-control test in `request_scope_test.go`. Audit bundle dependencies and data loaded from APIs before you enable VM reuse.
- Memory scales linearly with `PoolSize`: Each pooled `*goja.Runtime` holds its own JS heap for the bundle (~1.45 MiB per VM for the minimal React 19 fixture, and higher for large router/editor bundles). Size `PoolSize` and `MaxConcurrent` to container RAM and configure `MaxRendersPerVM` and `MaxIdleTime`.
- Execution-scoped timers, not a persistent event loop: `setTimeout` positive delays, `setInterval`, and `setImmediate` are scheduled only while a run is active and are bounded by `RenderTimeout`, `MaxPendingTimers` (active zero-delay/delayed/interval timers), and the cumulative `MaxTimerTicks` budget (`runtime.ErrTimerTickLimit`). Unawaited timers (such as a 5-minute background cache timer) are discarded at run end and never extend a completed render, while awaited timers remain eligible during the execution and stream pulls. Positive-delay and interval timers created during `InitVM`/`Warmup` are dropped; zero-delay initialization callbacks may run in the first request. There are no Node timer handle APIs (`ref`/`unref`), detached JS tasks/`waitUntil`, per-timer goroutines, or public clock injection hooks.
- Direct `$app` cancellation: Subrequests through `fetch()` receive the render `context.Context` and must honor cancellation when `RenderTimeout` expires. Direct `$app` queries bound via `pocketbase.BindJSVM` run synchronously in Go until the query returns because PocketBase's `core.App` query helpers do not accept a per-call context.
- ES2020 target and partial Web/Node surface: Bundles must target ES2020 (or earlier) as self-contained IIFEs without Node-only built-ins (`fs`, `net`, `node:stream`, full `node:async_hooks`; minimal opt-in `AsyncLocalStorage` with `run`/`getStore` is available via `pbssr/asynccontext` or `pbssr/nodejs`). Browser APIs like `WeakRef`, `CompressionStream`, and `Intl.Segmenter` are not implemented, and `Intl.DateTimeFormat` ships localized month/weekday names for common languages with English fallback.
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

The unified Vite plugin (`pbssr()` with explicit `ssr`, `email`, and `library` targets)
outputs public client assets to `dist/client/` and private server artifacts to a
collision-free per-target layout: `dist/server/<target>/` contains a stable entry and
private source map, a canonical versioned host descriptor (`server/<target>/pbssr-manifest.json`:
`version: 2`, `kind`, `entry`, `global`, optional `clientDir`/`template`/`requires`, plus
optional `generation` revision paths), and immutable generations under
`server/<target>/.pbssr-generations/<id>/`. Each publication writes a complete immutable
generation and commits by atomically replacing that target's manifest descriptor, which acts
as the revision pointer; stable paths are updated afterward for direct readers. Because
targets have independent manifests and generations, rebuilding email never rewrites the SSR
manifest or advances its revision/cache state. A failed client or secondary target build
exits non-zero, cleans staging directories, and leaves all previously published generations
intact. Identical output reuses the active generation, and old generations plus old hashed
client assets are retained for pinned/in-flight readers across rolling deploys.

Core `pbssr.Site` and PocketBase `RegisterSite` load `server/ssr/pbssr-manifest.json` and
consume the descriptor's effective generation paths instead of repeating bundle, template,
and global names, and scope disk static serving to `clientDir` via an `os.Root`. For
caller-supplied filesystems they use `fs.Sub(files, clientDir)` when `clientDir` is set.
Every `/server/...` path (all target manifests, bundles, source maps, and private generation
directories) returns HTTP 404 through both adapters. In disk development mode, Site pins the
manifest generation per request and uses a generation-bound renderer plus template. `PublicFS`
allows a complete build to be embedded in a Go binary, while disk builds retain development
reloads. `email.New` loads the email target manifest (`server/email/pbssr-manifest.json`)
when no explicit bundle override is set, and `pbssr-check` inspects explicit per-target
manifests and capability requirements. Application-specific auth, serialization allowlists,
routing, and privacy policies stay explicit.

### Artifact ABI compatibility

| Artifact | Current ABI | Reader/writer compatibility |
| --- | --- | --- |
| Host manifest (`server/<target>/pbssr-manifest.json`) | Schema `version: 2`, `kind` (`ssr`, `email`, or `library`), stable `entry`, `global`, optional `requires`/`clientDir`/`template`, optional immutable `generation` | Writers emit only v2 at canonical per-target paths; `LoadTargetManifest`/`LoadBuildManifest`, `Site`, `email.New`, and `pbssr-check` reject unknown versions, invalid kinds, and mismatched target kinds. |
| Private generations (`server/<target>/.pbssr-generations/<id>/`) | Complete immutable bundle, private `.map`, manifest snapshot, SSR template copy; manifest pointer swap is the commit | Readers pin generation paths through `EffectiveEntry/Map/Template`; old generations are retained for in-flight/pinned readers until operator pruning. |
| Public client assets (`client/`) | Vite content-hashed assets plus shell | Builds are additive by default so old HTML/generation templates can keep fetching old hashed assets during rolling deploys; rollback restores the target manifest pointer without rewriting past generations. |

`pbssr/docs/deployment.md` records the rollout, rollback, old-asset retention, and
safe private-generation pruning procedures for these surfaces.

This is interoperability at the Fetch/build/hydration seams, not emulation of every
metaframework. Framework-owned route manifests, serialization, server functions,
Node APIs, worker execution contexts, and lifecycle hooks need actual adapters and
versioned Goja fixtures. In particular, TanStack Router's official SSR facilities
are a better future seam than extending Place App's manual router glue, but their
transitive Node/serialization dependencies must be validated first. See
[framework contracts](framework-contracts.md) for primary sources and the migration
assessment. PBSSR does not claim drop-in Nitro, SvelteKit, or TanStack Start support.

## Consumer maintainability scorecard (#243) & Go API surface audit (#234)

### Consumer LOC & retained app-specific logic (`place-app` & `webdavao-site`)

Both reference consumers now sit cleanly on the canonical `pbssr` Go and JS packages with no redundant SSR/client state glue or legacy bundle aliases:

| Consumer | File | LOC | Role & retained app-specific logic |
| --- | --- | --- | --- |
| `place-app` | `place-app/web/src/entry-server.tsx` | 94 | Uses `pbssr/server` (`createHtmlResponse`, `extractTemplateAssets`); retains Place App auth sanitization, `headOnly` invite metadata rendering, and 403/404 permission masking. |
| `place-app` | `place-app/web/src/main.tsx` | 29 | Uses `pbssr/react` (`mountReactDocument`); retains PWA install/service-worker registration, offline cache startup, and legacy auth migration. |
| `place-app` | `place-app/web/src/entry-email.tsx` | 8 | Uses `pbssr/email` (`defineEmails`) for OTP and auth-alert templates. |
| `place-app` | `place-app/server/frontend_pages.go` | 122 | Uses `pocketbase.Site.Handle`, `ServePage`, `ServeShell`; retains private `Cache-Control: no-store` / `Vary: Cookie` headers and route-specific page handlers. |
| `place-app` | `place-app/server/auth_cookie.go` | 244 | App-owned PocketBase auth cookie signing/verification and SSR session hydration. |
| `place-app` | `place-app/server/auth_pages.go` | 680 | App-owned OTP login/welcome flows and SSR auth form state. |
| `place-app` | `place-app/server/mail.go` | 173 | Uses `pocketbase.NewMailer`, `email.NewTemplate[P]`, `ValidateTemplates`, and PocketBase OTP / AuthAlert hooks. |
| `webdavao-site` | `webdavao-site/web/src/entry-server.tsx` | 33 | Uses `pbssr/server` (`createHtmlResponse`, `extractTemplateAssets`); retains `headOnly` metadata rendering. |
| `webdavao-site` | `webdavao-site/web/src/main.tsx` | 19 | Uses `pbssr/react` (`mountReactDocument`) and `/index.html` canonicalization. |
| `webdavao-site` | `webdavao-site/web/src/entry-email.tsx` | 10 | Uses `pbssr/email` (`defineEmails`) for newsletter issue, welcome, and submission-alert templates. |
| `webdavao-site` | `webdavao-site/server/main.go` | 172 | Uses `pocketbase.RegisterSite` with `ResponseCache` + `InvalidateCollections`, plus newsletter/submission/OpenAjang/SEO routes. |
| `webdavao-site` | `webdavao-site/server/email_renderer.go` | 287 | Uses `email.New`, `email.NewTemplate[P]`, `ValidateTemplates`, and WebDavao's typed email props and subject fallbacks. |
| `webdavao-site` | `webdavao-site/server/site_api.go` | 703 | App-owned PocketBase newsletter/submission/feed HTTP API routes and query handlers. |

### Go API audit decisions & deferrals (#234)

- **Canonical `email.Config`:** Removed the four redundant flat bundle fields (`BundlePath`, `BundleBytes`, `BundleName`, `GlobalName`) from `pbssr/email.Config`. Explicit bundle overrides now flow exclusively through `Runtime: runtime.Config{Bundle: runtime.BundleFile/BundleFS/BundleBytes(...), GlobalName: ...}`; `Dir`, `FS`, and `Dev` remain solely for manifest-driven (`server/email/pbssr-manifest.json`) discovery and disk dev reload.
- **Pruned internal helpers:** Unexported `runtime.FormatJSValue` (`formatJSValue`) and `fetch.ExtractHeadersInto` (`extractHeadersInto`), which had no external callers.
- **Retained adapter seams:** Kept custom-adapter seams on `pbssr.Site` (`PreparePageOptions`, `RenderPageResponse`, `ResolveRequest`, `ShouldFallback`, `SitePath`, `StaticCacheControl`, `IsPrivatePath`, `ServeShellForRequest`, `TryServeFallbackShell`, `Shell`), `runtime.Module`/`ModuleFunc`, `CapabilityProvider`, `GlobalOverrideProvider`, `StreamContextProvider`, `AsyncContextProvider`, `runtime.NewWithEntryCheck`, and policy/decision observer helpers so separate Go modules (`pbssr/pocketbase`, custom HTTP frameworks, and extensions) can integrate without importing internal packages.
- **Package GoDoc & compiling Examples:** Added package-level `doc.go` / header documentation covering ownership, concurrency, zero-value behavior, and failure semantics across all 7 production packages, plus compiling `Example*` tests in `pbssr/example_test.go`, `pbssr/runtime/example_test.go`, and `pbssr/email/example_test.go`.
