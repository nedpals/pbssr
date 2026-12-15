package runtime_test

import (
	"context"
	"errors"
	"testing"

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
				c.Modules = []runtime.Module{mod}
			})
			err := r.Run(t.Context(), runtime.RunOptions{AllowPooledVM: phase != "fresh"}, func(context.Context, *runtime.VM) error { return nil })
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
				setTimeout(() => log.push("delayed"), 100);
				const id = setImmediate(() => log.push("expired"));
				try {
					setTimeout(() => {}, 0);
					throw Error("expected refusal");
				} catch (err) {
					if (!String(err).includes("pending timer limit")) throw err;
				}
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
	`, func(c *runtime.Config) { c.MaxPendingTimers = 2 })
	if err := r.Warmup(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if out, err := r.CallWithOptions(t.Context(), runtime.CallOptions{AllowPooledVM: true}, "run"); err != nil || string(out) != `["init","done"]` {
		t.Fatalf("run: %s, %v", out, err)
	}
	if out, err := r.CallWithOptions(t.Context(), runtime.CallOptions{AllowPooledVM: true}, "next"); err != nil || string(out) != `"next"` {
		t.Fatalf("next: %s, %v", out, err)
	}
}
