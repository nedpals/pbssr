package nodejs_test

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja_nodejs/require"
	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/nodejs"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestNewModuleInRuntimeAndRenderer(t *testing.T) {
	t.Run("runtime.Config.Modules without HTTP listener", func(t *testing.T) {
		var mu sync.Mutex
		var logs []string

		rt := runtime.New(runtime.Config{
			Bundle: runtime.BundleBytes("entry.cjs", []byte(`
				const kv = require('app:kv');
				const util = require('node:util');
				globalThis.__PB_SSR__ = {
					read(key) {
						console.log('read:%s', key);
						return util.format('%s=%s:%s', key, kv.get(key), process.env.APP_STAGE);
					},
				};
			`)),
			Logger: func(level string, args ...any) {
				mu.Lock()
				defer mu.Unlock()
				logs = append(logs, fmt.Sprintf("%s:%v", level, args))
			},
			Modules: []runtime.Module{
				nodejs.New(nodejs.Options{
					EnableConsole: true,
					Env:           map[string]string{"APP_STAGE": "test"},
					NativeModules: map[string]require.ModuleLoader{
						"app:kv": func(vm *goja.Runtime, module *goja.Object) {
							exports := module.Get("exports").(*goja.Object)
							_ = exports.Set("get", func(k string) string { return "val:" + k })
						},
					},
				}),
			},
		})
		defer rt.Close()

		got, err := runtime.Call[string](rt, t.Context(), "read", "alpha")
		if err != nil {
			t.Fatalf("Call(read) failed: %v", err)
		}
		if got != "alpha=val:alpha:test" {
			t.Fatalf("got %q, want %q", got, "alpha=val:alpha:test")
		}
		if err := rt.Shutdown(t.Context()); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(logs) != 1 || logs[0] != "log:[read:alpha]" {
			t.Fatalf("logs = %v, want [log:[read:alpha]]", logs)
		}
	})

	t.Run("pbssr.Config.Runtime.Modules", func(t *testing.T) {
		r := pbssr.New(pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("ssr.cjs", []byte(`
					const kv = require('app:kv');
					globalThis.__PB_SSR__ = {
						fetch() {
							return new Response(Buffer.from(kv.get('k')).toString('hex') + '|' + process.env.STAGE);
						},
					};
				`)),
				Modules: []runtime.Module{
					nodejs.New(nodejs.Options{
						Env: map[string]string{"STAGE": "prod"},
						NativeModules: map[string]require.ModuleLoader{
							"app:kv": func(vm *goja.Runtime, module *goja.Object) {
								exports := module.Get("exports").(*goja.Object)
								_ = exports.Set("get", func(k string) string { return "ok:" + k })
							},
						},
					}),
				},
			},
		})
		defer r.Close()

		if got := fetchBody(t, r, "/"); got != "6f6b3a6b|prod" {
			t.Fatalf("body = %q, want 6f6b3a6b|prod", got)
		}
	})
}

func TestPerRuntimeRegistryIsolation(t *testing.T) {
	bundle := runtime.BundleBytes("isolated.cjs", []byte(`
		globalThis.__PB_SSR__ = {
			read() {
				const kv = require('app:kv');
				return kv.value + ':' + (process.env.TENANT || 'none');
			},
			hasKV() {
				try {
					require('app:kv');
					return true;
				} catch (e) {
					return false;
				}
			},
		};
	`))

	makeRuntime := func(value, tenant string, withKV bool) *runtime.Runtime {
		opts := nodejs.Options{
			Env: map[string]string{"TENANT": tenant},
		}
		if withKV {
			opts.NativeModules = map[string]require.ModuleLoader{
				"app:kv": func(vm *goja.Runtime, module *goja.Object) {
					exports := module.Get("exports").(*goja.Object)
					_ = exports.Set("value", value)
				},
			}
		}
		return runtime.New(runtime.Config{
			Bundle:  bundle,
			Modules: []runtime.Module{nodejs.New(opts)},
		})
	}

	rtA := makeRuntime("from-a", "a", true)
	defer rtA.Close()
	rtB := makeRuntime("from-b", "b", true)
	defer rtB.Close()
	rtNone := makeRuntime("", "c", false)
	defer rtNone.Close()

	gotA, err := runtime.Call[string](rtA, t.Context(), "read")
	if err != nil || gotA != "from-a:a" {
		t.Fatalf("rtA = %q, %v", gotA, err)
	}
	gotB, err := runtime.Call[string](rtB, t.Context(), "read")
	if err != nil || gotB != "from-b:b" {
		t.Fatalf("rtB = %q, %v", gotB, err)
	}
	hasKV, err := runtime.Call[bool](rtNone, t.Context(), "hasKV")
	if err != nil || hasKV {
		t.Fatalf("rtNone hasKV = %v, %v (ambient registry leaked across runtimes)", hasKV, err)
	}
	if _, err := runtime.Call[string](rtNone, t.Context(), "read"); err == nil {
		t.Fatal("rtNone read succeeded despite missing app:kv capability")
	}
}

func TestDefensiveCloningAtConstruction(t *testing.T) {
	env := map[string]string{"MODE": "initial"}
	native := map[string]require.ModuleLoader{
		"app:kv": func(vm *goja.Runtime, module *goja.Object) {
			exports := module.Get("exports").(*goja.Object)
			_ = exports.Set("tag", "original")
		},
	}

	mod := nodejs.New(nodejs.Options{
		Env:           env,
		NativeModules: native,
	})

	// Mutate caller maps immediately after construction and concurrently while VMs initialize.
	env["MODE"] = "mutated"
	env["EXTRA"] = "leaked"
	native["app:kv"] = func(vm *goja.Runtime, module *goja.Object) {
		exports := module.Get("exports").(*goja.Object)
		_ = exports.Set("tag", "mutated")
	}
	native["app:injected"] = func(vm *goja.Runtime, module *goja.Object) {
		exports := module.Get("exports").(*goja.Object)
		_ = exports.Set("bad", true)
	}

	rt := runtime.New(runtime.Config{
		Execution:      runtime.PoolConfig{MaxIdle: 4},
		MaxConcurrent:  4,
		AcquireTimeout: 5 * time.Second,
		Bundle: runtime.BundleBytes("clone.cjs", []byte(`
			globalThis.__PB_SSR__ = {
				check() {
					const kv = require('app:kv');
					let injected = false;
					try {
						require('app:injected');
						injected = true;
					} catch (_) {}
					return [
						kv.tag,
						process.env.MODE,
						String(process.env.EXTRA || ''),
						String(injected),
					].join('|');
				},
			};
		`)),
		Modules: []runtime.Module{mod},
	})
	defer rt.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 12)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 20 {
			env["MODE"] = fmt.Sprintf("race-%d", i)
			native[fmt.Sprintf("app:r%d", i)] = func(*goja.Runtime, *goja.Object) {}
		}
	}()
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := runtime.CallWithOptions[string](rt, t.Context(), runtime.CallOptions{}, "check")
			if err != nil {
				errs <- err
				return
			}
			if got != "original|initial||false" {
				errs <- fmt.Errorf("got %q, want original|initial||false", got)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestNativeModuleValidationAndConflicts(t *testing.T) {
	noop := func(*goja.Runtime, *goja.Object) {}

	for _, tc := range []struct {
		name    string
		mods    map[string]require.ModuleLoader
		wantErr error
	}{
		{
			name:    "empty module name",
			mods:    map[string]require.ModuleLoader{"": noop},
			wantErr: nodejs.ErrInvalidNativeModule,
		},
		{
			name:    "whitespace module name",
			mods:    map[string]require.ModuleLoader{"   ": noop},
			wantErr: nodejs.ErrInvalidNativeModule,
		},
		{
			name:    "nil loader",
			mods:    map[string]require.ModuleLoader{"app:kv": nil},
			wantErr: nodejs.ErrInvalidNativeModule,
		},
		{
			name:    "conflicts with sandboxed process",
			mods:    map[string]require.ModuleLoader{"process": noop},
			wantErr: nodejs.ErrNativeModuleConflict,
		},
		{
			name:    "conflicts with sandboxed node:process",
			mods:    map[string]require.ModuleLoader{"node:process": noop},
			wantErr: nodejs.ErrNativeModuleConflict,
		},
		{
			name:    "conflicts with managed console",
			mods:    map[string]require.ModuleLoader{"console": noop},
			wantErr: nodejs.ErrNativeModuleConflict,
		},
		{
			name:    "duplicate normalized names",
			mods:    map[string]require.ModuleLoader{"app:kv": noop, "./app:kv": noop},
			wantErr: nodejs.ErrNativeModuleConflict,
		},
		{
			name:    "normalized managed console name",
			mods:    map[string]require.ModuleLoader{"./console": noop},
			wantErr: nodejs.ErrNativeModuleConflict,
		},
		{
			name:    "conflicts with managed node:console",
			mods:    map[string]require.ModuleLoader{"node:console": noop},
			wantErr: nodejs.ErrNativeModuleConflict,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := runtime.New(runtime.Config{
				Bundle:  runtime.BundleBytes("entry.cjs", []byte(`globalThis.__PB_SSR__ = { ok() { return true; } };`)),
				Modules: []runtime.Module{nodejs.New(nodejs.Options{NativeModules: tc.mods})},
			})
			defer rt.Close()

			err := rt.Validate(t.Context())
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("New Validate err = %v, want %v", err, tc.wantErr)
			}

			// Verify Init escape hatch enforces the exact same validation.
			rtInit := runtime.New(runtime.Config{
				Bundle:   runtime.BundleBytes("entry.cjs", []byte(`globalThis.__PB_SSR__ = { ok() { return true; } };`)),
				OnInitVM: nodejs.Init(nodejs.Options{NativeModules: tc.mods}),
			})
			defer rtInit.Close()

			err = rtInit.Validate(t.Context())
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Init Validate err = %v, want %v", err, tc.wantErr)
			}
		})
	}

	t.Run("explicit Registry may override process", func(t *testing.T) {
		reg := require.NewRegistry()
		rt := runtime.New(runtime.Config{
			Bundle: runtime.BundleBytes("entry.cjs", []byte(`
				globalThis.__PB_SSR__ = {
					read() { return require('process').custom; },
				};
			`)),
			Modules: []runtime.Module{
				nodejs.New(nodejs.Options{
					Registry: reg,
					NativeModules: map[string]require.ModuleLoader{
						"process": func(vm *goja.Runtime, module *goja.Object) {
							exports := module.Get("exports").(*goja.Object)
							_ = exports.Set("custom", "override-ok")
						},
					},
				}),
			},
		})
		defer rt.Close()

		got, err := runtime.Call[string](rt, t.Context(), "read")
		if err != nil || got != "override-ok" {
			t.Fatalf("got %q, %v", got, err)
		}
	})
}

func TestDuplicateNodeJSModuleFailsAndDisposesEarlierModules(t *testing.T) {
	t.Run("two nodejs.New modules in Config.Modules", func(t *testing.T) {
		var events []string
		earlier := runtime.ModuleFunc(func(v *runtime.VM) error {
			events = append(events, "earlier:init")
			v.OnDispose(func() { events = append(events, "earlier:dispose") })
			return nil
		})
		later := runtime.ModuleFunc(func(v *runtime.VM) error {
			events = append(events, "later:init")
			return nil
		})

		rt := runtime.New(runtime.Config{
			Bundle: runtime.BundleBytes("entry.cjs", []byte(`globalThis.__PB_SSR__ = { ok() { return true; } };`)),
			Modules: []runtime.Module{
				earlier,
				nodejs.New(nodejs.Options{}),
				nodejs.New(nodejs.Options{}),
				later,
			},
		})
		defer rt.Close()

		err := rt.Validate(t.Context())
		if !errors.Is(err, nodejs.ErrDuplicateRegistry) {
			t.Fatalf("Validate err = %v, want ErrDuplicateRegistry", err)
		}
		if rt.Revision() != 0 {
			t.Fatalf("Revision = %d, want 0 (failed VM must not publish)", rt.Revision())
		}
		if st := rt.Stats(); st.IdleVMs != 0 || st.VMCreations != 0 {
			t.Fatalf("unexpected stats after init failure: %+v", st)
		}
		if got := strings.Join(events, ","); got != "earlier:init,earlier:dispose" {
			t.Fatalf("events = %q, want earlier:init,earlier:dispose", got)
		}
	})

	t.Run("nodejs.New plus OnInitVM nodejs.Init", func(t *testing.T) {
		var disposed bool
		rt := runtime.New(runtime.Config{
			Bundle: runtime.BundleBytes("entry.cjs", []byte(`globalThis.__PB_SSR__ = { ok() { return true; } };`)),
			Modules: []runtime.Module{
				runtime.ModuleFunc(func(v *runtime.VM) error {
					v.OnDispose(func() { disposed = true })
					return nil
				}),
				nodejs.New(nodejs.Options{}),
			},
			OnInitVM: nodejs.Init(nodejs.Options{}),
		})
		defer rt.Close()

		err := rt.Validate(t.Context())
		if !errors.Is(err, nodejs.ErrDuplicateRegistry) {
			t.Fatalf("Validate err = %v, want ErrDuplicateRegistry", err)
		}
		if !disposed {
			t.Fatal("earlier module OnDispose did not run after duplicate registry failure")
		}
	})
}

func TestNilVMReturnsError(t *testing.T) {
	if err := nodejs.New(nodejs.Options{}).InitVM(nil); err == nil {
		t.Fatal("expected error for nil *runtime.VM")
	}
	if err := nodejs.Init(nodejs.Options{})(nil); err == nil {
		t.Fatal("expected error for nil *goja.Runtime")
	}
}
