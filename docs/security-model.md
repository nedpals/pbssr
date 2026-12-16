# PBSSR security model

Draft v0.1 for maintainer review in [#148](https://github.com/nedpals/playground/issues/148). The version applies to this contract only. See the [v0.1.0 stabilization plan](https://github.com/nedpals/playground/issues/121) and [SECURITY.md](../SECURITY.md) for release plans and reporting status. The [security traceability matrix](security-traceability.md) records test names, executed results, release blockers and open maintainer questions. [Residual risks](#residual-risks) explains the limits that remain.

PBSSR runs trusted application JavaScript inside your Go process. A page can handle private data even when the visitor isn't signed in. For example, an invitation URL can identify the recipient, and a loader can return personal data without a cookie. The host must flag routes that can return private data before PBSSR looks in the cache or picks a VM.

Start with the [developer security guide](security.md) when choosing permissions, privacy, or reuse for an application.

## What a fresh VM separates

A fresh VM gives one call its own JavaScript heap. A pooled VM can carry closures, cached values and changes to existing objects into the next call, even after cleanup. Both modes share Go memory (including state held by modules), native resources and application services. Neither isolates tenants or protects the host from hostile JavaScript. Run untrusted code and plugins in a separate, isolated environment.

Go code has to honor cancellation. PBSSR can't impose a hard heap or CPU limit on each VM or prevent a malicious program from exhausting the process. It also can't recognize every secret or handle application authentication, authorization, CSRF or XSS prevention for you.

## What PBSSR does today

The defaults below describe the current library. See the [verification evidence](#verification-evidence) for the revision tested and the deployment checks still due.

- Six lifetimes stay separate: compilation, VM/build generation, request/app instance, backend/data cache, shared response cache, and browser state. Each prepared execution snapshots mutable inputs once (cloned headers and bounded JSON `Context`, 1 MiB maximum) and uses that same snapshot for privacy/key decisions, rendering and permitted SWR refresh. Invalid or unrepresentable `Context` fails closed before VM acquisition, cache lookup or rendering with private headers; it never silently drops data or changes classification. Host-only context is not automatically browser bootstrap.
- Request-owned timers, `DispatchAsync` work and optional ALS propagation remain scoped to the VM run across lazy streaming pulls until consumption, error, panic, timeout or disconnect. Stream cleanup cancels best effort, releases reader locks and ends with the run; unawaited timers and worker completions are discarded at run exit. There is no detached JS task or `waitUntil` API. ALS snapshots and stream context tokens carry the run generation and are cleared/inert after run end, reset, recycle or disposal; ALS is context propagation only, never an isolation boundary.
- Immutable module-scope definitions are safe to share; request-specific mutable module singletons, global writes and third-party/native retained state are not reset by globals cleanup or ALS. The negative-control test in `request_scope_test.go` intentionally retains state on a pooled VM while fresh VMs reset it, documenting why pooling remains opt-in for audited public request-scoped/stateless bundles only.
- [Request privacy](../privacy.go) is resolved before template injection, cache lookup and VM execution. `FetchOptions.Policy` is the canonical `RenderPolicy`. HTTP Auto and Private use fresh VMs. Public is a host assertion and defaults to fresh execution on a miss. Public pooling requires explicit `Isolation: IsolationAllowPooled`. Isolation and shared caching are independent: `Public + IsolationFresh + CachePolicyAuto` can serve a cache hit without a VM and runs a fresh VM on a miss. Email Render and Templates use fresh VMs and leave Fetch out by default. Direct runtime calls use fresh VMs by default.
- Incoming credentials, credentials selected by the host for JS or subrequests, unclassified application context, mutating methods, PocketBase authentication, and restrictive host response headers force private rendering, fresh execution and cache bypass. Private responses use `Cache-Control: private, no-store`. `ContextIsPublic` classifies application context independently of `CachePartition`. Site can classify its own template metadata.
- HTTP rendering resolves one [canonical origin](../DOCS.md#canonical-origin-and-trusted-proxies) before cache key selection or VM execution. Host configuration takes precedence. A host may explicitly allow a directly connected proxy to select among approved origins. Requests without either source use the in-memory loopback origin.
- The optional [ResponseCache](../cache.go) applies request privacy before its key callback. `Policy.Cache: CachePolicyBypass` skips lookup, sharing, storage and revalidation without granting VM pooling. `FreshVM` describes execution on a cache miss only and no longer affects cache eligibility. Streaming skips the cache. Only stored responses can reach waiting callers. Other waiters render independently.
- [Fetch](../fetch/transport.go) requires an explicit method and route grant plus a handler for in-process dispatch. The host selects which headers the handler receives and runs its normal authorization middleware. The internal marker lets adapters stop recursive renders. JS-supplied Cookie and Authorization are rejected by default on in-process calls.
- Outbound Fetch requires an explicit destination grant and is subject to `DisableOutboundFetch`. PBSSR rechecks each followed redirect and discards selected headers and context values on origin changes. The [built-in transport](../fetch/outbound.go) ignores ambient proxies and transport hooks and connects only to eligible resolved addresses. A custom transport is trusted and owns the connection-level checks.
- PBSSR checks the [manifest](../manifest.go) version and path syntax. Disk-backed Sites use [rooted static access](#disk-static-asset-containment). The HTTP and PocketBase adapters share response header validation, host header precedence and framing rules. The [document helpers](../js/server.ts) escape IDs and serialize bootstrap JSON separately from raw HTML.
- [Renderer options](../context.go) set deadlines and limit concurrent renders, Fetch calls and individual body sizes. You can disable some limits. The default [Node registry](../nodejs/nodejs.go) blocks file loading. If you supply a registry, you control its loaders. Native hooks and log callbacks run as trusted Go code.

## Proposed contract

The v0.1 design uses a fresh VM by default and makes pooling an explicit optimization. Release verification is tracked in [#148](https://github.com/nedpals/playground/issues/148). Auto, Public and Private describe how the HTTP policy handles a request.

### Trust boundaries and responsibilities

Clients and remote services can supply hostile data. Keep each user's credentials, private URLs, loader results, email props and rendered pages away from other users and tenants, including when requests share a cache. Untrusted input must never modify application code, public assets or the host's rules for accessing internal services.

| Where data or code enters | What the owner must do |
| --- | --- |
| Builds and deployment | Operators must verify the source and integrity of dependencies, Vite plugins and config, bundles, manifests and templates. Control who can write or update them. Run only trusted builds and keep private files outside the public directory. |
| HTTP clients and proxies | The Go host must validate and limit headers, paths, queries, bodies and user content. Run authentication, authorization, tenant access and CSRF checks before rendering or sharing a response, including on routes that allow anonymous access. |
| Goja modules and callbacks | Hosts must review each permission they grant. Extension authors must document what their code can access, honor cancellation, follow the VM ownership rules and keep request data out of shared objects. |
| Handlers and remote APIs | Hosts must restrict where Fetch can send requests and credentials, and run the usual middleware. Bundle authors must request only the data they need and validate API responses and redirect targets before using them. |
| Cached pages and browser output | Hosts manage cache variants, downstream caches, CSP and client security. Authors must encode values for where they appear, check URLs, sanitize raw HTML and put only data the reader may see in the bootstrap JSON. |
| Email | Authors must use trusted templates and pass only the props each needs. The application must check recipients, addresses and delivery headers and authorize sending separately. |
| Development and logs | Operators must keep dev servers, proxies and previews local to a trusted environment. Use synthetic preview data, protect logs and keep private source maps and detailed exceptions out of public builds. |

Operators must also limit how much work the process accepts and how often clients can call it. Set HTTP read and write deadlines, cap process or container resources and restrict outbound network access.

### How PBSSR decides what a request can do

1. Apply zero-value defaults in one place for the runtime, renderer, Site and email. Reject invalid policy or build files and ambiguous origins or paths. Use host configuration or an origin assertion from a directly connected proxy with an explicit peer and origin allowlist. Untrusted Host and forwarded headers cannot decide which services are internal or where credentials can go.
2. Authorize the request and decide whether it's private before adding the template or checking the cache. Direct calls, buffered and streamed responses, Site, custom pages and PocketBase must all use the same policy. Given the request, options and host headers, callers must be able to inspect the decision, its reasons, the VM choice and whether the cache may be used.
3. Deny access unless the host has granted the specific permission. Host callbacks may mark more requests private or further restrict access and sharing. They can't waive required checks. Treat uncertainty as private. Never serve a fallback shell for a denied request.
4. Check each request and redirect, each cache refresh, and each decision to share or store a response. Check headers before sending them. Stop sharing if a new restriction appears. By then PBSSR may already have read the cache or used a pooled VM, so the host must flag any route that could return private data up front.

### Predictable restrictions

Review an API change by checking whether a developer can predict its effect on
access, execution state, and response sharing. On the same request and within
the built-in policy, a privacy veto or denied grant must remain restrictive when
the host opts into reuse. Test that behavior with credentials, unclassified
context, and restrictive host headers in the public path. Cover a response veto
after execution separately from the pre-render decision.

A host changing configured grants or installing a privileged transport, module,
loader, or callback changes what trusted code can do. Describe those changes at
the configuration boundary. Preserve the separation between application
authorization, the Fetch grant, VM state reuse, and response sharing.

## Current VM, cache and permission decisions

The HTTP request policy implements [#124](https://github.com/nedpals/playground/issues/124). The host classifies inputs that only the application understands.

Treat a request as private if any of these apply, even when the host chose Public or supplied a cache partition.

- It carries Cookie, Authorization or other credentials, including credentials the host selected for a subrequest.
- The host knows the user's identity, uses custom authentication that identifies them, or supplies tenant or invitation data.
- The application hasn't classified its context, or the path, query, body or loader result may contain private data.
- The host restricts caching, including with no-store, or its cache rules are unclear.

The most restrictive rule wins. The host still authorizes access before asserting Public. Application context needs a separate `ContextIsPublic` assertion even when a partition is set. Bypassing the cache means skipping lookup, sharing work in progress, storage and revalidation.

### `RenderPolicy` decision table

`RenderPolicy{}` is the deny-by-default zero value: `Visibility: Auto`
(evaluates private), `Isolation: IsolationFresh`, `Cache: CachePolicyAuto` (cache
denied because the render is private). Unknown enum values fail closed:
unknown `Visibility` becomes `Private` (`invalid_visibility`), unknown
`Isolation` becomes `IsolationFresh` (`invalid_isolation`), and unknown `Cache`
becomes `CachePolicyBypass` (`invalid_cache`).

| Policy / host signal | Visibility | VM on a cache miss | Shared response cache |
| --- | --- | --- | --- |
| Zero value `RenderPolicy{}` / `Visibility: Auto` | Private | Fresh | Bypass; `Cache-Control: private, no-store` |
| `Visibility: Private` | Private | Fresh | Bypass; `Cache-Control: private, no-store` |
| `Visibility: Public`, `Isolation: IsolationFresh`, `Cache: CachePolicyAuto` | Public | Fresh | Eligible for buffered GET/HEAD; a hit skips VM creation and a miss stores eligible output |
| `Visibility: Public`, `Isolation: IsolationAllowPooled`, `Cache: CachePolicyAuto` | Public | May reuse a pooled VM | Same checks as Public |
| Any public policy with `Cache: CachePolicyBypass` | Unchanged | Otherwise applicable isolation; never grants pooling by itself | Skip lookup, coalescing, storage and revalidation |
| Host privacy signal overriding Public (credentials, `re.Auth != nil`, unclassified context, mutating method, host/writer privacy headers, restrictive cache directives) | Private | Fresh | Bypass; `Cache-Control: private, no-store` |
| Unknown `Visibility` / `Isolation` / `Cache` | Private / unchanged / unchanged | Fresh / Fresh / otherwise | Bypass / unchanged / Bypass |

`RequestPrivacyDecision.FreshVM` describes execution on a cache miss only, not
cache eligibility. A public cache hit can skip rendering entirely. Use
`Policy.Cache: CachePolicyBypass` to force actual execution without granting pooling.
Setting the pool size only controls how many VMs the pool can hold.

| Other call or option | VM choice | Shared response cache |
| --- | --- | --- |
| Email | Render and Templates use fresh VMs. Direct calls through the exposed runtime have separate reuse semantics; use them only with an audited, public, stateless workload if pooling. `email.Renderer` has no `Warmup`; `Validate`/`ValidateTemplates` compile/cache the program without retaining idle VMs. | None |
| Direct runtime `Call` or `Run` | Fresh. Audited workloads may set `AllowPooledVM: true` in `CallOptions` or `RunOptions`; zero value is fresh. | No HTTP policy or response cache |

Callers migrating from implicit reuse can opt in through the runtime options.
Warmup prepares reusable VMs for opted-in calls only; fresh workloads,
including all email renders, never consume warmed VMs. Continue measuring fresh
and pooled workloads under [#140](https://github.com/nedpals/playground/issues/140).

Before opting in to pooling, check whether the bundle, dependencies, or
extensions retain inputs, URLs, API responses, or secrets. Repeat the review
when they change. Each fresh call initializes a VM and evaluates the bundle
again. Pooling and response sharing require independent decisions.

| Feature | Current decision |
| --- | --- |
| In-process HTTP | Requires a handler and an explicit grant. The host's middleware still owns authentication, tenant authorization and CSRF. Supported adapters stop recursive SSR. |
| Request headers and credentials | The host selects headers visible to JS separately from headers sent to handlers. Credentials are excluded by default. Fetch rechecks each redirect and strips credentials when a redirect changes origin. |
| Outbound HTTP | Requires a destination grant even with a custom transport. The built-in transport validates resolved addresses before dialing and ignores ambient proxy and transport hooks. |
| Custom transport | PBSSR checks the request grant. The transport owner supplies connection-level validation and controls proxy and credential behavior. |
| Node and native modules | The optional Node adapter supplies a separate environment map copy and blocks file loading with its default registry. Hosts own the privileges granted by custom loaders, registries and Go hooks. |
| Email and development | Email starts without Fetch and delivery stays with the application. Fast Node dev mode and Goja SSR have different capabilities. Verify production behavior with the built Goja bundle. |

## What still needs verification

The linked tests are starting points. Before release, test each policy on its own where possible, then run the same cases through the production code in Goja.

### VM ownership (#122, #123, #133)

Only the goroutine that owns a VM may access it. Work from a previous call or bundle revision must never run in a later call or after shutdown. Check partial initialization, cancellation, retirement and close. Use barriers and the race detector in [runtime tests](../runtime/runtime_test.go) to cover callbacks that arrive late, including during reload and shutdown. Describe reuse and cancellation in [architecture](../ARCHITECTURE.md).

[Async admission](../ARCHITECTURE.md#async-extensions) bounds unsettled tasks per run and workers per runtime. Workers retain capacity until exit, including after cancellation or reload. Only the current owner can take a completion from its run queue. Run exit cancels tasks and drops callbacks before cleanup hooks. Optional [async context](../ARCHITECTURE.md#optional-async-context-asynccontextprovider-and-asynclocalstorage) (`pbssr/asynccontext` and `nodejs.New(nodejs.Options{EnableAsyncLocalStorage: true})`) tags captured snapshots with the active VM run generation so expired snapshots from prior, canceled, recycled, or closed runs are discarded rather than resurrected. Lazy stream pulls and cancellation cleanup restore the run-scoped frame within the same generation and clear it at run start/end/reset/dispose. **`AsyncLocalStorage` is NOT a security isolation boundary:** authenticated or private requests still require fresh VMs because pooled VMs retain module-scoped JS closures and heap mutations. See the [worker tests](../runtime/async_test.go), [async context tests](../runtime/asynccontext_test.go), [differential ALS contract tests](../asynccontext/differential_test.go), [request-scope tests](../request_scope_test.go), [timer tests](../runtime/timers_test.go), [Fetch integration tests](../renderer_test.go) and [configured limits](../COMPATIBILITY.md#pooling-caching-and-resource-limits). The [Fetch budgets](../DOCS.md#fetch-budgets) apply separately to each run.

### Request privacy (#124, #129, #138, #139)

The [privacy tests](../privacy_test.go) check the HTTP VM and cache decisions, including why they were made, and exercise the same policy in the renderer and Site. Cover host headers, sensitive URLs, custom authentication and application context before PBSSR adds a template. In [security tests](../security_test.go) and the Place App and WebDavao middleware, send concurrent requests from two users and an anonymous visitor. Check that direct, Site, streaming and PocketBase calls make the same choices. Publish the defaults in the [usage docs](../DOCS.md).

### Cache sharing (#124, #125, #138, #139)

Decide separately whether to look up a request, share its response and store it. Exclude streams. Only consider public GET and HEAD requests that PBSSR can reproduce. Include site, origin, method, URL, partition, variants and bundle revision in the key. Reject unsafe inputs, Set-Cookie, private, no-store, no-cache and unsupported Vary values before running custom checks. Allow hosts to further limit storage by response status.

[Cache privacy tests](../cache_privacy_test.go) cover concurrent waiters, status restrictions, callback vetoes, cancellation, close, public context snapshots and a private refresh overlapping an expired miss. [Cache tests](../cache_test.go) cover stale eviction and invalidation during rendering. [Cache predictability tests](../cache_predictability_test.go) prove eligible hits bypass VM acquisition and app construction, the prepared snapshot is shared across key/render/SWR, invalid context fails closed, variants/invalidation/coalescing/cancellation/TTL/SWR/reload behave predictably, and unsafe Vary/private/no-store/Set-Cookie responses are never stored or shared. Each Site owns a separate cache. See [compatibility](../COMPATIBILITY.md#pooling-caching-and-resource-limits) for the current limits.

The cache checks the [runtime revision](../DOCS.md#standalone-runtime-bundle-sources) before lookup and scopes entries, misses and refreshes to one validated publication. On a revision change or runtime close it discards entries and detaches work. It rechecks the publication at completion and before a waiter uses the response; superseded renders may answer their initiator but cannot publish into a newer generation. The [cache revision tests](../cache_revision_test.go) and [predictability tests](../cache_predictability_test.go) cover cold starts, rejected builds, reload during a miss or refresh, close and invalidation. See [cache behavior](../DOCS.md#caching-and-singleflight) for the renderer’s file metadata checks.

### Fetch and redirects (#124, #126, #135)

[#126](https://github.com/nedpals/playground/issues/126) tests normalized targets and methods, default denial, redirect authorization and credential scoping, and address checks with a controlled resolver and dialer. The renderer verifies that its explicit origin takes precedence over client Host and forwarded headers, and the route adapters verify recursion guards. See the [Fetch tests](../fetch/authorization_test.go), [transport tests](../fetch/outbound_test.go), [renderer security tests](../security_test.go), and [usage docs](../DOCS.md#fetch-routing-outbound-transport-and-security).

The [origin tests](../origin_test.go) cover verified direct peers, spoofed authorities, malformed metadata, canonical precedence and cache keys. The [PocketBase origin tests](../pocketbase/origin_test.go) exercise the normal router authorization with and without host-selected credentials. The optional `fetch.AllowRoutes` predicate validates method/path patterns and rejects ambiguous path metadata. Query restrictions and handler authorization remain the host’s responsibility.

### Resource limits (#123, #127)

The [Fetch tests](../fetch/budget_test.go) and [renderer test](../renderer_budget_test.go) check admission, incremental body charges across redirects and parallel calls, stream cancellation, and worker retention. The default budgets are four active calls, 32 attempts, 1 MiB per request body, 8 MiB per response body and 32 MiB of combined Fetch bodies per run. See the [accounting rules](../DOCS.md#fetch-budgets).

The [SSR HTTP I/O tests](../http_limits_test.go) cover parsed and selected request headers, bounded request reads, and response headers and bodies in buffered and streaming paths. PBSSR checks parsed headers after Go accepts the request, and charges stream chunks before copying or writing them. Hosts configure transport header caps and read/write deadlines. See the [SSR HTTP I/O limits and host deadlines](../DOCS.md#ssr-http-io-limits).

The [bundle tests](../runtime/bundle_limit_test.go) cover the fixed [16 MiB entry limit](../DOCS.md#bundle-byte-limits), independent external map reads, misleading metadata, close on failure and recovery of the previous pool. The [cache tests](../cache_revision_test.go) check rejection before a hit. The bound applies per source read. Custom filesystem internals, parser allocations and VM memory remain outside it.

Current production builds and local workload calibration are recorded in the
[performance baseline](../PERFORMANCE-BASELINE.md#consumer-resource-limits).
On `93edf3a1`, Node 24.18.0 and pnpm 10.28.0 with frozen lockfiles built these
uncompressed sizes:

| Consumer | SSR entry (bytes) | Email entry (bytes) | Largest map (bytes) |
| --- | ---: | ---: | ---: |
| Place App | 2,008,752 | 954,165 | 15,052,622 |
| WebDavao | 482,784 | 967,162 | 2,795,828 |

Both entries and email bundles built and compiled. Sustained fresh-render
runs, large payload checks and exact-boundary tests fit the existing defaults,
which were kept: 8 MiB SSR output, 16 MiB bundle source reads, 1 MiB request
bodies and the Fetch budgets above. A shared application-wide limiter was
evaluated and not added; per-Site render slots and `AcquireTimeout` bound each
renderer, while hosts own process memory, HTTP deadlines, process-level limits
and any cap across multiple renderers or non-SSR routes. These limits bound
I/O and work, not a hard Go heap.

### Response headers and errors (#124, #128)

Buffered and streamed responses in net/http and PocketBase preserve host security
headers, apply restrictive cache precedence, validate fields, merge Vary and
preserve distinct Set-Cookie values. The response writer derives the length
where known and suppresses bodies for HEAD and bodyless statuses. After
commitment the adapters report errors through their error handling. See the
[response header tests](../response_headers_test.go), [PocketBase tests](../pocketbase/response_headers_test.go)
and [usage docs](../DOCS.md#set-response-headers).

The [header fuzz target](../response_properties_test.go) exercises the shared
Go merge with synthetic header values, case variants and cache ages. The
[net/http Site tests](../site_fallback_test.go) check stream failures after
headers commit, both before the first chunk and after it flushes. The
[PocketBase JS hook test](../pocketbase/adapter_test.go) checks that the hook
receives the error after a flush and that PocketBase preserves the partial response.

Site preserves SSR responses by default. A host can configure a callback or
opt in to the built shell for render failures, and separately opt in with
`FallbackOn5xx: true` (boolean, default false) for buffered 5xx responses only.
Intentional 2xx JSON, text and XML responses pass through; the earlier
non-HTML 2xx fallback behavior has been removed. The shared error contract
below maps errors and commitment consistently through Renderer, Handler, Site and
PocketBase.

| Condition | Expected contract |
| --- | --- |
| Invalid build | Validation/startup failure; no misleading successful SSR |
| Capacity exhausted (`ErrBusy`) | `503 Service Unavailable` + `Retry-After: 1` unless host set or a configured fallback handles it |
| `ErrInvalidProxyOrigin` | `400 Bad Request` with private response headers; never fallback |
| `ErrRequestHeadersTooLarge` | `431 Request Header Fields Too Large` + `Cache-Control: private, no-store`; never fallback |
| `ErrRequestBodyTooLarge` | `413 Request Entity Too Large`; never fallback |
| Deadline (`context.DeadlineExceeded`) | `504 Gateway Timeout` unless configured fallback handles it |
| `ErrClosed`, `ErrBundleNotFound`, `fs.ErrNotExist` | `503 Service Unavailable` unless configured fallback handles it |
| Oversized SSR response/headers | `502 Bad Gateway` unless configured fallback handles it |
| JS execution / invalid response | Sanitized redacted pre-commit failure (`500`), never exposing stacks/details |
| Client canceled (`context.Canceled` and request context canceled) | Report to `OnError`/observer; write nothing; never fallback |
| Valid app 404/redirect/500/200 JSON/204/304 response | Preserve status, repeated headers, cookies and framing unless host explicitly enabled `FallbackOn5xx` for a buffered 5xx |
| Options errors, authorization denials, private artifact paths, disallowed methods | Never invoke fallback; preserve host/PocketBase API status or canonical redacted error |
| Response already committed / stream started | Preserve committed bytes; abort/report and clean up reader/VM/generation; never substitute shell or double-commit |
| Stream fails after commitment | Abort/terminate appropriately and report; never fallback |
| Authorized shell fallback | Explicit host opt-in, GET/HEAD, before commitment only |

See the [Goja Site tests](../site_fallback_test.go), [HTTP contract tests](../http_contract_test.go),
[PocketBase Site tests](../pocketbase/site_fallback_test.go),
[PocketBase HTTP contract tests](../pocketbase/http_contract_test.go) and
[fallback configuration](../DOCS.md#page-fallback).

### Build files and public assets (#128, #129, #134)

Keep source immutable by default. Validate its size, the manifest, entry point, templates and mount. Keep public and private roots separate and prevent symlinks from taking file reads outside the allowed root. Never let a request select code to run.

Cover disk, embedded and in-memory bundles in [site tests](../site_test.go). Check that file reads stay within the allowed directories and confirm that clients can't download private bundles or source maps. The [runtime revision tests](../runtime/revision_test.go) cover VM initialization, global resolution and adapter entry checks before atomic publication. Both explicit [startup validation](../DOCS.md#startup-validation) and implicit publication (`Run`, `Warmup`, `CheckedRevision` and reload) enforce the owning layer's callable contract for [HTTP](../renderer_validate_test.go), [cache](../cache_revision_test.go) and [email](../email/email_test.go) before swapping revisions, preserving standby pools and cache entries on rejection while standalone `runtime.New` keeps global-only checks. Site also checks its page template, configured client directory, manifest capability requirements, and active built-in fallback shell. Manifest syntax, `kind`/`global`/`requires` validation, and path/map overlap checks run during Site construction (including disk `<entry>.map` symlink checks in [client root tests](../client_root_test.go)). These checks establish the entry shape, declared capabilities and asset availability. Application tests must still exercise real requests and output encoding. Document deployment in [architecture](../ARCHITECTURE.md).

The [manifest and mount fuzz targets](../site_path_properties_test.go) use an
in-memory descriptor and literal site paths. They exercise file and directory
names, split-layout overlap, and mount prefix boundaries.
The disk [split-root tests](../client_root_test.go) cover filesystem containment,
alias rejection, and root lifetime.

### Browser output (#128, #134)

The [document tests](../js-test/document.test.ts) cover the JS helpers. The
[Goja browser fixture](../examples/ssr-fixtures/document_browser_test.go) checks
exact bootstrap JSON and generated ID values, element and attribute shape, and host
CSP in Chromium for buffered and streamed pages. The [web docs](../WEB.md)
describe the application's responsibility for raw HTML, URLs, and bootstrap data.

### Native permissions and logs (#129, #130, #131, #132, #134)

The [effective configuration snapshot](../DOCS.md#effective-configuration)
exposes numeric limits, runtime settings and Fetch configuration flags. It
contains no source data, identifiers, paths, URLs, credentials, callbacks or
request data. The [disclosure test](../effective_config_test.go) serializes
snapshots with synthetic private inputs before and after exercising SSR.

[Runtime capability probes](../DOCS.md#runtime-capability-probes) derive a
redacted, immutable `CapabilityReport` from `EffectiveConfig` plus optional
extension `runtime.CapabilityProvider` declarations, distinguishing `supported`,
`partial` and `unsupported` capabilities without claiming partial
implementations are full Web or Node.js compliance or auto-inferring bundle
dependencies. Installed modules (`pbssr/asynccontext`, `pbssr/nodejs`) declare
only their narrow API subsets; capability metadata is never authorization for
Fetch or host operations, and invalid/conflicting declarations fail validation.
`NewSite`, `Site.Validate`, `pbssr-check`, and `pbssr/email` reject missing or unsupported
explicit manifest `requires` entries; plain IDs require `supported` status while
`<id>.partial` explicitly accepts partial support without changing the v2
manifest layout (see [capability tests](../capabilities_test.go)).
`pbssr` Vite target builds emit private external `.map` files in
`server/` by default (never inside `clientDir`, with `sourcemap: false` opt-out);
Goja maps TS/JSX stack frames in `JSError.Stack` and `pbssr-check` errors while
ignoring corrupt or oversized maps without crashing or leaking map contents,
production HTTP responses stay generic with no stacks or source excerpts, and
private `.map` files remain HTTP 404 (see [bundle tests](../runtime/bundle_test.go)
and [diagnostics tests](../diagnostics_test.go)).

The context-aware [structured decision observer](../DOCS.md#structured-decision-observer) and
`NewSlogObserver` adapter emit bounded `DecisionEvent` records across all five
decision domains (`isolation_decision`, `cache_decision`, `fetch_decision`,
`fallback_decision`, and `lifecycle`) outside internal mutexes. Default events
and `slog` records carry only static event/outcome/reason codes, publication
revisions, HTTP status codes, allowlisted HTTP method names (`"OTHER"` for
non-standard tokens), and `in_process`/`outbound` target kinds. They omit
credentials, headers, raw URLs, paths, query strings, bodies, context/bootstrap
and email values, JS arguments and error text, bundle source, and filesystem
paths. The [observer tests](../observer_test.go), [runtime observer tests](../runtime/observer_test.go),
[Fetch observer tests](../fetch/observer_test.go), and [PocketBase observer tests](../pocketbase/observer_test.go)
exercise all five domains, adversarial sentinel redaction across both capturing
observers and JSON `slog` handlers, and re-entrant lock-free inspection under `-race`.

The [PocketBase production diagnostics regression](../pocketbase/redaction_test.go)
checks SSR and email errors and console output using synthetic private payloads.
The [Node adapter tests](../nodejs/nodejs_test.go) cover the default file loader
and environment. Host access logs and custom log or error callbacks remain
under host control. Development diagnostics can include details that production
defaults redact. See the [usage docs](../DOCS.md).

### Email (#137, #139, #147)

Check that calls with personal data always get a fresh VM. Test template selection and default permissions. Use [email](../email/email_test.go) and [mailer](../pocketbase/mailer_test.go) tests with fake delivery to verify that different recipients get fresh renders and that rendering alone makes no network calls or deliveries by default. Document the behavior in the [usage docs](../DOCS.md).

The [Vite email build test](../js-test/email.test.ts) checks that the public
output omits preview middleware markers, the email runtime global and the
synthetic preview props. Preview props can remain in the private server email
bundle. After building `web/dist`, the [Place App](../../place-app/server/static_test.go)
and [WebDavao](../../webdavao-site/server/route_matcher_test.go) Go tests check
the default development gallery, a real template and its response formats
through each production static router. They expect a 404 and also accept the
byte-for-byte built fallback shell on Place App's preview paths. Email bundle
URLs must return 404 in both apps.
This evidence covers the local split builds and their default preview path.
Container packaging, deployed proxy routes and custom preview mounts still
need their own checks before making broader production claims.

## Verification evidence

The [security traceability matrix](security-traceability.md) records the executed
commands and results, test files and test names, documentation links, release blockers
and open maintainer questions for each mandatory invariant in
[#148](https://github.com/nedpals/playground/issues/148). Its latest recorded run used
base revision `95884213` on 2026-12-15. Earlier release verification results remain in
[RELEASE-VERIFICATION.md](../RELEASE-VERIFICATION.md). Tests show only the exercised
paths and configurations; no security audit or certification has been performed.

## Before release

Before finalizing the contract, review the runtime and deployment evidence. Review [reporting and version support](../SECURITY.md) before
public distribution. Record any P1 deferrals and the verification still needed.

- [#140](https://github.com/nedpals/playground/issues/140) must record the revision, configuration, platforms, exact commands, results and open findings for each requirement. Include Go race tests, JS and browser tests, pinned WPT cases, bounded fuzzing, both consumer integrations, performance comparisons and dependency review. Missing evidence or an undocumented way around a required check blocks release.
- [#141](https://github.com/nedpals/playground/issues/141) must limit published claims to tested versions, supported APIs and verified configurations. This draft makes no claim of audit or certification.
- [#142](https://github.com/nedpals/playground/issues/142) must verify package contents and clean external installs before maintainers consider publication.

When a guarantee changes, update this contract, the linked tests, the results and the user docs together.

## Disk static asset containment

For disk-backed builds, static asset access is rooted at the resolved `clientDir`
from `server/ssr/pbssr-manifest.json`. The client directory must be a strict
descendant of the resolved build directory. When the renderer reads its bundle
from disk, the bundle path cannot resolve inside the client root. Symlinks in
that directory are subject to the client root boundary. Construction rejects
overlaps with the resolved private manifest and entry directories, and disk
builds without a manifest `clientDir` are rejected.

Operators must control the provenance and write access of the whole build tree.
Keep the tree stable during lookups and keep private artifacts out of public
locations, including copies, untracked hard links, and custom-named source maps.
`os.Root` allows crossing filesystem mount points, including bind mounts.
Operators control what is mounted under the static root. Close the Site to
release its owned root. On platforms with directory-handle roots, renaming the
build root keeps static reads tied to the original directory until Close.

Caller-supplied filesystems are trusted as provided. When a caller's manifest
omits `clientDir`, `Site` serves that filesystem as given.

The [client root tests](../client_root_test.go) cover rooted reads, private
aliases, outside-build roots, source map symlinks, and root lifetime. The
[Site tests](../site_test.go) and [PocketBase Site tests](../pocketbase/site_test.go)
exercise the same asset policy through HTTP and mounted catch-all routes.

## Residual risks

The controls in this model and the tests recorded for [#140](https://github.com/nedpals/playground/issues/140)
and [#148](https://github.com/nedpals/playground/issues/148) do not remove these limits.
The host owns the controls listed below.

Goja executes trusted application code in-process. A fresh VM separates JavaScript
heap state for one call; Go memory, module state, native resources and application
services stay shared. PBSSR cannot enforce a hard per-VM heap or CPU limit or stop a
hostile bundle from exhausting the process.

Pooled VMs retain module-scoped closures and changes to existing objects after
globals, storage, timers and pending work are cleared. Reuse is limited to public
workloads whose bundle and extensions are reviewed for retained request data.
Request-scoped construction (`createApp(initial)` in `fetch`) is the supported
pattern; module-level mutable singletons remain a documented hazard, demonstrated
by the negative-control test. `AsyncLocalStorage` propagates request context and is
not an isolation boundary, reset helper or sandbox.

Cancellation works only when Go code cooperates. Timeouts and shutdown interrupt
JavaScript and cancel run contexts. Native Go work, custom handlers, direct host
bindings such as PocketBase `$app` queries, and workers that ignore their context can
keep running and hold resources.

Privacy classification belongs to the host. PBSSR cannot recognize every secret,
private URL, loader result, tenant value or invitation token. Routes that may return
private data must be classified before template injection, cache lookup and VM
selection. Late response headers or status codes can stop storage and sharing after
the VM ran and the cache was checked. A response already sent to a client cannot be
recalled. Downstream caches, CDNs and service workers follow the host configuration.

Trusted extensions cross the built-in boundary. Custom `http.RoundTripper`
implementations, Node registries, `Options.FS`, module loaders, native modules,
`OnInitVM` or raw Goja hooks, observers and log callbacks run with host privileges.
They can add network, filesystem, environment or process access that the built-in
defaults deny. Hosts review those capabilities and keep authorization, redaction and
access logs under their control.

Deployment and network policy stay with the operator. The built-in outbound transport
checks resolved addresses and ignores ambient proxy settings for requests it handles.
Hosts still own canonical origin and trusted-proxy configuration, TLS and proxy
infrastructure, egress policy, HTTP read and write deadlines, process and container
limits, rate limits and build-tree provenance. The static asset policy assumes the
operator controls writes and mounts under the build root.

Application output and delivery stay with the application. Document helpers escape
generated element IDs and serialize bootstrap JSON for the `application/json` script
context. Application HTML, attributes, URLs, raw markup sanitization, CSP and client
security remain application responsibilities. Email helpers render content and leave
recipients, headers, authorization and delivery to the application. Real provider
delivery and deployed preview mounts are outside the local fake-sender tests.

Web API compatibility is scoped to the declared server-side URL, Streams, Abort, Fetch,
Headers, Request and Response surfaces and the optional Node subset. The pinned suite
in [runtime/testdata/wpt/README.md](../runtime/testdata/wpt/README.md) records 40
expected failures and intentional exclusions. These are compatibility gaps, not passes,
and do not support a universal browser or Node compliance claim. The `pbssr-check` CLI
validates SSR and library manifests and rejects `kind: "email"` manifests; see the
[testing guide](testing.md#bundle-smoke-tests-with-pbssr-check).

Local test evidence covers the exercised paths and configurations. Hosted CI,
cross-platform, deployment, external-install and approval items remain open in
[#140](https://github.com/nedpals/playground/issues/140) and
[#148](https://github.com/nedpals/playground/issues/148). The
[security traceability matrix](security-traceability.md) lists the specific blockers.
No audit or certification has been performed.
