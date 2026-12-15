package pbssr

import (
	"errors"
	"io/fs"
	"net/http"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/fetch"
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
var ErrRequestHeadersTooLarge = errors.New("pbssr: request headers too large")

// ErrResponseHeadersTooLarge indicates that frontend SSR response headers exceeded MaxResponseHeaderBytes.
var ErrResponseHeadersTooLarge = errors.New("pbssr: response headers too large")

// ErrFetchLimitExceeded is returned when an SSR render exceeds MaxFetchCount subrequests.
var ErrFetchLimitExceeded = fetch.ErrFetchLimitExceeded

// Config configures a reusable Goja SSR Renderer.
// Nonzero runtime settings and Fetch limits override corresponding flat fields.
// Setting a nested Handler, Transport, AllowFetch, AllowOutboundFetch or
// AllowJSCredentials selects all five together. No flat grants carry over.
// DisableOutboundFetch and runtime flags combine with OR. A non-nil Runtime.Modules replaces Modules.
// Runtime.Bundle wins as a unit, including its reload policy. Otherwise any
// runtime source (bytes, FS, path or build directory) selects the nested
// source fields together. See DOCS.md for Site defaults and body limits.
type Config struct {
	Runtime runtime.Config
	Fetch   fetch.Config

	// BuildDir defaults BundlePath to BuildDir/server/entry-server.cjs.
	BuildDir string
	// BundlePath is the path to the compiled SSR bundle (e.g. dist/server/entry-server.cjs).
	// When BundleFS is set, BundlePath is read from BundleFS instead of the OS filesystem.
	BundlePath string
	// BundleFS optionally provides an fs.FS (such as embed.FS) from which BundlePath is read.
	BundleFS fs.FS
	// BundleBytes optionally supplies an in-memory SSR bundle directly, bypassing disk/FS reads.
	BundleBytes []byte
	// BundleName is the virtual filename used in stack traces when BundleBytes is set.
	// Defaults to "entry-server.cjs".
	BundleName string
	// FixedBundle keeps the first successfully compiled bundle for the life of the renderer.
	FixedBundle bool
	// GlobalName is the global object name exposed by the SSR bundle. Defaults to "__PB_SSR__".
	GlobalName string
	// Handler handles same-origin HTTP requests issued via fetch() during SSR.
	Handler http.Handler
	// TrustedProxy allows a configured direct peer to select an allowed origin
	// when the host hasn't supplied one. A nil policy ignores proxy headers.
	TrustedProxy *TrustedProxyPolicy
	// AllowFetch grants access to specific in-process routes and methods. The
	// callback should treat the request as read-only. A nil policy denies dispatch.
	AllowFetch func(*http.Request) bool
	// AllowJSCredentials allows JS to supply Cookie, Cookie2 and Authorization on in-process requests.
	// False by default so SSR credentials come only from the host request.
	AllowJSCredentials bool
	// Transport is a trusted RoundTripper for permitted outbound requests. A custom
	// transport owns connection, proxy, TLS and credential handling. The default
	// transport connects directly and blocks special-use addresses at dial time.
	Transport http.RoundTripper
	// DisableOutboundFetch disables all cross-origin fetch() requests when true.
	DisableOutboundFetch bool
	// AllowOutboundFetch grants access to specific outbound destinations on each hop.
	// The callback should treat the request as read-only. A nil policy denies outbound requests.
	AllowOutboundFetch func(*http.Request) bool
	// RenderTimeout adds a deadline to each render. Zero defaults to 3s; negative disables the extra timeout.
	RenderTimeout time.Duration
	// MaxConcurrent limits concurrent renders. Zero defaults to max(2, min(8, GOMAXPROCS)); negative is unlimited.
	MaxConcurrent int
	// AcquireTimeout waits up to this duration for a render slot before returning ErrBusy.
	// Zero rejects immediately for New, and defaults to 2s for NewSite and pocketbase.RegisterSite.
	// Negative values always reject immediately when all slots are busy.
	AcquireTimeout time.Duration
	// PoolSize sets the maximum number of idle initialized VMs retained across requests.
	// Zero defaults to MaxConcurrent (or max(2, GOMAXPROCS) if MaxConcurrent < 0).
	PoolSize int
	// MaxRendersPerVM recycles a pooled VM after serving this many renders to bound JS heap growth.
	// Zero defaults to 500; negative disables render-count recycling.
	MaxRendersPerVM int
	// MaxIdleTime discards idle pooled VMs that have sat unused longer than this duration.
	// Zero defaults to 5m; negative disables idle eviction.
	MaxIdleTime time.Duration
	// MaxFetchResponseBytes limits buffered bytes per subresponse. Zero defaults to 8 MiB; negative is unlimited.
	MaxFetchResponseBytes int
	// MaxFetchCount limits fetch() calls per render.
	// Zero defaults to 32; negative is unlimited.
	MaxFetchCount int
	// MaxConcurrentFetches limits active fetch() calls per run. Zero defaults to 4; negative is unlimited.
	MaxConcurrentFetches int
	// MaxTotalFetchBytes limits combined Fetch request and response bodies per run.
	// Zero defaults to 32 MiB; negative is unlimited.
	MaxTotalFetchBytes int64
	// MaxRequestBodyBytes limits incoming Fetch()/ServeFetch() bodies and defaults Fetch.MaxRequestBodyBytes.
	// Zero defaults to 1 MiB. Negative disables the limit.
	MaxRequestBodyBytes int64
	// MaxRequestHeaderBytes limits each set of parsed or host-selected SSR request headers.
	// Zero defaults to 64 KiB. Negative disables the limit.
	MaxRequestHeaderBytes int64
	// MaxResponseBodyBytes limits response body bytes returned from Fetch()/ServeFetch().
	// Zero defaults to 8 MiB; negative is unlimited.
	MaxResponseBodyBytes int64
	// MaxResponseHeaderBytes limits frontend SSR headers before merging with host headers.
	// Zero defaults to 64 KiB. Negative disables the limit.
	MaxResponseHeaderBytes int64
	// MaxPendingAsync bounds unsettled tasks per run. Nonpositive defaults to 32.
	MaxPendingAsync int
	// MaxAsyncWorkers bounds workers across this runtime, including canceled
	// work until it exits. Nonpositive defaults to 256.
	MaxAsyncWorkers int
	// MaxPendingTimers bounds queued zero-delay timers. Nonpositive defaults to 4096.
	MaxPendingTimers int
	// MaxTimerTicks limits zero-delay timer ticks drained while awaiting a render promise.
	// Zero defaults to 4096.
	MaxTimerTicks int
	// ExposeWindow aliases globalThis.window to globalThis for legacy browser-assumed bundles.
	// False by default so universal frameworks detect SSR via `typeof window === 'undefined'`.
	ExposeWindow bool
	// DisableGlobalCleanup skips deleting own properties added to globalThis during a render
	// when returning a VM to the pool. False by default so stray global writes do not leak.
	DisableGlobalCleanup bool
	// Modules are optional extra bolt-on runtime modules appended after the Web Fetch module.
	Modules []runtime.Module
	// OnInitVM is called after Web APIs are installed and before the SSR bundle executes.
	// Callers can attach custom Go bindings (for example PocketBase jsvm bindings) here.
	OnInitVM func(*goja.Runtime) error
	// Logger receives console output from the JS runtime if non-nil.
	Logger func(level string, args ...any)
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
