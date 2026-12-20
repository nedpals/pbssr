# Issue and PR history reconciliation

> **Historical provenance:** Issue and pull-request numbers in this report refer
> to an earlier private development repository and are not publicly accessible
> from this repository.

This record compares design issues and merged PR descriptions with the local
implementation at base commit `235e7617` (including merged PRs #262 and #266 through #273).
GitHub issue and PR descriptions are maintainer statements of intent and
reported evidence. They do not prove that later checks ran in this checkout.
Local source and tests at the base commit determine the current implementation
status recorded here.

Status terms: **current** is present in the local base implementation;
**proposed** is a design or requirement without implementation evidence;
**superseded** was replaced by a later API or decision; **unverified** is
reported by a later PR or requires an environment check not run here.

## Post-base update (2026-12-20)

The rows below preserve the state reconciled at base `235e7617`. After that
base, #282 and #283 added the pluggable `CacheStore` seam and independent
`pbssr/cache/redis` module. #285 wired the required Redis and CGO-free checks
into CI and the local candidate command; #286 recorded the approved security,
maintenance and compatibility contracts (#247 closed); #287 added GC/PGO
tuning evidence; #288 fixed Redis generation resurrection and conditional
corrupt-record recovery (#284 closed); and #289 through #292 recorded the
controlled Unicode experiment, shared bootstrap helpers, matched Goja/Node
baseline and rerun, and four-mode bootstrap results (#275, #276, #278 and #279
closed). Maintainers approved the security model (#148) and the coordinated
version and maintenance policy (#247); see the
[security model contract](../verification/security-model.md),
[SECURITY.md](../../SECURITY.md) and [release maintenance](releasing.md).
The #141 claims audit is still in progress. Final candidate evidence in #140 is
still pending, including the integrated rerun and equivalent CI or local
platform evidence while hosted Actions remains unavailable. The #288 Redis
adapter checks passed on the PR branch; the final candidate Redis check is still
pending in #140.

## Relevant issue decisions

| Issue | Recorded status and reconciliation |
| --- | --- |
| #141 | Open release-documentation tracker. Its 2026-12-16 body says the compatibility report and documentation work exist, while supported version approval and release policy remain unfinished. The consumer compatibility guide describes tested scope and explicitly makes no publication, backport, or stability promise. |
| #148 | Open security-model/release tracker. The model and traceability evidence exist, but maintainers still need to review the normative contract and confirm reporting/version support. No audit or certification claim is made. |
| #234 | Addressed by merged PR #255, which reports an exported API audit, canonical email configuration, GoDoc, and examples. These are PR-reported checks; local verification is limited to commands listed in this turn's verification notes. |
| #241 | Addressed by merged PR #256 with optional React adapter and entry overrides. PR-reported JS/Goja checks are historical. |
| #242 | Its status is unresolved/reopened in the fetched issue record, although merged PR #252 says it closes the request-snapshot and benchmark scope. Treat those implemented changes as current where present in base; do not treat the issue as closed or its PR checks as rerun here. |
| #246 | Open/reopened ABI and deployment follow-up. Merged PR #254 reports versioned per-target manifests and generation publication, but the issue's broader skew, rollout, and retention acceptance remains open. |
| #247 | Open release-policy proposal. Pre-1.0 breaking-change and deprecation policy, supported-version policy, and release decision rule remain unresolved. Do not infer a stability guarantee from the compatibility matrix. |
| #257 | Open proposal for pluggable/shared storage and optional Redis. **Proposed only:** current `ResponseCache` is in-process and local to a renderer/Site. Do not imply cross-replica invalidation, Redis storage, or distributed singleflight. |

## Merged PR provenance

| PR | Historical change and status at base `235e7617` |
| --- | --- |
| #228 | Merged routing guide and application-owned routing example. It reported local checks in its PR description. |
| #252 | Merged request-context snapshots, stream scope/ALS cleanup, cache predictability coverage, and request-scoped benchmarks. Its checks are reported by the PR, not rerun for this documentation work. |
| #253 | Merged Shutdown, canonical `DispatchAsync`, context-aware observers, limit validation, email warmup removal, capability declarations, and global conflict handling. API details in the source comments are authoritative. |
| #254 | Merged Vite target build orchestration, target manifests, generation publication, and import boundary checks. The issue's remaining deployment/ABI decisions are not all closed. |
| #255 | Merged Go API audit and GoDoc examples. It reports passing package and consumer checks; this report does not claim those checks ran against a later revision. |
| #256 | Merged optional React adapter and independent server/client entry overrides (`4fdce2d1`). |
| #258 | Merged upstream (`cc69132d`). Added `FuzzNativeArgConversion`, renamed `FuzzLoadSSRManifestPaths`, made `scripts/fuzz.sh` fail on zero matched targets, and added local Go B4 deployment tests (`deployment_verification_test.go`). PR-reported checks are recorded separately from post-rebase reruns on this branch. |
| #259 | Merged upstream (`0a50a804`). Gated `pbssr/js/vite.ts` publication on `writeBundle()` for Vite 8 Rolldown error propagation and recorded a 2026-12-16 local release verification pass (preserved as PR-reported evidence in [release-verification.md](release-verification.md) and [security-traceability.md](../verification/security-traceability.md)). The standalone Go module ZIP fix (#260) and link-validator work (#261) landed in #262. |
| #262 | Merged upstream (`db436724`). Overhauled consumer guides, maintainer reports, and GoDoc; landed standalone Go module ZIP verification (#260) and Markdown link validation (#261, later removed by maintainer preference). |
| #266 | Merged upstream (`f08206fa`). Composed sealed `Execution` resources, replaced `RenderPolicy` with explicit `ResponseCache` `Allow` and HTTP `Execution`/`Auto`, defaulted unset `Cache-Control`, and migrated `place-app` and `webdavao-site` to the revised security defaults. Verified locally in the 2026-12-19 pass. |
| #267 | Merged upstream (`570f0ca7`). Added reproducible Node.js vs Goja SSR benchmark harness and report. |
| #268 | Merged upstream (`cad14dc6`). Converted `examples/react-vite` to a single-binary starter and added the `examples/pocketbase-react` single-binary starter and guides. Verified locally (build, `-race`, `CGO_ENABLED=0`, `govulncheck`, and `react-vite` Chromium E2E) in the 2026-12-19 pass. |
| #269 | Merged upstream (`8b146619`). Sharpened SSR-first positioning, added Vite dev parity and unified Goja diagnostics, and normalized `pb-ssr` identifiers/prefixes to `pbssr`. |
| #270 | Merged upstream (`6ab6a388`). Prepared fixtures and docs for standalone extraction. |
| #271 | Merged upstream (`9ac26709`). Upgraded Goja to `33019b5bd0fd` (upstream PR #925 Tinyobject and compact shape optimizations) across all Go modules, added JS `escapeHtml` / `escapeRawBootstrapJson` fast paths, and added 16 KiB streamed response chunk coalescing. Verified locally (including `govulncheck` across all 13 Go modules) in the 2026-12-19 pass. |
| #273 | Merged upstream (`235e7617`, including #272). Added compiled SSR, precompiled Preact, escaping-heavy, and PGO/GC tuning benchmarks and report. |

## Cache and version policy

The local cache is a bounded in-process LRU/TTL cache with local request
coalescing and stale-while-revalidate behavior. Each Site owns its cache.
Public-response eligibility and invalidation rules do not imply storage shared
between processes. The Redis proposal in #257 has no current implementation
evidence in the base commit.

The issue history has several design proposals and pre-release API migrations.
Use the current package GoDoc, code, and tests for signatures and behavior.
Keep historical API names only when explaining provenance. Do not describe a
deprecation window, backport policy, or stable contract that issue #247 has not
approved.
