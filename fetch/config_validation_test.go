package fetch_test

import (
	"errors"
	"testing"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestFetchConfigValidationLimitSemantics(t *testing.T) {
	if err := (fetch.Config{}).ValidateConfig(); err != nil {
		t.Fatalf("zero config: %v", err)
	}
	valid := fetch.Config{
		MaxFetchCount:         runtime.Unlimited,
		MaxConcurrentFetches:  runtime.Unlimited,
		MaxTotalFetchBytes:    runtime.Unlimited,
		MaxFetchResponseBytes: runtime.Unlimited,
		MaxRequestBodyBytes:   runtime.Unlimited,
	}
	if err := valid.ValidateConfig(); err != nil {
		t.Fatalf("Unlimited sentinels: %v", err)
	}
	normalized := valid.Normalized()
	if normalized.MaxFetchCount != runtime.Unlimited || normalized.MaxTotalFetchBytes != runtime.Unlimited {
		t.Fatalf("Normalized changed sentinels: %+v", normalized)
	}

	for _, cfg := range []fetch.Config{
		{MaxFetchCount: -2},
		{MaxConcurrentFetches: -2},
		{MaxTotalFetchBytes: -2},
		{MaxFetchResponseBytes: -2},
		{MaxRequestBodyBytes: -2},
	} {
		err := cfg.ValidateConfig()
		if !errors.Is(err, runtime.ErrInvalidConfig) {
			t.Fatalf("ValidateConfig(%+v) = %v, want ErrInvalidConfig", cfg, err)
		}
		if err := fetch.New(cfg).InitVM(nil); !errors.Is(err, runtime.ErrInvalidConfig) {
			t.Fatalf("InitVM(%+v) = %v, want ErrInvalidConfig", cfg, err)
		}
	}

	// Normalized preserves invalid negative bounds so validation catches them.
	raw := (fetch.Config{
		MaxFetchCount:         -3,
		MaxConcurrentFetches:  -4,
		MaxTotalFetchBytes:    -5,
		MaxFetchResponseBytes: -6,
		MaxRequestBodyBytes:   -7,
	}).Normalized()
	if raw.MaxFetchCount != -3 || raw.MaxConcurrentFetches != -4 || raw.MaxTotalFetchBytes != -5 ||
		raw.MaxFetchResponseBytes != -6 || raw.MaxRequestBodyBytes != -7 {
		t.Fatalf("Normalized replaced negative bounds: %+v", raw)
	}
}
