package pbssr

import (
	"net/http"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/internal/httpcontract"
	"github.com/nedpals/playground/pbssr/runtime"
)

const (
	defaultMaxRequestBodyBytes  int64 = 1 << 20  // 1 MiB
	defaultMaxResponseBodyBytes int64 = 8 << 20  // 8 MiB
	defaultMaxHeaderBytes       int64 = 64 << 10 // 64 KiB
)

// ErrBundleNotFound is returned when the configured SSR bundle file does not exist on disk or in BundleFS.
var ErrBundleNotFound = runtime.ErrBundleNotFound

// ErrBundleTooLarge indicates that the SSR bundle exceeds 16 MiB.
var ErrBundleTooLarge = runtime.ErrBundleTooLarge

// ErrBusy indicates that all configured render slots are in use.
var ErrBusy = runtime.ErrBusy

// ErrClosed is returned when Fetch, ServeFetch, Validate, or Warmup is called on a closed Renderer.
var ErrClosed = runtime.ErrClosed

// ErrRequestBodyTooLarge is returned when an incoming HTTP request body exceeds MaxRequestBodyBytes.
var ErrRequestBodyTooLarge = fetch.ErrRequestBodyTooLarge

// ErrResponseBodyTooLarge is returned when an SSR response body exceeds MaxResponseBodyBytes.
var ErrResponseBodyTooLarge = fetch.ErrResponseBodyTooLarge

// ErrRequestHeadersTooLarge indicates that parsed or host-selected SSR request headers exceeded MaxRequestHeaderBytes.
var ErrRequestHeadersTooLarge = httpcontract.ErrRequestHeadersTooLarge

// ErrResponseHeadersTooLarge indicates that frontend SSR response headers exceeded MaxResponseHeaderBytes.
var ErrResponseHeadersTooLarge = httpcontract.ErrResponseHeadersTooLarge

// ErrFetchLimitExceeded is returned when an SSR render exceeds MaxFetchCount subrequests.
var ErrFetchLimitExceeded = fetch.ErrFetchLimitExceeded

// Config configures a reusable Goja SSR Renderer.
// Runtime configures the Goja pool and bundle source, and Fetch configures
// subrequest dispatch. Root HTTP byte limits apply to incoming renders and
// responses. Observer receives structured decision events across isolation,
// fetch, and runtime lifecycle domains unless a nested subsystem observer
// overrides it.
type Config struct {
	// Execution defaults to Fresh(). Set it here or on Runtime, never both.
	Execution Execution
	// Runtime sets the bundle source, Goja pool, modules, and execution limits.
	Runtime runtime.Config
	// Fetch sets the in-process and outbound JavaScript Fetch capabilities.
	Fetch fetch.Config
	// TrustedProxy allows a configured direct peer to select an allowed origin
	// when the host hasn't supplied one. A nil policy ignores proxy headers.
	TrustedProxy *TrustedProxyPolicy
	// MaxRequestBodyBytes limits incoming Fetch()/ServeFetch() bodies and defaults Fetch.MaxRequestBodyBytes.
	// Zero defaults to 1 MiB. Set Unlimited (-1) to disable; other negative values fail validation.
	MaxRequestBodyBytes int64
	// MaxRequestHeaderBytes limits each set of parsed or host-selected SSR request headers.
	// Zero defaults to 64 KiB. Set Unlimited (-1) to disable; other negative values fail validation.
	MaxRequestHeaderBytes int64
	// MaxResponseBodyBytes limits response body bytes returned from Fetch()/ServeFetch().
	// Zero defaults to 8 MiB. Set Unlimited (-1) to disable; other negative values fail validation.
	MaxResponseBodyBytes int64
	// MaxResponseHeaderBytes limits frontend SSR headers before merging with host headers.
	// Zero defaults to 64 KiB. Set Unlimited (-1) to disable; other negative values fail validation.
	MaxResponseHeaderBytes int64
	// Observer receives structured decision events across isolation, fetch, and
	// runtime lifecycle domains outside internal locks.
	Observer DecisionObserver
}

// Stats reports runtime counters and pool state for a Renderer.
type Stats = runtime.Stats

// IsSubrequest reports whether r originated from an in-memory fetch() call during SSR.
func IsSubrequest(r *http.Request) bool {
	return fetch.IsSubrequest(r)
}
