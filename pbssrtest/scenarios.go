package pbssrtest

import (
	"context"
	"fmt"
	"testing"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/runtime/runtimetest"
)

// Scenario identifies an explicit SSR VM execution lifecycle mode for
// RunRendererScenarios.
type Scenario string

const (
	// ScenarioFresh runs the workload twice with private fresh isolation and verifies
	// that every render uses a single-use VM (IdleVMs == 0, VMCreations
	// increments, and fresh_vm isolation/retirement events are observed).
	// Required for sensitive, authenticated, or tenant-scoped routes.
	ScenarioFresh Scenario = "fresh"

	// ScenarioCold runs the workload once on a cold renderer (Revision == 0,
	// zero prior warmup or validation) with Public + IsolationAllowPooled options and
	// verifies initial bundle publication.
	ScenarioCold Scenario = "cold"

	// ScenarioWarm pre-warms idle VMs via Warmup and verifies the workload
	// executes on an already-warm pooled VM (VMCreations delta == 0) using
	// explicit Public + IsolationAllowPooled options.
	ScenarioWarm Scenario = "warm"

	// ScenarioPooled runs the workload twice sequentially on a PoolSize=1
	// renderer with explicit Public + IsolationAllowPooled options and verifies the
	// same pooled VM is reused without creating a second VM.
	ScenarioPooled Scenario = "pooled"

	// ScenarioConcurrent releases barrier-synchronized goroutines against a
	// shared renderer simultaneously with Public + IsolationAllowPooled options and
	// verifies clean concurrent execution with ActiveRenders returning to 0.
	ScenarioConcurrent Scenario = "concurrent"
)

// PublicScenarios returns all five SSR lifecycle scenarios (fresh, cold, warm,
// pooled, concurrent) for audited public/pure routes.
//
// Sensitive, authenticated, or tenant-scoped routes must NOT run pooled
// scenarios; pass []Scenario{ScenarioFresh} instead.
func PublicScenarios() []Scenario {
	return []Scenario{
		ScenarioFresh,
		ScenarioCold,
		ScenarioWarm,
		ScenarioPooled,
		ScenarioConcurrent,
	}
}

// RendererWorkloadFunc executes one SSR test operation against r using opts.
// Callers may add request-specific fields (such as Origin or Context with
// ContextIsPublic) on top of opts, but must preserve opts.Policy so scenario
// invariants remain intact.
//
// Implementations used with ScenarioConcurrent must be concurrency-safe and
// return errors rather than calling testing.TB methods off the test goroutine.
type RendererWorkloadFunc func(ctx context.Context, r *pbssr.Renderer, opts pbssr.FetchOptions) error

// RunRendererScenarios runs workload as a subtest for each requested Scenario,
// creating an isolated real *pbssr.Renderer with production security defaults
// intact and asserting public Stats and DecisionObserver invariants for each
// execution mode.
func RunRendererScenarios(t *testing.T, baseCfg pbssr.Config, scenarios []Scenario, workload RendererWorkloadFunc) {
	t.Helper()
	if len(scenarios) == 0 {
		t.Fatal("pbssrtest.RunRendererScenarios: at least one scenario is required")
	}
	if workload == nil {
		t.Fatal("pbssrtest.RunRendererScenarios: nil workload")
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
			case ScenarioPooled:
				runPooledScenario(t, baseCfg, workload)
			case ScenarioConcurrent:
				runConcurrentScenario(t, baseCfg, workload)
			default:
				t.Fatalf("pbssrtest.RunRendererScenarios: unknown scenario %q", scenario)
			}
		})
	}
}

func runFreshScenario(t *testing.T, baseCfg pbssr.Config, workload RendererWorkloadFunc) {
	t.Helper()
	cfg, obs := WithRendererObserver(baseCfg)
	r := newRendererUnvalidated(t, cfg)
	ctx := Context(t)
	opts := pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Private, Isolation: pbssr.IsolationFresh, Cache: pbssr.CachePolicyBypass}}

	if err := workload(ctx, r, opts); err != nil {
		t.Fatalf("fresh run 1 failed: %v", err)
	}
	s1 := r.Stats()
	if s1.IdleVMs != 0 {
		t.Fatalf("fresh run 1 left %d idle VMs, want 0", s1.IdleVMs)
	}
	if s1.VMCreations < 1 || s1.TotalRenders < 1 {
		t.Fatalf("fresh run 1 stats = %+v, want VMCreations>=1 and TotalRenders>=1", s1)
	}

	if err := workload(ctx, r, opts); err != nil {
		t.Fatalf("fresh run 2 failed: %v", err)
	}
	s2 := r.Stats()
	if s2.IdleVMs != 0 {
		t.Fatalf("fresh run 2 left %d idle VMs, want 0", s2.IdleVMs)
	}
	if s2.VMCreations <= s1.VMCreations {
		t.Fatalf("fresh run 2 reused VM: before=%+v after=%+v", s1, s2)
	}
	if isolated := obs.Count(pbssr.EventIsolationDecision, "fresh_vm", ""); isolated < 2 {
		t.Fatalf("fresh_vm isolation decisions = %d, want >= 2 (events=%+v)", isolated, obs.Events())
	}
	if retired := obs.Count(pbssr.EventLifecycle, "vm_retired", "fresh_vm"); retired < 2 {
		t.Fatalf("fresh_vm retirements = %d, want >= 2 (events=%+v)", retired, obs.Events())
	}
}

func runColdScenario(t *testing.T, baseCfg pbssr.Config, workload RendererWorkloadFunc) {
	t.Helper()
	cfg, obs := WithRendererObserver(baseCfg)
	r := newRendererUnvalidated(t, cfg)
	ctx := Context(t)

	if rev := r.Runtime().Revision(); rev != 0 {
		t.Fatalf("cold renderer revision = %d, want 0", rev)
	}
	if before := r.Stats(); before.VMCreations != 0 || before.IdleVMs != 0 {
		t.Fatalf("cold renderer initial stats = %+v, want zero creations and idle VMs", before)
	}

	opts := pbssr.FetchOptions{
		Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled},
	}
	if err := workload(ctx, r, opts); err != nil {
		t.Fatalf("cold run failed: %v", err)
	}
	after := r.Stats()
	if r.Runtime().Revision() < 1 || after.VMCreations < 1 || after.TotalRenders < 1 {
		t.Fatalf("cold run stats=%+v revision=%d, want published revision and >=1 VM creation", after, r.Runtime().Revision())
	}
	if !obs.Has(pbssr.EventLifecycle, "revision_published", "initial") {
		t.Fatalf("missing initial revision_published event: %+v", obs.Events())
	}
}

func runWarmScenario(t *testing.T, baseCfg pbssr.Config, workload RendererWorkloadFunc) {
	t.Helper()
	cfg, obs := WithRendererObserver(baseCfg)
	r := newRendererUnvalidated(t, cfg)
	ctx := Context(t)

	poolSize := r.EffectiveConfig().Runtime.PoolSize
	WarmupRenderer(t, r, poolSize)
	before := r.Stats()
	if before.IdleVMs < 1 {
		t.Fatalf("warm renderer IdleVMs = %d, want >= 1", before.IdleVMs)
	}
	if !obs.Has(pbssr.EventLifecycle, "vm_created", "") {
		t.Fatalf("missing vm_created event after Warmup: %+v", obs.Events())
	}

	opts := pbssr.FetchOptions{
		Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled},
	}
	if err := workload(ctx, r, opts); err != nil {
		t.Fatalf("warm run failed: %v", err)
	}
	delta := StatsDelta(before, r.Stats())
	if delta.TotalRenders < 1 {
		t.Fatalf("warm run delta = %+v, want TotalRenders >= 1", delta)
	}
	if delta.VMCreations != 0 {
		t.Fatalf("warm run created %d new VMs instead of reusing warm pool (check privacy signals/options; before=%+v after=%+v events=%+v)", delta.VMCreations, before, r.Stats(), obs.Events())
	}
	if !obs.Has(pbssr.EventIsolationDecision, "reusable_vm", "public_pooled") {
		t.Fatalf("warm run missing reusable_vm/public_pooled isolation decision: %+v", obs.Events())
	}
}

func runPooledScenario(t *testing.T, baseCfg pbssr.Config, workload RendererWorkloadFunc) {
	t.Helper()
	cfg, obs := WithRendererObserver(baseCfg)
	cfg.Runtime.PoolSize = 1
	cfg.Runtime.PoolSize = 1
	r := newRendererUnvalidated(t, cfg)
	if r.EffectiveConfig().Runtime.MaxRendersPerVM == 1 {
		t.Fatal("pbssrtest.RunRendererScenarios(pooled): MaxRendersPerVM=1 prevents VM reuse")
	}
	ctx := Context(t)
	opts := pbssr.FetchOptions{
		Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled},
	}

	if err := workload(ctx, r, opts); err != nil {
		t.Fatalf("pooled run 1 failed: %v", err)
	}
	s1 := r.Stats()
	if s1.IdleVMs != 1 || s1.VMCreations < 1 {
		t.Fatalf("pooled run 1 stats = %+v, want IdleVMs=1 and VMCreations>=1 (events=%+v)", s1, obs.Events())
	}

	if err := workload(ctx, r, opts); err != nil {
		t.Fatalf("pooled run 2 failed: %v", err)
	}
	s2 := r.Stats()
	if s2.IdleVMs != 1 {
		t.Fatalf("pooled run 2 IdleVMs = %d, want 1", s2.IdleVMs)
	}
	if s2.TotalRenders <= s1.TotalRenders {
		t.Fatalf("pooled run 2 did not execute: before=%+v after=%+v", s1, s2)
	}
	if s2.VMCreations != s1.VMCreations {
		t.Fatalf("pooled run 2 created a new VM instead of reusing idle VM: before=%+v after=%+v", s1, s2)
	}
	if freshRetires := obs.Count(pbssr.EventLifecycle, "vm_retired", "fresh_vm"); freshRetires != 0 {
		t.Fatalf("pooled scenario observed %d fresh_vm retirements, want 0", freshRetires)
	}
	if reused := obs.Count(pbssr.EventIsolationDecision, "reusable_vm", "public_pooled"); reused < 2 {
		t.Fatalf("pooled scenario reusable_vm decisions = %d, want >= 2 (events=%+v)", reused, obs.Events())
	}
}

func runConcurrentScenario(t *testing.T, baseCfg pbssr.Config, workload RendererWorkloadFunc) {
	t.Helper()
	cfg, _ := WithRendererObserver(baseCfg)
	r := newRendererUnvalidated(t, cfg)
	workers := r.EffectiveConfig().Runtime.MaxConcurrent
	if workers <= 0 || workers > 4 {
		workers = 4
	}
	if workers < 2 {
		workers = 2
	}
	ctx := Context(t)
	opts := pbssr.FetchOptions{
		Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled},
	}

	err := runtimetest.RunConcurrent(ctx, workers, func(ctx context.Context, _ int) error {
		return workload(ctx, r, opts)
	})
	if err != nil {
		t.Fatalf("concurrent run failed: %v", fmt.Errorf("%w", err))
	}
	stats := r.Stats()
	if stats.ActiveRenders != 0 {
		t.Fatalf("concurrent run left ActiveRenders=%d, want 0", stats.ActiveRenders)
	}
	if stats.TotalRenders < int64(workers) {
		t.Fatalf("concurrent run TotalRenders=%d, want >= %d", stats.TotalRenders, workers)
	}
}
