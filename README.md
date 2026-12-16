# pbssr

**Peanut Butter Sandwich Spread Renderer** (aka PocketBase SSR).

Render React, Preact, Vue, Svelte 5, Solid, or plain JavaScript right inside your Go binary using [Goja](https://github.com/dop251/goja), without running a Node.js server alongside it. Works with PocketBase in five lines or standalone with `net/http`.

[Read the full documentation](DOCS.md) | [Compatibility and limits](COMPATIBILITY.md) | [Architecture notes](ARCHITECTURE.md)

## Why pbssr exists

Hosting a Vite app from Go or PocketBase usually forces an awkward choice. You either serve an empty `<div id="root"></div>` (bad for search crawlers, link previews, and slow connections), maintain a duplicate HTML/metadata renderer in Go, or deploy a separate Node.js container just to render pages.

`pbssr` keeps the single-binary setup you picked Go for.

## Security defaults

- **Run trusted code.** PBSSR runs application bundles and extensions inside the Go process. Use a separate isolation boundary for untrusted code.
- **Grant access explicitly.** Configure the Fetch capabilities the bundle needs. Your Go handlers still authorize each caller.
- **Keep HTTP and email private by default.** Use the default fresh execution for sensitive renders. Review VM pooling and public response caching separately.
- **Keep host controls in Go.** PBSSR limits supported execution and I/O. The host owns authorization, data exposure, and process-wide limits.

The [developer security guide](docs/security.md) explains the choices, including
fresh execution for sensitive direct runtime calls. See the [threat model](docs/security-model.md)
for guarantees under review and [SECURITY.md](SECURITY.md) for reporting status.

## Try it in 10 seconds (zero Node, zero bundler)

```sh
cd pbssr/examples/vanilla
go run . -dev
```

Open <http://localhost:8080>, edit the HTML or JavaScript, and refresh. The [vanilla starter](examples/vanilla/README.md) includes a Go API, native HTML forms, private server assets, and a single-file `embed.FS` production build.

## Quick start: Vite + React

Install `pbssr` in your frontend and add the plugin in `vite.config.ts`. It runs live SSR during `vite dev` (resolving `fetch('/api/...')` through Vite's proxy) and splits production output into `dist/client/` (public) and `dist/server/` (private).

```ts
// vite.config.ts
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr } from 'pbssr/vite';

export default defineConfig({
  plugins: [react(), pbssr()],
});
```

Export a Fetch handler in `src/entry-server.tsx`. React 19 `<title>`, `<meta>`, and `<link>` elements are hoisted into `<head>` automatically, and standard Vite `index.html` files work without extra head markers.

```tsx
// src/entry-server.tsx
import { createRequestHandler } from 'pbssr/server';
import { renderReactPage } from 'pbssr/react-server';
import { App } from './App';

export default createRequestHandler(async () => {
  const posts = await fetch('/api/posts').then((r) => r.json());
  return { ...renderReactPage(<App posts={posts} />), bootstrap: posts };
});
```

Mount on the client in `src/main.tsx`. `mountReact` hydrates server-rendered markup automatically and falls back to `createRoot` when serving a bare shell.

```tsx
// src/main.tsx
import { mountReact } from 'pbssr/react';
import { App, type Post } from './App';

await mountReact((posts) => <App posts={posts ?? []} />, {
  parse: (raw) => JSON.parse(raw) as Post[],
});
```

## Standalone Go (`net/http`)

The core `pbssr` module requires Go 1.27 or later and uses Goja, a WHATWG URL parser, `golang.org/x/text`, and the Go standard library.

```go
site, err := pbssr.NewSite(pbssr.SiteConfig{
	PublicDir: "./web/dist", // or PublicFS: embeddedDist
	Origin:    "https://example.com",
	Warmup:    2,
	Handler:   apiMux,
	Renderer: pbssr.Config{Fetch: fetch.Config{AllowFetch: func(r *http.Request) bool {
		return r.Method == http.MethodGet && r.URL.Path == "/api/posts"
	}}},
})
if err != nil {
	log.Fatal(err)
}
defer site.Close()

mux.Handle("/", site)
```

Use `site.Handle` for explicit page routes and set `MountPath` when you build
a second frontend for a prefix such as `/console/`. See the [standalone Go examples
for page handlers and mounts](DOCS.md#page-handlers-and-frontend-mounts).

See the [React + Vite starter](examples/react-vite/README.md) for a complete runnable `net/http` + React 19 project. The [routing example](examples/routing/README.md) adds two pages with shared route definitions, per-route data, 404 responses, and client navigation; its [recipe](docs/routing.md) walks through the setup. The [TanStack Router example](examples/tanstack-router/README.md) adds full-document SSR, Query hydration, and browser checks; its [integration recipe](TANSTACK.md) explains the setup.

## PocketBase

Pass the built frontend to the PocketBase adapter.

```go
// main.go
package main

import (
	"log"

	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase"
)

func main() {
	app := pocketbase.New()
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicDir: "./web/dist", // or PublicFS: embeddedDist
	})
	if err := app.Start(); err != nil {
		log.Fatal(err)
	}
}
```

`RegisterSite` serves assets from `dist/client/` and loads the server bundle
from `dist/server/`. To use the React example above with PocketBase, grant its specific API route via `SiteConfig.Renderer.Fetch.AllowFetch` and register the API handler. By default it uses PocketBase's Application URL for SSR,
logs JavaScript warnings and errors through PocketBase, and renders authenticated
requests in a fresh VM. In development it reloads builds from disk. Render
failures return a PocketBase error by default. Set `FallbackToShell: true` to
serve the built `index.html` when rendering a GET or HEAD page fails. See
[page fallback](DOCS.md#page-fallback).

Use `Site.Handle` when a page needs Go-side policy before rendering. To serve
another frontend under a path such as `/console`, register its build with
`MountPath: "/console"`. See [PocketBase page handlers](DOCS.md#handle-a-page-route-in-go)
and [multi-frontend hosting](DOCS.md#mount-more-than-one-frontend).

## What is included

- Bounded VM pool with production defaults out of the box: `3s` render timeout, render concurrency and I/O byte caps (not a hard heap quota), a `2s` site `AcquireTimeout` default for short bursts (set `runtime.FailFast` (`-1`) to fail fast with HTTP `503` and `Retry-After: 1`; other negative values fail validation), VM recycling after 500 renders, idle eviction, graceful `Close`/`Shutdown(ctx)` across renderers/sites/cache/email, and `CGO_ENABLED=0` static compilation.
- Parallel `fetch()` on Go goroutines with explicit route and destination grants. When outbound Fetch is granted, the built-in transport checks resolved addresses before each dial and blocks special-use IPs; custom transports own connection-level checks.
- Web Platform APIs in Goja: `Request`, `Response`, `Headers`, `FormData`, `Blob`/`File`, `AbortController`, `URL`/`URL.canParse`, `ReadableStream`/`WritableStream`/`TransformStream`, `TextEncoderStream`/`TextDecoderStream`, `crypto.subtle`, and Go-backed `Intl` with IANA timezones.
- Streaming SSR: incremental chunked `ServeFetch` in Go plus `renderDocumentStream` and `renderReactPageStream` to stream React 19 `<Suspense>` directly into Vite's `index.html`.
- In-memory `ResponseCache` with singleflight coalescing, stale-while-revalidate, cookie/private-response safety, and PocketBase collection invalidation hooks.
- One npm package (`pbssr`) with isolated subpaths (`/vite`, `/server`, `/client`, `/react`, `/react-server`) and `pbssr-check -dir ./dist` (with optional `-fixture ./fixtures.json`) to smoke-test bundles in real Goja before deploying.

## Benchmarks and memory

Measured on an Apple M3 (`go test -bench=. -benchmem -benchtime=200ms ./...`):

| Benchmark | Time / op | Alloc / op | Allocs / op |
| --- | ---: | ---: | ---: |
| `BenchmarkReact19CachedHit` (`ResponseCache` hit) | 395 ns | 672 B | 8 |
| `BenchmarkRenderParallel` (parallel pool, minimal bundle) | 4.3 µs | 10.6 KiB | 318 |
| `BenchmarkServeFetchStreaming` (incremental `ServeFetch`) | 85.0 µs | 97.1 KiB | 1,446 |
| `BenchmarkFetchParallelSubrequests` (3 concurrent subrequests) | 132.8 µs | 137.8 KiB | 2,010 |
| `BenchmarkPreactRenderWarm` (Preact 10 + `fetch`) | 274.1 µs | 240.6 KiB | 3,563 |
| `BenchmarkReact19RenderToStringWarm` (React 19 + `fetch`) | 364.0 µs | 302.0 KiB | 3,781 |
| `BenchmarkReact19ServeFetchStreamingWarm` (React 19 `<Suspense>`) | 692.7 µs | 541.9 KiB | 9,583 |

In `TestReact19MemoryPerVMAndSustainedLoad`, 4 warm pooled React 19 VMs add 5.78 MiB of Go heap (1.45 MiB per VM) and stay flat at 7.40 MiB after 480 renders with VM recycling enabled. Larger app bundles with routers and editors scale proportionally.

## Repository layout

```text
pbssr/
├── context.go, renderer.go, http.go              # VM pool, ServeFetch streaming
├── fetch.go, fetch_transport.go, fetch_body.go  # parallel fetch(), outbound address checks, body helpers
├── site.go, handler.go, cache.go, manifest.go   # net/http Site, Handler, ResponseCache, build manifest
├── url.go, webapi.go, webapi_shims.go           # Web Platform APIs, shims/*.js embed loader
├── shims/*.js                                   # Web Streams, Blob/File, Headers, Fetch, clone, Intl fallback
├── intl.go, crypto.go                           # Go-backed Intl + IANA TZ, crypto.subtle
├── cmd/pbssr-check/                             # CLI to smoke-test built bundles in Goja
├── pocketbase/                                  # RegisterSite, Handler, BindJSVM ($app), RegisterJSVM ($ssr)
├── nodejs/                                      # optional goja_nodejs adapter (Buffer, util, url, require)
├── js/, js-test/                                # npm package (vite, server, client, react, react-server)
└── examples/                                    # vanilla, react-vite, routing, tanstack-router, email-delivery, and framework fixtures
```

## Documentation

- [docs/getting-started.md](docs/getting-started.md): Quickstarts for standalone `net/http`, existing Go apps, runtime-only calls, email, and PocketBase.
- [docs/routing.md](docs/routing.md): Multi-page routing recipe with shared route definitions, server loaders, titles, 404 responses, and client navigation.
- [docs/testing.md](docs/testing.md): Testing guide for Go `httptest` tests, `pbssrtest`, `fetchtest`, `emailtest`, `runtimetest`, Vitest, `pbssr-check`, security checks, and contributors.
- [docs/deployment.md](docs/deployment.md): Embedded binaries, Docker build stages, ARM builds, and multiple mounts.
- [DOCS.md](DOCS.md): Complete Go, PocketBase, Vite, streaming, caching, and Web API reference.
- [WEB.md](WEB.md): Detailed JavaScript document assembly and hydration guide.
- [TANSTACK.md](TANSTACK.md): TanStack Router and Query integration, including document hydration and shell fallback.
- [docs/extensions.md](docs/extensions.md): Extension authoring, lifecycle hooks, async admission, and `pbssr/nodejs`.
- [docs/email.md](docs/email.md): Standalone email rendering and pinned offline delivery recipes (stdlib MIME, go-mail, PocketBase, Resend).
- [docs/security.md](docs/security.md) and [docs/security-model.md](docs/security-model.md): Application security choices, current limits, and verification evidence.
- [docs/security-traceability.md](docs/security-traceability.md): Invariant-to-evidence matrix, release blockers, wording audit, and open maintainer questions.
- [docs/profiling-1000-items.md](docs/profiling-1000-items.md): Profiling setup for a React 19 1000-item SSR page, cached Site/fresh/pooled comparisons, Preact/plain/paginated/streaming render alternatives, phase/alloc indicators, and measured bottlenecks.
- [COMPATIBILITY.md](COMPATIBILITY.md): Supported toolchain versions, versioned compatibility report, framework fixtures, and runtime limits.
- [ARCHITECTURE.md](ARCHITECTURE.md): Design trade-offs and Goja engine boundaries.
- [FRAMEWORK-CONTRACTS.md](FRAMEWORK-CONTRACTS.md): Notes on framework conventions and metaframework boundaries.

## Running tests

From a checkout with Go 1.27+, Node 24, and pnpm 11.9.0:

```sh
./pbssr/scripts/check.sh
```

This runs `go vet` and `go test -race` across all Go modules, builds and tests the `pbssr` npm package (including executing Vite output in real Goja via `pbssr-check`), and verifies the React 19, Preact, Vue 3, Svelte 5, and Solid 1 fixtures.

## Contributing

Bug reports, Web Platform API tests, framework fixtures, and PRs are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) for local setup, module boundaries, and test commands.

## License

[MIT](LICENSE)

---

Built by [Ned Palacios](https://github.com/nedpals). Spread smoothly onto Go and PocketBase.
