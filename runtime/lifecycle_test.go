package runtime_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
				if tc.name != "fresh" && tc.name != "dispose panic" {
					c.Execution = runtime.Pooled()
				}
				c.Modules = []runtime.Module{mod}
				switch tc.name {
				case "recycle":
					c.Execution = runtime.PoolConfig{MaxRunsPerVM: 1}
				case "bundle error":
					c.Bundle = runtime.BundleBytes("", []byte("throw Error('init')"))
				case "missing entry":
					c.Bundle = runtime.BundleBytes("", []byte("var other = {}"))
				case "init hook error":
					c.OnInitVM = func(*goja.Runtime) error { return failure }
				}
			})
			run := func() error {
				opts := runtime.RunOptions{}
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
				c.Execution = runtime.Pooled()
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

func TestMultiModuleOrderingAndGlobalSnapshot(t *testing.T) {
	var events []string
	record := func(ev string) { events = append(events, ev) }

	m1 := runtime.ModuleFunc(func(v *runtime.VM) error {
		record("init:m1")
		if err := v.Goja().Set("__m1", "one"); err != nil {
			return err
		}
		v.OnRunStart(func(context.Context) error { record("start:m1"); return nil })
		v.OnRunEnd(func() { record("end:m1") })
		v.OnReset(func() { record("reset:m1") })
		v.OnDispose(func() { record("dispose:m1") })
		return nil
	})
	m2 := runtime.ModuleFunc(func(v *runtime.VM) error {
		record("init:m2")
		if got := v.Goja().Get("__m1"); got == nil || got.String() != "one" {
			return errors.New("m2 did not see m1 global")
		}
		if err := v.Goja().Set("__m2", "two"); err != nil {
			return err
		}
		v.OnRunStart(func(context.Context) error { record("start:m2"); return nil })
		v.OnRunEnd(func() { record("end:m2") })
		v.OnReset(func() { record("reset:m2") })
		v.OnDispose(func() { record("dispose:m2") })
		return nil
	})

	modules := []runtime.Module{nil, m1, m2}
	r := newTestRuntime(t, `
		globalThis.__PB_SSR__ = {
			check() {
				const hadStray = typeof globalThis.__stray !== 'undefined';
				globalThis.__stray = 'temporary';
				return [globalThis.__m1, globalThis.__m2, globalThis.__onInit, String(hadStray)].join('|');
			},
		};
	`, func(c *runtime.Config) {
		c.Execution = runtime.PoolConfig{MaxIdle: 1}
		c.Modules = modules
		c.OnInitVM = func(vm *goja.Runtime) error {
			record("init:hook")
			if vm.Get("__m1").String() != "one" || vm.Get("__m2").String() != "two" {
				return errors.New("OnInitVM ran before modules")
			}
			return vm.Set("__onInit", "hooked")
		}
	})

	// Mutating the caller's slice after runtime.New must not alter the runtime.
	modules[1] = runtime.ModuleFunc(func(*runtime.VM) error {
		return errors.New("mutated module should not run")
	})

	for i := range 2 {
		got, err := runtime.CallWithOptions[string](r, t.Context(), runtime.CallOptions{}, "check")
		if err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
		if got != "one|two|hooked|false" {
			t.Fatalf("call %d got %q, want one|two|hooked|false", i, got)
		}
	}
	if st := r.Stats(); st.VMCreations != 1 || st.IdleVMs != 1 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if err := r.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	want := strings.Join([]string{
		"init:m1", "init:m2", "init:hook",
		"start:m1", "start:m2", "end:m2", "end:m1", "reset:m2", "reset:m1",
		"start:m1", "start:m2", "end:m2", "end:m1", "reset:m2", "reset:m1",
		"dispose:m2", "dispose:m1",
	}, " ")
	if got := strings.Join(events, " "); got != want {
		t.Fatalf("events:\n got: %s\nwant: %s", got, want)
	}
}

func TestMultiModuleInitFailureCleanup(t *testing.T) {
	for _, mode := range []string{"error", "panic"} {
		t.Run(mode, func(t *testing.T) {
			var events []string
			record := func(ev string) { events = append(events, ev) }
			failErr := errors.New("module2 boom")

			m1 := runtime.ModuleFunc(func(v *runtime.VM) error {
				record("init:m1")
				v.OnRunStart(func(context.Context) error { record("start:m1"); return nil })
				v.OnRunEnd(func() { record("end:m1") })
				v.OnReset(func() { record("reset:m1") })
				v.OnDispose(func() { record("dispose:m1") })
				return nil
			})
			m2 := runtime.ModuleFunc(func(v *runtime.VM) error {
				record("init:m2")
				// Register resource cleanup before failing midway.
				v.OnDispose(func() { record("dispose:m2") })
				if mode == "panic" {
					panic("m2 init panic")
				}
				return failErr
			})
			m3 := runtime.ModuleFunc(func(v *runtime.VM) error {
				record("init:m3")
				v.OnDispose(func() { record("dispose:m3") })
				return nil
			})

			r := newTestRuntime(t, `
				globalThis.__bundleRan = true;
				globalThis.__PB_SSR__ = { ok() { return true; } };
			`, func(c *runtime.Config) {
				c.Modules = []runtime.Module{m1, m2, m3}
				c.OnInitVM = func(*goja.Runtime) error {
					record("init:hook")
					return nil
				}
			})

			err := r.Validate(t.Context())
			if err == nil {
				t.Fatal("expected init failure")
			}
			if mode == "error" && !errors.Is(err, failErr) {
				t.Fatalf("err = %v, want %v", err, failErr)
			}
			if r.Revision() != 0 {
				t.Fatalf("Revision = %d, want 0 (partially initialized VM must not publish)", r.Revision())
			}
			if st := r.Stats(); st.VMCreations != 0 || st.IdleVMs != 0 {
				t.Fatalf("unexpected stats after failed init: %+v", st)
			}
			if got := strings.Join(events, " "); got != "init:m1 init:m2 dispose:m2 dispose:m1" {
				t.Fatalf("events = %q, want %q", got, "init:m1 init:m2 dispose:m2 dispose:m1")
			}
		})
	}
}

func TestMultiModuleReloadFailurePreservesPublishedPool(t *testing.T) {
	dir := t.TempDir()
	bundlePath := filepath.Join(dir, "entry.cjs")
	if err := os.WriteFile(bundlePath, []byte(`globalThis.__PB_SSR__ = { version() { return "v1"; } };`), 0o600); err != nil {
		t.Fatal(err)
	}

	failNext := false
	var disposals []string
	m1 := runtime.ModuleFunc(func(v *runtime.VM) error {
		v.OnDispose(func() { disposals = append(disposals, "m1") })
		return nil
	})
	m2 := runtime.ModuleFunc(func(v *runtime.VM) error {
		v.OnDispose(func() { disposals = append(disposals, "m2") })
		if failNext {
			return errors.New("m2 reload failed")
		}
		return nil
	})

	rt := runtime.New(runtime.Config{
		Bundle:    runtime.BundleFile(bundlePath).WithDevReload(),
		Execution: runtime.PoolConfig{MaxIdle: 1},
		Modules:   []runtime.Module{m1, m2},
	})
	defer rt.Close()

	got, err := runtime.CallWithOptions[string](rt, t.Context(), runtime.CallOptions{}, "version")
	if err != nil || got != "v1" {
		t.Fatalf("initial call: %q, %v", got, err)
	}
	rev1 := rt.Revision()
	if rev1 != 1 || rt.Stats().IdleVMs != 1 {
		t.Fatalf("rev=%d stats=%+v", rev1, rt.Stats())
	}

	// Modify bundle and fail module 2 during candidate init.
	failNext = true
	if err := os.WriteFile(bundlePath, []byte(`globalThis.__PB_SSR__ = { version() { return "v2"; } };`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.CallWithOptions[string](rt, t.Context(), runtime.CallOptions{}, "version"); err == nil {
		t.Fatal("expected reload failure")
	}
	// Candidate VM's m2 and m1 disposers ran; published v1 revision and idle VM remain intact.
	if got := strings.Join(disposals, ","); got != "m2,m1" {
		t.Fatalf("disposals = %q, want m2,m1", got)
	}
	if rt.Revision() != rev1 || rt.Stats().IdleVMs != 1 {
		t.Fatalf("published state altered after failed reload: rev=%d stats=%+v", rt.Revision(), rt.Stats())
	}

	// Restore v1 bytes and verify original pooled VM still serves cleanly.
	failNext = false
	if err := os.WriteFile(bundlePath, []byte(`globalThis.__PB_SSR__ = { version() { return "v1"; } };`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = runtime.CallWithOptions[string](rt, t.Context(), runtime.CallOptions{}, "version")
	if err != nil || got != "v1" {
		t.Fatalf("recovered call: %q, %v", got, err)
	}
	if err := rt.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if got := strings.Join(disposals, ","); got != "m2,m1,m2,m1" {
		t.Fatalf("final disposals = %q, want m2,m1,m2,m1", got)
	}
}
