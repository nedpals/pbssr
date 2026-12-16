# Security model implementation record

This report distinguishes the implementation at base `4fdce2d1` from proposed
security language in issue #148 and verification evidence recorded on earlier
revisions. The consumer-facing rules are in the
[security guide](../../guides/security.md). Tests listed
here prove only their exercised paths and configurations. No security audit or
certification has been performed.

## Current implementation at base `4fdce2d1`

- HTTP policy uses `RenderPolicy`. Its zero value is private, fresh, and
  cache-denied. Public visibility is a host assertion. Public pooling requires
  explicit `IsolationAllowPooled`; private and automatic requests use fresh
  VMs. Cache eligibility and VM reuse are independent.
- Privacy classification precedes template injection, cache lookup, and VM
  selection. Credentials, unclassified context, mutating methods, restrictive
  host cache rules, and invalid policy values fail closed. Public application
  context requires `ContextIsPublic`; context variants require
  `CachePartition` when they are cacheable.
- Prepared HTTP inputs clone headers and snapshot bounded JSON context once.
  Invalid or unrepresentable values fail before cache lookup or VM acquisition.
  The same immutable input snapshot is used for cache keys, rendering, and
  permitted stale refresh.
- A pooled VM retains module closures and mutations to existing objects.
  Cleanup removes new enumerable globals and execution-scoped timers/tasks;
  it does not reset the JS heap. Fresh VMs isolate JavaScript heap state for a
  call, not Go memory, native resources, or host services.
- Fetch permissions require explicit grants. The built-in outbound transport
  checks redirect targets and resolved addresses. Custom transports and
  native modules are trusted host code and own their additional capabilities.
- Resource limits bound configured I/O and work, not total heap or CPU. Native
  Go workers and host handlers must cooperate with cancellation.
- Response sharing is limited by privacy and response checks. The cache is
  local to a renderer/Site. Issue #257's Redis/shared-storage design is
  proposed; it is not implemented at this base.

The canonical public contracts are maintained in Go source comments and the
[consumer guides](../../guides/).

## Proposal status from issue #148

Issue #148 is open. Its proposed normative contract calls for trusted bundles,
explicit host capabilities, privacy before reuse or sharing, bounded work, and
clear operator responsibilities. The current consumer guide documents these
implemented limits. Maintainers have not approved a complete disclosure,
version-support, or release policy. Do not present the issue's proposed text as
an additional guarantee.

| Proposed or unresolved decision | Status at base |
| --- | --- |
| Treat Goja as an untrusted-code sandbox or tenant boundary | Rejected as a claim; Goja runs trusted code in-process. |
| Fresh VM as complete process isolation | Rejected as a claim; only JS heap state is fresh. |
| Pooling as safe for arbitrary request data | Rejected; pooling is explicit and suitable only for reviewed public bundles with request-scoped state. |
| AsyncLocalStorage as heap isolation or reset mechanism | Rejected; it propagates context during an execution. |
| Private disclosure route, triage expectations, and supported-version policy | Unresolved in #148 and #141. |
| Redis-backed cross-replica response cache | Proposed in #257; local in-memory ResponseCache remains current. |

## Verification provenance

The security traceability matrix records the detailed invariant-to-test mapping
and the dated run record: [security traceability](security-traceability.md).
That run used base revision `95884213` on 2026-12-15, before base `4fdce2d1`.
Its commands are historical evidence, not a record of tests run on the current
checkout.

Merged PR #258 is newer than base `4fdce2d1`. It reports additional fuzz and
deployment tests, but **those checks are unverified in this checkout**. The
[history reconciliation](../maintenance/history-reconciliation.md) records
which PRs are newer than base and separates PR-reported results from local
verification.

## Residual risks

The host owns authentication, authorization, tenant access, CSRF, outbound
egress policy, HTTP deadlines, process/container limits, and admission shared
across renderers. PBSSR cannot identify every private URL, loader result,
invitation value, or tenant identifier. A privacy restriction discovered after
execution cannot undo a prior lookup or recall bytes already sent.

Custom transports, registries, filesystem implementations, module loaders,
Goja hooks, and callbacks execute with host privileges. Operators control build
provenance and writes to the asset tree. Applications own raw HTML sanitation,
URL checks, CSP, browser security, and email recipients and delivery.

Issue #148 and the
[security traceability matrix](security-traceability.md#release-blockers)
remain the records for open release questions. The later PR #258 deployment
checks must be reviewed and run against a checkout containing that change
before their results become local evidence.
