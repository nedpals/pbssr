# Limits, deadlines, and HTTP errors

PBSSR applies consistent validation rules across all configuration structs, enforces bounded HTTP I/O on SSR requests and responses, and maps pre-commit and post-commit errors identically across `pbssr.Handler`, `pbssr.Site`, and `pbssr/pocketbase`.

## Configuration defaults and sentinels

Exact field defaults live beside each struct declaration in GoDoc:

- [`pbssr.Config`](https://pkg.go.dev/github.com/nedpals/pbssr#Config): HTTP request/response header and body byte limits (`MaxRequestBodyBytes`, `MaxRequestHeaderBytes`, `MaxResponseBodyBytes`, `MaxResponseHeaderBytes`), `TrustedProxy`, `Observer`.
- [`runtime.Config`](https://pkg.go.dev/github.com/nedpals/pbssr/runtime#Config) sets `Execution`, timeouts, concurrency, async work and timer limits.
- [`runtime.PoolConfig`](https://pkg.go.dev/github.com/nedpals/pbssr/runtime#PoolConfig) sets `MaxIdle`, `MaxRunsPerVM`, `MaxIdleTime`, `DisableGlobalCleanup` and `Warmup`.
- [`fetch.Config`](https://pkg.go.dev/github.com/nedpals/pbssr/fetch#Config): `MaxFetchCount`, `MaxConcurrentFetches`, `MaxRequestBodyBytes`, `MaxFetchResponseBytes`, `MaxTotalFetchBytes`, and permission callbacks.
- [`pbssr.SiteConfig`](https://pkg.go.dev/github.com/nedpals/pbssr#SiteConfig), [`pbssr.CacheConfig`](https://pkg.go.dev/github.com/nedpals/pbssr#CacheConfig) and [`email.Config`](https://pkg.go.dev/github.com/nedpals/pbssr/email#Config) cover Site admission, cache bounds and email concurrency.

All limit fields share one validation contract:

- **`0`** selects the documented safe default (note one cross-layer default: standalone `runtime.New` / `pbssr.New` treats `AcquireTimeout: 0` as immediate fail-fast, whereas `pbssr.NewSite` and `pocketbase.RegisterSite` default zero `AcquireTimeout` to `2s`).
- **`> 0`** sets an explicit bound.
- **`< 0`** fails `ValidateConfig()`, `Validate(ctx)`, and `NewSite` with an error wrapping `runtime.ErrInvalidConfig` (aliased as `pbssr.ErrInvalidConfig`) unless the field explicitly supports a named sentinel:
  - `runtime.NoTimeout` (`-1`, aliased as `pbssr.NoTimeout`): disables `RenderTimeout` or `MaxIdleTime`.
  - `runtime.Unlimited` (`-1`, aliased as `pbssr.Unlimited`) disables `MaxConcurrent`, `PoolConfig.MaxRunsPerVM`, Fetch count or byte limits, or HTTP request or response byte limits.
  - `runtime.FailFast` (`-1`, aliased as `pbssr.FailFast`): selects immediate `ErrBusy` failure on `SiteConfig` where `0` means `2s`.
- `PoolConfig.MaxIdle`, `PoolConfig.Warmup`, `MaxPendingAsync`, `MaxAsyncWorkers`, `MaxPendingTimers`, `MaxTimerTicks` and `CacheConfig` limits reject negative values.

`Normalized()` fills only zero defaults and preserves explicit bounds, sentinels, and invalid negative values so validation reports misconfiguration rather than silently replacing negative numbers with defaults.

## SSR HTTP I/O limits

- **Header limits:** `MaxRequestHeaderBytes` (default `64 KiB`) applies separately to `req.Header`, `RequestHeaders`, and `SubrequestHeaders`, checked before cache lookup or VM execution (`Site` also checks the resulting set when adding `Content-Type`). Each field counts its name and value bytes plus 4 bytes for separator and CRLF; repeated values count separately. `MaxResponseHeaderBytes` (default `64 KiB`) counts frontend headers before filtering or merging, including separate `Set-Cookie` values.
- **Request bodies:** `GET` and `HEAD` skip request body reading. Other supported methods reject an oversized `Content-Length` upfront and enforce `MaxRequestBodyBytes` (default `1 MiB`) while buffering, probing at most one byte past the limit (which never reaches JS) and closing the request body on rejection or read failure. Root `MaxRequestBodyBytes` also supplies the fallback for `Fetch.MaxRequestBodyBytes` when unset.
- **Response bodies:** Buffered responses check `ReadableStream` chunks against `MaxResponseBodyBytes` (default `8 MiB`) before accumulating them. Streaming responses (`ServeFetch`) check each chunk before writing/flushing and attempt to cancel the reader on overflow. `HEAD` and bodyless statuses (`204`, `205`, `304`) skip draining the body.

## Host deadlines, memory, and admission

Always configure HTTP server timeouts and header caps (or reverse-proxy equivalents) on your Go server:

```go
srv := &http.Server{
	Addr:              ":8080",
	Handler:           site,
	MaxHeaderBytes:    1 << 20,
	ReadHeaderTimeout: 5 * time.Second,
	ReadTimeout:       10 * time.Second,
	WriteTimeout:      15 * time.Second,
	IdleTimeout:       60 * time.Second,
}
```

- **End-to-end deadlines:** Go parses request headers before PBSSR runs, and PBSSR reads incoming request bodies before acquiring a render slot or starting `RenderTimeout`. `ReadTimeout` and proxy ingress limits must bound slow or concurrent uploads. `WriteTimeout` must cover writing buffered responses or the expected duration of streamed responses (for long streams, manage per-request write deadlines with `http.ResponseController` or a proxy timeout).
- **Not a Go heap quota:** Byte budgets bound supported I/O and work rather than total Go heap memory. Compiled programs, source maps, VM heaps, response objects, and temporary buffers share the Go process heap: for example, an 8 MiB buffered SSR response allocates roughly 24 MiB of temporary Go memory, and a 32 MiB Fetch budget can allocate several times that across copies. Size container memory, `MaxConcurrent`, and proxy admission for the entire process.
- **Process-wide admission:** `MaxConcurrent` and `AcquireTimeout` bound one renderer/site. When hosting multiple sites or combining SSR with other heavy routes, enforce process-wide concurrency caps in your HTTP server, reverse proxy, or middleware. See the [runtime performance baseline](../../reports/performance/runtime-baseline.md#consumer-resource-limits) for local resource measurements.

## Executing renders directly (`Fetch` and `ServeFetch`)

Use `Renderer.Fetch` when inspecting status/headers or wrapping in `ResponseCache`, and `Renderer.ServeFetch` to flush `ReadableStream` chunks incrementally:

```go
res, err := renderer.Fetch(req, pbssr.FetchOptions{
	Origin:            "https://example.com",
	Context:           map[string]any{"template": htmlTemplate},
	RequestHeaders:    selectedClientHeaders,
	SubrequestHeaders: forwardAuthHeaders,
})
if err != nil {
	return err
}
defer res.Body.Close()

// Incremental streaming (for example React 19 renderToReadableStream):
err = renderer.ServeFetch(w, req, pbssr.FetchOptions{
	Origin:  "https://example.com",
	Context: map[string]any{"template": htmlTemplate},
})
```

## Sentinel errors and stats

Inspect errors with `errors.Is`:

- `pbssr.ErrInvalidConfig`: invalid or negative configuration bound.
- `pbssr.ErrBundleNotFound`: missing bundle file or FS path.
- `pbssr.ErrBundleTooLarge`: bundle exceeds the 16 MiB cap.
- `pbssr.ErrBusy`: all `MaxConcurrent` slots are full and `AcquireTimeout` elapsed.
- `pbssr.ErrClosed`: renderer or runtime has been closed.
- `pbssr.ErrRequestBodyTooLarge`, `pbssr.ErrRequestHeadersTooLarge`, `pbssr.ErrResponseBodyTooLarge`, `pbssr.ErrResponseHeadersTooLarge`: SSR HTTP I/O limit exceeded.
- `pbssr.ErrFetchLimitExceeded`: render exceeded `MaxFetchCount`.
- `pbssr.ErrInvalidProxyOrigin`: trusted proxy sent missing, conflicting, or unapproved origin headers.
- `pbssr.ErrUnsupportedCapability`: manifest `requires` could not be satisfied.
- `runtime.ErrTimerTickLimit`: execution exceeded `MaxTimerTicks`.

Call `renderer.Stats()` (or `rt.Stats()`) to inspect `ActiveRenders`, `IdleVMs`, `TotalRenders`, `VMCreations`, `VMRecycles`, `VMEvictions`, and `BundleReloads`.

## HTTP error, commitment, and fallback contract

`pbssr.Handler`, `pbssr.Site`, and `pocketbase.Handler` share one error-to-status mapping and fallback policy. Public HTTP error bodies are generic and redacted; diagnostic errors remain available to `OnError` and `Observer`. Buffered adapters validate JS response status, headers, and body before committing. Streaming commits status and headers before the first chunk and reports subsequent errors without writing a second response.

| Condition | HTTP result (pre-commit) | Fallback allowed? |
| --- | --- | --- |
| Response already committed or stream started | Preserve status and bytes already sent; report via `OnError` and `Observer` | Never |
| `ErrInvalidProxyOrigin` | `400 Bad Request` + `Cache-Control: private, no-store` | Never |
| `ErrRequestHeadersTooLarge` | `431 Request Header Fields Too Large` + `Cache-Control: private, no-store` | Never |
| `ErrRequestBodyTooLarge` | `413 Request Entity Too Large` | Never |
| Client canceled (`context.Canceled` with canceled request context) | Report via `OnError` and `Observer`; write nothing | Never |
| Private artifact path, disallowed method, or `Options` error | Routing status or redacted mapped error | Never |
| `ErrBusy` | `503 Service Unavailable` + `Retry-After: 1` (unless host set `Retry-After`) | Yes, if configured |
| `ErrClosed`, `ErrBundleNotFound`, `fs.ErrNotExist` | `503 Service Unavailable` | Yes, if configured |
| `context.DeadlineExceeded` | `504 Gateway Timeout` | Yes, if configured |
| `ErrResponseBodyTooLarge`, `ErrResponseHeadersTooLarge` | `502 Bad Gateway` | Yes, if configured |
| Other execution or invalid JS response error | `500 Internal Server Error` (redacted) | Yes, if configured |
| Valid app response (`200` HTML/JSON/text/XML, `204`, `303`, `304`, `404`, `500`, cookies, repeated headers) | Preserve status, headers, cookies, and bodyless rules | Only buffered `5xx` when `FallbackOn5xx: true`; never `2xx` |
| Stream fails after headers commit | Abort and report; cancel stream reader; clean up VM and generation | Never |
