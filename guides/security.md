# Security guide

PBSSR executes trusted first-party JavaScript bundles and extensions inside your Go process. Incoming requests and remote responses can contain hostile data, so the Go host owns authentication, authorization, privacy classification, capability grants, and deployment hardening.

**Trust boundary:** A fresh Goja VM isolates JavaScript heap state for one execution, while Go memory, native resources, and host services remain shared. Goja is not a sandbox for untrusted code; run user-submitted JavaScript in a separately isolated process or sandbox.

## 1. Start with three questions

1. **Do you trust the bundle and its extensions?** Audit every bundle, npm dependency, Go module, and hook running in the process. Treat incoming requests and upstream responses as untrusted.
2. **What capabilities does the bundle need?** Start with zero Fetch grants. Allow only specific in-process routes or outbound destinations, and configure credential forwarding separately. Your Go handlers still authorize every caller.
3. **Could the output be private?** Keep HTTP rendering on `Auto` or `Private`, and emit only data the visitor is allowed to see. Even a signed-out visitor may be viewing an invitation link, password-reset page, or personalized view.

HTTP rendering, email rendering, and direct runtime calls all use fresh VMs by default. Keep sensitive executions fresh.

| Workload | Recommended starting posture |
| --- | --- |
| Dashboard, invitation, or password-reset page | Private rendering (`Auto`/`Private`) and host authorization. Keep tokens and private fields out of shared caches and bootstrap JSON. |
| Public marketing or article page | Fresh rendering first. Opt into `ResponseCache` only after verifying response headers, public context, and `CachePartition`. |
| Personal or transactional email | `pbssr/email` (always fresh VMs, Fetch disabled by default). Application validates recipients/headers and owns delivery. |
| Direct JS call on customer data | Fresh `runtime.Call` (default). Give native modules only the inputs and privileges needed for that call. |

## 2. Grant explicit capabilities

Grant only the exact routes and methods a bundle needs through `fetch.Config`:

```go
func newRenderer(assets fs.FS, api http.Handler) (*pbssr.Renderer, error) {
	allow, err := fetch.AllowRoutes("GET /api/posts", "GET /api/posts/{id}")
	if err != nil {
		return nil, err
	}
	return pbssr.New(pbssr.Config{
		Runtime: runtime.Config{Bundle: runtime.BundleFS(assets, "entry.cjs")},
		Fetch:   fetch.Config{Handler: api, AllowFetch: allow},
	}), nil
}
```

A route grant controls dispatch only (and ignores query strings unless wrapped with your own query check). Your API handler still enforces auth, tenant checks, and CSRF protection. Native Go modules, custom `http.RoundTripper` transports, and `OnInitVM` hooks run with full host privileges and can perform I/O outside `pbssr/fetch`; review their access explicitly.

Use [`EffectiveConfig()` and `Capabilities()`](runtime/lifecycle-and-bundles.md#effective-configuration-and-capability-probes) to inspect configured flags and installed API subsets without running JavaScript.

## 3. Understand VM isolation, privacy, and caching

- **Fresh vs pooled VMs:** A fresh VM gives one execution its own JavaScript heap and disposes it afterward. A pooled VM retains module closures and mutations to existing objects across runs; cleanup clears newly added enumerable globals and execution-scoped timers, not the JS heap. Opt into `IsolationAllowPooled` (HTTP) or `AllowPooledVM: true` (direct runtime) only for audited public or stateless bundles that create all mutable state per request.
- **Request privacy before cache or VM choice:** `Visibility` is the master privacy gate evaluated before cache lookup and VM acquisition. Whenever effective `Visibility` is `Private` (default `Auto`, explicit `Private`, or downgraded from `Public` by credentials, unclassified `Context`, mutating methods, or restrictive host headers), PBSSR forces `Cache-Control: private, no-store`, bypasses `ResponseCache`, and forces a fresh VM even if `IsolationAllowPooled` was set. A late response header discovered after rendering cannot undo an earlier cache lookup or recall streamed bytes.
- **Caching and pooling are separate on `Public` renders:** When effective `Visibility` is `Public`, `Isolation` and `Cache` act independently. `Visibility: Public` with default `IsolationFresh` allows `ResponseCache` hits (skipping VM creation completely) while rendering misses in a fresh VM. `Policy.Cache: pbssr.CachePolicyBypass` (and other cache-only bypasses such as missing `CachePartition` or a per-request `Handler`) skips the cache without downgrading `Visibility` to `Private` and without changing `Isolation`.
- **`AsyncLocalStorage` is not an isolation boundary:** `pbssr/asynccontext` propagates context within a single run; it does not separate tenant state on a pooled VM.

See [Caching, privacy, and VM isolation](hosting/caching-and-isolation.md) for the full `RenderPolicy` table and `ResponseCache` rules.

## 4. Boundary responsibilities

| Boundary | Owner and required controls |
| --- | --- |
| HTTP request and origin | Authenticate and authorize before rendering. Bound headers, paths, queries, and bodies. Set `Origin` explicitly or use `TrustedProxy` with exact peer IPs and approved origins. |
| In-process Fetch | Grant only intended methods and paths via `AllowFetch` / `AllowRoutes`. Host middleware owns auth, tenant isolation, and CSRF checks. |
| Outbound Fetch | Grant exact destinations via `AllowOutboundFetch`. Built-in transport checks redirects and resolved IP addresses at dial time; custom transports own equivalent connection-level checks. |
| Go modules and hooks | Treat `runtime.Module`, `OnInitVM`, `pbssr/nodejs` registries/`FS`/`Env`, custom loaders, and observers as trusted host code. Follow least privilege. |
| Cache and browser output | Share only verified public responses. Application owns data minimization, raw HTML sanitization, URL validation, CSP, and keeping secrets out of bootstrap JSON. PBSSR escapes generated IDs and serializes `__PB_SSR_DATA__` for the `application/json` script context. |
| Email | Application validates recipients, subjects, and headers (rejecting CR/LF/NUL) and owns SMTP/provider delivery. |
| Build and deployment | Control write access to bundles, dependencies, manifests, templates, and build trees. Keep `dist/server/`, source maps, `/__emails` previews, and `Dev: true` out of production. |

## 5. Resource limits and operational hardening

PBSSR bounds supported render durations, concurrency, Fetch attempts/bytes, HTTP header/body sizes, timers, async workers, and 16 MiB bundle reads. These limits do not impose a hard per-VM Go heap or CPU quota, and native Go work must cooperate with `context.Context` cancellation.

Before deploying:

- Configure `http.Server` read, write, header, and idle deadlines alongside process/container CPU and memory limits, outbound egress rules, and multi-site admission controls. See [limits, deadlines, and HTTP errors](runtime/limits-and-errors.md).
- Keep production logs redacted (including access logs, `OnError` handlers, and custom observers).
- Verify deployed reverse-proxy and CDN cache behavior with both public and private routes.

## 6. Limits of this model

PBSSR cannot automatically detect every private URL, loader result, tenant identifier, or invitation token. It does not provide built-in authentication, authorization, CSRF protection, general HTML sanitization, or transactional consistency between database writes and cache invalidation.

For implementation records, proposal history, and test-to-invariant mapping, see the [maintainer security report](../reports/verification/security-model.md) and [security traceability matrix](../reports/verification/security-traceability.md). Report vulnerabilities according to [SECURITY.md](../SECURITY.md).
