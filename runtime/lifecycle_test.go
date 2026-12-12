package runtime_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

const lifecycleBundle = "var __PB_SSR__ = {fail(){throw Error('failure')}}"

func TestLifecycle(t *testing.T) {
	const started = "init start1 start2 "
	const ran = started + "execute end2 end1 "
	const dispose = "dispose2 dispose1"
	for _, tc := range []struct {
		name, want string
		fails      bool
	}{
		{"reuse", ran + "reset2 reset1 start1 start2 execute end2 end1 reset2 reset1 " + dispose, false},
		{"fresh", ran + dispose, false},
		{"recycle", ran + dispose, false},
		{"js error", ran + dispose, true},
		{"callback panic", ran + dispose, true},
		{"cancel", ran + dispose, true},
		{"start error", started + "end2 end1 " + dispose, true},
		{"start panic", "init start1 end2 end1 " + dispose, true},
		{"end panic", ran + dispose, true},
		{"reset panic", ran + "reset2 reset1 " + dispose, true},
		{"dispose panic", ran + dispose, true},
		{"module error", "init " + dispose, true},
		{"module panic", "init " + dispose, true},
		{"init hook error", "init " + dispose, true},
		{"bundle error", "init " + dispose, true},
		{"missing entry", "init " + dispose, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			panicAt := map[string]string{
				"start panic": "start1", "callback panic": "execute",
				"end panic": "end2", "reset panic": "reset2",
				"dispose panic": "dispose2", "module panic": "init",
			}[tc.name]
			var events []string
			record := func(event string) {
				events = append(events, event)
				if event == panicAt {
					panic(event)
				}
			}
			failure := errors.New("failed")
			var sub context.Context
			mod := runtime.ModuleFunc(func(v *runtime.VM) error {
				for _, id := range []string{"1", "2"} {
					v.OnDispose(func() { record("dispose" + id) })
					v.OnRunStart(func(ctx context.Context) error {
						if !v.InRun() || v.Context() != ctx {
							t.Error("start outside run")
						}
						sub = v.SubContext()
						record("start" + id)
						if id == "2" && tc.name == "start error" {
							return failure
						}
						return nil
					})
					v.OnRunEnd(func() {
						if v.InRun() || sub.Err() == nil {
							t.Error("task context still active")
						}
						record("end" + id)
					})
					v.OnReset(func() { record("reset" + id) })
				}
				record("init")
				if tc.name == "module error" {
					return failure
				}
				return nil
			})
			r := newTestRuntime(t, lifecycleBundle, func(c *runtime.Config) {
				c.Modules = []runtime.Module{mod}
				switch tc.name {
				case "recycle":
					c.MaxRendersPerVM = 1
				case "bundle error":
					c.BundleBytes = []byte("throw Error('init')")
				case "missing entry":
					c.BundleBytes = []byte("var other = {}")
				case "init hook error":
					c.OnInitVM = func(*goja.Runtime) error { return failure }
				}
			})
			run := func() error {
				opts := runtime.RunOptions{FreshVM: tc.name == "fresh" || tc.name == "dispose panic"}
				return r.Run(ctx, opts, func(_ context.Context, v *runtime.VM) error {
					record("execute")
					switch tc.name {
					case "cancel":
						cancel()
					case "js error":
						_, err := v.CallEntry(v.Entry(), "fail")
						return err
					}
					return nil
				})
			}
			err := run()
			if (err != nil) != tc.fails {
				t.Fatalf("run error = %v", err)
			}
			if tc.name == "start error" && !errors.Is(err, failure) {
				t.Fatal(err)
			}
			if tc.name == "reuse" {
				if err := run(); err != nil {
					t.Fatal(err)
				}
			} else if r.Stats().IdleVMs != 0 {
				t.Fatal("unexpected idle VM")
			}
			if err := r.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(events, " "); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLifecycleTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		events := ""
		r := newTestRuntime(t, lifecycleBundle, func(c *runtime.Config) {
			c.Modules = []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
				v.OnRunEnd(func() { events += "end " })
				v.OnReset(func() { events += "reset " })
				v.OnDispose(func() { events += "dispose" })
				return nil
			})}
		})
		err := r.Run(t.Context(), runtime.RunOptions{Timeout: time.Second}, func(ctx context.Context, _ *runtime.VM) error {
			<-ctx.Done()
			return nil
		})
		if !errors.Is(err, context.DeadlineExceeded) || events != "end dispose" {
			t.Fatalf("%v, %q", err, events)
		}
	})
}

func TestFailedWarmupDisposes(t *testing.T) {
	for _, mode := range []string{"error", "panic", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			disposed := 0
			r := newTestRuntime(t, lifecycleBundle, func(c *runtime.Config) {
				c.Modules = []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
					v.OnDispose(func() { disposed++ })
					v.OnRunEnd(func() { t.Error("warmup ran end hook") })
					switch mode {
					case "panic":
						panic(mode)
					case "cancel":
						cancel()
						return nil
					default:
						return errors.New(mode)
					}
				})}
			})
			if err := r.Warmup(ctx, 1); err == nil || disposed != 1 || r.Stats().IdleVMs != 0 {
				t.Fatalf("err=%v disposed=%d", err, disposed)
			}
		})
	}
}
