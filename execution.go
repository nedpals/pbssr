package pbssr

import (
	"context"
	"fmt"
	"net/http"

	"github.com/nedpals/playground/pbssr/internal/execution"
	"github.com/nedpals/playground/pbssr/runtime"
)

// Execution selects how the renderer acquires VMs. The default is Fresh().
type Execution interface{ execution() }
type fresh struct{}

func (fresh) execution() {}

// Fresh selects a new VM for every render.
func Fresh() Execution { return fresh{} }

// Pooled selects a shared pool for every render, including authenticated requests.
// Audit the bundle for persistent JS state before enabling reuse.
func Pooled() Execution { return PoolConfig{} }

// PoolConfig configures reuse for every request assigned to this pool.
// See [runtime.PoolConfig] for limits and defaults. Values and non-nil pointers work.
type PoolConfig runtime.PoolConfig

func (PoolConfig) execution() {}

// Auto selects fresh VMs for credentialed or non-GET/HEAD requests and pools
// anonymous GET and HEAD requests. Use AutoConfig for sensitive URL patterns.
func Auto() Execution { return AutoConfig{} }

// AutoConfig selects between two independent VM pools sharing one runtime.
// Neither branch may itself use Auto. The classifier does not authorize caching.
type AutoConfig struct {
	// Private defaults to Fresh().
	Private Execution
	// Public defaults to Pooled().
	Public Execution
	// Classify replaces the built-in test, including its credential checks.
	// True selects Public. The callback receives a request clone and prepared
	// options with any Context encoded as json.RawMessage. Treat inputs as read-only.
	Classify func(req *http.Request, opts FetchOptions) bool
}

func (AutoConfig) execution() {}

// ExecutionSettings reports normalized settings without callbacks or request data.
type ExecutionSettings struct {
	// Mode is "fresh", "pooled", or "auto".
	Mode string
	// Pool applies in pooled mode. In auto mode a branch with MaxIdle zero is fresh.
	Pool, Private, Public PoolConfig
	// CustomClassifier reports whether AutoConfig.Classify is set.
	CustomClassifier bool
}

type splitExecution struct {
	runtime.Execution
	second runtime.Execution
}

func (s splitExecution) Branches(execution.Token) [2]runtime.Execution {
	return [2]runtime.Execution{s.Execution, s.second}
}

type executionPlan struct {
	settings ExecutionSettings
	classify func(*http.Request, FetchOptions) bool
}

func branch(e Execution, fallback runtime.Execution) (runtime.Execution, error) {
	switch v := e.(type) {
	case nil:
		return fallback, nil
	case fresh:
		return runtime.Fresh(), nil
	case PoolConfig:
		return runtime.PoolConfig(v), nil
	case *PoolConfig:
		if v != nil {
			return runtime.PoolConfig(*v), nil
		}
	case AutoConfig, *AutoConfig:
		return nil, fmt.Errorf("%w: nested AutoConfig", ErrInvalidConfig)
	}
	return nil, fmt.Errorf("%w: invalid Execution", ErrInvalidConfig)
}

func (c Config) executionPlan(r *runtime.Config) (executionPlan, error) {
	var plan executionPlan
	if c.Execution != nil && r.Execution != nil {
		return plan, fmt.Errorf("%w: set only one of Execution and Runtime.Execution", ErrInvalidConfig)
	}
	pool := func(e runtime.Execution) PoolConfig {
		cfg := runtime.Config{MaxConcurrent: r.MaxConcurrent, Execution: e}.Normalized()
		p, _ := cfg.Execution.(runtime.PoolConfig)
		return PoolConfig(p)
	}
	var auto *AutoConfig
	switch v := c.Execution.(type) {
	case AutoConfig:
		auto = &v
	case *AutoConfig:
		if v == nil {
			return plan, fmt.Errorf("%w: nil *AutoConfig", ErrInvalidConfig)
		}
		auto = v
	}
	if auto != nil {
		a, err := branch(auto.Private, runtime.Fresh())
		if err != nil {
			return plan, err
		}
		b, err := branch(auto.Public, runtime.Pooled())
		if err != nil {
			return plan, err
		}
		r.Execution = splitExecution{a, b}
		plan.settings = ExecutionSettings{Mode: "auto", Private: pool(a), Public: pool(b), CustomClassifier: auto.Classify != nil}
		plan.classify = auto.Classify
	} else {
		e, err := branch(c.Execution, r.Execution)
		if err != nil {
			return plan, err
		}
		r.Execution = e
		plan.settings = ExecutionSettings{Mode: "fresh", Pool: pool(e)}
		if plan.settings.Pool.MaxIdle > 0 {
			plan.settings.Mode = "pooled"
		}
	}
	return plan, nil
}

func (r *Renderer) selectExecution(req *http.Request, opts resolvedFetchOptions, d *requestDecision) {
	plan := r.cfg.plan
	mode, selected, reason := "explicit", plan.settings.Mode, plan.settings.Mode
	pooled := selected == "pooled"
	if selected == "auto" {
		mode = "adaptive"
		reason = privateReason(req, opts.FetchOptions)
		d.second = reason == ""
		if plan.classify != nil {
			d.second = plan.classify(req.Clone(req.Context()), opts.callbackOptions())
			reason = "custom"
		} else if reason == "" {
			reason = "anonymous"
		}
		selected, pooled = "private", plan.settings.Private.MaxIdle > 0
		if d.second {
			selected, pooled = "public", plan.settings.Public.MaxIdle > 0
		}
	}
	outcome := "fresh_vm"
	if pooled {
		outcome = "reusable_vm"
	}
	r.emit(req.Context(), DecisionEvent{Event: EventIsolationDecision, Outcome: outcome, TargetKind: selected, Reason: reason, Reasons: []string{mode, reason}, Method: req.Method})
}

func (r *Renderer) branchContext(ctx context.Context, second bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return execution.Select(ctx, r.rt, second)
}

func (r *Renderer) warmup(ctx context.Context, n int, startup bool) error {
	s := r.cfg.plan.settings
	pools := []PoolConfig{s.Pool}
	if s.Mode == "auto" {
		pools = []PoolConfig{s.Private, s.Public}
	}
	for i, p := range pools {
		if startup && p.Warmup == 0 {
			continue
		}
		if err := r.rt.Warmup(r.branchContext(ctx, i == 1), n); err != nil {
			return err
		}
	}
	return nil
}
