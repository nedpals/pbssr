package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestTypedCallResults(t *testing.T) {
	r := newTestRuntime(t, `
		var __PB_SSR__ = {
			async missing() {},
			empty() { return null },
			zero() { return 0 },
			fn() { return () => 1 },
			symbol() { return Symbol() },
			wrong() { return { A: 1, B: "two" } },
			cycle() { const obj = {}; obj.self = obj; return obj },
			broken() { JSON.stringify = () => "{bad"; return {} }
		}
	`)
	ctx := t.Context()
	if n, err := runtime.Call[int](r, ctx, "zero"); err != nil || n != 0 {
		t.Errorf("zero: %d, %v", n, err)
	}
	for method, want := range map[string]string{"missing": "undefined", "empty": "null", "fn": "undefined", "symbol": "undefined"} {
		if _, err := runtime.Call[int](r, ctx, method); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %s error, got %v", method, want, err)
		}
	}
	if _, err := runtime.CallWithOptions[*int](r, ctx, runtime.CallOptions{}, "missing"); err == nil {
		t.Error("undefined accepted for a pointer")
	}
	type result struct{ A, B int }
	var mismatch *json.UnmarshalTypeError
	if got, err := runtime.Call[result](r, ctx, "wrong"); !errors.As(err, &mismatch) || got != (result{}) {
		t.Errorf("partial decode: %+v, %v", got, err)
	}
	var js *runtime.JSError
	if _, err := runtime.Call[any](r, ctx, "cycle"); !errors.As(err, &js) {
		t.Errorf("circular result: %v", err)
	}
	var syntax *json.SyntaxError
	if _, err := runtime.Call[int](r, ctx, "broken"); !errors.As(err, &syntax) {
		t.Errorf("invalid JSON: %v", err)
	}
}

func checkNull[T any](t *testing.T, r *runtime.Runtime) {
	t.Helper()
	var zero T
	got, err := runtime.CallWithOptions[T](r, t.Context(), runtime.CallOptions{}, "empty")
	if err != nil || !reflect.DeepEqual(got, zero) {
		t.Errorf("null into %T: %v, %v", zero, got, err)
	}
}

func TestTypedCallNull(t *testing.T) {
	r := newTestRuntime(t, `var __PB_SSR__ = { async empty() { return null } }`)
	type names []string
	checkNull[*int](t, r)
	checkNull[names](t, r)
	checkNull[map[string]int](t, r)
	checkNull[any](t, r)
	checkNull[error](t, r)
	checkNull[chan int](t, r)
	checkNull[func()](t, r)
	if _, err := runtime.Call[struct{}](r, t.Context(), "empty"); err == nil {
		t.Error("null accepted for a struct")
	}
}

func TestInvoke(t *testing.T) {
	r := newTestRuntime(t, `
		var __PB_SSR__ = { default: {
			n: 0,
			set(value) {
				return new Promise(resolve => setTimeout(() => {
					this.n = value;
					resolve({ toJSON() { throw Error("must not stringify") } });
				}, 0))
			},
			get() { return this.n }
		} }
	`, func(c *runtime.Config) { c.Execution = runtime.Pooled() })
	ctx := t.Context()
	pooled := runtime.CallOptions{}
	if err := r.InvokeWithOptions(ctx, pooled, "set", 42); err != nil {
		t.Fatal(err)
	}
	if err := r.Invoke(ctx, "set", 99); err != nil {
		t.Fatal(err)
	}
	if n, err := runtime.CallWithOptions[int](r, ctx, pooled, "get"); err != nil || n != 99 {
		t.Fatalf("pooled state: %d, %v", n, err)
	}
}

func TestCallFailuresWithOptions(t *testing.T) {
	cause := errors.New("binding failed")
	r := newTestRuntime(t, `
		var __PB_SSR__ = {
			async reject() { fail() },
			spin() { while (true) {} }
		}
	`, func(cfg *runtime.Config) {
		cfg.OnInitVM = func(vm *goja.Runtime) error {
			return vm.Set("fail", func() (int, error) { return 0, cause })
		}
	})
	ctx := t.Context()
	for name, call := range map[string]func(runtime.CallOptions, string) error{
		"typed": func(opts runtime.CallOptions, method string) error {
			_, err := runtime.CallWithOptions[int](r, ctx, opts, method)
			return err
		},
		"invoke": func(opts runtime.CallOptions, method string) error {
			return r.InvokeWithOptions(ctx, opts, method)
		},
		"bytes": func(opts runtime.CallOptions, method string) error {
			_, err := r.CallBytesWithOptions(ctx, opts, method)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := call(runtime.CallOptions{}, "reject")
			var js *runtime.JSError
			if !errors.As(err, &js) || !errors.Is(err, cause) {
				t.Errorf("rejection lost cause: %v", err)
			}
			if err := call(runtime.CallOptions{Timeout: 20 * time.Millisecond}, "spin"); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("timeout: %v", err)
			}
		})
	}
}
