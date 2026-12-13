package pbssr

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestActionableDiagnostics(t *testing.T) {
	t.Run("missing global", func(t *testing.T) {
		r := New(Config{
			BundleBytes: []byte(`const x = 1;`),
			GlobalName:  "__MY_SSR__",
			FixedBundle: true,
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
			BundleBytes: []byte(`const x = await Promise.resolve(1);`),
			FixedBundle: true,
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
					BundleBytes: []byte("const _x = " + global + "; globalThis.__PB_SSR__ = { fetch() { return new Response('ok'); } };"),
					FixedBundle: true,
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
			BundleBytes: []byte(`globalThis.__PB_SSR__ = { default: {} };`),
			FixedBundle: true,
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
					BundleBytes: []byte(`globalThis.__PB_SSR__ = { fetch() { return ` + tc.expr + `; } };`),
					FixedBundle: true,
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
		r := New(Config{BundlePath: "/nonexistent/pbssr-bundle-missing.cjs"})
		defer r.Close()
		_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://example.test/", nil), FetchOptions{})
		if !errors.Is(err, ErrBundleNotFound) {
			t.Fatalf("got %v, want errors.Is(ErrBundleNotFound)", err)
		}
	})

	t.Run("ErrClosed", func(t *testing.T) {
		r := New(Config{
			BundleBytes: []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response('ok'); } };`),
			FixedBundle: true,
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
			BundleBytes:   []byte(`globalThis.__PB_SSR__ = { async fetch() { await fetch('/hold'); return new Response('ok'); } };`),
			FixedBundle:   true,
			MaxConcurrent: 1,
			PoolSize:      1,
			AllowFetch:    allowFixtureRoutes("GET /hold"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				close(started)
				<-release
				w.WriteHeader(http.StatusOK)
			}),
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
			BundleBytes:         []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response('ok'); } };`),
			FixedBundle:         true,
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
			BundleBytes:          []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response('1234567890'); } };`),
			FixedBundle:          true,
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
			BundleBytes:   []byte(`globalThis.__PB_SSR__ = { fetch() { while(true) {} } };`),
			FixedBundle:   true,
			RenderTimeout: 30 * time.Millisecond,
		})
		defer r.Close()
		_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://example.test/", nil), FetchOptions{})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v, want errors.Is(context.DeadlineExceeded)", err)
		}
	})
}
