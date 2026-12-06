package pbssr

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dop251/goja"
)

const (
	defaultRenderTimeout               = 3 * time.Second
	defaultMaxRendersPerVM             = 500
	defaultMaxIdleTime                 = 5 * time.Minute
	defaultMaxFetchCount               = 32
	defaultMaxFetchResponseBytes       = 8 << 20 // 8 MiB
	defaultMaxRequestBodyBytes   int64 = 1 << 20 // 1 MiB
	defaultMaxResponseBodyBytes  int64 = 8 << 20 // 8 MiB
	defaultMaxTimerTicks               = 4096
)

// ErrBundleNotFound is returned when the configured SSR bundle file does not exist on disk or in BundleFS.
var ErrBundleNotFound = errors.New("pbssr: SSR bundle not found")

// ErrBusy indicates that all configured render slots are in use.
var ErrBusy = errors.New("pbssr: render capacity exhausted")

// ErrClosed is returned when Fetch, ServeFetch, or Warmup is called on a closed Renderer.
var ErrClosed = errors.New("pbssr: renderer is closed")

// ErrRequestBodyTooLarge is returned when an incoming HTTP request body exceeds MaxRequestBodyBytes.
var ErrRequestBodyTooLarge = errors.New("pbssr: request body too large")

// ErrResponseBodyTooLarge is returned when an SSR response body exceeds MaxResponseBodyBytes.
var ErrResponseBodyTooLarge = errors.New("pbssr: response body too large")

// ErrFetchLimitExceeded is returned when an SSR render exceeds MaxFetchCount subrequests.
var ErrFetchLimitExceeded = errors.New("pbssr: fetch subrequest limit exceeded")

// Config configures a reusable Goja SSR Renderer.
type Config struct {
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
	// AllowFetch optionally restricts in-process subrequests before they reach the handler.
	AllowFetch func(*http.Request) bool
	// AllowJSCredentials allows Cookie and Authorization headers supplied by JavaScript in fetch().
	// False by default so SSR credentials come only from the host request.
	AllowJSCredentials bool
	// Transport is used for cross-origin http/https fetch() requests.
	// When nil, pbssr uses a shared default http.Transport whose dialer rejects non-public IPs
	// (loopback, private RFC1918/ULA, link-local, multicast, unspecified) to prevent SSRF.
	Transport http.RoundTripper
	// DisableOutboundFetch disables all cross-origin fetch() requests when true.
	DisableOutboundFetch bool
	// AllowOutboundFetch optionally restricts cross-origin outbound fetch() requests.
	AllowOutboundFetch func(*http.Request) bool
	// RenderTimeout adds a deadline to each render. Zero defaults to 3s; negative disables the extra timeout.
	RenderTimeout time.Duration
	// MaxConcurrent limits concurrent renders. Zero defaults to max(2, min(8, GOMAXPROCS)); negative is unlimited.
	MaxConcurrent int
	// AcquireTimeout optionally waits up to this duration for a render slot before returning ErrBusy.
	// Zero rejects immediately when all slots are busy.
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
	// MaxFetchCount limits the number of in-process fetch() subrequests per render.
	// Zero defaults to 32; negative is unlimited.
	MaxFetchCount int
	// MaxRequestBodyBytes limits incoming request body bytes buffered for Fetch()/ServeFetch().
	// Zero defaults to 1 MiB. Negative disables the limit.
	MaxRequestBodyBytes int64
	// MaxResponseBodyBytes limits response body bytes returned from Fetch()/ServeFetch().
	// Zero defaults to 8 MiB; negative is unlimited.
	MaxResponseBodyBytes int64
	// MaxTimerTicks limits zero-delay timer ticks drained while awaiting a render promise.
	// Zero defaults to 4096.
	MaxTimerTicks int
	// ExposeWindow aliases globalThis.window to globalThis for legacy browser-assumed bundles.
	// False by default so universal frameworks detect SSR via `typeof window === 'undefined'`.
	ExposeWindow bool
	// DisableGlobalCleanup skips deleting own properties added to globalThis during a render
	// when returning a VM to the pool. False by default so stray global writes do not leak.
	DisableGlobalCleanup bool
	// OnInitVM is called after Web APIs are installed and before the SSR bundle executes.
	// Callers can attach custom Go bindings (for example PocketBase jsvm bindings) here.
	OnInitVM func(*goja.Runtime) error
	// Logger receives console output from the JS runtime if non-nil.
	Logger func(level string, args ...any)
}

// Stats reports runtime counters and pool state for a Renderer.
type Stats struct {
	ActiveRenders int64
	IdleVMs       int
	TotalRenders  int64
	VMCreations   int64
	VMRecycles    int64
	VMEvictions   int64
	BundleReloads int64
}

type timerEntry struct {
	fn   goja.Callable
	args []goja.Value
}

type vmContext struct {
	vm                    *goja.Runtime
	start                 time.Time
	location              *url.URL
	handler               http.Handler
	request               context.Context
	subCtx                context.Context
	cancelSubs            context.CancelFunc
	reqHeaders            http.Header
	allowFetch            func(*http.Request) bool
	allowJSCredentials    bool
	transport             http.RoundTripper
	disableOutboundFetch  bool
	allowOutboundFetch    func(*http.Request) bool
	maxFetchResponseBytes int
	maxFetchCount         int
	maxRequestBodyBytes   int64
	fetchCount            int
	maxTimerTicks         int
	exposeWindow          bool
	disableGlobalCleanup  bool
	logger                func(level string, args ...any)

	asyncDone       chan func()
	pendingAsync    int
	asyncCleanups   []func()
	nextTimerID     int64
	zeroTimers      []int64
	timers          map[int64]timerEntry
	localStorage    map[string]string
	sessionStorage  map[string]string
	baselineGlobals map[string]struct{}
}

func newVMContext(vm *goja.Runtime, cfg Config) *vmContext {
	defaultURL, _ := url.Parse("http://127.0.0.1/")
	maxTicks := cfg.MaxTimerTicks
	if maxTicks <= 0 {
		maxTicks = defaultMaxTimerTicks
	}
	maxReqBytes := cfg.MaxRequestBodyBytes
	if maxReqBytes == 0 {
		maxReqBytes = defaultMaxRequestBodyBytes
	}
	transport := cfg.Transport
	if transport == nil {
		transport = defaultOutboundTransport
	}
	return &vmContext{
		vm:                    vm,
		start:                 time.Now(),
		location:              defaultURL,
		logger:                cfg.Logger,
		allowFetch:            cfg.AllowFetch,
		allowJSCredentials:    cfg.AllowJSCredentials,
		transport:             transport,
		disableOutboundFetch:  cfg.DisableOutboundFetch,
		allowOutboundFetch:    cfg.AllowOutboundFetch,
		maxFetchResponseBytes: cfg.MaxFetchResponseBytes,
		maxFetchCount:         cfg.MaxFetchCount,
		maxRequestBodyBytes:   maxReqBytes,
		maxTimerTicks:         maxTicks,
		exposeWindow:          cfg.ExposeWindow,
		disableGlobalCleanup:  cfg.DisableGlobalCleanup,
		timers:                make(map[int64]timerEntry),
		localStorage:          make(map[string]string),
		sessionStorage:        make(map[string]string),
	}
}

func (c *vmContext) snapshotGlobals() {
	if c.disableGlobalCleanup || c.vm == nil {
		return
	}
	keys := c.vm.GlobalObject().Keys()
	c.baselineGlobals = make(map[string]struct{}, len(keys))
	for _, k := range keys {
		c.baselineGlobals[k] = struct{}{}
	}
}

func (c *vmContext) cleanGlobals() {
	if c.disableGlobalCleanup || c.vm == nil || c.baselineGlobals == nil {
		return
	}
	global := c.vm.GlobalObject()
	for _, k := range global.Keys() {
		if _, ok := c.baselineGlobals[k]; !ok {
			_ = global.Delete(k)
		}
	}
}

func (c *vmContext) setRequest(ctx context.Context, location *url.URL, headers http.Header, handler http.Handler) {
	if c.cancelSubs != nil {
		c.cancelSubs()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.location = location
	c.handler = handler
	c.request = ctx
	c.subCtx, c.cancelSubs = context.WithCancel(ctx)
	c.reqHeaders = headers
	c.fetchCount = 0
	c.pendingAsync = 0
	c.asyncDone = make(chan func(), 16)
}

func (c *vmContext) cancelPendingAsync() {
	for _, cleanup := range c.asyncCleanups {
		cleanup()
	}
	c.asyncCleanups = nil
	if c.cancelSubs != nil {
		c.cancelSubs()
		c.cancelSubs = nil
	}
	c.subCtx = nil
	c.pendingAsync = 0
	c.asyncDone = nil
}

func (c *vmContext) reset() {
	c.cancelPendingAsync()
	c.handler = nil
	c.request = nil
	c.reqHeaders = nil
	c.fetchCount = 0
	c.zeroTimers = nil
	clear(c.timers)
	clear(c.localStorage)
	clear(c.sessionStorage)
	c.cleanGlobals()
	defaultURL, _ := url.Parse("http://127.0.0.1/")
	c.location = defaultURL
}

// drainZeroTimers drains queued zero-delay timers (setTimeout(..., 0), setImmediate, MessageChannel)
// until either the queue empties, settled returns true, the request context cancels, or maxTimerTicks is reached.
func (c *vmContext) drainZeroTimers(settled func() bool) error {
	limit := c.maxTimerTicks
	if limit <= 0 {
		limit = defaultMaxTimerTicks
	}
	for runs := 0; len(c.zeroTimers) > 0 && runs < limit; runs++ {
		if settled != nil && settled() {
			return nil
		}
		if c.request != nil {
			if err := c.request.Err(); err != nil {
				return err
			}
		}
		id := c.zeroTimers[0]
		c.zeroTimers = c.zeroTimers[1:]
		entry, ok := c.timers[id]
		if !ok {
			continue
		}
		delete(c.timers, id)
		if _, err := entry.fn(goja.Undefined(), entry.args...); err != nil {
			return err
		}
	}
	return nil
}

func parseRenderOrigin(origin string) (*url.URL, error) {
	if origin == "" {
		origin = "http://127.0.0.1"
	}
	base, err := url.Parse(origin)
	if err != nil || base.Host == "" || base.User != nil || (base.Scheme != "http" && base.Scheme != "https") ||
		(base.Path != "" && base.Path != "/") || base.ForceQuery || base.RawQuery != "" || strings.Contains(origin, "#") {
		return nil, fmt.Errorf("pbssr: origin must be an absolute HTTP or HTTPS origin")
	}
	base.Path = "/"
	return base, nil
}

func renderLocation(origin, rawURL string) *url.URL {
	base, err := parseRenderOrigin(origin)
	if err != nil {
		base, _ = parseRenderOrigin("")
	}
	ref, err := url.Parse(rawURL)
	if err != nil || ref.IsAbs() || ref.Host != "" {
		return base
	}
	resolved := base.ResolveReference(ref)
	if resolved.Path == "" {
		resolved.Path = "/"
	}
	return resolved
}

func extractBytes(vm *goja.Runtime, val goja.Value) ([]byte, error) {
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return nil, fmt.Errorf("expected ArrayBuffer or TypedArray")
	}
	if ab, ok := val.Export().(goja.ArrayBuffer); ok {
		return ab.Bytes(), nil
	}
	obj := val.ToObject(vm)
	bufVal := obj.Get("buffer")
	if bufVal != nil && !goja.IsUndefined(bufVal) {
		if ab, ok := bufVal.Export().(goja.ArrayBuffer); ok {
			offset := int(obj.Get("byteOffset").ToInteger())
			length := int(obj.Get("byteLength").ToInteger())
			raw := ab.Bytes()
			if offset >= 0 && length >= 0 && offset+length <= len(raw) {
				return raw[offset : offset+length], nil
			}
		}
	}
	return nil, fmt.Errorf("expected ArrayBuffer or TypedArray")
}

func formatJSValue(v goja.Value) string {
	if v == nil || goja.IsUndefined(v) {
		return "undefined"
	}
	if obj, ok := v.(*goja.Object); ok {
		if stack := obj.Get("stack"); stack != nil && !goja.IsUndefined(stack) {
			return stack.String()
		}
		if msg := obj.Get("message"); msg != nil && !goja.IsUndefined(msg) {
			return msg.String()
		}
	}
	return v.String()
}
