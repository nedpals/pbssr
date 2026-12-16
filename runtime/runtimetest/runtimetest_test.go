package runtimetest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
	"github.com/nedpals/playground/pbssr/runtime/runtimetest"
)

// fakeTB wraps a real testing.TB to intercept Cleanup and failure calls so
// helper cleanup behavior can be verified deterministically on test failure.
type fakeTB struct {
	testing.TB
	mu       sync.Mutex
	cleanups []func()
	failed   bool
	logs     []string
}

func newFakeTB(tb testing.TB) *fakeTB {
	return &fakeTB{TB: tb}
}

func (f *fakeTB) Helper() {}

func (f *fakeTB) Cleanup(fn func()) {
	f.mu.Lock()
	f.cleanups = append(f.cleanups, fn)
	f.mu.Unlock()
}

func (f *fakeTB) Fail() {
	f.mu.Lock()
	f.failed = true
	f.mu.Unlock()
}

func (f *fakeTB) Failed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failed
}

func (f *fakeTB) Errorf(format string, args ...any) {
	f.mu.Lock()
	f.failed = true
	f.logs = append(f.logs, fmt.Sprintf(format, args...))
	f.mu.Unlock()
}

func (f *fakeTB) Fatalf(format string, args ...any) {
	f.Errorf(format, args...)
	panic(errFakeFatal{})
}

func (f *fakeTB) Fatal(args ...any) {
	f.mu.Lock()
	f.failed = true
	f.logs = append(f.logs, fmt.Sprint(args...))
	f.mu.Unlock()
	panic(errFakeFatal{})
}

type errFakeFatal struct{}

func (f *fakeTB) runCleanups() {
	for {
		f.mu.Lock()
		n := len(f.cleanups)
		if n == 0 {
			f.mu.Unlock()
			return
		}
		fn := f.cleanups[n-1]
		f.cleanups = f.cleanups[:n-1]
		f.mu.Unlock()
		fn()
	}
}

func TestCleanupRunsDeterministicallyOnFailureAndSubtestCompletion(t *testing.T) {
	t.Run("cleanup runs on simulated test failure", func(t *testing.T) {
		var disposed atomic.Int32
		fake := newFakeTB(t)

		cfg, obs := runtimetest.WithObserver(runtime.Config{
			PoolSize: 2,
			Bundle:   runtimetest.BundleSource("cleanup.cjs", `globalThis.__PB_SSR__ = { ping() { return "pong"; } };`),
			Modules: []runtime.Module{
				runtime.ModuleFunc(func(v *runtime.VM) error {
					v.OnDispose(func() {
						disposed.Add(1)
					})
					return nil
				}),
			},
		})

		rt := runtimetest.New(fake, cfg)
		runtimetest.Warmup(fake, rt, 2)
		if rt.Stats().IdleVMs != 2 {
			t.Fatalf("IdleVMs = %d, want 2", rt.Stats().IdleVMs)
		}

		// Simulate the test failing with Fatalf before reaching the end.
		func() {
			defer func() {
				r := recover()
				if _, ok := r.(errFakeFatal); !ok {
					t.Fatalf("expected simulated fatal panic, got %v", r)
				}
			}()
			fake.Fatalf("simulated test failure")
		}()

		if !fake.Failed() {
			t.Fatal("expected fakeTB to be marked failed")
		}
		if disposed.Load() != 0 {
			t.Fatalf("disposed before cleanup = %d, want 0", disposed.Load())
		}

		// Go's testing runner executes registered cleanups in LIFO order even after Fatalf.
		fake.runCleanups()

		if disposed.Load() != 2 {
			t.Fatalf("disposed after cleanup = %d, want 2", disposed.Load())
		}
		if !obs.Has(runtime.EventLifecycle, "closed", "close") {
			t.Fatalf("missing closed event after cleanup: %+v", obs.Events())
		}
		if retired := obs.Count(runtime.EventLifecycle, "vm_retired", "closed"); retired != 2 {
			t.Fatalf("closed retirements = %d, want 2", retired)
		}
		if _, err := rt.Call(t.Context(), "ping"); !errors.Is(err, runtime.ErrClosed) {
			t.Fatalf("Call after cleanup err = %v, want runtime.ErrClosed", err)
		}
	})

	t.Run("cleanup runs on subtest completion", func(t *testing.T) {
		var disposed atomic.Int32
		var rt *runtime.Runtime
		var obs *runtimetest.Observer

		t.Run("inner", func(t *testing.T) {
			var cfg runtime.Config
			cfg, obs = runtimetest.WithObserver(runtime.Config{
				PoolSize: 1,
				Bundle:   runtimetest.BundleSource("sub.cjs", `globalThis.__PB_SSR__ = { ok() { return true; } };`),
				Modules: []runtime.Module{
					runtime.ModuleFunc(func(v *runtime.VM) error {
						v.OnDispose(func() { disposed.Add(1) })
						return nil
					}),
				},
			})
			rt = runtimetest.New(t, cfg)
			got, err := runtimetest.CallPooled[bool](rt, runtimetest.Context(t), "ok")
			if err != nil || !got {
				t.Fatalf("ok() = %v, %v", got, err)
			}
		})

		// Subtest cleanup has completed deterministically before t.Run returns.
		if disposed.Load() != 1 {
			t.Fatalf("disposed after subtest = %d, want 1", disposed.Load())
		}
		if !obs.Has(runtime.EventLifecycle, "closed", "close") {
			t.Fatalf("missing closed event after subtest: %+v", obs.Events())
		}
		if _, err := rt.Call(t.Context(), "ok"); !errors.Is(err, runtime.ErrClosed) {
			t.Fatalf("Call after subtest err = %v, want runtime.ErrClosed", err)
		}
	})
}

func TestNoEscapedGojaValuesAfterVMDisposal(t *testing.T) {
	type payload struct {
		Name  string   `json:"name"`
		Items []string `json:"items"`
	}

	var disposed atomic.Int32
	cfg := runtime.Config{
		PoolSize: 1,
		Bundle: runtimetest.BundleSource("detached.cjs", `
			const buf = new Uint8Array([10, 20, 30, 40, 50]);
			globalThis.__PB_SSR__ = {
				data() {
					return { name: "detached", items: ["a", "b"] };
				},
				bytes() {
					return buf.subarray(1, 4);
				},
				fail() {
					const err = new Error("js failure");
					err.code = "E_DETACHED";
					throw err;
				},
			};
		`),
		Modules: []runtime.Module{
			runtime.ModuleFunc(func(v *runtime.VM) error {
				v.OnDispose(func() { disposed.Add(1) })
				return nil
			}),
		},
	}

	rt := runtimetest.New(t, cfg)
	ctx := runtimetest.Context(t)

	gotPayload, err := runtimetest.CallFresh[payload](rt, ctx, "data")
	if err != nil {
		t.Fatalf("CallFresh(data): %v", err)
	}
	gotBytes, err := runtimetest.CallBytesFresh(rt, ctx, "bytes")
	if err != nil {
		t.Fatalf("CallBytesFresh(bytes): %v", err)
	}
	_, failErr := runtimetest.CallFresh[string](rt, ctx, "fail")
	if failErr == nil {
		t.Fatal("expected error from fail()")
	}

	// Fully shut down and dispose all VMs before inspecting/mutating returned values.
	runtimetest.Shutdown(t, rt)
	if disposed.Load() != 3 {
		t.Fatalf("disposed = %d, want 3", disposed.Load())
	}

	if gotPayload.Name != "detached" || len(gotPayload.Items) != 2 || gotPayload.Items[0] != "a" {
		t.Fatalf("payload corrupted after disposal: %+v", gotPayload)
	}
	gotPayload.Items[0] = "mutated"

	if !bytes.Equal(gotBytes, []byte{20, 30, 40}) {
		t.Fatalf("bytes corrupted after disposal: %v", gotBytes)
	}
	gotBytes[0] = 99

	var jsErr *runtime.JSError
	if !errors.As(failErr, &jsErr) {
		t.Fatalf("expected *runtime.JSError, got %T: %v", failErr, failErr)
	}
	if jsErr.Code != "E_DETACHED" || jsErr.Message != "js failure" {
		t.Fatalf("jsErr = %+v", jsErr)
	}
}

func TestEvalSnippetsAsyncPromisesErrorsAndBytes(t *testing.T) {
	t.Parallel()

	t.Run("async await with arguments and zero-delay timer", func(t *testing.T) {
		t.Parallel()
		got, err := runtimetest.Eval[string](t, nil, runtime.Config{}, `
			const prefix = arguments[0];
			const value = await new Promise((resolve) => {
				setTimeout(() => resolve("settled"), 0);
			});
			return prefix + ":" + value; // trailing comment must not break wrapper
		`, "ok")
		if err != nil {
			t.Fatalf("Eval failed: %v", err)
		}
		if got != "ok:settled" {
			t.Fatalf("got %q, want %q", got, "ok:settled")
		}
	})

	t.Run("EvalRaw distinguishes undefined and null", func(t *testing.T) {
		t.Parallel()
		undef, err := runtimetest.EvalRaw(t, nil, runtime.Config{}, `const x = 1;`)
		if err != nil {
			t.Fatalf("EvalRaw(undefined) err = %v", err)
		}
		if undef != nil {
			t.Fatalf("EvalRaw(undefined) = %q, want nil", undef)
		}

		nullVal, err := runtimetest.EvalRaw(t, nil, runtime.Config{}, `return null;`)
		if err != nil {
			t.Fatalf("EvalRaw(null) err = %v", err)
		}
		if string(nullVal) != "null" {
			t.Fatalf("EvalRaw(null) = %q, want %q", nullVal, "null")
		}
	})

	t.Run("EvalBytes returns copied Uint8Array bytes", func(t *testing.T) {
		t.Parallel()
		got, err := runtimetest.EvalBytes(t, nil, runtime.Config{}, `
			const encoded = new TextEncoder().encode(await Promise.resolve(arguments[0]));
			return encoded.subarray(0, 5);
		`, "hello-world")
		if err != nil {
			t.Fatalf("EvalBytes failed: %v", err)
		}
		if string(got) != "hello" {
			t.Fatalf("EvalBytes = %q, want %q", got, "hello")
		}
	})

	t.Run("Exec runs side effects without JSON serialization", func(t *testing.T) {
		t.Parallel()
		var called atomic.Bool
		cfg := runtime.Config{
			Modules: []runtime.Module{
				runtime.ModuleFunc(func(v *runtime.VM) error {
					return v.Goja().Set("mark", func() { called.Store(true) })
				}),
			},
		}
		// Returning a cyclic object succeeds because Exec skips JSON.stringify.
		err := runtimetest.Exec(t, nil, cfg, `
			mark();
			const cyclic = {};
			cyclic.self = cyclic;
			return cyclic;
		`)
		if err != nil {
			t.Fatalf("Exec failed: %v", err)
		}
		if !called.Load() {
			t.Fatal("side effect did not execute")
		}
	})

	t.Run("rejected promise surfaces structured JSError", func(t *testing.T) {
		t.Parallel()
		_, err := runtimetest.Eval[string](t, nil, runtime.Config{}, `
			const err = new Error("bad input");
			err.code = "E_BAD_INPUT";
			throw err;
		`)
		if err == nil {
			t.Fatal("expected error")
		}
		var jsErr *runtime.JSError
		if !errors.As(err, &jsErr) {
			t.Fatalf("expected *runtime.JSError, got %T: %v", err, err)
		}
		if jsErr.Code != "E_BAD_INPUT" || jsErr.Message != "bad input" {
			t.Fatalf("jsErr = %+v", jsErr)
		}
	})

	t.Run("custom GlobalName and SnippetBundle reuse", func(t *testing.T) {
		t.Parallel()
		got, err := runtimetest.Eval[int](t, nil, runtime.Config{
			GlobalName: "__CUSTOM_SNIPPET__",
		}, `return arguments[0] + arguments[1];`, 20, 22)
		if err != nil || got != 42 {
			t.Fatalf("Eval(custom global) = %d, %v", got, err)
		}

		rt := runtimetest.New(t, runtime.Config{
			Bundle: runtimetest.SnippetBundle("math.cjs", `return await Promise.resolve(arguments[0] * 3);`),
		})
		res, err := runtimetest.CallPooled[int](rt, runtimetest.Context(t), runtimetest.SnippetEntry, 7)
		if err != nil || res != 21 {
			t.Fatalf("SnippetBundle call = %d, %v", res, err)
		}
	})

	t.Run("invalid ES2020 syntax is rejected by real Goja parser", func(t *testing.T) {
		t.Parallel()
		rt := runtimetest.New(t, runtime.Config{
			// Raw bundle with top-level await fails real ES2020 parsing (no fake top-level await).
			Bundle: runtimetest.BundleSource("tla.cjs", `const x = await Promise.resolve(1); globalThis.__PB_SSR__ = { x };`),
		})
		err := rt.Validate(runtimetest.Context(t))
		if err == nil || !strings.Contains(err.Error(), "compile bundle") {
			t.Fatalf("expected ES2020 compile error, got %v", err)
		}
	})

	t.Run("production security defaults are preserved", func(t *testing.T) {
		t.Parallel()
		type defaults struct {
			WindowType string `json:"windowType"`
		}
		got, err := runtimetest.Eval[defaults](t, nil, runtime.Config{}, `
			return { windowType: typeof window };
		`)
		if err != nil {
			t.Fatalf("Eval failed: %v", err)
		}
		if got.WindowType != "undefined" {
			t.Fatalf("typeof window = %q, want undefined (production default)", got.WindowType)
		}

		// Verify stray globals are cleaned between pooled runs (DisableGlobalCleanup=false by default).
		rt := runtimetest.New(t, runtime.Config{
			PoolSize: 1,
			Bundle: runtimetest.BundleSource("globals.cjs", `
				globalThis.__PB_SSR__ = {
					check() {
						const leaked = typeof globalThis.__stray_test_var !== 'undefined';
						globalThis.__stray_test_var = 'leaked';
						return leaked;
					},
				};
			`),
		})
		ctx := runtimetest.Context(t)
		first, err := runtimetest.CallPooled[bool](rt, ctx, "check")
		if err != nil || first {
			t.Fatalf("first check = %v, %v", first, err)
		}
		second, err := runtimetest.CallPooled[bool](rt, ctx, "check")
		if err != nil || second {
			t.Fatalf("second check = %v, %v (stray global leaked)", second, err)
		}
	})
}

func TestBundleMapFSWithSourceMap(t *testing.T) {
	t.Parallel()

	// Valid v3 source map mapping line 2 col 1 (`new Error('mapped')`) to src/app.ts:2:1.
	sourceMap := `{"version":3,"sources":["src/app.ts"],"names":[],"mappings":";AACA,oBAAA"}`
	bundle := runtimetest.BundleMapFS(map[string]string{
		"server/entry.cjs":     "globalThis.__PB_SSR__ = { boom() { const e =\nnew Error('mapped');\nthrow e; } };\n//# sourceMappingURL=entry.cjs.map\n",
		"server/entry.cjs.map": sourceMap,
	}, "server/entry.cjs")

	rt := runtimetest.New(t, runtime.Config{Bundle: bundle})
	runtimetest.Validate(t, rt)

	_, err := runtimetest.CallFresh[string](rt, runtimetest.Context(t), "boom")
	if err == nil {
		t.Fatal("expected error from boom()")
	}
	var jsErr *runtime.JSError
	if !errors.As(err, &jsErr) {
		t.Fatalf("expected *runtime.JSError, got %T: %v", err, err)
	}
	if !strings.Contains(jsErr.Stack, "src/app.ts") {
		t.Fatalf("expected source-mapped stack containing src/app.ts, got:\n%s", jsErr.Stack)
	}
}

func TestRunScenariosPureAndSensitiveWorkloads(t *testing.T) {
	t.Parallel()

	t.Run("pure workload runs all scenarios", func(t *testing.T) {
		t.Parallel()
		cfg := runtime.Config{
			Bundle: runtimetest.BundleSource("pure.cjs", `
				globalThis.__PB_SSR__ = {
					async double(n) {
						return await Promise.resolve(n * 2);
					},
				};
			`),
		}
		runtimetest.RunScenarios(t, cfg, runtimetest.AllScenarios(), func(ctx context.Context, rt *runtime.Runtime, opts runtime.CallOptions) error {
			got, err := runtime.CallWithOptions[int](rt, ctx, opts, "double", 21)
			if err != nil {
				return err
			}
			if got != 42 {
				return fmt.Errorf("double(21) = %d, want 42", got)
			}
			return nil
		})
	})

	t.Run("sensitive workload requires fresh VM isolation", func(t *testing.T) {
		t.Parallel()
		// Module-scoped JS variable simulates accidental closure state that a
		// pooled VM would retain across runs, whereas fresh VMs isolate it.
		cfg := runtime.Config{
			Bundle: runtimetest.BundleSource("sensitive.cjs", `
				let lastSecret = null;
				globalThis.__PB_SSR__ = {
					handle(secret) {
						const prior = lastSecret;
						lastSecret = secret;
						return { prior, current: secret };
					},
				};
			`),
		}

		type res struct {
			Prior   *string `json:"prior"`
			Current string  `json:"current"`
		}
		var seq atomic.Int32
		runtimetest.RunScenarios(t, cfg, []runtimetest.Scenario{runtimetest.ScenarioFresh}, func(ctx context.Context, rt *runtime.Runtime, opts runtime.CallOptions) error {
			secret := fmt.Sprintf("token-%d", seq.Add(1))
			got, err := runtime.CallWithOptions[res](rt, ctx, opts, "handle", secret)
			if err != nil {
				return err
			}
			if got.Prior != nil {
				return fmt.Errorf("secret leaked across runs: prior=%q current=%q", *got.Prior, got.Current)
			}
			return nil
		})
	})
}

func TestParallelSafetyNoSharedGlobalState(t *testing.T) {
	t.Parallel()

	for i := range 8 {
		t.Run(fmt.Sprintf("worker-%d", i), func(t *testing.T) {
			t.Parallel()
			expected := fmt.Sprintf("tenant-%d", i)

			cfg, obs := runtimetest.WithObserver(runtime.Config{
				PoolSize: 2,
				Bundle: runtimetest.BundleSource(fmt.Sprintf("worker-%d.cjs", i), `
					globalThis.__PB_SSR__ = {
						async echo(v) { return await Promise.resolve(v); },
					};
				`),
			})
			rt := runtimetest.New(t, cfg)
			ctx := runtimetest.Context(t)

			gotPooled, err := runtimetest.CallPooled[string](rt, ctx, "echo", expected)
			if err != nil || gotPooled != expected {
				t.Fatalf("CallPooled = %q, %v (want %q)", gotPooled, err, expected)
			}
			gotFresh, err := runtimetest.CallFresh[string](rt, ctx, "echo", expected)
			if err != nil || gotFresh != expected {
				t.Fatalf("CallFresh = %q, %v (want %q)", gotFresh, err, expected)
			}
			gotEval, err := runtimetest.Eval[string](t, ctx, runtime.Config{}, `return await Promise.resolve(arguments[0]);`, expected)
			if err != nil || gotEval != expected {
				t.Fatalf("Eval = %q, %v (want %q)", gotEval, err, expected)
			}
			if !obs.Has(runtime.EventLifecycle, "vm_retired", "fresh_vm") {
				t.Fatalf("expected fresh_vm retirement in isolated observer: %+v", obs.Events())
			}
		})
	}
}

func TestGateRunConcurrentObserverAndStatsDelta(t *testing.T) {
	t.Parallel()

	t.Run("Gate is idempotent and respects context cancellation", func(t *testing.T) {
		t.Parallel()
		g := runtimetest.NewGate()
		canceledCtx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := g.Wait(canceledCtx); !errors.Is(err, context.Canceled) {
			t.Fatalf("Wait(canceled) = %v, want context.Canceled", err)
		}
		g.Open()
		g.Open() // must not panic
		if err := g.Wait(runtimetest.Context(t)); err != nil {
			t.Fatalf("Wait(open) = %v", err)
		}
	})

	t.Run("RunConcurrent synchronizes start and joins worker errors", func(t *testing.T) {
		t.Parallel()
		var started atomic.Int32
		allStarted := runtimetest.NewGate()
		sentinel := errors.New("worker boom")

		err := runtimetest.RunConcurrent(runtimetest.Context(t), 4, func(ctx context.Context, worker int) error {
			if started.Add(1) == 4 {
				allStarted.Open()
			}
			if err := allStarted.Wait(ctx); err != nil {
				return err
			}
			if worker == 2 {
				return sentinel
			}
			return nil
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("RunConcurrent err = %v, want %v", err, sentinel)
		}
	})

	t.Run("WithObserver preserves existing observer and StatsDelta diffs counters", func(t *testing.T) {
		t.Parallel()
		var existingCount atomic.Int32
		base := runtime.Config{
			PoolSize: 1,
			Bundle:   runtimetest.BundleSource("obs.cjs", `globalThis.__PB_SSR__ = { ping() { return 1; } };`),
			Observer: func(context.Context, runtime.DecisionEvent) {
				existingCount.Add(1)
			},
		}
		cfg, obs := runtimetest.WithObserver(base)
		rt := runtimetest.New(t, cfg)
		ctx := runtimetest.Context(t)

		runtimetest.Warmup(t, rt, 1)
		before := rt.Stats()

		if err := runtimetest.InvokePooled(rt, ctx, "ping"); err != nil {
			t.Fatalf("InvokePooled: %v", err)
		}
		if err := runtimetest.InvokeFresh(rt, ctx, "ping"); err != nil {
			t.Fatalf("InvokeFresh: %v", err)
		}

		delta := runtimetest.StatsDelta(before, rt.Stats())
		if delta.TotalRenders != 2 || delta.VMCreations != 1 || delta.IdleVMs != 1 {
			t.Fatalf("StatsDelta = %+v, want TotalRenders=2 VMCreations=1 IdleVMs=1", delta)
		}
		if existingCount.Load() == 0 || len(obs.Events()) == 0 {
			t.Fatalf("observers not invoked: existing=%d obs=%d", existingCount.Load(), len(obs.Events()))
		}
		obs.Reset()
		if len(obs.Events()) != 0 {
			t.Fatalf("Reset did not clear observer: %+v", obs.Events())
		}
	})
}

func TestInvokeAndCallBytesHelpers(t *testing.T) {
	t.Parallel()

	var logCalls atomic.Int32
	rt := runtimetest.New(t, runtime.Config{
		PoolSize: 1,
		Bundle: runtimetest.BundleSource("helpers.cjs", `
			globalThis.__PB_SSR__ = {
				sideEffect(v) { record(v); },
				rawBytes(text) { return new TextEncoder().encode(text); },
			};
		`),
		Modules: []runtime.Module{
			runtime.ModuleFunc(func(v *runtime.VM) error {
				return v.Goja().Set("record", func(call goja.FunctionCall) goja.Value {
					logCalls.Add(1)
					return goja.Undefined()
				})
			}),
		},
	})
	ctx := runtimetest.Context(t)

	if err := runtimetest.InvokePooled(rt, ctx, "sideEffect", "a"); err != nil {
		t.Fatalf("InvokePooled: %v", err)
	}
	if err := runtimetest.InvokeFresh(rt, ctx, "sideEffect", "b"); err != nil {
		t.Fatalf("InvokeFresh: %v", err)
	}
	if err := runtimetest.RunPooled(rt, ctx, func(_ context.Context, v *runtime.VM) error {
		_, err := v.CallEntry(v.Entry(), "sideEffect", v.Goja().ToValue("c"))
		return err
	}); err != nil {
		t.Fatalf("RunPooled: %v", err)
	}
	if err := runtimetest.RunFresh(rt, ctx, func(_ context.Context, v *runtime.VM) error {
		_, err := v.CallEntry(v.Entry(), "sideEffect", v.Goja().ToValue("d"))
		return err
	}); err != nil {
		t.Fatalf("RunFresh: %v", err)
	}
	if logCalls.Load() != 4 {
		t.Fatalf("logCalls = %d, want 4", logCalls.Load())
	}

	b1, err := runtimetest.CallBytesPooled(rt, ctx, "rawBytes", "pooled")
	if err != nil || string(b1) != "pooled" {
		t.Fatalf("CallBytesPooled = %q, %v", b1, err)
	}
	b2, err := runtimetest.CallBytesFresh(rt, ctx, "rawBytes", "fresh")
	if err != nil || string(b2) != "fresh" {
		t.Fatalf("CallBytesFresh = %q, %v", b2, err)
	}

	// Ensure json.RawMessage returned by EvalRaw is standard JSON.
	raw, err := runtimetest.EvalRaw(t, ctx, runtime.Config{}, `return { ok: true };`)
	if err != nil {
		t.Fatalf("EvalRaw: %v", err)
	}
	var obj map[string]bool
	if err := json.Unmarshal(raw, &obj); err != nil || !obj["ok"] {
		t.Fatalf("EvalRaw json = %q, err = %v", raw, err)
	}

	// ContextWithTimeout bounds duration cleanly.
	shortCtx := runtimetest.ContextWithTimeout(t, 250*time.Millisecond)
	if _, ok := shortCtx.Deadline(); !ok {
		t.Fatal("expected deadline from ContextWithTimeout")
	}
}
