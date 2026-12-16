# Configure `fetch()` and canonical origins

JavaScript `fetch()` inside Goja starts denied for both in-process and outbound requests. Grant only the routes and external destinations your bundle needs, and configure a canonical origin so request URLs, relative fetches, and cache keys stay deterministic. See [GoDoc for `pbssr/fetch`](https://pkg.go.dev/github.com/nedpals/pbssr/fetch) for struct fields and default limits.

## In-process and outbound Fetch policies

```mermaid
flowchart TD
    Call["JS calls fetch(url)"] --> Resolve["Resolve & normalize URL against canonical Origin"]
    Resolve --> SameOrigin{"Matches canonical Origin (or http://127.0.0.1 init)?"}

    SameOrigin -- "Yes (in-process)" --> InProcCheck{"Handler set AND AllowFetch(req) == true?"}
    InProcCheck -- "No" --> DenyIn["Reject Promise (default deny)"]
    InProcCheck -- "Yes" --> InProcRun["Dispatch in-process to Go http.Handler (zero TCP; host auth runs)"]

    SameOrigin -- "No (outbound)" --> OutDisabled{"DisableOutboundFetch == true?"}
    OutDisabled -- "Yes" --> DenyOut["Reject Promise"]
    OutDisabled -- "No" --> OutCheck{"AllowOutboundFetch(req) == true?"}
    OutCheck -- "No" --> DenyOut
    OutCheck -- "Yes" --> Transport["Custom Transport OR built-in transport (dial-time IP check)"]
```

Configure Fetch dispatch on `pbssr.Config.Fetch` (`fetch.Config`):

```go
renderer := pbssr.New(pbssr.Config{
	Fetch: fetch.Config{
		Handler: apiMux,
		AllowFetch: func(r *http.Request) bool {
			return r.Method == http.MethodGet && r.URL.Path == "/api/posts"
		},
		AllowOutboundFetch: func(r *http.Request) bool {
			return r.Method == http.MethodGet &&
				r.URL.Scheme == "https" && r.URL.Host == "api.cms.example" && r.URL.Path == "/posts"
		},
	},
})
```

### In-process route grants (`AllowFetch` and `AllowRoutes`)

In-process dispatch requires both a handler (`Fetch.Handler`, `SiteConfig.Handler`, or per-call `FetchOptions.Handler`) and an `AllowFetch` grant on the configured origin (or on the in-memory `http://127.0.0.1` origin during pre-request bundle initialization).

For reusable route allowlists, use `fetch.AllowRoutes`:

```go
allow, err := fetch.AllowRoutes("GET /api/site/info", "GET /api/site/issues/{slug}")
```

`AllowRoutes` rules:

- Patterns use uppercase ASCII HTTP methods and exact paths. A named ASCII identifier in braces (`{slug}`) matches one nonempty path segment.
- Trailing slashes are significant, and `GET` does not grant `HEAD`. Invalid patterns return a construction error.
- The matcher rejects malformed or ambiguous paths, any `RawPath`, percent signs in decoded paths, and inconsistent `RequestURI` metadata. These checks are stricter than general Fetch URL validation and can reject valid percent-encoded paths.
- Query strings are ignored by `AllowRoutes`; wrap it with your own predicate if query parameters must be restricted.

A route grant only permits dispatch. Your Go handler still owns authentication, authorization, tenant scoping, and CSRF checks. PBSSR's `Site` and `Handler` adapters check `pbssr.IsSubrequest(r)` to prevent recursive SSR; custom page handlers calling `Renderer.Fetch` directly should check `pbssr.IsSubrequest(r)` as well.

### Outbound destinations and custom transports

Set `AllowOutboundFetch` to allow specific HTTP(S) destinations. Setting `DisableOutboundFetch: true` overrides `AllowOutboundFetch` and blocks all cross-origin requests.

The built-in outbound transport:

- Resolves DNS when opening each connection, rejects special-use addresses (including IPv4-mapped equivalents), and connects only to checked IP addresses.
- Rejects a DNS answer set if it mixes eligible and blocked addresses.
- Connects directly, ignores environment proxies and mutable Go default transport hooks, and enforces standard TLS certificate verification for the URL hostname.
- Rejects URL userinfo (`user:pass@host`) and attaches no cookie jar or ambient credentials.

Treat a custom `Fetch.Transport` (`http.RoundTripper`) as trusted Go code. PBSSR still runs `AllowOutboundFetch` before calling `RoundTrip`, while the custom transport owns connection-level filtering, proxy behavior, TLS verification, credentials, and keeping each `RoundTrip` to one hop.

### Target normalization, headers, and redirects

- Policy callbacks receive the resolved HTTP(S) URL with a lowercase hostname, default ports removed, and fragments stripped. Use ASCII DNS names (Punycode for international domains) or IP literals. Trailing DNS dots are significant for origin matching. Ambiguous authorities, escaped path separators, and ambiguous path segments are rejected before dispatch.
- Use `FetchOptions.RequestHeaders` to choose which incoming headers JavaScript can see on `request.headers`.
- Use `FetchOptions.SubrequestHeaders` to forward host-selected headers to in-process handlers only. Host-selected headers take precedence over headers set by JavaScript. `AllowJSCredentials: true` is a separate opt-in when a trusted bundle intentionally supplies `Cookie`, `Cookie2`, or `Authorization` on permitted in-process requests.
- PBSSR checks the method and destination policy on every followed redirect, up to 5 redirects. Changing origin strips host-selected headers, context values, and JS headers other than retained body metadata; redirecting back to the original origin does not restore them. Check where redirects may replay request bodies in your route and destination policies.

## Canonical origin and trusted proxies

Configure the canonical public origin explicitly through `SiteConfig.Origin`, `HandlerOptions.Origin`, or per-request `FetchOptions.Origin`. Precedence order:

1. Per-request `FetchOptions.Origin`
2. `SiteConfig.Origin` or `HandlerOptions.Origin`
3. PocketBase's Application URL scheme and authority (in `pbssr/pocketbase`; a path is allowed, while userinfo, queries, and fragments are rejected)
4. `Config.TrustedProxy` (when configured and the request arrives from an allowed peer IP)
5. Local fallback `http://127.0.0.1`

PBSSR validates and normalizes the chosen origin before cache lookup or rendering and uses it for `request.url`, `location`, relative `fetch()` targets, and cache keys. Origins must use `http` or `https` with an unambiguous authority and an optional trailing slash. Incoming `Host`, request URL authority, TLS state, and forwarding headers are ignored unless `TrustedProxy` is configured.

When a directly connected reverse proxy routes multiple hostnames into one process without a fixed site origin, configure `Config.TrustedProxy`:

```go
proxy, err := pbssr.NewTrustedProxyPolicy(
	[]netip.Addr{netip.MustParseAddr("192.0.2.10")},
	[]string{"https://www.example.com", "https://docs.example.com"},
)
if err != nil {
	return err
}
renderer := pbssr.New(pbssr.Config{TrustedProxy: proxy})
```

`TrustedProxy` rules:

- Leave `Request.RemoteAddr` set to the real socket peer address. The policy matches exact peer IPs (treating IPv4-mapped IPv6 addresses as IPv4). Requests from unlisted peers fall back to `http://127.0.0.1` when no static origin is configured.
- The trusted edge proxy must overwrite `X-Forwarded-Host` and `X-Forwarded-Proto` with one authority and one HTTP(S) scheme from its own routing, and strip `Forwarded` and `X-Forwarded-Port`. Place non-default ports in `X-Forwarded-Host`. PBSSR ignores client-IP headers such as `X-Forwarded-For`.
- Missing, repeated, conflicting, malformed, or unapproved origin headers from a trusted peer return `pbssr.ErrInvalidProxyOrigin` before cache lookup or rendering. `Site` and `Handler` respond with HTTP `400`, `Cache-Control: private, no-store`, and no fallback.
- `TrustedProxy` only resolves the origin; `AllowFetch`, host handler authorization, and `SubrequestHeaders` remain separate.

## Fetch budgets

Per-run Fetch budgets (`MaxFetchCount`, `MaxConcurrentFetches`, `MaxRequestBodyBytes`, `MaxFetchResponseBytes`, `MaxTotalFetchBytes`) default to documented values in [GoDoc `fetch.Config`](https://pkg.go.dev/github.com/nedpals/pbssr/fetch#Config) (`32` attempts, `4` concurrent calls, `1 MiB` request body, `8 MiB` response body, `32 MiB` combined bodies per run). Zero uses the default, `runtime.Unlimited` (`-1`) disables an individual limit, and other negative values fail `ValidateConfig()`.

How charges and caps are enforced:

- Every JS `fetch()` attempt counts toward `MaxFetchCount`, including denied attempts. Admission runs before reading an upload stream. Redirects reuse the active call's concurrency slot. Runtime worker limits (`MaxPendingAsync`, `MaxAsyncWorkers`) apply independently, and an aborted fetch keeps its worker slot until the Go worker exits.
- All calls in a render share one `MaxTotalFetchBytes` budget. Request bodies are charged during serialization (including multipart framing, stream chunks, and retained bodies replayed on redirects). Response bodies are charged as handlers write or transports read them, including intermediate redirect responses. Failed fetches do not refund bytes already charged. Headers, wire framing, and the outer SSR request/response sit outside this total.
- Transport reads reserve up to 32 KiB per read and return unused capacity immediately. A reader may probe one byte past the cap to detect EOF without delivering that byte; overflow rejects the fetch and cancels I/O. Custom handlers and transports must honor context cancellation.
- Byte budgets cap supported I/O rather than acting as a hard Go heap quota; an exact 8 MiB buffered response allocates roughly 24 MiB of temporary Go memory. See [limits, deadlines, and HTTP errors](../runtime/limits-and-errors.md) and the [runtime performance baseline](../../reports/performance/runtime-baseline.md#consumer-resource-limits).

## Testing Fetch policies

Use `github.com/nedpals/pbssr/fetch/fetchtest` to test real Goja `fetch()` calls, redirects, credentials, budgets, and cancellation with deterministic channel barriers and zero live network traffic. See [Fetch helpers in the Go testing guide](../testing/go-tests.md#fetch-helpers-fetchfetchtest).
