# Write Go runtime extensions

This guide defines the authoring contract for custom Go extensions targeting `github.com/nedpals/pbssr/runtime` and optional Node.js compatibility via `github.com/nedpals/pbssr/nodejs`. See [examples/extensions](../../examples/extensions/README.md) for runnable synchronous, asynchronous, and named native import implementations tested against real Goja VMs.

## 1. Compose modules (`runtime.Module` and `nodejs.New`)

Implement the single-method `runtime.Module` interface (or wrap a function with `runtime.ModuleFunc`) and pass modules through `runtime.Config.Modules` (or `pbssr.Config.Runtime.Modules`):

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

- `runtime.New` copies `Config.Modules` at construction so mutating the caller's slice afterward cannot affect initialization.
- `nodejs.New(Options)` returns a `runtime.Module` backed by its own per-runtime `require.Registry`. Prefer `runtime.Module` and `nodejs.New` over raw `Runtime.OnInitVM` / `nodejs.Init` whenever you need VM lifecycle hooks, `DispatchAsync`, or capability declarations.
- **Capability declarations:** Implement optional `runtime.CapabilityProvider` (`Capabilities() []runtime.Capability`) to declare narrow installed API subsets using lowercase dot-separated IDs (the `.partial` suffix is reserved for manifest opt-in syntax). Empty, malformed, reserved, or conflicting declarations fail validation. Capability metadata is descriptive only and never authorizes Fetch or host operations.
- **Deterministic global collision checks:** PBSSR snapshots core globals before modules run and fails with `runtime.ErrGlobalConflict` if a module overwrites/removes a core global or collides with another module. Modules that intentionally replace a core global must implement `runtime.GlobalOverrideProvider` (`GlobalOverrides() []string`) naming existing core globals; unknown names fail with `runtime.ErrInvalidGlobalOverride`. (`nodejs` declares `URL`/`URLSearchParams` when `EnableGlobalURL` is set and `console` when `EnableConsole` is set.)

## 2. Respect Goja single-owner threading rules

Goja runtimes are single-threaded. PBSSR enforces exclusive ownership per VM:

- **One owning goroutine:** Only the goroutine executing `InitVM`, `OnInitVM`, a `Run`/`Call` callback, `OnRunStart`, `OnRunEnd`, `OnReset`, or `OnDispose` may touch `*goja.Runtime`, `*runtime.VM`, or any `goja.Value`, `goja.Object`, or `goja.Promise` from that VM.
- **Concurrent VMs:** Different VMs inside the same `runtime.Runtime` initialize and run concurrently on separate goroutines. Keep per-VM mutable state inside closures created in `InitVM`, and synchronize any Go state shared across VMs.
- **No escaped Goja values:** Never pass `*goja.Runtime`, `*goja.Object`, `goja.Value`, or slices borrowed from `runtime.ExtractBytes` to another goroutine or retain them after the callback returns. Copy JS inputs into Go values on the owning goroutine before dispatching background work.
- **No locks across hooks:** PBSSR calls module init and lifecycle hooks outside internal pool locks. Avoid holding shared mutexes while calling into JS or runtime hooks.

## 3. Use VM lifecycle hooks and failure cleanup

During VM initialization, `pbssr/runtime` runs steps in order:

1. Core Web Platform APIs (`URL`, `TextEncoder`, `Intl`, `crypto`, streams, timers).
2. `Runtime.Modules` in slice order (`mod.InitVM(v)`, skipping `nil` entries).
3. `Runtime.OnInitVM(v.Goja())` (if set).
4. Bundle execution (`RunProgram`).
5. `snapshotGlobals()` (all enumerable properties on `globalThis` added by modules, `OnInitVM`, and bundle init become the baseline kept across pooled reuse).
6. Entry global lookup (`Runtime.GlobalName`) and any adapter entry check.

Register per-VM hooks inside `InitVM(v *runtime.VM)`:

| Hook | Order across modules | When it runs |
| --- | --- | --- |
| `v.OnRunStart(func(context.Context) error)` | Forward (registration order) | At run start after run context and async queue setup. The first error or panic skips remaining starts and the run callback. |
| `v.OnRunEnd(func())` | Reverse (LIFO) | On every run exit after pending async tasks cancel and all execution-scoped timers clear, even if `OnRunStart` failed partway or the run panicked. Must tolerate skipped starts. |
| `v.OnReset(func())` | Reverse (LIFO) | Only on successful pooled runs eligible for reuse, immediately before clearing `localStorage`, `sessionStorage`, stray globals, and residual timers. |
| `v.OnDispose(func())` | Reverse (LIFO) | Exactly once when a VM is discarded: failed init, fresh runs, errors, timeouts, `MaxRendersPerVM` recycling, `MaxIdleTime` eviction, reload retirement, or `Close`/`Shutdown`. |

Failure cleanup rules:

- Register `OnDispose` immediately after acquiring each VM-owned resource. If module N errors or panics during `InitVM` (or bundle execution/entry checks fail), PBSSR skips later modules and bundle init, runs all registered `OnDispose` hooks in reverse order, and discards the VM.
- On a dev reload, a failed candidate VM leaves the previously published revision and idle pool intact.
- Panics in `OnRunEnd`, `OnReset`, or `OnDispose` are recovered per hook so sibling hooks still run, and the affected VM is retired.
- Cleanup hooks should not schedule timers. Execution-scoped timers belong to the active run and are cleared before `OnRunEnd`/`OnDispose`; own detached background work in Go services or bounded `DispatchAsync` workers instead. See [execution-scoped timers](web-apis.md#execution-scoped-timers).

## 4. Dispatch async Go work safely (`DispatchAsync`)

Never spawn untracked goroutines that touch Goja. Use `v.DispatchAsync`:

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

Author obligations and runtime guarantees:

- **Non-blocking admission:** `DispatchAsync` never blocks waiting for capacity. It returns `(nil, err)` without starting a goroutine when called outside an active run (`runtime.ErrNoActiveRun`), when the run context is canceled (`ctx.Err()`), when per-run unsettled tasks hit `MaxPendingAsync` (default `32`, `runtime.ErrPendingAsyncLimit`), or when runtime-wide active workers hit `MaxAsyncWorkers` (default `256`, `runtime.ErrAsyncWorkerLimit`). Reject the JS Promise on refusal so callers can handle backpressure.
- **Owner-only cancel handle:** The returned `cancel` (`context.CancelFunc`) is owner-only and not goroutine-safe. Call it only from the VM goroutine (for example inside an `AbortSignal` listener or completion callback); repeated calls are idempotent.
- **Cooperative cancellation:** Workers receive a child context of `v.SubContext()`, which cancels on run exit, timeout, `Shutdown` grace expiry, or explicit `cancel()`. Workers must honor `ctx.Done()` and release their own Go resources (files, DB cursors, HTTP bodies) because the completion closure may never run.
- **Worker accounting:** Each worker holds its `MaxAsyncWorkers` slot until the worker function returns, even after timeout or VM disposal.
- **Stale completion protection:** Each run has its own generation queue. Completions arriving after cancellation, timeout, run exit, or VM reuse are dropped so stale work never touches the VM.
- **AbortSignal listeners:** Guard listeners with `subCtx.Err() != nil` and detach them in `v.OnRunEnd` so a retained signal from a prior run cannot fire later.

## 5. Apply least-privilege native boundaries

Extensions run as trusted Go code with host process privileges:

- `pbssr/nodejs` denies filesystem `require()` by default and overrides `require("process")` / `require("node:process")` so host `os.Environ()` cannot leak, even if another package imports `goja_nodejs/process`.
- Expose only the exact routes, keys, `Options.FS` files, or `Options.Env` pairs your bundle requires.
- `nodejs.New` and `nodejs.Init` clone `Options.Env` and `Options.NativeModules` at construction.
- Keep per-request or tenant data out of shared JS globals and module caches. Go stores remain shared across fresh and pooled VMs alike. See the [security guide](../security.md).

## 6. Per-runtime CommonJS registry (`pbssr/nodejs`)

- **Per-runtime registry:** Each `nodejs.New(Options)` creates its own `require.Registry` scoped to that runtime (unless you pass a trusted `Options.Registry`). PBSSR never calls package-global `require.RegisterNativeModule` or `require.RegisterCoreModule`, so native modules never leak between runtimes.
- **No duplicate registry:** Installing `nodejs.New` twice on one VM returns `nodejs.ErrDuplicateRegistry`. Combine all custom modules into one `Options.NativeModules` map.
- **Validation and conflicts:** Empty module names or `nil` loaders return `nodejs.ErrInvalidNativeModule`. On the default restricted registry, overriding managed builtins (`"process"`, `"node:process"`, `"console"`, `"node:console"`) returns `nodejs.ErrNativeModuleConflict`.
- **Self-contained bundles:** Goja does not run a native ESM loader at runtime; bundles stay ES2020 IIFEs and reach native modules through the explicit bridge below.

## 7. Bridge named native imports in TypeScript and Vite

Application code can import per-runtime native modules with standard ESM syntax:

```ts
import { get, has } from 'app:kv';

export async function nativeRead(key: string) {
  return { exists: has(key), value: await get(key) };
}
```

Wire this with three pieces (demonstrated in [examples/extensions/js/](../../examples/extensions/js/)):

1. **Ambient TypeScript declaration (`app-kv.d.ts`):** Declare `declare module 'app:kv'` without a top-level `export {}` so TypeScript treats it as an ambient module declaration.
2. **Bundler bridge (`pbssr/vite` `nativeModules` or custom build plugin):** In Vite, configure `nativeModules: { 'app:kv': { exports: ['get', 'has'], devShimPath: './src/dev-kv.ts' } }` on the target (see [Vite plugin reference](../frontend/vite.md#stubs-polyfills-native-imports-and-module-boundaries)). In custom esbuild/Rollup builds, resolve the specifier to a virtual bridge calling `globalThis.require("app:kv")` and checking required exports upfront:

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

   Using `globalThis.require` stops bundlers from rewriting the call into a self-referential import, and missing capabilities fail during `rt.Validate(ctx)` rather than silently stubbing. Reject `app:*` imports in browser client builds.
3. **Explicit Node dev shim (`dev-shim.ts`):** Alias `'app:kv'` to an explicit shim only during local Node development or unit tests. For native-only capabilities with no safe Node equivalent, throw explicitly in the dev shim and verify real behavior in Goja.

## 8. Test extensions with `runtimetest`

Import `github.com/nedpals/pbssr/runtime/runtimetest` to test real Goja bundles, snippets, and custom `runtime.Module` extensions with `go test` and `go test -bench`, with production defaults intact and automatic `Shutdown`/`Close` cleanup via `tb.Cleanup`:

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

Key helpers in `runtimetest`:

- **Sources and snippets:** `BundleSource`, `BundleMapFS`, and `SnippetBundle` construct in-memory sources (including external source maps via `fstest.MapFS`). `Eval[T]`, `EvalRaw`, `EvalBytes`, and `Exec` wrap a JS body in an explicit ES2020 `async function()` and settle Promises through the real `VM.Await` loop without leaking `*goja.Runtime` or `goja.Value` handles.
- **Fresh vs pooled scenarios:** Use `CallFresh`, `InvokeFresh`, `CallBytesFresh`, `RunFresh`, and `ScenarioFresh` for sensitive, authenticated, or tenant-scoped workloads and for verifying `OnDispose`. Use `CallPooled`, `InvokePooled`, `CallBytesPooled`, `RunPooled`, `ScenarioCold`, `ScenarioWarm`, `ScenarioReused`, `ScenarioConcurrent`, and `AllScenarios()` only for audited pure/public workloads and for verifying `OnReset`, global cleanup, warmup, and recycling.
- **Deterministic synchronization and observation:** Use `runtimetest.Gate` and `runtimetest.RunConcurrent` for channel-barrier cancellation and concurrency tests instead of `time.Sleep`, and combine `runtimetest.WithObserver` with `rt.Stats()` / `runtimetest.StatsDelta` to assert lifecycle transitions. Because helpers accept `testing.TB`, the same setup works in benchmarks too.

Run extension tests with `go test -race -count=10 ./...`. See [examples/extensions/extensions_test.go](../../examples/extensions/extensions_test.go), [examples/extensions/runtimetest_example_test.go](../../examples/extensions/runtimetest_example_test.go), and [runtime/runtimetest/example_test.go](../../runtime/runtimetest/example_test.go).
