package nodejs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja_nodejs/require"
	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/asynccontext"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/nodejs"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestNodeJSAsyncHooksOptInAndDifferentialParity(t *testing.T) {
	t.Run("disabled by default", func(t *testing.T) {
		rt := runtime.New(runtime.Config{
			Bundle: runtime.BundleBytes("default-off.cjs", []byte(`
				globalThis.__PB_SSR__ = {
					check() {
						const has = (name) => {
							try { require(name); return true; } catch (_) { return false; }
						};
						return {
							nodeSpec: has('node:async_hooks'),
							bareSpec: has('async_hooks'),
							globalALS: typeof globalThis.AsyncLocalStorage !== 'undefined',
						};
					},
				};
			`)),
			Modules: []runtime.Module{nodejs.New(nodejs.Options{})},
		})
		defer rt.Close()

		type checkRes struct {
			NodeSpec  bool `json:"nodeSpec"`
			BareSpec  bool `json:"bareSpec"`
			GlobalALS bool `json:"globalALS"`
		}
		got, err := runtime.Call[checkRes](rt, t.Context(), "check")
		if err != nil {
			t.Fatalf("check failed: %v", err)
		}
		if got.NodeSpec || got.BareSpec || got.GlobalALS {
			t.Fatalf("async_hooks should be opt-in only, got %+v", got)
		}
	})

	t.Run("opt-in exposes node:async_hooks and async_hooks without global pollution", func(t *testing.T) {
		rt := runtime.New(runtime.Config{
			Bundle: runtime.BundleBytes("opt-in.cjs", []byte(`
				const modNode = require('node:async_hooks');
				const modBare = require('async_hooks');
				globalThis.__PB_SSR__ = {
					inspect() {
						return {
							sameCtor: modNode.AsyncLocalStorage === modBare.AsyncLocalStorage,
							globalALS: typeof globalThis.AsyncLocalStorage !== 'undefined',
							exports: Object.keys(modNode),
						};
					},
				};
			`)),
			Modules: []runtime.Module{nodejs.New(nodejs.Options{EnableAsyncLocalStorage: true})},
		})
		defer rt.Close()

		type inspectRes struct {
			SameCtor  bool     `json:"sameCtor"`
			GlobalALS bool     `json:"globalALS"`
			Exports   []string `json:"exports"`
		}
		got, err := runtime.Call[inspectRes](rt, t.Context(), "inspect")
		if err != nil {
			t.Fatalf("inspect failed: %v", err)
		}
		if !got.SameCtor || got.GlobalALS {
			t.Fatalf("unexpected async_hooks module shape: %+v", got)
		}
		if len(got.Exports) != 1 || got.Exports[0] != "AsyncLocalStorage" {
			t.Fatalf("exports = %v, want [AsyncLocalStorage]", got.Exports)
		}
	})

	t.Run("differential Node vs Goja parity via require(node:async_hooks)", func(t *testing.T) {
		contractPath, err := filepath.Abs(filepath.Join("..", "asynccontext", "testdata", "als_contract.cjs"))
		if err != nil {
			t.Fatal(err)
		}
		contractSrc, err := os.ReadFile(contractPath)
		if err != nil {
			t.Fatalf("read contract suite: %v", err)
		}

		bundle := append([]byte(nil), contractSrc...)
		bundle = append(bundle, []byte(`
			const { AsyncLocalStorage } = require('node:async_hooks');
			globalThis.__PB_SSR__ = {
				run() {
					return globalThis.__ALS_CONTRACT__.runAll(AsyncLocalStorage);
				},
			};
		`)...)

		rt := runtime.New(runtime.Config{
			Bundle:  runtime.BundleBytes("nodejs-als-contract.cjs", bundle),
			Modules: []runtime.Module{nodejs.New(nodejs.Options{EnableAsyncLocalStorage: true})},
		})
		defer rt.Close()

		raw, err := rt.Call(t.Context(), "run")
		if err != nil {
			t.Fatalf("Goja nodejs contract failed: %v", err)
		}
		var gojaRes map[string]any
		if err := json.Unmarshal(raw, &gojaRes); err != nil {
			t.Fatalf("unmarshal Goja output: %v\nraw: %s", err, raw)
		}

		nodePath, err := exec.LookPath("node")
		if err != nil {
			t.Skip("node binary not available in PATH; skipping Node differential comparison")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		harness := `
			const { AsyncLocalStorage } = require('node:async_hooks');
			const contract = require(process.argv[1]);
			contract.runAll(AsyncLocalStorage).then(
				(res) => { process.stdout.write(JSON.stringify(res)); },
				(err) => { console.error(err); process.exit(1); }
			);
		`
		cmd := exec.CommandContext(ctx, nodePath, "-e", harness, contractPath)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("node contract failed: %v\nstderr: %s", err, stderr.String())
		}
		var nodeRes map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &nodeRes); err != nil {
			t.Fatalf("unmarshal Node output: %v", err)
		}
		if !reflect.DeepEqual(gojaRes, nodeRes) {
			gojaJSON, _ := json.MarshalIndent(gojaRes, "", "  ")
			nodeJSON, _ := json.MarshalIndent(nodeRes, "", "  ")
			t.Fatalf("nodejs.New(EnableAsyncLocalStorage) output differs from Node:\nGoja:\n%s\nNode:\n%s", gojaJSON, nodeJSON)
		}
	})
}

func TestNodeJSAsyncHooksErrorCases(t *testing.T) {
	t.Run("nodejs.Init fails explicitly with EnableAsyncLocalStorage", func(t *testing.T) {
		rt := runtime.New(runtime.Config{
			Bundle:   runtime.BundleBytes("init-als.cjs", []byte(`globalThis.__PB_SSR__ = { ok() { return true; } };`)),
			OnInitVM: nodejs.Init(nodejs.Options{EnableAsyncLocalStorage: true}),
		})
		defer rt.Close()

		err := rt.Validate(t.Context())
		if !errors.Is(err, nodejs.ErrAsyncLocalStorageRequiresModule) {
			t.Fatalf("Validate err = %v, want ErrAsyncLocalStorageRequiresModule", err)
		}
	})

	t.Run("NativeModules conflict with managed async_hooks", func(t *testing.T) {
		noop := func(*goja.Runtime, *goja.Object) {}
		for _, spec := range []string{"async_hooks", "node:async_hooks"} {
			t.Run(spec, func(t *testing.T) {
				rt := runtime.New(runtime.Config{
					Bundle: runtime.BundleBytes("conflict.cjs", []byte(`globalThis.__PB_SSR__ = { ok() { return true; } };`)),
					Modules: []runtime.Module{
						nodejs.New(nodejs.Options{
							EnableAsyncLocalStorage: true,
							NativeModules:           map[string]require.ModuleLoader{spec: noop},
						}),
					},
				})
				defer rt.Close()

				err := rt.Validate(t.Context())
				if !errors.Is(err, nodejs.ErrNativeModuleConflict) {
					t.Fatalf("Validate(%q) err = %v, want ErrNativeModuleConflict", spec, err)
				}
			})
		}
	})

	t.Run("combining asynccontext.New and nodejs EnableAsyncLocalStorage rejects duplicate provider", func(t *testing.T) {
		rt := runtime.New(runtime.Config{
			Bundle: runtime.BundleBytes("dup-provider.cjs", []byte(`globalThis.__PB_SSR__ = { ok() { return true; } };`)),
			Modules: []runtime.Module{
				asynccontext.New(),
				nodejs.New(nodejs.Options{EnableAsyncLocalStorage: true}),
			},
		})
		defer rt.Close()

		err := rt.Validate(t.Context())
		if !errors.Is(err, runtime.ErrDuplicateAsyncContextProvider) {
			t.Fatalf("Validate err = %v, want ErrDuplicateAsyncContextProvider", err)
		}
	})
}

func TestNodeJSAsyncHooksWithPBSSRRendererAndConcurrentPool(t *testing.T) {
	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("api:" + r.URL.Path))
	})

	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			PoolSize:        4,
			MaxConcurrent:   4,
			MaxRendersPerVM: 6,
			AcquireTimeout:  5 * time.Second,
			Bundle: runtime.BundleBytes("ssr-als.cjs", []byte(`
				const { AsyncLocalStorage } = require('node:async_hooks');
				const als = new AsyncLocalStorage();
				globalThis.__PB_SSR__ = {
					async fetch(request) {
						const url = new URL(request.url);
						const id = url.searchParams.get('id') || 'none';
						if (als.getStore() !== undefined) {
							return new Response('leaked', { status: 500 });
						}
						const body = await als.run({ id }, async () => {
							const resp = await fetch('/data/' + id);
							const text = await resp.text();
							return text + '|store=' + als.getStore().id;
						});
						return new Response(body);
					},
				};
			`)),
			Modules: []runtime.Module{
				nodejs.New(nodejs.Options{EnableAsyncLocalStorage: true}),
			},
		},
		Fetch: fetch.Config{
			Handler:    apiHandler,
			AllowFetch: func(r *http.Request) bool { return r.Method == http.MethodGet },
		},
	})
	defer r.Close()

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id := fmt.Sprintf("p%02d", idx)
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/?id="+id, nil).WithContext(t.Context())
			resp, err := r.Fetch(req, pbssr.FetchOptions{
				Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled},
			})
			if err != nil {
				errs <- fmt.Errorf("%s: %w", id, err)
				return
			}
			body, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if readErr != nil {
				errs <- fmt.Errorf("%s: read body: %w", id, readErr)
				return
			}
			want := fmt.Sprintf("api:/data/%s|store=%s", id, id)
			if resp.StatusCode != http.StatusOK || string(body) != want {
				errs <- fmt.Errorf("%s: status=%d body=%q want %q", id, resp.StatusCode, string(body), want)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if err := r.Runtime().Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}
