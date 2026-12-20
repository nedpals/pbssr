package unicodeescaping

import (
	"context"
	"encoding/json"
	"errors"
	goruntime "runtime"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

const controlledBundlePath = "testdata/controlled.cjs"

func runtimeVersion() string { return goruntime.Version() }

func newControlledRuntime(tb testing.TB, execution runtime.Execution, modules ...runtime.Module) *runtime.Runtime {
	tb.Helper()
	rt := runtime.New(runtime.Config{
		Bundle:        runtime.BundleFile(controlledBundlePath),
		Execution:     execution,
		RenderTimeout: 10 * time.Second,
		Modules:       modules,
	})
	tb.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = rt.Shutdown(ctx)
	})
	return rt
}

func pooledExecution() runtime.Execution {
	return runtime.PoolConfig{
		MaxIdle:      1,
		MaxRunsPerVM: runtime.Unlimited,
		MaxIdleTime:  runtime.NoTimeout,
	}
}

func warmupRuntime(tb testing.TB, rt *runtime.Runtime) {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Warmup(ctx, 1); err != nil {
		tb.Fatalf("warmup runtime: %v", err)
	}
}

func toJSArgs(vm *goja.Runtime, args []any) ([]goja.Value, error) {
	out := make([]goja.Value, len(args))
	for i, arg := range args {
		switch v := arg.(type) {
		case string:
			// Keep the Go string as a Goja string value so large inputs are
			// not JSON-encoded and re-parsed just to cross the Go/JS boundary.
			out[i] = vm.ToValue(v)
		case int:
			out[i] = vm.ToValue(v)
		default:
			parsed, err := runtime.ParseJSON(vm, arg)
			if err != nil {
				return nil, err
			}
			out[i] = parsed
		}
	}
	return out, nil
}

func decodeEntryResult(vm *goja.Runtime, val goja.Value, out any) error {
	if out == nil {
		return nil
	}
	raw, err := runtime.StringifyJSON(vm, val)
	if err != nil {
		return err
	}
	if raw == nil {
		return errors.New("entry returned undefined")
	}
	return json.Unmarshal(raw, out)
}

func callEntry(ctx context.Context, rt *runtime.Runtime, method string, args []any, out any) error {
	return rt.Run(ctx, runtime.RunOptions{}, func(ctx context.Context, vm *runtime.VM) error {
		gojaVM := vm.Goja()
		jsArgs, err := toJSArgs(gojaVM, args)
		if err != nil {
			return err
		}
		val, err := vm.CallEntry(vm.Entry(), method, jsArgs...)
		if err != nil {
			return err
		}
		return decodeEntryResult(gojaVM, val, out)
	})
}

func callEntryMap(tb testing.TB, rt *runtime.Runtime, method string, args ...any) map[string]float64 {
	tb.Helper()
	var out map[string]float64
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := callEntry(ctx, rt, method, args, &out); err != nil {
		tb.Fatalf("%s: %v", method, err)
	}
	return out
}

func callEntryInts(tb testing.TB, rt *runtime.Runtime, method string, args ...any) []int {
	tb.Helper()
	var out []int
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := callEntry(ctx, rt, method, args, &out); err != nil {
		tb.Fatalf("%s: %v", method, err)
	}
	return out
}

type renderFullResult struct {
	HTML      string
	Markup    string
	Bootstrap string
	Items     int
}

func callRenderFull(tb testing.TB, rt *runtime.Runtime, raw, mode string) renderFullResult {
	tb.Helper()
	var out renderFullResult
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	err := rt.Run(ctx, runtime.RunOptions{}, func(ctx context.Context, vm *runtime.VM) error {
		gojaVM := vm.Goja()
		val, err := vm.CallEntry(vm.Entry(), "renderFull",
			gojaVM.ToValue(raw), gojaVM.ToValue(mode))
		if err != nil {
			return err
		}
		obj := val.ToObject(gojaVM)
		out.HTML = obj.Get("html").String()
		out.Markup = obj.Get("markup").String()
		out.Bootstrap = obj.Get("bootstrap").String()
		out.Items = int(obj.Get("items").ToInteger())
		return nil
	})
	if err != nil {
		tb.Fatalf("renderFull mode=%s: %v", mode, err)
	}
	return out
}
