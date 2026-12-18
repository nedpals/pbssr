package runtime_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/nedpals/playground/pbssr/runtime"
)

func TestCloseWakesSlotWaiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newTestRuntime(t, "var __PB_SSR__ = {}", func(c *runtime.Config) {
			c.MaxConcurrent = 1
			c.AcquireTimeout = time.Hour
			c.RenderTimeout = -1
		})
		held, release := make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		defer func() {
			close(release)
			if err := <-done; err != nil {
				t.Error(err)
			}
		}()
		go func() {
			done <- r.Run(context.Background(), runtime.RunOptions{}, func(context.Context, *runtime.VM) error {
				close(held)
				<-release
				return nil
			})
		}()
		<-held
		result := make(chan error, 1)
		go func() {
			_, err := r.Call(t.Context(), "unused")
			result <- err
		}()
		synctest.Wait()
		_ = r.Close()
		synctest.Wait()
		select {
		case err := <-result:
			if !errors.Is(err, runtime.ErrClosed) {
				t.Fatal(err)
			}
		default:
			t.Fatal("Close left queued call waiting for a render slot")
		}
	})
}

// Hold one old owner across retirement. Warmup has no run hooks, and a
// reset already in progress must recheck ownership before enqueueing.
func TestRetireDuringOwnership(t *testing.T) {
	for _, phase := range []string{"run", "reset", "warmup"} {
		for _, action := range []string{"reload", "close", "full"} {
			t.Run(phase+"/"+action, func(t *testing.T) {
				files := fstest.MapFS{"bundle": {Data: []byte(lifecycleBundle)}}
				entered, release := make(chan struct{}), make(chan struct{})
				hold := func() { close(entered); <-release }
				var created, disposed, ends, resets atomic.Int32
				var r *runtime.Runtime
				mod := runtime.ModuleFunc(func(v *runtime.VM) error {
					r.Stats()
					id := created.Add(1)
					v.OnDispose(func() {
						r.Stats()
						if id == 1 {
							disposed.Add(1)
						}
					})
					if id == 1 {
						v.OnRunEnd(func() { ends.Add(1) })
						v.OnReset(func() {
							resets.Add(1)
							if phase == "reset" {
								hold()
							}
						})
						if phase == "warmup" {
							hold()
						}
					}
					return nil
				})
				r = runtime.New(runtime.Config{Bundle: runtime.BundleFS(files, "bundle").WithDevReload(), Execution: runtime.PoolConfig{MaxIdle: 1}, Modules: []runtime.Module{mod}})
				defer r.Close()
				done := make(chan error, 1)
				go func() {
					if phase == "warmup" {
						done <- r.Warmup(t.Context(), 1)
						return
					}
					done <- r.Run(t.Context(), runtime.RunOptions{}, func(context.Context, *runtime.VM) error {
						if phase == "run" {
							hold()
						}
						return nil
					})
				}()
				<-entered
				if action == "close" {
					_ = r.Close()
				} else {
					if action == "reload" {
						files["bundle"] = &fstest.MapFile{Data: []byte(lifecycleBundle + " // changed")}
					}
					if err := r.Warmup(t.Context(), 1); err != nil {
						t.Error(err)
					}
				}
				if disposed.Load() != 0 {
					t.Error("disposed during ownership")
				}
				close(release)
				var wantErr error
				if phase == "warmup" && action == "close" {
					wantErr = runtime.ErrClosed
				}
				if err := <-done; !errors.Is(err, wantErr) {
					t.Errorf("owner returned %v", err)
				}
				if disposed.Load() != 1 {
					t.Errorf("disposed %d times", disposed.Load())
				}
				wantEnds, wantResets := int32(1), int32(0)
				if phase == "warmup" {
					wantEnds = 0
				} else if phase == "reset" || action == "full" {
					wantResets = 1
				}
				if ends.Load() != wantEnds || resets.Load() != wantResets {
					t.Errorf("end=%d reset=%d", ends.Load(), resets.Load())
				}
				wantIdle := 1
				if action == "close" {
					wantIdle = 0
				}
				if r.Stats().IdleVMs != wantIdle {
					t.Errorf("stats %+v", r.Stats())
				}
			})
		}
	}
}

func TestDisposeIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := fstest.MapFS{"bundle": {Data: []byte(lifecycleBundle)}}
		var disposed atomic.Int32
		var r *runtime.Runtime
		mod := runtime.ModuleFunc(func(v *runtime.VM) error {
			v.OnDispose(func() {
				r.Stats()
				disposed.Add(1)
			})
			return nil
		})
		r = runtime.New(runtime.Config{
			Execution: runtime.PoolConfig{MaxIdle: 2,
				MaxIdleTime: time.Second},
			Modules: []runtime.Module{mod},
			Bundle:  runtime.BundleFS(files, "bundle").WithDevReload(),
		})
		if err := r.Warmup(t.Context(), 2); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		if err := r.Run(t.Context(), runtime.RunOptions{}, func(context.Context, *runtime.VM) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if disposed.Load() != 2 || r.Stats().VMEvictions != 2 {
			t.Fatalf("evictions %+v, disposed %d", r.Stats(), disposed.Load())
		}
		files["bundle"] = &fstest.MapFile{Data: []byte("broken(")}
		if err := r.Warmup(t.Context(), 1); err == nil || disposed.Load() != 2 {
			t.Fatalf("bad reload: %v, disposed %d", err, disposed.Load())
		}
		files["bundle"] = &fstest.MapFile{Data: []byte(lifecycleBundle + " // changed")}
		if err := r.Warmup(t.Context(), 2); err != nil || disposed.Load() != 3 {
			t.Fatalf("reload: %v, disposed %d", err, disposed.Load())
		}
		_ = r.Close()
		_ = r.Close()
		synctest.Wait()
		if disposed.Load() != 5 {
			t.Fatalf("disposed %d", disposed.Load())
		}
	})
}
