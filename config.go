package pbssr

import (
	"cmp"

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
	return !r.Bundle.IsZero()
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
	f := c.Fetch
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
