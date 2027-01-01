# pbssr

**Peanut Butter Sandwich Spread Renderer (aka PocketBase SSR).**

Server-side rendering for Go and PocketBase without a separate Node.js server. PBSSR runs compatible React, Preact, Vue, Svelte 5, Solid, or plain JavaScript apps inside your Go process with [Goja](https://github.com/dop251/goja). Same-origin `fetch()` calls go straight to your Go handlers in memory, and everything compiles into one `CGO_ENABLED=0` binary.

[Guides](https://github.com/nedpals/pbssr/blob/master/guides/README.md) | [PBSSR vs. other approaches](https://github.com/nedpals/pbssr/blob/master/guides/comparison.md) | [Compatibility and limits](https://github.com/nedpals/pbssr/blob/master/guides/compatibility.md) | [Security](https://github.com/nedpals/pbssr/blob/master/guides/security.md)

## Why pbssr exists

I built pbssr while working on [RouteTwelve](https://route12.app), a PocketBase app where shared map links needed real Open Graph previews and server-rendered pages. Hosting a Vite app from Go usually forces an awkward trade: serve an empty `<div id="root"></div>`, maintain a second HTML renderer in Go that drifts out of sync, or bolt a Node.js container onto the single binary you picked Go for.

With `pbssr`, `@nedpals/pbssr/vite` splits your build into public browser files in `dist/client/` and a private ES2020 server bundle in `dist/server/`. Plain JavaScript apps can skip Vite completely. Your Go or PocketBase server serves `dist/client/` from disk or `//go:embed`, returns `404` for `/server/...`, and runs page requests in Goja. When your frontend calls `fetch('/api/...')`, it hits your Go `http.Handler` on a goroutine with no TCP hop, while Go still handles auth and data.

In development, `vite dev` keeps full HMR. It runs SSR in Node by default, or watches and rebuilds Goja bundles with `dev.mode: 'native'`. Before deploying, `pbssr-check` smoke-tests your compiled bundle in real Goja.

## Install and quick look

Requirements: Go 1.27 or later. PBSSR is pre-1.0 (`v0.1.0`) and APIs may change.

```sh
go get github.com/nedpals/pbssr
go get github.com/nedpals/pbssr/pocketbase  # optional PocketBase adapter
npm install @nedpals/pbssr                  # Vite plugin and JS/React helpers
```

Add `pbssr()` from `@nedpals/pbssr/vite` to `vite.config.ts`, write a server entry that loads data over root-relative `fetch()`, and serve the built `dist/` tree from Go.

**Frontend server entry (`web/src/entry-server.tsx`):**

```tsx
import { defineReactServer } from '@nedpals/pbssr/react-server';
import { PostsPage, type Post } from './PostsPage';

export default defineReactServer<unknown, Post[], Post[]>({
  load: async () => {
    // Use '/api/collections/posts/records' with PocketBase collections.
    const res = await fetch('/api/posts');
    if (!res.ok) throw new Error(`GET /api/posts returned ${res.status}`);
    return (await res.json()) as Post[];
  },
  render: (posts) => <PostsPage posts={posts} />,
  bootstrap: (posts) => posts, // explicit opt-in; omit to keep data out of HTML
});
```

**PocketBase (`main.go`):**

```go
package main

import (
	"log"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/fetch"
	pbadapter "github.com/nedpals/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase"
)

func main() {
	app := pocketbase.New()
	allow, err := fetch.AllowRoutes("GET /api/collections/posts/records")
	if err != nil {
		log.Fatal(err)
	}
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicDir: "./web/dist", // or PublicFS: embeddedDist
		Renderer:  pbssr.Config{Fetch: fetch.Config{AllowFetch: allow}},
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

For route handlers, multiple mounts, cache invalidation, and fallbacks, see [Host with `net/http`](https://github.com/nedpals/pbssr/blob/master/guides/hosting/net-http.md) and [Host with PocketBase](https://github.com/nedpals/pbssr/blob/master/guides/hosting/pocketbase.md).

## Try it without Node or a bundler

From a checkout of this repository, you can run plain-JavaScript SSR with Go alone:

```sh
go run -C examples/vanilla . -dev
```

Open <http://localhost:8080>, edit the HTML or JavaScript, and refresh. The [vanilla starter](https://github.com/nedpals/pbssr/blob/master/examples/vanilla/README.md) includes a Go API, native HTML forms, private server assets, and a single-file `embed.FS` production build. Messages live in memory and reset on restart.

For complete single-binary Vite examples, see the [PocketBase + React starter](https://github.com/nedpals/pbssr/blob/master/examples/pocketbase-react/README.md), the [React + Vite + Go starter](https://github.com/nedpals/pbssr/blob/master/examples/react-vite/README.md), or the [Get started with SSR](https://github.com/nedpals/pbssr/blob/master/guides/getting-started.md) walkthrough.

## What is included

- Single static `CGO_ENABLED=0` binaries with `//go:embed all:web/dist`, bounded render and I/O limits, and graceful `Close` / `Shutdown(ctx)`.
- Server-side Web Platform APIs: `Request`, `Response`, `Headers`, `FormData`, `Blob`/`File`, `AbortController`, `URL`, Web Streams, `crypto.subtle`, execution-scoped timers, and Go-backed `Intl` with IANA timezones.
- Streaming SSR via `ServeFetch`, `renderDocumentStream`, and `renderReactPageStream` for React 19 `<Suspense>`.
- Opt-in `ResponseCache` with singleflight, stale-while-revalidate, PocketBase collection invalidation, and an optional `pbssr/cache/redis` module for multi-replica setups (see [Caching, privacy, and VM isolation](https://github.com/nedpals/pbssr/blob/master/guides/hosting/caching-and-isolation.md) for Redis failover limits).
- Render pages from your PBSSR app at build time. Give `prerender.Export` URLs like `/` and `/docs/` and it writes the HTML and browser assets to a directory you can deploy to a static host. For custom publishing, `prerender.Generate` passes each file to a Go callback. [Static site guide](https://github.com/nedpals/pbssr/blob/master/guides/hosting/static-export.md) · [Docs site example](https://github.com/nedpals/pbssr/blob/master/examples/docs-site/)
- One `@nedpals/pbssr` npm package with isolated subpaths (`/vite`, `/server`, `/client`, `/react`, `/react-server`, `/email`) plus `pbssr-check` to test built bundles in Goja before deploying.

## Performance and limits

Goja is a pure-Go ECMAScript interpreter with no JIT, so big component trees are not free. On an Apple M3 (Go 1.27, `-cpu=4`, measured 2026-12-18):

| Workload | Median render time | Notes |
| --- | --- | --- |
| 20-item catalog page | 2.0 to 2.4 ms (Vue 3 SFC, Svelte 5, Solid, plain JS); 5.4 ms (React 19) | Pooled VMs |
| 1,000-item catalog page | 9.1 ms (Vue 3 SFC), 10.0 ms (Svelte 5), 14.8 ms (Solid); 150 ms (React 19) | React allocates ~65 MB uncached |
| Cached public page (`ResponseCache`) | Microseconds in process | Skips Goja completely |
| Minimal page, fresh VM per render | ~0.5 ms | Default unpooled mode |

Measure your own bundle, since render time depends heavily on your framework and tree size. For React on large lists, `ResponseCache` or a compiled framework like Vue or Svelte makes a big difference. Full tables and reproduction scripts are in the [compiled SSR and tuning benchmarks](https://github.com/nedpals/pbssr/blob/master/reports/performance/compiled-ssr-and-tuning.md) and [runtime baseline](https://github.com/nedpals/pbssr/blob/master/reports/performance/runtime-baseline.md).

Goja is an embedded interpreter, so apps that need arbitrary Node APIs, native addons, or React Server Components belong on a runtime that provides them. See [Compatibility and limits](https://github.com/nedpals/pbssr/blob/master/guides/compatibility.md) for what is tested and where the boundaries are.

## Security defaults

Run only your own trusted bundles and Go extensions inside PBSSR. If you need to execute untrusted user JavaScript, put it in a separate OS or process sandbox. Both in-process and outbound `fetch()` start denied until you allow specific routes or hosts, and the built-in outbound transport checks resolved IP addresses at dial time.

HTTP renders, direct runtime calls, and email all start with a fresh JavaScript heap per call. Turn on VM pooling (`Execution`) only after auditing your bundle for shared module state. `ResponseCache` is opt-in per route and always skips credentialed requests, even with pooling enabled.

PBSSR caps render durations and I/O (though not Go's total heap), while your Go server still handles auth, CSRF protection, and HTTP/process limits. See the [security guide](https://github.com/nedpals/pbssr/blob/master/guides/security.md) and [SECURITY.md](https://github.com/nedpals/pbssr/blob/master/SECURITY.md).

## Where I use it

I run pbssr in two of my own PocketBase projects:

- [RouteTwelve](https://route12.app): a React and TanStack Router app for sharing local map directions. `pocketbase.RegisterSite` renders the homepage, public routes, and social/oEmbed metadata with collection cache invalidation, while private and unlisted routes fall back to the SPA shell.
- [webDavao](https://webdavao.org): the community site and upcoming newsletter in one PocketBase binary. One Vite build runs both `ssr` and `email` targets so the homepage, event pages, and issue archive render via Goja SSR while newsletter emails render from the same PocketBase records with `pbssr/email`.

## FAQ

**How does pbssr compare to Next.js, Nuxt, SvelteKit, Go templates, or Inertia?**

Metaframeworks own routing, data loading, and deployment end to end on a JS server runtime. PBSSR plugs into an existing Go or PocketBase binary so Go stays in charge of your API, auth, and packaging. See [PBSSR vs. other approaches](https://github.com/nedpals/pbssr/blob/master/guides/comparison.md) for trade-offs across Go templates, embedded SPAs, metaframeworks, Inertia, and other Go SSR tools.

**Can I call the runtime directly or render emails without HTTP SSR?**

Yes. `pbssr/runtime` calls exported JavaScript functions from Go without HTML templates or an HTTP server, and `pbssr/email` renders React Email or JavaScript templates into transport-independent messages. Both are advanced APIs; see [Call JavaScript without SSR](https://github.com/nedpals/pbssr/blob/master/guides/runtime/direct-calls.md) and [Render email templates](https://github.com/nedpals/pbssr/blob/master/guides/runtime/email.md).

## Documentation

- [Guides index](https://github.com/nedpals/pbssr/blob/master/guides/README.md): getting started, Go and PocketBase hosting, frontend integration, testing, deployment, and advanced runtime APIs.
- [Compatibility and limits](https://github.com/nedpals/pbssr/blob/master/guides/compatibility.md): tested toolchains, framework fixtures, and runtime boundaries.
- [Security policy](https://github.com/nedpals/pbssr/blob/master/SECURITY.md): vulnerability reporting and security-fix support policy.
- [Contributing](https://github.com/nedpals/pbssr/blob/master/CONTRIBUTING.md) and [MIT License](https://github.com/nedpals/pbssr/blob/master/LICENSE).

---

Built by [Ned Palacios](https://github.com/nedpals). Spread smoothly onto Go and PocketBase.
