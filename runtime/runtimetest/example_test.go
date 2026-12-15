package runtimetest_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
	"github.com/nedpals/playground/pbssr/runtime/runtimetest"
)

// fakeKVStore is a small thread-safe in-memory Go store demonstrating how
// consumer tests exercise real Goja extensions without HTTP, Node, or browser.
type fakeKVStore struct {
	mu   sync.RWMutex
	data map[string][]byte
	hook func(ctx context.Context, key string) ([]byte, error)
}

func (s *fakeKVStore) get(ctx context.Context, key string) ([]byte, error) {
	if s.hook != nil {
		return s.hook(ctx, key)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	val, ok := s.data[key]
	s.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("kv: key %q not found", key)
	}
	cp := make([]byte, len(val))
	copy(cp, val)
	return cp, nil
}

// kvExampleModule installs globalThis.kv.getText(key) and kv.getBytes(key)
// using real VM.TryDispatchAsync and OnDispose hooks.
func kvExampleModule(store *fakeKVStore, onDispose func()) runtime.Module {
	return runtime.ModuleFunc(func(v *runtime.VM) error {
		if onDispose != nil {
			v.OnDispose(onDispose)
		}
		gojaVM := v.Goja()
		obj := gojaVM.NewObject()
		dispatch := func(call goja.FunctionCall, asBytes bool) goja.Value {
			promise, resolve, reject := gojaVM.NewPromise()
			if len(call.Arguments) < 1 {
				_ = reject(gojaVM.NewTypeError("kv: key is required"))
				return gojaVM.ToValue(promise)
			}
			key := call.Arguments[0].String()
			_, err := v.TryDispatchAsync(func(ctx context.Context) func() {
				// Worker goroutine: Go data only.
				raw, getErr := store.get(ctx, key)
				return func() {
					// Back on VM owner goroutine.
					if getErr != nil {
						_ = reject(gojaVM.NewGoError(getErr))
						return
					}
					if asBytes {
						ab := gojaVM.NewArrayBuffer(raw)
						ctor := gojaVM.Get("Uint8Array")
						if u8, ctorErr := gojaVM.New(ctor, gojaVM.ToValue(ab)); ctorErr == nil {
							_ = resolve(u8)
							return
						}
						_ = resolve(ab)
						return
					}
					_ = resolve(string(raw))
				}
			})
			if err != nil {
				_ = reject(gojaVM.NewGoError(err))
			}
			return gojaVM.ToValue(promise)
		}
		if err := obj.Set("getText", func(call goja.FunctionCall) goja.Value { return dispatch(call, false) }); err != nil {
			return err
		}
		if err := obj.Set("getBytes", func(call goja.FunctionCall) goja.Value { return dispatch(call, true) }); err != nil {
			return err
		}
		return gojaVM.Set("kv", obj)
	})
}

// TestExampleExternalKVExtension demonstrates testing a third-party async KV
// module from an external package (`package runtimetest_test`) against a fake
// in-memory Go store with cancellation, errors, binary values, and cleanup.
func TestExampleExternalKVExtension(t *testing.T) {
	t.Parallel()

	store := &fakeKVStore{
		data: map[string][]byte{
			"hello": []byte("world"),
			"bin":   {0xde, 0xad, 0xbe, 0xef},
		},
	}

	var disposed int
	rt := runtimetest.New(t, runtime.Config{
		PoolSize: 1,
		Bundle: runtimetest.BundleSource("kv-example.cjs", `
			globalThis.__PB_SSR__ = {
				async readText(key) { return await kv.getText(key); },
				async readBytes(key) { return await kv.getBytes(key); },
			};
		`),
		Modules: []runtime.Module{
			kvExampleModule(store, func() { disposed++ }),
		},
	})
	ctx := runtimetest.Context(t)

	got, err := runtimetest.CallPooled[string](rt, ctx, "readText", "hello")
	if err != nil {
		t.Fatalf("readText(hello): %v", err)
	}
	if got != "world" {
		t.Fatalf("got %q, want %q", got, "world")
	}

	raw, err := runtimetest.CallBytesPooled(rt, ctx, "readBytes", "bin")
	if err != nil {
		t.Fatalf("readBytes(bin): %v", err)
	}
	if string(raw) != string([]byte{0xde, 0xad, 0xbe, 0xef}) {
		t.Fatalf("readBytes(bin) = %x, want deadbeef", raw)
	}

	// Missing key rejects the JS Promise and surfaces *runtime.JSError.
	if _, err := runtimetest.CallPooled[string](rt, ctx, "readText", "missing"); err == nil {
		t.Fatal("expected error for missing key")
	} else {
		var jsErr *runtime.JSError
		if !errors.As(err, &jsErr) {
			t.Fatalf("expected *runtime.JSError, got %T: %v", err, err)
		}
	}

	// Barrier-controlled cancellation with zero sleeps.
	started := runtimetest.NewGate()
	canceled := runtimetest.NewGate()
	cancelStore := &fakeKVStore{
		hook: func(ctx context.Context, _ string) ([]byte, error) {
			started.Open()
			<-ctx.Done()
			canceled.Open()
			return nil, ctx.Err()
		},
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		_, evalErr := runtimetest.Eval[string](t, cancelCtx, runtime.Config{
			Modules: []runtime.Module{kvExampleModule(cancelStore, nil)},
		}, `return await kv.getText("slow");`)
		errCh <- evalErr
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

	// Explicit Shutdown verifies OnDispose ran for the pooled VM.
	runtimetest.Shutdown(t, rt)
	if disposed < 1 {
		t.Fatalf("expected OnDispose to run on shutdown, got %d", disposed)
	}
}

// BenchmarkCallPooled demonstrates reusing runtimetest helpers with *testing.B
// (testing.TB) to benchmark a warmed pooled real-VM workload.
func BenchmarkCallPooled(b *testing.B) {
	store := &fakeKVStore{data: map[string][]byte{"greeting": []byte("hello")}}
	rt := runtimetest.New(b, runtime.Config{
		PoolSize: 2,
		Bundle: runtimetest.BundleSource("bench.cjs", `
			globalThis.__PB_SSR__ = {
				async greet(key) {
					return (await kv.getText(key)) + "!";
				},
			};
		`),
		Modules: []runtime.Module{kvExampleModule(store, nil)},
	})
	runtimetest.Warmup(b, rt, 2)

	// Use b.Context() inside the benchmark loop so long -benchtime runs are not
	// bounded by DefaultTimeout while each call still keeps RenderTimeout.
	ctx := b.Context()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := runtimetest.CallPooled[string](rt, ctx, "greet", "greeting")
		if err != nil {
			b.Fatal(err)
		}
		if got != "hello!" {
			b.Fatalf("got %q, want %q", got, "hello!")
		}
	}
}

// BenchmarkCallFresh demonstrates benchmarking fresh single-use VMs via
// runtimetest for sensitive or tenant-scoped workloads.
func BenchmarkCallFresh(b *testing.B) {
	store := &fakeKVStore{data: map[string][]byte{"greeting": []byte("hello")}}
	rt := runtimetest.New(b, runtime.Config{
		Bundle: runtimetest.BundleSource("bench-fresh.cjs", `
			globalThis.__PB_SSR__ = {
				async greet(key) {
					return (await kv.getText(key)) + "!";
				},
			};
		`),
		Modules: []runtime.Module{kvExampleModule(store, nil)},
	})
	runtimetest.Validate(b, rt)

	ctx := b.Context()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := runtimetest.CallFresh[string](rt, ctx, "greet", "greeting")
		if err != nil {
			b.Fatal(err)
		}
		if got != "hello!" {
			b.Fatalf("got %q, want %q", got, "hello!")
		}
	}
}
