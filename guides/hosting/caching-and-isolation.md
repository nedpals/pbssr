# Caching, privacy, and VM isolation

PBSSR controls HTTP render privacy, VM reuse, and response caching through three separate fields on `FetchOptions.Policy` ([`pbssr.RenderPolicy`](https://pkg.go.dev/github.com/nedpals/pbssr#RenderPolicy)):

```go
opts := pbssr.FetchOptions{
	Policy: pbssr.RenderPolicy{
		Visibility: pbssr.Public,          // Auto (zero: private), Public, Private
		Isolation:  pbssr.IsolationFresh,  // IsolationFresh (zero), IsolationAllowPooled
		Cache:      pbssr.CachePolicyAuto, // CachePolicyAuto (zero), CachePolicyBypass
	},
}
```

All three default to the safest posture: private (`Auto`), fresh single-use VM (`IsolationFresh`), and no shared response caching.

## What `Visibility` sets and how it affects `Isolation` and `Cache`

`Visibility` is the **master privacy gate** for the entire render. PBSSR evaluates `Visibility` and mandatory request/header privacy checks **first**, before `Isolation` or `Cache` can take effect:

- **When effective `Visibility` is `Private`** (because `Visibility` is `Auto`, `Private`, unknown, or downgraded from `Public` by a privacy signal):
  1. **Response headers:** PBSSR overwrites `Cache-Control` with `private, no-store` so browsers, CDNs, and proxies cannot store the response.
  2. **VM isolation (`Isolation`):** PBSSR forces a fresh single-use VM (`FreshVM = true`), **overriding an explicit `Isolation: pbssr.IsolationAllowPooled`**.
  3. **Response cache (`Cache`):** PBSSR disables shared caching (`SharedCacheEligible = false`), skipping cache lookup, singleflight coalescing, storage, and background refresh even when a `ResponseCache` is configured and `Cache` is `CachePolicyAuto`.
- **When effective `Visibility` is `Public`** (explicitly set to `pbssr.Public` and every mandatory privacy check passes):
  1. **Response headers:** PBSSR does not force `private, no-store`; normal host and frontend `Cache-Control` merging applies.
  2. **`Isolation` applies independently on a cache miss:** `IsolationFresh` renders misses in a single-use VM (while cache hits still skip VM creation completely); `IsolationAllowPooled` allows misses to reuse an idle pooled VM.
  3. **`Cache` applies independently:** `CachePolicyAuto` allows `ResponseCache` lookup, sharing, and storage unless a cache-only bypass triggers; `CachePolicyBypass` skips the cache completely **without downgrading `Visibility` to `Private` and without overriding `Isolation`**.

### Decision flow

```mermaid
flowchart TD
    Req["Incoming HTTP request + FetchOptions.Policy"] --> VisCheck{"Visibility == Public AND no privacy downgrade signals?"}

    VisCheck -- "No (Auto, Private, unknown, or downgraded)" --> Priv["Effective Visibility: Private"]
    Priv --> PrivOut["Force Cache-Control: private, no-store; skip cache; force Fresh VM (overrides IsolationAllowPooled)"]

    VisCheck -- "Yes" --> Pub["Effective Visibility: Public (normal Cache-Control merge)"]
    Pub --> CacheGate{"Cache == CachePolicyAuto AND no cache-only bypass?"}

    CacheGate -- "Yes" --> CacheLookup{"ResponseCache hit?"}
    CacheLookup -- "Hit / Stale" --> ReturnCached["Return cached response (no VM acquired)"]
    CacheLookup -- "Miss" --> IsoGate{"Isolation == IsolationAllowPooled?"}

    CacheGate -- "No (CachePolicyBypass or cache-only bypass)" --> BypassNote["Skip ResponseCache (keeps Visibility: Public)"]
    BypassNote --> IsoGate

    IsoGate -- "No (IsolationFresh or unknown)" --> FreshVM["Render in fresh single-use VM"]
    IsoGate -- "Yes" --> PooledVM["Render in pooled VM"]
```

### Interaction matrix (`Visibility` x `Isolation` x `Cache`)

| Explicit `RenderPolicy` | Effective `Visibility` | `Cache-Control` forced? | `ResponseCache` | VM on render / miss |
| --- | --- | --- | --- | --- |
| `Auto` / `Private` + any `Isolation` + any `Cache` | `Private` | Yes (`private, no-store`) | Bypassed | Fresh (overrides `IsolationAllowPooled`) |
| `Public` downgraded by any privacy signal | `Private` | Yes (`private, no-store`) | Bypassed | Fresh (overrides `IsolationAllowPooled`) |
| `Public` + `IsolationFresh` + `CachePolicyAuto` | `Public` | No | Eligible (hit skips VM) | Fresh |
| `Public` + `IsolationAllowPooled` + `CachePolicyAuto` | `Public` | No | Eligible (hit skips VM) | Pooled |
| `Public` + `IsolationFresh` + `CachePolicyBypass` | `Public` | No | Bypassed | Fresh |
| `Public` + `IsolationAllowPooled` + `CachePolicyBypass` | `Public` | No | Bypassed | Pooled |
| Unknown `Visibility` | `Private` | Yes (`private, no-store`) | Bypassed | Fresh (`ReasonInvalidVisibility`) |
| `Public` + unknown `Isolation` + `CachePolicyAuto` | `Public` | No | Eligible | Fresh (`ReasonInvalidIsolation`) |
| `Public` + `IsolationAllowPooled` + unknown `Cache` | `Public` | No | Bypassed | Pooled (`ReasonInvalidCache`) |

### Privacy downgrades vs. cache-only bypasses

Not every restriction downgrades `Visibility` to `Private`:

- **Privacy downgrades** force `Visibility = Private`, `Cache-Control: private, no-store`, fresh VM execution, and cache bypass:
  - Resolved PocketBase auth (`re.Auth != nil`)
  - Incoming credentials (`Cookie`, `Cookie2`, `Authorization`, `Proxy-Authorization`, URL userinfo, or TLS client certificates)
  - Credential headers explicitly placed in `RequestHeaders` or `SubrequestHeaders`
  - Non-`GET`/`HEAD` HTTP methods
  - Non-nil `Context` without `ContextIsPublic: true`
  - Host response headers (`HostResponseHeaders` or `http.ResponseWriter` headers) containing `Set-Cookie`, `Pragma`, non-`Accept-Encoding` `Vary`, or any `Cache-Control` directive other than `public`, `immutable`, or positive-second `max-age`, `s-maxage`, `stale-while-revalidate`, or `stale-if-error`
- **Cache-only bypasses** disable `ResponseCache` (`SharedCacheEligible = false`) while keeping effective `Visibility = Public` and leaving your `Isolation` setting (`IsolationFresh` or `IsolationAllowPooled`) intact:
  - Explicit `Policy.Cache: pbssr.CachePolicyBypass` (or an unknown `Cache` enum)
  - Incoming client `Cache-Control: no-cache` / `no-store` or `Pragma` request headers
  - Public `Context` (`ContextIsPublic: true`) without a non-empty `CachePartition`
  - A per-request `FetchOptions.Handler` override, `RequestHeaders`, `SubrequestHeaders`, or `Stream: true`

The host still owns classification for private data PBSSR cannot detect from headers alone (custom session state, invitation URLs, password-reset links); set `Policy.Visibility: pbssr.Private` explicitly on those routes. Call `pbssr.EvaluateRequestPrivacy(req, opts)` to inspect the effective `Visibility`, `FreshVM`, `SharedCacheEligible`, and `Reasons` without running JavaScript.

### Common pitfalls and debugging

- **`Auto` never auto-promotes to `Public`:** Zero-value `Visibility: pbssr.Auto` always evaluates as `Private` (`ReasonAuto`). Unlike `CachePolicyAuto`, it does not infer `Public` for anonymous `GET` requests.
- **`SiteConfig.Cache` with no `Options` gives 0% hits:** Setting `SiteConfig.Cache` creates the cache, while routes stay private until `Options` (or `site.Handle`) returns `Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}`.
- **Non-auth browser cookies downgrade `Public` routes:** Any incoming `Cookie` header (including analytics, consent-banner, or CDN cookies) triggers `ReasonRequestCredentials`, forcing `Visibility = Private`, `Cache-Control: private, no-store`, and cache bypass. Strip non-auth cookies at your reverse proxy or Go middleware before PBSSR on public marketing or content routes.
- **Host `Cache-Control: max-age=0` or `must-revalidate` downgrades `Public`:** Only `public`, `immutable`, and positive-second `max-age`, `s-maxage`, `stale-while-revalidate`, and `stale-if-error` pass the host-header privacy check. Setting `max-age=0` or `must-revalidate` on the response writer before rendering triggers `ReasonHostPrivacyHeaders` and overwrites `Cache-Control` with `private, no-store`.
- **Inspecting why a route ran fresh or bypassed cache:** Attach `Observer: pbssr.NewSlogObserver(slog.Default())` on `pbssr.Config` / `SiteConfig` to log redacted `isolation_decision` and `cache_decision` reason codes, or call `pbssr.EvaluateRequestPrivacy(req, opts)` in a unit test and inspect `decision.Reasons`.

### Fresh versus pooled VMs

A fresh VM gives one render its own JavaScript heap and disposes it afterward. A pooled VM retains module-scoped closures and mutations to existing objects across runs, even after `cleanGlobals()` clears newly added enumerable globals. Go memory, host services, and native extensions remain shared in both modes.

Only opt into `IsolationAllowPooled` after auditing your bundle, dependencies, and native modules to confirm all mutable state (stores, routers, query clients) is created inside `fetch(request, context)` rather than at module scope. See [request-scoped application factories](../runtime/lifecycle-and-bundles.md#six-lifetimes-and-request-scoped-inputs).

## Response caching and singleflight (`ResponseCache`)

Wrap a `*pbssr.Renderer` in `pbssr.ResponseCache` (or pass `SiteConfig.Cache` to `pbssr.NewSite` / `pocketbase.RegisterSite`) for bounded in-memory LRU/TTL caching, singleflight coalescing of concurrent misses, and background stale-while-revalidate (SWR) refreshes:

```go
cache := pbssr.NewResponseCache(renderer, pbssr.CacheConfig{
	TTL:                  30 * time.Second,
	StaleWhileRevalidate: 2 * time.Minute,
	MaxEntries:           1000,
	MaxBytes:             64 << 20,
})
defer cache.Close()

opts := pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}}
res, status, err := cache.FetchWithStatus(req, opts) // HIT, STALE, MISS, COALESCED, BYPASS
```

Each `Site` owns its own `ResponseCache`. When composing handlers manually, create a separate `ResponseCache` per renderer and site, and close both on shutdown (`ResponseCache` borrows its renderer).

### Cache eligibility and snapshots

Before looking up a key, PBSSR snapshots mutable host inputs once: it clones headers and marshals `Context` to bounded JSON (1 MiB max). Invalid or unrepresentable `Context` values (channels, functions, `NaN`, cycles) fail closed with an error before lookup or rendering.

Only buffered public `GET` and `HEAD` requests qualify for caching. Setting `RequestHeaders`, `SubrequestHeaders`, a per-request `Handler`, `Stream: true`, or `Policy.Cache: CachePolicyBypass` skips the cache. When public application `Context` changes rendered output (such as a locale or theme), set both `ContextIsPublic: true` and a `CachePartition` that distinguishes every variant. (`Site` classifies and partitions its own injected template automatically; that never classifies your application context.)

The cache uses the same immutable input snapshot for key computation, miss rendering, and background SWR refreshes, so mutating caller maps after a stale hit returns cannot race with a background refresh.

### Cache keys and invalidation

Default keys include HTTP method, normalized canonical origin, path and query string, `CachePartition`, and all `Accept-Encoding` header values. Entries, in-flight calls, and refreshes are also scoped to the validated runtime publication revision.

- **`KeyFunc`:** Receives the normalized origin in `opts.Origin` and a defensive `json.RawMessage` copy in `opts.Context`. Return `("", false)` to veto caching, or add a variant suffix. Treat callback inputs as read-only.
- **Exact and prefix invalidation:** Use `cache.Key(req, opts)` with prepared options for exact key invalidation (it applies the renderer's `TrustedProxy` policy; `DefaultCacheKey` uses the supplied origin or local default). URL prefix invalidation clears all encoding and custom variants under that prefix. Exact keys and prefixes remain valid across bundle revisions.
- **Revision changes:** The cache checks the bundle before every lookup, including fresh and stale hits. Fixed and byte-backed bundles need only a revision read; disk dev-reload bundles compare entry bytes. When a new revision publishes or the runtime closes, the cache drops previous entries and detaches pending refreshes (an in-flight render can still finish for its initiator). A failed bundle check returns an error and leaves the previous revision active.

### Response rules and concurrency bounds

- **Status codes:** Only `200`, `301`, and `308` are cacheable by default. Set `CacheConfig.StatusCodes` (for example `[]int{http.StatusOK}`) to narrow this list; a `nil` slice keeps the defaults and an empty slice disables storing all statuses.
- **Headers and size:** PBSSR refuses to store responses carrying `Set-Cookie`, restrictive or unrecognized `Cache-Control` directives, `Pragma`, or unsupported `Vary` headers (only `Accept-Encoding` is keyed). Responses larger than one quarter of `MaxBytes` skip storage, and an optional `CacheableResponse` predicate can veto storage.
- **Singleflight behavior:** Only a response that passes storage checks is shared with coalesced waiters. If a miss response turns out to be uncacheable, waiting callers render independently in fresh VMs and report `BYPASS`, while the initiating caller still receives its response.
- **In-flight cap:** `MaxInFlight` defaults to `64` cache-owned miss and refresh goroutines. At capacity, new misses render synchronously without caching and stale hits skip background refresh. Bound active Goja VM execution separately with `Runtime.MaxConcurrent`.

Invalidate or purge entries explicitly when backend data changes (or use `InvalidateCollections` in `pbssr/pocketbase`). Note that `ResponseCache` is process-local; distributed/shared cache backends are not implemented.

## Next steps

- [Security guide](../security.md) for the full trust model and host responsibilities.
- [Runtime lifecycle, bundles, and observability](../runtime/lifecycle-and-bundles.md) for the six lifetimes and decision observer events.
- [Test Go applications and fixtures](../testing/go-tests.md) for testing cache hits, misses, and privacy isolation with `pbssrtest`.
