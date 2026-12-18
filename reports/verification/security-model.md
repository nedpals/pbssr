# Security model implementation record

This record covers #263 through #265 at `2578eec8` (2026-12-18). The
[security guide](../../guides/security.md) covers application setup. The
[traceability matrix](security-traceability.md) separates local test results
from earlier release evidence. These checks cover specific configurations.
PBSSR has no security audit or certification.

## Enforced invariants

- A fresh execution gets a new JavaScript heap. Compiled code, Go memory,
  native resources and host services can span executions.
- A renderer rejects simultaneous `Execution` and `Runtime.Execution` settings
  and nested `AutoConfig` branches. Two pooled branches keep separate idle
  VMs and share the compiled program and `MaxConcurrent` budget.
- PBSSR snapshots mutable HTTP inputs and encodes bounded JSON context before
  lookup. Invalid context fails before rendering. Misses and background
  refreshes use the prepared snapshot.
- Shared caching requires a buffered GET or HEAD. Credentials, PocketBase
  authentication, request `no-cache` or `no-store`, restrictive host headers,
  forwarded headers, handler overrides and application context without a
  partition bypass lookup. `Allow`, `KeyFunc` and `ServeCachedPage` cannot
  waive these checks.
- Storage requires status 200, 301 or 308 and an eligible response.
  `Set-Cookie`, `Pragma`, `private`, `no-store`, `max-age=0` and unsupported
  `Vary` prevent sharing. Only approved responses reach coalesced waiters.
  A sharing rejection returns `BYPASS` and an observer reason. Invalid
  requests and render failures have separate error paths.
- PBSSR-generated HTTP errors use `private, no-store`. `ServeShell` sets
  `no-store`. The default outbound transport checks resolved addresses at
  dial time. Fetch checks redirect targets against the configured policy.

## Conservative defaults

HTTP, direct runtime calls and email use fresh VMs. In-process and outbound
Fetch require grants. Email starts without Fetch bindings.

Shared caching requires explicit composition. A standalone `NewResponseCache`
accepts eligible calls when `Allow` is nil. A production Site with a cache and
nil `Allow` bypasses it on catch-all routes and `ServePage`. Development Sites
skip cache creation. Streaming bypasses sharing.

If neither host nor JavaScript sets `Cache-Control`, PBSSR applies
`private, no-store` to the outgoing copy after storage checks. A single
explicit policy passes through unchanged. Conflicting writer and frontend
policies follow the [header merge rules](../../guides/hosting/net-http.md#response-header-ownership).

## Host trust decisions

Run trusted bundles and extensions only. Explicit `Pooled()` or `PoolConfig`
allows reuse even with credentials. Cleanup can remove new enumerable globals.
Closures and mutations to existing objects can persist. Audit dependencies and
native modules before enabling reuse. `AsyncLocalStorage` propagates context
within an execution and cannot reset the heap.

With `Auto()`, credentials, PocketBase `re.Auth` and methods other than GET
and HEAD select `Private` (fresh by default). Anonymous GET and HEAD select
`Public` (pooled by default). `Classify` replaces the entire test. Either
branch can pool. Branch selection grants no permission to cache.

Authorize access before cache lookup. Keep sensitive links outside route
allowlists. For database-driven access, check publication before calling
`ServeCachedPage`. Partition every public context variant. Review explicit
HTTP freshness rules independently because a bypass can still send a public
header downstream.

## Residual risks

The host owns authentication, authorization, CSRF, tenant access, outbound
egress and cross-renderer admission. A late restriction cannot recall bytes
already sent. Process-local caches need invalidation after data changes.

Configured limits bound specific work and I/O. Operators must set HTTP
deadlines and process memory and CPU limits. Native workers must cooperate
with cancellation. Custom transports own connection checks. Host callbacks,
filesystem implementations and module loaders run with host privileges.

Operators control build provenance and asset writes. Applications own HTML
sanitization, URL checks, CSP, browser security, email recipients and delivery.

## Release decisions

The implementation record leaves disclosure, triage, supported versions and
release sign-off to maintainers. See the [release blockers](security-traceability.md#release-blockers)
for #148 and #140. Cross-replica storage remains a proposal in #257.
