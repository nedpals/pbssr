package pocketbase_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/nedpals/playground/pbssr/runtime"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/router"
)

const pbHTTPContractBundle = `globalThis.__PB_SSR__ = { async fetch(req) {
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

func TestPocketBaseHTTPContractResponseFixtures(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	renderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(pbHTTPContractBundle)).WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = renderer.Close() })

	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		e.Router.GET("/fixture/{path}", pbadapter.Handler(renderer, pbadapter.HandlerOptions{}))
		e.Router.HEAD("/fixture/{path}", pbadapter.Handler(renderer, pbadapter.HandlerOptions{}))
		return e.Next()
	})
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		MountPath: "/site",
		PublicFS:  fstest.MapFS{"index.html": {Data: []byte("<html><!--ssr--></html>")}},
		Renderer: pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(pbHTTPContractBundle)).WithDevReload(),
			},
		},
	})
	mux := buildTestMux(t, app)

	type fixture struct {
		name, method, suffix, body string
		status                     int
		contentType                string
		location                   string
	}
	fixtures := []fixture{
		{name: "repeated headers and cookies", method: "GET", suffix: "/headers", status: 200, body: "café", contentType: "text/html; charset=utf-8"},
		{name: "HEAD", method: "HEAD", suffix: "/headers", status: 200, body: "", contentType: "text/html; charset=utf-8"},
		{name: "204", method: "GET", suffix: "/204", status: 204, body: ""},
		{name: "304", method: "GET", suffix: "/304", status: 304, body: ""},
		{name: "valid 404", method: "GET", suffix: "/404", status: 404, body: "café", contentType: "text/html; charset=utf-8"},
		{name: "valid 500", method: "GET", suffix: "/500", status: 500, body: "café", contentType: "text/html; charset=utf-8"},
		{name: "2xx JSON passthrough", method: "GET", suffix: "/json", status: 200, body: `{"ok":true}`, contentType: "application/json"},
		{name: "redirect", method: "GET", suffix: "/redirect", status: 303, body: "", location: "/next"},
	}
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			for _, prefix := range []string{"/fixture", "/site"} {
				t.Run(prefix, func(t *testing.T) {
					w := httptest.NewRecorder()
					mux.ServeHTTP(w, httptest.NewRequest(tc.method, prefix+tc.suffix, nil))
					if w.Code != tc.status || w.Body.String() != tc.body {
						t.Fatalf("got %d %q, want %d %q", w.Code, w.Body.String(), tc.status, tc.body)
					}
					h := w.Header()
					if got := h.Values("X-Repeat"); !reflect.DeepEqual(got, []string{"a", "b"}) {
						t.Fatalf("X-Repeat = %v", got)
					}
					if got := h.Values("Set-Cookie"); !reflect.DeepEqual(got, []string{"a=1; Path=/", "b=2; Path=/"}) {
						t.Fatalf("Set-Cookie = %v", got)
					}
					if tc.contentType != "" && !strings.HasPrefix(h.Get("Content-Type"), tc.contentType) {
						t.Fatalf("Content-Type = %q, want prefix %q", h.Get("Content-Type"), tc.contentType)
					}
					if got := h.Get("Location"); got != tc.location {
						t.Fatalf("Location = %q, want %q", got, tc.location)
					}
					if h.Get("Cache-Control") != "private, no-store" {
						t.Fatalf("Cache-Control = %q", h.Get("Cache-Control"))
					}
				})
			}
		})
	}

	// Invalid response status/body maps to a sanitized 500 through Handler and Site.
	for _, suffix := range []string{"/invalid-status", "/invalid-body"} {
		for _, prefix := range []string{"/fixture", "/site"} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, prefix+suffix, nil))
			if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "fixture") || strings.Contains(w.Body.String(), "pocketbase") {
				t.Fatalf("%s%s = %d %q", prefix, suffix, w.Code, w.Body.String())
			}
		}
	}
}

func TestPocketBaseHTTPContractErrorMappingAndFallbackBoundaries(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		status     int
		retryAfter string
		private    bool
	}{
		{name: "invalid proxy origin", err: pbssr.ErrInvalidProxyOrigin, status: 400, private: true},
		{name: "request headers too large", err: pbssr.ErrRequestHeadersTooLarge, status: 431, private: true},
		{name: "request body too large", err: pbssr.ErrRequestBodyTooLarge, status: 413},
		{name: "busy", err: pbssr.ErrBusy, status: 503, retryAfter: "1"},
		{name: "closed", err: pbssr.ErrClosed, status: 503},
		{name: "bundle missing", err: pbssr.ErrBundleNotFound, status: 503},
		{name: "fs not exist", err: fs.ErrNotExist, status: 503},
		{name: "deadline", err: context.DeadlineExceeded, status: 504},
		{name: "response body too large", err: pbssr.ErrResponseBodyTooLarge, status: 502},
		{name: "response headers too large", err: pbssr.ErrResponseHeadersTooLarge, status: 502},
		{name: "generic", err: errors.New("SENTINEL_PB_PRIVATE_ERROR"), status: 500},
	}
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	renderer := pbssr.New(pbssr.Config{})
	t.Cleanup(func() { _ = renderer.Close() })

	fallbackCalls := map[string]int{}
	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		for _, tc := range cases {
			tc := tc
			e.Router.GET("/err/"+strings.ReplaceAll(tc.name, " ", "-"), pbadapter.Handler(renderer, pbadapter.HandlerOptions{
				Options: func(*core.RequestEvent) (pbssr.FetchOptions, error) {
					return pbssr.FetchOptions{}, tc.err
				},
				Fallback: func(*core.RequestEvent, error) error {
					fallbackCalls[tc.name]++
					return nil
				},
			}))
		}
		return e.Next()
	})
	mux := buildTestMux(t, app)
	for _, tc := range cases {
		path := "/err/" + strings.ReplaceAll(tc.name, " ", "-")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != tc.status || w.Header().Get("Retry-After") != tc.retryAfter {
			t.Fatalf("%s: status=%d retry=%q want %d %q (body=%q)", tc.name, w.Code, w.Header().Get("Retry-After"), tc.status, tc.retryAfter, w.Body.String())
		}
		if tc.private && w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s Cache-Control = %q", tc.name, w.Header().Get("Cache-Control"))
		}
		if strings.Contains(w.Body.String(), "SENTINEL") {
			t.Fatalf("%s leaked error details: %q", tc.name, w.Body.String())
		}
		if fallbackCalls[tc.name] != 0 {
			t.Fatalf("%s invoked fallback on Options error", tc.name)
		}
	}

	// Canceled client work reports through OnError/observer and writes no 500.
	t.Run("canceled", func(t *testing.T) {
		var observed error
		fallbackCalls := 0
		var events []pbssr.DecisionEvent
		handler := pbadapter.Handler(renderer, pbadapter.HandlerOptions{
			Observer: func(_ context.Context, ev pbssr.DecisionEvent) { events = append(events, ev) },
			Options: func(*core.RequestEvent) (pbssr.FetchOptions, error) {
				return pbssr.FetchOptions{}, context.Canceled
			},
			OnError: func(_ *core.RequestEvent, err error) { observed = err },
			Fallback: func(*core.RequestEvent, error) error {
				fallbackCalls++
				return nil
			},
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := httptest.NewRecorder()
		re := &core.RequestEvent{Event: router.Event{
			Request:  httptest.NewRequest(http.MethodGet, "/cancel", nil).WithContext(ctx),
			Response: rec,
		}}
		if err := handler(re); err != nil {
			t.Fatalf("canceled handler returned %v", err)
		}
		if !errors.Is(observed, context.Canceled) || fallbackCalls != 0 || re.Written() || rec.Body.Len() != 0 {
			t.Fatalf("canceled: observed=%v fallback=%d written=%v body=%q", observed, fallbackCalls, re.Written(), rec.Body.String())
		}
		found := false
		for _, ev := range events {
			if ev.Event == pbssr.EventFallbackDecision && ev.Outcome == "skipped" && ev.Reason == "request_canceled" {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing skipped/request_canceled: %+v", events)
		}
	})

	// PocketBase Site disallowed method and private path never invoke fallback.
	t.Run("site disallowed and private path", func(t *testing.T) {
		app2, err := tests.NewTestApp()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app2.Cleanup)
		fallbackCalls := 0
		pbadapter.RegisterSite(app2, pbadapter.SiteConfig{
			PublicFS:        fstest.MapFS{"index.html": {Data: []byte("<html>shell</html>")}},
			FallbackToShell: true,
			Renderer: pbssr.Config{Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(pbHTTPContractBundle)).WithDevReload(),
			}},
			Handler: pbadapter.HandlerOptions{Fallback: func(*core.RequestEvent, error) error {
				fallbackCalls++
				return nil
			}},
		})
		mux := buildTestMux(t, app2)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", nil))
		if w.Code != http.StatusMethodNotAllowed || fallbackCalls != 0 {
			t.Fatalf("POST status=%d fallback=%d", w.Code, fallbackCalls)
		}
		w = httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/server/entry-server.cjs", nil))
		if w.Code != http.StatusNotFound || fallbackCalls != 0 {
			t.Fatalf("private path status=%d fallback=%d", w.Code, fallbackCalls)
		}
	})

	// Streaming abort keeps the committed status/chunk and never falls back.
	t.Run("stream abort", func(t *testing.T) {
		app3, err := tests.NewTestApp()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app3.Cleanup)
		fallbackCalls := 0
		var observed error
		r := pbssr.New(pbssr.Config{Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(pbHTTPContractBundle)).WithDevReload(),
		}})
		t.Cleanup(func() { _ = r.Close() })
		app3.OnServe().BindFunc(func(e *core.ServeEvent) error {
			e.Router.GET("/stream-abort", pbadapter.Handler(r, pbadapter.HandlerOptions{
				Stream:  true,
				OnError: func(_ *core.RequestEvent, err error) { observed = err },
				Fallback: func(*core.RequestEvent, error) error {
					fallbackCalls++
					return nil
				},
			}))
			return e.Next()
		})
		mux := buildTestMux(t, app3)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/stream-abort", nil))
		if observed == nil || !strings.Contains(observed.Error(), "fixture stream failure") ||
			fallbackCalls != 0 || w.Code != http.StatusCreated || w.Body.String() != "first" {
			t.Fatalf("stream abort: status=%d body=%q err=%v fallback=%d", w.Code, w.Body.String(), observed, fallbackCalls)
		}
	})
}
