package runtime

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"
)

func TestSustainedRuntimeResources(t *testing.T) {
	const batches, callsPerBatch = 8, 24
	for _, mode := range []struct {
		name   string
		pooled bool
	}{
		{name: "fresh"},
		{name: "pooled", pooled: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				files := fstest.MapFS{}
				var disposed, workers, callbacks, dirtyRuns atomic.Int64
				var modeExec Execution
				if mode.pooled {
					modeExec = PoolConfig{MaxIdle: 1}
				}
				r := New(Config{
					Bundle:    BundleFS(files, "entry.js").WithDevReload(),
					Execution: modeExec,
					Modules: []Module{ModuleFunc(func(v *VM) error {
						v.OnDispose(func() { disposed.Add(1) })
						v.OnRunEnd(func() {
							if v.asyncDone != nil || len(v.timers) != 0 || v.zeroTimers.Len() != 0 {
								dirtyRuns.Add(1)
							}
						})
						return nil
					})},
				})
				defer r.Close()
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				callOpts := CallOptions{}
				runOpts := RunOptions{}

				publish := func(revision int) {
					files["entry.js"] = &fstest.MapFile{Data: []byte(fmt.Sprintf(
						`globalThis.__PB_SSR__ = { revision() { return %d; } };`, revision))}
				}
				checkRevision := func(want int) {
					t.Helper()
					got, err := CallWithOptions[int](r, ctx, callOpts, "revision")
					if err != nil || got != want {
						t.Fatalf("revision = %d, %v, want %d", got, err, want)
					}
				}

				publish(0)
				for batch := range batches {
					for range callsPerBatch {
						checkRevision(batch)
					}

					// Hold a canceled worker across publication of the next revision.
					started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
					runCtx, stopRun := context.WithCancel(ctx)
					done := make(chan error, 1)
					go func() {
						done <- r.Run(runCtx, runOpts, func(renderCtx context.Context, v *VM) error {
							_, err := v.Goja().RunString(`setTimeout(() => {}, 0);`)
							if err != nil {
								return err
							}
							_, err = v.DispatchAsync(func(workerCtx context.Context) func() {
								workers.Add(1)
								defer workers.Add(-1)
								close(started)
								<-workerCtx.Done()
								close(canceled)
								select {
								case <-release:
								case <-ctx.Done():
								}
								return func() { callbacks.Add(1) }
							})
							if err != nil {
								return err
							}
							<-renderCtx.Done()
							return renderCtx.Err()
						})
					}()
					select {
					case <-started:
					case err := <-done:
						stopRun()
						t.Fatalf("run exited before async dispatch: %v", err)
					case <-ctx.Done():
						stopRun()
						t.Fatal(ctx.Err())
					}
					stopRun()
					select {
					case <-canceled:
					case <-ctx.Done():
						close(release)
						t.Fatal("worker did not observe cancellation")
					}
					select {
					case err := <-done:
						if !errors.Is(err, context.Canceled) {
							close(release)
							t.Fatalf("canceled run returned %v", err)
						}
					case <-ctx.Done():
						close(release)
						t.Fatal("canceled render did not return")
					}

					publish(batch + 1)
					got, err := CallWithOptions[int](r, ctx, callOpts, "revision")
					close(release)
					if err != nil || got != batch+1 {
						t.Fatalf("reloaded revision = %d, %v, want %d", got, err, batch+1)
					}
					synctest.Wait()
					stats := r.Stats()
					if workers.Load() != 0 || callbacks.Load() != 0 || dirtyRuns.Load() != 0 ||
						stats.ActiveRenders != 0 || stats.VMCreations-disposed.Load() != int64(stats.IdleVMs) {
						t.Fatalf("batch %d: stats=%+v disposed=%d workers=%d callbacks=%d dirty runs=%d",
							batch, stats, disposed.Load(), workers.Load(), callbacks.Load(), dirtyRuns.Load())
					}
				}

				if err := r.Shutdown(ctx); err != nil {
					t.Fatal(err)
				}
				stats := r.Stats()
				if stats.IdleVMs != 0 || stats.VMCreations != disposed.Load() ||
					stats.BundleReloads != batches+1 || stats.TotalRenders != batches*(callsPerBatch+2) {
					t.Fatalf("after shutdown: stats=%+v disposed=%d", stats, disposed.Load())
				}
				if mode.pooled && stats.VMCreations > 2*batches+1 {
					t.Fatalf("pool created %d VMs across %d revisions", stats.VMCreations, stats.BundleReloads)
				}
				if !mode.pooled && stats.VMCreations != stats.TotalRenders {
					t.Fatalf("fresh mode created %d VMs across %d renders", stats.VMCreations, stats.TotalRenders)
				}
				t.Logf("%d renders, %d revisions, %d VM creations and disposals",
					stats.TotalRenders, stats.BundleReloads, stats.VMCreations)
			})
		})
	}
}
