# Compatibility and limits

PBSSR renders trusted JavaScript bundles in Goja inside a Go process and provides a curated set of server-side Web APIs. It is not a Node.js server or a drop-in deployment adapter for JavaScript metaframeworks. Direct runtime calls, email rendering, and Vite library builds are also supported for applications that fit the runtime.

The `@nedpals/pbssr` npm package and Go modules are versioned as described in [release maintenance](../reports/maintenance/releasing.md). The repository examples use the local checkout.

## Release and support status

[SECURITY.md](../SECURITY.md) explains how to report vulnerabilities privately and how security fixes are supported. [Release maintenance](../reports/maintenance/releasing.md) records coordinated Go/npm versioning, pre-1.0 breaking-change and migration expectations, and artifact ABI ownership. No response-time or disclosure SLA is promised. Host artifact manifests (`version: 2`) follow the versioned [artifact ABI contract](../reports/architecture/architecture.md#artifact-abi-compatibility); see [Deploy a PBSSR application](deployment.md) for operator procedures.

## Toolchains and support

Declared ranges are package metadata. Repository evidence is what the fixtures exercised. Upstream support is the vendor's policy on 2026-12-20. A declared range does not mean every version in it is tested or still receives upstream security fixes.

| Tool | Declared or peer range | Repository evidence | Upstream support check (2026-12-20) |
| --- | --- | --- | --- |
| Go | `go 1.27.0` in module declarations | Recorded verification with Go 1.27.4 and 1.27.5; CGO-free builds across modules. | Go supports each major release until two newer majors exist; Go 1.26 and 1.27 are supported. |
| Node.js | npm engine `>=20` | Build and tooling checks recorded on Node 24.18.0. Production Go binaries with prebuilt bundles do not require Node. | Active or Maintenance LTS lines are 22, 24 and 26. Node 20 is EOL upstream, so the declared range includes EOL lines and versions earlier than the tested release. |
| pnpm | `11.9.0` in `packageManager` | Frozen-lockfile JavaScript builds and tests recorded with pnpm 11.9.0. | Build tooling declared by this repository. |
| Vite | Peer range `>=5.0.0 <9.0.0` | Tested on Vite 5.4.21, 6.4.6, 7.3.8 and 8.4.4. | Vite releases regular patches for 8.4 and backports important or security fixes to 7.3, 8.2, 8.3 and 6.4. Earlier lines, including Vite 5, are unsupported upstream. The peer range includes versions that are neither tested nor upstream supported. |
| React / React DOM | Optional peer range `>=18.0.0 <20.0.0` | Fixtures exercise React 19.3.x with real Goja and Chromium hydration. React 18 is declared but not exercised. | React's versioning policy uses major releases for breaking changes and backports security fixes to affected major versions. Only React 19 is verified here. |
| PocketBase | `v0.40.4` in `github.com/nedpals/pbssr/pocketbase` | Adapter, mailer and JSVM tests exercise PocketBase v0.40.4. | Pinned dependency; check PocketBase release notes for upstream support. |
| React Email | Optional peer range `>=5.0.0` | Fixtures pin React Email 6.11.19. | The lower bound is not separately verified. |
| `pbssr/cache/redis` | Independent module using `github.com/redis/go-redis/v9 v9.10.0` | Adapter tests cover generation loss, corrupt-record repair and replay safety against real Redis. | Invalidation is acknowledged on the active primary only; asynchronous replication, failover and restore can lose rotations. |

Upstream checks: [Go release policy](https://go.dev/doc/devel/release), [Node.js releases](https://nodejs.org/en/about/previous-releases), [Vite releases](https://vite.dev/releases), [React versioning policy](https://react.dev/community/versioning-policy).

## Framework and runtime coverage

These rows describe what repository fixtures exercise, not blanket compatibility across every plugin or major release line:

| Integration | Status in repository fixtures | Boundary or limit |
| --- | --- | --- |
| Plain JavaScript SSR | Tested | Application supplies routing and data loading. |
| React 19 SSR, streaming, and hydration | Tested | Hydration and routing are application-owned; streaming has higher CPU/allocation overhead than buffered rendering. |
| Preact 10, Vue 3, Svelte 5 sync SSR, Solid 1 sync SSR | Tested | Build config, routing, state policy, and hydration stay in the application. |
| Svelte 5 async SSR with `pbssr/asynccontext` | Experimental | Requires the opt-in `AsyncLocalStorage` subset. |
| Solid async and streaming SSR | Experimental | SolidStart is not included. |
| TanStack Router SSR | Experimental | TanStack Start is not included; progressive streaming with cancellation remains experimental. |
| PocketBase adapter and JSVM hooks | Tested / experimental | Adapter and mailer are tested; JSVM hooks (`BindJSVM`/`RegisterJSVM`) are experimental and require a custom Go executable, not the stock PocketBase binary. |
| React Email rendering | Tested | Rendering returns `email.Message`; delivery and recipients stay in your app. |
| Vite SSR, email, and library targets | Tested | Vite builds bundles in Node; Goja executes them at runtime. Node dev mode differs from Goja. |
| Optional `pbssr/nodejs` and `pbssr/asynccontext` | Experimental | Selected APIs only; neither provides full Node parity or an isolation boundary. |
| Optional `pbssr/cache/redis` adapter | Tested with active-primary limits | Independent Go module; core `pbssr` has no Redis dependency. The adapter uses per-key and namespace generations for invalidation, rejects stale tokens after metadata loss and repairs corrupt entries conditionally. Failover and restore can lose rotations. |
| Server-side Web Platform APIs | Partial, v0.1 scope | Pinned URL, Streams, Abort, Fetch, Headers, Request and Response suites cover the supported subset, with 40 documented expected failures (2 runtime, 38 fetch). Expected failures are not passes, and this is not full browser or Node compliance. |
| Nuxt, SvelteKit, SolidStart, Astro deployment adapters | Unsupported | No deployment adapters are included. |
| React Server Components | Unsupported | No RSC runtime or fixture is included. |

## Runtime limits

- **Web Platform and `Intl`:** PBSSR implements selected server-side Fetch, URL, Streams, Abort, encoding, crypto, and Go-backed `Intl` surfaces exercised by pinned Web Platform Tests and Node differential suites. The v0.1.0 compatibility scope accepts the 40 pinned expected failures (2 runtime, 38 fetch), intentional exclusions and the documented optional Node subset. It does not claim full browser or ECMA-402/CLDR parity; verify locale-sensitive formatting in target browsers.
- **Optional Node subset:** `github.com/nedpals/pbssr/nodejs` provides selected `Buffer`, `util`, `url`, restricted `require()`, and opt-in `AsyncLocalStorage.run`/`getStore`. It is not a full Node runtime, blocks filesystem loading by default, and omits the rest of `node:async_hooks`.
- **Trust and memory boundaries:** Goja is not an untrusted-code sandbox. Fresh VMs isolate JavaScript heap state for one call while Go memory, native resources, and host services stay shared. Native Go code must honor `context.Context` cancellation. Resource bounds limit configured work and I/O rather than enforcing a hard per-VM Go heap or CPU quota.
- **Optional Redis cache:** `pbssr/cache/redis` is an optional `CacheStore` adapter for sharing cached public pages across replicas. It implements generation rotation, stale-token rejection after metadata loss, replay-safe invalidation, bounded metadata and conditional corrupt-record recovery, with tests against real Redis. Invalidation is acknowledged on the active Redis primary only: asynchronous replication, replica reads, failover or promotion and restore can lose metadata or rotations. If stale content after failover or restore is unacceptable, clear the affected namespace or change `CacheConfig.Namespace` or adapter `KeyPrefix` before serving from the new primary. See [shared external cache](hosting/caching-and-isolation.md#shared-external-cache-cachestore-and-pbssrcacheredis).

## Policy and resource defaults

- **Privacy and reuse defaults.** Fresh VMs are the default for HTTP, direct runtime calls and email. Fresh and pooled execution share request, result, cancellation and capability contracts. Audited pooled bundles must keep request-dependent application state request-local. `ResponseCache` enforces mandatory request and response sharing restrictions independently of VM selection. Configure [VM reuse and response caching](hosting/caching-and-isolation.md) independently.
- **Configured defaults:** Authoritative default values for timeouts, concurrency, Fetch budgets, HTTP header/body caps, pool sizing, and timers live in GoDoc for [`pbssr.Config`](https://pkg.go.dev/github.com/nedpals/pbssr#Config), [`runtime.Config`](https://pkg.go.dev/github.com/nedpals/pbssr/runtime#Config), and [`fetch.Config`](https://pkg.go.dev/github.com/nedpals/pbssr/fetch#Config). See [limits, deadlines, and HTTP errors](runtime/limits-and-errors.md) for cross-layer sentinel rules and server timeout sizing.

For fixture versions, status classifications, dated evidence and remaining release gates, see the [maintainer compatibility evidence](../reports/verification/compatibility.md) and [release verification report](../reports/maintenance/release-verification.md). For dated Goja render latency and memory measurements under specific machine and bundle conditions, see the [runtime baseline](../reports/performance/runtime-baseline.md) and [1,000-item profile](../reports/performance/profiling-1000-items.md). For contract ownership and stability classes, see the [contract map](../reports/architecture/architecture.md#contract-map-ownership-and-stability).
