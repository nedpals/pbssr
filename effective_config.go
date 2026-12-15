package pbssr

import "time"

// EffectiveConfig is a redacted snapshot of selected Renderer settings after
// option composition and defaulting. Its fields contain only values.
type EffectiveConfig struct {
	Runtime      RuntimeSettings
	HTTP         HTTPLimits
	Fetch        FetchLimits
	Capabilities FetchCapabilities
}

// RuntimeSettings reports execution and pool settings. Limits retain the
// sentinel values documented on runtime.Config. HTTP requests opt into reuse
// through FetchOptions and are still subject to EvaluateRequestPrivacy.
type RuntimeSettings struct {
	RenderTimeout        time.Duration
	MaxConcurrent        int
	AcquireTimeout       time.Duration
	PoolSize             int
	MaxRendersPerVM      int
	MaxIdleTime          time.Duration
	MaxPendingAsync      int
	MaxAsyncWorkers      int
	MaxPendingTimers     int
	MaxTimerTicks        int
	ExposeWindow         bool
	DisableGlobalCleanup bool
}

// HTTPLimits reports byte limits for HTTP rendering. Negative values disable
// the corresponding limits.
type HTTPLimits struct {
	MaxRequestBodyBytes    int64
	MaxRequestHeaderBytes  int64
	MaxResponseBodyBytes   int64
	MaxResponseHeaderBytes int64
}

// FetchLimits reports per-render Fetch budgets. Body limits are in bytes.
// Negative values disable the corresponding limits.
type FetchLimits struct {
	MaxFetchCount         int
	MaxConcurrentFetches  int
	MaxTotalFetchBytes    int64
	MaxFetchResponseBytes int
	MaxRequestBodyBytes   int64
}

// FetchCapabilities reports configuration of the built-in Fetch module.
// These flags describe startup settings. Each subrequest must still pass
// its policy checks.
type FetchCapabilities struct {
	// DefaultFetchHandler reports whether a default in-process handler is
	// configured. A render can also provide a handler through FetchOptions.
	DefaultFetchHandler bool
	// InProcessFetchPolicy reports whether an in-process policy is configured.
	// Dispatch also requires a handler and permission from that policy.
	InProcessFetchPolicy bool
	// OutboundFetchPolicyActive reports whether an outbound policy is configured
	// and outbound dispatch is not globally disabled.
	OutboundFetchPolicyActive bool
	// JSFetchCredentials reports whether JS may supply Cookie, Cookie2 and
	// Authorization headers on permitted in-process subrequests.
	JSFetchCredentials bool
	// CustomFetchTransport reports whether a custom outbound transport is
	// configured, even if outbound dispatch is disabled.
	CustomFetchTransport bool
}

// EffectiveConfig returns a value snapshot of the settings selected at
// construction. It omits bundle contents and identifiers, paths, URLs,
// credentials, host callbacks, and request data. It does not load a bundle,
// initialize a VM, run a policy, or inspect a render.
func (r *Renderer) EffectiveConfig() EffectiveConfig {
	rt, f := r.cfg.Runtime, r.cfg.Fetch
	return EffectiveConfig{
		Runtime: RuntimeSettings{
			RenderTimeout:        rt.RenderTimeout,
			MaxConcurrent:        rt.MaxConcurrent,
			AcquireTimeout:       rt.AcquireTimeout,
			PoolSize:             rt.PoolSize,
			MaxRendersPerVM:      rt.MaxRendersPerVM,
			MaxIdleTime:          rt.MaxIdleTime,
			MaxPendingAsync:      rt.MaxPendingAsync,
			MaxAsyncWorkers:      rt.MaxAsyncWorkers,
			MaxPendingTimers:     rt.MaxPendingTimers,
			MaxTimerTicks:        rt.MaxTimerTicks,
			ExposeWindow:         rt.ExposeWindow,
			DisableGlobalCleanup: rt.DisableGlobalCleanup,
		},
		HTTP: HTTPLimits{
			MaxRequestBodyBytes:    r.cfg.MaxRequestBodyBytes,
			MaxRequestHeaderBytes:  r.cfg.MaxRequestHeaderBytes,
			MaxResponseBodyBytes:   r.cfg.MaxResponseBodyBytes,
			MaxResponseHeaderBytes: r.cfg.MaxResponseHeaderBytes,
		},
		Fetch: FetchLimits{
			MaxFetchCount:         f.MaxFetchCount,
			MaxConcurrentFetches:  f.MaxConcurrentFetches,
			MaxTotalFetchBytes:    f.MaxTotalFetchBytes,
			MaxFetchResponseBytes: f.MaxFetchResponseBytes,
			MaxRequestBodyBytes:   f.MaxRequestBodyBytes,
		},
		Capabilities: FetchCapabilities{
			DefaultFetchHandler:       f.Handler != nil,
			InProcessFetchPolicy:      f.AllowFetch != nil,
			OutboundFetchPolicyActive: f.AllowOutboundFetch != nil && !f.DisableOutboundFetch,
			JSFetchCredentials:        f.AllowJSCredentials,
			CustomFetchTransport:      f.Transport != nil,
		},
	}
}
