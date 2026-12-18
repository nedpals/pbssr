package pbssr

import (
	"context"
	"errors"
	"fmt"
	"github.com/nedpals/playground/pbssr/fetch"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr/runtime"
)

func TestActionableDiagnostics(t *testing.T) {
	t.Run("missing global", func(t *testing.T) {
		r := New(Config{
			Runtime: runtime.Config{
				Bundle:     runtime.BundleBytes("", []byte(`const x = 1;`)),
				GlobalName: "__MY_SSR__",
			},
		})
		defer r.Close()

		_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://example.test/", nil), FetchOptions{})
		if err == nil {
			t.Fatal("expected error")
		}
		for _, want := range []string{"__MY_SSR__", "IIFE", "pbssr/vite"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err=%q missing %q", err.Error(), want)
			}
		}
	})

	t.Run("compile error ES2020 hint", func(t *testing.T) {
		r := New(Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(`const x = await Promise.resolve(1);`)),
			},
		})
		defer r.Close()

		_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://example.test/", nil), FetchOptions{})
		if err == nil {
			t.Fatal("expected compile error")
		}
		if !strings.Contains(err.Error(), "ES2020 or earlier syntax") {
			t.Fatalf("err=%q missing ES2020 hint", err.Error())
		}
	})

	t.Run("browser-only globals ReferenceError hint", func(t *testing.T) {
		for _, global := range []string{"window", "document", "HTMLElement", "Element", "MutationObserver"} {
			t.Run(global, func(t *testing.T) {
				r := New(Config{
					Runtime: runtime.Config{
						Bundle: runtime.BundleBytes("", []byte("const _x = "+global+"; globalThis.__PB_SSR__ = { fetch() { return new Response('ok'); } };")),
					},
				})
				defer r.Close()

				_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://example.test/", nil), FetchOptions{})
				if err == nil {
					t.Fatal("expected ReferenceError")
				}
				for _, want := range []string{global, "clientOnlyPackages/clientStubs", "typeof window !== 'undefined'"} {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("err=%q missing %q", err.Error(), want)
					}
				}
			})
		}
	})

	t.Run("missing fetch function", func(t *testing.T) {
		r := New(Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = { default: {} };`)),
			},
		})
		defer r.Close()

		_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://example.test/", nil), FetchOptions{})
		if err == nil {
			t.Fatal("expected error")
		}
		for _, want := range []string{`entry "fetch" is not a function`, `export default (req, ctx) => Response`, `export default { fetch(req, ctx) {} }`} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err=%q missing %q", err.Error(), want)
			}
		}
	})

	t.Run("non-Response return value", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			expr string
			want string
		}{
			{"object", `({status: 200})`, "Object"},
			{"string", `"hello"`, "string (hello)"},
			{"number", `42`, "int64 (42)"},
			{"array", `[1, 2]`, "Array"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				r := New(Config{
					Runtime: runtime.Config{
						Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = { fetch() { return `+tc.expr+`; } };`)),
					},
				})
				defer r.Close()

				_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://example.test/", nil), FetchOptions{})
				if err == nil {
					t.Fatal("expected error")
				}
				if !strings.Contains(err.Error(), "must return a Response") || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("err=%q want 'must return a Response' and %q", err.Error(), tc.want)
				}
			})
		}
	})
}

func TestSentinelErrorsPreserved(t *testing.T) {
	t.Run("ErrBundleNotFound", func(t *testing.T) {
		r := New(Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleFile("/nonexistent/pbssr-bundle-missing.cjs").WithDevReload(),
			},
		})
		defer r.Close()
		_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://example.test/", nil), FetchOptions{})
		if !errors.Is(err, ErrBundleNotFound) {
			t.Fatalf("got %v, want errors.Is(ErrBundleNotFound)", err)
		}
	})

	t.Run("ErrClosed", func(t *testing.T) {
		r := New(Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response('ok'); } };`)),
			},
		})
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://example.test/", nil), FetchOptions{})
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("got %v, want errors.Is(ErrClosed)", err)
		}
	})

	t.Run("ErrBusy", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		defer close(release)

		r := New(Config{
			Runtime: runtime.Config{
				Bundle:        runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = { async fetch() { await fetch('/hold'); return new Response('ok'); } };`)),
				MaxConcurrent: 1,
				Execution:     runtime.PoolConfig{MaxIdle: 1},
			},
			Fetch: fetch.Config{
				AllowFetch: allowFixtureRoutes("GET /hold"),
				Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					close(started)
					<-release
					w.WriteHeader(http.StatusOK)
				}),
			},
		})
		defer r.Close()

		done := make(chan error, 1)
		go func() {
			_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://example.test/", nil), FetchOptions{})
			done <- err
		}()
		<-started

		_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://example.test/", nil), FetchOptions{})
		if !errors.Is(err, ErrBusy) {
			t.Fatalf("got %v, want errors.Is(ErrBusy)", err)
		}
	})

	t.Run("ErrRequestBodyTooLarge", func(t *testing.T) {
		r := New(Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response('ok'); } };`)),
			},
			MaxRequestBodyBytes: 4,
		})
		defer r.Close()
		req := httptest.NewRequest(http.MethodPost, "http://example.test/", strings.NewReader("12345"))
		_, err := r.Fetch(req, FetchOptions{})
		if !errors.Is(err, ErrRequestBodyTooLarge) {
			t.Fatalf("got %v, want errors.Is(ErrRequestBodyTooLarge)", err)
		}
	})

	t.Run("ErrResponseBodyTooLarge", func(t *testing.T) {
		r := New(Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response('1234567890'); } };`)),
			},
			MaxResponseBodyBytes: 4,
		})
		defer r.Close()
		_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://example.test/", nil), FetchOptions{})
		if !errors.Is(err, ErrResponseBodyTooLarge) {
			t.Fatalf("got %v, want errors.Is(ErrResponseBodyTooLarge)", err)
		}
	})

	t.Run("DeadlineExceeded", func(t *testing.T) {
		r := New(Config{
			Runtime: runtime.Config{
				Bundle:        runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = { fetch() { while(true) {} } };`)),
				RenderTimeout: 30 * time.Millisecond,
			},
		})
		defer r.Close()
		_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://example.test/", nil), FetchOptions{})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v, want errors.Is(context.DeadlineExceeded)", err)
		}
	})
}

func TestPrivateJSErrorsStayOutOfHTTPResponses(t *testing.T) {
	cfg := Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {
		default(req, ctx) {
			const err = new Error(ctx.secret);
			err.stack = "private-stack";
			if (req.url.includes("reject")) return Promise.reject(err);
			throw err;
		}
	};`)).WithDevReload(),
		},
	}
	options := func(*http.Request) (FetchOptions, error) {
		return FetchOptions{Context: map[string]string{"secret": "private-argument"}}, nil
	}
	r := New(cfg)
	defer r.Close()
	for _, stream := range []bool{false, true} {
		var observed error
		onError := func(_ *http.Request, err error) { observed = err }
		handler := Handler(r, HandlerOptions{Stream: stream, Options: options, OnError: onError})
		site, err := NewSite(SiteConfig{
			PublicFS: fstest.MapFS{"index.html": {Data: []byte("shell")}},
			Renderer: cfg, Stream: stream, Options: options, OnError: onError,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = site.Close() })
		for name, h := range map[string]http.Handler{"handler": handler, "site": site} {
			for _, path := range []string{"/throw", "/reject"} {
				observed = nil
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
				var js *runtime.JSError
				if !errors.As(observed, &js) || js.Message != "private-argument" || js.Stack != "private-stack" {
					t.Fatalf("%s %s stream=%t: OnError got %v", name, path, stream, observed)
				}
				if w.Code != 500 || w.Body.String() != "Internal Server Error\n" || strings.Contains(fmt.Sprint(w.Header()), "private-") {
					t.Fatalf("%s %s stream=%t: %d %q %v", name, path, stream, w.Code, w.Body, w.Header())
				}
			}
		}
	}
}

func TestSourceMappedExceptionsStayOutOfProductionResponsesAndMapsReturn404(t *testing.T) {
	// Line 1 maps column 0.. to src/App.tsx line 2 (AACA = genCol 0, src 0, origLine +1 -> line 2, origCol 0).
	const (
		bundleSrc = "var __PB_SSR__ = { fetch() { throw new Error('secret-token-value'); } };\n//# sourceMappingURL=entry-server.cjs.map\n"
		mapJSON   = `{"version":3,"sources":["src/App.tsx"],"names":[],"mappings":"AACA,4DAAA"}`
	)

	files := fstest.MapFS{
		"client/index.html":           {Data: []byte("<html><body>shell</body></html>")},
		"server/entry-server.cjs":     {Data: []byte(bundleSrc)},
		"server/entry-server.cjs.map": {Data: []byte(mapJSON)},
		"server/entry-email.cjs.map":  {Data: []byte(mapJSON)},
		SSRManifestPath: {Data: []byte(`{
			"version": 2,
			"kind": "ssr",
			"clientDir": "client",
			"entry": "server/entry-server.cjs",
			"global": "__PB_SSR__",
			"template": "client/index.html"
		}`)},
	}

	for _, stream := range []bool{false, true} {
		var observed error
		site, err := NewSite(SiteConfig{
			PublicFS: files,
			Stream:   stream,
			OnError:  func(_ *http.Request, err error) { observed = err },
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = site.Close() })

		// Runtime exception maps to src/App.tsx:2 in OnError JSError.Stack,
		// while the production HTTP response stays generic with zero source/stack leak.
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/boom", nil))
		var jsErr *runtime.JSError
		if !errors.As(observed, &jsErr) {
			t.Fatalf("stream=%t: OnError got %v, want *runtime.JSError", stream, observed)
		}
		if !strings.Contains(jsErr.Stack, "src/App.tsx:2") {
			t.Fatalf("stream=%t: expected mapped src/App.tsx:2 in Stack, got %q", stream, jsErr.Stack)
		}
		if w.Code != http.StatusInternalServerError || w.Body.String() != "Internal Server Error\n" {
			t.Fatalf("stream=%t: got %d %q, want generic 500", stream, w.Code, w.Body.String())
		}
		for _, leak := range []string{"src/App.tsx", "secret-token-value", "entry-server.cjs", "sourceMappingURL"} {
			if strings.Contains(w.Body.String(), leak) || strings.Contains(fmt.Sprint(w.Header()), leak) {
				t.Fatalf("stream=%t: production response leaked %q", stream, leak)
			}
		}

		// Private server maps must remain HTTP 404.
		for _, privateMap := range []string{"/server/entry-server.cjs.map", "/server/entry-email.cjs.map", "/server/ssr/entry-server.cjs.map", "/server/ssr/pbssr-manifest.json", "/server/email/pbssr-manifest.json", "/server/ssr/.pbssr-generations/gen-1/entry-server.cjs.map"} {
			mw := httptest.NewRecorder()
			site.ServeHTTP(mw, httptest.NewRequest(http.MethodGet, privateMap, nil))
			if mw.Code != http.StatusNotFound {
				t.Fatalf("stream=%t GET %s = %d, want 404", stream, privateMap, mw.Code)
			}
		}
	}
}
