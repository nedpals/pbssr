# Security guide

PBSSR executes trusted first-party JavaScript bundles and extensions inside your Go process. Incoming requests and remote responses can contain hostile data, so the Go host owns authentication, authorization, privacy classification, capability grants, and deployment hardening.

**Trust boundary:** A fresh Goja VM isolates JavaScript heap state for one execution, while Go memory, native resources, and host services remain shared. Fresh and pooled execution share equivalent request, result, cancellation and capability contracts. Their VM lifecycle differs: pooled VMs run `OnReset` hooks and can retain VM/native resources between runs until recycle or `OnDispose`; fresh VMs dispose after each execution. Retained closures and host/native resources can persist across pooled runs. Goja is not a sandbox for untrusted code; run user-submitted JavaScript in a separately isolated process or sandbox.

## 1. Start with three questions

1. **Do you trust the bundle and its extensions?** Audit every bundle, npm dependency, Go module, and hook running in the process. Treat incoming requests and upstream responses as untrusted.
2. **What capabilities does the bundle need?** Start with zero Fetch grants. Allow only specific in-process routes or outbound destinations, and configure credential forwarding separately. Your Go handlers still authorize every caller.
3. **Could the output be private?** Check access before rendering or looking up a cached page. A signed-out visitor may have a password-reset link.

HTTP rendering, email rendering, and direct runtime calls all use fresh VMs by default. Explicit pooling and `Auto` classification are host decisions. Keep sensitive executions fresh.

| Workload | Recommended starting posture |
| --- | --- |
| Dashboard, invitation, or password-reset page | Authorize access in Go, keep fresh VMs and exclude the route from shared caching. Keep tokens out of bootstrap JSON. |
| Public marketing or article page | Fresh rendering first. Opt into `ResponseCache` only after verifying response headers, public context, and `CachePartition`. |
| Personal or transactional email | Keep the `pbssr/email` defaults of fresh VMs and no Fetch bindings. |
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

A route grant controls dispatch only (and ignores query strings unless wrapped with your own query check). Your API handler still enforces auth, tenant checks, and CSRF protection. Native Go modules, custom `http.RoundTripper` transports, and `OnInitVM` hooks run with full host privileges and can perform I/O outside `pbssr/fetch`; review their access explicitly. Fresh and pooled VMs receive the same configured capabilities, so pooling does not widen grants.

Use [`EffectiveConfig()` and `Capabilities()`](runtime/lifecycle-and-bundles.md#effective-configuration-and-capability-probes) to inspect configured flags and installed API subsets without running JavaScript.

## 3. Understand VM isolation, privacy, and caching

- **VM reuse.** HTTP, direct calls and email default to a fresh JavaScript heap per execution. Go memory, native resources and host application services remain shared. Fresh and pooled VMs enforce equivalent request, result, cancellation and capability contracts. Pooled VMs reset and retain VM/native resources until recycle or disposal. Audit closures, dependencies and mutations to existing objects before pooling; keep request-dependent application state in objects created per request. Cleanup can remove new enumerable globals but cannot reset the heap. See the [security model](../reports/verification/security-model.md) for the lifecycle contract.
- **Request classification.** Explicit `Pooled()` applies even to credentialed requests. `pbssr.Auto()` selects `Private` (fresh by default) for known credentials, PocketBase auth and methods other than GET and HEAD, and `Public` (pooled by default) for anonymous GET and HEAD. A custom `AutoConfig.Classify` owns the entire classification test, replacing the built-in credential and method checks. Each branch keeps its configured execution mode, and classification selects a VM only.
- **Shared responses.** Restrict `ResponseCache` to verified public pages. `ResponseCache` independently enforces mandatory request and response sharing restrictions; a classification result or explicit pooled execution grants no permission to share. Credentials always bypass it. A bypass leaves VM selection unchanged. Verify access before lookup, since a hit skips JavaScript.
- **Downstream caches.** PBSSR defaults an unset `Cache-Control` to `private, no-store`. An explicit `public` policy can reach a proxy even on authenticated requests. Check both host and JavaScript headers.
- **Optional Redis storage.** The independent `pbssr/cache/redis` module plugs into `CacheStore` for shared caching across replicas. It rotates generation identifiers on invalidation, rejects stale tokens after metadata loss, and repairs corrupt entries conditionally. Invalidation is acknowledged on the active primary only: asynchronous replication, replica reads, failover or promotion, and restore can lose rotations. See [shared external cache](hosting/caching-and-isolation.md#shared-external-cache-cachestore-and-pbssrcacheredis).
- **`AsyncLocalStorage` is not an isolation boundary:** `pbssr/asynccontext` propagates context within a single run; it does not separate tenant state on a pooled VM.

See [Caching, privacy, and VM isolation](hosting/caching-and-isolation.md) for route selection, cache partitions and bypass reasons.

## 4. Boundary responsibilities

| Boundary | Owner and required controls |
| --- | --- |
| HTTP request and origin | Authenticate and authorize before rendering. Bound headers, paths, queries, and bodies. Set `Origin` explicitly or use `TrustedProxy` with exact peer IPs and approved origins. |
| In-process Fetch | Grant only intended methods and paths via `AllowFetch` / `AllowRoutes`. Host middleware owns auth, tenant isolation, and CSRF checks. |
| Outbound Fetch | Grant exact destinations via `AllowOutboundFetch`. Built-in transport checks redirects and resolved IP addresses at dial time; custom transports own equivalent connection-level checks. |
| Go modules and hooks | Treat `runtime.Module`, `OnInitVM`, `pbssr/nodejs` registries/`FS`/`Env`, custom loaders, and observers as trusted host code. Follow least privilege. |
| Cache and browser output | Share only verified public responses. `ResponseCache` enforces its own mandatory restrictions. Application owns data minimization, raw HTML sanitization, URL validation, CSP, and keeping secrets out of bootstrap JSON. PBSSR escapes generated IDs and serializes `__PB_SSR_DATA__` for the `application/json` script context. |
| Email | Application validates recipients, subjects, and headers (rejecting CR/LF/NUL) and owns SMTP/provider delivery. |
| Build and deployment | Control write access to bundles, dependencies, manifests, templates, and build trees. Keep `dist/server/`, source maps, `/__emails` previews, and `Dev: true` out of production. |

## 5. Resource limits and operational hardening

PBSSR bounds supported render durations, concurrency, Fetch attempts/bytes, HTTP header/body sizes, timers, async workers, and 16 MiB bundle reads for both fresh and pooled execution. These limits do not impose a hard per-VM Go heap or CPU quota, and native Go work must cooperate with `context.Context` cancellation.

Before deploying:

- Configure `http.Server` read, write, header, and idle deadlines alongside process/container CPU and memory limits, outbound egress rules, and multi-site admission controls. See [limits, deadlines, and HTTP errors](runtime/limits-and-errors.md).
- Keep production logs redacted (including access logs, `OnError` handlers, and custom observers).
- Verify deployed reverse-proxy and CDN cache behavior with both public and private routes.

## 6. Limits of this model

PBSSR cannot automatically detect every private URL, loader result, tenant identifier, or invitation token. It does not provide built-in authentication, authorization, CSRF protection, general HTML sanitization, or transactional consistency between database writes and cache invalidation.

The [security policy](../SECURITY.md) explains how to report vulnerabilities privately and how security fixes are supported. No response-time SLA is promised. See [compatibility and limits](compatibility.md) for declared peer ranges, verified combinations and upstream support.

For implementation records, approved decisions, and test-to-invariant mapping, see the [security model](../reports/verification/security-model.md) and [security traceability matrix](../reports/verification/security-traceability.md).
