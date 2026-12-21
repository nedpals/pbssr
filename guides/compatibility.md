# Compatibility and limits

PBSSR renders trusted ES2020 JavaScript bundles in Goja inside your Go process with a curated set of server-side Web APIs. It is not a Node.js server or a deployment adapter for JavaScript metaframeworks. Direct runtime calls (`pbssr/runtime`), email rendering (`pbssr/email`), and Vite `library` builds are also supported when your code fits Goja.

## Framework and runtime coverage

These rows reflect what the repository fixtures actually exercise, not blanket compatibility across every plugin or major release line:

| Integration | Status in repository fixtures | Boundary or limit |
| --- | --- | --- |
| Plain JavaScript SSR | Tested | Application supplies routing and data loading. |
| React 19 SSR, streaming, and hydration | Tested | Hydration and routing stay in the application; streaming uses more CPU and allocations than buffered rendering. |
| Preact 10, Vue 3, Svelte 5 sync SSR, Solid 1 sync SSR | Tested | Build config, routing, state policy, and hydration stay in the application. |
| Svelte 5 async SSR with `pbssr/asynccontext` | Experimental | Requires the opt-in `AsyncLocalStorage` subset. |
| Solid async and streaming SSR | Experimental | SolidStart is not included. |
| TanStack Router SSR | Experimental | TanStack Start is not included; progressive streaming with cancellation remains experimental. |
| PocketBase adapter and JSVM hooks | Tested / experimental | Adapter and mailer are tested; JSVM hooks (`BindJSVM`/`RegisterJSVM`) are experimental and require a custom Go binary, not the stock PocketBase binary. |
| React Email rendering | Tested | Rendering returns `email.Message`; delivery and recipients stay in your app. |
| Vite SSR, email, and library targets | Tested | Vite builds bundles in Node; Goja executes them at runtime. Node dev mode differs from Goja. |
| Optional `pbssr/nodejs` and `pbssr/asynccontext` | Experimental | Selected APIs only; neither provides full Node parity or an isolation boundary. |
| Optional `pbssr/cache/redis` adapter | Tested (active-primary limits) | Independent Go module; core `pbssr` has no Redis dependency. Failover, replica reads, and restore can lose invalidation rotations. |
| Server-side Web Platform APIs | Partial, v0.1 scope | Pinned URL, Streams, Abort, Fetch, Headers, Request, and Response suites cover the supported subset, with 40 documented expected failures (2 runtime, 38 fetch). Expected failures are not passes; this is not full browser or Node compliance. |
| Nuxt, SvelteKit, SolidStart, Astro deployment adapters | Unsupported | No deployment adapters are included. |
| React Server Components | Unsupported | No RSC runtime or fixture is included. |

## Runtime boundaries

PBSSR implements the server-side Web Platform subset (Fetch, URL, Streams, Abort, encoding, `crypto`, and Go-backed `Intl`) exercised by pinned Web Platform Tests and Node differential checks, accepting 40 documented expected failures in v0.1.0 (2 runtime, 38 fetch). It does not claim full browser or ECMA-402/CLDR parity, so verify locale-sensitive formatting in target browsers.

Optional `github.com/nedpals/pbssr/nodejs` adds selected `Buffer`, `util`, `url`, restricted `require()`, and opt-in `AsyncLocalStorage.run`/`getStore`; it blocks filesystem loading by default and omits the rest of `node:async_hooks`.

Goja executes trusted code inside your Go process and is not an untrusted-code sandbox. Fresh VMs isolate JavaScript heap state for one run while Go memory, native resources, and host services remain shared, and resource limits cap configured work and I/O rather than enforcing a hard per-VM Go heap or CPU quota. See the [security guide](security.md) for the trust model and [Caching, privacy, and VM isolation](hosting/caching-and-isolation.md) for VM pooling and Redis active-primary failover limits.

## Toolchains and support

Declared ranges come from package metadata; repository evidence is what CI and fixtures actually exercised. Upstream support reflects each project's policy on 2026-12-20. A declared range does not guarantee every version inside it is tested or still receives upstream security fixes.

| Tool | Declared or peer range | Repository evidence | Upstream support check (2026-12-20) |
| --- | --- | --- | --- |
| Go | `go 1.27.0` in module declarations | Verified with Go 1.27.4 and 1.27.5; CGO-free builds across modules. | Go supports each major release until two newer majors exist; Go 1.26 and 1.27 are supported. |
| Node.js | npm engine `>=20` | Build and tooling checks recorded on Node 24.18.0. Production Go binaries with prebuilt bundles need no Node. | Active or Maintenance LTS lines are 22, 24, and 26. Node 20 is EOL upstream. |
| pnpm | `11.9.0` in `packageManager` | Frozen-lockfile repository builds and tests recorded with pnpm 11.9.0. | Repository build tooling pin; consumer apps can use npm, pnpm, or yarn. |
| Vite | Peer range `>=5.0.0 <9.0.0` | Tested on Vite 5.4.21, 6.4.6, 7.3.8, and 8.4.4. | Vite patches 8.4 and backports security fixes to 7.3, 8.2, 8.3, and 6.4. Earlier lines (including Vite 5) are unsupported upstream. |
| React / React DOM | Optional peer range `>=18.0.0 <20.0.0` | Fixtures exercise React 19.3.x with Goja and Chromium hydration. React 18 is declared but not exercised. | React backports security fixes to affected major versions. Only React 19 is verified here. |
| PocketBase | `v0.40.4` in `github.com/nedpals/pbssr/pocketbase` | Adapter, mailer, and JSVM tests exercise PocketBase v0.40.4. | Pinned dependency; check PocketBase release notes for upstream support. |
| React Email | Optional peer range `>=5.0.0` | Fixtures pin React Email 6.11.19. | Lower bound is not separately verified. |
| `pbssr/cache/redis` | Independent module using `github.com/redis/go-redis/v9 v9.10.0` | Adapter tests cover generation loss, corrupt-record repair, and replay safety against real Redis. | Active-primary invalidation only; see [shared external cache](hosting/caching-and-isolation.md#shared-external-cache-cachestore-and-pbssrcacheredis). |

Upstream policies: [Go release policy](https://go.dev/doc/devel/release), [Node.js releases](https://nodejs.org/en/about/previous-releases), [Vite releases](https://vite.dev/releases), [React versioning policy](https://react.dev/community/versioning-policy).

## Policy, defaults, and release status

- **Privacy and reuse defaults:** HTTP, direct runtime calls, and email default to fresh VMs, and `ResponseCache` enforces sharing restrictions independently of VM pooling. Configure [VM reuse and response caching](hosting/caching-and-isolation.md) separately.
- **Configured defaults:** Authoritative defaults for timeouts, concurrency, Fetch budgets, HTTP header/body caps, pool sizing, and timers live in GoDoc for [`pbssr.Config`](https://pkg.go.dev/github.com/nedpals/pbssr#Config), [`runtime.Config`](https://pkg.go.dev/github.com/nedpals/pbssr/runtime#Config), and [`fetch.Config`](https://pkg.go.dev/github.com/nedpals/pbssr/fetch#Config). See [limits, deadlines, and HTTP errors](runtime/limits-and-errors.md) for sentinel rules and server timeouts.
- **Versioning and security support:** [SECURITY.md](../SECURITY.md) covers vulnerability reporting and security-fix support (no SLA is promised). [Release maintenance](../reports/maintenance/releasing.md) documents coordinated Go/npm versioning and pre-1.0 breaking-change expectations. Host manifests (`version: 2`) follow the [artifact ABI contract](../reports/architecture/architecture.md#artifact-abi-compatibility).

For dated verification runs and benchmark reports, see [maintainer compatibility evidence](../reports/verification/compatibility.md), [release verification](../reports/maintenance/release-verification.md), [compiled SSR and tuning benchmarks](../reports/performance/compiled-ssr-and-tuning.md), and the [runtime baseline](../reports/performance/runtime-baseline.md).
