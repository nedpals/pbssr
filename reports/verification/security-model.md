# Security model contract

> **Historical provenance:** Issue and pull-request numbers in this report refer
> to an earlier private development repository. They are not publicly accessible
> from this repository.

This is the approved security model for the PBSSR v0.1.0 candidate. It records the maintainer decisions of 2026-12-20 against the candidate at `bb9ba6b6`. The [security guide](../../guides/security.md) covers application setup, and the [traceability matrix](security-traceability.md) maps invariants to tests and open release gates. The 2026-12-19 run at `235e7617` predates #282, #283 and #285 through #292. #288 adds the Redis generation and corrupt-record fixes and their adapter tests; final verification on the exact candidate commit is still pending in #140 and will be recorded in [release-verification.md](../maintenance/release-verification.md).

Changes to these guarantees require maintainer review, linked tests and updated documentation. Undocumented bypasses or missing evidence block candidate acceptance. These checks cover specific configurations. PBSSR has no security audit or certification.

## Scope and status

The current phase ends at a verified v0.1.0 candidate in this repository. Public publication, clean external installation and deployment checks still need separate maintainer approval. `pbssr/cache/redis` implements the active-primary generation and recovery behavior described below (#288); it does not promise anything beyond that scope, and final candidate verification is still pending in #140.

## Enforced invariants

- Fresh execution gets a new JavaScript heap and disposes the VM after the run, running `OnDispose` hooks. A pooled VM may run `OnReset` hooks and stay idle between runs, with `OnDispose` delayed until recycle, eviction, reload or shutdown. VM and native lifecycle differ, and retained closures and host or native resources can persist across pooled runs. Fresh and pooled execution enforce equivalent request, result, cancellation and capability contracts.
- A renderer rejects simultaneous `Execution` and `Runtime.Execution` settings and nested `AutoConfig` branches. Two pooled branches keep separate idle VMs and share the compiled program and `MaxConcurrent` budget.
- PBSSR snapshots mutable HTTP inputs and encodes bounded JSON context before lookup. Invalid context fails before rendering. Misses and background refreshes use the prepared snapshot.
- Shared caching requires a buffered GET or HEAD. Credentials, PocketBase authentication, request `no-cache` or `no-store`, restrictive host headers, forwarded headers, handler overrides and application context without a partition bypass lookup. `ResponseCache` enforces these mandatory request and response sharing restrictions independently of VM selection. `Allow`, `KeyFunc` and `ServeCachedPage` cannot waive them. A classification result or explicit pooled execution grants no permission to share.
- Storage requires status 200, 301 or 308 and an eligible response. `Set-Cookie`, `Pragma`, `private`, `no-store`, `max-age=0` and unsupported `Vary` prevent sharing. Only approved responses reach coalesced waiters. A sharing rejection returns `BYPASS` and an observer reason. Invalid requests and render failures have separate error paths.
- PBSSR-generated HTTP errors use `private, no-store`. `ServeShell` sets `no-store`. The default outbound transport checks resolved addresses at dial time. Fetch checks redirect targets against the configured policy.
- Core `ResponseCache` keeps request privacy, eligibility, response validation and independent rendering on store failure for every `CacheStore` adapter. The `pbssr/cache/redis` adapter is an independent module with no Redis dependency in core `pbssr`. Its active-primary generation rotation, stale-token rejection after metadata loss and conditional corrupt-record repair are implemented in #288, with regression tests listed in the [traceability matrix](security-traceability.md#mandatory-invariant-matrix) (I9). Final candidate verification is still pending in #140. The invalidation guarantee covers the active primary only and does not extend to asynchronous replication, replica reads, failover or restore.

## Conservative defaults

HTTP, direct runtime calls and email use fresh VMs. In-process and outbound Fetch require grants. Email starts without Fetch bindings.

Shared caching requires explicit composition. A standalone `NewResponseCache` accepts eligible calls when `Allow` is nil. A production Site with a cache and nil `Allow` bypasses it on catch-all routes and `ServePage`. Development Sites skip cache creation. Streaming bypasses sharing.

If neither host nor JavaScript sets `Cache-Control`, PBSSR applies `private, no-store` to the outgoing copy after storage checks. A single explicit policy passes through unchanged. Conflicting writer and frontend policies follow the [header merge rules](../../guides/hosting/net-http.md#response-header-ownership).

## Host trust decisions

Run trusted bundles and extensions only. Explicit `Pooled()` or `PoolConfig` allows reuse even with credentials. Audited bundles must construct request-dependent application state per request in request-local objects. Keep request data out of module globals, closures and mutations to existing objects. Cleanup can remove new enumerable globals, but closures and mutations to existing objects can persist. Go memory, native resources and host services remain shared. Audit dependencies and native modules before enabling reuse. `AsyncLocalStorage` propagates context within an execution and cannot reset the heap.

With `Auto()`, credentials, PocketBase `re.Auth` and methods other than GET and HEAD select `Private` (fresh by default). Anonymous GET and HEAD select `Public` (pooled by default). `AutoConfig.Classify` replaces the entire built-in test, including credential checks; returning `true` selects `Public` and `false` selects `Private`. Each branch keeps its host-configured execution mode, and either branch can pool. Classification selects a VM only and grants no permission to cache.

The host owns authorization, data minimization, public partitioning and explicit downstream HTTP freshness decisions. Authorize access before cache lookup. Keep sensitive links outside route allowlists. For database-driven access, check publication before calling `ServeCachedPage`. Partition every public context variant, and keep personal data out of shared responses. Review explicit HTTP freshness rules independently because a bypass can still send a public header downstream.

For the optional Redis adapter, the host creates, configures (TLS, ACLs, timeouts, eviction policy) and closes the Redis client. The adapter GoDoc and [caching guide](../../guides/hosting/caching-and-isolation.md#shared-external-cache-cachestore-and-pbssrcacheredis) describe replay-safe generation identifiers, bounded metadata TTLs, conditional corrupt-entry repair, mixed-version rollout and recovery when stale content after failover, promotion or restore is unacceptable. A successful invalidation acknowledges the rotation on the active Redis primary only; asynchronous replication, replica reads, failover or promotion and backup restore can lose metadata or rotations. Final candidate Redis verification is still pending in #140.

## Residual risks

The host owns authentication, authorization, CSRF, tenant access, outbound egress and cross-renderer admission. A late restriction cannot recall bytes already sent. Process-local caches need invalidation after data changes. Cross-replica cache correctness depends on the adapter's active-primary generation and recovery contract (#288). Final candidate verification is still pending in #140.

Configured limits bound specific work and I/O. Operators must set HTTP deadlines and process memory and CPU limits. Native workers must cooperate with cancellation. Custom transports own connection checks. Host callbacks, filesystem implementations and module loaders run with host privileges.

Operators control build provenance and asset writes. Applications own HTML sanitization, URL checks, CSP, browser security, email recipients and delivery.

## Approved release decisions (2026-12-20)

- **Versioning and maintenance.** Core, `nodejs`, `pocketbase`, `cache/redis` and the npm package share coordinated versions. Pre-1.0 minor releases cover breaking interface changes and include migration notes. Patch releases stay compatible where possible. Security fixes target the latest minor series. Artifact schema and generation layout changes follow the versioned ABI contract. See [SECURITY.md](../../SECURITY.md) and [release maintenance](../maintenance/releasing.md).
- **Compatibility scope.** Maintainers accept the scoped Web/Node compatibility baseline for v0.1.0: 40 pinned WPT expected failures (2 in runtime, 38 in fetch) and the documented optional Node subset. Expected failures are divergences and are not counted as passes. Declared peer ranges, tested combinations and upstream support are recorded separately in [compatibility and limits](../../guides/compatibility.md) and the [compatibility evidence](compatibility.md).
- **Reporting and triage.** Report vulnerabilities through GitHub private vulnerability reporting in the standalone `pbssr` repository. Maintainers will acknowledge reports, triage them and coordinate disclosure according to impact without a promised response-time or disclosure SLA. [SECURITY.md](../../SECURITY.md) records the policy.
- **Candidate and publication.** This phase ends at a verified v0.1.0 candidate after final #140 verification on the exact commit, the Redis fix in #288 (#284), completed performance work #275/#276/#278/#279 (reports are listed in [maintainer reports](../README.md)), and review of #148/#247/#141. #278 records the matched baseline before optimization; #291 and #292 record the rerun and four-mode bootstrap results. #275 and #276 are evidence-driven research with no fixed numeric targets; a well-evidenced negative prototype satisfies #275. #277 and #144 remain deferred. Candidate evidence includes the full consumer suite, live container/staging/proxy checks, and equivalent CI/platform evidence. Missing hosted Actions evidence is recorded rather than waited on. Public publication (#142), clean external package installation and published distribution smoke checks still need separate maintainer approval.
- **Redis.** `pbssr/cache/redis` is an optional adapter. #288 gives generation identifiers fresh values on `Get` and rotates them on `Invalidate`, `InvalidatePrefix` and `Purge`, makes script retries safe, bounds metadata TTLs (`KeyGenerationTTL`), rejects stale tokens after metadata loss, and repairs corrupt entries conditionally. The regression tests cover cross-scope invalidation, metadata deletion and expiry, stale tokens, TTL bounds, wrong-type, malformed and oversized corrupt entries, concurrent repair that preserves a valid publication, script replay and policy-rejected bypass. Final verification with `PBSSR_REQUIRE_REDIS=1` on the integrated candidate is still pending in #140. Invalidation is acknowledged on the active Redis primary only. Asynchronous replication, replica reads, failover or promotion (including Sentinel and Redis Cluster) and backup restore can lose metadata or acknowledged rotations. The adapter GoDoc and [caching guide](../../guides/hosting/caching-and-isolation.md#shared-external-cache-cachestore-and-pbssrcacheredis) cover recovery when stale content is unacceptable and the mixed-version rollout procedure. Nothing beyond that active-primary scope is claimed.

See the [release gates](security-traceability.md#release-blockers) for current blockers and evidence status.
