# Product Marketing Context

**Document version:** v1
**Last updated:** 2026-12-06

## Product Overview
**One-liner:** Peanut Butter Sandwich Spread Renderer (aka PocketBase SSR) renders Vite and JavaScript web apps inside your Go binary using Goja, without a Node.js server process.
**What it does:** `pbssr` runs Goja JavaScript VMs inside a Go or PocketBase server, executing standard Fetch handlers (`fetch(request, context) -> Response`). Same-origin `fetch()` calls dispatch into your Go `http.Handler` in memory when both a handler and route grant allow it. Cross-origin `fetch()` calls are denied by default; when the host grants a destination, the built-in Go `http.RoundTripper` validates resolved addresses before dialing, while a custom transport owns connection-level checks. A companion Vite plugin splits client assets (`dist/client/`) from server bundles (`dist/server/`) and runs live SSR in `vite dev`.
**Product category:** Embedded Go SSR runtime and PocketBase frontend hosting library.
**Product type:** Open-source Go module + npm package (`pbssr`).
**Business model:** Free, open-source developer library.

## Target Audience
**Target companies:** Indie makers, small product teams, and Go/PocketBase developers shipping full-stack web apps on a single VPS, container, or binary.
**Decision-makers:** Full-stack developers and solo founders writing Go backends with React, Preact, Vue, or vanilla JS frontends.
**Primary use case:** Serving real server-rendered HTML, dynamic `<title>` and Open Graph tags, and progressive enhancement from a Go or PocketBase executable without deploying a Node.js SSR container alongside it.
**Jobs to be done:**
- Ship a React/Vue/Preact Vite frontend with SSR and SEO metadata inside one PocketBase or Go binary.
- Keep API calls during SSR fast and local by running `fetch('/api/...')` in-process against Go handlers with zero TCP hop.
- Deploy to a cheap single container (Railway, Fly.io, a small VPS) without managing two runtimes, reverse-proxy orchestration, or Node memory overhead.
**Use cases:**
- PocketBase apps needing crawler-friendly pages, social link previews, and fast first paint.
- Standalone Go `net/http` apps hosting an embedded (`embed.FS`) Vite frontend.
- Progressive-enhancement web apps using native HTML forms and server-rendered pages without a frontend framework.

## Problems & Pain Points
**Core problem:** Hosting a Vite SPA from Go or PocketBase normally forces a bad trade. Serve a blank `<div id="root"></div>` and crawlers, link unfurlers, and slow mobile connections get an empty page (or you end up maintaining a second HTML/meta template renderer in Go). Add SSR the usual way and you have to deploy, monitor, and proxy a separate Node.js server next to your Go binary.
**Why alternatives fall short:**
- Separate Node.js SSR server (Next.js, Nuxt, Remix on Node): doubles runtime infrastructure, adds network hops between SSR and Go/PocketBase APIs, and eats hundreds of megabytes of container RAM.
- Hand-rolled Go `html/template` SEO fallbacks: creates two parallel renderers (Go templates for bots and React/Vue for browsers) that drift out of sync.
- Raw Goja scripting without an SSR layer: lacks Web Platform APIs (`fetch`, Web Streams, `Intl`, `FormData`, `crypto.subtle`), VM pooling, leak cleanup, caching, and Vite build wiring.
**What it costs them:** Extra containers, higher hosting bills, duplicated metadata code, hydration mismatches, or invisible pages in search and link previews.
**Emotional tension:** Developers pick PocketBase and Go because one binary feels clean and low-maintenance. Bolting on a Node sidecar ruins the simplicity they chose Go for.

## Competitive Landscape
**Direct:** Embedding V8 (`v8go`) or QuickJS in Go. Falls short because CGO breaks cross-compilation (`CGO_ENABLED=0`), complicates Alpine/Docker builds, and still leaves you writing Web APIs, pooling, and Vite integration yourself.
**Secondary:** Running a separate Node/Bun SSR process (Next.js, React Router on Node, Astro Node adapter) in front of PocketBase. Falls short because you maintain two deployments, pay network latency on API fetches, and lose single-binary hosting.
**Indirect:** Pure Go templating (`html/template`, `templ` + HTMX). Works well for server-first apps, falls short when your product genuinely needs a rich interactive React/Vue/Preact client (maps, rich-text editors, offline PWAs).

## Differentiation
**Key differentiators:**
- Pure Go (`CGO_ENABLED=0` compatible) built on Goja with zero external runtime processes.
- In-process `fetch('/api/...')` dispatches to a Go `http.Handler` on concurrent goroutines when the host grants the route and supplies a handler. Outbound `fetch()` is denied by default; when the host grants a destination, the built-in Go `http.RoundTripper` checks resolved addresses before dialing, and a custom transport owns its own connection checks.
- Split Vite output (`dist/client/` public, `dist/server/` private) plus `pbssr.NewSite` and `pocketbase.RegisterSite` for static hosting, shell fallback, caching, and `embed.FS` single-binary packaging.
- Real Web Platform runtime: Web Streams (`ReadableStream`, `TransformStream`, `TextEncoderStream`, `TextDecoderStream`), React 19 `renderToReadableStream` streaming into Vite `index.html`, Go-backed `Intl` with IANA timezones, and `crypto.subtle`.
**How we do it differently:** `pbssr` treats Goja as a bounded Fetch runtime with fresh VMs and deny-by-default capabilities, and opt-in pooling for audited public workloads. One small npm package (`pbssr`) handles Vite builds, dev SSR, document assembly, and hydration.
**Why customers choose us:** They keep their React/Preact/Vue Vite workflow and still deploy a single Go binary.

## Objections
| Objection | Response |
|-----------|----------|
| "Isn't Goja too slow for React SSR?" | Warm pooled React 19 `renderToString` + `fetch()` renders in 364 us on an Apple M3 (395 ns on a `ResponseCache` hit), and 4 warm VMs add ~5.8 MiB of Go heap. For public pages with `ResponseCache`, Goja barely runs. |
| "What about `typeof window` and browser-only libraries?" | `window` is undefined by default so universal libraries detect SSR properly, and `pbssr/vite` stubs browser-only packages (`clientOnlyPackages` / `clientStubs`) in both dev SSR and production builds. |
| "Does it run full Next.js or TanStack Start?" | No. `pbssr` runs trusted ES2020 Fetch bundles without Node-only runtime APIs (`AsyncLocalStorage`, TCP sockets, native addons). Full metaframeworks need dedicated adapters. |

**Anti-persona:** Teams running heavy Node-only metaframeworks (Next.js App Router, Drizzle/Prisma inside JS server functions) or executing untrusted third-party JS code.

## Customer Language
**How they describe the problem:**
- "I love PocketBase's single binary, I don't want to spin up a Node container just for OG tags and SSR."
- "Why am I building `<meta>` tags twice in Go and React?"
- "Just spread my frontend onto PocketBase and serve HTML."
**Words to use:** single binary, Goja, in-process `fetch`, PocketBase, Vite, zero Node process, Fetch handler, explicit Fetch grants, optional pooling for audited public workloads.
**Words to avoid:** next-gen, seamless, robust, revolutionary, magic, drop-in replacement for every framework.

## Brand Voice
| Attribute | Means | Doesn't mean | Example line |
|-----------|-------|--------------|--------------|
| Direct | State what the code does, with real numbers and limits | Hype or vague adjectives | "4 warm React 19 VMs add 5.78 MiB of Go heap." |
| Playful in the name, plain in the docs | Smile once at "Peanut Butter Sandwich Spread Renderer", then get straight to working code | Forced food puns in every paragraph | "Peanut Butter Sandwich Spread Renderer (aka PocketBase SSR)." |
| Honest about boundaries | Name Goja's ES2020 and single-process limits upfront | Pretending to be Node.js | "Goja is a pure-Go JS interpreter for trusted bundles, not a Node runtime." |

**Tone by context:**
- README: Crisp, welcoming, lightly witty at the top, code-first within 10 seconds.
- Docs (`DOCS.md`, `COMPATIBILITY.md`): Plain, factual, exact API signatures and defaults.
- Errors / limits: Specific, candid, actionable.

## Proof Points
**Metrics (measured on Apple M3, `go test -bench=. -benchmem`):**
- `ResponseCache` hit: 395 ns/op, 672 B/op.
- Warm pooled Preact 10 + `fetch()`: 274 us/op.
- Warm pooled React 19 `renderToString` + `fetch()`: 364 us/op.
- Warm pooled React 19 `<Suspense>` streaming (`ServeFetch`): 693 us/op.
- Memory footprint: 4 warm React 19 VMs add 5.78 MiB Go heap (1.45 MiB/VM), flat at 7.40 MiB after 480 renders with recycling.
- Production usage: Powers `place-app` (React 19 + TanStack Router + TanStack Query + PocketBase + PWA) with 12 Playwright browser integration tests verifying hydration, progressive enhancement, offline shell precaching, and SEO metadata handoff.

## Goals
**Business goal:** Make `pbssr` clear, approachable, and self-sufficient enough for Go and PocketBase developers to adopt in minutes.
**Conversion action:** Run `examples/vanilla` or add `pbssr()` + `RegisterSite` / `NewSite` to an existing Go + Vite app.

## Learnings
*Decisions and tested lessons. Newest first.*
| Date | Learning | Evidence | Applies to | Status |
|------|----------|----------|------------|--------|
| 2026-12-06 | Keep the playful full name ("Peanut Butter Sandwich Spread Renderer aka PocketBase SSR") front and center in the README hero, then keep technical prose grounded and plain. | Founder naming direction. | README, docs | active |

## Changelog
- v1 (2026-12-06) — Initial product marketing context auto-drafted from codebase and founder naming direction.
