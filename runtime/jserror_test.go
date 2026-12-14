package runtime_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestJSBindingError(t *testing.T) {
	cause := &os.PathError{Op: "open", Path: "fixture", Err: os.ErrNotExist}
	r := newTestRuntime(t, `
		var __PB_SSR__ = {
			sync() { fail() },
			async rejected() { fail() },
			direct() { return Promise.reject(bindingError) }
		};
	`, func(cfg *runtime.Config) {
		cfg.OnInitVM = func(vm *goja.Runtime) error {
			if err := vm.Set("bindingError", cause); err != nil {
				return err
			}
			return vm.Set("fail", func() (int, error) { return 0, cause })
		}
	})
	for _, method := range []string{"sync", "rejected", "direct"} {
		_, err := r.Call(t.Context(), method)
		var js *runtime.JSError
		if !errors.As(err, &js) || js.Message != cause.Error() {
			t.Fatalf("%s: %v", method, err)
		}
		var pathErr *os.PathError
		if !errors.Is(err, os.ErrNotExist) || !errors.As(err, &pathErr) || pathErr != cause {
			t.Errorf("%s lost binding error: %v", method, err)
		}
	}
}

func TestJSError(t *testing.T) {
	r := newTestRuntime(t, `
		function fail() {
			const err = new TypeError("invalid");
			err.code = "INVALID";
			err.cause = new Error("inner");
			throw err;
		}
		var __PB_SSR__ = {
			fail,
			async rejected() { fail() },
			timer() { return new Promise(() => setTimeout(fail, 0)) },
			getter() { throw { message: "original", get stack() { throw Error("oops") } } },
			cycle() { const e = new Error("original"); e.cause = e; return Promise.reject(e) }
		};
	`)
	for _, method := range []string{"fail", "rejected", "timer"} {
		_, err := r.Call(t.Context(), method, "private argument")
		var js *runtime.JSError
		if !errors.As(err, &js) || js.Code != "INVALID" || js.Name != "TypeError" || js.Message != "invalid" || !strings.Contains(js.Stack, "entry-server.cjs") {
			t.Fatalf("%s: %v (%+v)", method, err, js)
		}
		if strings.Contains(err.Error(), "entry-server.cjs") || strings.Contains(err.Error(), "private argument") {
			t.Fatalf("unexpected stack or argument in %v", err)
		}
		var inner *runtime.JSError
		if !errors.As(js.Cause, &inner) || inner.Message != "inner" {
			t.Fatalf("%s lost JS cause: %v", method, js.Cause)
		}
		var ex *goja.Exception
		if method != "rejected" && !errors.As(err, &ex) {
			t.Fatalf("%s lost exception: %v", method, err)
		}
	}
	for _, method := range []string{"getter", "cycle"} {
		_, err := r.Call(t.Context(), method)
		var js *runtime.JSError
		if !errors.As(err, &js) || js.Message != "original" {
			t.Errorf("%s: %v", method, err)
		}
	}
}

func TestJSPrimitiveErrors(t *testing.T) {
	r := newTestRuntime(t, `
		var __PB_SSR__ = {
			sync(v) { throw v },
			reject(v) { return Promise.reject(v) }
		};
	`)
	for _, method := range []string{"sync", "reject"} {
		for _, tc := range []struct {
			args []any
			want string
		}{{nil, "undefined"}, {[]any{nil}, "null"}, {[]any{false}, "false"}, {[]any{0}, "0"}, {[]any{"oops"}, "oops"}} {
			_, err := r.Call(t.Context(), method, tc.args...)
			var js *runtime.JSError
			if !errors.As(err, &js) || js.Message != tc.want {
				t.Errorf("%s(%s): %v", method, tc.want, err)
			}
		}
	}
}
