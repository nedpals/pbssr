# PBSSR vs. other approaches

When you build a web app on Go or PocketBase, the real choice is which runtime renders HTML and how much of your application a tool takes over. PBSSR is a pure-Go (`CGO_ENABLED=0`) library that embeds Goja to render trusted Vite or plain JavaScript bundles inside your Go server, while Go keeps routing, authentication, and data access.

## PBSSR vs. Go templates, `templ`, and htmx

If you do not need React, Preact, Vue, Svelte, or Solid components, rendering HTML directly in Go is simpler and avoids embedding a JavaScript engine at all.

PBSSR is for projects that already want a JavaScript component UI and rich client-side interactivity, while keeping Go's single-binary deployment and avoiding a separate Node.js server.

## PBSSR vs. an embedded client-only SPA

Serving a plain Vite build via `//go:embed` needs zero server-side JavaScript execution and is the cleanest setup for logged-in dashboards or internal tools where search crawlers and link previews do not matter.

PBSSR extends that same `//go:embed` workflow when public routes need crawler-readable HTML, dynamic `<title>` and Open Graph tags, or progressive enhancement. You can also mix SSR pages with plain client-only routes (`site.ServeShell`) inside one frontend build.

## PBSSR vs. Next.js, Nuxt, SvelteKit, Astro, and TanStack Start

JavaScript metaframeworks ([Next.js](https://nextjs.org/docs/app/getting-started/server-and-client-components), [Nuxt](https://nuxt.com/docs/4.x/guide/concepts/rendering), [SvelteKit](https://svelte.dev/docs/kit/adapter-node), [Astro](https://docs.astro.build/en/guides/on-demand-rendering/), [TanStack Start](https://tanstack.com/start/latest/docs/framework/react/overview)) own routing, data loading, rendering modes, and client navigation end to end, and expect a JavaScript server runtime or platform adapter.

PBSSR takes the opposite split: it plugs into an existing Go or PocketBase server as a library. Your Go process keeps ownership of HTTP routing, auth, database access, and packaging, and `fetch('/api/...')` runs in memory against your Go `http.Handler` instead of hopping across containers.

Pick a metaframework when you want React Server Components, arbitrary Node.js packages, native addons, or the metaframework's integrated full-stack workflow. (Using TanStack Router as a library works in the [TanStack Router guide](frontend/tanstack-router.md), but TanStack Start has different server runtime requirements and is not supported.)

## PBSSR vs. Inertia.js Go adapters

[petaki/inertia-go](https://github.com/petaki/inertia-go) and [inertia-go/inertia-go](https://github.com/inertia-go/inertia-go) let Go controllers return Inertia page payloads directly to a React, Vue, or Svelte client without maintaining a separate REST API (`inertia-go/inertia-go` also documents optional Vite integration and an SSR HTTP client).

Pick Inertia when you want Rails- or Laravel-style server controllers and are fine running an external Node SSR process if you need SSR. Pick PBSSR when your frontend already fetches from Go or PocketBase HTTP endpoints and you want SSR inside your Go binary with no Node process at runtime.

## PBSSR vs. other Go SSR tools and embedded JS runtimes

Existing Go projects fall into three distinct architectural shapes.

### General-purpose JS runtimes in Go

[ski](https://github.com/shiroyk/ski) embeds Goja with Go bindings for JavaScript packages, and [Ramune](https://github.com/i2y/ramune) offers an embeddable JS/TS runtime with multiple engine backends and a Workers-style server option. Those target general script execution where you assemble rendering yourself. PBSSR focuses on the Vite split build, Go/PocketBase site hosting, in-process `fetch()`, hydration helpers, opt-in response caching, and Goja testing tools.

### Single-framework Go SSR compilers

[Golte](https://github.com/nichady/golte) compiles Svelte components for Go handlers with hydration; [Dark](https://github.com/i2y/dark) centers on Preact templates, htmx, and island hydration; [Go-SSR](https://github.com/natewong1313/go-react-ssr) and [gotossr](https://github.com/Xwudao/gotossr) focus on Go + React with generated TypeScript props. Pick one of these when you want tight conventions for a single UI library. PBSSR keeps a framework-neutral Fetch handler (`fetch(request, context) -> Response`) across React, Preact, Vue, Svelte 5, Solid, and plain JavaScript.

### Full-stack Go + JS frameworks and packagers

[Tifa](https://github.com/liustack/tifa) is a full-stack Go and React framework with file-based routes, Go data loaders, and generated TypeScript types; [Oganesson](https://github.com/moriyoshi/oganesson) compiles Next.js or Vite apps into a self-contained Go executable. Pick those when you want the tool to own project structure and routing end to end. PBSSR stays a composable library you mount onto an existing `net/http` mux or PocketBase app.

---

*Linked project descriptions were checked against each project's own documentation on 2026-12-16. This page compares architectural trade-offs rather than running comparative benchmarks; check each project's primary docs for current maintenance, runtime requirements, and feature support.*
