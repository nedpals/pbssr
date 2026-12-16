package nodejs_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dop251/goja"
	"github.com/dop251/goja_nodejs/require"
	"github.com/nedpals/playground/pbssr/nodejs"
	"github.com/nedpals/playground/pbssr/runtime"
)

// TestViteNativeModuleBridge exercises a Vite-built Goja bundle that bridges
// `import { get, has } from "app:kv"` to `globalThis.require("app:kv")`.
// When PBSSR_TEST_NATIVE_LIB_DIR is set (by js-test/vite.test.ts), it runs the
// live Vite library target output directly in real Goja with and without nodejs.New.
func TestViteNativeModuleBridge(t *testing.T) {
	ctx := t.Context()

	var bundle runtime.Bundle
	globalName := "__PB_NATIVE_LIB__"

	if distDir := os.Getenv("PBSSR_TEST_NATIVE_LIB_DIR"); distDir != "" {
		bundle = runtime.BundleFile(filepath.Join(distDir, "server", "library", "entry-library.cjs"))
	} else {
		// Standalone mirror of pbssr/vite's native module bridge output.
		src := `var __PB_NATIVE_LIB__ = (function() {
			var __hostRequire = typeof globalThis !== 'undefined' ? globalThis.require : undefined;
			if (typeof __hostRequire !== 'function') {
				var err = new Error('pbssr: native module "app:kv" requires pbssr/nodejs with require() enabled');
				err.code = 'PBSSR_NATIVE_MODULE_UNAVAILABLE';
				throw err;
			}
			var __mod;
			try {
				__mod = __hostRequire("app:kv");
			} catch (cause) {
				var detail = cause && typeof cause.message === 'string' ? cause.message : String(cause);
				var err2 = new Error('pbssr: native module "app:kv" is not registered on this runtime: ' + detail);
				err2.code = 'PBSSR_NATIVE_MODULE_UNAVAILABLE';
				throw err2;
			}
			if (!__mod || typeof __mod !== 'object') {
				throw new Error('pbssr: native module "app:kv" returned an invalid exports object');
			}
			if (typeof __mod.get === 'undefined' || typeof __mod.has === 'undefined') {
				throw new Error('pbssr: native module "app:kv" is missing required export');
			}
			return {
				async readKV(key) {
					return { exists: __mod.has(key), value: await __mod.get(key) };
				}
			};
		})();
		if (typeof globalThis !== 'undefined') { globalThis.__PB_NATIVE_LIB__ = __PB_NATIVE_LIB__; }`
		bundle = runtime.BundleBytes("native-lib.cjs", []byte(src))
	}

	kvLoader := func(vm *goja.Runtime, module *goja.Object) {
		store := map[string]string{"greeting": "hello-from-goja"}
		exports := module.Get("exports").(*goja.Object)
		_ = exports.Set("has", func(key string) bool {
			_, ok := store[key]
			return ok
		})
		_ = exports.Set("get", func(key string) goja.Value {
			p, resolve, _ := vm.NewPromise()
			if val, ok := store[key]; ok {
				_ = resolve(val)
			} else {
				_ = resolve(goja.Null())
			}
			return vm.ToValue(p)
		})
	}

	// 1. Succeeds when nodejs.New registers "app:kv".
	rt := runtime.New(runtime.Config{
		Bundle:     bundle,
		GlobalName: globalName,
		Modules: []runtime.Module{
			nodejs.New(nodejs.Options{
				NativeModules: map[string]require.ModuleLoader{
					"app:kv": kvLoader,
				},
			}),
		},
	})
	defer rt.Close()

	type kvResult struct {
		Exists bool    `json:"exists"`
		Value  *string `json:"value"`
	}
	got, err := runtime.Call[kvResult](rt, ctx, "readKV", "greeting")
	if err != nil {
		t.Fatalf("runtime.Call(readKV) with nodejs.New: %v", err)
	}
	if !got.Exists || got.Value == nil || *got.Value != "hello-from-goja" {
		t.Fatalf("unexpected readKV result: %+v", got)
	}

	// 2. Fails explicitly at Validate when pbssr/nodejs is NOT installed.
	noNodeRT := runtime.New(runtime.Config{
		Bundle:     bundle,
		GlobalName: globalName,
	})
	defer noNodeRT.Close()
	if err := noNodeRT.Validate(ctx); err == nil || !strings.Contains(err.Error(), "pbssr/nodejs") {
		t.Fatalf("expected explicit pbssr/nodejs error without nodejs.New, got %v", err)
	}

	// 3. Fails explicitly at Validate when "app:kv" is not registered on the runtime.
	unregisteredRT := runtime.New(runtime.Config{
		Bundle:     bundle,
		GlobalName: globalName,
		Modules:    []runtime.Module{nodejs.New(nodejs.Options{})},
	})
	defer unregisteredRT.Close()
	if err := unregisteredRT.Validate(ctx); err == nil || !strings.Contains(err.Error(), "app:kv") {
		t.Fatalf("expected explicit unregistered native module error, got %v", err)
	}
}
