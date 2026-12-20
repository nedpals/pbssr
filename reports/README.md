# Maintainer reports

These reports record repository design, verification results, performance
measurements, and maintenance procedures. They are for maintainers and
contributors changing PBSSR itself. Application developers and extension authors
should start with the [consumer guides](../guides/).

Issue numbers, pull-request numbers, and consumer-application paths in these
reports are historical provenance from an earlier private development
repository. They are not publicly accessible from this repository, and consumer
checks do not run in the PBSSR checkout.

Reports describe the state and evidence at the date or revision named in each
file. Read status labels carefully: **current** describes implementation
behavior at the stated revision; **proposed** is a design that has not been
approved or implemented; **superseded** records a decision replaced later;
**unverified** means no local verification is recorded for that claim or
revision. A merged pull request's reported checks are historical PR evidence,
not checks rerun against this checkout.

## Architecture and research

- [Architecture](architecture/architecture.md) records runtime ownership,
  lifecycle, publication, and extension design.
- [Framework contracts](architecture/framework-contracts.md) records
  cross-package contracts and maintainer reasoning.

## Verification and performance

- [Compatibility evidence](verification/compatibility.md) records fixture
  versions, status classifications, and current repository evidence.
- [Security model contract](verification/security-model.md) records the
  normative v0.1.0 security invariants, defaults, host decisions and release
  policy.
- [Security traceability](verification/security-traceability.md) maps security
  invariants to test evidence and remaining candidate or publication gates.
- [Runtime performance baseline](performance/runtime-baseline.md) and
  [1,000-item profile](performance/profiling-1000-items.md) preserve separate
  workloads, dates, and measurement methods.
- [Compiled SSR and Go runtime tuning](performance/compiled-ssr-and-tuning.md)
  records the 2026-12-18 Goja rebaseline, compiled framework and
  escaping-heavy payload benchmarks, and PGO/GOGC/GOMEMLIMIT measurements.
- [Controlled Unicode escaping profile](performance/unicode-escaping.md)
  records the 2026-12-20 ASCII/Unicode and clean/escape grid, stage and
  profile evidence, and the test-only native escaping prototype evaluation.
- [Node.js SSR sidecar vs PBSSR](performance/node-vs-goja.md) records the
  reproducible benchmark harness, local measurements, and trade-offs for
  PBSSR against a Node.js HTTP SSR sidecar.
- [Matched Goja and Node SSR baseline](performance/matched-ssr-baseline.md)
  records the unchanged #278 baseline across shared-bundle renderers, page
  sizes, engine, HTTP, streaming, and cache workloads.
- [Matched Goja and Node SSR rerun](performance/matched-ssr-rerun.md) compares
  the post-#288/#289/#290 measurements against that baseline and records the
  native Go template, streaming-chunk, cold-VM, and cache allocation evidence.
- [Shared bootstrap mode benchmarks](performance/bootstrap-modes.md) records
  matched legacy, escape-only, raw-reuse-only, and combined timing, allocation,
  and output-correctness results across seven SSR renderers.

## Maintenance

- [Dependency alert review](maintenance/dependency-alerts.md) records the
  Babel update and the remaining imaging advisory.
- [Documentation migration map](maintenance/documentation-map.md) accounts for
  the old files and sections.
- [Release maintenance](maintenance/releasing.md) records the version and
  maintenance policy, verification steps and publication gates.
- [History reconciliation](maintenance/history-reconciliation.md) records
  issue and PR decisions, implementation status, and evidence provenance.
- [Release verification](maintenance/release-verification.md) retains dated
  release checks and open gates.
- [Testing and checks](maintenance/testing.md) documents maintainer procedures.
