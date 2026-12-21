# pbssr

**Peanut Butter Sandwich Spread Renderer (aka PocketBase SSR).**

Add server-side rendering to a Go or PocketBase application without running a separate Node.js server. PBSSR runs compatible React, Preact, Vue, Svelte 5, Solid, or plain JavaScript apps inside your Go process with [Goja](https://github.com/dop251/goja). Same-origin `fetch()` calls dispatch in memory to your Go handlers, and the whole app ships as one `CGO_ENABLED=0` binary.

[Guides](https://github.com/nedpals/pbssr/blob/master/guides/README.md) | [PBSSR vs. other approaches](https://github.com/nedpals/pbssr/blob/master/guides/comparison.md) | [Compatibility and limits](https://github.com/nedpals/pbssr/blob/master/guides/compatibility.md) | [Security](https://github.com/nedpals/pbssr/blob/master/guides/security.md)

## Why pbssr exists

Hosting a Vite app from Go or PocketBase usually forces an awkward trade. You either serve an empty `<div id="root"></div>` (breaking search crawlers, link previews, and slow connections), maintain a duplicate HTML and metadata renderer in Go, or deploy a separate Node.js container alongside your Go binary just to render pages.

`pbssr` keeps the single-binary setup you picked Go for. `@nedpals/pbssr/vite` splits your frontend build into public browser assets (`dist/client/`) and a private ES2020 server bundle (`dist/server/`), though plain JavaScript apps can skip Vite completely. Your Go or PocketBase server serves static files from `dist/client/` (from disk or `//go:embed`), returns `404` for `/server/...`, and runs page requests in Goja where `fetch('/api/...')` calls your Go `http.Handler` on a goroutine with no TCP hop.

During development, `vite dev` keeps Vite HMR (running SSR in Node by default, or watching and rebuilding Goja bundles with `dev.mode: 'native'`). Before deploying, `pbssr-check` smoke-tests your compiled bundle in real Goja. Your Go server keeps ownership of authentication, authorization, and data access.

## Install and quick look

Requirements: Go 1.27 or later. PBSSR is pre-1.0 (`v0.1.0`) and its interfaces may change.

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

Open <http://localhost:8080>, edit the HTML or JavaScript, and refresh. The [vanilla starter](https://github.com/nedpals/pbssr/blob/master/examples/vanilla/README.md) includes a Go API, native HTML forms, private server assets, and a single-file `embed.FS` production build (its in-memory messages reset on restart).

For complete single-binary Vite examples, see the [PocketBase + React starter](https://github.com/nedpals/pbssr/blob/master/examples/pocketbase-react/README.md), the [React + Vite + Go starter](https://github.com/nedpals/pbssr/blob/master/examples/react-vite/README.md), or the [Get started with SSR](https://github.com/nedpals/pbssr/blob/master/guides/getting-started.md) walkthrough.

## What is included

- Single static `CGO_ENABLED=0` binaries with `//go:embed all:web/dist`, bounded render/I/O limits, and graceful `Close` / `Shutdown(ctx)`.
- Server-side Web Platform APIs: `Request`, `Response`, `Headers`, `FormData`, `Blob`/`File`, `AbortController`, `URL`, Web Streams (`ReadableStream`, `WritableStream`, `TransformStream`, `TextEncoderStream`, `TextDecoderStream`), `crypto.subtle`, execution-scoped timers, and Go-backed `Intl` with IANA timezones.
- Incremental streaming SSR (`ServeFetch`, `renderDocumentStream`, `renderReactPageStream`) for React 19 `<Suspense>`.
- Opt-in `ResponseCache` with singleflight, stale-while-revalidate, PocketBase collection invalidation, and an optional `pbssr/cache/redis` module for sharing public pages across replicas (see [Caching, privacy, and VM isolation](https://github.com/nedpals/pbssr/blob/master/guides/hosting/caching-and-isolation.md) for isolation rules and Redis failover limits).
- One `@nedpals/pbssr` npm package with isolated subpaths (`/vite`, `/server`, `/client`, `/react`, `/react-server`, `/email`) plus `pbssr-check` to smoke-test compiled bundles in real Goja before deploying.

## Performance and limits

Goja is a pure-Go ECMAScript interpreter with no JIT. In local fixture benchmarks on an Apple M3 (Go 1.27, `-cpu=4`, measured 2026-12-18):

| Workload | Median render time | Notes |
| --- | --- | --- |
| 20-item catalog page | 2.0 to 2.4 ms (Vue 3 SFC, Svelte 5, Solid, plain JS); 5.4 ms (React 19) | Pooled VMs |
| 1,000-item catalog page | 9.1 ms (Vue 3 SFC), 10.0 ms (Svelte 5), 14.8 ms (Solid); 150 ms (React 19) | React allocates ~65 MB uncached |
| Cached public page (`ResponseCache`) | Microseconds in process | Skips Goja completely |
| Minimal page, fresh VM per render | ~0.5 ms | Default unpooled mode |

These are local workload measurements, not general guarantees; see the [compiled SSR and tuning benchmarks](https://github.com/nedpals/pbssr/blob/master/reports/performance/compiled-ssr-and-tuning.md) and [runtime baseline](https://github.com/nedpals/pbssr/blob/master/reports/performance/runtime-baseline.md) for full tables and reproduction scripts.

Bundles must fit Goja and the host capabilities you enable. Projects that rely on arbitrary Node.js APIs, native addons, or React Server Components need a runtime that provides those features. See [Compatibility and limits](https://github.com/nedpals/pbssr/blob/master/guides/compatibility.md) for tested frameworks and boundaries.

## Security defaults

PBSSR executes trusted application bundles and Go extensions inside your Go process; run untrusted user JavaScript in a separate OS or process sandbox. Both in-process and outbound `fetch()` start denied until you grant explicit routes or destinations, and outbound requests on the built-in transport check resolved IP addresses at dial time.

HTTP renders, direct runtime calls, and email all use a fresh JavaScript heap per execution by default. Opt into VM pooling (`Execution`) only after auditing your bundle for module-scoped state. `ResponseCache` is opt-in per route and always bypasses credentialed requests, even when pooling is enabled.

PBSSR bounds render durations and I/O (not a hard Go heap quota), while your Go server keeps authentication, authorization, CSRF protection, and HTTP/process limits. See the [security guide](https://github.com/nedpals/pbssr/blob/master/guides/security.md) and [SECURITY.md](https://github.com/nedpals/pbssr/blob/master/SECURITY.md).

## Where I use it

I originally built pbssr for PocketBase and use it in two of my own projects:

- [RouteTwelve](https://route12.app): a PocketBase, React, and TanStack Router app for sharing local map directions. This is where pbssr started: `pocketbase.RegisterSite` server-renders the homepage, public routes, and social/oEmbed metadata with collection cache invalidation, while private and unlisted routes render from the SPA shell.
- [webDavao](https://webdavao.org): the webDavao community site and upcoming newsletter in one PocketBase binary. One Vite build runs both `ssr` and `email` targets so the homepage, event pages, and issue archive render via Goja SSR while newsletter emails render from the same PocketBase records with `pbssr/email`.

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
