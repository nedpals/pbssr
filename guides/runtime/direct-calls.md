# Call JavaScript without SSR

Use `github.com/nedpals/pbssr/runtime` directly when Go needs to call exported JavaScript or TypeScript functions without HTML templates, browser assets, or an HTTP server. This is an advanced API built on the same Goja runtime and Vite bundler used for SSR. See [GoDoc for `pbssr/runtime`](https://pkg.go.dev/github.com/nedpals/pbssr/runtime) for complete signatures.

## 1. Build a library bundle with `@nedpals/pbssr/vite`

Enable the `library` target in `vite.config.ts` (or supply any prebuilt ES2020 IIFE bundle that attaches its exports to `globalThis[globalName]`):

```ts
// vite.config.ts
import { defineConfig } from 'vite';
import { pbssr } from '@nedpals/pbssr/vite';

export default defineConfig({
  plugins: [
    pbssr({
      library: {
        entry: 'src/entry-library.ts', // probes src/entry-library.{tsx,ts,jsx,js}
        globalName: '__MY_LIB__',      // default: __PB_LIBRARY__
        requires: ['web.url', 'web.encoding'],
      },
    }),
  ],
});
```

```ts
// src/entry-library.ts
export function summarize(nums: number[], rel: string): { total: number; url: string } {
  const total = nums.reduce((sum, value) => sum + value, 0);
  const encoded = new TextDecoder().decode(new TextEncoder().encode(String(total)));
  return { total: Number(encoded), url: new URL(rel, 'https://example.test/base/').href };
}

export async function greet(name: string): Promise<string> {
  return `Hello, ${name}`;
}
```

`pnpm run build` writes `dist/server/library/entry-library.cjs`, a private external source map, and a `kind: "library"` manifest at `dist/server/library/pbssr-manifest.json`. It requires no `index.html` and creates no browser client build. Verify the bundle in Goja with:

```sh
go run ./cmd/pbssr-check -dir ./dist -target library
```

## 2. Call exported functions from Go

Create a `*runtime.Runtime` with the matching `GlobalName`, validate at startup, and call exported functions:

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/nedpals/pbssr/runtime"
)

type Summary struct {
	Total int    `json:"total"`
	URL   string `json:"url"`
}

func main() {
	ctx := context.Background()
	rt := runtime.New(runtime.Config{
		Bundle:     runtime.BundleFile("dist/server/library/entry-library.cjs"),
		GlobalName: "__MY_LIB__",
	})
	defer rt.Close()

	if err := rt.Validate(ctx); err != nil {
		log.Fatal(err)
	}

	summary, err := runtime.Call[Summary](rt, ctx, "summarize", []int{3, 7, 11}, "items")
	if err != nil {
		log.Fatal(err)
	}
	greeting, err := runtime.Call[string](rt, ctx, "greet", "Goja")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s %s\n", greeting, summary.URL)
}
```

Use `runtime.BundleFS` to load from an `embed.FS` or `runtime.BundleBytes` to load from memory.

## 3. Choose the right call helper

All four call helpers JSON-encode Go arguments, call the named export once (pass `""` to call a default function export), and await any returned Promise or thenable:

| Call | Return behavior |
| --- | --- |
| `runtime.Call[T](rt, ctx, "add", 2, 3)` | Decodes JSON result into `T`. Zero values are valid; missing/`undefined` results return an error even for pointer types. |
| `rt.Call(ctx, "lookup", id)` | Returns `json.RawMessage`. JS `undefined` returns a `nil` slice; JS `null` returns the four bytes `null`. |
| `rt.Invoke(ctx, "notify", event)` | Returns only `error`. Skips result JSON serialization (works even when the JS function returns cyclic objects). |
| `rt.CallBytes(ctx, "thumbnail", id)` | Copies bytes from a returned `ArrayBuffer`, typed array (including Node `Buffer`), or `DataView` into a Go-owned `[]byte` before the VM is released. |

### Fresh vs pooled calls

`Run`, `Call`, `Invoke`, and `CallBytes` use a fresh single-use VM by default so JavaScript state cannot carry over between calls. Fresh and pooled execution share request, result, cancellation and capability contracts. Pooled VMs run reset hooks and may retain VM/native resources and module state until disposal. See the [security guide](../security.md#3-understand-vm-isolation-privacy-and-caching) and [security model](../../reports/verification/security-model.md). Audited pooled bundles must keep request-dependent state request-local.

The sealed `runtime.Execution` interface applies to every run and call on a runtime. Leave `Config.Execution` unset or use `runtime.Fresh()` for single-use VMs. For an audited bundle, choose `runtime.Pooled()` for default limits or configure a pool explicitly.

```go
rt := runtime.New(runtime.Config{
	Bundle:     runtime.BundleFile("dist/server/library/entry-library.cjs"),
	GlobalName: "__MY_LIB__",
	Execution:  runtime.PoolConfig{MaxIdle: 2, MaxRunsPerVM: 100},
})
defer rt.Close()

res, err := runtime.CallWithOptions[Summary](rt, ctx, runtime.CallOptions{
	Timeout: 2 * time.Second,
}, "summarize", []int{1, 2}, "items")
```

`rt.Warmup(ctx, n)` pre-initializes idle VMs for opted-in pooled calls. Fresh VMs separate JavaScript heap state for one call while Go services and native modules remain shared.

### JSON, binary, and side-effect rules

- **Typed JSON decoding:** Top-level JSON `null` decodes to `nil` for pointers, slices, maps, and interfaces, and returns an error for scalars, structs, or arrays. Other values follow Go's `encoding/json` rules.
- **Number and binary limits:** JavaScript numbers lose integer precision outside `±(2^53 - 1)`; pass 64-bit IDs and exact decimals as strings. Go decodes numbers into `float64` when targeting `any`. Go `[]byte` arguments encode as base64 strings. Unsupported Go arguments (such as functions or `NaN`/`Inf`) fail before JS runs.
- **JS serialization:** Return values run through `JSON.stringify` (which invokes getters and `toJSON`). Functions, symbols, and `undefined` are omitted from objects and become `null` in arrays; `NaN`/`Infinity` become `null`; cycles and unconverted `BigInt` values throw.
- **Binary return values:** `CallBytes` copies only the visible byte range of a typed array or `DataView` with no element conversion (empty views succeed; plain arrays, strings, and lookalikes fail). Low-level `runtime.ExtractBytes` borrows writable VM memory inside a `Run` callback; check the length and copy bytes before returning from the callback.
- **Side effects:** Return a Promise for any async work the call must wait on. A rejection, timeout, or conversion error can happen after side effects have already occurred, so verify idempotency before retrying.

## 4. Handle JavaScript errors (`*runtime.JSError`)

Use `errors.As(err, &jsErr)` with `var jsErr *runtime.JSError` to inspect JS exceptions and rejected Promises:

- String properties populate `Code`, `Name`, `Message`, and `Stack` (primitive rejections use their string representation as `Message`).
- The error chain preserves the underlying Goja exception, Go binding errors, and any immediate JS `cause`. Use `errors.Is` for runtime sentinels (`runtime.ErrBundleNotFound`, `runtime.ErrBusy`, `runtime.ErrClosed`, `runtime.ErrTimerTickLimit`).
- Treat `*runtime.JSError` fields as private diagnostics. Although `Error()` omits the separate `Stack` field, `Message` can include request values; keep details out of public responses and unredacted production logs.

## Next steps

- [Write Go runtime extensions](extensions.md) to expose custom Go modules and named native imports to your library bundle.
- [Web APIs, timers, and optional Node modules](web-apis.md) for what globals are available inside Goja.
- [Runtime lifecycle, bundles, and observability](lifecycle-and-bundles.md) for bundle reload, validation, and 16 MiB caps.
