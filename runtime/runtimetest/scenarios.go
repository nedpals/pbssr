package runtimetest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/nedpals/playground/pbssr/runtime"
)

// Gate is a one-shot channel barrier for deterministic synchronization between
// test goroutines and background async workers without time.Sleep.
type Gate struct {
	once sync.Once
	ch   chan struct{}
}

// NewGate creates a closed Gate that blocks Wait until Open is called.
func NewGate() *Gate {
	return &Gate{ch: make(chan struct{})}
}

// Open unblocks all current and future Wait calls. Safe to call multiple times
// or from multiple goroutines.
func (g *Gate) Open() {
	g.once.Do(func() {
		close(g.ch)
	})
}

// C returns a receive-only channel that closes when Open is called.
func (g *Gate) C() <-chan struct{} {
	return g.ch
}

// Wait blocks until the gate opens or ctx is canceled.
func (g *Gate) Wait(ctx context.Context) error {
	select {
	case <-g.ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RunConcurrent starts n goroutines, waits until all n have arrived at a start
// barrier, releases them simultaneously, and returns any joined worker errors
// once every worker finishes. Workers return errors instead of calling
// testing.TB methods off the test goroutine.
func RunConcurrent(ctx context.Context, n int, fn func(ctx context.Context, worker int) error) error {
	if n <= 0 {
		return errors.New("runtimetest.RunConcurrent: n must be positive")
	}
	if fn == nil {
		return errors.New("runtimetest.RunConcurrent: nil worker function")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	ready := make(chan struct{}, n)
	start := make(chan struct{})
	errs := make([]error, n)

	var wg sync.WaitGroup
	wg.Add(n)
	for i := range n {
		go func(worker int) {
			defer wg.Done()
			ready <- struct{}{}
			select {
			case <-start:
			case <-ctx.Done():
				errs[worker] = ctx.Err()
				return
			}
			errs[worker] = fn(ctx, worker)
		}(i)
	}

	for range n {
		select {
		case <-ready:
		case <-ctx.Done():
			close(start)
			wg.Wait()
			return errors.Join(append(errs, ctx.Err())...)
		}
	}
	close(start)
	wg.Wait()

	var joined []error
	for i, err := range errs {
		if err != nil {
			joined = append(joined, fmt.Errorf("worker %d: %w", i, err))
		}
	}
	return errors.Join(joined...)
}

// Observer records public runtime.DecisionEvent notifications safely across
// concurrent goroutines so tests can verify lifecycle behavior without
// accessing private pool internals.
type Observer struct {
	mu     sync.Mutex
	events []runtime.DecisionEvent
}

// NewObserver creates an empty thread-safe Observer.
func NewObserver() *Observer {
	return &Observer{}
}

// Observe implements runtime.DecisionObserver.
func (o *Observer) Observe(_ context.Context, ev runtime.DecisionEvent) {
	if len(ev.Reasons) > 0 {
		ev.Reasons = slices.Clone(ev.Reasons)
	}
	o.mu.Lock()
	o.events = append(o.events, ev)
	o.mu.Unlock()
}

// Events returns a defensive snapshot of all recorded decision events.
func (o *Observer) Events() []runtime.DecisionEvent {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]runtime.DecisionEvent, len(o.events))
	for i, ev := range o.events {
		if len(ev.Reasons) > 0 {
			ev.Reasons = slices.Clone(ev.Reasons)
		}
		out[i] = ev
	}
	return out
}

// Count returns the number of recorded events matching kind, outcome, and
// optional reason (an empty reason matches any reason).
func (o *Observer) Count(kind runtime.DecisionEventKind, outcome, reason string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, ev := range o.events {
		if ev.Event == kind && ev.Outcome == outcome && (reason == "" || ev.Reason == reason) {
			n++
		}
	}
	return n
}

// Has reports whether at least one recorded event matches kind, outcome, and
// optional reason (an empty reason matches any reason).
func (o *Observer) Has(kind runtime.DecisionEventKind, outcome, reason string) bool {
	return o.Count(kind, outcome, reason) > 0
}

// Reset clears all recorded events.
func (o *Observer) Reset() {
	o.mu.Lock()
	o.events = nil
	o.mu.Unlock()
}

// WithObserver returns a copy of cfg wired to a new Observer while preserving
// any existing cfg.Observer via runtime.CombineObservers.
func WithObserver(cfg runtime.Config) (runtime.Config, *Observer) {
	obs := NewObserver()
	cfg.Observer = runtime.CombineObservers(cfg.Observer, obs.Observe)
	return cfg, obs
}

// StatsDelta computes the difference of monotonic counters between before and
// after while preserving instantaneous gauges (ActiveRenders, IdleVMs) from
// after.
func StatsDelta(before, after runtime.Stats) runtime.Stats {
	return runtime.Stats{
		ActiveRenders: after.ActiveRenders,
		IdleVMs:       after.IdleVMs,
		TotalRenders:  after.TotalRenders - before.TotalRenders,
		VMCreations:   after.VMCreations - before.VMCreations,
		VMRecycles:    after.VMRecycles - before.VMRecycles,
		VMEvictions:   after.VMEvictions - before.VMEvictions,
		BundleReloads: after.BundleReloads - before.BundleReloads,
	}
}

// Scenario identifies a standard runtime execution lifecycle mode for
// RunScenarios.
type Scenario string

const (
	// ScenarioFresh runs workload on single-use fresh VMs and
	// verifies every run creates and immediately retires its own VM without
	// pooling. Use for sensitive or tenant-scoped workloads.
	ScenarioFresh Scenario = "fresh"

	// ScenarioCold runs workload once on a cold pooled runtime with no prior
	// warmup and verifies initial bundle publication.
	ScenarioCold Scenario = "cold"

	// ScenarioWarm pre-warms idle VMs via Warmup and verifies workload executes
	// on an already-warm VM without creating an additional VM.
	ScenarioWarm Scenario = "warm"

	// ScenarioReused runs workload sequentially on a MaxIdle=1 runtime and
	// verifies the same pooled VM is reused across runs.
	ScenarioReused Scenario = "reused"

	// ScenarioConcurrent releases barrier-synchronized goroutines against a
	// shared runtime simultaneously and verifies clean concurrent execution.
	ScenarioConcurrent Scenario = "concurrent"
)

// AllScenarios returns all five execution scenarios (fresh, cold, warm, reused,
// concurrent) for audited pure/public workloads.
//
// Sensitive or tenant-scoped workloads must NOT run pooled scenarios; pass only
// []Scenario{ScenarioFresh} instead.
func AllScenarios() []Scenario {
	return []Scenario{
		ScenarioFresh,
		ScenarioCold,
		ScenarioWarm,
		ScenarioReused,
		ScenarioConcurrent,
	}
}

// WorkloadFunc executes one unit of test work against rt using opts.
// Implementations used with ScenarioConcurrent must be concurrency-safe and
// must return errors rather than calling testing.TB methods from worker
// goroutines.
type WorkloadFunc func(ctx context.Context, rt *runtime.Runtime, opts runtime.CallOptions) error

// RunScenarios runs workload as a subtest for each requested Scenario, creating
// an isolated real *runtime.Runtime and asserting public Stats and
// DecisionObserver lifecycle invariants for each mode.
func RunScenarios(t *testing.T, baseCfg runtime.Config, scenarios []Scenario, workload WorkloadFunc) {
	t.Helper()
	if len(scenarios) == 0 {
		t.Fatal("runtimetest.RunScenarios: at least one scenario is required")
	}
	if workload == nil {
		t.Fatal("runtimetest.RunScenarios: nil workload")
	}

	for _, scenario := range scenarios {
		t.Run(string(scenario), func(t *testing.T) {
			switch scenario {
			case ScenarioFresh:
				runFreshScenario(t, baseCfg, workload)
			case ScenarioCold:
				runColdScenario(t, baseCfg, workload)
			case ScenarioWarm:
				runWarmScenario(t, baseCfg, workload)
			case ScenarioReused:
				runReusedScenario(t, baseCfg, workload)
			case ScenarioConcurrent:
				runConcurrentScenario(t, baseCfg, workload)
			default:
				t.Fatalf("runtimetest.RunScenarios: unknown scenario %q", scenario)
			}
		})
	}
}

func runFreshScenario(t *testing.T, baseCfg runtime.Config, workload WorkloadFunc) {
	t.Helper()
	cfg, obs := WithObserver(baseCfg)
	cfg.Execution = runtime.Fresh()
	rt := New(t, cfg)
	ctx := Context(t)
	opts := runtime.CallOptions{}

	if err := workload(ctx, rt, opts); err != nil {
		t.Fatalf("fresh run 1 failed: %v", err)
	}
	s1 := rt.Stats()
	if s1.IdleVMs != 0 {
		t.Fatalf("fresh run 1 left %d idle VMs, want 0", s1.IdleVMs)
	}
	if s1.VMCreations < 1 || s1.TotalRenders < 1 {
		t.Fatalf("fresh run 1 stats = %+v, want VMCreations>=1 and TotalRenders>=1", s1)
	}

	if err := workload(ctx, rt, opts); err != nil {
		t.Fatalf("fresh run 2 failed: %v", err)
	}
	s2 := rt.Stats()
	if s2.IdleVMs != 0 {
		t.Fatalf("fresh run 2 left %d idle VMs, want 0", s2.IdleVMs)
	}
	if s2.VMCreations <= s1.VMCreations {
		t.Fatalf("fresh run 2 reused VM: before=%+v after=%+v", s1, s2)
	}
	if retired := obs.Count(runtime.EventLifecycle, "vm_retired", "fresh_vm"); retired < 2 {
		t.Fatalf("fresh_vm retirements = %d, want >= 2 (events=%+v)", retired, obs.Events())
	}
}

func runColdScenario(t *testing.T, baseCfg runtime.Config, workload WorkloadFunc) {
	t.Helper()
	cfg, obs := WithObserver(baseCfg)
	if _, ok := cfg.Normalized().Execution.(runtime.PoolConfig); !ok {
		cfg.Execution = runtime.Pooled()
	}
	rt := New(t, cfg)
	ctx := Context(t)

	if rev := rt.Revision(); rev != 0 {
		t.Fatalf("cold runtime revision = %d, want 0", rev)
	}
	if before := rt.Stats(); before.VMCreations != 0 || before.IdleVMs != 0 {
		t.Fatalf("cold runtime initial stats = %+v, want zero creations and idle VMs", before)
	}

	if err := workload(ctx, rt, runtime.CallOptions{}); err != nil {
		t.Fatalf("cold run failed: %v", err)
	}
	after := rt.Stats()
	if rt.Revision() < 1 || after.VMCreations < 1 || after.TotalRenders < 1 {
		t.Fatalf("cold run stats=%+v revision=%d, want published revision and >=1 VM creation", after, rt.Revision())
	}
	if !obs.Has(runtime.EventLifecycle, "revision_published", "initial") {
		t.Fatalf("missing initial revision_published event: %+v", obs.Events())
	}
}

func runWarmScenario(t *testing.T, baseCfg runtime.Config, workload WorkloadFunc) {
	t.Helper()
	cfg, obs := WithObserver(baseCfg)
	if _, ok := cfg.Normalized().Execution.(runtime.PoolConfig); !ok {
		cfg.Execution = runtime.Pooled()
	}
	norm := cfg.Normalized()
	rt := New(t, cfg)
	ctx := Context(t)

	Warmup(t, rt, norm.Execution.(runtime.PoolConfig).MaxIdle)
	before := rt.Stats()
	if before.IdleVMs < 1 {
		t.Fatalf("warm runtime IdleVMs = %d, want >= 1", before.IdleVMs)
	}
	if !obs.Has(runtime.EventLifecycle, "vm_created", "") {
		t.Fatalf("missing vm_created event after Warmup: %+v", obs.Events())
	}

	if err := workload(ctx, rt, runtime.CallOptions{}); err != nil {
		t.Fatalf("warm run failed: %v", err)
	}
	delta := StatsDelta(before, rt.Stats())
	if delta.TotalRenders < 1 {
		t.Fatalf("warm run delta = %+v, want TotalRenders >= 1", delta)
	}
	if delta.VMCreations != 0 {
		t.Fatalf("warm run created %d new VMs instead of using warm pool (before=%+v after=%+v)", delta.VMCreations, before, rt.Stats())
	}
}

func runReusedScenario(t *testing.T, baseCfg runtime.Config, workload WorkloadFunc) {
	t.Helper()
	cfg, obs := WithObserver(baseCfg)
	if _, ok := cfg.Normalized().Execution.(runtime.PoolConfig); !ok {
		cfg.Execution = runtime.Pooled()
	}
	p, _ := cfg.Normalized().Execution.(runtime.PoolConfig)
	p.MaxIdle = 1
	cfg.Execution = p
	if p.MaxRunsPerVM == 1 {
		t.Fatal("runtimetest.RunScenarios(reused): MaxRunsPerVM=1 prevents VM reuse")
	}
	rt := New(t, cfg)
	ctx := Context(t)

	if err := workload(ctx, rt, runtime.CallOptions{}); err != nil {
		t.Fatalf("reused run 1 failed: %v", err)
	}
	s1 := rt.Stats()
	if s1.IdleVMs != 1 || s1.VMCreations < 1 {
		t.Fatalf("reused run 1 stats = %+v, want IdleVMs=1 and VMCreations>=1", s1)
	}

	if err := workload(ctx, rt, runtime.CallOptions{}); err != nil {
		t.Fatalf("reused run 2 failed: %v", err)
	}
	s2 := rt.Stats()
	if s2.IdleVMs != 1 {
		t.Fatalf("reused run 2 IdleVMs = %d, want 1", s2.IdleVMs)
	}
	if s2.TotalRenders <= s1.TotalRenders {
		t.Fatalf("reused run 2 did not execute: before=%+v after=%+v", s1, s2)
	}
	if s2.VMCreations != s1.VMCreations {
		t.Fatalf("reused run 2 created a new VM instead of reusing idle VM: before=%+v after=%+v", s1, s2)
	}
	if freshRetires := obs.Count(runtime.EventLifecycle, "vm_retired", "fresh_vm"); freshRetires != 0 {
		t.Fatalf("reused scenario observed %d fresh_vm retirements, want 0", freshRetires)
	}
}

func runConcurrentScenario(t *testing.T, baseCfg runtime.Config, workload WorkloadFunc) {
	t.Helper()
	cfg, _ := WithObserver(baseCfg)
	if _, ok := cfg.Normalized().Execution.(runtime.PoolConfig); !ok {
		cfg.Execution = runtime.Pooled()
	}
	norm := cfg.Normalized()
	workers := norm.MaxConcurrent
	if workers <= 0 || workers > 4 {
		workers = 4
	}
	if workers < 2 {
		workers = 2
	}
	rt := New(t, cfg)
	ctx := Context(t)

	err := RunConcurrent(ctx, workers, func(ctx context.Context, _ int) error {
		return workload(ctx, rt, runtime.CallOptions{})
	})
	if err != nil {
		t.Fatalf("concurrent run failed: %v", err)
	}
	stats := rt.Stats()
	if stats.ActiveRenders != 0 {
		t.Fatalf("concurrent run left ActiveRenders=%d, want 0", stats.ActiveRenders)
	}
	if stats.TotalRenders < int64(workers) {
		t.Fatalf("concurrent run TotalRenders=%d, want >= %d", stats.TotalRenders, workers)
	}
}
