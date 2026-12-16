package main_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja_nodejs/require"
	"github.com/nedpals/playground/pbssr/examples/extensions/asyncmod"
	"github.com/nedpals/playground/pbssr/examples/extensions/kvmod"
	"github.com/nedpals/playground/pbssr/examples/extensions/syncmod"
	"github.com/nedpals/playground/pbssr/nodejs"
	"github.com/nedpals/playground/pbssr/runtime"
)

func loadCompiledEntry(t *testing.T) runtime.Bundle {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("js", "entry.cjs"))
	if err != nil {
		t.Fatalf("read js/entry.cjs: %v", err)
	}
	return runtime.BundleBytes("js/entry.cjs", data)
}

func TestSyncExtensionLifecycleAndVMState(t *testing.T) {
	var mu sync.Mutex
	var events []string
	record := func(ev string) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	rt := runtime.New(runtime.Config{
		PoolSize: 1,
		Bundle: runtime.BundleBytes("sync.cjs", []byte(`
			globalThis.__PB_SSR__ = {
				tag(input) {
					const prior = syncExt.getScratch('last');
					syncExt.putScratch('last', input);
					return {
						tagged: syncExt.tag(input),
						runCount: syncExt.runCount(),
						priorScratch: prior,
					};
				},
				touch(key, val) {
					syncExt.putScratch(key, val);
				},
			};
		`)),
		Modules: []runtime.Module{
			syncmod.New(syncmod.Options{
				Prefix:  "ext",
				OnEvent: record,
			}),
		},
	})

	type tagResult struct {
		Tagged       string  `json:"tagged"`
		RunCount     int     `json:"runCount"`
		PriorScratch *string `json:"priorScratch"`
	}

	pooled := runtime.CallOptions{AllowPooledVM: true}

	// First pooled run.
	ctx1 := syncmod.WithRunTag(t.Context(), "req-1")
	r1, err := runtime.CallWithOptions[tagResult](rt, ctx1, pooled, "tag", "alpha")
	if err != nil {
		t.Fatalf("first call failed: %v", err)
	}
	if r1.Tagged != "ext:req-1:alpha" || r1.RunCount != 1 || r1.PriorScratch != nil {
		t.Fatalf("first result = %+v", r1)
	}

	// Second pooled run reuses the VM: runCount increments, scratch was cleared by OnReset.
	ctx2 := syncmod.WithRunTag(t.Context(), "req-2")
	r2, err := runtime.CallWithOptions[tagResult](rt, ctx2, pooled, "tag", "beta")
	if err != nil {
		t.Fatalf("second call failed: %v", err)
	}
	if r2.Tagged != "ext:req-2:beta" || r2.RunCount != 2 || r2.PriorScratch != nil {
		t.Fatalf("second result = %+v (scratch leaked across pooled reuse)", r2)
	}

	// Invoke runs side effects without JSON serialization and still resets cleanly.
	if err := rt.InvokeWithOptions(ctx2, pooled, "touch", "k", "v"); err != nil {
		t.Fatalf("Invoke failed: %v", err)
	}

	// A fresh run (zero-value options) creates a separate VM (runCount=1) and disposes it immediately on exit.
	rFresh, err := runtime.CallWithOptions[tagResult](rt, t.Context(), runtime.CallOptions{}, "tag", "gamma")
	if err != nil {
		t.Fatalf("fresh call failed: %v", err)
	}
	if rFresh.Tagged != "ext:default:gamma" || rFresh.RunCount != 1 {
		t.Fatalf("fresh result = %+v", rFresh)
	}

	if err := rt.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	mu.Lock()
	got := strings.Join(events, " ")
	mu.Unlock()

	want := strings.Join([]string{
		"init",
		"start", "end", "reset",
		"start", "end", "reset",
		"start", "end", "reset",
		"init", "start", "end", "dispose",
		"dispose",
	}, " ")
	if got != want {
		t.Fatalf("lifecycle events:\n got: %s\nwant: %s", got, want)
	}
}

func TestAsyncExtensionSettlementRejectionCancellationAndBounds(t *testing.T) {
	t.Run("promise settlement and rejection", func(t *testing.T) {
		store := asyncmod.NewMemoryStore(map[string]string{
			"greeting": "hello-async",
		})
		rt := runtime.New(runtime.Config{
			Bundle: runtime.BundleBytes("async.cjs", []byte(`
				globalThis.__PB_SSR__ = {
					async read(key) { return await asyncKV.get(key); },
				};
			`)),
			Modules: []runtime.Module{asyncmod.New(store)},
		})
		defer rt.Close()

		got, err := runtime.Call[string](rt, t.Context(), "read", "greeting")
		if err != nil || got != "hello-async" {
			t.Fatalf("read(greeting) = %q, %v", got, err)
		}

		_, err = runtime.Call[string](rt, t.Context(), "read", "missing")
		if err == nil {
			t.Fatal("expected rejection for missing key")
		}
		var jsErr *runtime.JSError
		if !errors.As(err, &jsErr) {
			t.Fatalf("expected *runtime.JSError, got %T: %v", err, err)
		}
		if !strings.Contains(jsErr.Message, asyncmod.ErrNotFound.Error()) {
			t.Fatalf("jsErr.Message = %q, want substring %q", jsErr.Message, asyncmod.ErrNotFound.Error())
		}
	})

	t.Run("context cancellation propagates to worker", func(t *testing.T) {
		started := make(chan struct{})
		canceled := make(chan struct{})

		store := asyncmod.StoreFunc(func(ctx context.Context, key string) (string, error) {
			close(started)
			<-ctx.Done()
			close(canceled)
			return "", ctx.Err()
		})

		rt := runtime.New(runtime.Config{
			Bundle: runtime.BundleBytes("async-cancel.cjs", []byte(`
				globalThis.__PB_SSR__ = {
					async read(key) { return await asyncKV.get(key); },
				};
			`)),
			Modules: []runtime.Module{asyncmod.New(store)},
		})
		defer rt.Close()

		ctx, cancel := context.WithCancel(t.Context())
		errCh := make(chan error, 1)
		go func() {
			_, err := runtime.Call[string](rt, ctx, "read", "slow")
			errCh <- err
		}()

		<-started
		cancel()

		select {
		case <-canceled:
		case <-time.After(2 * time.Second):
			t.Fatal("worker did not observe context cancellation")
		}

		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("Call err = %v, want context.Canceled", err)
		}
		if err := rt.Shutdown(t.Context()); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
	})

	t.Run("worker and pending async bounds reject promises cleanly", func(t *testing.T) {
		release := make(chan struct{})
		started := make(chan struct{}, 4)

		store := asyncmod.StoreFunc(func(ctx context.Context, key string) (string, error) {
			started <- struct{}{}
			select {
			case <-release:
				return "ok:" + key, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		})

		rt := runtime.New(runtime.Config{
			MaxPendingAsync: 1,
			MaxAsyncWorkers: 1,
			Bundle: runtime.BundleBytes("async-limit.cjs", []byte(`
				globalThis.__PB_SSR__ = {
					async burst() {
						const p1 = asyncKV.get('one');
						const p2 = asyncKV.get('two');
						let secondErr = '';
						try {
							await p2;
						} catch (e) {
							secondErr = e && e.message ? e.message : String(e);
						}
						const first = await p1;
						return { first, secondErr };
					},
				};
			`)),
			Modules: []runtime.Module{asyncmod.New(store)},
		})
		defer rt.Close()

		type burstResult struct {
			First     string `json:"first"`
			SecondErr string `json:"secondErr"`
		}
		resCh := make(chan burstResult, 1)
		errCh := make(chan error, 1)
		go func() {
			res, err := runtime.Call[burstResult](rt, t.Context(), "burst")
			if err != nil {
				errCh <- err
				return
			}
			resCh <- res
		}()

		<-started
		close(release)

		select {
		case err := <-errCh:
			t.Fatalf("burst failed: %v", err)
		case res := <-resCh:
			if res.First != "ok:one" {
				t.Fatalf("first = %q, want ok:one", res.First)
			}
			if !strings.Contains(res.SecondErr, "pending async task limit") {
				t.Fatalf("secondErr = %q, want pending async limit error", res.SecondErr)
			}
		}
		if err := rt.Shutdown(t.Context()); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
	})

	t.Run("stale async completion after timeout never touches VM or next run", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		finished := make(chan struct{})
		var calls atomic.Int32

		store := asyncmod.StoreFunc(func(ctx context.Context, key string) (string, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-ctx.Done()
				// Deliberately return a value AFTER run timeout/cleanup to verify
				// stale completions are dropped safely.
				<-release
				close(finished)
				return "stale-value", nil
			}
			return "fresh:" + key, nil
		})

		rt := runtime.New(runtime.Config{
			PoolSize:        1,
			MaxAsyncWorkers: 2,
			Bundle: runtime.BundleBytes("async-stale.cjs", []byte(`
				globalThis.__PB_SSR__ = {
					async read(key) { return await asyncKV.get(key); },
				};
			`)),
			Modules: []runtime.Module{asyncmod.New(store)},
		})
		defer rt.Close()

		_, err := runtime.CallWithOptions[string](rt, t.Context(), runtime.CallOptions{Timeout: 40 * time.Millisecond}, "read", "first")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("first call err = %v, want DeadlineExceeded", err)
		}

		// Ensure the first worker started, then release it while a second run executes.
		<-started
		close(release)
		<-finished

		got, err := runtime.Call[string](rt, t.Context(), "read", "second")
		if err != nil || got != "fresh:second" {
			t.Fatalf("second call = %q, %v (want fresh:second)", got, err)
		}
		if err := rt.Shutdown(t.Context()); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
	})
}

func TestNamedNativeImportAndBundledEntry(t *testing.T) {
	bundle := loadCompiledEntry(t)

	t.Run("sync, async, and app:kv native import together", func(t *testing.T) {
		asyncStore := asyncmod.NewMemoryStore(map[string]string{
			"item": "from-async",
		})
		nativeStore := kvmod.NewMemoryStore(map[string]string{
			"item": "from-native",
		})

		rt := runtime.New(runtime.Config{
			Bundle: bundle,
			Modules: []runtime.Module{
				nodejs.New(nodejs.Options{
					NativeModules: map[string]require.ModuleLoader{
						kvmod.ModuleName: kvmod.Loader(nativeStore),
					},
				}),
				syncmod.New(syncmod.Options{Prefix: "combo"}),
				asyncmod.New(asyncStore),
			},
		})
		defer rt.Close()

		if err := rt.Validate(t.Context()); err != nil {
			t.Fatalf("Validate failed: %v", err)
		}

		type combinedResult struct {
			Tagged      string  `json:"tagged"`
			AsyncValue  string  `json:"asyncValue"`
			NativeValue *string `json:"nativeValue"`
		}
		ctx := syncmod.WithRunTag(t.Context(), "t1")
		got, err := runtime.Call[combinedResult](rt, ctx, "combined", "item")
		if err != nil {
			t.Fatalf("combined failed: %v", err)
		}
		if got.Tagged != "combo:t1:item" || got.AsyncValue != "from-async" || got.NativeValue == nil || *got.NativeValue != "from-native" {
			t.Fatalf("combined = %+v", got)
		}

		type nativeResult struct {
			Exists bool    `json:"exists"`
			Value  *string `json:"value"`
		}
		missing, err := runtime.Call[nativeResult](rt, t.Context(), "nativeRead", "nope")
		if err != nil {
			t.Fatalf("nativeRead(nope) failed: %v", err)
		}
		if missing.Exists || missing.Value != nil {
			t.Fatalf("missing = %+v, want exists=false value=nil", missing)
		}

		// Verify AbortSignal cancellation in compiled entry.
		if _, err := runtime.Call[string](rt, t.Context(), "asyncReadAborted", "item"); err == nil {
			t.Fatal("expected asyncReadAborted to reject")
		}

		// Verify rt.Invoke works against the compiled entry.
		if err := rt.Invoke(t.Context(), "recordScratch", "k", "v"); err != nil {
			t.Fatalf("Invoke(recordScratch) failed: %v", err)
		}

		if err := rt.Shutdown(t.Context()); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
	})

	t.Run("missing pbssr/nodejs fails clearly instead of silent stub", func(t *testing.T) {
		rt := runtime.New(runtime.Config{
			Bundle: bundle,
			Modules: []runtime.Module{
				syncmod.New(syncmod.Options{Prefix: "no-node"}),
				asyncmod.New(asyncmod.NewMemoryStore(nil)),
			},
		})
		defer rt.Close()

		err := rt.Validate(t.Context())
		if err == nil {
			t.Fatal("expected missing require() failure")
		}
		if !strings.Contains(err.Error(), `native module app:kv requires pbssr/nodejs`) {
			t.Fatalf("err = %v, want clear missing pbssr/nodejs message", err)
		}
	})

	t.Run("missing app:kv registration fails clearly", func(t *testing.T) {
		rt := runtime.New(runtime.Config{
			Bundle: bundle,
			Modules: []runtime.Module{
				nodejs.New(nodejs.Options{}),
				syncmod.New(syncmod.Options{Prefix: "no-kv"}),
				asyncmod.New(asyncmod.NewMemoryStore(nil)),
			},
		})
		defer rt.Close()

		err := rt.Validate(t.Context())
		if err == nil {
			t.Fatal("expected missing app:kv capability failure")
		}
		if !strings.Contains(err.Error(), `native module app:kv is not registered on this runtime`) {
			t.Fatalf("err = %v, want clear missing app:kv message", err)
		}
	})

	t.Run("missing required export on app:kv fails clearly", func(t *testing.T) {
		rt := runtime.New(runtime.Config{
			Bundle: bundle,
			Modules: []runtime.Module{
				nodejs.New(nodejs.Options{
					NativeModules: map[string]require.ModuleLoader{
						kvmod.ModuleName: func(vm *goja.Runtime, module *goja.Object) {
							exports := module.Get("exports").(*goja.Object)
							// Deliberately omit `has` export.
							_ = exports.Set("get", func() string { return "only-get" })
						},
					},
				}),
			},
		})
		defer rt.Close()

		err := rt.Validate(t.Context())
		if err == nil {
			t.Fatal("expected missing export failure")
		}
		if !strings.Contains(err.Error(), `missing required export has`) {
			t.Fatalf("err = %v, want missing export error", err)
		}
	})
}

func TestExternalModuleOrderingAndInitFailureCleanup(t *testing.T) {
	var events []string
	boom := errors.New("broken third-party module")

	rt := runtime.New(runtime.Config{
		Bundle: loadCompiledEntry(t),
		Modules: []runtime.Module{
			nodejs.New(nodejs.Options{
				NativeModules: map[string]require.ModuleLoader{
					kvmod.ModuleName: kvmod.Loader(kvmod.NewMemoryStore(map[string]string{"k": "v"})),
				},
			}),
			syncmod.New(syncmod.Options{
				Prefix: "order",
				OnEvent: func(ev string) {
					events = append(events, "sync:"+ev)
				},
			}),
			runtime.ModuleFunc(func(v *runtime.VM) error {
				events = append(events, "failing:init")
				v.OnDispose(func() { events = append(events, "failing:dispose") })
				return boom
			}),
			asyncmod.New(asyncmod.NewMemoryStore(nil)),
		},
	})
	defer rt.Close()

	err := rt.Validate(t.Context())
	if !errors.Is(err, boom) {
		t.Fatalf("Validate err = %v, want %v", err, boom)
	}
	if rt.Revision() != 0 || rt.Stats().VMCreations != 0 || rt.Stats().IdleVMs != 0 {
		t.Fatalf("failed VM leaked or published: rev=%d stats=%+v", rt.Revision(), rt.Stats())
	}
	want := "sync:init failing:init failing:dispose sync:dispose"
	if got := strings.Join(events, " "); got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
}
