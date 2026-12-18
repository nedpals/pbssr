package runtime

import (
	"fmt"
	goruntime "runtime"
	"time"

	"github.com/nedpals/playground/pbssr/internal/execution"
)

// Execution determines VM reuse for all runs and calls on a Runtime.
// A nil Execution is equivalent to Fresh().
type Execution interface{ execution() }

type freshExecution struct{}

func (freshExecution) execution() {}

// Fresh creates a single-use VM for every run. Compiled code is shared.
func Fresh() Execution { return freshExecution{} }

// Pooled enables reuse with default limits. Only use it for bundles audited
// for shared state. Module state and mutations to existing objects can persist.
func Pooled() Execution { return PoolConfig{} }

// PoolConfig enables VM reuse. Both values and non-nil pointers are accepted.
// New copies the settings. A nil *PoolConfig fails validation.
type PoolConfig struct {
	// MaxIdle defaults to MaxConcurrent, or max(2, GOMAXPROCS) for Unlimited.
	MaxIdle int
	// MaxRunsPerVM defaults to 500. Unlimited disables run-count recycling.
	MaxRunsPerVM int
	// MaxIdleTime defaults to five minutes. NoTimeout disables idle eviction.
	MaxIdleTime time.Duration
	// DisableGlobalCleanup keeps properties added to globalThis during a run.
	DisableGlobalCleanup bool
	// Warmup sets the target for Warmup(ctx, 0), capped at MaxIdle. Zero
	// disables automatic warmup. Negative values fail validation.
	Warmup int
}

func (PoolConfig) execution() {}

func poolSettings(e Execution, concurrent int) (PoolConfig, error) {
	var p PoolConfig
	switch v := e.(type) {
	case nil, freshExecution:
		return p, nil
	case PoolConfig:
		p = v
	case *PoolConfig:
		if v == nil {
			return p, fmt.Errorf("%w: nil *PoolConfig", ErrInvalidConfig)
		}
		p = *v
	default:
		return p, fmt.Errorf("%w: unknown Execution", ErrInvalidConfig)
	}
	if p.MaxIdle == 0 {
		p.MaxIdle = concurrent
		if concurrent <= 0 {
			p.MaxIdle = max(2, goruntime.GOMAXPROCS(0))
		}
	}
	if p.MaxRunsPerVM == 0 {
		p.MaxRunsPerVM = 500
	}
	if p.MaxIdleTime == 0 {
		p.MaxIdleTime = 5 * time.Minute
	}
	switch {
	case p.MaxIdle < 0:
		return p, fmt.Errorf("%w: negative MaxIdle", ErrInvalidConfig)
	case p.MaxRunsPerVM < Unlimited:
		return p, fmt.Errorf("%w: invalid MaxRunsPerVM", ErrInvalidConfig)
	case p.MaxIdleTime < NoTimeout:
		return p, fmt.Errorf("%w: invalid MaxIdleTime", ErrInvalidConfig)
	case p.Warmup < 0:
		return p, fmt.Errorf("%w: negative Warmup", ErrInvalidConfig)
	}
	return p, nil
}

func (cfg Config) pools() ([2]PoolConfig, error) {
	var pools [2]PoolConfig
	branches := [2]Execution{cfg.Execution, nil}
	if g, ok := cfg.Execution.(execution.Group[Execution]); ok {
		branches = g.Branches(execution.Token{})
	}
	for i, e := range branches {
		p, err := poolSettings(e, cfg.MaxConcurrent)
		if err != nil {
			return pools, err
		}
		pools[i] = p
	}
	return pools, nil
}
