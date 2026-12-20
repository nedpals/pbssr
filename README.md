# pbssr

**Peanut Butter Sandwich Spread Renderer (aka PocketBase SSR).**

Add server-side rendering to your Go or PocketBase application without running a separate Node.js server. PBSSR renders compatible React, Preact, Vue, Svelte 5, Solid, and plain JavaScript apps inside your Go process with [Goja](https://github.com/dop251/goja), and works with PocketBase in a few lines or standalone with `net/http`.

[Guides](https://github.com/nedpals/pbssr/blob/master/guides/README.md) | [Compatibility and limits](https://github.com/nedpals/pbssr/blob/master/guides/compatibility.md) | [Security](https://github.com/nedpals/pbssr/blob/master/guides/security.md) | [Alternatives](https://github.com/nedpals/pbssr/blob/master/guides/alternatives.md)

## Why pbssr exists

Hosting a Vite app from Go or PocketBase usually forces an awkward choice. You either serve an empty `<div id="root"></div>` (bad for search crawlers, link previews, and slow connections), maintain a duplicate HTML/metadata renderer in Go, or deploy a separate Node.js container alongside your Go binary just to render pages.

`pbssr` keeps the single-binary setup you picked Go for. Your Go or PocketBase server keeps ownership of authentication, authorization, and data access.

Bundles must fit Goja and the host capabilities you configure. Projects that depend on arbitrary Node.js APIs, native addons, React Server Components, or a metaframework's server adapter need a deployment runtime that provides those features. See [Choose an SSR approach](https://github.com/nedpals/pbssr/blob/master/guides/alternatives.md) for trade-offs by deployment model.

## Try it (zero Node, zero bundler)

Requirements: Go 1.27 or later. PBSSR is pre-1.0 and its interfaces may change. Go modules have not yet been released. From a checkout root:

```sh
cd examples/vanilla
go run . -dev
```

Open <http://localhost:8080>. Edit the HTML or JavaScript and refresh. The [vanilla starter](https://github.com/nedpals/pbssr/blob/master/examples/vanilla/README.md) includes a Go API, native HTML forms, private server assets, and a single-file `embed.FS` production build; its in-memory messages reset on restart.

For a full React 19, Vite, and Go walkthrough, follow [Get started with SSR](https://github.com/nedpals/pbssr/blob/master/guides/getting-started.md).

## Quick look

Add `pbssr()` from `pbssr/vite` to your Vite build, then serve the split `dist/` output from Go or PocketBase (examples use the canonical `github.com/nedpals/pbssr` import path):

**PocketBase:**

```go
package main

import (
	"log"

	pbadapter "github.com/nedpals/pbssr/pocketbase"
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

**Standalone Go (`net/http`):**

```go
allow, err := fetch.AllowRoutes("GET /api/posts")
if err != nil {
	log.Fatal(err)
}
site, err := pbssr.NewSite(pbssr.SiteConfig{
	PublicDir: "./web/dist", // or PublicFS: embeddedDist
	Origin:    "https://example.com",
	Handler:   apiMux,
	Renderer:  pbssr.Config{Fetch: fetch.Config{AllowFetch: allow}},
})
if err != nil {
	log.Fatal(err)
}
defer site.Close()

mux.Handle("/", site)
```

See [Host with `net/http`](https://github.com/nedpals/pbssr/blob/master/guides/hosting/net-http.md) and [Host with PocketBase](https://github.com/nedpals/pbssr/blob/master/guides/hosting/pocketbase.md) for route handlers, multiple mounts, cache invalidation, and fallbacks.

## Security defaults

- **Run trusted code.** PBSSR runs application bundles and extensions inside the Go process. Use a separate isolation boundary for untrusted code.
- **Grant access explicitly.** Both in-process and outbound `fetch()` start denied; grant only the routes and destinations your bundle needs. Your Go handlers still authorize every caller.
- **Start with fresh VMs.** HTTP, direct runtime calls and email use a fresh VM by default. Fresh and pooled execution share request, result, cancellation and capability contracts, but pooled VMs reset and can retain host/native resources and closures until disposal. Audit shared JavaScript state and keep request-dependent application state request-local before enabling pooling. Explicit pooling includes authenticated requests.
- **Keep cache sharing independent.** `ResponseCache` enforces mandatory request and response sharing restrictions independently of VM selection; classification or pooling grants no permission to share. Credentials always bypass shared caching.
- **Keep host controls in Go.** PBSSR bounds supported execution and I/O (not a hard Go heap quota). The host owns authorization, data exposure, and server/process limits.

See the [security guide](https://github.com/nedpals/pbssr/blob/master/guides/security.md) and [SECURITY.md](https://github.com/nedpals/pbssr/blob/master/SECURITY.md).

## What is included

- **Pure Go (`CGO_ENABLED=0`):** Single static binaries with `//go:embed all:web/dist`, bounded render/I/O limits, and graceful `Close`/`Shutdown(ctx)`.
- **In-process and outbound `fetch()`:** Concurrent Go goroutine dispatch with explicit route allowlists (`fetch.AllowRoutes`) and dial-time address filtering on the built-in outbound transport.
- **Server-side Web Platform APIs:** `Request`, `Response`, `Headers`, `FormData`, `Blob`/`File`, `AbortController`, `URL`, Web Streams (`ReadableStream`, `WritableStream`, `TransformStream`, `TextEncoderStream`, `TextDecoderStream`), `crypto.subtle`, execution-scoped timers, and Go-backed `Intl` with IANA timezones.
- **Streaming SSR:** Incremental chunked `ServeFetch` in Go plus `renderDocumentStream` and `renderReactPageStream` for React 19 `<Suspense>`.
- **Response caching:** Opt into in-memory `ResponseCache` with singleflight, stale-while-revalidate, and PocketBase collection invalidation. Set `Cache.Allow` for Site catch-all routes. Credentialed requests bypass the cache. The optional `CacheStore` seam and independent `pbssr/cache/redis` module add shared caching across replicas, rotating per-key or namespace generations on invalidation. Invalidation is acknowledged on the active primary only; failover, replica reads and restore can lose rotations. See [Caching, privacy, and VM isolation](https://github.com/nedpals/pbssr/blob/master/guides/hosting/caching-and-isolation.md#shared-external-cache-cachestore-and-pbssrcacheredis) for rollout and recovery limits.
- **Vite plugin and Goja CLI:** One `pbssr` npm package with isolated subpaths (`/vite`, `/server`, `/client`, `/react`, `/react-server`, `/email`) plus `pbssr-check` to smoke-test built bundles directly in Goja before deploying.

## Origin and use

I originally built pbssr for PocketBase while working on [RouteTwelve](https://route12.app). I also use it on the [webDavao](https://webdavao.org) site and for email templates for an upcoming newsletter.

## FAQ

**Should I use pbssr instead of Next.js, Nuxt, SvelteKit, or another metaframework?**

Choose a metaframework when its server runtime and deployment adapters fit how you want to host your application. Choose pbssr when you want SSR inside an existing Go or PocketBase process and your bundle fits Goja's supported APIs. See [Choose an SSR approach](https://github.com/nedpals/pbssr/blob/master/guides/alternatives.md).

**Can I call the runtime directly or render emails without HTTP SSR?**

Yes. `pbssr/runtime` calls exported JavaScript functions from Go without HTML templates or an HTTP server, and `pbssr/email` renders React Email or JavaScript templates into transport-independent messages. Both are advanced APIs; see [Call JavaScript without SSR](https://github.com/nedpals/pbssr/blob/master/guides/runtime/direct-calls.md) and [Render email templates](https://github.com/nedpals/pbssr/blob/master/guides/runtime/email.md).

## Documentation

- [Guides index](https://github.com/nedpals/pbssr/blob/master/guides/README.md): getting started, Go and PocketBase hosting, frontend integration, testing, deployment, and advanced runtime APIs.
- [Compatibility and limits](https://github.com/nedpals/pbssr/blob/master/guides/compatibility.md): declared peer ranges, tested toolchains, upstream support, framework fixtures, and runtime boundaries.
- [Security policy](https://github.com/nedpals/pbssr/blob/master/SECURITY.md): vulnerability reporting and security-fix support policy.
- [Contributing](https://github.com/nedpals/pbssr/blob/master/CONTRIBUTING.md) and [MIT License](https://github.com/nedpals/pbssr/blob/master/LICENSE).

---

Built by [Ned Palacios](https://github.com/nedpals). Spread smoothly onto Go and PocketBase.
