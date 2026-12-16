# Choose an SSR approach

Checked 2026-12-16 against each linked project's documentation. These tools solve overlapping problems with different trade-offs. Use this list to decide which candidates fit your deployment model; it is not a benchmark ranking or compatibility test.

## If you want to keep a Go HTTP application

PBSSR compiles a Vite SSR, email, or library bundle and executes it in Goja inside your pure-Go (`CGO_ENABLED=0`) process, with zero Node.js server at runtime and in-process `fetch()` against your Go handlers. Your Go or PocketBase application keeps ownership of routing, data access, authorization, and single-binary deployment, while adopting the renderer, Site handler, PocketBase adapter, response cache, and test helpers as needed.

Other Go projects take different approaches:

- [ski](https://github.com/shiroyk/ski) embeds Goja with Go bindings for JavaScript packages. Evaluate it when you want a general JavaScript environment in Go and plan to assemble rendering or app behavior yourself.
- [Oganesson](https://github.com/moriyoshi/oganesson) compiles Next.js or Vite apps into a self-contained Go executable. Evaluate it when its supported framework and packaging model fit your project.
- [Golte](https://github.com/nichady/golte) compiles Svelte components for rendering from Go HTTP handlers with hydration support. It is a focused choice for Svelte component rendering.
- [Go-SSR](https://github.com/natewong1313/go-react-ssr) and [gotossr](https://github.com/Xwudao/gotossr) provide Go and React SSR workflows with generated TypeScript props and web-server integration. Check each project's current build and runtime requirements.
- [Tifa](https://github.com/liustack/tifa) is a full-stack Go and React framework with file-based routes, Go data loaders, generated TypeScript types, and an integrated build/deploy workflow. Choose it when you want framework conventions to own more of the application.
- [Dark](https://github.com/i2y/dark) is a Go SSR framework centered on Preact templates, htmx, and island hydration.
- [Ramune](https://github.com/i2y/ramune) is an embeddable Go JavaScript/TypeScript runtime supporting multiple engine backends and a Workers-style server option. Evaluate it when the primary goal is general JavaScript/TypeScript execution or Workers-style handlers in Go.

These summaries reflect each project's own documentation. Verify current maintenance, framework support, runtime requirements, and deployment behavior directly before adopting one.

## If you want a full JavaScript metaframework

JavaScript metaframeworks own routing, data loading, rendering modes, and client transitions end to end. PBSSR does not replace them; it hosts compatible prebuilt bundles inside a Go process.

- [Next.js](https://nextjs.org/docs/app/getting-started/server-and-client-components) is a React framework with Server and Client Components and framework-managed rendering.
- [Nuxt](https://nuxt.com/docs/4.x/guide/concepts/rendering) provides server, client, and hybrid rendering modes for Vue applications.
- [SvelteKit](https://svelte.dev/docs/kit/adapter-node) provides Svelte's application framework with a Node server adapter and other platform adapters.
- [Astro](https://docs.astro.build/en/guides/on-demand-rendering/) supports static build output and on-demand server rendering through deployment adapters.
- [TanStack Start](https://tanstack.com/start/latest/docs/framework/react/overview) is TanStack's full-stack React framework. Its server runtime requirements differ from using TanStack Router as a library; PBSSR's TanStack Router example does not establish TanStack Start compatibility.

Pick a metaframework when its server runtime and deployment adapters match how you want to host your application.

## If you want an Inertia server adapter

[petaki/inertia-go](https://github.com/petaki/inertia-go) and [inertia-go/inertia-go](https://github.com/inertia-go/inertia-go) are separate Go adapters for Inertia.js. Both serve Inertia page responses to a JavaScript client; `inertia-go/inertia-go` also documents optional Vite integration and an SSR HTTP client. Choose an Inertia adapter when you want Inertia's page protocol and client navigation instead of embedding Goja.

## What to evaluate before committing

For each candidate, check recent releases and maintenance activity, supported framework and JavaScript syntax versions, server runtime requirements, streaming behavior, request isolation, security controls, build outputs, and testing tools. Refer to each project's primary documentation for current details; this guide makes no comparative speed, size, security, or feature-parity claims.
