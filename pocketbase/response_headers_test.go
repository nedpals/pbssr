package pocketbase_test

import (
	"errors"
	"github.com/nedpals/playground/pbssr/runtime"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

const headerBundle = `globalThis.__PB_SSR__ = {fetch(req) {
  const path = new URL(req.url).pathname.split("/").pop();
  if (path === "fail") throw new Error("fixture error");
  let body = "café";
  if (path === "stream") {
    body = new ReadableStream({
      start(c) { c.enqueue("first"); },
      pull(c) { c.error(new Error("fixture stream error")); }
    });
  }
  const res = new Response(body, {status: Number(path) || 200});
  res.headers = [
    ["Content-Type", path === "205" ? "text/plain" : "text/html"], ["Content-Length", "700"],
    ["Content-Security-Policy", "default-src 'none'"], ["Cache-Control", "public, max-age=600"],
    ["Vary", "accept-language, Accept-Encoding"], ["Vary", path === "wildcard" ? "*" : "ACCEPT-ENCODING"],
    ["Set-Cookie", "host=1; Path=/"], ["Set-Cookie", "sample=1; Path=/site"], ["Set-Cookie", "sample=1; Path=/site"],
    ["Connection", "X-Render-Hop"], ["X-Render-Hop", "render"], ["X-Host-Hop", "render"],
    ["Trailer", "X-After"], ["Transfer-Encoding", "chunked"],
    ["X-Bad", "sample\u0001value"], ["Bad Name", "sample"],
  ];
  return res;
}};`

func TestPocketBaseResponseHeaderOwnership(t *testing.T) {
	renderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(headerBundle)).WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = renderer.Close() })

	for _, stream := range []bool{false, true} {
		name := "buffered"
		if stream {
			name = "streaming"
		}
		t.Run(name, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Cleanup)

			var observed []error
			onError := func(_ *core.RequestEvent, err error) { observed = append(observed, err) }
			fallback := func(re *core.RequestEvent, _ error) error { return re.String(http.StatusOK, "shell") }
			opts := pbadapter.HandlerOptions{Stream: stream, OnError: onError, Fallback: fallback}
			direct := pbadapter.Handler(renderer, opts)
			app.OnServe().BindFunc(func(e *core.ServeEvent) error {
				e.Router.Any("/direct/{path}", func(re *core.RequestEvent) error {
					if strings.HasSuffix(re.Request.URL.Path, "/committed") {
						if err := re.String(http.StatusAccepted, "host response"); err != nil {
							return err
						}
						return pbadapter.Handler(renderer, pbadapter.HandlerOptions{
							Stream: stream, OnError: onError, Fallback: fallback,
							Options: func(*core.RequestEvent) (pbssr.FetchOptions, error) {
								return pbssr.FetchOptions{}, errors.New("fixture error")
							},
						})(re)
					}
					setFixtureHostHeaders(re.Response.Header())
					return direct(re)
				})
				return e.Next()
			})
			pbadapter.RegisterSite(app, pbadapter.SiteConfig{
				MountPath: "/site", Handler: opts,
				PublicFS: fstest.MapFS{"index.html": {Data: []byte("<html>shell</html>")}},
				Renderer: pbssr.Config{
					Runtime: runtime.Config{
						Bundle: runtime.BundleBytes("", []byte(headerBundle)).WithDevReload(),
					},
				},
				Page: func(re *core.RequestEvent, site *pbadapter.Site) error {
					if strings.HasSuffix(re.Request.URL.Path, "/committed") {
						if err := re.String(http.StatusAccepted, "host response"); err != nil {
							return err
						}
					}
					setFixtureHostHeaders(re.Response.Header())
					return site.ServePage(re, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}})
				},
			})

			mux := buildTestMux(t, app)
			for _, prefix := range []string{"/direct", "/site"} {
				t.Run(prefix, func(t *testing.T) {
					get := func(method, path string) *httptest.ResponseRecorder {
						w := httptest.NewRecorder()
						mux.ServeHTTP(w, httptest.NewRequest(method, prefix+path, nil))
						return w
					}
					for _, tc := range []struct {
						method, path, body, length string
						status                     int
					}{
						{"GET", "/page", "café", "5", 200},
						{"GET", "/wildcard", "café", "5", 200},
						{"HEAD", "/page", "", "5", 200},
						{"HEAD", "/stream", "", "", 200},
						{"GET", "/204", "", "", 204},
						{"GET", "/205", "", "0", 205},
						{"GET", "/304", "", "", 304},
					} {
						t.Run(tc.method+tc.path, func(t *testing.T) {
							w := get(tc.method, tc.path)
							res := w.Result()
							defer res.Body.Close()
							h := res.Header
							if res.StatusCode != tc.status || w.Body.String() != tc.body || h.Get("Content-Length") != tc.length {
								t.Fatalf("status=%d body=%q length=%q", res.StatusCode, w.Body.String(), h.Get("Content-Length"))
							}
							if h.Get("Content-Security-Policy") != "default-src 'self'" || h.Get("Cache-Control") != "private, no-store" ||
								h.Get("Connection") != "X-Host-Hop" || h.Get("X-Host-Hop") != "host" {
								t.Errorf("host headers changed: %v", h)
							}
							wantVary := []string{"Accept-Language", "Accept-Encoding"}
							if tc.path == "/wildcard" {
								wantVary = []string{"*"}
							}
							if !reflect.DeepEqual(h.Values("Vary"), wantVary) {
								t.Errorf("Vary = %v, want %v", h.Values("Vary"), wantVary)
							}
							wantCookies := []string{"host=1; Path=/", "sample=1; Path=/site"}
							if !reflect.DeepEqual(h.Values("Set-Cookie"), wantCookies) {
								t.Errorf("Set-Cookie = %v, want %v", h.Values("Set-Cookie"), wantCookies)
							}
							for _, key := range []string{"X-Render-Hop", "Trailer", "Transfer-Encoding", "X-Bad", "Bad Name"} {
								if _, ok := h[http.CanonicalHeaderKey(key)]; ok {
									t.Errorf("unexpected header %s in %v", key, h)
								}
							}
						})
					}
					if w := get("GET", "/fail"); w.Code != 200 || w.Body.String() != "shell" {
						t.Fatalf("pre-commit fallback = %d %q", w.Code, w.Body.String())
					}
					if w := get("GET", "/committed"); w.Code != 202 || w.Body.String() != "host response" {
						t.Fatalf("host-committed response = %d %q", w.Code, w.Body.String())
					}
					if stream {
						if w := get("GET", "/stream"); w.Code != 200 || w.Body.String() != "first" || !w.Flushed {
							t.Fatalf("committed stream = %d %q, flushed=%t", w.Code, w.Body.String(), w.Flushed)
						}
					}
				})
			}
			wantErrors := 4
			if stream {
				wantErrors = 6
			}
			if len(observed) != wantErrors {
				t.Errorf("OnError calls = %d, want %d", len(observed), wantErrors)
			}
		})
	}
}

func setFixtureHostHeaders(h http.Header) {
	h.Set("Content-Security-Policy", "default-src 'self'")
	h.Set("Connection", "X-Host-Hop")
	h.Set("X-Host-Hop", "host")
	h.Set("Content-Length", "300")
	h.Set("Cache-Control", "no-store")
	h.Set("Vary", "Accept-Language")
	h.Add("Set-Cookie", "host=1; Path=/")
}

func TestPocketBaseSSRHTTPLimits(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	renderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {fetch(req) {
			const path = new URL(req.url).pathname;
			if (path.endsWith("/headers")) return new Response(null, {headers: {"X": "1234567890123456"}});
			const body = new ReadableStream({start(c) { c.enqueue("AB"); c.enqueue("éé"); c.close(); }});
			return new Response(body, {status: 201});
		}};`)).WithDevReload(),
		},
		MaxRequestHeaderBytes:  20,
		MaxResponseHeaderBytes: 20,
		MaxRequestBodyBytes:    4,
		MaxResponseBodyBytes:   4,
	})
	t.Cleanup(func() { _ = renderer.Close() })
	var observed error
	onError := func(_ *core.RequestEvent, err error) { observed = err }
	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		e.Router.Any("/buffer/{path}", pbadapter.Handler(renderer, pbadapter.HandlerOptions{OnError: onError}))
		e.Router.Any("/stream/{path}", pbadapter.Handler(renderer, pbadapter.HandlerOptions{Stream: true, OnError: onError}))
		return e.Next()
	})
	mux := buildTestMux(t, app)
	for _, tc := range []struct {
		path, method, header, input string
		status                      int
		err                         error
	}{
		{"/buffer/body", "GET", "", "", 502, pbssr.ErrResponseBodyTooLarge},
		{"/stream/body", "GET", "", "", 201, pbssr.ErrResponseBodyTooLarge},
		{"/stream/headers", "GET", "", "", 502, pbssr.ErrResponseHeadersTooLarge},
		{"/buffer/body", "GET", "1234567890123456", "", 431, pbssr.ErrRequestHeadersTooLarge},
		{"/stream/headers", "POST", "", "12345", 413, pbssr.ErrRequestBodyTooLarge},
	} {
		observed = nil
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.input))
		if tc.header != "" {
			req.Header.Set("X", tc.header)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != tc.status || !errors.Is(observed, tc.err) || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s %s: got %d %q (%v), headers=%v", tc.method, tc.path, w.Code, w.Body.String(), observed, w.Header())
		}
		if tc.status == 201 && w.Body.String() != "AB" {
			t.Fatalf("stream output = %q", w.Body.String())
		}
	}
}
