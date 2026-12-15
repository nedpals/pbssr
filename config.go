package pbssr

import (
	"cmp"
	"slices"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

// Keep only effective settings, so HTTP paths cannot accidentally consult
// a shadowed flat handler, logger or limit.
type rendererConfig struct {
	Runtime                runtime.Config
	Fetch                  fetch.Config
	Observer               DecisionObserver
	TrustedProxy           *TrustedProxyPolicy
	MaxRequestBodyBytes    int64
	MaxRequestHeaderBytes  int64
	MaxResponseBodyBytes   int64
	MaxResponseHeaderBytes int64
}

func hasSource(r runtime.Config) bool {
	return !r.Bundle.IsZero() || len(r.BundleBytes) != 0 || r.BundleFS != nil || r.BundlePath != "" || r.BuildDir != ""
}

// Compose before applying defaults so Site can still supply its entry and global.
func (c Config) runtimeConfig() runtime.Config {
	r := c.Runtime
	if !hasSource(r) {
		r.BuildDir, r.BundlePath, r.BundleFS = c.BuildDir, c.BundlePath, c.BundleFS
		r.BundleBytes, r.BundleName = c.BundleBytes, c.BundleName
	}
	r.FixedBundle = r.FixedBundle || c.FixedBundle
	r.GlobalName = cmp.Or(r.GlobalName, c.GlobalName)
	r.RenderTimeout = cmp.Or(r.RenderTimeout, c.RenderTimeout)
	r.MaxConcurrent = cmp.Or(r.MaxConcurrent, c.MaxConcurrent)
	r.AcquireTimeout = cmp.Or(r.AcquireTimeout, c.AcquireTimeout)
	r.PoolSize = cmp.Or(r.PoolSize, c.PoolSize)
	r.MaxRendersPerVM = cmp.Or(r.MaxRendersPerVM, c.MaxRendersPerVM)
	r.MaxIdleTime = cmp.Or(r.MaxIdleTime, c.MaxIdleTime)
	r.MaxPendingAsync = cmp.Or(r.MaxPendingAsync, c.MaxPendingAsync)
	r.MaxAsyncWorkers = cmp.Or(r.MaxAsyncWorkers, c.MaxAsyncWorkers)
	r.MaxPendingTimers = cmp.Or(r.MaxPendingTimers, c.MaxPendingTimers)
	r.MaxTimerTicks = cmp.Or(r.MaxTimerTicks, c.MaxTimerTicks)
	r.ExposeWindow = r.ExposeWindow || c.ExposeWindow
	r.DisableGlobalCleanup = r.DisableGlobalCleanup || c.DisableGlobalCleanup
	if r.Modules == nil {
		r.Modules = c.Modules
	}
	r.Modules = slices.Clone(r.Modules)
	if r.OnInitVM == nil {
		r.OnInitVM = c.OnInitVM
	}
	if r.Logger == nil {
		r.Logger = c.Logger
	}
	if r.Observer == nil {
		r.Observer = c.Observer
	}
	return r
}

func (c Config) normalize(r runtime.Config) rendererConfig {
	f := c.Fetch
	// Select authorities and grants together. Never apply an old grant to
	// a replacement handler or transport, or vice versa.
	if f.Handler == nil && f.AllowFetch == nil && !f.AllowJSCredentials &&
		f.Transport == nil && f.AllowOutboundFetch == nil {
		f.Handler = c.Handler
		f.AllowFetch = c.AllowFetch
		f.AllowJSCredentials = c.AllowJSCredentials
		f.Transport = c.Transport
		f.AllowOutboundFetch = c.AllowOutboundFetch
	}
	f.DisableOutboundFetch = f.DisableOutboundFetch || c.DisableOutboundFetch
	f.MaxFetchCount = cmp.Or(f.MaxFetchCount, c.MaxFetchCount)
	f.MaxConcurrentFetches = cmp.Or(f.MaxConcurrentFetches, c.MaxConcurrentFetches)
	f.MaxTotalFetchBytes = cmp.Or(f.MaxTotalFetchBytes, c.MaxTotalFetchBytes)
	f.MaxFetchResponseBytes = cmp.Or(f.MaxFetchResponseBytes, c.MaxFetchResponseBytes)
	f.MaxRequestBodyBytes = cmp.Or(f.MaxRequestBodyBytes, c.MaxRequestBodyBytes)
	if f.Observer == nil {
		f.Observer = c.Observer
	}
	return rendererConfig{
		Runtime:                r.Normalized(),
		Fetch:                  f.Normalized(),
		Observer:               c.Observer,
		TrustedProxy:           c.TrustedProxy,
		MaxRequestBodyBytes:    cmp.Or(c.MaxRequestBodyBytes, defaultMaxRequestBodyBytes),
		MaxRequestHeaderBytes:  cmp.Or(c.MaxRequestHeaderBytes, defaultMaxHeaderBytes),
		MaxResponseBodyBytes:   cmp.Or(c.MaxResponseBodyBytes, defaultMaxResponseBodyBytes),
		MaxResponseHeaderBytes: cmp.Or(c.MaxResponseHeaderBytes, defaultMaxHeaderBytes),
	}
}
