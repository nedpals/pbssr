# Compatibility and limits

PBSSR renders trusted JavaScript bundles in Goja inside a Go process and provides a curated set of server-side Web APIs. It is not a Node.js server or a drop-in deployment adapter for JavaScript metaframeworks. Direct runtime calls, email rendering, and Vite library builds are also supported for applications that fit the runtime.

The versions below reflect this repository's declared toolchains and fixtures as of 2026-12-16. PBSSR is pre-release, has no published Go module or npm release yet, and makes no public support or backport promise. Pin and verify the exact versions your application deploys.

## Toolchains exercised

| Tool | Declared or pinned version | Verification scope |
| --- | --- | --- |
| Go | Go 1.27.0 in module declarations | Repository CI reads the module toolchain; see maintainer reports for specific recorded Go patch versions. |
| Node.js | `>=20` for build tooling | CI runs Node 24. Production Go binaries with prebuilt bundles do not require Node at runtime. |
| pnpm | `11.9.0` in `packageManager` | Repository JavaScript builds use frozen lockfiles. |
| Vite | `>=5.0.0 <9.0.0` peer range | CI matrix exercises Vite 5, 6, 7, and 8. |
| React / React DOM | Optional peer range `>=18.0.0 <20.0.0` | Repository fixtures exercise React 19. |
| PocketBase | `v0.40.4` in `github.com/nedpals/pbssr/pocketbase` | Adapter and mailer tests exercise PocketBase `v0.40.4`. |
| React Email | Optional peer range `>=5.0.0` | Email fixtures pin React Email `6.11.19`. |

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
| PocketBase adapter and JSVM hooks | Tested / experimental | JSVM hooks (`BindJSVM`/`RegisterJSVM`) require a custom Go executable, not the stock PocketBase binary. |
| React Email rendering | Tested | Rendering returns `email.Message`; delivery and recipients stay in your app. |
| Vite SSR, email, and library targets | Tested | Vite builds bundles in Node; Goja executes them at runtime. Node dev mode differs from Goja. |
| Nuxt, SvelteKit, SolidStart, Astro deployment adapters | Unsupported | No deployment adapters are included. |
| React Server Components | Unsupported | No RSC runtime or fixture is included. |

## Runtime limits

- **Web Platform and `Intl`:** PBSSR implements selected server-side Fetch, URL, Streams, Abort, encoding, crypto, and Go-backed `Intl` surfaces exercised by pinned Web Platform Tests and Node differential suites. It does not claim full browser or ECMA-402/CLDR parity; verify locale-sensitive formatting in target browsers.
- **Optional Node subset:** `github.com/nedpals/pbssr/nodejs` provides selected `Buffer`, `util`, `url`, restricted `require()`, and opt-in `AsyncLocalStorage.run`/`getStore`. It is not a full Node runtime, blocks filesystem loading by default, and omits the rest of `node:async_hooks`.
- **Trust and memory boundaries:** Goja is not an untrusted-code sandbox. Fresh VMs isolate JavaScript heap state for one call while Go memory, native resources, and host services stay shared. Native Go code must honor `context.Context` cancellation. Resource bounds limit configured work and I/O rather than enforcing a hard per-VM Go heap or CPU quota.

## Policy and resource defaults

- **Privacy and reuse defaults:** HTTP requests default to private visibility, fresh VM execution, and no shared response cache. Opt into public caching (`Policy.Visibility: pbssr.Public`) and VM pooling (`Policy.Isolation: pbssr.IsolationAllowPooled`) separately after review. See [Caching, privacy, and VM isolation](hosting/caching-and-isolation.md).
- **Configured defaults:** Authoritative default values for timeouts, concurrency, Fetch budgets, HTTP header/body caps, pool sizing, and timers live in GoDoc for [`pbssr.Config`](https://pkg.go.dev/github.com/nedpals/pbssr#Config), [`runtime.Config`](https://pkg.go.dev/github.com/nedpals/pbssr/runtime#Config), and [`fetch.Config`](https://pkg.go.dev/github.com/nedpals/pbssr/fetch#Config). See [limits, deadlines, and HTTP errors](runtime/limits-and-errors.md) for cross-layer sentinel rules and server timeout sizing.

For exact fixture versions and verification runs, see the [maintainer compatibility evidence](../reports/verification/compatibility.md). For dated Goja render latency and memory measurements under specific machine and bundle conditions, see the [runtime baseline](../reports/performance/runtime-baseline.md) and [1,000-item profile](../reports/performance/profiling-1000-items.md).
