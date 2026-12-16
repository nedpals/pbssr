package pbssr

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr/runtime"
)

const httpContractBundle = `globalThis.__PB_SSR__ = { async fetch(req) {
  const path = new URL(req.url).pathname.split("/").pop();
  if (path === "invalid-status") {
    const r = new Response("x");
    Object.defineProperty(r, "status", { value: 199 });
    return r;
  }
  if (path === "invalid-body") {
    const r = new Response("consumed");
    await r.text();
    return r;
  }
  if (path === "stream-abort") {
    return new Response(new ReadableStream({
      start(c) { c.enqueue("first"); },
      pull(c) { c.error(new Error("fixture stream failure")); }
    }), { status: 201, headers: [["Content-Type", "text/plain"]] });
  }
  let status = 200;
  let body = "café";
  let ct = "text/html; charset=utf-8";
  if (path === "404") status = 404;
  if (path === "500") status = 500;
  if (path === "204") { status = 204; body = null; }
  if (path === "304") { status = 304; body = null; }
  if (path === "redirect") { status = 303; body = null; ct = "text/plain"; }
  if (path === "json") { body = '{"ok":true}'; ct = "application/json"; }
  const r = new Response(body, { status });
  const headers = [
    ["Content-Type", ct],
    ["X-Repeat", "a"], ["X-Repeat", "b"],
    ["Set-Cookie", "a=1; Path=/"], ["Set-Cookie", "b=2; Path=/"]
  ];
  if (path === "redirect") headers.push(["Location", "/next"]);
  r.headers = headers;
  return r;
}};`

func newHTTPContractRenderer(t *testing.T) *Renderer {
	t.Helper()
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(httpContractBundle)).WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func newHTTPContractSite(t *testing.T, renderer *Renderer, opts SiteConfig) *Site {
	t.Helper()
	opts.PublicFS = fstest.MapFS{"index.html": {Data: []byte("<html><!--ssr--></html>")}}
	if opts.Renderer.Runtime.Bundle.IsZero() {
		opts.Renderer.Runtime.Bundle = runtime.BundleBytes("", []byte(httpContractBundle)).WithDevReload()
	}
	site, err := NewSite(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })
	return site
}

func TestHTTPContractResponseFixturesAcrossAdapters(t *testing.T) {
	renderer := newHTTPContractRenderer(t)
	site := newHTTPContractSite(t, renderer, SiteConfig{})
	handler := Handler(renderer, HandlerOptions{})

	type fixture struct {
		name, method, path, body string
		status                   int
		contentType              string
		location                 string
		noBody                   bool
	}
	fixtures := []fixture{
		{name: "repeated headers and cookies", method: "GET", path: "/headers", status: 200, body: "café", contentType: "text/html; charset=utf-8"},
		{name: "HEAD", method: "HEAD", path: "/headers", status: 200, body: "", contentType: "text/html; charset=utf-8", noBody: true},
		{name: "204", method: "GET", path: "/204", status: 204, body: "", noBody: true},
		{name: "304", method: "GET", path: "/304", status: 304, body: "", noBody: true},
		{name: "valid 404", method: "GET", path: "/404", status: 404, body: "café", contentType: "text/html; charset=utf-8"},
		{name: "valid 500", method: "GET", path: "/500", status: 500, body: "café", contentType: "text/html; charset=utf-8"},
		{name: "2xx JSON passthrough", method: "GET", path: "/json", status: 200, body: `{"ok":true}`, contentType: "application/json"},
		{name: "redirect", method: "GET", path: "/redirect", status: 303, body: "", location: "/next", noBody: true},
	}
	checkHeaders := func(t *testing.T, h http.Header, tc fixture) {
		t.Helper()
		if got := h.Values("X-Repeat"); !reflect.DeepEqual(got, []string{"a", "b"}) {
			t.Fatalf("X-Repeat = %v, want [a b]", got)
		}
		if got := h.Values("Set-Cookie"); !reflect.DeepEqual(got, []string{"a=1; Path=/", "b=2; Path=/"}) {
			t.Fatalf("Set-Cookie = %v, want two preserved cookies", got)
		}
		if tc.contentType != "" && !strings.HasPrefix(h.Get("Content-Type"), tc.contentType) {
			t.Fatalf("Content-Type = %q, want prefix %q", h.Get("Content-Type"), tc.contentType)
		}
		if got := h.Get("Location"); got != tc.location {
			t.Fatalf("Location = %q, want %q", got, tc.location)
		}
	}
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("Renderer", func(t *testing.T) {
				res, err := renderer.Fetch(httptest.NewRequest(tc.method, tc.path, nil), FetchOptions{})
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				body, err := io.ReadAll(res.Body)
				if err != nil {
					t.Fatal(err)
				}
				if res.StatusCode != tc.status || string(body) != tc.body {
					t.Fatalf("renderer = %d %q, want %d %q", res.StatusCode, body, tc.status, tc.body)
				}
				checkHeaders(t, res.Header, tc)
			})
			t.Run("Handler", func(t *testing.T) {
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
				if w.Code != tc.status || w.Body.String() != tc.body {
					t.Fatalf("handler = %d %q, want %d %q", w.Code, w.Body.String(), tc.status, tc.body)
				}
				checkHeaders(t, w.Header(), tc)
				if w.Header().Get("Cache-Control") != privateCacheControl {
					t.Fatalf("handler Cache-Control = %q", w.Header().Get("Cache-Control"))
				}
			})
			t.Run("Site", func(t *testing.T) {
				w := httptest.NewRecorder()
				site.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
				if w.Code != tc.status || w.Body.String() != tc.body {
					t.Fatalf("site = %d %q, want %d %q", w.Code, w.Body.String(), tc.status, tc.body)
				}
				checkHeaders(t, w.Header(), tc)
				if w.Header().Get("Cache-Control") != privateCacheControl {
					t.Fatalf("site Cache-Control = %q", w.Header().Get("Cache-Control"))
				}
			})
		})
	}
}

func TestHTTPContractInvalidResponseAndFallback(t *testing.T) {
	for _, path := range []string{"/invalid-status", "/invalid-body"} {
		t.Run(path, func(t *testing.T) {
			renderer := newHTTPContractRenderer(t)
			if res, err := renderer.Fetch(httptest.NewRequest(http.MethodGet, path, nil), FetchOptions{}); err == nil {
				if res != nil {
					_ = res.Body.Close()
				}
				t.Fatalf("Renderer.Fetch(%s) succeeded, want invalid response error", path)
			}

			for _, adapter := range []string{"Handler", "Site"} {
				t.Run(adapter, func(t *testing.T) {
					var observed []error
					fallbackCalls := 0
					var h http.Handler
					if adapter == "Handler" {
						h = Handler(renderer, HandlerOptions{
							OnError: func(_ *http.Request, err error) { observed = append(observed, err) },
							Fallback: func(w http.ResponseWriter, _ *http.Request, _ error) {
								fallbackCalls++
								w.WriteHeader(http.StatusBadGateway)
								_, _ = w.Write([]byte("fallback"))
							},
						})
					} else {
						site := newHTTPContractSite(t, renderer, SiteConfig{
							OnError: func(_ *http.Request, err error) { observed = append(observed, err) },
							Fallback: func(w http.ResponseWriter, _ *http.Request, _ error) {
								fallbackCalls++
								w.WriteHeader(http.StatusBadGateway)
								_, _ = w.Write([]byte("fallback"))
							},
						})
						h = site
					}
					// Without fallback behavior configured above, the callback is allowed for render errors.
					w := httptest.NewRecorder()
					h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
					if w.Code != http.StatusBadGateway || w.Body.String() != "fallback" || fallbackCalls != 1 || len(observed) != 1 {
						t.Fatalf("fallback run = %d %q calls=%d observed=%v", w.Code, w.Body.String(), fallbackCalls, observed)
					}
					// Redacted default mapping without fallback.
					var hPlain http.Handler
					if adapter == "Handler" {
						hPlain = Handler(renderer, HandlerOptions{OnError: func(_ *http.Request, err error) { observed = append(observed, err) }})
					} else {
						site := newHTTPContractSite(t, renderer, SiteConfig{OnError: func(_ *http.Request, err error) { observed = append(observed, err) }})
						hPlain = site
					}
					w = httptest.NewRecorder()
					hPlain.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
					if w.Code != http.StatusInternalServerError || w.Body.String() != "Internal Server Error\n" || strings.Contains(w.Body.String(), "fixture") {
						t.Fatalf("default error = %d %q", w.Code, w.Body.String())
					}
				})
			}
		})
	}
}

type httpStatusRecorder struct {
	header       http.Header
	statuses     []int
	body         strings.Builder
	flushCounter int
}

func (w *httpStatusRecorder) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}
func (w *httpStatusRecorder) WriteHeader(code int) {
	w.statuses = append(w.statuses, code)
}
func (w *httpStatusRecorder) Write(p []byte) (int, error) {
	if len(w.statuses) == 0 {
		w.statuses = append(w.statuses, http.StatusOK)
	}
	return w.body.Write(p)
}
func (w *httpStatusRecorder) FlushError() error {
	w.flushCounter++
	return nil
}
func (w *httpStatusRecorder) Unwrap() http.ResponseWriter { return nil }

func TestHTTPContractErrorMappingAndFallbackEligibility(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		status     int
		retryAfter string
		private    bool
		noWrite    bool
		redacted   bool
	}{
		{name: "invalid proxy origin", err: ErrInvalidProxyOrigin, status: 400, private: true},
		{name: "request headers too large", err: ErrRequestHeadersTooLarge, status: 431, private: true},
		{name: "request body too large", err: ErrRequestBodyTooLarge, status: 413},
		{name: "busy", err: ErrBusy, status: 503, retryAfter: "1"},
		{name: "closed", err: ErrClosed, status: 503},
		{name: "bundle missing", err: ErrBundleNotFound, status: 503},
		{name: "fs not exist", err: fs.ErrNotExist, status: 503},
		{name: "deadline", err: context.DeadlineExceeded, status: 504},
		{name: "response body too large", err: ErrResponseBodyTooLarge, status: 502},
		{name: "response headers too large", err: ErrResponseHeadersTooLarge, status: 502},
		{name: "generic", err: errors.New("SENTINEL_PRIVATE_STACK"), status: 500, redacted: true},
	}
	renderer := New(Config{})
	t.Cleanup(func() { _ = renderer.Close() })
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, adapter := range []string{"Handler", "Site"} {
				var observed error
				fallbackCalls := 0
				var h http.Handler
				if adapter == "Handler" {
					h = Handler(renderer, HandlerOptions{
						Options: func(*http.Request) (FetchOptions, error) { return FetchOptions{}, tc.err },
						OnError: func(_ *http.Request, err error) { observed = err },
						Fallback: func(w http.ResponseWriter, _ *http.Request, _ error) {
							fallbackCalls++
							w.WriteHeader(http.StatusBadGateway)
						},
					})
				} else {
					site := newHTTPContractSite(t, renderer, SiteConfig{
						Options: func(*http.Request) (FetchOptions, error) { return FetchOptions{}, tc.err },
						OnError: func(_ *http.Request, err error) { observed = err },
						Fallback: func(w http.ResponseWriter, _ *http.Request, _ error) {
							fallbackCalls++
							w.WriteHeader(http.StatusBadGateway)
						},
					})
					h = site
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
				if w.Code != tc.status || !errors.Is(observed, tc.err) || w.Header().Get("Retry-After") != tc.retryAfter {
					t.Fatalf("%s %s: status=%d retry=%q err=%v", adapter, tc.name, w.Code, w.Header().Get("Retry-After"), observed)
				}
				if tc.private && w.Header().Get("Cache-Control") != privateCacheControl {
					t.Fatalf("%s %s Cache-Control = %q", adapter, tc.name, w.Header().Get("Cache-Control"))
				}
				if tc.redacted && strings.Contains(w.Body.String(), "SENTINEL") {
					t.Fatalf("%s leaked error body: %q", adapter, w.Body.String())
				}
				if fallbackCalls != 0 {
					t.Fatalf("%s %s invoked fallback for Options error", adapter, tc.name)
				}
			}
		})
	}

	// Client cancellation never writes a misleading error or invokes fallback.
	for _, adapter := range []string{"Handler", "Site"} {
		t.Run("canceled/"+adapter, func(t *testing.T) {
			var observed error
			fallbackCalls := 0
			var events []DecisionEvent
			observer := func(_ context.Context, ev DecisionEvent) { events = append(events, ev) }
			var h http.Handler
			if adapter == "Handler" {
				h = Handler(renderer, HandlerOptions{
					Observer: observer,
					Options: func(*http.Request) (FetchOptions, error) {
						return FetchOptions{}, context.Canceled
					},
					OnError: func(_ *http.Request, err error) { observed = err },
					Fallback: func(http.ResponseWriter, *http.Request, error) {
						fallbackCalls++
					},
				})
			} else {
				site := newHTTPContractSite(t, renderer, SiteConfig{
					Observer: observer,
					Options: func(*http.Request) (FetchOptions, error) {
						return FetchOptions{}, context.Canceled
					},
					OnError: func(_ *http.Request, err error) { observed = err },
					Fallback: func(http.ResponseWriter, *http.Request, error) {
						fallbackCalls++
					},
				})
				h = site
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			w := &httpStatusRecorder{}
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx))
			if !errors.Is(observed, context.Canceled) || fallbackCalls != 0 || len(w.statuses) != 0 || w.body.Len() != 0 {
				t.Fatalf("%s canceled: observed=%v fallback=%d statuses=%v body=%q", adapter, observed, fallbackCalls, w.statuses, w.body.String())
			}
			found := false
			for _, ev := range events {
				if ev.Event == EventFallbackDecision && ev.Outcome == "skipped" && ev.Reason == "request_canceled" {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s missing skipped/request_canceled: %+v", adapter, events)
			}
		})
	}

	// Disallowed Site methods and private artifact paths never invoke fallback.
	t.Run("Site denied method and private path", func(t *testing.T) {
		fallbackCalls := 0
		site := newHTTPContractSite(t, renderer, SiteConfig{
			FallbackToShell: true,
			Fallback: func(http.ResponseWriter, *http.Request, error) {
				fallbackCalls++
			},
		})
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", nil))
		if w.Code != http.StatusMethodNotAllowed || fallbackCalls != 0 {
			t.Fatalf("POST status=%d fallback=%d", w.Code, fallbackCalls)
		}
		w = httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/server/entry-server.cjs", nil))
		if w.Code != http.StatusNotFound || fallbackCalls != 0 {
			t.Fatalf("private path status=%d fallback=%d", w.Code, fallbackCalls)
		}
	})
}

func TestHTTPContractStreamingAbortCommitBoundary(t *testing.T) {
	for _, adapter := range []string{"Handler", "Site"} {
		t.Run(adapter, func(t *testing.T) {
			var observed error
			fallbackCalls := 0
			var events []DecisionEvent
			observer := func(_ context.Context, ev DecisionEvent) { events = append(events, ev) }
			var h http.Handler
			if adapter == "Handler" {
				r := newHTTPContractRenderer(t)
				h = Handler(r, HandlerOptions{
					Stream:   true,
					Observer: observer,
					OnError:  func(_ *http.Request, err error) { observed = err },
					Fallback: func(http.ResponseWriter, *http.Request, error) { fallbackCalls++ },
				})
			} else {
				r := newHTTPContractRenderer(t)
				site := newHTTPContractSite(t, r, SiteConfig{
					Stream:   true,
					Observer: observer,
					OnError:  func(_ *http.Request, err error) { observed = err },
					Fallback: func(http.ResponseWriter, *http.Request, error) { fallbackCalls++ },
				})
				h = site
			}
			w := &httpStatusRecorder{}
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/stream-abort", nil))
			if observed == nil || !strings.Contains(observed.Error(), "fixture stream failure") ||
				fallbackCalls != 0 || w.body.String() != "first" || len(w.statuses) != 1 || w.statuses[0] != http.StatusCreated {
				t.Fatalf("%s stream: statuses=%v body=%q observed=%v fallback=%d", adapter, w.statuses, w.body.String(), observed, fallbackCalls)
			}
			found := false
			for _, ev := range events {
				if ev.Event == EventFallbackDecision && ev.Outcome == "skipped" && ev.Reason == "headers_committed" {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s missing skipped/headers_committed: %+v", adapter, events)
			}
		})
	}
}
