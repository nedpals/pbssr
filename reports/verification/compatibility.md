# Compatibility evidence

> **Historical provenance:** Issue, pull-request, and consumer-app references
> in this report come from an earlier private development repository. They are
> not publicly accessible from this repository, and consumer checks do not run
> in the PBSSR checkout.

This report records fixture versions and status classifications for the PBSSR
v0.1.0 candidate. The latest independent verification pass ran on 2026-12-19 at
`235e7617`. The current merged candidate is `f5f0e9ef` (2026-12-20, including
#285 through #292); final candidate verification is still pending in #140.
#288 adds generation rotation, stale-token rejection and conditional
corrupt-record repair to `pbssr/cache/redis`, with real Redis tests recorded on
the PR; final candidate Redis verification is also still pending in #140.
Consumer-facing boundaries are in the
[compatibility guide](../../guides/compatibility.md).

## Toolchain declarations, recorded evidence and upstream support

Declared ranges are package metadata. Recorded evidence is what ran in the
repository or consumers. Upstream support is the vendor's policy checked on
2026-12-20 through [Go releases](https://go.dev/doc/devel/release),
[Node.js releases](https://nodejs.org/en/about/previous-releases),
[Vite releases](https://vite.dev/releases), and
[React versioning policy](https://react.dev/community/versioning-policy).

| Component | Declaration or peer range | Recorded evidence | Upstream support check (2026-12-20) |
| --- | --- | --- | --- |
| Go | Modules declare Go 1.27.0 | Compatibility and race verification recorded with Go 1.27.4 and 1.27.5; 2026-12-19 pass used the Go 1.26.7 host toolchain with `GOTOOLCHAIN=go1.27.5`. | Go supports each major until two newer majors exist; Go 1.26 and 1.27 are supported. |
| Node.js | npm engine `>=20` | Repository checks and local records include Node 24.18.0; production Go binaries with prebuilt bundles do not require Node. | Active or Maintenance LTS lines are 22, 24 and 26. Node 20 is EOL upstream, so the declared range includes unsupported lines and versions above the tested major. |
| pnpm | `11.9.0` package manager | Frozen lockfile builds and JS tests recorded with pnpm 11.9.0 in the workspace; consumer workspaces use their own lockfile versions. | Repository build tooling, not a runtime dependency. |
| Vite | Peer range `>=5.0.0 <9.0.0` | 2026-12-19 matrix verified 5.4.21, 6.4.6, 7.3.8 and 8.4.4 (10 files, 160/160 tests each); local fixture lockfiles use Vite 6.4.6. | Vite releases regular patches for 8.4 and backports important or security fixes to 7.3, 8.2, 8.3 and 6.4. Earlier lines, including Vite 5, are unsupported upstream. The declared peer range is wider than tested and upstream-supported lines. |
| React / React DOM | Optional peer range `>=18.0.0 <20.0.0` | SSR fixtures lock and exercise React 19.3.x with Goja and Chromium hydration; React 18 is declared but not exercised. | React's versioning policy uses major releases for breaking changes and backports security fixes to affected major versions. |
| Svelte | 5.61.1; Vite plugin 6.2.4 | Sync fixture tested; async fixture is experimental; the fixture has no Svelte streaming server API. | Check Svelte release notes for upstream support of pinned versions. |
| Solid | solid-js 1.9.21; vite-plugin-solid 2.11.10 | Sync fixture tested; async and streaming fixture paths are experimental. | Check Solid release notes for upstream support of pinned versions. |
| React Email | Optional peer range `>=5.0.0`; fixture 6.11.19 | Email rendering and build fixtures are present. | Lower bound not separately verified. |
| PocketBase | `v0.40.4` | Adapter, mailer and JSVM examples exercise this version. | Pinned dependency; check PocketBase release notes. |
| `pbssr/cache/redis` | Independent module using `go-redis/v9 v9.10.0` | Module present after #283. #288 adds real Redis regression tests for generation loss, corrupt-record recovery and replay safety; the PR also recorded passing Redis, race and CGO-free checks. Final candidate verification is still pending in #140. | Invalidation is acknowledged on the active primary only; asynchronous replication, failover and restore can lose rotations. |

These values distinguish declared ranges, executable evidence and upstream
support. A declared range does not establish that every version in it is tested
or receives upstream security updates. See the consumer guide for limits and
application-owned responsibilities.

## Fixture classifications

| Surface | Recorded status | Evidence scope or limitation |
| --- | --- | --- |
| Core Go runtime, `net/http` Site/Handler, ResponseCache, and `pbssr-check` | Tested | Go tests and vanilla, React/Vite, routing, and SSR fixture applications at the dated revisions. |
| Vite SSR, email, library targets, development modes, immutable generations | Tested | Vite 5-8 matrix and JS build/test suites; final candidate rerun pending #140. |
| Plain JavaScript SSR and native HTML forms | Tested | Vite-free vanilla application fixture. |
| React 19 SSR, streaming, and hydration | Tested | SSR fixture, React starter, routing fixture, and Chromium checks. |
| Preact 10, Vue 3, Svelte 5 sync SSR, Solid 1 sync SSR | Tested | Server rendering fixtures; hydration remains application-owned. |
| Svelte 5 async SSR with optional async-context module | Experimental | Async component and hydration fixture; requires minimal AsyncLocalStorage. |
| Solid async and streaming SSR | Experimental | Fixture-only render and hydration paths; SolidStart is not included. |
| TanStack Router SSR | Experimental | Router fixture checks full-document hydration; progressive streaming is experimental. |
| PocketBase adapter | Tested | PocketBase 0.40.4 adapter tests and delivery example. |
| PocketBase JSVM hooks | Experimental | Requires a custom Go executable; JSVM queries are synchronous. |
| Optional `pbssr/nodejs` and `pbssr/asynccontext` | Experimental | Selected APIs only; neither provides full Node parity or an isolation boundary. |
| Optional `pbssr/cache/redis` | Candidate; final verification pending | Independent Go module; #288 adds generation checks, stale-token rejection after metadata loss and conditional corrupt-record repair; final candidate verification is still pending in #140. Failover and restore can lose rotations. |
| Web Platform APIs | Partial, accepted v0.1 scope | Pinned URL, Streams, Abort, Fetch, Headers, Request and Response suites include 40 pinned expected failures (2 runtime, 38 fetch) and intentional exclusions. The December 19 baseline executed 1,883 cases with 1,843 passed and 0 skipped. Expected failures are not passes. |
| Nuxt, SvelteKit, SolidStart, Astro deployment adapters | Unsupported | No adapters are present. |
| React Server Components | Unsupported | No implementation or fixture is present. |
| Full Node.js, full browser DOM, full ECMA-402/CLDR parity | Unsupported | The runtime implements selected server-side surfaces only. |
| Untrusted JavaScript execution | Unsupported | Goja is not an adversarial-code sandbox. |

## Evidence provenance

- The 2026-12-19 independent verification pass at `235e7617` recorded
  `scripts/check.sh`, bounded fuzzing, pinned WPT and differential suites
  (1,883 executed, 1,843 passed, 40 pinned expected failures, 0 skipped),
  Chromium E2E, both consumer builds and targeted suites, Vite 5-8, packaging
  checks, and dependency scans on macOS arm64. It predates #283 and does not
  cover live container/staging smoke, the full `place-app` Playwright suite, or
  hosted Linux/Windows/macOS CI. See
  [release verification](../maintenance/release-verification.md) and the
  [security traceability evidence record](security-traceability.md#evidence-run-record).
- The 2026-12-16 PR #259 report records earlier Vite 8.4.3 and PR #258
  deployment/fuzz checks. Those are historical results from the PRs, not a
  rerun on the current candidate.
- Earlier 2026-12-15 records preserve the original WPT expansion, dependency
  remediation, cross-compilation, and race/fuzz baselines.
- The merged candidate `f5f0e9ef` includes #282, #283 and #285 through #292.
  Tests recorded on 2026-12-19 are pre-#283 historical evidence. Core
  `CacheStore` tests and the initial Redis adapter suite arrived with #283;
  #288 adds regressions for generation loss, script replay and conditional
  corrupt-record repair, and its PR records passing real Redis, race and
  CGO-free checks. #285 wires the required Redis check into CI and the local
  candidate command. This report adds no new test run; final candidate
  verification is still pending in #140, including `PBSSR_REQUIRE_REDIS=1`
  tests and real Redis evidence on the exact final commit.

The pinned WPT inventory, expected failures, exclusions, and differential
scope are maintained in
[`runtime/testdata/wpt/README.md`](../../runtime/testdata/wpt/README.md).
Maintainers accepted the 40 pinned expected failures, intentional exclusions
and documented Node subset as the v0.1.0 compatibility scope on 2026-12-20.
