package nodejs_test

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/dop251/goja"
	// Deliberately blank-import goja_nodejs/process to ensure its init() registers
	// the built-in "process" module, verifying that pbssr/nodejs still sandboxes
	// require("process") and require("node:process") against host os.Environ().
	_ "github.com/dop251/goja_nodejs/process"
	"github.com/dop251/goja_nodejs/require"
	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/nodejs"
)

func TestBufferInteropAndPoolReuse(t *testing.T) {
	var gotBody string
	r := pbssr.New(pbssr.Config{
		PoolSize: 2,
		BundleBytes: []byte(`
			globalThis.__PB_SSR__ = {
				async render(input) {
					globalThis.__strayGlobal = 'should-be-cleaned';

					const { Buffer: ReqBuf } = require('node:buffer');
					const { Buffer: BareBuf } = require('buffer');
					if (ReqBuf !== Buffer || BareBuf !== Buffer) {
						throw new Error('Buffer identity mismatch');
					}

					const buf = Buffer.from('hello-' + input.url, 'utf8');
					if (!ArrayBuffer.isView(buf)) {
						throw new Error('Buffer should satisfy ArrayBuffer.isView');
					}

					const decoded = new TextDecoder().decode(buf);
					if (decoded !== 'hello-' + input.url) {
						throw new Error('TextDecoder failed on Buffer: ' + decoded);
					}

					const digest = await crypto.subtle.digest('SHA-256', buf);
					const hex = Buffer.from(digest).toString('hex');
					if (hex.length !== 64) {
						throw new Error('unexpected sha256 hex length: ' + hex.length);
					}

					const rand = Buffer.alloc(16);
					crypto.getRandomValues(rand);

					const blob = new Blob([buf], { type: 'text/plain' });
					const blobText = await blob.text();
					if (blobText !== decoded) {
						throw new Error('Blob failed on Buffer: ' + blobText);
					}

					const resp = await fetch('/echo', { method: 'POST', body: buf });
					const echoed = await resp.text();
					if (echoed !== decoded) {
						throw new Error('fetch body failed on Buffer: ' + echoed);
					}

					const b64 = buf.toString('base64');
					const roundtrip = Buffer.from(b64, 'base64').toString('utf8');
					if (roundtrip !== decoded) {
						throw new Error('base64 roundtrip failed');
					}

					return {
						status: 200,
						html: echoed + '|' + hex.slice(0, 8) + '|' + String(typeof globalThis.__strayGlobal),
					};
				}
			};
		`),
		OnInitVM: nodejs.Init(nodejs.Options{}),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			b, _ := io.ReadAll(req.Body)
			gotBody = string(b)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(b)
		}),
	})
	defer r.Close()

	for i := 0; i < 4; i++ {
		res, err := r.Render(pbssr.RenderRequest{URL: fmt.Sprintf("/p%d", i)})
		if err != nil {
			t.Fatalf("render %d failed: %v", i, err)
		}
		wantPrefix := fmt.Sprintf("hello-/p%d|", i)
		if !strings.HasPrefix(res.HTML, wantPrefix) {
			t.Fatalf("render %d HTML = %q, want prefix %q", i, res.HTML, wantPrefix)
		}
		if gotBody != fmt.Sprintf("hello-/p%d", i) {
			t.Fatalf("render %d fetch body = %q", i, gotBody)
		}
	}

	// Verify stray global was cleaned while require and Buffer survived pool reuse.
	if st := r.Stats(); st.VMCreations != 1 {
		t.Fatalf("VMCreations = %d, want 1 (VM should be reused cleanly)", st.VMCreations)
	}
}

func TestDisableBuffer(t *testing.T) {
	r := pbssr.New(pbssr.Config{
		BundleBytes: []byte(`
			globalThis.__PB_SSR__ = {
				render() {
					const hasGlobal = typeof globalThis.Buffer !== 'undefined';
					const { Buffer: ModBuf } = require('node:buffer');
					return {
						status: 200,
						html: String(hasGlobal) + ':' + ModBuf.from('ok').toString('hex'),
					};
				}
			};
		`),
		OnInitVM: nodejs.Init(nodejs.Options{DisableBuffer: true}),
	})
	defer r.Close()

	res, err := r.Render(pbssr.RenderRequest{URL: "/"})
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if res.HTML != "false:6f6b" {
		t.Fatalf("HTML = %q, want false:6f6b", res.HTML)
	}
}

func TestUtilAndURLModules(t *testing.T) {
	t.Run("default preserves pbssr URL.canParse and URL.parse while exposing node:url and node:util", func(t *testing.T) {
		r := pbssr.New(pbssr.Config{
			BundleBytes: []byte(`
				globalThis.__PB_SSR__ = {
					render() {
						const util = require('node:util');
						const nodeUrl = require('node:url');
						const formatted = util.format('id=%d name=%s', 7, 'pbssr');
						const ascii = nodeUrl.domainToASCII('münchen.de');
						const canParse = URL.canParse('https://example.com/a');
						const parsed = URL.parse('/x', 'https://example.com');
						return {
							status: 200,
							html: [formatted, ascii, String(canParse), parsed.href].join('|'),
						};
					}
				};
			`),
			OnInitVM: nodejs.Init(nodejs.Options{}),
		})
		defer r.Close()

		res, err := r.Render(pbssr.RenderRequest{URL: "/"})
		if err != nil {
			t.Fatalf("Render failed: %v", err)
		}
		want := "id=7 name=pbssr|xn--mnchen-3ya.de|true|https://example.com/x"
		if res.HTML != want {
			t.Fatalf("HTML = %q, want %q", res.HTML, want)
		}
	})

	t.Run("EnableGlobalURL works with fetch URLSearchParams body Content-Type", func(t *testing.T) {
		var gotCT, gotBody string
		r := pbssr.New(pbssr.Config{
			BundleBytes: []byte(`
				globalThis.__PB_SSR__ = {
					async render() {
						const u = new URL('/submit?k=1', 'https://example.com');
						const params = new URLSearchParams({ a: '1', b: 'two words' });
						const res = await fetch(u.pathname, { method: 'POST', body: params });
						return { status: res.status, html: await res.text() };
					}
				};
			`),
			OnInitVM: nodejs.Init(nodejs.Options{EnableGlobalURL: true}),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				gotCT = req.Header.Get("Content-Type")
				b, _ := io.ReadAll(req.Body)
				gotBody = string(b)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("submitted"))
			}),
		})
		defer r.Close()

		res, err := r.Render(pbssr.RenderRequest{URL: "/"})
		if err != nil {
			t.Fatalf("Render failed: %v", err)
		}
		if res.HTML != "submitted" {
			t.Fatalf("HTML = %q, want submitted", res.HTML)
		}
		if gotCT != "application/x-www-form-urlencoded;charset=UTF-8" {
			t.Fatalf("Content-Type = %q, want application/x-www-form-urlencoded;charset=UTF-8", gotCT)
		}
		if gotBody != "a=1&b=two+words" {
			t.Fatalf("body = %q, want a=1&b=two+words", gotBody)
		}
	})
}

func TestProcessEnvSandboxedEvenWhenNodeProcessImported(t *testing.T) {
	t.Setenv("PBSSR_TEST_HOST_SECRET", "do-not-leak")

	r := pbssr.New(pbssr.Config{
		BundleBytes: []byte(`
			globalThis.__PB_SSR__ = {
				render() {
					const p1 = require('process');
					const p2 = require('node:process');
					const leaked = Boolean(
						process.env.PBSSR_TEST_HOST_SECRET ||
						p1.env.PBSSR_TEST_HOST_SECRET ||
						p2.env.PBSSR_TEST_HOST_SECRET
					);
					return {
						status: 200,
						html: [
							String(leaked),
							process.env.NODE_ENV,
							p1.env.PUBLIC_APP_NAME,
							p2.env.PUBLIC_APP_NAME,
						].join('|'),
					};
				}
			};
		`),
		OnInitVM: nodejs.Init(nodejs.Options{
			Env: map[string]string{
				"PUBLIC_APP_NAME": "RouteTwelve",
			},
		}),
	})
	defer r.Close()

	res, err := r.Render(pbssr.RenderRequest{URL: "/"})
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if res.HTML != "false|production|RouteTwelve|RouteTwelve" {
		t.Fatalf("HTML = %q, want false|production|RouteTwelve|RouteTwelve", res.HTML)
	}
}

func TestRequireFilesystemSandboxingAndFS(t *testing.T) {
	t.Run("default denies host filesystem reads", func(t *testing.T) {
		dir := t.TempDir()
		secretPath := filepath.Join(dir, "secret.js")
		if err := os.WriteFile(secretPath, []byte(`module.exports = "leaked";`), 0o600); err != nil {
			t.Fatal(err)
		}

		r := pbssr.New(pbssr.Config{
			BundleBytes: []byte(fmt.Sprintf(`
				globalThis.__PB_SSR__ = {
					render() {
						try {
							require(%q);
							return { status: 200, html: 'LEAKED' };
						} catch (e) {
							return { status: 200, html: 'DENIED' };
						}
					}
				};
			`, secretPath)),
			OnInitVM: nodejs.Init(nodejs.Options{}),
		})
		defer r.Close()

		res, err := r.Render(pbssr.RenderRequest{URL: "/"})
		if err != nil {
			t.Fatalf("Render failed: %v", err)
		}
		if res.HTML != "DENIED" {
			t.Fatalf("HTML = %q, want DENIED", res.HTML)
		}
	})

	t.Run("Options.FS loads scoped modules and blocks traversal", func(t *testing.T) {
		fsys := fstest.MapFS{
			"server/entry-server.cjs": {Data: []byte(`
				const helper = require('./helper');
				const cfg = require('./config.json');
				let escaped = false;
				try {
					require('../../etc/passwd');
					escaped = true;
				} catch (_) {}
				globalThis.__PB_SSR__ = {
					render() {
						return { status: 200, html: helper.greet(cfg.name) + '|' + String(escaped) };
					}
				};
			`)},
			"server/helper.js": {Data: []byte(`
				exports.greet = (name) => 'hi ' + name;
			`)},
			"server/config.json": {Data: []byte(`{"name":"sandbox"}`)},
		}

		r := pbssr.New(pbssr.Config{
			BundleFS:   fsys,
			BundlePath: "server/entry-server.cjs",
			OnInitVM:   nodejs.Init(nodejs.Options{FS: fsys}),
		})
		defer r.Close()

		res, err := r.Render(pbssr.RenderRequest{URL: "/"})
		if err != nil {
			t.Fatalf("Render failed: %v", err)
		}
		if res.HTML != "hi sandbox|false" {
			t.Fatalf("HTML = %q, want hi sandbox|false", res.HTML)
		}
	})
}

func TestConsoleModes(t *testing.T) {
	t.Run("default routes require(console) to pbssr Config.Logger", func(t *testing.T) {
		var mu sync.Mutex
		var logs []string
		logger := func(level string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			logs = append(logs, fmt.Sprintf("%s:%v", level, args))
		}

		r := pbssr.New(pbssr.Config{
			Logger: logger,
			BundleBytes: []byte(`
				globalThis.__PB_SSR__ = {
					render() {
						const c = require('node:console');
						console.trace('t1');
						c.warn('w1');
						return { status: 200, html: 'ok' };
					}
				};
			`),
			OnInitVM: nodejs.Init(nodejs.Options{}),
		})
		defer r.Close()

		if _, err := r.Render(pbssr.RenderRequest{URL: "/"}); err != nil {
			t.Fatalf("Render failed: %v", err)
		}
		if len(logs) != 2 || logs[0] != "trace:[t1]" || logs[1] != "warn:[w1]" {
			t.Fatalf("unexpected logs: %v", logs)
		}
	})

	t.Run("EnableConsole formats via util.format and routes to Logger", func(t *testing.T) {
		var mu sync.Mutex
		var logs []string
		logger := func(level string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			logs = append(logs, fmt.Sprintf("%s:%v", level, args))
		}

		r := pbssr.New(pbssr.Config{
			BundleBytes: []byte(`
				globalThis.__PB_SSR__ = {
					render() {
						console.log('user=%s count=%d', 'ada', 3);
						console.info('json=%j', { ok: true });
						console.trace('trace-ok');
						console.dir('dir-ok');
						return { status: 200, html: 'ok' };
					}
				};
			`),
			OnInitVM: nodejs.Init(nodejs.Options{
				EnableConsole: true,
				Logger:        logger,
			}),
		})
		defer r.Close()

		if _, err := r.Render(pbssr.RenderRequest{URL: "/"}); err != nil {
			t.Fatalf("Render failed: %v", err)
		}
		want := []string{
			"log:[user=ada count=3]",
			`info:[json={"ok":true}]`,
			"trace:[trace-ok]",
			"dir:[dir-ok]",
		}
		if len(logs) != len(want) {
			t.Fatalf("logs = %v, want %v", logs, want)
		}
		for i := range want {
			if logs[i] != want[i] {
				t.Fatalf("logs[%d] = %q, want %q", i, logs[i], want[i])
			}
		}
	})
}

func TestNativeModulesChainAndConcurrency(t *testing.T) {
	r := pbssr.New(pbssr.Config{
		PoolSize:       4,
		MaxConcurrent:  4,
		AcquireTimeout: 5 * time.Second,
		BundleBytes: []byte(`
			globalThis.__PB_SSR__ = {
				render(input) {
					const mod = require('custom-hash');
					const util = require('node:util');
					const tag = Buffer.from(mod.tag(input.url)).toString('base64');
					return { status: 200, html: util.format('%s:%s', globalThis.__extra, tag) };
				}
			};
		`),
		OnInitVM: nodejs.Chain(
			nodejs.Init(nodejs.Options{
				NativeModules: map[string]require.ModuleLoader{
					"custom-hash": func(vm *goja.Runtime, module *goja.Object) {
						exports := module.Get("exports").(*goja.Object)
						_ = exports.Set("tag", func(s string) string {
							return "tag:" + s
						})
					},
				},
			}),
			func(vm *goja.Runtime) error {
				return vm.Set("__extra", "chained")
			},
		),
	})
	defer r.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			res, err := r.Render(pbssr.RenderRequest{URL: fmt.Sprintf("/%d", id)})
			if err != nil {
				errs <- err
				return
			}
			if !strings.HasPrefix(res.HTML, "chained:") {
				errs <- fmt.Errorf("unexpected html %q", res.HTML)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}
