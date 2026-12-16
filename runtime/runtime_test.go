package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func newTestRuntime(t *testing.T, js string, opts ...func(*runtime.Config)) *runtime.Runtime {
	t.Helper()
	cfg := runtime.Config{
		Bundle: runtime.BundleBytes("", []byte(js)).WithDevReload(),
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	r := runtime.New(cfg)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestCallFormatsAndGenerics(t *testing.T) {
	ctx := context.Background()

	t.Run("sync and variadic args on named export", func(t *testing.T) {
		r := newTestRuntime(t, `
			var __PB_SSR__ = {
				add: function(a, b, c) { return a + b + (c || 0); },
				greet: function(name) { return { hello: name }; },
				retUndef: function() { return undefined; },
				retNull: function() { return null; }
			};
		`)

		sum, err := runtime.Call[int](r, ctx, "add", 10, 20, 12)
		if err != nil {
			t.Fatalf("Call add failed: %v", err)
		}
		if sum != 42 {
			t.Fatalf("expected 42, got %d", sum)
		}

		type greetRes struct {
			Hello string `json:"hello"`
		}
		gr, err := runtime.Call[greetRes](r, ctx, "greet", "world")
		if err != nil {
			t.Fatalf("Call greet failed: %v", err)
		}
		if gr.Hello != "world" {
			t.Fatalf("expected world, got %q", gr.Hello)
		}

		rawUndef, err := r.Call(ctx, "retUndef")
		if err != nil {
			t.Fatalf("Call retUndef failed: %v", err)
		}
		if rawUndef != nil {
			t.Fatalf("expected nil for undefined, got %q", string(rawUndef))
		}

		rawNull, err := r.Call(ctx, "retNull")
		if err != nil {
			t.Fatalf("Call retNull failed: %v", err)
		}
		if string(rawNull) != "null" {
			t.Fatalf("expected \"null\" for null, got %q", string(rawNull))
		}
	})

	t.Run("async Promise and custom thenable", func(t *testing.T) {
		r := newTestRuntime(t, `
			var __PB_SSR__ = {
				asyncFn: function(x) {
					return new Promise(function(resolve) {
						setTimeout(function() { resolve({ doubled: x * 2 }); }, 0);
					});
				},
				thenableFn: function(x) {
					return {
						then: function(onFulfilled) {
							setImmediate(function() { onFulfilled(x + 1); });
						}
					};
				}
			};
		`)

		type res struct {
			Doubled int `json:"doubled"`
		}
		out, err := runtime.Call[res](r, ctx, "asyncFn", 21)
		if err != nil {
			t.Fatalf("Call asyncFn failed: %v", err)
		}
		if out.Doubled != 42 {
			t.Fatalf("expected 42, got %d", out.Doubled)
		}

		n, err := runtime.Call[int](r, ctx, "thenableFn", 9)
		if err != nil {
			t.Fatalf("Call thenableFn failed: %v", err)
		}
		if n != 10 {
			t.Fatalf("expected 10, got %d", n)
		}
	})

	t.Run("default export function", func(t *testing.T) {
		r1 := newTestRuntime(t, `var __PB_SSR__ = function(x) { return x * 3; };`)
		v1, err := runtime.Call[int](r1, ctx, "", 7)
		if err != nil || v1 != 21 {
			t.Fatalf("expected 21, got %d (err=%v)", v1, err)
		}

		r2 := newTestRuntime(t, `var __PB_SSR__ = { default: function(x) { return x * 4; } };`)
		v2, err := runtime.Call[int](r2, ctx, "", 7)
		if err != nil || v2 != 28 {
			t.Fatalf("expected 28, got %d (err=%v)", v2, err)
		}
	})

	t.Run("default object method", func(t *testing.T) {
		r := newTestRuntime(t, `
			var __PB_SSR__ = {
				default: {
					prefix: "ok:",
					render: function(name) { return this.prefix + name; }
				}
			};
		`)
		out, err := runtime.Call[string](r, ctx, "render", "ssr")
		if err != nil {
			t.Fatalf("Call render failed: %v", err)
		}
		if out != "ok:ssr" {
			t.Fatalf("expected ok:ssr, got %q", out)
		}
	})

	t.Run("JS throw and promise rejection", func(t *testing.T) {
		r := newTestRuntime(t, `
			var __PB_SSR__ = {
				boom: function() { throw new Error("kaboom"); },
				rejectMe: function() { return Promise.reject(new Error("rejected!")); }
			};
		`)
		if _, err := r.Call(ctx, "boom"); err == nil || !strings.Contains(err.Error(), "kaboom") {
			t.Fatalf("expected kaboom error, got %v", err)
		}
		if _, err := r.Call(ctx, "rejectMe"); err == nil || !strings.Contains(err.Error(), "rejected!") {
			t.Fatalf("expected rejected! error, got %v", err)
		}
	})

	t.Run("timeout and interrupt", func(t *testing.T) {
		r := newTestRuntime(t, `
			var __PB_SSR__ = {
				spin: function() { while (true) {} }
			};
		`, func(c *runtime.Config) {
			c.RenderTimeout = 30 * time.Millisecond
		})

		_, err := r.Call(ctx, "spin")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded, got %v", err)
		}

		_, err = r.CallWithOptions(ctx, runtime.CallOptions{Timeout: 20 * time.Millisecond}, "spin")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded with CallOptions.Timeout, got %v", err)
		}
	})

	t.Run("default calls keep the warm pool untouched", func(t *testing.T) {
		r := newTestRuntime(t, `
			let counter = 0;
			globalThis.__PB_SSR__ = { inc() { return ++counter; } };
		`)
		if err := r.Warmup(ctx, 1); err != nil {
			t.Fatal(err)
		}
		pooled := runtime.CallOptions{AllowPooledVM: true}
		for _, tc := range []struct {
			name string
			opts runtime.CallOptions
			want int
		}{
			{"pooled", pooled, 1},
			{"zero options", runtime.CallOptions{}, 1},
			{"pooled again", pooled, 2},
		} {
			if got, err := runtime.CallWithOptions[int](r, ctx, tc.opts, "inc"); err != nil || got != tc.want {
				t.Fatalf("%s: got %d, %v, want %d", tc.name, got, err, tc.want)
			}
		}
		if got, err := runtime.Call[int](r, ctx, "inc"); err != nil || got != 1 {
			t.Fatalf("plain Call: got %d, %v, want 1", got, err)
		}
		if err := r.Run(ctx, runtime.RunOptions{}, func(_ context.Context, vm *runtime.VM) error {
			value, err := vm.CallEntry(vm.Entry(), "inc")
			if err != nil {
				return err
			}
			if got := value.ToInteger(); got != 1 {
				t.Errorf("plain Run: got %d, want 1", got)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if st := r.Stats(); st.VMCreations != 4 || st.IdleVMs != 1 {
			t.Fatalf("unexpected pool stats: %+v", st)
		}
	})
}

func TestBoltOnModuleAndDispatchAsync(t *testing.T) {
	ctx := context.Background()

	t.Run("module global survives cleanGlobals and OnReset runs", func(t *testing.T) {
		var resetCount atomic.Int64
		var entryNilInInit bool

		mod := runtime.ModuleFunc(func(vm *runtime.VM) error {
			entryNilInInit = vm.Entry() == nil
			vm.OnReset(func() {
				resetCount.Add(1)
			})
			return vm.Goja().Set("__CUSTOM_HOST__", map[string]any{
				"version": 7,
			})
		})

		r := newTestRuntime(t, `
			var __PB_SSR__ = {
				check: function() {
					globalThis.__STRAY_GLOBAL__ = "leak";
					return typeof __CUSTOM_HOST__ === "object" ? __CUSTOM_HOST__.version : -1;
				},
				hasStray: function() {
					return typeof __STRAY_GLOBAL__;
				}
			};
		`, func(c *runtime.Config) {
			c.Modules = []runtime.Module{mod}
			c.MaxConcurrent = 1
			c.PoolSize = 1
		})

		v1, err := runtime.CallWithOptions[int](r, ctx, runtime.CallOptions{AllowPooledVM: true}, "check")
		if err != nil || v1 != 7 {
			t.Fatalf("expected 7, got %d (%v)", v1, err)
		}
		if !entryNilInInit {
			t.Fatalf("expected vm.Entry() to be nil during Module.InitVM")
		}
		if resetCount.Load() != 1 {
			t.Fatalf("expected 1 OnReset call, got %d", resetCount.Load())
		}

		// Second run on same pooled VM: stray global was cleaned, module global survived.
		stray, err := runtime.CallWithOptions[string](r, ctx, runtime.CallOptions{AllowPooledVM: true}, "hasStray")
		if err != nil || stray != "undefined" {
			t.Fatalf("expected stray global to be undefined, got %q (%v)", stray, err)
		}
		v2, err := runtime.CallWithOptions[int](r, ctx, runtime.CallOptions{AllowPooledVM: true}, "check")
		if err != nil || v2 != 7 {
			t.Fatalf("expected module global to survive cleanGlobals, got %d (%v)", v2, err)
		}
		if resetCount.Load() != 3 {
			t.Fatalf("expected 3 OnReset calls, got %d", resetCount.Load())
		}
	})

	t.Run("DispatchAsync concurrent resolution and Await", func(t *testing.T) {
		mod := runtime.ModuleFunc(func(vm *runtime.VM) error {
			return vm.Goja().Set("asyncEcho", func(call goja.FunctionCall) goja.Value {
				msg := call.Argument(0).String()
				delayMs := call.Argument(1).ToInteger()
				promise, resolve, reject := vm.Goja().NewPromise()
				if _, err := vm.DispatchAsync(func(bgCtx context.Context) func() {
					select {
					case <-time.After(time.Duration(delayMs) * time.Millisecond):
					case <-bgCtx.Done():
						return nil
					}
					return func() {
						_ = resolve(vm.Goja().ToValue("echo:" + msg))
					}
				}); err != nil {
					_ = reject(vm.Goja().NewGoError(err))
				}
				return vm.Goja().ToValue(promise)
			})
		})

		r := newTestRuntime(t, `
			var __PB_SSR__ = {
				runAll: function() {
					return Promise.all([
						asyncEcho("slow", 25),
						asyncEcho("fast", 5)
					]);
				}
			};
		`, func(c *runtime.Config) {
			c.Modules = []runtime.Module{mod}
		})

		out, err := runtime.Call[[]string](r, ctx, "runAll")
		if err != nil {
			t.Fatalf("Call runAll failed: %v", err)
		}
		if len(out) != 2 || out[0] != "echo:slow" || out[1] != "echo:fast" {
			t.Fatalf("unexpected asyncEcho results: %v", out)
		}
	})

	t.Run("DispatchAsync cancellation on timeout", func(t *testing.T) {
		canceled := make(chan struct{}, 1)
		mod := runtime.ModuleFunc(func(vm *runtime.VM) error {
			return vm.Goja().Set("hangAsync", func(goja.FunctionCall) goja.Value {
				promise, _, reject := vm.Goja().NewPromise()
				if _, err := vm.DispatchAsync(func(bgCtx context.Context) func() {
					<-bgCtx.Done()
					select {
					case canceled <- struct{}{}:
					default:
					}
					return nil
				}); err != nil {
					_ = reject(vm.Goja().NewGoError(err))
				}
				return vm.Goja().ToValue(promise)
			})
		})

		r := newTestRuntime(t, `
			var __PB_SSR__ = {
				hang: function() { return hangAsync(); }
			};
		`, func(c *runtime.Config) {
			c.Modules = []runtime.Module{mod}
			c.RenderTimeout = 30 * time.Millisecond
		})

		_, err := r.Call(ctx, "hang")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded, got %v", err)
		}
		select {
		case <-canceled:
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("DispatchAsync background context was not canceled on timeout")
		}
	})

	t.Run("DispatchAsync panic forwarded to VM goroutine", func(t *testing.T) {
		mod := runtime.ModuleFunc(func(vm *runtime.VM) error {
			return vm.Goja().Set("panicAsync", func(goja.FunctionCall) goja.Value {
				promise, _, reject := vm.Goja().NewPromise()
				if _, err := vm.DispatchAsync(func(context.Context) func() {
					panic("bg-boom")
				}); err != nil {
					_ = reject(vm.Goja().NewGoError(err))
				}
				return vm.Goja().ToValue(promise)
			})
		})

		r := newTestRuntime(t, `
			var __PB_SSR__ = {
				go: function() { return panicAsync(); }
			};
		`, func(c *runtime.Config) {
			c.Modules = []runtime.Module{mod}
		})

		_, err := r.Call(ctx, "go")
		if err == nil || !strings.Contains(err.Error(), "bg-boom") {
			t.Fatalf("expected forwarded panic error containing bg-boom, got %v", err)
		}
	})
}

func TestPoolLifecycleAndReload(t *testing.T) {
	ctx := context.Background()

	t.Run("Warmup, Stats, MaxRendersPerVM, Close", func(t *testing.T) {
		r := newTestRuntime(t, `var __PB_SSR__ = { ping: function() { return "pong"; } };`, func(c *runtime.Config) {
			c.MaxConcurrent = 2
			c.PoolSize = 2
			c.MaxRendersPerVM = 2
		})

		if err := r.Warmup(ctx, 2); err != nil {
			t.Fatalf("Warmup failed: %v", err)
		}
		st := r.Stats()
		if st.IdleVMs != 2 || st.VMCreations != 2 {
			t.Fatalf("expected 2 idle VMs after warmup, got %+v", st)
		}

		for i := 0; i < 3; i++ {
			if _, err := r.CallWithOptions(ctx, runtime.CallOptions{AllowPooledVM: true}, "ping"); err != nil {
				t.Fatalf("Call %d failed: %v", i, err)
			}
		}
		st = r.Stats()
		if st.VMRecycles != 1 || st.TotalRenders != 3 {
			t.Fatalf("expected 1 recycle and 3 renders, got %+v", st)
		}

		if err := r.Close(); err != nil {
			t.Fatalf("Close failed: %v", err)
		}
		if st := r.Stats(); st.IdleVMs != 0 {
			t.Fatalf("expected 0 idle VMs after Close, got %+v", st)
		}
		if err := r.Warmup(ctx, 1); !errors.Is(err, runtime.ErrClosed) {
			t.Fatalf("expected ErrClosed on Warmup after Close, got %v", err)
		}
		if _, err := r.CallWithOptions(ctx, runtime.CallOptions{AllowPooledVM: true}, "ping"); !errors.Is(err, runtime.ErrClosed) {
			t.Fatalf("expected ErrClosed on Call after Close, got %v", err)
		}
	})

	t.Run("MaxIdleTime evicts stale VMs", func(t *testing.T) {
		r := newTestRuntime(t, `var __PB_SSR__ = { ping: function() { return "ok"; } };`, func(c *runtime.Config) {
			c.MaxConcurrent = 1
			c.PoolSize = 1
			c.MaxIdleTime = 15 * time.Millisecond
		})
		if _, err := r.CallWithOptions(ctx, runtime.CallOptions{AllowPooledVM: true}, "ping"); err != nil {
			t.Fatalf("first Call failed: %v", err)
		}
		time.Sleep(30 * time.Millisecond)
		if _, err := r.CallWithOptions(ctx, runtime.CallOptions{AllowPooledVM: true}, "ping"); err != nil {
			t.Fatalf("second Call failed: %v", err)
		}
		st := r.Stats()
		if st.VMEvictions != 1 || st.VMCreations != 2 {
			t.Fatalf("expected 1 eviction and 2 creations, got %+v", st)
		}
	})

	t.Run("ErrBusy when capacity exhausted", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		r := newTestRuntime(t, `var __PB_SSR__ = {};`, func(c *runtime.Config) {
			c.MaxConcurrent = 1
			c.PoolSize = 1
		})

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = r.Run(ctx, runtime.RunOptions{}, func(context.Context, *runtime.VM) error {
				close(entered)
				<-release
				return nil
			})
		}()

		<-entered
		err := r.Run(ctx, runtime.RunOptions{}, func(context.Context, *runtime.VM) error { return nil })
		close(release)
		wg.Wait()

		if !errors.Is(err, runtime.ErrBusy) {
			t.Fatalf("expected ErrBusy, got %v", err)
		}
	})

	t.Run("ErrBundleNotFound on disk and BundleFS", func(t *testing.T) {
		rDisk := runtime.New(runtime.Config{
			Bundle: runtime.BundleFile(filepath.Join(t.TempDir(), "missing.cjs")).WithDevReload(),
		})
		if _, err := rDisk.Call(ctx, "x"); !errors.Is(err, runtime.ErrBundleNotFound) {
			t.Fatalf("expected ErrBundleNotFound on disk, got %v", err)
		}

		rFS := runtime.New(runtime.Config{
			Bundle: runtime.BundleFS(fstest.MapFS{}, "missing.cjs").WithDevReload(),
		})
		if _, err := rFS.Call(ctx, "x"); !errors.Is(err, runtime.ErrBundleNotFound) {
			t.Fatalf("expected ErrBundleNotFound on BundleFS, got %v", err)
		}
	})

	t.Run("hot reload on disk file change", func(t *testing.T) {
		dir := t.TempDir()
		bundlePath := filepath.Join(dir, "entry-server.cjs")
		if err := os.WriteFile(bundlePath, []byte(`var __PB_SSR__ = { ver: function() { return 1; } };`), 0o600); err != nil {
			t.Fatal(err)
		}

		r := runtime.New(runtime.Config{
			Bundle: runtime.BundleFile(bundlePath).WithDevReload(),
		})
		t.Cleanup(func() { _ = r.Close() })

		v1, err := runtime.Call[int](r, ctx, "ver")
		if err != nil || v1 != 1 {
			t.Fatalf("expected 1, got %d (%v)", v1, err)
		}

		// Write a different-sized bundle and bump modTime to trigger reload.
		newSrc := []byte(`var __PB_SSR__ = { ver: function() { return 200; } }; // reloaded`)
		if err := os.WriteFile(bundlePath, newSrc, 0o600); err != nil {
			t.Fatal(err)
		}
		future := time.Now().Add(2 * time.Second)
		_ = os.Chtimes(bundlePath, future, future)

		v2, err := runtime.Call[int](r, ctx, "ver")
		if err != nil || v2 != 200 {
			t.Fatalf("expected 200 after reload, got %d (%v)", v2, err)
		}
		if st := r.Stats(); st.BundleReloads != 2 {
			t.Fatalf("expected 2 bundle reloads, got %+v", st)
		}
	})
}

func TestCoreWebAPIsAndNoFetchByDefault(t *testing.T) {
	ctx := context.Background()

	r := newTestRuntime(t, `
		var __PB_SSR__ = {
			inspect: async function() {
				// 1. No fetch/HTTP/location/window by default
				var noFetch = {
					fetch: typeof fetch,
					Headers: typeof Headers,
					Request: typeof Request,
					Response: typeof Response,
					FormData: typeof FormData,
					location: typeof location,
					window: typeof window
				};

				// 2. TextEncoder / TextDecoder
				var enc = new TextEncoder();
				var dec = new TextDecoder();
				var encoded = enc.encode("hello 🌍");
				var decoded = dec.decode(encoded);
				var intoBuf = new Uint8Array(5);
				var intoRes = enc.encodeInto("hello!", intoBuf);

				// 3. URL / URLSearchParams
				var u = new URL("https://example.com:8443/path?a=1&b=2#frag");
				u.searchParams.set("a", "9");
				u.searchParams.append("c", "3");

				// 4. Intl
				var intlDate = new Intl.DateTimeFormat("en-US", { year: "numeric", month: "short", day: "numeric", timeZone: "UTC" }).format(new Date(Date.UTC(2025, 0, 15)));
				var intlNum = new Intl.NumberFormat("en-US", { style: "currency", currency: "USD" }).format(1234.5);
				var intlPlural = new Intl.PluralRules("en-US").select(2);
				var intlList = new Intl.ListFormat("en-US").format(["a", "b", "c"]);
				var intlCol = new Intl.Collator("en-US").compare("a", "b");
				var intlLoc = new Intl.Locale("en-US").language;

				// 5. crypto.subtle + randomUUID + getRandomValues
				var uuid = crypto.randomUUID();
				var randArr = crypto.getRandomValues(new Uint8Array(4));
				var digestBuf = await crypto.subtle.digest("SHA-256", enc.encode("abc"));
				var hmacKey = await crypto.subtle.importKey("raw", enc.encode("secret"), { name: "HMAC", hash: "SHA-256" }, false, ["sign", "verify"]);
				var sig = await crypto.subtle.sign("HMAC", hmacKey, enc.encode("payload"));
				var verified = await crypto.subtle.verify("HMAC", hmacKey, sig, enc.encode("payload"));

				// 6. ReadableStream
				var rs = new ReadableStream({
					start: function(c) {
						c.enqueue("chunk1");
						c.enqueue("chunk2");
						c.close();
					}
				});
				var reader = rs.getReader();
				var r1 = await reader.read();
				var r2 = await reader.read();
				var r3 = await reader.read();

				// 7. Blob / File
				var blob = new Blob(["hi ", "there"], { type: "text/plain" });
				var blobText = await blob.text();
				var file = new File(["data"], "test.txt");

				// 8. structuredClone
				var orig = { a: 1, nested: [2, 3], map: new Map([["k", "v"]]) };
				var cloned = structuredClone(orig);
				cloned.nested.push(4);

				// 9. localStorage / sessionStorage
				localStorage.setItem("lsKey", "lsVal");
				sessionStorage.setItem("ssKey", "ssVal");

				// 10. Zero-delay timers + MessageChannel
				var timerRes = await new Promise(function(resolve) {
					var mc = new MessageChannel();
					mc.port2.onmessage = function(evt) { resolve(evt.data); };
					mc.port1.postMessage("via-mc");
				});

				return {
					noFetch: noFetch,
					decoded: decoded,
					intoRes: intoRes,
					urlHref: u.toString(),
					intlDate: intlDate,
					intlNum: intlNum,
					intlPlural: intlPlural,
					intlList: intlList,
					intlCol: intlCol,
					intlLoc: intlLoc,
					uuidLen: uuid.length,
					randLen: randArr.length,
					digestLen: digestBuf.byteLength,
					verified: verified,
					streamChunks: [r1.value, r2.value, r3.done],
					blobText: blobText,
					fileName: file.name,
					origLen: orig.nested.length,
					clonedMapVal: cloned.map.get("k"),
					lsVal: localStorage.getItem("lsKey"),
					ssVal: sessionStorage.getItem("ssKey"),
					timerRes: timerRes
				};
			},
			checkStorageCleared: function() {
				return {
					ls: localStorage.getItem("lsKey"),
					ss: sessionStorage.getItem("ssKey")
				};
			}
		};
	`, func(c *runtime.Config) {
		c.MaxConcurrent = 1
		c.PoolSize = 1
	})

	raw, err := r.CallWithOptions(ctx, runtime.CallOptions{AllowPooledVM: true}, "inspect")
	if err != nil {
		t.Fatalf("Call inspect failed: %v", err)
	}

	var res struct {
		NoFetch      map[string]string           `json:"noFetch"`
		Decoded      string                      `json:"decoded"`
		IntoRes      struct{ Read, Written int } `json:"intoRes"`
		URLHref      string                      `json:"urlHref"`
		IntlDate     string                      `json:"intlDate"`
		IntlNum      string                      `json:"intlNum"`
		IntlPlural   string                      `json:"intlPlural"`
		IntlList     string                      `json:"intlList"`
		IntlCol      int                         `json:"intlCol"`
		IntlLoc      string                      `json:"intlLoc"`
		UUIDLen      int                         `json:"uuidLen"`
		RandLen      int                         `json:"randLen"`
		DigestLen    int                         `json:"digestLen"`
		Verified     bool                        `json:"verified"`
		StreamChunks []any                       `json:"streamChunks"`
		BlobText     string                      `json:"blobText"`
		FileName     string                      `json:"fileName"`
		OrigLen      int                         `json:"origLen"`
		ClonedMapVal string                      `json:"clonedMapVal"`
		LSVal        string                      `json:"lsVal"`
		SSVal        string                      `json:"ssVal"`
		TimerRes     string                      `json:"timerRes"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal inspect result: %v", err)
	}

	for k, v := range res.NoFetch {
		if v != "undefined" {
			t.Fatalf("expected typeof %s === 'undefined', got %q", k, v)
		}
	}
	if res.Decoded != "hello 🌍" {
		t.Fatalf("TextDecoder mismatch: %q", res.Decoded)
	}
	if res.IntoRes.Read != 5 || res.IntoRes.Written != 5 {
		t.Fatalf("encodeInto mismatch: %+v", res.IntoRes)
	}
	if !strings.Contains(res.URLHref, "a=9") || !strings.Contains(res.URLHref, "c=3") {
		t.Fatalf("URL mismatch: %q", res.URLHref)
	}
	if res.IntlDate == "" || res.IntlNum != "$1,234.50" || res.IntlPlural != "other" || res.IntlList != "a, b, and c" || res.IntlCol != -1 || res.IntlLoc != "en" {
		t.Fatalf("Intl mismatch: %+v", res)
	}
	if res.UUIDLen != 36 || res.RandLen != 4 || res.DigestLen != 32 || !res.Verified {
		t.Fatalf("crypto mismatch: uuid=%d rand=%d digest=%d verified=%v", res.UUIDLen, res.RandLen, res.DigestLen, res.Verified)
	}
	if len(res.StreamChunks) != 3 || res.StreamChunks[0] != "chunk1" || res.StreamChunks[1] != "chunk2" || res.StreamChunks[2] != true {
		t.Fatalf("ReadableStream mismatch: %v", res.StreamChunks)
	}
	if res.BlobText != "hi there" || res.FileName != "test.txt" {
		t.Fatalf("Blob/File mismatch: %q / %q", res.BlobText, res.FileName)
	}
	if res.OrigLen != 2 || res.ClonedMapVal != "v" {
		t.Fatalf("structuredClone mismatch: origLen=%d map=%q", res.OrigLen, res.ClonedMapVal)
	}
	if res.LSVal != "lsVal" || res.SSVal != "ssVal" {
		t.Fatalf("storage mismatch: ls=%q ss=%q", res.LSVal, res.SSVal)
	}
	if res.TimerRes != "via-mc" {
		t.Fatalf("MessageChannel mismatch: %q", res.TimerRes)
	}

	// Verify storage is cleared on reset between pooled runs.
	cleared, err := runtime.CallWithOptions[map[string]*string](r, ctx, runtime.CallOptions{AllowPooledVM: true}, "checkStorageCleared")
	if err != nil {
		t.Fatalf("checkStorageCleared failed: %v", err)
	}
	if cleared["ls"] != nil || cleared["ss"] != nil {
		t.Fatalf("expected storage to be cleared on reset, got %v", cleared)
	}

	// Verify ExposeWindow: true exposes window === globalThis.
	rWin := newTestRuntime(t, `var __PB_SSR__ = { hasWin: function() { return typeof window === "object" && window === globalThis; } };`, func(c *runtime.Config) {
		c.ExposeWindow = true
	})
	hasWin, err := runtime.Call[bool](rWin, ctx, "hasWin")
	if err != nil || !hasWin {
		t.Fatalf("expected window === globalThis when ExposeWindow=true, got %v (%v)", hasWin, err)
	}
}

func TestRuntimeAcquireTimeout(t *testing.T) {
	t.Run("negative AcquireTimeout fails immediately and preserves sentinel", func(t *testing.T) {
		cfg := (runtime.Config{AcquireTimeout: -1}).Normalized()
		if cfg.AcquireTimeout != -1 {
			t.Fatalf("Normalized().AcquireTimeout = %v, want -1", cfg.AcquireTimeout)
		}

		entered := make(chan struct{})
		release := make(chan struct{})
		r := newTestRuntime(t, `var __PB_SSR__ = {};`, func(c *runtime.Config) {
			c.MaxConcurrent = 1
			c.AcquireTimeout = -1
		})

		done := make(chan error, 1)
		go func() {
			done <- r.Run(t.Context(), runtime.RunOptions{}, func(context.Context, *runtime.VM) error {
				close(entered)
				<-release
				return nil
			})
		}()

		<-entered
		err := r.Run(t.Context(), runtime.RunOptions{}, func(context.Context, *runtime.VM) error { return nil })
		close(release)
		if holdErr := <-done; holdErr != nil {
			t.Fatalf("holder Run failed: %v", holdErr)
		}
		if !errors.Is(err, runtime.ErrBusy) {
			t.Fatalf("concurrent Run = %v, want ErrBusy", err)
		}
	})

	t.Run("positive AcquireTimeout queues burst until release", func(t *testing.T) {
		hold1Entered := make(chan struct{})
		hold2Entered := make(chan struct{})
		release1 := make(chan struct{})
		release2 := make(chan struct{})
		firstBurstEntered := make(chan struct{})
		var firstBurstOnce sync.Once

		r := newTestRuntime(t, `var __PB_SSR__ = {};`, func(c *runtime.Config) {
			c.MaxConcurrent = 2
			c.AcquireTimeout = 2 * time.Second
		})

		var wg sync.WaitGroup
		errs := make(chan error, 8)
		runHolder := func(entered, release chan struct{}) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- r.Run(t.Context(), runtime.RunOptions{}, func(ctx context.Context, _ *runtime.VM) error {
					close(entered)
					select {
					case <-release:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				})
			}()
		}

		runHolder(hold1Entered, release1)
		runHolder(hold2Entered, release2)
		<-hold1Entered
		<-hold2Entered

		const burstCount = 6
		burstStarted := make(chan struct{}, burstCount)
		for range burstCount {
			wg.Add(1)
			go func() {
				defer wg.Done()
				burstStarted <- struct{}{}
				errs <- r.Run(t.Context(), runtime.RunOptions{}, func(ctx context.Context, _ *runtime.VM) error {
					firstBurstOnce.Do(func() { close(firstBurstEntered) })
					select {
					case <-release2:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				})
			}()
		}
		for range burstCount {
			<-burstStarted
		}

		close(release1)
		<-firstBurstEntered
		close(release2)

		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("expected all burst runs to succeed, got %v", err)
			}
		}
	})

	t.Run("positive AcquireTimeout expires with ErrBusy and respects ctx cancellation", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		r := newTestRuntime(t, `var __PB_SSR__ = {};`, func(c *runtime.Config) {
			c.MaxConcurrent = 1
			c.AcquireTimeout = 40 * time.Millisecond
			c.RenderTimeout = 5 * time.Second
		})

		done := make(chan error, 1)
		go func() {
			done <- r.Run(t.Context(), runtime.RunOptions{}, func(ctx context.Context, _ *runtime.VM) error {
				close(entered)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
		}()
		<-entered

		if err := r.Run(t.Context(), runtime.RunOptions{}, func(context.Context, *runtime.VM) error { return nil }); !errors.Is(err, runtime.ErrBusy) {
			t.Fatalf("expired wait = %v, want ErrBusy", err)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("holder Run failed: %v", err)
		}

		// Cancellation exits promptly even with a long AcquireTimeout.
		entered2 := make(chan struct{})
		release2 := make(chan struct{})
		rLong := newTestRuntime(t, `var __PB_SSR__ = {};`, func(c *runtime.Config) {
			c.MaxConcurrent = 1
			c.AcquireTimeout = 5 * time.Second
			c.RenderTimeout = 10 * time.Second
		})
		done2 := make(chan error, 1)
		go func() {
			done2 <- rLong.Run(t.Context(), runtime.RunOptions{}, func(ctx context.Context, _ *runtime.VM) error {
				close(entered2)
				select {
				case <-release2:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
		}()
		<-entered2

		waitCtx, cancel := context.WithCancel(t.Context())
		waitStarted := make(chan struct{})
		waitDone := make(chan error, 1)
		go func() {
			close(waitStarted)
			waitDone <- rLong.Run(waitCtx, runtime.RunOptions{}, func(context.Context, *runtime.VM) error { return nil })
		}()
		<-waitStarted
		cancel()

		select {
		case err := <-waitDone:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled wait = %v, want context.Canceled", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("canceled waiter did not exit promptly")
		}
		close(release2)
		if err := <-done2; err != nil {
			t.Fatalf("second holder Run failed: %v", err)
		}
	})
}
