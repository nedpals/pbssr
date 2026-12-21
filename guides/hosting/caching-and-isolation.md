# Caching, privacy, and VM isolation

A renderer starts with a fresh Goja VM per render. Add a `ResponseCache` to share buffered responses on routes you choose. A hit skips JavaScript. A miss or bypass uses the renderer's execution settings.

## Choose how renders use VMs

Set the sealed [`pbssr.Execution`](https://pkg.go.dev/github.com/nedpals/pbssr#Execution) interface on `pbssr.Config`. You can also set `Runtime.Execution` for a fixed runtime mode. Setting both fails validation.

| `Execution` | VM used when a page renders |
| --- | --- |
| Unset or `pbssr.Fresh()` | A new VM with its own JavaScript heap |
| `pbssr.Pooled()` or `pbssr.PoolConfig{...}` | One pool for every request, including authenticated requests |
| `pbssr.Auto()` | Fresh for credentials, PocketBase auth or methods other than GET and HEAD. Pooled for anonymous GET and HEAD. |

Credentials include `Cookie`, `Cookie2`, `Authorization`, `Proxy-Authorization`, URL userinfo and TLS client certificates. PBSSR checks credential headers on the incoming request and in `RequestHeaders` and `SubrequestHeaders`.

Use `AutoConfig` to tune either branch. This example keeps the default `Private` branch fresh and warms two VMs for `Public` at production Site startup.

```go
cfg := pbssr.Config{
	Execution: pbssr.AutoConfig{
		Public: pbssr.PoolConfig{MaxIdle: 4, Warmup: 2},
	},
}
```

Both branches can pool. They keep separate idle VMs and share one compiled program and one `MaxConcurrent` budget. Neither branch accepts a nested `Auto()` or `AutoConfig`.

`Classify func(*http.Request, pbssr.FetchOptions) bool` **replaces all built-in checks**, including credential checks. Return `true` for `Public` and `false` for `Private`. Treat the request clone and prepared options as read-only. The classifier selects a VM only.

An anonymous invitation URL or a secret in `Context` can still reach the public pool under `Auto()`. Keep sensitive routes on a fresh renderer unless you can identify them reliably. Audit pooled bundles for retained state. Cleanup can remove new enumerable globals, but module closures and mutations to existing objects persist. Go services remain shared even with fresh VMs. See [request-scoped application factories](../runtime/lifecycle-and-bundles.md#six-lifetimes-and-request-scoped-inputs).

## Response caching and singleflight (`ResponseCache`)

`pbssr.NewResponseCache(renderer, cfg)` opts every eligible request sent through the wrapper into sharing. Mount it only on public routes or restrict it with `CacheConfig.Allow func(*http.Request) bool`.

```go
allow, err := pbssr.AllowCacheRoutes("/events/{slug}", "GET /news")
if err != nil {
	log.Fatal(err)
}
cached := pbssr.NewResponseCache(renderer, pbssr.CacheConfig{
	Allow:                allow,
	TTL:                  30 * time.Second,
	StaleWhileRevalidate: 2 * time.Minute,
})
defer cached.Close()

mux.Handle("/events/", cached.Handler(pbssr.HandlerOptions{}))
mux.Handle("GET /news", cached.Handler(pbssr.HandlerOptions{}))
```

`AllowCacheRoutes(patterns ...string)` returns a predicate and an error. `"/events/{slug}"` matches GET and HEAD. `"GET /news"` and `"HEAD /news"` each match only the named method. The helper rejects requests with a query, a trailing `?` or a path containing a `%` escape.

Use `cached.ServeFetch(w, req, opts)` to write a buffered response or `cached.Fetch(req, opts)` to inspect it. `cached.FetchWithStatus(req, opts)` returns the response, cache status and error. Close the response body after a successful fetch. The wrapper borrows the renderer. Drain the cache before shutting down the renderer.

### Choose Site routes

A production `Site` owns the cache it creates from `SiteConfig.Cache`. With `Allow == nil`, catch-all routes, `site.Fetch` and `site.ServePage` bypass it. Development mode skips cache creation.

If a database record determines whether a page is public, leave that route out of `Allow`. Check access before every lookup. After authorizing the caller, use `site.ServeCachedPage` for published pages and `site.ServePage` for private ones. `ServeCachedPage` skips the route predicate for this render only. All mandatory sharing checks still apply.

### Cache eligibility and snapshots

PBSSR clones headers and encodes `Context` to JSON (up to 1 MiB) before lookup. Invalid inputs such as cycles or `NaN` return an error.

Only buffered GET and HEAD requests qualify. Credentials and PocketBase `re.Auth` always bypass sharing. So do request `Cache-Control: no-cache` or `no-store`, `Pragma`, forwarded headers, a per-request `Handler` and restrictive host response headers. Streaming skips the cache.

A non-nil application `Context` needs a non-empty `CachePartition`. Use a distinct partition for each public variant, such as a locale. Keep personal data out of shared responses. Site supplies its own partition when it adds the template to a nil context.

The cache uses the same immutable input snapshot for key computation, miss rendering, and background SWR refreshes, so mutating caller maps after a stale hit returns cannot race with a background refresh.

### Cache keys and invalidation

Default keys include HTTP method, normalized canonical origin, path and query string, `CachePartition`, and all `Accept-Encoding` header values. Entries, in-flight calls, and refreshes are also scoped to the validated runtime publication revision.

- **`KeyFunc`:** Receives the normalized origin in `opts.Origin` and a defensive `json.RawMessage` copy in `opts.Context`. Return `("", false)` to veto caching, or add a variant suffix. Treat callback inputs as read-only.
- **Exact and prefix invalidation:** Use `cache.Key(req, opts)` with prepared options for exact key invalidation (it applies the renderer's `TrustedProxy` policy; `DefaultCacheKey` uses the supplied origin or local default). URL prefix invalidation clears all encoding and custom variants under that prefix. Exact keys and prefixes remain valid across bundle revisions.
- **Revision changes:** The cache checks the bundle before every lookup, including fresh and stale hits. Fixed and byte-backed bundles need only a revision read; disk dev-reload bundles compare entry bytes. When a new revision publishes or the runtime closes, the cache drops previous entries and detaches pending refreshes (an in-flight render can still finish for its initiator). A failed bundle check returns an error and leaves the previous revision active.

### Response rules and concurrency bounds

- **Status codes:** Only `200`, `301`, and `308` are cacheable by default. Set `CacheConfig.StatusCodes` (for example `[]int{http.StatusOK}`) to narrow this list; a `nil` slice keeps the defaults and an empty slice disables storing all statuses.
- **Headers and size:** `Set-Cookie`, `Pragma`, `private`, `no-store`, `max-age=0`, and unknown cache directives prevent storage. PBSSR tracks `Vary: Accept-Encoding` and accepts JavaScript responses varying on absent `Cookie` or `Authorization`. Other response variants bypass sharing. Bodies larger than one quarter of `MaxBytes` bypass storage. `CacheableResponse` can veto storage.
- **Concurrent misses:** Only responses that pass storage checks reach waiting callers. On rejection, the first caller gets its response and waiters render independently with the configured execution mode.
- **In-flight cap:** `MaxInFlight` defaults to `64` cache-owned miss and refresh goroutines. At capacity, new misses render synchronously without caching and stale hits skip background refresh. Bound active Goja VM execution separately with `Runtime.MaxConcurrent`.

Invalidate or purge entries explicitly with `Invalidate(ctx, key)`, `InvalidatePrefix(ctx, prefix)`, or `Purge(ctx)` when backend data changes (or use `InvalidateCollections` in `pbssr/pocketbase`).

### Shared external cache (`CacheStore` and `pbssr/cache/redis`)

For single-instance deployments or apps fronted by a CDN, the default in-memory LRU (`CacheConfig.Store == nil`) is fastest (microsecond hits, zero network hops) and needs no extra infrastructure.

For multi-replica deployments (such as Kubernetes) that need shared public page caching across pods, configure `CacheConfig.Store` with an external `CacheStore` such as the independent [`github.com/nedpals/pbssr/cache/redis`](https://pkg.go.dev/github.com/nedpals/pbssr/cache/redis) module. Core `pbssr` has zero Redis dependencies.

#### Namespace, scoping, and policy

Set a non-empty `CacheConfig.Namespace` (no whitespace or control characters) whenever `Store != nil` to isolate apps and environments. `ResponseCache` also derives a deterministic scope from the validated bundle digest, `ArtifactIdentity` (populated automatically by `Site`), `StatusCodes`, and `MaxBytes`. Rolling deploys with different builds stay isolated automatically, while replicas on identical builds share entries regardless of local `Runtime.Revision()` numbers.

All privacy and sharing rules remain in core `pbssr`. Private, credentialed, mutating, and `KeyFunc`-rejected requests never touch `Store`. Records returned by `Store.Get` are defensively cloned and re-checked against `evaluateStore` and `CacheableResponse` before serving. Structurally invalid records (`store_invalid_record`) and policy-rejected records (`store_policy_rejected`) both bypass with an independent render, and core never rewrites a policy-rejected entry.

#### Generation checks and corrupt entries

`Store.Get` returns an opaque `CacheToken` verified atomically by `Store.Put`. In `pbssr/cache/redis`, missing namespace epoch, namespace generation, and per-key generation identifiers initialize with fresh random 32-character hex values derived from a bounded namespace counter, Redis server time, and a caller nonce, and `Put` requires every captured identifier to exist and match atomically.

- `Invalidate` rotates the per-key identifier and deletes the current scope's entry, rejecting late renders across every deployment scope in the namespace.
- `Purge` and `InvalidatePrefix` rotate the namespace identifier in constant time (conservative whole-namespace invalidation, with no `KEYS` or `SCAN`). Transparent `go-redis` retries cannot restore older identifiers.
- Generation metadata expires after `Config.KeyGenerationTTL` (default 24h, refreshed by `Get`; positive values below 1ms are rejected). Expired or evicted metadata reinitializes with new identifiers so old records miss and stale tokens are rejected.
- Corrupt entries (wrong-type keys, missing/malformed generation fields, missing/oversized/malformed payloads) are conditionally removed on detection so competing valid writes survive, and `Get` returns a repair miss token whose `Put` writes only if the entry is still absent. Superseded well-formed generations are treated as ordinary misses.

#### Active-primary guarantee, failover, and rollouts

A successful `Invalidate`, `InvalidatePrefix`, or `Purge` acknowledges the generation rotation on the active Redis primary only. That guarantee does not extend to asynchronous replication, replica reads, failover or promotion (including Sentinel and Redis Cluster), or backup/snapshot restoration, any of which can lose an acknowledged rotation and serve pre-invalidation content until entries expire.

If stale content after failover or restore is unacceptable, clear the affected cache namespace (for example deleting `pbssr:cache:{<namespace>}:*`) or switch `CacheConfig.Namespace` / `KeyPrefix` before routing traffic to the new primary. Evicting keys on the active primary cannot serve stale content, though it lowers hit rates; size `maxmemory-policy`, capacity, and `KeyGenerationTTL` accordingly.

**Mixed-version adapter rollout:** The hex-identifier Redis adapter cannot share a Redis keyspace with earlier counter-based adapter builds. Drain or replace old adapter replicas first (or cut over to a fresh `Namespace` / `KeyPrefix`), and run `Purge` on the active primary before routing traffic to the new version or rolling back to a counter-based build. Different bundle builds running the same adapter version share one namespace safely via the computed `ResponseCache` scope.

#### Timeouts, failures, and client ownership

`CacheConfig.StoreTimeout` (default `250ms`) bounds each `Store` call outside internal mutexes. On a `Store.Get` error or timeout, `ResponseCache` fails closed with an independent render rather than falling back to an incoherent local LRU. On a `Store.Put` error, the caller still receives its rendered response. `Invalidate`, `InvalidatePrefix`, and `Purge` propagate store errors to the caller.

Your Go host creates, configures (TLS, ACLs, timeouts, `maxmemory-policy`), and closes the `redis.UniversalClient`. `ResponseCache.Close()` and `Shutdown(ctx)` never purge the store or close the borrowed client.

### HTTP headers and cache diagnostics

PBSSR uses `Cache-Control: private, no-store` when neither the host nor JavaScript supplies a value. A single explicit policy passes through unchanged. If both supply different values, the [header merge rules](net-http.md#response-header-ownership) apply. PBSSR-generated error responses use `private, no-store` and `ServeShell` sets `no-store`.

`ResponseCache` applies its RFC 9111 storage checks before adding the default to the outgoing copy. A cache hit can therefore carry `private, no-store`. Conversely, an explicit `public` header can reach a CDN even when PBSSR bypasses its own cache.

A sharing restriction normally returns `BYPASS` with the rendered response. Attach `Observer: pbssr.NewSlogObserver(slog.Default())` to `pbssr.Config` to see `cache_decision` reasons such as `route_denied`, `request_credentials`, `missing_cache_partition`, `set_cookie` and `vary`. Check `isolation_decision` separately for VM selection.

## Next steps

- [Security guide](../security.md) for the full trust model and host responsibilities.
- [Runtime lifecycle, bundles, and observability](../runtime/lifecycle-and-bundles.md) for the six lifetimes and decision observer events.
- [Test Go applications and fixtures](../testing/go-tests.md) for testing cache hits, misses, and privacy isolation with `pbssrtest`.
