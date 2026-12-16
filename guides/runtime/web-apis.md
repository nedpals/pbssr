# Web APIs, timers, and optional Node modules

`pbssr/runtime` installs a curated subset of Web Platform APIs on every Goja VM. Optional Go modules add selected Node.js compatibility APIs (`pbssr/nodejs`) and minimal `AsyncLocalStorage` propagation (`pbssr/asynccontext`).

## Built-in Web Platform APIs

| Surface | Available APIs |
| --- | --- |
| Fetch and URL | `fetch` (including `ReadableStream` request bodies; requires `pbssr/fetch` + grants), `Request` (`redirect`, `clone()`), `Response` (`clone()`, `json()`, `redirect()`, `error()`, `bytes()`, `formData()`), `Headers` (`getSetCookie()`), `URL` (`canParse()`, `parse()`), `URLSearchParams`, `FormData` (URL-encoded and binary-preserving multipart), `Blob`, `File` |
| Web Streams | `ReadableStream` (`from()`, `tee()`, `pipeTo()`, `pipeThrough()`, `for await...of` via `Symbol.asyncIterator`), `WritableStream`, `TransformStream`, `TextEncoderStream` (split UTF-16 surrogate pairs), `TextDecoderStream` (streaming UTF-8, `fatal`, `ignoreBOM`) |
| Core platform | `TextEncoder`, `TextDecoder`, `AbortController`, `AbortSignal` (including `AbortSignal.timeout(ms)`), `Event`, `CustomEvent`, `EventTarget`, `DOMException`, `MessageChannel`, `structuredClone`, `queueMicrotask`, `atob`/`btoa`, `performance.now()`, `console`, per-request `localStorage` and `sessionStorage` |
| Timers | Execution-scoped `setTimeout`, `clearTimeout`, `setInterval`, `clearInterval`, `setImmediate`, `clearImmediate` with callback arguments, positive delays, repeating intervals, and budgets |
| Go-backed `Intl` and `crypto` | `Intl.DateTimeFormat` (IANA `timeZone` via `time.LoadLocation`), `Intl.NumberFormat`, `Intl.Collator`, `Intl.PluralRules`, `Intl.ListFormat`, `Intl.Locale`, `crypto.getRandomValues`, `crypto.randomUUID`, `crypto.subtle` (`digest` SHA-1/256/384/512, HMAC `importKey`/`sign`/`verify`) |

These APIs cover server-side SSR subsets exercised by pinned Web Platform Tests and Node differential checks; they do not claim complete browser or ECMA-402/CLDR parity. See [compatibility](../compatibility.md) and the [WPT inventory](../../runtime/testdata/wpt/README.md).

## Execution-scoped timers

PBSSR timers belong to the active VM execution rather than a persistent Node event loop:

- **Scheduling and ordering:** Zero-delay timers (`setTimeout(fn, 0)`, `setImmediate`, `MessageChannel`) run in FIFO order. Positive-delay timers and intervals use a min-heap ordered by `(dueTime, insertionSeq)` so equal deadlines fire in insertion order. `VM.Await` multiplexes ready `DispatchAsync` completions, due timers, zero-delay work, and cancellation without busy waiting. Timers scheduled by a stream producer stay eligible while the stream is consumed within the run.
- **Delay coercion:** `NaN`, `±Infinity`, and non-positive delays clamp to `0`; finite delays above `2147483647` ms clamp to `2147483647` ms. Non-function handlers return `0` without evaluating string code, and callback arguments are forwarded.
- **Intervals and clearing:** `setInterval` re-arms at `now + interval` after each callback completes (no catch-up bursts) unless cleared or the execution ended. `clearTimeout`, `clearInterval`, and `clearImmediate` free pending capacity immediately.
- **Lifetime:** Positive-delay and interval timers created during `InitVM`, `Validate`, or `Warmup` return an ID without retaining callbacks; zero-delay init callbacks may run on the first request. Run exit, cancellation, reload, disposal, and shutdown clear all remaining timers. A completed render never waits for unrelated pending timers, and pooled runs never observe timers from prior runs.
- **Budgets:** `MaxPendingTimers` (default `4096`) bounds active zero-delay, delayed, and interval timers together (overflow throws a JS `TypeError`). `MaxTimerTicks` (default `4096`) bounds cumulative timer callbacks per execution (exhaustion returns `runtime.ErrTimerTickLimit`). `VM.DrainZeroTimers(settled)` remains available for extension compatibility and counts against `MaxTimerTicks`.
- **Abort and async context:** `AbortSignal.timeout(ms)` uses the positive-delay scheduler and cancels in-flight `fetch()` subrequests. Optional `pbssr/asynccontext` captures and restores snapshots per timer and interval callback.
- **Out of scope:** No persistent process event loop, detached `waitUntil` tasks, Node timer handles (`ref`/`unref`), per-timer goroutines, or public injectable clock API. Own detached background work in Go services instead.

## Optional Node.js compatibility (`pbssr/nodejs`)

Add selected Node APIs (`Buffer`, `util`, `url`, restricted `require()`, optional `console` / `URL` overrides) and per-runtime named native modules via the separate `github.com/nedpals/pbssr/nodejs` module without adding `goja_nodejs` to core `pbssr`:

```go
renderer := pbssr.New(pbssr.Config{
	Runtime: runtime.Config{
		Bundle: runtime.BundleFS(bundleFS, "server/ssr/entry-server.cjs"),
		Modules: []runtime.Module{
			nodejs.New(nodejs.Options{
				FS:  bundleFS, // omit to disable filesystem require()
				Env: map[string]string{"PUBLIC_APP_NAME": "MyApp"},
				NativeModules: map[string]require.ModuleLoader{
					"app:kv": kvLoader,
				},
			}),
		},
		OnInitVM: pbadapter.BindJSVM(app),
	},
})
```

Security and collision defaults of `nodejs.New`:

- Constructs a per-runtime `require.Registry` (never a process-global registry), defensively clones `Options.Env` and `Options.NativeModules` at construction, and rejects duplicate `require()` installation (`nodejs.ErrDuplicateRegistry`) or conflicting native module names.
- Blocks filesystem `require()` by default (supply `Options.FS` to allow a specific filesystem) and overrides `require("process")` / `require("node:process")` so host `os.Environ()` cannot leak into JavaScript.
- Implements `runtime.GlobalOverrideProvider` for configured `EnableGlobalURL` (`URL`, `URLSearchParams`) and `EnableConsole` (`console`) so deliberate replacements pass PBSSR's deterministic global collision check (`runtime.ErrGlobalConflict`), and implements `runtime.CapabilityProvider` to report installed subsets accurately.
- `nodejs.Init` and `nodejs.Chain` remain available as raw `*goja.Runtime` `OnInitVM` escape hatches, though they cannot register `*runtime.VM` lifecycle hooks.
- Supplying a custom `Options.Registry` bypasses PBSSR's default file and `process` restrictions: that registry controls its own loaders and modules, and `Options.Env` only populates global `process.env`. Treat custom registries, loaders, native modules, and `fs.FS` trees as trusted host capabilities (with `os.DirFS`, also control symlinks because the OS follows them).

## Optional `AsyncLocalStorage` (`pbssr/asynccontext`)

Async context tracking is off by default. Enable it through `github.com/nedpals/pbssr/asynccontext` (attaching `globalThis.AsyncLocalStorage`) or via `pbssr/nodejs` (`require("node:async_hooks")` and `require("async_hooks")`):

```go
rt := runtime.New(runtime.Config{
	Bundle: runtime.BundleFS(bundleFS, "server/ssr/entry-server.cjs"),
	Modules: []runtime.Module{
		nodejs.New(nodejs.Options{
			EnableAsyncLocalStorage: true,
		}),
	},
})
```

- **Supported surface:** `new AsyncLocalStorage()`, `als.run(store, callback, ...args)`, and `als.getStore()` backed by immutable copy-on-write frames so concurrent `Promise.all` branches and multiple `AsyncLocalStorage` instances do not interfere.
- **Propagated boundaries:** Promises, `async`/`await`, `queueMicrotask`, execution-scoped timers (`setTimeout`, `setInterval`, `setImmediate`), `MessageChannel`, `VM.DispatchAsync` completions (including `fetch()` and async extensions), and host-driven `ReadableStream` pull/cancel callbacks (via `runtime.StreamContextProvider`).
- **Generation expiry:** Every snapshot carries the active VM run generation. Snapshots from bundle init, prior pooled runs, canceled runs, or disposed VMs are discarded automatically.
- **Provider seam:** Extensions can register one `runtime.AsyncContextProvider` per VM with `vm.SetAsyncContextProvider(provider)` (a second registration fails with `runtime.ErrDuplicateAsyncContextProvider`). Calling `nodejs.Init` with `EnableAsyncLocalStorage: true` fails with `nodejs.ErrAsyncLocalStorageRequiresModule` because raw `OnInitVM` hooks lack `*runtime.VM` lifecycle hooks.
- **Omitted Node APIs:** `enterWith`, `exit`, `disable`, `AsyncLocalStorage.bind`, `AsyncLocalStorage.snapshot`, `AsyncResource`, `createHook`, `executionAsyncId`, `triggerAsyncId`, and `asyncWrapProviders` are omitted.
- **Not a security boundary:** `AsyncLocalStorage` propagates request context within one execution; it does not isolate tenants, module-scoped closures, or heap state on a pooled VM. Keep private and authenticated requests on fresh VMs as described in the [security guide](../security.md).

## Next steps

- [Write Go runtime extensions](extensions.md) for custom `runtime.Module` hooks, `DispatchAsync`, and named native import bridges.
- [Call JavaScript without SSR](direct-calls.md) for using `pbssr/runtime` directly.
