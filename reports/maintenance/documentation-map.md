# Documentation migration map

This map records where the former PBSSR maintainer and mixed-audience files
went. Historical paths in this table identify provenance only. The former
files were removed; they are not forwarding stubs.

| Former source | Former sections | Destination |
| --- | --- | --- |
| `ARCHITECTURE.md` | Prototype audit; extracted architecture; VM pool and state; lifetimes; request input and stream scope; module-scope state; VM lifecycle; bundle publication; async extensions and context; integration and framework contracts; performance/limitations | `reports/architecture/architecture.md`; framework cross-package details in `reports/architecture/framework-contracts.md`; consumer security contract in `guides/security.md`; consumer limits in `guides/compatibility.md` and `guides/runtime/limits-and-errors.md` |
| `COMPATIBILITY.md` | Integration choice and onboarding; supported toolchain versions; versioned compatibility report; capability matrix; repository fixture evidence; runtime limits; pooling and caching; publication caveat | Consumer-supported versions, integration statuses, and limits in `guides/compatibility.md`; caching and reuse rules in `guides/hosting/caching-and-isolation.md`; dated evidence and maintainer status in `reports/verification/compatibility.md`; onboarding workflows in `guides/getting-started.md` and `guides/hosting/` |
| `FRAMEWORK-CONTRACTS.md` | Framework and adapter contracts; ownership and behavior boundaries | `reports/architecture/framework-contracts.md`; consumer-facing APIs in `guides/frontend/` |
| `PERFORMANCE-BASELINE.md` | 2026-12-12 baseline; 2026-12-15 expanded baseline, budget and heap checks; consumer resource workloads; 2026-12-16 request-scoped factory measurements; pointer to detailed profile | `reports/performance/runtime-baseline.md`; 1,000-item profile remains separate in `reports/performance/profiling-1000-items.md` |
| `RELEASE-VERIFICATION.md` | Web compatibility; properties and race checks; resource behavior; CGO-free builds; dependency scans; platform and fuzz checks; remaining release gates | `reports/maintenance/release-verification.md`; current recurring procedure in `reports/maintenance/testing.md` |
| `docs/security-model.md` | Fresh VM meaning; current behavior; proposed contract; policy table; verification evidence; release criteria; static asset containment; residual risks | Consumer security model in `guides/security.md`; implementation evidence and proposal provenance in `reports/verification/security-model.md`; matrix in `reports/verification/security-traceability.md` |
| `docs/security-traceability.md` | Status terms; Web API evidence; invariant matrix; evidence run record; blockers; wording audit; open questions | `reports/verification/security-traceability.md`; later PR evidence is reconciled in `reports/maintenance/history-reconciliation.md` |
| `docs/profiling-1000-items.md` | Workload; profile commands; indicators; 2026-12-15 baseline; cache follow-up; render alternatives; 2026-12-16 request-scoped factory; findings; candidate outcomes; limitations | `reports/performance/profiling-1000-items.md` |

### Former maintainer headings

The following heading names identify every former section, including nested
subsections where present. Each section was moved, split, or summarized in the
destination shown in the table above.

- `ARCHITECTURE.md`: `Audit of the original place-app implementation`,
  `Changes in the extracted pbssr`, `VM pool, state separation, and caching`,
  `Ownership and lifetime layers`, `Prepared request inputs and request-owned
  stream scope`, `Safe module-scope definitions and request-scoped objects`,
  `VM ownership and lifecycle`, `Publishing a runtime bundle`, `Async
  extensions`, `Optional async context`, `Closing a runtime`, `Parallel
  subrequests and incremental streaming`, `Web platform, Go-backed Intl, and
  crypto.subtle`, `PocketBase Goja integration`, `Optional goja_nodejs
  integration`, `Vite Environment API assessment`, `Remaining limitations of
  Goja SSR`, `Public integration contract`, `Artifact ABI compatibility`,
  `Consumer maintainability scorecard (#243) & Go API surface audit (#234)`,
  `Consumer LOC & retained app-specific logic`, and `Go API audit decisions &
  deferrals (#234)`. The architecture and framework-contract sections remain
  in `reports/architecture/`; security and public limits are also linked from
  consumer guides.
- `COMPATIBILITY.md`: `Choosing an integration`, `Supported toolchain
  versions`, `Versioned compatibility report`, `Compatibility matrix`, `What
  is exercised in this repository`, `Pick an onboarding path`, `Runtime
  contract and limits`, `Pooling, caching, and resource limits`, and `Before
  publishing separately`. Onboarding moved to `guides/getting-started.md` and
  `guides/hosting/`; normative limits moved to `guides/compatibility.md` (with
  field defaults owned by GoDoc); evidence remains in
  `reports/verification/compatibility.md`.
- `FRAMEWORK-CONTRACTS.md`: `Established conventions`, `Recommended PBSSR
  contracts`, `TanStack Router follow-up`, `Goja SSR experiment (2026-12-06)`,
  `Standalone TanStack Router example`, and `Official Query integration
  verification`. Maintainer contracts remain in `reports/architecture/`; the
  workflow moved to `guides/frontend/tanstack-router.md`.
- `PERFORMANCE-BASELINE.md`: `Expanded runtime baseline`, `Budget-boundary
  benchmarks`, `Retained heap after 4,096 renders`, `Consumer resource limits`,
  `Fixture and large-payload workloads`, `Sustained concurrent renders`,
  `Limit-boundary checks`, `Default disposition and limiter decision`,
  `Request-scoped application factories (2026-12-16)`, and `1000-item page
  profile`. Distinct measurements remain in the runtime baseline and detailed
  profile files.
- `RELEASE-VERIFICATION.md`: `Web compatibility expansion`, `Compatibility
  and properties`, `Resource behavior`, `CGO-free builds and embedded smoke
  test`, `Dependency scans`, `Platform and fuzz checks`, `Remaining release
  gates`, `Go module ZIP preflight`, and `External verification`. Dated checks
  and gates remain in `reports/maintenance/release-verification.md`.
- `docs/security-model.md`: `What a fresh VM separates`, `What PBSSR does
  today`, `Proposed contract`, `Trust boundaries and responsibilities`, `How
  PBSSR decides what a request can do`, `Predictable restrictions`, `Current
  VM, cache and permission decisions`, `RenderPolicy decision table`, `What
  still needs verification`, the VM ownership/privacy/cache/Fetch/resource/
  response/build/browser/native/email subsections, `Verification evidence`,
  `Before release`, `Disk static asset containment`, and `Residual risks`.
  The consumer threat boundary and responsibilities moved to `guides/security.md`;
  current implementation, unresolved proposals, and historical evidence are in
  the verification report and traceability matrix.
- `docs/security-traceability.md`: `Status terms`, `Scoped Web API
  compatibility evidence`, `Mandatory invariant matrix`, `Evidence run
  record`, `Release blockers`, `Documentation wording audit`, and `Open
  maintainer questions`. The evidence matrix and dated run record remain in
  `reports/verification/security-traceability.md`; policy status is reconciled
  in `reports/maintenance/history-reconciliation.md`.
- `docs/profiling-1000-items.md`: `Workload and files`, `Running the profile`,
  `Indicators to watch`, `Measured baseline (2026-12-15)`, `Phase report`,
  `Benchmarks`, `Profile hotspots`, `Cached public Site hosting`, `Lifecycle
  tests`, `Site cached-path measurements`, `Lock-contention decision`, `Render
  alternatives`, `Render-variant report`, `Render-variant benchmarks`,
  `Request-scoped application factory (2026-12-16)`, `Bottleneck findings`,
  `Candidate improvements and follow-up outcomes`, and `Limitations`. The full
  dated workload and its distinct follow-ups remain in
  `reports/performance/profiling-1000-items.md`.

## Consumer documentation migration

The source headings and destinations below record where every consumer guide
topic moved. Guides are organized by reader journey and topic under `guides/`.

### Root documentation

- `DOCS.md` was removed:
  - `How pbssr works`, `Request-scoped inputs, ownership layers, and stream
    lifetime`, renderer configuration, effective configuration, capability
    probes, decision observer, startup validation, bundle sources, and bundle
    limits moved to `guides/runtime/lifecycle-and-bundles.md`.
  - Uniform validation rules, SSR HTTP I/O limits, host deadlines/memory,
    executing renders, sentinels/stats, and HTTP error/fallback behavior moved
    to `guides/runtime/limits-and-errors.md` (with exported field defaults
    authoritatively documented in GoDoc).
  - `Request privacy and RenderPolicy` and `Caching and singleflight` moved to
    `guides/hosting/caching-and-isolation.md`.
  - JavaScript calls from Go and JavaScript errors moved to
    `guides/runtime/direct-calls.md`.
  - `Hosting sites with net/http`, `Page fallback`, and `Set response headers`
    moved to `guides/hosting/net-http.md`.
  - PocketBase integration, managed hosting, page routes, multiple frontends,
    and low-level PocketBase adapters moved to `guides/hosting/pocketbase.md`.
  - Fetch routing, outbound transport, canonical origins, and Fetch budgets
    moved to `guides/hosting/fetch-and-origins.md`; Fetch test helpers moved
    to `guides/testing/go-tests.md`.
  - Web APIs, execution-scoped timers, optional `pbssr/nodejs`, and optional
    `AsyncLocalStorage` moved to `guides/runtime/web-apis.md`.
  - Email sources, typed templates/delivery, and bundle upgrades moved to
    `guides/runtime/email.md`.
  - Testing runtimes and extensions (`runtimetest`) moved to
    `guides/runtime/extensions.md`; SSR/Fetch/email Go test helpers moved to
    `guides/testing/go-tests.md`.
  - Vite plugin, library target, dev/runtime differences, and `reactAdapter`
    moved to `guides/frontend/vite.md`.
  - `pbssr/server`, `pbssr/react-server`, `pbssr/client`, `pbssr/react`,
    selective SSR/PWA, and deterministic hydration moved to
    `guides/frontend/rendering-and-hydration.md`.
  - TanStack Router SSR moved to `guides/frontend/tanstack-router.md`;
    `Checking bundles and deploying` moved to `guides/deployment.md`.
- `WEB.md`: `Server document`, `Framework-owned head tags`, `React hydration`,
  `Other frameworks`, and `Existing framework handlers` moved to
  `guides/frontend/rendering-and-hydration.md`.
- `TANSTACK.md`: `Return the router's response`, `Keep Vite assets in the
  document`, `Use TanStack's Query integration`, `Mount empty shells
  separately`, `Keep authentication and access rules in the application`, and
  `Verify the complete path` moved to `guides/frontend/tanstack-router.md`.

### Former `docs/` consumer pages

- `getting-started.md`: standalone `net/http` walkthrough moved to
  `guides/getting-started.md`; mounting into an existing Go app moved to
  `guides/hosting/net-http.md`; PocketBase moved to
  `guides/hosting/pocketbase.md`; runtime-only JavaScript moved to
  `guides/runtime/direct-calls.md`; email moved to `guides/runtime/email.md`.
- `routing.md`: shared routes/loaders, server rendering, hydration/navigation,
  Fetch grants, build/verification, and adding routes moved to
  `guides/frontend/routing.md`.
- `deployment.md`: bundle checks, embedding, Docker, ARM/cross-compilation,
  multiple mounts, target layout/ABI, rollout/rollback/cache independence,
  generation pruning, production checklist, and limitations moved to
  `guides/deployment.md`.
- `email.md`: runtime/build boundary, pinned examples, stdlib MIME, `go-mail`,
  PocketBase, Resend, and offline verification moved to
  `guides/runtime/email.md`.
- `extensions.md`: module composition, Goja ownership, lifecycle and failures,
  timers, async admission/cancellation, native privileges, CommonJS registry,
  import bridge/types/dev shim, and VM tests moved to
  `guides/runtime/extensions.md`.
- `security.md` and consumer sections of `security-model.md`: unified into
  `guides/security.md`.
- `testing.md`: boundary selection, `httptest`, `pbssrtest`, `fetchtest`, and
  `emailtest` moved to `guides/testing/go-tests.md`; Vitest, `pbssr-check`,
  and browser verification moved to `guides/testing/frontend-and-cli.md`.
  Timer internals, security review, maintainer tests, and release gates moved
  to `reports/maintenance/testing.md`.

The root `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, and `AGENTS.md` have
their own contributor and repository entry paths; they are not consumer guide
pages.

### Guide renames

- `guides/alternatives.md` was renamed to `guides/comparison.md` (2026-12-21) to reflect its architectural PBSSR-vs-existing-approaches framing.
