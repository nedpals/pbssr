package runtime_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr/runtime"
)

func TestRuntimeConfigLimitSemantics(t *testing.T) {
	defaults := (runtime.Config{}).Normalized()
	if defaults.RenderTimeout != 3*time.Second ||
		defaults.MaxRendersPerVM != 500 ||
		defaults.MaxIdleTime != 5*time.Minute ||
		defaults.MaxPendingAsync != 32 ||
		defaults.MaxAsyncWorkers != 256 ||
		defaults.MaxPendingTimers != 4096 ||
		defaults.MaxTimerTicks != 4096 ||
		defaults.PoolSize != defaults.MaxConcurrent {
		t.Fatalf("unexpected defaults: %+v", defaults)
	}
	if err := (runtime.Config{}).ValidateConfig(); err != nil {
		t.Fatalf("zero config must be valid: %v", err)
	}

	// Negative values on bounded fields are preserved by Normalized and rejected
	// by ValidateConfig rather than silently replaced with a default.
	preserved := runtime.Config{
		PoolSize:         -2,
		MaxPendingAsync:  -3,
		MaxAsyncWorkers:  -4,
		MaxPendingTimers: -5,
		MaxTimerTicks:    -6,
	}.Normalized()
	if preserved.PoolSize != -2 || preserved.MaxPendingAsync != -3 || preserved.MaxAsyncWorkers != -4 ||
		preserved.MaxPendingTimers != -5 || preserved.MaxTimerTicks != -6 {
		t.Fatalf("Normalized replaced negative bounds: %+v", preserved)
	}

	// Documented sentinels are accepted on their intended fields.
	validSentinel := runtime.Config{
		RenderTimeout:   runtime.NoTimeout,
		MaxConcurrent:   runtime.Unlimited,
		AcquireTimeout:  runtime.FailFast,
		MaxRendersPerVM: runtime.Unlimited,
		MaxIdleTime:     runtime.NoTimeout,
	}
	if err := validSentinel.ValidateConfig(); err != nil {
		t.Fatalf("documented sentinels must validate: %v", err)
	}
	if got := validSentinel.Normalized(); got.RenderTimeout != runtime.NoTimeout || got.MaxConcurrent != runtime.Unlimited ||
		got.AcquireTimeout != runtime.FailFast || got.MaxRendersPerVM != runtime.Unlimited || got.MaxIdleTime != runtime.NoTimeout {
		t.Fatalf("sentinels were not preserved: %+v", got)
	}

	for _, tc := range []struct {
		name string
		cfg  runtime.Config
	}{
		{"RenderTimeout below NoTimeout", runtime.Config{RenderTimeout: -2}},
		{"MaxConcurrent below Unlimited", runtime.Config{MaxConcurrent: -2}},
		{"AcquireTimeout below FailFast", runtime.Config{AcquireTimeout: -2}},
		{"negative PoolSize", runtime.Config{PoolSize: -1}},
		{"MaxRendersPerVM below Unlimited", runtime.Config{MaxRendersPerVM: -2}},
		{"MaxIdleTime below NoTimeout", runtime.Config{MaxIdleTime: -2}},
		{"negative MaxPendingAsync", runtime.Config{MaxPendingAsync: -1}},
		{"negative MaxAsyncWorkers", runtime.Config{MaxAsyncWorkers: -1}},
		{"negative MaxPendingTimers", runtime.Config{MaxPendingTimers: -1}},
		{"negative MaxTimerTicks", runtime.Config{MaxTimerTicks: -1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.ValidateConfig()
			if !errors.Is(err, runtime.ErrInvalidConfig) {
				t.Fatalf("ValidateConfig = %v, want ErrInvalidConfig", err)
			}
		})
	}

	// Invalid configs never panic construction and fail every work entry point.
	rt := runtime.New(runtime.Config{
		Bundle:          runtime.BundleBytes("invalid-config.cjs", []byte(`globalThis.__PB_SSR__ = { ok() { return true } };`)),
		MaxAsyncWorkers: -2,
	})
	defer rt.Close()
	if !errors.Is(rt.ValidateConfig(), runtime.ErrInvalidConfig) {
		t.Fatalf("Runtime.ValidateConfig = %v", rt.ValidateConfig())
	}
	if err := rt.Validate(t.Context()); !errors.Is(err, runtime.ErrInvalidConfig) {
		t.Fatalf("Validate = %v", err)
	}
	if err := rt.Warmup(t.Context(), 1); !errors.Is(err, runtime.ErrInvalidConfig) {
		t.Fatalf("Warmup = %v", err)
	}
	if _, err := runtime.Call[bool](rt, t.Context(), "ok"); !errors.Is(err, runtime.ErrInvalidConfig) {
		t.Fatalf("Call = %v", err)
	}
	if _, err := rt.CheckedRevision(t.Context()); !errors.Is(err, runtime.ErrInvalidConfig) {
		t.Fatalf("CheckedRevision = %v", err)
	}
	if err := rt.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown invalid runtime: %v", err)
	}
}
