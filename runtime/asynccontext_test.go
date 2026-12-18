package runtime_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

type testContextProvider struct {
	current string
}

func (p *testContextProvider) Capture() any {
	if p.current == "" {
		return nil
	}
	return p.current
}

func (p *testContextProvider) Restore(snapshot any) func() {
	prev := p.current
	if s, ok := snapshot.(string); ok {
		p.current = s
	} else {
		p.current = ""
	}
	return func() {
		p.current = prev
	}
}

func newTestContextModule() runtime.Module {
	return runtime.ModuleFunc(func(v *runtime.VM) error {
		p := &testContextProvider{}
		if err := v.SetAsyncContextProvider(p); err != nil {
			return err
		}
		v.OnRunEnd(func() { p.current = "" })
		v.OnReset(func() { p.current = "" })
		v.OnDispose(func() { p.current = "" })

		vm := v.Goja()
		if err := vm.Set("__ctxGet", func() string {
			return p.current
		}); err != nil {
			return err
		}
		return vm.Set("__ctxRun", func(call goja.FunctionCall) goja.Value {
			val := call.Argument(0).String()
			fn, ok := goja.AssertFunction(call.Argument(1))
			if !ok {
				panic(vm.NewTypeError("__ctxRun requires a callback"))
			}
			prev := p.current
			p.current = val
			defer func() { p.current = prev }()
			res, err := fn(goja.Undefined())
			if err != nil {
				panic(err)
			}
			return res
		})
	})
}

func TestSetAsyncContextProviderValidationAndDuplicateRejection(t *testing.T) {
	t.Run("nil provider rejected", func(t *testing.T) {
		r := newTestRuntime(t, `globalThis.__PB_SSR__ = { ok() { return true; } };`, func(c *runtime.Config) {
			c.Modules = []runtime.Module{
				runtime.ModuleFunc(func(v *runtime.VM) error {
					return v.SetAsyncContextProvider(nil)
				}),
			}
		})
		err := r.Validate(t.Context())
		if !errors.Is(err, runtime.ErrNilAsyncContextProvider) {
			t.Fatalf("Validate err = %v, want ErrNilAsyncContextProvider", err)
		}
	})

	t.Run("duplicate provider rejected without overwriting and runs earlier OnDispose", func(t *testing.T) {
		var disposed bool
		first := &testContextProvider{}
		second := &testContextProvider{}
		r := newTestRuntime(t, `globalThis.__PB_SSR__ = { ok() { return true; } };`, func(c *runtime.Config) {
			c.Modules = []runtime.Module{
				runtime.ModuleFunc(func(v *runtime.VM) error {
					if err := v.SetAsyncContextProvider(first); err != nil {
						return err
					}
					v.OnDispose(func() { disposed = true })
					return nil
				}),
				runtime.ModuleFunc(func(v *runtime.VM) error {
					return v.SetAsyncContextProvider(second)
				}),
			}
		})
		err := r.Validate(t.Context())
		if !errors.Is(err, runtime.ErrDuplicateAsyncContextProvider) {
			t.Fatalf("Validate err = %v, want ErrDuplicateAsyncContextProvider", err)
		}
		if !disposed {
			t.Fatal("earlier module OnDispose did not run after duplicate provider rejection")
		}
		if r.Revision() != 0 {
			t.Fatalf("Revision = %d, want 0", r.Revision())
		}
	})

	t.Run("duplicate registration during same module preserves first provider", func(t *testing.T) {
		first := &testContextProvider{}
		second := &testContextProvider{}
		r := newTestRuntime(t, `
			globalThis.__PB_SSR__ = {
				async check() {
					return await __ctxRun("first-active", async () => {
						await Promise.resolve();
						return __ctxGet();
					});
				},
			};
		`, func(c *runtime.Config) {
			c.Modules = []runtime.Module{
				runtime.ModuleFunc(func(v *runtime.VM) error {
					if err := v.SetAsyncContextProvider(first); err != nil {
						return err
					}
					if err := v.SetAsyncContextProvider(second); !errors.Is(err, runtime.ErrDuplicateAsyncContextProvider) {
						return fmt.Errorf("duplicate registration returned %v, want ErrDuplicateAsyncContextProvider", err)
					}
					vm := v.Goja()
					_ = vm.Set("__ctxGet", func() string { return first.current })
					_ = vm.Set("__ctxRun", func(call goja.FunctionCall) goja.Value {
						fn, _ := goja.AssertFunction(call.Argument(1))
						prev := first.current
						first.current = call.Argument(0).String()
						defer func() { first.current = prev }()
						res, err := fn(goja.Undefined())
						if err != nil {
							panic(err)
						}
						return res
					})
					return nil
				}),
			}
		})
		got, err := runtime.Call[string](r, t.Context(), "check")
		if err != nil || got != "first-active" {
			t.Fatalf("got %q, err=%v, want first-active", got, err)
		}
	})

	t.Run("disposed VM rejects SetAsyncContextProvider", func(t *testing.T) {
		var disposeErr error
		r := newTestRuntime(t, `globalThis.__PB_SSR__ = { ok() { return true; } };`, func(c *runtime.Config) {
			c.Modules = []runtime.Module{
				runtime.ModuleFunc(func(v *runtime.VM) error {
					v.OnDispose(func() {
						disposeErr = v.SetAsyncContextProvider(&testContextProvider{})
					})
					return nil
				}),
			}
		})
		if err := r.Validate(t.Context()); err != nil {
			t.Fatalf("Validate failed: %v", err)
		}
		if !errors.Is(disposeErr, runtime.ErrDisposedVM) {
			t.Fatalf("SetAsyncContextProvider during dispose = %v, want ErrDisposedVM", disposeErr)
		}
	})
}

func TestAsyncContextPropagationAcrossBoundaries(t *testing.T) {
	// Barrier ensures two DispatchAsync tasks overlap concurrently in Go.
	bothStarted := make(chan struct{})
	var startedOnce sync.Once
	var startedCount int
	var mu sync.Mutex

	asyncMod := runtime.ModuleFunc(func(v *runtime.VM) error {
		vm := v.Goja()
		return vm.Set("__asyncOp", func(call goja.FunctionCall) goja.Value {
			label := call.Argument(0).String()
			p, resolve, reject := vm.NewPromise()
			_, err := v.DispatchAsync(func(ctx context.Context) func() {
				mu.Lock()
				startedCount++
				if startedCount == 2 {
					startedOnce.Do(func() { close(bothStarted) })
				}
				mu.Unlock()
				select {
				case <-bothStarted:
				case <-ctx.Done():
					return func() { _ = reject(vm.NewGoError(ctx.Err())) }
				}
				return func() {
					// Completion runs on VM owner with captured async context restored.
					ctxVal, _ := vm.RunString("__ctxGet()")
					_ = resolve(label + ":" + ctxVal.String())
				}
			})
			if err != nil {
				_ = reject(vm.NewGoError(err))
			}
			return vm.ToValue(p)
		})
	})

	r := newTestRuntime(t, `
		globalThis.__PB_SSR__ = {
			async testAll() {
				const promiseRes = await __ctxRun("promise-ctx", async () => {
					await Promise.resolve();
					return __ctxGet();
				});

				const microRes = await __ctxRun("micro-ctx", () => new Promise((resolve) => {
					queueMicrotask(() => resolve(__ctxGet()));
				}));

				const timerRes = await __ctxRun("timer-ctx", () => new Promise((resolve) => {
					setTimeout(() => resolve(__ctxGet()), 0);
				}));

				const immediateRes = await __ctxRun("immediate-ctx", () => new Promise((resolve) => {
					setImmediate(() => resolve(__ctxGet()));
				}));

				const intervalRes = await __ctxRun("interval-ctx", () => new Promise((resolve) => {
					let id;
					id = setInterval(() => {
						clearInterval(id);
						resolve(__ctxGet());
					}, 0);
				}));

				const mcRes = await new Promise((resolve) => {
					const ch = new MessageChannel();
					ch.port2.onmessage = (ev) => resolve(ev.data + ":" + __ctxGet());
					__ctxRun("mc-post-ctx", () => ch.port1.postMessage("msg"));
				});

				const dispatchRes = await Promise.all([
					__ctxRun("dispatch-A", async () => {
						const res = await __asyncOp("op1");
						return res + "|after=" + __ctxGet();
					}),
					__ctxRun("dispatch-B", async () => {
						const res = await __asyncOp("op2");
						return res + "|after=" + __ctxGet();
					}),
				]);

				return {
					promiseRes,
					microRes,
					timerRes,
					immediateRes,
					intervalRes,
					mcRes,
					dispatchRes,
					outside: __ctxGet(),
				};
			},
		};
	`, func(c *runtime.Config) {
		c.Modules = []runtime.Module{newTestContextModule(), asyncMod}
	})

	type result struct {
		PromiseRes   string   `json:"promiseRes"`
		MicroRes     string   `json:"microRes"`
		TimerRes     string   `json:"timerRes"`
		ImmediateRes string   `json:"immediateRes"`
		IntervalRes  string   `json:"intervalRes"`
		MCRes        string   `json:"mcRes"`
		DispatchRes  []string `json:"dispatchRes"`
		Outside      string   `json:"outside"`
	}

	got, err := runtime.Call[result](r, t.Context(), "testAll")
	if err != nil {
		t.Fatalf("Call(testAll) failed: %v", err)
	}
	if got.PromiseRes != "promise-ctx" ||
		got.MicroRes != "micro-ctx" ||
		got.TimerRes != "timer-ctx" ||
		got.ImmediateRes != "immediate-ctx" ||
		got.IntervalRes != "interval-ctx" ||
		got.MCRes != "msg:mc-post-ctx" ||
		got.Outside != "" {
		t.Fatalf("unexpected boundary results: %+v", got)
	}
	if len(got.DispatchRes) != 2 ||
		got.DispatchRes[0] != "op1:dispatch-A|after=dispatch-A" ||
		got.DispatchRes[1] != "op2:dispatch-B|after=dispatch-B" {
		t.Fatalf("unexpected DispatchAsync results: %+v", got.DispatchRes)
	}
}

func TestAsyncContextGenerationExpiry(t *testing.T) {
	t.Run("leaked pending promise from run 1 cannot resurrect context in pooled run 2", func(t *testing.T) {
		r := newTestRuntime(t, `
			let leakedResolve = null;
			let observedFromLeaked = "unset";
			globalThis.__PB_SSR__ = {
				run1() {
					const p = new Promise((resolve) => { leakedResolve = resolve; });
					__ctxRun("secret-run-1", () => {
						p.then(() => {
							observedFromLeaked = __ctxGet();
						});
					});
					return "armed";
				},
				async run2(wrap) {
					if (wrap) {
						let afterResolve = "";
						await __ctxRun("active-run-2", async () => {
							leakedResolve();
							await Promise.resolve();
							afterResolve = __ctxGet();
						});
						return { observed: observedFromLeaked, afterResolve };
					}
					leakedResolve();
					await Promise.resolve();
					return { observed: observedFromLeaked, afterResolve: __ctxGet() };
				},
			};
		`, func(c *runtime.Config) {
			c.Execution = runtime.PoolConfig{MaxIdle: 1, MaxRunsPerVM: 10}
			c.Modules = []runtime.Module{newTestContextModule()}
		})

		if got, err := runtime.CallWithOptions[string](r, t.Context(), runtime.CallOptions{}, "run1"); err != nil || got != "armed" {
			t.Fatalf("run1: %q, %v", got, err)
		}
		// Run 2 resolves the leaked Promise from Run 1 while inside its own context.
		// The expired Run 1 snapshot MUST be discarded (""), and Run 2's own context
		// MUST be restored after the leaked callback exits.
		type run2Res struct {
			Observed     string `json:"observed"`
			AfterResolve string `json:"afterResolve"`
		}
		got, err := runtime.CallWithOptions[run2Res](r, t.Context(), runtime.CallOptions{}, "run2", true)
		if err != nil {
			t.Fatalf("run2 failed: %v", err)
		}
		if got.Observed != "" {
			t.Fatalf("expired Run 1 context resurrected in Run 2: got %q, want empty", got.Observed)
		}
		if got.AfterResolve != "active-run-2" {
			t.Fatalf("Run 2 context corrupted after expired callback: got %q, want active-run-2", got.AfterResolve)
		}
		if st := r.Stats(); st.VMCreations != 1 {
			t.Fatalf("expected pooled VM reuse (VMCreations=1), got %+v", st)
		}
	})

	t.Run("cancellation discards active async work and expires generation", func(t *testing.T) {
		workerStarted := make(chan struct{})
		releaseWorker := make(chan struct{})
		defer close(releaseWorker)

		var staleCompletionRan bool
		asyncMod := runtime.ModuleFunc(func(v *runtime.VM) error {
			vm := v.Goja()
			return vm.Set("__waitAsync", func() goja.Value {
				p, resolve, _ := vm.NewPromise()
				_, err := v.DispatchAsync(func(ctx context.Context) func() {
					close(workerStarted)
					<-releaseWorker
					return func() {
						staleCompletionRan = true
						_ = resolve(__ctxGetValue(vm))
					}
				})
				if err != nil {
					panic(err)
				}
				return vm.ToValue(p)
			})
		})

		r := newTestRuntime(t, `
			globalThis.__PB_SSR__ = {
				slow() {
					return __ctxRun("canceled-req", () => __waitAsync());
				},
				clean() {
					return __ctxGet();
				},
			};
		`, func(c *runtime.Config) {
			c.Execution = runtime.PoolConfig{MaxIdle: 1}
			c.Modules = []runtime.Module{newTestContextModule(), asyncMod}
		})

		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			<-workerStarted
			cancel()
		}()
		_, err := runtime.Call[string](r, ctx, "slow")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("slow err = %v, want context.Canceled", err)
		}

		// Subsequent call gets a clean VM with empty async context.
		got, err := runtime.Call[string](r, t.Context(), "clean")
		if err != nil || got != "" {
			t.Fatalf("clean = %q, %v (want empty)", got, err)
		}
		if staleCompletionRan {
			t.Fatal("stale completion ran after cancellation")
		}
	})

	t.Run("recycle via MaxRunsPerVM and Shutdown clean up cleanly", func(t *testing.T) {
		r := newTestRuntime(t, `
			globalThis.__PB_SSR__ = {
				async echo(tag) {
					return await __ctxRun(tag, async () => {
						await Promise.resolve();
						return __ctxGet();
					});
				},
			};
		`, func(c *runtime.Config) {
			c.Execution = runtime.PoolConfig{MaxIdle: 1, MaxRunsPerVM: 1}
			c.Modules = []runtime.Module{newTestContextModule()}
		})

		for i := range 3 {
			want := fmt.Sprintf("req-%d", i)
			got, err := runtime.CallWithOptions[string](r, t.Context(), runtime.CallOptions{}, "echo", want)
			if err != nil || got != want {
				t.Fatalf("call %d: got %q, %v, want %q", i, got, err, want)
			}
		}
		if st := r.Stats(); st.VMRecycles != 3 || st.VMCreations != 3 {
			t.Fatalf("expected 3 recycled VMs, got %+v", st)
		}
		if err := r.Shutdown(t.Context()); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
	})

	t.Run("interrupt inside promise reaction unwinds tracker and disposes cleanly", func(t *testing.T) {
		var disposed bool
		r := newTestRuntime(t, `
			globalThis.__PB_SSR__ = {
				hangInThen() {
					return __ctxRun("hung-req", () => Promise.resolve().then(() => {
						while (true) {}
					}));
				},
			};
		`, func(c *runtime.Config) {
			c.Modules = []runtime.Module{
				newTestContextModule(),
				runtime.ModuleFunc(func(v *runtime.VM) error {
					v.OnDispose(func() { disposed = true })
					return nil
				}),
			}
		})

		_, err := runtime.CallWithOptions[string](r, t.Context(), runtime.CallOptions{Timeout: 50 * time.Millisecond}, "hangInThen")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("hangInThen err = %v, want context.DeadlineExceeded", err)
		}
		if !disposed {
			t.Fatal("interrupted VM was not disposed")
		}
	})
}

func __ctxGetValue(vm *goja.Runtime) string {
	val, err := vm.RunString("__ctxGet()")
	if err != nil || val == nil {
		return ""
	}
	return val.String()
}

func TestAsyncContextConcurrentPoolRace(t *testing.T) {
	asyncMod := runtime.ModuleFunc(func(v *runtime.VM) error {
		vm := v.Goja()
		return vm.Set("__hop", func(call goja.FunctionCall) goja.Value {
			tag := call.Argument(0).String()
			p, resolve, reject := vm.NewPromise()
			_, err := v.DispatchAsync(func(ctx context.Context) func() {
				return func() {
					_ = resolve(tag + ":" + __ctxGetValue(vm))
				}
			})
			if err != nil {
				_ = reject(vm.NewGoError(err))
			}
			return vm.ToValue(p)
		})
	})

	r := newTestRuntime(t, `
		globalThis.__PB_SSR__ = {
			async work(id) {
				const before = __ctxGet();
				const out = await __ctxRun(id, async () => {
					const a = await __hop("h1");
					const b = await new Promise((resolve) => setTimeout(() => resolve(__ctxGet()), 0));
					const c = await __hop("h2");
					return [a, b, c, __ctxGet()].join("|");
				});
				const after = __ctxGet();
				return before + "->" + out + "->" + after;
			},
		};
	`, func(c *runtime.Config) {
		c.MaxConcurrent = 4
		c.Execution = runtime.PoolConfig{MaxIdle: 4, MaxRunsPerVM: 8}
		c.AcquireTimeout = 5 * time.Second
		c.Modules = []runtime.Module{newTestContextModule(), asyncMod}
	})

	const workers = 24
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id := fmt.Sprintf("req-%02d", idx)
			got, err := runtime.CallWithOptions[string](r, t.Context(), runtime.CallOptions{}, "work", id)
			if err != nil {
				errs <- fmt.Errorf("%s: %w", id, err)
				return
			}
			want := fmt.Sprintf("->h1:%s|%s|h2:%s|%s->", id, id, id, id)
			if got != want {
				errs <- fmt.Errorf("%s: got %q, want %q", id, got, want)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if err := r.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if st := r.Stats(); st.ActiveRenders != 0 || st.IdleVMs != 0 {
		t.Fatalf("unexpected stats after shutdown: %+v", st)
	}
}

type panicCaptureProvider struct {
	testContextProvider
	panicNext bool
}

func (p *panicCaptureProvider) Capture() any {
	if p.panicNext {
		p.panicNext = false
		panic("capture failed")
	}
	return p.testContextProvider.Capture()
}

func TestAsyncContextCapturePanicReleasesWorkerSlot(t *testing.T) {
	provider := &panicCaptureProvider{panicNext: true}
	r := newTestRuntime(t, `globalThis.__PB_SSR__ = {};`, func(c *runtime.Config) {
		c.MaxAsyncWorkers = 1
		c.Modules = []runtime.Module{
			runtime.ModuleFunc(func(v *runtime.VM) error {
				return v.SetAsyncContextProvider(provider)
			}),
		}
	})
	worker := func(context.Context) func() { return nil }
	dispatch := func(_ context.Context, v *runtime.VM) error {
		_, err := v.DispatchAsync(worker)
		return err
	}
	if err := r.Run(t.Context(), runtime.RunOptions{}, dispatch); err == nil || !strings.Contains(err.Error(), "capture failed") {
		t.Fatalf("dispatch error = %v, want capture panic", err)
	}
	if err := r.Run(t.Context(), runtime.RunOptions{}, dispatch); err != nil {
		t.Fatalf("worker slot unavailable after capture panic: %v", err)
	}
}
