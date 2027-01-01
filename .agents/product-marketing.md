# Product Marketing Context

**Document version:** v4
**Last updated:** 2026-12-21

## Product Overview

**One-liner:** Peanut Butter Sandwich Spread Renderer (pbssr, aka PocketBase SSR) renders trusted Vite and JavaScript web apps inside a Go process using Goja, without running a separate Node.js server.
**What it does:** The core Go library runs JavaScript Fetch handlers (`fetch(request, context) -> Response`) inside Goja VMs and serves rendered pages through `net/http`, while an optional PocketBase module (`pbssr/pocketbase`) integrates with PocketBase's router, record hooks, and lifecycle. Same-origin `fetch()` calls dispatch into your Go `http.Handler` in memory when granted; outbound `fetch()` is denied by default and uses dial-time address filtering on the built-in transport when granted. The `@nedpals/pbssr` npm package provides Vite build integration (`dist/client/` public, `dist/server/` private), server document assembly, and client hydration helpers. Separate APIs support email template rendering (`pbssr/email`) and direct Go-to-JS runtime calls (`pbssr/runtime`).
**Product category:** Server-side rendering library for Go applications.
**Product type:** Open-source Go modules (`v0.1.1` published across core, `pocketbase`, `nodejs`, and `cache/redis`) and npm package (`@nedpals/pbssr`, `0.1.0` published; `0.1.1` prepared but not yet published).
**Business model:** Free, open-source software (MIT).

## Target Audience

**Target users:** Indie makers, small product teams, and Go or PocketBase developers shipping full-stack web apps on a single VPS, container, or binary.
**Decision-makers:** Usually the full-stack developer or small team owning both the Go backend and the JavaScript frontend.
**Primary use case:** Serve real server-rendered HTML, dynamic `<title>` and Open Graph metadata, and progressive enhancement from an existing Go or PocketBase executable without deploying a Node.js SSR container alongside it.
**Jobs to be done:**
- Ship a React, Preact, Vue, Svelte, Solid, or plain JS Vite frontend with SSR and SEO metadata inside one PocketBase or Go binary.
- Keep API calls during SSR local by dispatching `fetch('/api/...')` in-process against Go handlers without a TCP hop.
- Deploy to a single container or small VPS without maintaining two runtimes or reverse-proxy orchestration between Go and Node.
- Render email templates or call JavaScript library exports directly from Go when those workflows fit Goja.
**Use cases:**
- PocketBase apps needing crawler-friendly pages, link previews, and fast first paint.
- Standalone Go `net/http` apps hosting an embedded (`//go:embed`) Vite frontend.
- Progressive-enhancement web apps using native HTML forms and server-rendered pages without a frontend build step.
- Advanced non-HTTP workflows: transactional/newsletter email template rendering (`pbssr/email`) and direct JS library calls (`pbssr/runtime`).

## Problems & Pain Points

**Core problem:** Hosting a Vite SPA from Go or PocketBase normally forces an awkward trade. Serve a blank `<div id="root"></div>` and search crawlers, link unfurlers, and slow mobile connections get an empty page (or you maintain a second HTML/metadata renderer in Go that drifts out of sync). Add SSR the usual way and you have to deploy, monitor, and proxy a separate Node.js server next to your Go binary.
**What it costs them:** Extra containers, higher hosting bills, duplicated metadata code, hydration drift, or blank pages in search and link previews.
**Emotional tension:** Developers pick PocketBase and Go because one binary feels clean and low-maintenance. Bolting on a Node sidecar ruins the simplicity they chose Go for.

## Scope, Fit, and Differentiation

SSR is the lead product identity and primary reader path. Email rendering (`pbssr/email`) and direct runtime execution (`pbssr/runtime`) are supported advanced uses for developers comfortable configuring runtime capabilities.

**Architectural differentiators:**
- Pure Go (`CGO_ENABLED=0` compatible) built on Goja with zero external runtime processes at runtime.
- In-process `fetch('/api/...')` dispatches to a Go `http.Handler` on concurrent goroutines when the host grants the route and supplies a handler. Outbound `fetch()` is denied by default; when granted, the built-in Go `http.RoundTripper` checks resolved addresses at dial time, and custom transports own their own connection checks.
- Split Vite output (`dist/client/` public, `dist/server/` private with atomic generation manifests) plus `pbssr.NewSite` and `pocketbase.RegisterSite` for static hosting, shell fallback, in-memory `ResponseCache`, and `embed.FS` single-binary packaging.
- Server-side Web Platform runtime: Web Streams (`ReadableStream`, `TransformStream`, `TextEncoderStream`, `TextDecoderStream`), React 19 `renderToReadableStream` streaming into Vite `index.html`, execution-scoped timers, Go-backed `Intl` with IANA timezones, and `crypto.subtle`.
- SSR uses fresh VMs by default and requires explicit Fetch grants. `Execution` controls VM reuse. Explicit pooling includes authenticated renders, which always bypass `ResponseCache`.
- One small npm package (`@nedpals/pbssr`) with isolated subpaths (`/vite`, `/server`, `/client`, `/react`, `/react-server`, `/email`) and `pbssr-check` to test built bundles in real Goja.

**Boundaries:** Goja is an embedded ECMAScript interpreter, not Node.js. Do not imply support for arbitrary Node APIs, native addons, React Server Components, untrusted JavaScript, or full metaframework server adapters. Optional `AsyncLocalStorage` propagation is available via `pbssr/asynccontext` and `pbssr/nodejs`; it implements `run`/`getStore` only and is not a security isolation boundary.

## Positioning

State plainly what pbssr runs, where it runs, and what the Go host must configure. Explain Goja and module boundaries upfront. Frame deployment trade-offs as architectural choices that depend on application requirements; keep competitor positioning research private outside tracked files, and never claim pbssr is faster, smaller, safer, or easier than named alternatives without comparable evidence.

## Objections & Anti-Personas

| Objection | Response |
|-----------|----------|
| "Isn't Goja too slow for React SSR?" | Cite the dated [compiled SSR and tuning benchmarks](../reports/performance/compiled-ssr-and-tuning.md) and [runtime baseline](../reports/performance/runtime-baseline.md) with their exact Apple M3, Go 1.27, and fixture conditions (20-item pages ~2.0–2.4 ms for Vue/Svelte/Solid/plain JS and ~5.4 ms for React 19; 1,000-item pages ~9.1 ms Vue SFC / ~10.0 ms Svelte 5 / ~14.8 ms Solid vs ~150 ms React 19), and explain that `ResponseCache` skips VM execution on public cache hits. |
| "What about `typeof window` and browser-only libraries?" | `window` is undefined by default so universal libraries detect SSR properly, and `@nedpals/pbssr/vite` supports fail-fast `clientOnlyPackages` and `clientStubs` in server builds. |
| "Does it run full Next.js, Nuxt, SvelteKit, or TanStack Start?" | No. pbssr executes trusted ES2020 Fetch bundles in Goja with selected Web APIs and optional `pbssr/nodejs` / `pbssr/asynccontext` subsets (`AsyncLocalStorage.run`/`getStore`). Metaframeworks with full Node server adapters need a deployment runtime that provides those APIs. |

**Anti-persona:** Teams running Node-only metaframework server adapters, native Node addons, React Server Components, or executing untrusted third-party JavaScript inside the Go process.

## Vocabulary & Language

**Words to use:** single binary, Goja, in-process `fetch`, PocketBase, Vite, zero Node process at runtime, Fetch handler, explicit Fetch grants, fresh VMs by default, pooling for audited bundles, opt-in response caching for public pages.
**Words to avoid:** next-gen, revolutionary, magic, drop-in replacement for every framework, SSRF-safe (describe dial-time address filtering instead), strict sandbox (Goja is for trusted bundles), and generic hype adjectives.

## Brand Voice

| Attribute | Means | Doesn't mean | Example line |
|-----------|-------|--------------|--------------|
| Direct | State what the API does, with exact defaults and limits | Hype or vague adjectives | "Both in-process and outbound `fetch()` start denied." |
| Playful in the name, plain in the docs | Smile once at "Peanut Butter Sandwich Spread Renderer", then get straight to working code | Forced food puns in every paragraph | "Peanut Butter Sandwich Spread Renderer (aka PocketBase SSR)." |
| Honest about boundaries | Name Goja's ES2020 and single-process limits upfront | Pretending to be Node.js or a security sandbox | "Goja is a pure-Go JS interpreter for trusted bundles, not a Node runtime." |
| Grounded first-person for author experience | Speak plainly as the author about actual first-party use | Fake enthusiasm ("I'm excited to share...") or invented customer quotes | "I originally built pbssr for PocketBase while working on RouteTwelve." |

**Tone by context:**
- README: Crisp, welcoming, lightly witty at the hero and sign-off, concrete JS + Go code taste within seconds, concise security and performance summaries linked to authoritative guides/reports.
- Guides (`guides/`): Plain, task-focused, standalone consumer commands first, single source of truth for deep contracts (link rather than copy-paste caveats), and GoDoc links for field catalogs.
- Reports (`reports/`): Neutral, dated maintainer records distinguishing verified local runs, PR-reported runs, proposals, and open gates.

Approved sample: "Peanut Butter Sandwich Spread Renderer (aka PocketBase SSR)."

## Founder Context and Proof

I originally built pbssr for PocketBase while working on [RouteTwelve](https://route12.app) (PocketBase + React + TanStack Router app for sharing local map directions, using `pocketbase.RegisterSite` for SSR of public routes and metadata with collection cache invalidation, and SPA shell fallback for private/unlisted routes). I also use it on [webDavao](https://webdavao.org) (the community site and upcoming newsletter in one PocketBase binary, using one Vite build with both `ssr` and `email` targets so web pages and `pbssr/email` newsletter templates render from the same PocketBase records). This is first-party use, not third-party endorsement or proof of newsletter circulation.

No customer quotes or third-party outcomes are approved for public copy. When performance numbers help, cite the dated [compiled SSR and tuning benchmarks](../reports/performance/compiled-ssr-and-tuning.md) and [runtime baseline](../reports/performance/runtime-baseline.md), preserving their machine, bundle, and workload conditions instead of quoting numbers as general guarantees.

## Goals

**Project goal:** Make pbssr clear, approachable, and self-sufficient enough for Go and PocketBase developers to evaluate, adopt, and operate from published Go modules and `@nedpals/pbssr`.
**Reader action:** Install `github.com/nedpals/pbssr` and `@nedpals/pbssr`, run the zero-Node vanilla starter (`examples/vanilla`), follow [Get started with SSR](../guides/getting-started.md), or navigate by topic from [guides/README.md](../guides/README.md).

## Learnings

| Date | Learning | Evidence | Applies to | Status |
|------|----------|----------|------------|--------|
| 2026-12-21 | Keep `README.md` focused on the builder's mental model, side-by-side JS + Go code, dated benchmark context, and concise security summaries. Keep full VM-lifecycle, Redis failover, and benchmark methodology specs in their single authoritative guide or report rather than repeating them across files. Lead with published install commands (`go get`, `npm install`, `go run ...@latest`). | Docs audit and founder alignment, 2026-12-21. | README, js/README, guides | active |
| 2026-12-18 | Keep public positioning SSR-first. Library-first composability constrains module seams and resource ownership. A standalone cache borrows its renderer. A Site owns its renderer and cache. | #263 to #265, `NewResponseCache` and `NewSite` | Architecture, README, guides, marketing copy | active |
| 2026-12-16 | Lead public positioning with SSR; place direct runtime use and email rendering as supported advanced uses. Keep first-party project use distinct from customer endorsement. | Founder decisions, 2026-12-16. | README, guides, marketing copy | active |
| 2026-12-06 | Keep the playful full name ("Peanut Butter Sandwich Spread Renderer aka PocketBase SSR") front and center in the README hero, then keep technical prose grounded and plain. | Founder naming direction. | README, docs | active |

## Changelog

- v5 (2027-01-01): Updated package metadata for published `v0.1.1` Go modules; npm `0.1.1` remains prepared but unpublished after local npm authentication failed.
- v4 (2026-12-21): Updated package metadata for published `v0.1.0` Go modules and `@nedpals/pbssr`; added dated compiled-SSR benchmark reference to objections; logged README flow and single-source-of-truth doc hygiene learnings.
- v3 (2026-12-18): Clarified VM reuse, cache ownership and SSR positioning.
- v2 (2026-12-16): Repositioned SSR as the lead use, clarified advanced runtime and email use, corrected AsyncLocalStorage scope, removed unsupported customer quotes and competitor claims, and reconciled v1 positioning depth (core problem, differentiators, objections, brand voice table) based on founder decisions.
- v1 (2026-12-06): Initial product marketing context auto-drafted from codebase and founder naming direction.
