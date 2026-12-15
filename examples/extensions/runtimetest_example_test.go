package main_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dop251/goja"
	"github.com/dop251/goja_nodejs/require"
	"github.com/nedpals/playground/pbssr/examples/extensions/asyncmod"
	"github.com/nedpals/playground/pbssr/examples/extensions/kvmod"
	"github.com/nedpals/playground/pbssr/examples/extensions/syncmod"
	"github.com/nedpals/playground/pbssr/nodejs"
	"github.com/nedpals/playground/pbssr/runtime"
	"github.com/nedpals/playground/pbssr/runtime/runtimetest"
)

// TestExtensionsWithRuntimeTest demonstrates testing third-party extensions
// (asyncmod, kvmod via require("app:kv"), and syncmod) with runtimetest against
// fake in-memory Go stores—no SSR, no HTTP listener, no Node, no browser.
func TestExtensionsWithRuntimeTest(t *testing.T) {
	t.Parallel()

	t.Run("sync, async, app:kv native import, binary values, errors, and lifecycle cleanup", func(t *testing.T) {
		t.Parallel()

		var eventsMu sync.Mutex
		var events []string
		record := func(ev string) {
			eventsMu.Lock()
			events = append(events, ev)
			eventsMu.Unlock()
		}

		asyncStore := asyncmod.NewMemoryStore(map[string]string{
			"greeting": "hello-async",
		})
		nativeStore := kvmod.NewMemoryStore(map[string]string{
			"greeting": "hello-native",
		})

		cfg, obs := runtimetest.WithObserver(runtime.Config{
			PoolSize: 1,
			Bundle: runtimetest.BundleSource("ext-harness.cjs", `
				const nativeKV = globalThis.require("app:kv");
				globalThis.__PB_SSR__ = {
					async combined(key) {
						const [asyncVal, nativeVal] = await Promise.all([
							asyncKV.get(key),
							nativeKV.get(key),
						]);
						return {
							tagged: syncExt.tag(key),
							asyncVal,
							nativeVal,
							nativeHas: nativeKV.has(key),
						};
					},
					async readBytes(key) {
						const text = await asyncKV.get(key);
						return new TextEncoder().encode(text);
					},
					async readMissing(key) {
						return await asyncKV.get(key);
					},
				};
			`),
			Modules: []runtime.Module{
				nodejs.New(nodejs.Options{
					NativeModules: map[string]require.ModuleLoader{
						kvmod.ModuleName: kvmod.Loader(nativeStore),
					},
				}),
				syncmod.New(syncmod.Options{
					Prefix:  "rt",
					OnEvent: record,
				}),
				asyncmod.New(asyncStore),
			},
		})

		rt := runtimetest.New(t, cfg)
		ctx := runtimetest.Context(t)
		runtimetest.Validate(t, rt)

		type combinedResult struct {
			Tagged    string  `json:"tagged"`
			AsyncVal  string  `json:"asyncVal"`
			NativeVal *string `json:"nativeVal"`
			NativeHas bool    `json:"nativeHas"`
		}
		reqCtx := syncmod.WithRunTag(ctx, "req-42")
		got, err := runtimetest.CallPooled[combinedResult](rt, reqCtx, "combined", "greeting")
		if err != nil {
			t.Fatalf("combined failed: %v", err)
		}
		if got.Tagged != "rt:req-42:greeting" || got.AsyncVal != "hello-async" ||
			got.NativeVal == nil || *got.NativeVal != "hello-native" || !got.NativeHas {
			t.Fatalf("combined = %+v", got)
		}

		// Binary result via CallBytes (Uint8Array copied to Go-owned []byte).
		raw, err := runtimetest.CallBytesPooled(rt, ctx, "readBytes", "greeting")
		if err != nil {
			t.Fatalf("readBytes failed: %v", err)
		}
		if !bytes.Equal(raw, []byte("hello-async")) {
			t.Fatalf("readBytes = %q, want %q", raw, "hello-async")
		}

		// Structured *runtime.JSError on rejected Promise from async Go store.
		_, err = runtimetest.CallPooled[string](rt, ctx, "readMissing", "absent")
		if err == nil {
			t.Fatal("expected missing key error")
		}
		var jsErr *runtime.JSError
		if !errors.As(err, &jsErr) {
			t.Fatalf("expected *runtime.JSError, got %T: %v", err, err)
		}
		if !strings.Contains(jsErr.Message, asyncmod.ErrNotFound.Error()) {
			t.Fatalf("jsErr.Message = %q, want substring %q", jsErr.Message, asyncmod.ErrNotFound.Error())
		}

		// Explicit Shutdown verifies OnDispose runs on retired/closed VMs.
		runtimetest.Shutdown(t, rt)
		if !obs.Has(runtime.EventLifecycle, "closed", "close") {
			t.Fatalf("missing closed lifecycle event: %+v", obs.Events())
		}
		eventsMu.Lock()
		joined := strings.Join(events, " ")
		eventsMu.Unlock()
		if !strings.Contains(joined, "dispose") {
			t.Fatalf("expected syncmod OnDispose event, got %q", joined)
		}
	})

	t.Run("barrier-controlled context cancellation via runtimetest.Gate and Eval", func(t *testing.T) {
		t.Parallel()

		started := runtimetest.NewGate()
		canceled := runtimetest.NewGate()

		store := asyncmod.StoreFunc(func(ctx context.Context, _ string) (string, error) {
			started.Open()
			<-ctx.Done()
			canceled.Open()
			return "", ctx.Err()
		})

		ctx := runtimetest.Context(t)
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		errCh := make(chan error, 1)
		go func() {
			_, err := runtimetest.Eval[string](t, runCtx, runtime.Config{
				Modules: []runtime.Module{asyncmod.New(store)},
			}, `return await asyncKV.get("blocked");`)
			errCh <- err
		}()

		if err := started.Wait(ctx); err != nil {
			t.Fatalf("worker did not start: %v", err)
		}
		cancel()
		if err := canceled.Wait(ctx); err != nil {
			t.Fatalf("worker did not observe cancellation: %v", err)
		}
		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("Eval err = %v, want context.Canceled", err)
		}
	})

	t.Run("binary payload from native module via EvalBytes", func(t *testing.T) {
		t.Parallel()

		want := []byte{0x00, 0x01, 0xfe, 0xff}
		var disposed atomic.Int32
		binMod := runtime.ModuleFunc(func(v *runtime.VM) error {
			v.OnDispose(func() { disposed.Add(1) })
			gojaVM := v.Goja()
			return gojaVM.Set("readBin", func(goja.FunctionCall) goja.Value {
				cp := make([]byte, len(want))
				copy(cp, want)
				ab := gojaVM.NewArrayBuffer(cp)
				u8, err := gojaVM.New(gojaVM.Get("Uint8Array"), gojaVM.ToValue(ab))
				if err != nil {
					panic(gojaVM.NewGoError(err))
				}
				return u8
			})
		})

		got, err := runtimetest.EvalBytes(t, nil, runtime.Config{
			Modules: []runtime.Module{binMod},
		}, `return await Promise.resolve(readBin());`)
		if err != nil {
			t.Fatalf("EvalBytes failed: %v", err)
		}
		if disposed.Load() != 1 {
			t.Fatalf("disposed = %d, want 1", disposed.Load())
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("EvalBytes = %x, want %x", got, want)
		}
	})

	t.Run("compiled bundle scenarios across fresh, cold, warm, reused, and concurrent", func(t *testing.T) {
		t.Parallel()

		asyncStore := asyncmod.NewMemoryStore(map[string]string{"item": "from-async"})
		nativeStore := kvmod.NewMemoryStore(map[string]string{"item": "from-native"})

		cfg := runtime.Config{
			Bundle: loadCompiledEntry(t),
			Modules: []runtime.Module{
				nodejs.New(nodejs.Options{
					NativeModules: map[string]require.ModuleLoader{
						kvmod.ModuleName: kvmod.Loader(nativeStore),
					},
				}),
				syncmod.New(syncmod.Options{Prefix: "scenarios"}),
				asyncmod.New(asyncStore),
			},
		}

		type combinedResult struct {
			Tagged      string  `json:"tagged"`
			AsyncValue  string  `json:"asyncValue"`
			NativeValue *string `json:"nativeValue"`
		}

		runtimetest.RunScenarios(t, cfg, runtimetest.AllScenarios(), func(ctx context.Context, rt *runtime.Runtime, opts runtime.CallOptions) error {
			got, err := runtime.CallWithOptions[combinedResult](rt, syncmod.WithRunTag(ctx, "s"), opts, "combined", "item")
			if err != nil {
				return err
			}
			if got.Tagged != "scenarios:s:item" || got.AsyncValue != "from-async" ||
				got.NativeValue == nil || *got.NativeValue != "from-native" {
				return fmt.Errorf("unexpected combined result: %+v", got)
			}
			return nil
		})
	})
}
