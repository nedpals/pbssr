# PBSSR guides

PBSSR renders trusted JavaScript web apps inside a Go or PocketBase binary using Goja, with zero Node.js server process at runtime and in-process `fetch()` into your Go handlers. Vite is an optional build step for SSR.

**New to PBSSR?**

- Want to try SSR with zero Node or bundler from a checkout of this repo? Run the [plain JavaScript starter](../examples/vanilla/README.md).
- Building a React + Vite + Go app? Follow [Get started with SSR](getting-started.md).
- Adding SSR to an existing Go or PocketBase service? Jump to [Host with `net/http`](hosting/net-http.md) or [Host with PocketBase](hosting/pocketbase.md).

## Start here

- [Get started with SSR](getting-started.md) walks through installing PBSSR, building a React 19 + Vite frontend, and serving it from Go.
- [PBSSR vs. other approaches](comparison.md) contrasts PBSSR with Go templates/htmx, embedded SPAs, JavaScript metaframeworks, Inertia adapters, and other Go SSR tools.
- [Compatibility and limits](compatibility.md) covers what works today, runtime boundaries, and tested toolchains.

## Host in Go

- [Host with `net/http`](hosting/net-http.md) mounts a complete frontend with `pbssr.NewSite`, adds SSR to an existing Go app with `MountPath` or `pbssr.Handler`, and covers page fallbacks and response header ownership.
- [Host with PocketBase](hosting/pocketbase.md) integrates one or more frontends with PocketBase routing, record-change cache invalidation, and low-level JSVM hooks.
- [Export a static site](hosting/static-export.md) renders an explicit route list from a `pbssr.Site` with `pbssr/prerender`, either to a static directory (`Export`) or to a callback (`Generate`).
- [Configure `fetch()` and canonical origins](hosting/fetch-and-origins.md) sets up in-process route grants, outbound destinations, `TrustedProxy`, and per-render Fetch budgets.
- [Caching, privacy, and VM isolation](hosting/caching-and-isolation.md) covers `Execution`, public route selection and `ResponseCache` with singleflight and stale-while-revalidate.

## Build the frontend

- [Add multi-page routing](frontend/routing.md) builds shared route definitions, per-route loaders, 404 responses, and client navigation.
- [Document rendering, streaming, and hydration](frontend/rendering-and-hydration.md) documents `@nedpals/pbssr/server`, `@nedpals/pbssr/client`, `@nedpals/pbssr/react`, `@nedpals/pbssr/react-server`, selective SSR/PWA modes, and deterministic hydration.
- [Vite plugin and build targets](frontend/vite.md) documents `@nedpals/pbssr/vite`, `ssr`/`email`/`library` targets, `reactAdapter`, boundaries and stubs, and Node dev mode versus native Goja dev mode.
- [Use TanStack Router and Query](frontend/tanstack-router.md) walks through the tested full-document integration and its limits.

## Test, secure, and deploy

- [Test Go applications and fixtures](testing/go-tests.md) picks test boundaries and shows `httptest`, `pbssrtest`, `fetchtest`, and `emailtest` examples.
- [Test frontend code and built bundles](testing/frontend-and-cli.md) covers Vitest unit tests, the `pbssr-check` Goja CLI, JSON fixtures, and browser checks.
- [Security guide](security.md) defines the trust model, VM isolation boundary, capability grants, independent cache privacy, and host responsibilities. The [security policy](../SECURITY.md) records reporting and supported versions.
- [Deploy a PBSSR application](deployment.md) covers `//go:embed`, multi-stage Docker images, cross-compilation, multiple mounts, the v2 artifact ABI, rollouts, and generation pruning.

## Advanced runtime and other targets

- [Runtime lifecycle, bundles, and observability](runtime/lifecycle-and-bundles.md) explains build layouts, immutable generations, the six lifetimes, bundle sources, startup validation, `EffectiveConfig`, capability probes, and `DecisionObserver`.
- [Limits, deadlines, and HTTP errors](runtime/limits-and-errors.md) documents uniform validation rules, HTTP I/O limits, host deadlines and memory sizing, sentinel errors, and the shared HTTP error and fallback contract.
- [Web APIs, timers, and optional Node modules](runtime/web-apis.md) lists built-in Web Platform APIs, execution-scoped timer behavior, `pbssr/nodejs`, and optional `AsyncLocalStorage`.
- [Call JavaScript without SSR](runtime/direct-calls.md) builds a `library` target and calls JavaScript exports directly from Go with `pbssr/runtime`.
- [Render email templates](runtime/email.md) builds and renders React Email or JavaScript templates in Goja, with offline delivery recipes for stdlib MIME, `go-mail`, PocketBase, and Resend.
- [Write Go runtime extensions](runtime/extensions.md) covers `runtime.Module`, single-owner Goja threading, VM lifecycle hooks, `DispatchAsync`, per-runtime native imports, and `runtimetest`.

Full exported Go signatures, struct fields, and defaults live in [GoDoc](https://pkg.go.dev/github.com/nedpals/pbssr). Maintainer architecture notes, verification records, and release procedures live in [reports/](../reports/README.md).
