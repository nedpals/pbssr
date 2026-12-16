package fetch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/internal/httpcontract"
	"github.com/nedpals/playground/pbssr/runtime"
)

const (
	defaultMaxFetchCount         = 32
	defaultMaxConcurrentFetches  = 4
	defaultMaxTotalFetchBytes    = 32 << 20
	defaultMaxFetchResponseBytes = 8 << 20        // 8 MiB
	defaultMaxRequestBodyBytes   = int64(1 << 20) // 1 MiB
)

var (
	// ErrFetchConcurrency indicates that all Fetch slots in the run are busy.
	ErrFetchConcurrency = errors.New("pbssr: concurrent fetch limit reached")
	// ErrFetchBytesExceeded indicates insufficient aggregate body budget.
	ErrFetchBytesExceeded = errors.New("pbssr: total fetch byte limit exceeded")
	// ErrRequestBodyTooLarge is returned when a streamed or buffered request body exceeds MaxRequestBodyBytes.
	ErrRequestBodyTooLarge = httpcontract.ErrRequestBodyTooLarge
	// ErrResponseBodyTooLarge is returned when a fetch subresponse exceeds MaxFetchResponseBytes.
	ErrResponseBodyTooLarge = httpcontract.ErrResponseBodyTooLarge
	// ErrFetchLimitExceeded is returned when a single run exceeds MaxFetchCount.
	ErrFetchLimitExceeded = errors.New("pbssr: fetch subrequest limit exceeded")
)

var defaultLocationURL = &url.URL{
	Scheme: "http",
	Host:   "127.0.0.1",
	Path:   "/",
}

// Config configures the Web Fetch bolt-on module for pbssr/runtime.
type Config struct {
	// Handler handles in-process same-origin subrequests.
	Handler http.Handler
	// AllowFetch grants access to specific in-process routes and methods. The
	// callback should treat the request as read-only. A nil policy denies dispatch.
	AllowFetch func(*http.Request) bool
	// AllowJSCredentials allows JS to supply Cookie, Cookie2 and Authorization on in-process requests.
	AllowJSCredentials bool
	// Transport is a trusted RoundTripper for permitted outbound requests. A custom
	// transport owns connection, proxy, TLS and credential handling. The default
	// transport connects directly and blocks special-use addresses at dial time.
	Transport http.RoundTripper
	// DisableOutboundFetch rejects all cross-origin fetch() calls.
	DisableOutboundFetch bool
	// AllowOutboundFetch grants access to specific outbound destinations on each hop.
	// The callback should treat the request as read-only. A nil policy denies outbound requests.
	AllowOutboundFetch func(*http.Request) bool
	// MaxFetchCount limits fetch() calls per run. Zero defaults to 32. Set
	// runtime.Unlimited (-1) to disable the limit; other negative values fail
	// validation.
	MaxFetchCount int
	// MaxConcurrentFetches limits active fetch() calls per run. Zero defaults to
	// 4. Set runtime.Unlimited (-1) to disable the limit; other negative values
	// fail validation.
	MaxConcurrentFetches int
	// MaxTotalFetchBytes limits combined Fetch request and response bodies per
	// run. Zero defaults to 32 MiB. Set runtime.Unlimited (-1) to disable the
	// limit; other negative values fail validation.
	MaxTotalFetchBytes int64
	// MaxFetchResponseBytes limits each fetch() response body. Zero defaults to
	// 8 MiB. Set runtime.Unlimited (-1) to disable the limit; other negative
	// values fail validation.
	MaxFetchResponseBytes int
	// MaxRequestBodyBytes limits each Fetch request body. Zero defaults to
	// 1 MiB. Set runtime.Unlimited (-1) to disable the limit; other negative
	// values fail validation.
	MaxRequestBodyBytes int64
	// Observer receives structured fetch decision events outside internal locks
	// with the active request/run context where available.
	Observer runtime.DecisionObserver
}

// RequestScope carries per-run request context (URL location, forwarded headers,
// and an optional per-run Handler override) via context.Context.
type RequestScope struct {
	Location          *url.URL
	SubrequestHeaders http.Header
	Handler           http.Handler
}

type requestScopeKey struct{}

// WithRequest attaches a RequestScope to ctx for use by location and fetch() during a runtime.Run.
func WithRequest(ctx context.Context, scope RequestScope) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, requestScopeKey{}, scope)
}

func scopeFromContext(ctx context.Context) RequestScope {
	if ctx == nil {
		return RequestScope{}
	}
	scope, _ := ctx.Value(requestScopeKey{}).(RequestScope)
	return scope
}

func currentLocation(v *runtime.VM) *url.URL {
	if v != nil {
		if scope := scopeFromContext(v.Context()); scope.Location != nil {
			return scope.Location
		}
	}
	return defaultLocationURL
}

// ParseOrigin validates and normalizes an origin string (e.g. "https://example.com").
// An empty origin defaults to "http://127.0.0.1/".
func ParseOrigin(origin string) (*url.URL, error) {
	if origin == "" {
		origin = "http://127.0.0.1"
	}
	base, err := url.Parse(origin)
	if err != nil || normalizeAuthority(base) != nil ||
		(base.Path != "" && base.Path != "/") || base.ForceQuery || base.RawQuery != "" || strings.Contains(origin, "#") {
		return nil, fmt.Errorf("pbssr: origin must be an absolute HTTP or HTTPS origin")
	}
	base.Path = "/"
	return base, nil
}

// Module is a runtime.Module that installs Web Fetch APIs (fetch, Headers,
// FormData, Request, Response, and location) onto a pbssr/runtime.VM.
type Module struct {
	cfg    Config
	cfgErr error
}

// ValidateConfig rejects negative Fetch budgets other than the documented
// runtime.Unlimited sentinel. Zero selects the safe default and positive values
// set explicit bounds. Every error wraps runtime.ErrInvalidConfig.
func (cfg Config) ValidateConfig() error {
	check := func(name string, value int64) error {
		if value >= 0 || value == runtime.Unlimited {
			return nil
		}
		return fmt.Errorf("%w: fetch %s must be zero, positive, or runtime.Unlimited (%d) (got %d)", runtime.ErrInvalidConfig, name, runtime.Unlimited, value)
	}
	if err := check("MaxFetchCount", int64(cfg.MaxFetchCount)); err != nil {
		return err
	}
	if err := check("MaxConcurrentFetches", int64(cfg.MaxConcurrentFetches)); err != nil {
		return err
	}
	if err := check("MaxTotalFetchBytes", cfg.MaxTotalFetchBytes); err != nil {
		return err
	}
	if err := check("MaxFetchResponseBytes", int64(cfg.MaxFetchResponseBytes)); err != nil {
		return err
	}
	if err := check("MaxRequestBodyBytes", cfg.MaxRequestBodyBytes); err != nil {
		return err
	}
	return nil
}

// Normalized returns a copy with the default Fetch budgets applied. Only zero
// values receive defaults; sentinels and invalid negative bounds are preserved
// so ValidateConfig can report them.
func (cfg Config) Normalized() Config {
	if cfg.MaxConcurrentFetches == 0 {
		cfg.MaxConcurrentFetches = defaultMaxConcurrentFetches
	}
	if cfg.MaxTotalFetchBytes == 0 {
		cfg.MaxTotalFetchBytes = defaultMaxTotalFetchBytes
	}
	if cfg.MaxFetchCount == 0 {
		cfg.MaxFetchCount = defaultMaxFetchCount
	}
	if cfg.MaxFetchResponseBytes == 0 {
		cfg.MaxFetchResponseBytes = defaultMaxFetchResponseBytes
	}
	if cfg.MaxRequestBodyBytes == 0 {
		cfg.MaxRequestBodyBytes = defaultMaxRequestBodyBytes
	}
	return cfg
}

// New creates a new fetch Module with the provided configuration.
func New(cfg Config) *Module {
	cfgErr := cfg.ValidateConfig()
	return &Module{cfg: cfg.Normalized(), cfgErr: cfgErr}
}

// Enable installs the fetch module onto v with the provided configuration.
func Enable(v *runtime.VM, cfg Config) error {
	return New(cfg).InitVM(v)
}

type vmState struct {
	budget   *runBudget
	cleanups []func()
}

// InitVM implements runtime.Module.
func (m *Module) InitVM(v *runtime.VM) error {
	if m.cfgErr != nil {
		return m.cfgErr
	}
	if v == nil || v.Goja() == nil {
		return errors.New("pbssr: fetch module requires a non-nil VM")
	}
	vm := v.Goja()
	state := &vmState{}
	v.OnRunEnd(func() {
		state.budget = nil
		for _, fn := range state.cleanups {
			fn()
		}
		state.cleanups = nil
	})

	if err := installLocation(vm, v); err != nil {
		return err
	}
	for _, prog := range []*goja.Program{compiledHeaders, compiledFormData, compiledFetchTypes} {
		if _, err := vm.RunProgram(prog); err != nil {
			return err
		}
	}

	if err := installFormDataParser(vm); err != nil {
		return err
	}
	wrapper, err := vm.RunProgram(compiledFetchWrapper)
	if err != nil {
		return err
	}
	install, _ := goja.AssertFunction(wrapper)
	_, err = install(goja.Undefined(), vm.ToValue(func(call goja.FunctionCall) goja.Value {
		if !v.InRun() {
			panic(vm.NewTypeError("fetch: no active request context"))
		}
		if state.budget == nil {
			state.budget = &runBudget{remaining: m.cfg.MaxTotalFetchBytes}
		}
		if err := state.budget.admit(m.cfg); err != nil {
			reason := "budget_exceeded"
			switch {
			case errors.Is(err, ErrFetchLimitExceeded):
				reason = "max_fetch_count"
			case errors.Is(err, ErrFetchConcurrency):
				reason = "max_concurrent_fetches"
			}
			runtime.EmitDecision(v.Context(), m.cfg.Observer, runtime.DecisionEvent{
				Event:   runtime.EventFetchDecision,
				Outcome: "budget_exceeded",
				Reason:  reason,
			})
			panic(vm.NewTypeError("fetch: %s", err))
		}
		return m.newOperation(v, state)
	}))
	return err
}

func installLocation(vm *goja.Runtime, v *runtime.VM) error {
	locObj := vm.NewObject()
	defLoc := func(name string, fn func(*url.URL) string) error {
		return locObj.DefineAccessorProperty(name, vm.ToValue(func(goja.FunctionCall) goja.Value {
			return vm.ToValue(fn(currentLocation(v)))
		}), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
	}
	accessors := []struct {
		name string
		fn   func(*url.URL) string
	}{
		{"href", func(u *url.URL) string { return u.String() }},
		{"origin", func(u *url.URL) string { return u.Scheme + "://" + u.Host }},
		{"protocol", func(u *url.URL) string { return u.Scheme + ":" }},
		{"host", func(u *url.URL) string { return u.Host }},
		{"hostname", func(u *url.URL) string { return u.Hostname() }},
		{"port", func(u *url.URL) string { return u.Port() }},
		{"pathname", func(u *url.URL) string {
			if u.Path == "" {
				return "/"
			}
			return u.EscapedPath()
		}},
		{"search", func(u *url.URL) string {
			if u.RawQuery == "" {
				return ""
			}
			return "?" + u.RawQuery
		}},
		{"hash", func(u *url.URL) string {
			if u.Fragment == "" {
				return ""
			}
			return "#" + u.Fragment
		}},
	}
	for _, a := range accessors {
		if err := defLoc(a.name, a.fn); err != nil {
			return err
		}
	}
	if err := locObj.Set("toString", func(goja.FunctionCall) goja.Value {
		return vm.ToValue(currentLocation(v).String())
	}); err != nil {
		return err
	}
	return vm.Set("location", locObj)
}
