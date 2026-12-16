package runtime_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/nedpals/playground/pbssr/runtime"
)

func expectRefusal(t *testing.T, v *runtime.VM, want error) {
	t.Helper()
	cancel, err := v.DispatchAsync(func(context.Context) func() {
		t.Error("rejected task started")
		return nil
	})
	if cancel != nil || !errors.Is(err, want) {
		t.Errorf("dispatch returned cancel=%t err=%v, want nil and %v", cancel != nil, err, want)
	}
}

func TestAsyncAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newTestRuntime(t, lifecycleBundle, func(c *runtime.Config) {
			c.MaxPendingAsync, c.MaxAsyncWorkers = 1, 2
			c.Modules = []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
				expectRefusal(t, v, runtime.ErrNoActiveRun)
				v.OnRunEnd(func() { expectRefusal(t, v, runtime.ErrNoActiveRun) })
				return nil
			})}
		})
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		err := r.Run(ctx, runtime.RunOptions{}, func(_ context.Context, v *runtime.VM) error {
			release := make(chan struct{})
			defer close(release)
			canceled := make(chan struct{})
			cancel, err := v.DispatchAsync(func(ctx context.Context) func() {
				<-ctx.Done()
				close(canceled)
				<-release
				panic("expired panic")
			})
			if err != nil {
				return err
			}
			expectRefusal(t, v, runtime.ErrPendingAsyncLimit)
			cancel()
			cancel()
			<-canceled

			// A queued result still occupies a pending slot. Canceling it
			// must remove the result before the next Await.
			cancel, err = v.DispatchAsync(func(context.Context) func() {
				return func() { t.Error("canceled completion") }
			})
			if err != nil {
				return err
			}
			synctest.Wait()
			expectRefusal(t, v, runtime.ErrPendingAsyncLimit)
			cancel()

			promise, resolve, _ := v.Goja().NewPromise()
			calls := 0
			cancel, err = v.DispatchAsync(func(context.Context) func() {
				return func() {
					calls++
					cancel()
					if _, err := v.DispatchAsync(func(context.Context) func() {
						return func() { calls++; _ = resolve("done") }
					}); err != nil {
						t.Errorf("nested dispatch: %v", err)
					}
				}
			})
			if err != nil {
				return err
			}
			if _, err := v.Await(v.Goja().ToValue(promise)); err != nil {
				return err
			}
			cancel()
			if calls != 2 {
				t.Errorf("got %d completions", calls)
			}
			stop()
			expectRefusal(t, v, context.Canceled)
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if err := r.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestAsyncWorkerLimitAcrossRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newTestRuntime(t, lifecycleBundle, func(c *runtime.Config) {
			c.MaxConcurrent, c.MaxAsyncWorkers = 4, 2
		})
		start, release := make(chan struct{}), make(chan struct{})
		var started atomic.Int32
		results := make(chan error, 4)
		for range 4 {
			go func() {
				results <- r.Run(t.Context(), runtime.RunOptions{}, func(_ context.Context, v *runtime.VM) error {
					<-start
					cancel, err := v.DispatchAsync(func(context.Context) func() {
						started.Add(1)
						<-release
						return nil
					})
					if err == nil {
						cancel()
					}
					return err
				})
			}()
		}
		synctest.Wait()
		close(start)
		refused := 0
		for range 4 {
			switch err := <-results; err {
			case runtime.ErrAsyncWorkerLimit:
				refused++
			case nil:
			default:
				t.Error(err)
			}
		}
		synctest.Wait()
		if refused != 2 || started.Load() != 2 {
			t.Errorf("refused=%d started=%d", refused, started.Load())
		}
		close(release)
		if err := r.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestAsyncLateCompletion(t *testing.T) {
	for _, name := range []string{"reuse", "timeout", "panic", "reload"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				files := fstest.MapFS{"bundle": {Data: []byte(lifecycleBundle)}}
				r := newTestRuntime(t, lifecycleBundle, func(c *runtime.Config) {
					c.Bundle = runtime.BundleFS(files, "bundle").WithDevReload()
					c.MaxAsyncWorkers, c.MaxPendingAsync = 1, 1
				})
				var first *runtime.VM
				var staleCancel func()
				started, release := make(chan struct{}), make(chan struct{})
				var stale atomic.Bool
				err := r.Run(t.Context(), runtime.RunOptions{AllowPooledVM: true, Timeout: time.Second}, func(ctx context.Context, v *runtime.VM) error {
					first = v
					var err error
					staleCancel, err = v.DispatchAsync(func(ctx context.Context) func() {
						close(started)
						<-ctx.Done()
						<-release
						if name == "panic" {
							panic("expired")
						}
						return func() { stale.Store(true) }
					})
					if err != nil {
						return err
					}
					<-started
					if name == "timeout" {
						<-ctx.Done()
					}
					return nil
				})
				var want error
				if name == "timeout" {
					want = context.DeadlineExceeded
				}
				if !errors.Is(err, want) {
					t.Errorf("first run: %v", err)
				}
				if name == "reload" {
					files["bundle"].Data = []byte(lifecycleBundle + "// changed")
				}
				err = r.Run(t.Context(), runtime.RunOptions{AllowPooledVM: true}, func(_ context.Context, v *runtime.VM) error {
					wantReuse := name != "timeout" && name != "reload"
					if (first == v) != wantReuse {
						t.Error("unexpected VM reuse")
					}
					expectRefusal(t, v, runtime.ErrAsyncWorkerLimit)
					close(release)
					synctest.Wait()
					p, resolve, _ := v.Goja().NewPromise()
					if _, err := v.DispatchAsync(func(context.Context) func() {
						return func() { _ = resolve(42) }
					}); err != nil {
						return err
					}
					staleCancel()
					expectRefusal(t, v, runtime.ErrPendingAsyncLimit)
					_, err := v.Await(v.Goja().ToValue(p))
					return err
				})
				if err != nil || stale.Load() {
					t.Fatalf("second run: %v stale=%v", err, stale.Load())
				}
			})
		})
	}
}

func TestAsyncPanicReleasesWorker(t *testing.T) {
	r := newTestRuntime(t, lifecycleBundle, func(c *runtime.Config) { c.MaxAsyncWorkers = 1 })
	for range 2 {
		err := r.Run(t.Context(), runtime.RunOptions{}, func(_ context.Context, v *runtime.VM) error {
			p, _, _ := v.Goja().NewPromise()
			if _, err := v.DispatchAsync(func(context.Context) func() { panic("worker failure") }); err != nil {
				return err
			}
			_, err := v.Await(v.Goja().ToValue(p))
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "worker failure") || r.Stats().IdleVMs != 0 {
			t.Fatalf("panic: %v stats=%+v", err, r.Stats())
		}
	}
}
