package pbssr

import (
	"cmp"
	"fmt"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

// Resource limit sentinel aliases exposed for root Config and SiteConfig users.
const (
	// NoTimeout disables RenderTimeout or MaxIdleTime for the corresponding
	// runtime.Config field.
	NoTimeout = runtime.NoTimeout
	// Unlimited disables a count or byte limit that explicitly supports it.
	Unlimited = runtime.Unlimited
	// FailFast requests immediate ErrBusy admission failure for AcquireTimeout.
	FailFast = runtime.FailFast
)

// ErrInvalidConfig wraps every configuration validation error so callers can
// test failures with errors.Is(err, pbssr.ErrInvalidConfig).
var ErrInvalidConfig = runtime.ErrInvalidConfig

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
	plan                   executionPlan
	cfgErr                 error
}

func hasSource(r runtime.Config) bool {
	return !r.Bundle.IsZero()
}

// ValidateConfig checks runtime, Fetch, and root HTTP byte limits. Zero selects
// the documented safe default, positive values set bounds, negative values are
// rejected unless the field documents a sentinel opt-out (runtime.Unlimited or
// runtime.FailFast/NoTimeout on corresponding runtime fields). Errors wrap
// runtime.ErrInvalidConfig (aliased as ErrInvalidConfig).
func (c Config) ValidateConfig() error {
	r := c.Runtime
	if _, err := c.executionPlan(&r); err != nil {
		return err
	}
	if err := r.ValidateConfig(); err != nil {
		return err
	}
	if err := c.Fetch.ValidateConfig(); err != nil {
		return err
	}
	for _, limit := range []struct {
		name  string
		value int64
	}{
		{"MaxRequestBodyBytes", c.MaxRequestBodyBytes},
		{"MaxRequestHeaderBytes", c.MaxRequestHeaderBytes},
		{"MaxResponseBodyBytes", c.MaxResponseBodyBytes},
		{"MaxResponseHeaderBytes", c.MaxResponseHeaderBytes},
	} {
		if limit.value < 0 && limit.value != int64(Unlimited) {
			return fmt.Errorf("%w: %s must be zero, positive, or Unlimited (%d) (got %d)", ErrInvalidConfig, limit.name, Unlimited, limit.value)
		}
	}
	moduleCaps, err := runtime.ModuleCapabilities(c.Runtime.Modules)
	if err != nil {
		return err
	}
	if len(moduleCaps) > 0 {
		base := CapabilitiesForConfig(effectiveConfigFor(c.normalize(c.runtimeConfig())))
		if _, err := mergeCapabilities(base.Capabilities, moduleCaps); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidConfig, err)
		}
	}
	return nil
}

// Compose before applying defaults so Site can still supply its entry and global.
func (c Config) runtimeConfig() runtime.Config {
	r := c.Runtime
	if r.Observer == nil {
		r.Observer = c.Observer
	}
	return r
}

func (c Config) normalize(r runtime.Config) rendererConfig {
	plan, _ := c.executionPlan(&r)
	f := c.Fetch
	f.MaxRequestBodyBytes = cmp.Or(f.MaxRequestBodyBytes, c.MaxRequestBodyBytes)
	if f.Observer == nil {
		f.Observer = c.Observer
	}
	return rendererConfig{
		plan:                   plan,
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
