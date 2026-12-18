package runtime_test

import (
	"context"
	"testing"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func newTimerBenchRuntime(b *testing.B, modules ...runtime.Module) *runtime.Runtime {
	b.Helper()
	rt := runtime.New(runtime.Config{
		Execution:     runtime.PoolConfig{MaxIdle: 1},
		MaxConcurrent: 1,
		Modules:       modules,
		Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  syncFast() { return 1; },
  async zero() {
    return await new Promise(resolve => setTimeout(() => resolve(1), 0));
  },
  async delayed() {
    return await new Promise(resolve => setTimeout(() => resolve(1), 1));
  },
  async host() {
    return await __hostAsync();
  }
};
`)),
	})
	if err := rt.Warmup(context.Background(), 1); err != nil {
		_ = rt.Close()
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = rt.Close() })
	return rt
}

func benchmarkTimerCall(b *testing.B, rt *runtime.Runtime, method string) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := runtime.CallWithOptions[int](rt, context.Background(), runtime.CallOptions{}, method)
		if err != nil || got != 1 {
			b.Fatalf("%s: got %d err=%v", method, got, err)
		}
	}
}

func BenchmarkTimerSyncFastPath(b *testing.B) {
	rt := newTimerBenchRuntime(b)
	benchmarkTimerCall(b, rt, "syncFast")
}

func BenchmarkTimerZeroDelay(b *testing.B) {
	rt := newTimerBenchRuntime(b)
	benchmarkTimerCall(b, rt, "zero")
}

func BenchmarkTimerPositiveDelay1ms(b *testing.B) {
	rt := newTimerBenchRuntime(b)
	benchmarkTimerCall(b, rt, "delayed")
}

func BenchmarkTimerHostAsync(b *testing.B) {
	rt := newTimerBenchRuntime(b, runtime.ModuleFunc(func(v *runtime.VM) error {
		vm := v.Goja()
		return vm.Set("__hostAsync", func(goja.FunctionCall) goja.Value {
			p, resolve, reject := vm.NewPromise()
			_, err := v.DispatchAsync(func(context.Context) func() {
				return func() { _ = resolve(1) }
			})
			if err != nil {
				_ = reject(vm.NewGoError(err))
			}
			return vm.ToValue(p)
		})
	}))
	benchmarkTimerCall(b, rt, "host")
}
