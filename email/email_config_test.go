package email_test

import (
	"context"
	"errors"
	"testing"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestEmailConfigValidationAndNoWarmup(t *testing.T) {
	cfg := email.Config{Runtime: runtime.Config{RenderTimeout: runtime.NoTimeout}}
	if err := cfg.ValidateConfig(); err != nil {
		t.Fatalf("documented sentinel must validate: %v", err)
	}
	for _, invalid := range []runtime.Config{
		{RenderTimeout: -2},
		{MaxConcurrent: -2},
		{Execution: runtime.PoolConfig{MaxIdle: -1}},
		{MaxPendingAsync: -1},
		{MaxAsyncWorkers: -1},
		{MaxPendingTimers: -1},
		{MaxTimerTicks: -1},
	} {
		err := (email.Config{Runtime: invalid}).ValidateConfig()
		if !errors.Is(err, email.ErrInvalidConfig) || !errors.Is(err, runtime.ErrInvalidConfig) {
			t.Fatalf("email.Config.ValidateConfig(%+v) = %v, want ErrInvalidConfig", invalid, err)
		}
	}

	r := email.New(email.Config{
		Runtime: runtime.Config{
			Bundle:           runtime.BundleBytes("entry-email.cjs", []byte(sampleEmailBundle)),
			MaxPendingTimers: -2,
		},
	})
	defer r.Close()
	if err := r.ValidateConfig(); !errors.Is(err, email.ErrInvalidConfig) {
		t.Fatalf("Renderer.ValidateConfig = %v", err)
	}
	if err := r.Validate(context.Background()); !errors.Is(err, email.ErrInvalidConfig) {
		t.Fatalf("Validate = %v", err)
	}
	if _, err := r.Render(context.Background(), "welcome", nil); !errors.Is(err, email.ErrInvalidConfig) {
		t.Fatalf("Render = %v", err)
	}
	if _, err := r.Templates(context.Background()); !errors.Is(err, email.ErrInvalidConfig) {
		t.Fatalf("Templates = %v", err)
	}
	if err := r.ValidateTemplates(context.Background(), "welcome"); !errors.Is(err, email.ErrInvalidConfig) {
		t.Fatalf("ValidateTemplates = %v", err)
	}
}
