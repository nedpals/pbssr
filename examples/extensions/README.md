# External extension authoring examples

This standalone Go module demonstrates third-party PBSSR extension authoring
using only the public `pbssr/runtime` and `pbssr/nodejs` packages, tested
directly against real Goja VMs without an HTTP listener or SSR site.

## Included extensions

1. **`syncmod` (synchronous `runtime.Module`)**: Installs `globalThis.syncExt`
   with VM-local state isolated per VM and wired to `OnRunStart`, `OnRunEnd`,
   `OnReset`, and `OnDispose`.
2. **`asyncmod` (asynchronous `runtime.Module`)**: Installs `globalThis.asyncKV`
   returning real JS Promises backed by the error-returning `VM.DispatchAsync` (with an owner-only `context.CancelFunc` handle), honoring request
   `context.Context` cancellation, `AbortSignal`, `MaxPendingAsync` /
   `MaxAsyncWorkers`, and safe stale-completion suppression without touching
   `*goja.Runtime` from background goroutines.
3. **`kvmod` (named native import `"app:kv"`)**: Exposes a Go-backed store via
   `nodejs.New(nodejs.Options{NativeModules: ...})` on a per-runtime CommonJS
   `require.Registry` (no global registry and no native ESM loader).
4. **Extension metadata**: `syncmod` and `asyncmod` implement the optional
   `runtime.CapabilityProvider` interface to declare narrow capabilities
   (`example.sync_ext`, `example.async_kv`), and the standalone runtime uses
   `rt.Validate(ctx)` plus `rt.Shutdown(ctx)` for startup validation and bounded
   drain. PBSSR rejects accidental duplicate/conflicting module globals unless a
   module declares intentional core replacements via `runtime.GlobalOverrideProvider`.

## JavaScript / TypeScript workflow (`js/`)

- `js/app-kv.d.ts`: TypeScript ambient declarations for `import { get, has } from "app:kv"` and extension globals.
- `js/dev-shim.ts`: Explicit Node / `vite dev` shim for `"app:kv"` plus an explicit throwing helper for native-only capabilities.
- `js/entry.ts`: TypeScript entry importing `"app:kv"` and calling `syncExt` and `asyncKV`.
- `js/bundle-bridge.mjs`: Explicit esbuild bridge plugin compiling `import { get, has } from "app:kv"` to `globalThis.require("app:kv")` with clear missing-capability errors (never an empty stub).
- `js/entry.cjs`: Compiled ES2020 IIFE bundle embedded by `main.go` and exercised by `extensions_test.go` and `runtimetest_example_test.go`.

## Running

```sh
# Run the independent real-VM test suite (zero HTTP listeners, zero Node required):
go test -C examples/extensions -race -v ./...

# Run the standalone CLI demo:
go run -C examples/extensions .
```

To typecheck the TypeScript files or rebuild `js/entry.cjs` from `js/entry.ts`:

```sh
pnpm exec tsc -p examples/extensions/js/tsconfig.json --noEmit
node examples/extensions/js/bundle-bridge.mjs
```

See [runtime extension guide](../../guides/runtime/extensions.md) for the full extension
authoring contract.
