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
// sentinel values documented on runtime.Config (zero means the safe default;
// positive values are explicit bounds; named sentinels such as NoTimeout,
// Unlimited, and FailFast are preserved). Standalone Renderer AcquireTimeout
// zero means immediate fail-fast, while Site defaults zero to 2s and records
// explicit runtime.FailFast as -1. Warmup is the requested SiteConfig.Warmup
// (0 for standalone Renderer) and only benefits pooled-VM opt-in workloads.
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
	Warmup               int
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
func effectiveConfigFor(cfg rendererConfig) EffectiveConfig {
	rt, f := cfg.Runtime, cfg.Fetch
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
			Warmup:               cfg.Warmup,
		},
		HTTP: HTTPLimits{
			MaxRequestBodyBytes:    cfg.MaxRequestBodyBytes,
			MaxRequestHeaderBytes:  cfg.MaxRequestHeaderBytes,
			MaxResponseBodyBytes:   cfg.MaxResponseBodyBytes,
			MaxResponseHeaderBytes: cfg.MaxResponseHeaderBytes,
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

func (r *Renderer) EffectiveConfig() EffectiveConfig {
	return effectiveConfigFor(r.cfg)
}
