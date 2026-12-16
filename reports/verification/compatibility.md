# Compatibility evidence

This report preserves the fixture versions and status classifications recorded
for the repository snapshot at base commit `4fdce2d1`. It describes evidence
available to maintainers, not a release support promise. Consumer-facing
compatibility boundaries are in the
[compatibility guide](../../guides/compatibility.md).

## Toolchain declarations and recorded runs

| Component | Declaration or pinned fixture version | Recorded evidence |
| --- | --- | --- |
| Go | Modules declare Go 1.27.0 | Compatibility and race verification was recorded with Go 1.27.4 and 1.27.5 in the dated records below. |
| Node.js | npm engine `>=20` | Repository CI used Node 24; local records include Node 24.18.0. Production Go binaries with prebuilt bundles do not require Node. |
| pnpm | `11.9.0` package manager | Frozen lockfile builds and JS tests are recorded in the verification reports. Consumer workspaces used their own lockfile versions. |
| Vite | Peer range `>=5.0.0 <9.0.0` | CI matrix exercises Vite 5 through 8; local fixture lockfiles use Vite 6.4.6. |
| React / React DOM | Optional peer range `>=18.0.0 <20.0.0` | SSR fixtures lock React 19.3.x. |
| Svelte | 5.61.1; Vite plugin 6.2.4 | Sync fixture tested; async fixture is experimental; the fixture has no Svelte streaming server API. |
| Solid | solid-js 1.9.21; vite-plugin-solid 2.11.10 | Sync fixture tested; async and streaming fixture paths are experimental. |
| React Email | Optional peer range `>=5.0.0`; fixture 6.11.19 | Email rendering and build fixtures are present. |
| PocketBase | `v0.40.4` | Adapter and email examples exercise this version. |

These values are fixture and package declarations from the repository, not
evidence that every release in a range is compatible. See the consumer guide
for limits and application-owned responsibilities.

## Fixture classifications

| Surface | Recorded status | Evidence scope or limitation |
| --- | --- | --- |
| Core Go runtime, `net/http` Site/Handler, ResponseCache, and `pbssr-check` | Tested | Go tests and vanilla, React/Vite, routing, and SSR fixture applications. |
| Vite SSR, email, library targets, development modes, immutable generations | Tested | Vite 5–8 CI matrix and JS build/test suites. |
| Plain JavaScript SSR and native HTML forms | Tested | Vite-free vanilla application fixture. |
| React 19 SSR, streaming, and hydration | Tested | SSR fixture, React starter, routing fixture, and Chromium checks. |
| Preact 10, Vue 3, Svelte 5 sync SSR, Solid 1 sync SSR | Tested | Server rendering fixtures; hydration remains application-owned. |
| Svelte 5 async SSR with optional async-context module | Experimental | Async component and hydration fixture; requires minimal AsyncLocalStorage. |
| Solid async and streaming SSR | Experimental | Fixture-only render and hydration paths; SolidStart is not included. |
| TanStack Router SSR | Experimental | Router fixture checks full-document hydration; progressive streaming is experimental. |
| PocketBase adapter | Tested | PocketBase 0.40.4 adapter tests and delivery example. |
| PocketBase JSVM hooks | Experimental | Requires a custom Go executable; JSVM queries are synchronous. |
| Optional `pbssr/nodejs` and `pbssr/asynccontext` | Experimental | Selected APIs only; neither provides full Node parity or an isolation boundary. |
| Web Platform APIs | Partial | Pinned URL, Streams, Abort, Fetch, Headers, Request, and Response suites include expected failures and exclusions. |
| Nuxt, SvelteKit, SolidStart, Astro deployment adapters | Unsupported | No adapters are present. |
| React Server Components | Unsupported | No implementation or fixture is present. |
| Full Node.js, full browser DOM, full ECMA-402/CLDR parity | Unsupported | The runtime implements selected server-side surfaces only. |
| Untrusted JavaScript execution | Unsupported | Goja is not an adversarial-code sandbox. |

## Evidence provenance

- The 2026-12-15 security traceability run records Go 1.27.5, Node 24.18.0,
  pnpm 11.9.0, and Chromium 153.0.8010.12 at base `95884213`. Its exact
  commands and results remain in
  [security traceability](security-traceability.md#evidence-run-record).
- The 2026-12-15 release verification report records earlier WPT, race, JS,
  embedded binary, dependency, and platform results, along with checks not run
  in that pass. See
  [release verification](../maintenance/release-verification.md).
- Merged PR #258 reports a later deployment/fuzz verification expansion. PR
  #258 is newer than this report's base commit; its checks are **unverified in
  this checkout**. See the
  [history reconciliation](../maintenance/history-reconciliation.md#merged-pr-provenance).

The pinned WPT inventory, expected failures, exclusions, and differential
scope are maintained in
[`runtime/testdata/wpt/README.md`](../../runtime/testdata/wpt/README.md).
