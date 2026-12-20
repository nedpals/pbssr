# Architecture and reliability evaluation

> **Historical provenance:** Issue, pull-request, and consumer-app references
> in this report come from an earlier private development repository. They are
> not publicly accessible from this repository, and consumer checks do not run
> in the PBSSR checkout.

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

- **`pbssr/runtime`** owns [bundle loading and reloading](../../guides/runtime/lifecycle-and-bundles.md), VM acquisition, timers, `DispatchAsync` and cleanup. `runtime.Config.Execution` applies to every run and call.
- **`pbssr/fetch`** installs `fetch()`, `Headers`, `FormData`, `Request`, `Response` and `location` on fresh and pooled VMs. It reads the per-request `RequestScope` from `context.Context`.
- **Root `pbssr`** (`Renderer`, `Site`, `ResponseCache`, `Handler`): Attaches `fetch.New(...)` (plus any custom `Runtime.Modules`) to an underlying `*runtime.Runtime` (exposed via `Renderer.Runtime()`), adapts HTTP `Fetch`/`ServeFetch`, and aliases `Stats` and sentinel errors (`ErrBundleNotFound`, `ErrBusy`, `ErrClosed`, `ErrRequestBodyTooLarge`, `ErrResponseBodyTooLarge`, `ErrFetchLimitExceeded`) to their canonical definitions in `pbssr/runtime` and `pbssr/fetch`.

`Renderer` defaults to fresh VMs. `PoolConfig` defaults to 500 runs per VM and five minutes of idle time. `MaxIdle` bounds retained VMs per pool. `MaxConcurrent` limits active work across both branches of `AutoConfig`.

`pbssr.NewSite(SiteConfig)` validates configuration before filesystem work. A production Site warms each pool with a positive `PoolConfig.Warmup`. `Renderer.Fetch.Handler` takes precedence over `SiteConfig.Handler` for in-process Fetch. `SiteConfig.Stream` writes chunks through `Renderer.ServeFetch` and bypasses the cache.

Disk builds require `server/ssr/pbssr-manifest.json` with `clientDir`. Site opens that directory as an `os.Root`. For a caller-supplied filesystem, Site uses `fs.Sub(files, clientDir)` when `clientDir` is present. Otherwise it serves the supplied filesystem directly. The caller must restrict reads to client assets.

`Renderer()`, `Cache()` and `StaticFS()` return borrowed references. Site shutdown closes its renderer, cache and disk root. The caller retains ownership of `PublicFS`.

HTTP, direct calls and email default to fresh VMs. Fresh and pooled execution share equivalent request, result, cancellation and capability contracts. Their VM lifecycle differs: fresh VMs run `OnDispose` after each execution, while pooled VMs run `OnReset` and can retain VM/native resources until recycle or disposal. Explicit pooling includes authenticated requests. `pbssr.Auto()` selects fresh VMs for credentialed requests, PocketBase auth and methods other than GET and HEAD. It pools anonymous GET and HEAD requests. `AutoConfig.Classify` replaces the entire built-in test, including credential checks. VM selection and cache eligibility are independent. See the [security guide](../../guides/security.md).

`Runtime.OnInitVM` runs after Web API installation and before bundle execution so hosts can inject custom Go helpers or PocketBase's `jsvm` bindings.

`NewResponseCache` borrows a renderer and shares eligible buffered responses across callers. It enforces mandatory request and response sharing restrictions independently of VM selection. A Site owns its cache and requires `Cache.Allow` for catch-all routes. After checking access, a host can opt in one render with `ServeCachedPage`. External storage uses the `CacheStore` seam. `pbssr/cache/redis` is an independent module with zero Redis dependencies in core `pbssr`. #288 implements active-primary generation rotation, stale-token rejection after metadata loss and conditional corrupt-record recovery, with tests listed in the [traceability matrix](../verification/security-traceability.md). Final candidate verification is still pending in #140. The invalidation guarantee covers the active primary only and does not extend to asynchronous replication, replica reads, failover or restore.

### Ownership and lifetime layers

Keep these six lifetimes separate; sharing one must not imply sharing another:

1. **Compilation:** bundle source bytes become a validated Goja program for a configured global name. Compilation is keyed by source digest and contains no request data. A reload or changed source can produce a new candidate; only a validated candidate publishes.
2. **VM and build generation.** Each published revision can retain idle VMs in up to two pools. Cleanup clears execution timers, tasks and storage. Module closures can survive. When a new revision replaces the old one, active owners finish on their original revision and dispose of their VMs.
3. **Request / app instance:** every actual render prepares independent, bounded, JSON-compatible inputs and creates its own application objects inside `fetch()` (for example `createApp(initial)` creating a store, router and query client). The request scope covers the VM run, active/sub contexts, lazy response stream pulls, execution-scoped timers/async tasks and optional ALS propagation until response consumption finishes or the request cancels. A cache hit skips VM acquisition and app construction completely.
4. **Backend / data cache:** databases, PocketBase records, remote APIs and application caches owned by the host. PBSSR does not discover dependencies or invalidate them automatically; the host changes/forwards data and explicitly invalidates response cache keys, partitions or prefixes when public data changes.
5. **Shared response cache.** Entries, in-flight work and background refreshes use the runtime revision, method, resolved origin, request URI, `CachePartition`, `KeyFunc` variant and `Accept-Encoding` values. Hits skip VM acquisition. Misses and refreshes use the same prepared input snapshot as lookup. The host must limit sharing to public routes. Optional external storage fills the same seam through `CacheStore`; core `ResponseCache` keeps mandatory privacy and response checks in both cases. The optional `pbssr/cache/redis` adapter implements active-primary invalidation, stale-generation rejection after metadata loss and conditional corrupt-record recovery (#288). Final candidate verification is still pending in #140. Asynchronous replication, replica reads, failover or promotion and restore can lose generation metadata or rotations; the host owns the Redis client and recovery guidance in the adapter GoDoc and [caching guide](../../guides/hosting/caching-and-isolation.md#shared-external-cache-cachestore-and-pbssrcacheredis).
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

Keep request data out of shared globals, module state and native extensions. The negative control in `request_scope_test.go` retains a mutable singleton. A fresh VM starts over on each request. A pooled VM can observe the previous seed and counter even after global cleanup. `PoolConfig.DisableGlobalCleanup` also preserves properties added to `globalThis`.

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
- `AsyncLocalStorage` propagates context within an execution. Use fresh VMs for private pages to avoid sharing JavaScript heap state across requests.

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
- Each idle VM retains its own JavaScript heap. Budget memory for both pools when both branches reuse VMs. Tune `MaxIdle`, `MaxRunsPerVM` and `MaxIdleTime` against measurements for the deployed bundle.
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

### Contract map, ownership, and stability

This section is the canonical map for module ownership, safe defaults and public stability classification. [Security model](../verification/security-model.md) owns security guarantees, [compatibility and limits](../../guides/compatibility.md) records declared peer ranges, tested evidence and upstream support, and GoDoc remains authoritative for exported signatures and defaults.

| Contract | Owner | Safe default or boundary |
| --- | --- | --- |
| Trusted JS execution, resource limits, lifecycle | `pbssr/runtime` | Fresh VM default; explicit grants; bounded supported work and I/O; native noncooperation documented. |
| Explicit capabilities | `runtime.Module`, `pbssr/fetch` grants, optional `pbssr/nodejs` | In-process and outbound Fetch denied until granted; email starts without Fetch bindings; host owns auth and origin. |
| HTTP/Web Fetch translation | `pbssr` (`Renderer`), `pbssr/fetch` | Explicit handler and route allow policy; dial-time address checks on built-in outbound transport; custom transports are host-owned. |
| Request-local app construction and selected state transfer | Application plus optional JS helpers (`pbssr/server`, `pbssr/react`, `pbssr/client`, `pbssr/asynccontext`) | Construct request state per request; ALS propagates context only; browser bootstrap is explicit and host-owned. |
| Versioned executable artifacts | Vite build descriptor (`pbssr/vite`, manifest v2) | Writers emit v2 per target; readers reject unknown versions and target kinds; private artifacts stay out of client output. |
| Static hosting, caching, fallback | `pbssr` (`Site`, `Handler`, `ResponseCache`), `pbssr/pocketbase` | Shared caching disabled by default; mandatory privacy checks independent of VM selection; `CacheStore` optional and host-owned. |
| Optional shared cache adapter | `pbssr/cache/redis` | Independent module; #288 implements active-primary generation checks and conditional repair, with tests in the traceability matrix. Final candidate verification is still pending in #140; failover and restore can lose rotations. |
| Routing, authorization, product logic, persistent jobs | Host application | Application-owned; PBSSR does not provide authentication, CSRF protection or general HTML sanitization. |

Fresh VMs are the default for HTTP rendering, direct runtime calls and email. In-process and outbound Fetch start denied, and automatic credential forwarding is off. Shared caching requires explicit composition, and streaming bypasses sharing. Library-generated errors carry `private, no-store`, production diagnostics are redacted, and there is no implicit shell fallback. See the [security model](../verification/security-model.md) for the normative contract.

| Stability class | Meaning | Examples |
| --- | --- | --- |
| Stable-intended core and convenience | Public interface expected to remain the supported path within v0.1.x, subject to the pre-1.0 version policy | `Bundle`, `Call`, `Invoke`, `Runtime`, `runtime.Module` interface, `Renderer`, `Site`, `ResponseCache`, Fetch entry and explicit transport, `email.Message`, Vite targets, manifest v2 ABI. |
| Advanced integration | Supported with ownership, capability or version caveats; audit before pooling or production use | Privileged hook implementations (`InitVM` native capabilities, `OnInitVM`), raw Goja access, custom transports, loaders and observers, `pbssrtest`/`fetchtest`/`emailtest`, `CacheStore` seam. |
| Experimental | Available for evaluation; behavior or compatibility may change without the stable-intended guarantee | Svelte 5 async SSR with `asynccontext`, Solid async and streaming SSR, TanStack Router experimental paths. |
| Internal or unsupported | Not public contract or intentionally out of scope | `internal/` packages, full Node.js, full browser DOM, full ECMA-402/CLDR parity, React Server Components, metaframework deployment adapters, untrusted JS sandbox. |

Interface stability is separate from optional-module readiness. `runtime.Module` is the stable-intended extension interface; privileged hook implementations and raw Goja access stay advanced. Optional surfaces have distinct readiness:

| Optional surface | Interface class | Current readiness |
| --- | --- | --- |
| `pbssr/nodejs` | Advanced integration | Partial Node compatibility subset only; no full Node parity, filesystem loading blocked by default, and classified experimental in the compatibility matrix. |
| `pbssr/asynccontext` | Advanced integration | Minimal `AsyncLocalStorage.run`/`getStore` subset; context propagation only, not an isolation boundary; experimental in the compatibility matrix. |
| `pbssr/cache/redis` | Advanced integration | Adapter present; #288 implements active-primary generation checks and conditional repair, with tests in the traceability matrix. Final candidate verification is still pending in #140; nothing beyond the active-primary scope is guaranteed. |

The exported Go API audit (#234) retained adapter seams and pruned internal helpers; GoDoc and compiling examples define exact identifiers. This map classifies surfaces rather than every symbol. Pre-1.0 version and release process are in [release maintenance](../maintenance/releasing.md); vulnerability reporting and security-fix support are in [SECURITY.md](../../SECURITY.md).

### Artifact ABI compatibility

| Artifact | Current ABI | Reader/writer compatibility |
| --- | --- | --- |
| Host manifest (`server/<target>/pbssr-manifest.json`) | Schema `version: 2`, `kind` (`ssr`, `email`, or `library`), stable `entry`, `global`, optional `requires`/`clientDir`/`template`, optional immutable `generation` | Writers emit only v2 at canonical per-target paths; `LoadTargetManifest`/`LoadBuildManifest`, `Site`, `email.New`, and `pbssr-check` reject unknown versions, invalid kinds, and mismatched target kinds. |
| Private generations (`server/<target>/.pbssr-generations/<id>/`) | Complete immutable bundle, private `.map`, manifest snapshot, SSR template copy; manifest pointer swap is the commit | Readers pin generation paths through `EffectiveEntry/Map/Template`; old generations are retained for in-flight/pinned readers until operator pruning. |
| Public client assets (`client/`) | Vite content-hashed assets plus shell | Builds are additive by default so old HTML/generation templates can keep fetching old hashed assets during rolling deploys; rollback restores the target manifest pointer without rewriting past generations. |

[Deploy a PBSSR application](../../guides/deployment.md) records the rollout, rollback,
old-asset retention, and safe private-generation pruning procedures for these surfaces.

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

### Maintainability scorecard assessment

- **Ordinary Go/JS APIs:** Configuration uses ordinary Go interfaces and structs with GoDoc as the field catalog. No mandatory pipeline framework or public plan type is required for request handling.
- **Independently testable policy:** `Execution`, `ResponseCache` privacy, Fetch grants, `CacheStore` contracts and extension modules can be tested without starting an application; real-VM helpers live in `runtimetest`, `pbssrtest`, `fetchtest` and `emailtest`.
- **No hidden authority:** Capabilities are descriptive only, Fetch and in-process dispatch require explicit grants, and authentication, origin resolution, response headers and browser bootstrap stay with the host or documented owner.
- **Fewer consumer-specific integration decisions:** Shared document, stream, routing, email and test helpers are adopted by both consumers; the LOC table above records retained app-specific logic.
- **Replacement escape hatches:** `runtime.Module`, `nodejs.New`, custom transports, filesystem and registry options, `CacheStore`, and adapter seams allow replacement without reorganizing an application.
- **Adoption rule:** Add abstractions only when they reduce net complexity and are demonstrated in actual consumers. The optional Redis adapter's active-primary behavior is from #288; final candidate verification is still pending in #140, and it is not treated as a cross-replica guarantee beyond that scope.

### Go API audit decisions & deferrals (#234)

- **Canonical `email.Config`:** Removed the four redundant flat bundle fields (`BundlePath`, `BundleBytes`, `BundleName`, `GlobalName`) from `pbssr/email.Config`. Explicit bundle overrides now flow exclusively through `Runtime: runtime.Config{Bundle: runtime.BundleFile/BundleFS/BundleBytes(...), GlobalName: ...}`; `Dir`, `FS`, and `Dev` remain solely for manifest-driven (`server/email/pbssr-manifest.json`) discovery and disk dev reload.
- **Pruned internal helpers:** Unexported `runtime.FormatJSValue` (`formatJSValue`) and `fetch.ExtractHeadersInto` (`extractHeadersInto`), which had no external callers.
- **Retained adapter seams:** Kept custom-adapter seams on `pbssr.Site` (`PreparePageOptions`, `RenderPageResponse`, `ResolveRequest`, `ShouldFallback`, `SitePath`, `StaticCacheControl`, `IsPrivatePath`, `ServeShellForRequest`, `TryServeFallbackShell`, `Shell`), `runtime.Module`/`ModuleFunc`, `CapabilityProvider`, `GlobalOverrideProvider`, `StreamContextProvider`, `AsyncContextProvider`, `runtime.NewWithEntryCheck`, and policy/decision observer helpers so separate Go modules (`pbssr/pocketbase`, custom HTTP frameworks, and extensions) can integrate without importing internal packages.
- **Package GoDoc & compiling Examples:** Added package-level `doc.go` / header documentation covering ownership, concurrency, zero-value behavior, and failure semantics across all 7 production packages, plus compiling `Example*` tests in `pbssr/example_test.go`, `pbssr/runtime/example_test.go`, and `pbssr/email/example_test.go`.
