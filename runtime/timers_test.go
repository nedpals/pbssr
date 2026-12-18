package runtime_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr/runtime"
)

func TestExpiredTimers(t *testing.T) {
	for _, phase := range []string{"init error", "start error", "fresh", "reset panic", "reuse"} {
		t.Run(phase, func(t *testing.T) {
			var fired int
			failure := errors.New("failed")
			mod := runtime.ModuleFunc(func(v *runtime.VM) error {
				check := func() {
					if err := v.DrainZeroTimers(nil); err != nil {
						t.Error(err)
					}
				}
				v.OnDispose(check)
				v.OnRunEnd(check)
				v.OnReset(func() {
					if phase == "reset panic" {
						panic("failed")
					}
				})
				schedule := func() {
					if _, err := v.Goja().RunString("setImmediate(fire)"); err != nil {
						t.Error(err)
					}
				}
				v.OnRunStart(func(context.Context) error {
					schedule()
					if phase == "start error" {
						return failure
					}
					return nil
				})
				if err := v.Goja().Set("fire", func() { fired++ }); err != nil {
					return err
				}
				if phase == "init error" {
					schedule()
					return failure
				}
				return nil
			})
			r := newTestRuntime(t, lifecycleBundle, func(c *runtime.Config) {
				if phase != "fresh" {
					c.Execution = runtime.Pooled()
				}
				c.Modules = []runtime.Module{mod}
			})
			err := r.Run(t.Context(), runtime.RunOptions{}, func(context.Context, *runtime.VM) error { return nil })
			if (err == nil) != (phase == "fresh" || phase == "reuse") {
				t.Fatalf("unexpected result %v", err)
			}
			if err := r.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
			if fired != 0 {
				t.Fatalf("expired timers fired %d times", fired)
			}
		})
	}
}

func TestPendingTimers(t *testing.T) {
	r := newTestRuntime(t, `
		const log = [];
		const init = setTimeout(() => log.push("init"), 0);
		var __PB_SSR__ = {
			run() {
				const delayed = setTimeout(() => log.push("delayed"), 100);
				try {
					setTimeout(() => {}, 0);
					throw Error("expected refusal");
				} catch (err) {
					if (!String(err).includes("pending timer limit")) throw err;
				}
				clearTimeout(delayed);
				const id = setImmediate(() => log.push("expired"));
				clearImmediate(id);
				for (let i = 0; i < 100; i++) clearTimeout(setTimeout(() => {}, 0));
				return new Promise(resolve => setImmediate(x => resolve(log.concat(x)), "done"));
			},
			next() {
				return new Promise(resolve => {
					setTimeout(resolve, 0, "next");
					clearTimeout(init);
				});
			}
		};
	`, func(c *runtime.Config) { c.Execution = runtime.Pooled(); c.MaxPendingTimers = 2 })
	if err := r.Warmup(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if out, err := r.CallWithOptions(t.Context(), runtime.CallOptions{}, "run"); err != nil || string(out) != `["init","done"]` {
		t.Fatalf("run: %s, %v", out, err)
	}
	if out, err := r.CallWithOptions(t.Context(), runtime.CallOptions{}, "next"); err != nil || string(out) != `"next"` {
		t.Fatalf("next: %s, %v", out, err)
	}
}

func TestPositiveDelayTimersRealClock(t *testing.T) {
	r := newTestRuntime(t, `
		var __PB_SSR__ = {
			async delayedArgs() {
				return await new Promise(resolve => setTimeout((a, b) => resolve(a + b), 8, "ok:", 42));
			},
			async intervalTicks() {
				const times = [];
				await new Promise(resolve => {
					let id;
					id = setInterval(tag => {
						times.push(tag + times.length);
						if (times.length === 3) {
							clearInterval(id);
							resolve();
						}
					}, 4, "t");
				});
				return times;
			},
			async clearedLong() {
				return await new Promise(resolve => {
					const id = setTimeout(() => resolve("too-late"), 5000);
					clearTimeout(id);
					setTimeout(() => resolve("good"), 5);
				});
			},
			async timeoutAborts() {
				const signal = AbortSignal.timeout(8);
				return await new Promise(resolve => {
					signal.addEventListener("abort", () => resolve(signal.reason.name + ":" + signal.reason.code));
				});
			}
		};
	`, func(c *runtime.Config) {
		c.RenderTimeout = 2 * time.Second
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	if got, err := runtime.Call[string](r, ctx, "delayedArgs"); err != nil || got != "ok:42" {
		t.Fatalf("delayedArgs = %q, %v", got, err)
	}
	if got, err := runtime.Call[[]string](r, ctx, "intervalTicks"); err != nil || len(got) != 3 || got[0] != "t0" || got[1] != "t1" || got[2] != "t2" {
		t.Fatalf("intervalTicks = %v, %v", got, err)
	}
	if got, err := runtime.Call[string](r, ctx, "clearedLong"); err != nil || got != "good" {
		t.Fatalf("clearedLong = %q, %v", got, err)
	}
	if got, err := runtime.Call[string](r, ctx, "timeoutAborts"); err != nil || got != "TimeoutError:23" {
		t.Fatalf("timeoutAborts = %q, %v", got, err)
	}
}

func TestTimerTickLimitRealClock(t *testing.T) {
	r := newTestRuntime(t, `
		var __PB_SSR__ = {
			async spin() {
				return await new Promise(() => {
					function tick() { setTimeout(tick, 0); }
					tick();
				});
			}
		};
	`, func(c *runtime.Config) {
		c.MaxTimerTicks = 5
		c.RenderTimeout = 2 * time.Second
	})
	_, err := r.Call(t.Context(), "spin")
	if !errors.Is(err, runtime.ErrTimerTickLimit) || err.Error() != "pbssr: timer tick limit reached" {
		t.Fatalf("spin err = %v, want ErrTimerTickLimit", err)
	}
}
