# Extension authoring and Node compatibility

This guide defines the authoring contract for Go extensions targeting `pbssr/runtime`
and optional Node.js compatibility via `pbssr/nodejs`. See the runnable standalone
module in [examples/extensions](../examples/extensions/README.md) for complete sync,
async, and named native import implementations tested against real Goja VMs.

## 1. Module composition (`runtime.Module` and `nodejs.New`)

Extensions implement the small `runtime.Module` interface (or adapt a function with
`runtime.ModuleFunc`) and compose explicitly through `runtime.Config.Modules` (or
`pbssr.Config.Runtime.Modules`):

```go
rt := runtime.New(runtime.Config{
	Bundle: runtime.BundleFile("dist/server/entry.cjs"),
	Modules: []runtime.Module{
		nodejs.New(nodejs.Options{
			Env: map[string]string{"PUBLIC_APP_NAME": "MyApp"},
			NativeModules: map[string]require.ModuleLoader{
				"app:kv": kvmod.Loader(kvStore),
			},
		}),
		syncmod.New(syncmod.Options{Prefix: "app"}),
		asyncmod.New(asyncStore),
	},
})
defer rt.Close()
```

- `runtime.New` defensively copies `Runtime.Modules` at construction; mutating the
  caller's slice afterward cannot alter initialization.
- `nodejs.New(Options)` returns a `runtime.Module` backed by its own per-runtime
  `require.Registry`.
- `Runtime.OnInitVM` and `nodejs.Init(Options)` remain available as low-level raw
  `*goja.Runtime` escape hatches. Prefer `runtime.Module` and `nodejs.New` whenever
  an extension needs VM lifecycle hooks, `DispatchAsync`, or clean composition.
- **Extension-declared capabilities:** Implement the optional
  `runtime.CapabilityProvider` interface (`Capabilities() []runtime.Capability`)
  on a module to declare narrow installed API subsets for redacted capability
  inspection without changing the single-method `runtime.Module` interface.
  Capability IDs are lowercase dot-separated names (the `.partial` suffix is
  reserved for requirement opt-in syntax in manifests); empty, malformed,
  reserved, invalid-status, or conflicting declarations fail validation
  clearly. `pbssr/asynccontext` declares `node.async_local_storage.run` as
  partial (never full `node.async_hooks`); `pbssr/nodejs` declares its installed
  module subsets and only enabled options. Capability metadata is descriptive,
  not authorization: Fetch installation still requires separate destination and
  route policies.
- **Deterministic global/module collision policy:** PBSSR snapshots core globals
  before modules run and fails fast with `runtime.ErrGlobalConflict` if a module
  overwrites/removes a core global or another module writes a conflicting global,
  rather than depending on module slice order. Intentional core replacements
  must implement the optional `runtime.GlobalOverrideProvider`
  (`GlobalOverrides() []string`) naming existing core globals; declarations of
  unknown names fail with `runtime.ErrInvalidGlobalOverride`. `nodejs` declares
  configured `EnableGlobalURL` (`URL`, `URLSearchParams`) and `EnableConsole`
  (`console`) overrides. Native module registration conflicts are likewise
  rejected in `nodejs`; supplying an explicit trusted `Options.Registry` is the
  opt-in override path for its managed native modules.

## 2. Raw `*goja.Runtime` single-owner threading rules

Goja runtimes are strictly single-threaded. PBSSR enforces exclusive ownership per VM:

- **One owning goroutine at a time:** Only the goroutine currently executing `InitVM`,
  `OnInitVM`, a `Run`/`Call` callback, `OnRunStart`, `OnRunEnd`, `OnReset`, or
  `OnDispose` may touch `*goja.Runtime`, `*runtime.VM`, or any `goja.Value` /
  `goja.Object` / `goja.Promise` created on that VM.
- **Concurrent VM initialization:** Different VMs in the same `runtime.Runtime` can
  initialize and execute concurrently on separate goroutines. Keep mutable VM state
  inside per-VM closures created in `InitVM`, and protect any state shared across VMs
  (such as a Go store or cache) with Go synchronization.
- **No escaped Goja values:** Never send a `*goja.Runtime`, `*goja.Object`,
  `goja.Value`, or borrowed byte slice from `runtime.ExtractBytes` to another
  goroutine or retain it past the active callback. Copy JS inputs into Go values on
  the owning goroutine before dispatching background work.
- **No locks across hooks:** PBSSR invokes module initialization and lifecycle hooks
  outside internal pool locks. Extensions must likewise avoid holding shared mutexes
  across calls into JS or runtime hooks.

## 3. VM lifecycle hooks, ordering, and failure cleanup

During VM creation, `pbssr/runtime` executes in deterministic order:

1. Core Web Platform APIs (`URL`, `TextEncoder`, `Intl`, `crypto`, streams, timers).
2. `Runtime.Modules` in slice order (`mod.InitVM(v)`, skipping `nil` entries).
3. `Runtime.OnInitVM(v.Goja())` (if set).
4. Bundle execution (`RunProgram`).
5. `snapshotGlobals()` — all enumerable properties on `globalThis` installed by
   modules, `OnInitVM`, and bundle initialization become the baseline preserved across
   pooled VM reuse.
6. Entry global lookup (`Runtime.GlobalName`) and any adapter entry check.

Register per-VM hooks inside `InitVM(v *runtime.VM)`:

| Hook | Order across modules | When it runs |
| --- | --- | --- |
| `v.OnRunStart(func(context.Context) error)` | Forward (registration order) | At the start of each run after the run context and async queue are installed. First error or panic skips remaining starts and the run callback. |
| `v.OnRunEnd(func())` | Reverse (LIFO) | On every run exit after pending async tasks are canceled and all execution-scoped timers (zero-delay, delayed, and intervals) are cleared—even if `OnRunStart` failed partway or the run panicked. Must tolerate skipped starts. |
| `v.OnReset(func())` | Reverse (LIFO) | Only on successful pooled runs eligible for reuse, immediately before clearing `localStorage`, `sessionStorage`, stray globals, and any residual timers. |
| `v.OnDispose(func())` | Reverse (LIFO) | Exactly once when a VM is discarded: failed initialization, fresh runs, errors, timeouts, `MaxRendersPerVM` recycling, `MaxIdleTime` eviction, reload retirement, or `Close`/`Shutdown`. |

### Failure cleanup rules

- **Register `OnDispose` immediately after acquiring each VM-owned resource.** If
  module N returns an error or panics partway through `InitVM` (or if `OnInitVM`,
  bundle execution, or entry validation fails), PBSSR stops initialization, skips all
  later modules and bundle execution, runs all `OnDispose` hooks registered so far in
  reverse order, and discards the VM without publishing or pooling it.
- On a dev reload, a failed module initialization discards only the candidate VM and
  leaves the previously published revision and idle pool intact.
- Cleanup panics in `OnRunEnd`, `OnReset`, or `OnDispose` are recovered per hook so
  remaining peer hooks still execute, and the affected VM is retired.

### Execution-scoped timers and scheduling

JavaScript timers (`setTimeout`, `setInterval`, `setImmediate`, and
`MessageChannel`) are owned by the active VM execution, not a persistent Node-like
event loop:

- Timer callbacks run only on the owning goroutine inside `VM.Await` (or
  `VM.DrainZeroTimers` for zero-delay drain compatibility). Delayed timers and
  intervals are multiplexed with `DispatchAsync` completions and context
  cancellation; callbacks never run on worker goroutines.
- During `InitVM`/`Warmup`/`Validate` (outside an active run), zero-delay
  initialization callbacks may be retained for the first request, but
  positive-delay and interval timers return an ID without retaining callbacks.
  Cleanup hooks should not schedule timers.
- `MaxPendingTimers` bounds active zero-delay, delayed, and interval timers
  together; `MaxTimerTicks` is a cumulative per-execution callback budget and
  exhaustion returns `runtime.ErrTimerTickLimit`. Clearing a timer frees pending
  capacity immediately; active intervals hold one slot until cleared or the run
  ends.
- Run end, cancellation, timeout, reload, retirement, and disposal clear all
  timers before `OnRunEnd`/`OnDispose` hooks. `AbortSignal.timeout(ms)` uses the
  same scheduler and its listeners must still guard against expired runs.
- Extensions that need detached background work must own it in Go (for example a
  host service or a well-bounded `DispatchAsync` worker) rather than relying on
  unawaited JS timers. Do not add per-timer goroutines, timer handle `ref`/`unref`
  APIs, `waitUntil`, or a public clock API to core config; deterministic tests use
  the runtime's internal clock seam.

## 4. Async admission (`DispatchAsync`, bounds, cancellation, stale completions)

Extensions that perform I/O or blocking Go work MUST NOT spawn untracked goroutines
that touch Goja. Use the single canonical error-returning `v.DispatchAsync`
(there is no panicking variant):

```go
promise, resolve, reject := vm.NewPromise()
cancel, err := v.DispatchAsync(func(ctx context.Context) func() {
	// Background worker goroutine: Go data ONLY. Never touch vm or v here.
	val, getErr := store.Get(ctx, key)
	return func() {
		// Completion runs back on the VM owner goroutine inside v.Await().
		if getErr != nil {
			_ = reject(vm.NewGoError(getErr))
			return
		}
		_ = resolve(val)
	}
})
if err != nil {
	_ = reject(vm.NewGoError(err))
}
return vm.ToValue(promise)
```

Key guarantees and author obligations:

- **Non-blocking admission:** `DispatchAsync` never waits. It returns `(nil, err)`
  without spawning a goroutine when called outside an active run (`runtime.ErrNoActiveRun`),
  when the run context is already canceled (`ctx.Err()`), when per-run unsettled tasks
  reach `Runtime.MaxPendingAsync` (default `32`, `runtime.ErrPendingAsyncLimit`), or
  when runtime-wide active workers reach `Runtime.MaxAsyncWorkers` (default `256`,
  `runtime.ErrAsyncWorkerLimit`). `errors.Is`/`errors.As` work on the returned error;
  rejecting the JS Promise on refusal lets JS callers handle backpressure cleanly.
- **Owner-only cancel handle:** The returned `cancel` has type `context.CancelFunc`
  for convenience but calling it is owner-only and not goroutine-safe, like every
  other VM/Goja operation. Call it from the VM goroutine (for example an
  `AbortSignal` listener or completion callback); repeated calls on the owner are
  idempotent.
- **Cooperative cancellation:** The worker receives a child context derived from
  `v.SubContext()`, which cancels automatically on run exit, timeout, `Shutdown`
  grace expiry, or when the owner calls the returned `cancel()` function (for example
  from a JS `AbortSignal` listener). Go workers must honor `ctx.Done()` and release
  their own Go resources (files, DB cursors, HTTP bodies) because the completion
  closure may never run.
- **Worker accounting:** A worker holds its `MaxAsyncWorkers` slot until the worker
  function returns, even if the run timed out or the VM was disposed.
- **Stale completion safety:** Each run owns a distinct generation queue. If a worker
  finishes after its task was canceled, after the run exited/timed out, or after the
  VM was reused or retired, PBSSR drops the completion closure so stale work can never
  touch the VM or contaminate a later run.
- **AbortSignal cleanup:** If you attach an `AbortSignal` listener on the VM owner,
  guard it against `subCtx.Err() != nil` and detach it in `v.OnRunEnd(...)` so a
  retained signal from a previous run cannot fire later. `AbortSignal.timeout(ms)`
  schedules an execution-scoped positive-delay timer; in-flight Fetch subrequests
  are canceled through their task context when it fires, and the timeout timer is
  discarded at run end if the operation completes normally.

### Shutdown and borrowed ownership

Resource-owning wrappers expose consistent `Close()` (stop new work and start
draining) and `Shutdown(ctx)` (wait for bounded drain, canceling active work on
deadline expiry): `runtime.Runtime`, `pbssr.Renderer`, `pbssr.Site`,
`pbssr.ResponseCache`, `email.Renderer`, and `pbssr/pocketbase.Site` (plus
`Mailer`). `Site.Shutdown(ctx)` cancels/drains cache background SWR refreshes,
drains dev generation renderers, shuts down the underlying Renderer respecting
`ctx`, and closes only a Site-owned disk static root (never host-borrowed
`PublicFS`). `Runtime()`, `Renderer()`, `Cache()`, and `StaticFS()` return
borrowed references with no ownership transfer. Both methods are idempotent and
safe under concurrent/repeated calls; on deadline expiry call `Shutdown` again
with a fresh context to finish waiting.

### Resource limits and validation

`runtime.Config`, `fetch.Config`, `pbssr.Config`, `SiteConfig`, `email.Config`,
and `CacheConfig` share one contract: zero selects the documented safe default,
positive values set explicit bounds, and negative values fail
`ValidateConfig()`/`Validate(ctx)`/`NewSite` with errors wrapping
`runtime.ErrInvalidConfig` unless the field explicitly documents a named sentinel
(`runtime.NoTimeout`, `runtime.Unlimited`, or `runtime.FailFast`). Site defaults
a zero `AcquireTimeout` to `2s` and uses `runtime.FailFast` for explicit
immediate failure; standalone `runtime.New` treats zero as fail-fast. `email.Renderer`
has no `Warmup` because fresh renders never consume idle VMs; use `Validate`
or `ValidateTemplates` to compile/cache the program per revision without
retaining idle VMs. `Warmup`/`SiteConfig.Warmup` benefits only opted-in pooled
workloads (`IsolationAllowPooled`/`AllowPooledVM`). A single-use preinitialized
VM pool experiment is deferred post-v0.1.

## 5. Native privileges and security boundaries

PBSSR executes trusted first-party bundles inside the Go process. Extensions run with
full Go host privileges and must follow explicit least-privilege boundaries:

- **Default adapter denies ambient host environment and filesystem access:** By
  default `pbssr/nodejs` denies all filesystem `require()` calls and overrides
  `require("process")` / `require("node:process")` so host `os.Environ()` cannot
  leak—even if another package in the binary imports `goja_nodejs/process`.
- **Explicit allowlists only:** Expose only the exact capabilities, keys, routes,
  files (`Options.FS`), or env pairs (`Options.Env`) the bundle needs. Never add a
  blanket "expose everything" switch.
- **Defensive construction:** `nodejs.New` and `nodejs.Init` clone `Options.Env` and
  `Options.NativeModules` at construction so later caller mutations cannot race or
  silently expand privileges.
- **Pooled vs fresh VMs:** A fresh VM gives each call its own JavaScript heap,
  whereas a pooled VM retains module-scoped JS closures across runs even after
  `OnReset` and `cleanGlobals()`. Go stores and native extensions remain shared
  across both modes. Keep per-request or tenant-scoped data out of shared JS globals
  and module caches, and audit extensions before enabling VM reuse on public HTTP
  routes. See [docs/security-model.md](security-model.md).

## 6. Per-runtime CommonJS registry policy

`pbssr/nodejs` exposes named native modules through `goja_nodejs/require` under a
per-runtime policy:

- **Per-runtime registry, never global:** Every `nodejs.New(Options)` (and
  `nodejs.Init(Options)`) constructs its own `require.Registry` scoped to that
  runtime (unless the caller explicitly supplies a trusted `Options.Registry`). PBSSR
  never calls package-level `require.RegisterNativeModule` or
  `require.RegisterCoreModule`, so native modules registered on one runtime cannot
  leak into another runtime in the same process.
- **No duplicate registry on a VM:** Installing `nodejs.New` (or `nodejs.Init`) twice
  on the same VM returns `nodejs.ErrDuplicateRegistry` instead of silently overwriting
  `globalThis.require`. Combine all custom native modules into a single
  `nodejs.Options.NativeModules` map.
- **Validation and conflict rejection:** Empty native module names and `nil`
  loaders fail initialization with `nodejs.ErrInvalidNativeModule`. On the default
  restricted registry (`Options.Registry == nil`), attempting to override PBSSR-managed
  builtins (`"process"`, `"node:process"`, `"console"`, `"node:console"`) fails with
  `nodejs.ErrNativeModuleConflict`. The default registry restricts file and process
  access; a supplied registry controls its own modules and loaders.
- **No native ESM loader in Goja:** PBSSR does not add a custom native ESM module
  loader to Goja just to parse `import` syntax at runtime. Bundles remain self-contained
  ES2020 IIFEs; named native imports use the explicit bundler bridge below.

## 7. Named native imports: bundler bridge, TS declarations, and dev shim

Bundles can author ergonomic TypeScript ESM imports against per-runtime native modules:

```ts
import { get, has } from 'app:kv';

export async function nativeRead(key: string) {
  return { exists: has(key), value: await get(key) };
}
```

Wire this across three explicit pieces (all demonstrated in
[examples/extensions/js/](../examples/extensions/js/)):

1. **TypeScript ambient declaration (`app-kv.d.ts`):** Declare the module specifier
   and its exact export types (keep ambient `declare module 'app:kv'` without a
   top-level `export {}` so TypeScript treats it as a global ambient module
   declaration).
2. **Explicit bundler bridge (`bundle-bridge.mjs` / Vite build plugin):** In an ES2020
   IIFE bundle, marking `'app:kv'` as a plain external expects a browser global rather
   than CommonJS `require()`. Instead, resolve each allowlisted native specifier to a
   small virtual bridge module that calls `globalThis.require("app:kv")` and verifies
   its required exports:

   ```js
   const __hostRequire = typeof globalThis !== 'undefined' ? globalThis.require : undefined;
   if (typeof __hostRequire !== 'function') {
     throw new Error('pbssr: native module "app:kv" requires pbssr/nodejs with require() enabled');
   }
   let __mod;
   try {
     __mod = __hostRequire('app:kv');
   } catch (err) {
     const detail = err && typeof err.message === 'string' ? err.message : String(err);
     throw new Error('pbssr: native module "app:kv" is not registered on this runtime: ' + detail);
   }
   export const get = __mod.get;
   if (typeof get === 'undefined') {
     throw new Error('pbssr: native module "app:kv" is missing required export get');
   }
   ```

   Using `globalThis.require` prevents esbuild/Rollup/Rolldown from rewriting the call
   back into a self-referential bundle import. Missing `pbssr/nodejs`, an unregistered
   capability, or a missing export fails immediately during `rt.Validate(ctx)` instead
   of silently returning an empty stub. In Vite apps, keep this bridge in a build-only
   SSR plugin (and reject `app:*` imports in browser client builds); first-class
   `pbssr/vite` native import configuration is tracked under #134.
3. **Explicit Node / `vite dev` shim (`dev-shim.ts`):** Alias `'app:kv'` to an
   explicit development shim ONLY during local Node development or unit tests. For
   native-only capabilities with no safe Node equivalent, throw an explicit error in
   the dev shim rather than returning fake empty data, and verify production behavior
   against real Goja.

## 8. Independent real-VM testing

Test extensions directly against `pbssr/runtime`—or with the optional thin
helpers in `pbssr/runtime/runtimetest`—without starting an HTTP listener, SSR
site, Node process, or browser:

```go
func TestKVExtension(t *testing.T) {
	store := asyncmod.NewMemoryStore(map[string]string{"hello": "world"})
	rt := runtimetest.New(t, runtime.Config{
		Bundle: runtimetest.BundleSource("kv.cjs", `
			globalThis.__PB_SSR__ = {
				async read(key) { return await asyncKV.get(key); },
			};
		`),
		Modules: []runtime.Module{asyncmod.New(store)},
	})

	got, err := runtimetest.CallFresh[string](rt, runtimetest.Context(t), "read", "hello")
	if err != nil {
		t.Fatal(err)
	}
	if got != "world" {
		t.Fatalf("got %q", got)
	}
}
```

- **Real execution, zero mocks:** `runtimetest.New` constructs a real
  `*runtime.Runtime` with production security defaults intact, registers
  deterministic `Shutdown`/`Close` cleanup on `testing.TB.Cleanup`, and returns
  ordinary Go and `pbssr/runtime` types (never leaking `*goja.Runtime` or
  `goja.Value` past VM ownership).
- **Snippet evaluation:** `runtimetest.Eval[T]`, `EvalRaw`, `EvalBytes`, `Exec`,
  and `SnippetBundle` wrap a JS function body in an explicit ES2020
  `async function()` entry and settle Promises through the real `VM.Await` loop
  (not imaginary top-level `await`).
- **Fresh vs pooled behavior:**
  - **Fresh VMs required** (`CallFresh`, `InvokeFresh`, `CallBytesFresh`,
    `RunFresh`, `ScenarioFresh`): use for sensitive, authenticated, or
    tenant-scoped workloads so each call gets a fresh JavaScript heap (no retained
    module-scoped closures or singleton caches) and immediate `OnDispose`
    cleanup on exit. Go host stores remain shared unless the caller separates them.
  - **Pooled VMs** (`CallPooled`, `InvokePooled`, `CallBytesPooled`,
    `RunPooled`, `ScenarioCold`, `ScenarioWarm`, `ScenarioReused`,
    `ScenarioConcurrent`): use only for audited pure/public workloads and for
    verifying `OnRunStart`, `OnRunEnd`, `OnReset`, global/storage cleanup,
    warmup, recycling, and concurrent execution.
- **Deterministic synchronization & observability:** Use `runtimetest.Gate` and
  `runtimetest.RunConcurrent` for channel-barrier cancellation and concurrency
  tests (never `time.Sleep`), and `runtimetest.WithObserver` + `rt.Stats()` /
  `runtimetest.StatsDelta` to assert lifecycle events without accessing private
  pool internals.
- **Reusable across tests and benchmarks:** Because helpers accept `testing.TB`,
  the same setup works in both `*testing.T` tests and `*testing.B` benchmarks.
- Run with `-race -count=10`.

See [examples/extensions/extensions_test.go](../examples/extensions/extensions_test.go),
[examples/extensions/runtimetest_example_test.go](../examples/extensions/runtimetest_example_test.go),
and [runtime/runtimetest/example_test.go](../runtime/runtimetest/example_test.go)
for complete standalone tests and benchmarks.
