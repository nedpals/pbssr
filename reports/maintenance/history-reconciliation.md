# Issue and PR history reconciliation

This record compares design issues and merged PR descriptions with the local
implementation at base commit `0a50a804` (including merged PRs #258 and #259).
GitHub issue and PR descriptions are maintainer statements of intent and
reported evidence. They do not prove that later checks ran in this checkout.
Local source and tests at the base commit determine the current implementation
status recorded here.

Status terms: **current** is present in the local base implementation;
**proposed** is a design or requirement without implementation evidence;
**superseded** was replaced by a later API or decision; **unverified** is
reported by a later PR or requires an environment check not run here.

## Relevant issue decisions

| Issue | Recorded status and reconciliation |
| --- | --- |
| [#141](https://github.com/nedpals/playground/issues/141) | Open release-documentation tracker. Its 2026-12-16 body says the compatibility report and documentation work exist, while supported version approval and release policy remain unfinished. The consumer compatibility guide describes tested scope and explicitly makes no publication, backport, or stability promise. |
| [#148](https://github.com/nedpals/playground/issues/148) | Open security-model/release tracker. The model and traceability evidence exist, but maintainers still need to review the normative contract and confirm reporting/version support. No audit or certification claim is made. |
| [#234](https://github.com/nedpals/playground/issues/234) | Addressed by merged [PR #255](https://github.com/nedpals/playground/pull/255), which reports an exported API audit, canonical email configuration, GoDoc, and examples. These are PR-reported checks; local verification is limited to commands listed in this turn's verification notes. |
| [#241](https://github.com/nedpals/playground/issues/241) | Addressed by merged [PR #256](https://github.com/nedpals/playground/pull/256) with optional React adapter and entry overrides. PR-reported JS/Goja checks are historical. |
| [#242](https://github.com/nedpals/playground/issues/242) | Its status is unresolved/reopened in the fetched issue record, although merged [PR #252](https://github.com/nedpals/playground/pull/252) says it closes the request-snapshot and benchmark scope. Treat those implemented changes as current where present in base; do not treat the issue as closed or its PR checks as rerun here. |
| [#246](https://github.com/nedpals/playground/issues/246) | Open/reopened ABI and deployment follow-up. Merged [PR #254](https://github.com/nedpals/playground/pull/254) reports versioned per-target manifests and generation publication, but the issue's broader skew, rollout, and retention acceptance remains open. |
| [#247](https://github.com/nedpals/playground/issues/247) | Open release-policy proposal. Pre-1.0 breaking-change and deprecation policy, supported-version policy, and release decision rule remain unresolved. Do not infer a stability guarantee from the compatibility matrix. |
| [#257](https://github.com/nedpals/playground/issues/257) | Open proposal for pluggable/shared storage and optional Redis. **Proposed only:** current `ResponseCache` is in-process and local to a renderer/Site. Do not imply cross-replica invalidation, Redis storage, or distributed singleflight. |

## Merged PR provenance

| PR | Historical change and status at base `0a50a804` |
| --- | --- |
| [#228](https://github.com/nedpals/playground/pull/228) | Merged routing guide and application-owned routing example. It reported local checks in its PR description. |
| [#252](https://github.com/nedpals/playground/pull/252) | Merged request-context snapshots, stream scope/ALS cleanup, cache predictability coverage, and request-scoped benchmarks. Its checks are reported by the PR, not rerun for this documentation work. |
| [#253](https://github.com/nedpals/playground/pull/253) | Merged Shutdown, canonical `DispatchAsync`, context-aware observers, limit validation, email warmup removal, capability declarations, and global conflict handling. API details in the source comments are authoritative. |
| [#254](https://github.com/nedpals/playground/pull/254) | Merged Vite target build orchestration, target manifests, generation publication, and import boundary checks. The issue's remaining deployment/ABI decisions are not all closed. |
| [#255](https://github.com/nedpals/playground/pull/255) | Merged Go API audit and GoDoc examples. It reports passing package and consumer checks; this report does not claim those checks ran against a later revision. |
| [#256](https://github.com/nedpals/playground/pull/256) | Merged optional React adapter and independent server/client entry overrides (`4fdce2d1`). |
| [#258](https://github.com/nedpals/playground/pull/258) | Merged upstream (`cc69132d`). Added `FuzzNativeArgConversion`, renamed `FuzzLoadSSRManifestPaths`, made `scripts/fuzz.sh` fail on zero matched targets, and added local Go B4 deployment tests (`deployment_verification_test.go`). PR-reported checks are recorded separately from post-rebase reruns on this branch. |
| [#259](https://github.com/nedpals/playground/pull/259) | Merged upstream (`0a50a804`). Gated `pbssr/js/vite.ts` publication on `writeBundle()` for Vite 8 Rolldown error propagation and recorded a 2026-12-16 local release verification pass (preserved as PR-reported evidence in [release-verification.md](release-verification.md) and [security-traceability.md](../verification/security-traceability.md)). The standalone Go module ZIP fix ([#260](https://github.com/nedpals/playground/issues/260)) is a separate change on this branch. A temporary link validator (tracked in [#261](https://github.com/nedpals/playground/issues/261)) verified the migrated Markdown links and anchors before being removed by maintainer preference so routine documentation edits are not gated on a custom script. |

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
