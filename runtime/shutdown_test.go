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

func TestShutdownGracePeriod(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		var disposed atomic.Int32
		r := newTestRuntime(t, lifecycleBundle, func(c *runtime.Config) {
			c.RenderTimeout = -1
			c.Modules = []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
				v.OnDispose(func() { disposed.Add(1) })
				return nil
			})}
		})
		result := make(chan error, 1)
		go func() {
			result <- r.Run(t.Context(), runtime.RunOptions{}, func(ctx context.Context, _ *runtime.VM) error {
				close(entered)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
		}()
		<-entered
		wait := make(chan error, 2)
		for range 2 {
			go func() { wait <- r.Shutdown(t.Context()) }()
		}
		synctest.Wait()
		if len(wait) != 0 || len(result) != 0 || disposed.Load() != 0 {
			t.Fatal("shutdown bypassed active owner")
		}
		if _, err := r.Call(t.Context(), "fail"); err != runtime.ErrClosed {
			t.Fatal(err)
		}
		close(release)
		for range 2 {
			if err := <-wait; err != nil {
				t.Error(err)
			}
		}
		if err := <-result; err != nil || disposed.Load() != 1 {
			t.Fatalf("run=%v disposed=%d", err, disposed.Load())
		}
	})
}

func TestShutdownDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		var disposed atomic.Bool
		r := newTestRuntime(t, lifecycleBundle, func(c *runtime.Config) {
			c.RenderTimeout = -1
			c.Modules = []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
				v.OnDispose(func() { disposed.Store(true) })
				return nil
			})}
		})
		done := make(chan error, 1)
		go func() {
			done <- r.Run(t.Context(), runtime.RunOptions{}, func(ctx context.Context, _ *runtime.VM) error {
				close(entered)
				<-ctx.Done()
				<-release // native work still owns the VM
				return nil
			})
		}()
		<-entered
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := r.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		synctest.Wait()
		if disposed.Load() {
			t.Fatal("disposed before native work exited")
		}
		close(release)
		if err := r.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, context.Canceled) || !disposed.Load() {
			t.Fatalf("run=%v disposed=%v", err, disposed.Load())
		}
	})
}

func TestShutdownWaitsForWorkerExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var completed atomic.Bool
		r := newTestRuntime(t, lifecycleBundle)
		err := r.Run(t.Context(), runtime.RunOptions{}, func(_ context.Context, v *runtime.VM) error {
			_, err := v.DispatchAsync(func(ctx context.Context) func() {
				<-ctx.Done()
				<-release
				return func() { completed.Store(true) }
			})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		wait := make(chan error, 1)
		go func() { wait <- r.Shutdown(t.Context()) }()
		synctest.Wait()
		if len(wait) != 0 {
			t.Fatal("shutdown returned before worker exit")
		}
		close(release)
		if err := <-wait; err != nil || completed.Load() {
			t.Fatalf("shutdown=%v completed=%v", err, completed.Load())
		}
	})
}

func TestShutdownWaitsForIdleDisposal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		var r *runtime.Runtime
		r = newTestRuntime(t, lifecycleBundle, func(c *runtime.Config) {
			c.Execution = runtime.Pooled()
			c.Modules = []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
				v.OnDispose(func() {
					_ = r.Close()
					close(entered)
					<-release
					panic("cleanup")
				})
				return nil
			})}
		})
		if err := r.Warmup(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		_ = r.Close()
		<-entered
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := r.Shutdown(ctx); err != context.DeadlineExceeded {
			t.Fatal(err)
		}
		close(release)
		for range 2 {
			if err := r.Shutdown(t.Context()); err == nil || !strings.Contains(err.Error(), "cleanup") {
				t.Fatalf("idle panic: %v", err)
			}
		}
	})
}

func TestShutdownDuringReloadAndWarmup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := fstest.MapFS{"bundle": {Data: []byte(lifecycleBundle)}}
		retiring, releaseOld := make(chan struct{}), make(chan struct{})
		warming, releaseNew := make(chan struct{}), make(chan struct{})
		var created, disposed atomic.Int32
		mod := runtime.ModuleFunc(func(v *runtime.VM) error {
			id := created.Add(1)
			v.OnDispose(func() {
				if id == 1 {
					close(retiring)
					<-releaseOld
				}
				disposed.Add(1)
			})
			if id == 2 {
				close(warming)
				<-releaseNew
			}
			return nil
		})
		r := runtime.New(runtime.Config{Execution: runtime.Pooled(),
			Modules: []runtime.Module{mod},
			Bundle:  runtime.BundleFS(files, "bundle").WithDevReload(),
		})
		if err := r.Warmup(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		files["bundle"] = &fstest.MapFile{Data: []byte(lifecycleBundle + " // new")}
		done := make(chan error, 2)
		go func() { done <- r.Warmup(t.Context(), 1) }()
		<-warming
		// The first candidate owner is still initializing. A second owner
		// validates the same source and begins draining the old pool.
		if st := r.Stats(); st.IdleVMs != 1 || st.BundleReloads != 1 {
			t.Fatalf("premature retirement: %+v", st)
		}
		go func() { done <- r.Warmup(t.Context(), 1) }()
		<-retiring
		wait := make(chan error, 1)
		go func() { wait <- r.Shutdown(t.Context()) }()
		synctest.Wait()
		if len(wait) != 0 || disposed.Load() != 0 {
			t.Fatal("shutdown missed owners")
		}
		close(releaseOld)
		if err := <-done; err != runtime.ErrClosed {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(wait) != 0 || disposed.Load() != 2 {
			t.Fatal("shutdown missed warmup")
		}
		close(releaseNew)
		if err := <-done; err != runtime.ErrClosed {
			t.Fatal(err)
		}
		if err := <-wait; err != nil || disposed.Load() != 3 || r.Stats().IdleVMs != 0 {
			t.Fatalf("shutdown=%v disposed=%d stats=%+v", err, disposed.Load(), r.Stats())
		}
	})
}

func TestShutdownInterruptsWarmupOnExpiry(t *testing.T) {
	started, disposed := make(chan struct{}), make(chan struct{})
	r := newTestRuntime(t, "signal(); for (;;) {}", func(c *runtime.Config) {
		c.Execution = runtime.Pooled()
		c.Modules = []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
			v.OnDispose(func() { close(disposed) })
			return v.Goja().Set("signal", func() { close(started) })
		})}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.Warmup(ctx, 1) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("warmup failed before JS: %v", err)
	}
	expired, expire := context.WithCancel(t.Context())
	expire()
	if err := r.Shutdown(expired); err != context.Canceled {
		t.Fatal(err)
	}
	if err := <-done; err != context.Canceled {
		t.Fatalf("warmup: %v", err)
	}
	if err := r.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-disposed:
	default:
		t.Fatal("warmup VM survived shutdown")
	}
}
