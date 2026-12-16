package pbssr

import (
	"errors"
	"github.com/nedpals/playground/pbssr/runtime"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

const responseHeaderBundle = `globalThis.__PB_SSR__ = {fetch(req) {
  const path = new URL(req.url).pathname;
  const status = Number(path.slice(1)) || 200;
  let body = "café";
  if (path === "/stream") body = new ReadableStream({start(c) { c.enqueue("café"); c.close(); }});
  const res = new Response(body, {status});
  // Exercise the Go boundary with a Headers-like fixture so JS normalization
  // doesn't reject the invalid fields before the adapter sees them.
  res.headers = [
    ["Content-Type", "text/html"], ["Content-Length", "900"],
    ["Content-Security-Policy", "default-src 'none'"], ["x-frame-options", "SAMEORIGIN"],
    ["Cache-Control", "no-store"], ["Vary", "accept-language, Accept-Encoding"],
    ["Vary", path === "/wildcard" ? "*" : "ACCEPT-ENCODING"],
    ["Set-Cookie", "host=1; Path=/"], ["Set-Cookie", "theme=light; Path=/"],
    ["Set-Cookie", "theme=light; Path=/preview"], ["Set-Cookie", "theme=light; Path=/"],
    ["Connection", "X-Render-Hop"], ["TE", "trailers"], ["Trailer", "X-After"],
    ["Transfer-Encoding", "chunked"], ["Keep-Alive", "timeout=1"],
    ["Upgrade", "example"], ["Proxy-Connection", "close"], ["Proxy-Authenticate", "Basic"],
    ["X-Render-Hop", "render"], ["X-Host-Hop", "render"], ["X-Host-Late", "render"], ["X-After", "render"],
    ["Bad Name", "sample"], ["X-Bad", "first\nsecond"], ["X-Control", "one\u0001two"],
    ["X-Page", "render"],
  ];
  return res;
}};`

func TestHTTPResponseHeaderOwnership(t *testing.T) {
	renderer := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(responseHeaderBundle)).WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = renderer.Close() })
	for _, stream := range []bool{false, true} {
		name := "buffered"
		if stream {
			name = "streaming"
		}
		t.Run(name, func(t *testing.T) {
			handler := Handler(renderer, HandlerOptions{Stream: stream, Options: func(*http.Request) (FetchOptions, error) {
				return FetchOptions{Policy: RenderPolicy{Visibility: Public}}, nil
			}})
			for _, tc := range []struct {
				method, path, body, length string
				status                     int
			}{
				{"GET", "/", "café", "5", 200},
				{"HEAD", "/", "", "5", 200},
				{"HEAD", "/stream", "", "", 200},
				{"GET", "/204", "", "", 204},
				{"GET", "/205", "", "0", 205},
				{"GET", "/304", "", "", 304},
				{"HEAD", "/204", "", "", 204},
			} {
				t.Run(tc.method+tc.path, func(t *testing.T) {
					w := httptest.NewRecorder()
					w.Header()["content-security-policy"] = []string{"default-src 'self'"}
					w.Header().Set("X-Frame-Options", "DENY")
					w.Header().Set("Cache-Control", "public, max-age=60")
					w.Header().Set("Content-Length", "700")
					w.Header().Set("Connection", "X-Host-Hop")
					w.Header().Set("X-Host-Hop", "host")
					w.Header().Set("X-Page", "host")
					handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
					res := w.Result()
					defer res.Body.Close()
					h := res.Header
					if res.StatusCode != tc.status || w.Body.String() != tc.body || h.Get("Content-Length") != tc.length {
						t.Errorf("status=%d body=%q length=%q", res.StatusCode, w.Body.String(), h.Get("Content-Length"))
					}
					for key, want := range map[string]string{
						"content-security-policy": "default-src 'self'", "X-Frame-Options": "DENY",
						"X-Host-Hop": "host", "Connection": "X-Host-Hop", "X-Page": "render", "Cache-Control": "no-store",
					} {
						if got := strings.Join(h[key], ", "); got != want {
							t.Errorf("%s = %q, want %q", key, got, want)
						}
					}
					// A host cookie/Vary would force private rendering before this
					// request reaches JS. Here only the rendered response sets them.
					if want := []string{"host=1; Path=/", "theme=light; Path=/", "theme=light; Path=/preview"}; !reflect.DeepEqual(h.Values("Set-Cookie"), want) {
						t.Errorf("Set-Cookie = %v, want %v", h.Values("Set-Cookie"), want)
					}
					if want := []string{"Accept-Language, Accept-Encoding"}; !reflect.DeepEqual(h.Values("Vary"), want) {
						t.Errorf("Vary = %v, want %v", h.Values("Vary"), want)
					}
					for _, key := range []string{"TE", "Trailer", "Transfer-Encoding", "Keep-Alive", "Upgrade", "Proxy-Connection", "Proxy-Authenticate", "X-Render-Hop", "X-After", "Bad Name", "X-Bad", "X-Control"} {
						if hasHeader(h, key) {
							t.Errorf("unexpected field %s: %v", key, h.Values(key))
						}
					}
					if _, exists := h["Content-Security-Policy"]; exists {
						t.Error("renderer added a second CSP")
					}
				})
			}
		})
	}
}

func TestServeFetchStreamFramingOnWire(t *testing.T) {
	renderer := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(responseHeaderBundle)).WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = renderer.Close() })
	server := httptest.NewServer(Handler(renderer, HandlerOptions{Stream: true}))
	t.Cleanup(server.Close)

	res, err := server.Client().Get(server.URL + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || string(body) != "café" || res.ContentLength != -1 || !reflect.DeepEqual(res.TransferEncoding, []string{"chunked"}) {
		t.Fatalf("body=%q err=%v length=%d transfer=%v", body, err, res.ContentLength, res.TransferEncoding)
	}
}

func TestCopyPageHeadersCachePrecedence(t *testing.T) {
	for _, tc := range []struct{ host, frontend, want string }{
		{"private, no-store", "public, max-age=300", "private, no-store"},
		{"public, max-age=300", "private", "private, no-store"},
		{"public, max-age=300", "no-store", "no-store"},
		{"public, max-age=300", "no-cache", "private, no-store"},
		{"public, max-age=300", "public, max-age=30", "public, max-age=30"},
		{"public, max-age=30", "public, max-age=300, s-maxage=600", "public, max-age=30, s-maxage=30"},
		{"public, s-maxage=30", "public, s-maxage=600", "public, s-maxage=30"},
		{"public, max-age=30", `max-age=300, unknown="foo,bar"`, "private, no-store"},
	} {
		t.Run(tc.host+" versus "+tc.frontend, func(t *testing.T) {
			host := http.Header{"cache-control": {tc.host}}
			CopyPageHeaders(host, http.Header{"Cache-Control": {tc.frontend}})
			if want := (http.Header{"Cache-Control": {tc.want}}); !reflect.DeepEqual(host, want) {
				t.Errorf("headers = %v, want %v", host, want)
			}
		})
	}
}

func TestHTTPResponseHeaderMergeWithHostTrailers(t *testing.T) {
	renderer := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(responseHeaderBundle)).WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = renderer.Close() })
	handler := Handler(renderer, HandlerOptions{})
	for _, path := range []string{"/", "/wildcard"} {
		t.Run(path, func(t *testing.T) {
			w := httptest.NewRecorder()
			w.Header()["vArY"] = []string{"Accept-Language, accept-language", "X-Theme"}
			w.Header().Set("Set-Cookie", "host=1; Path=/")
			w.Header().Add("Set-Cookie", "visit=1; Expires=Wed, 09 Jun 2032 10:18:14 GMT")
			w.Header().Set("Transfer-Encoding", "chunked")
			w.Header().Set("Trailer", "X-Host-Late")
			w.Header().Set("X-Host-Late", "host")
			w.Header().Set("Content-Length", "700")
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			res := w.Result()
			defer res.Body.Close()
			h := res.Header
			wantVary := []string{"Accept-Language", "X-Theme", "Accept-Encoding"}
			if path == "/wildcard" {
				wantVary = []string{"*"}
			}
			if !reflect.DeepEqual(h.Values("Vary"), wantVary) {
				t.Errorf("Vary = %v, want %v", h.Values("Vary"), wantVary)
			}
			wantCookies := []string{"host=1; Path=/", "visit=1; Expires=Wed, 09 Jun 2032 10:18:14 GMT", "theme=light; Path=/", "theme=light; Path=/preview"}
			if !reflect.DeepEqual(h.Values("Set-Cookie"), wantCookies) {
				t.Errorf("Set-Cookie = %v, want %v", h.Values("Set-Cookie"), wantCookies)
			}
			if h.Get("Transfer-Encoding") != "chunked" || h.Get("Trailer") != "X-Host-Late" || h.Get("X-Host-Late") != "host" || h.Get("Content-Length") != "" {
				t.Errorf("framing headers = %v", h)
			}
		})
	}
}

type pageWriteFailure struct {
	*httptest.ResponseRecorder
	statusWrites int
	bodyWrites   int
	failFlush    bool
}

func (w *pageWriteFailure) WriteHeader(status int) {
	w.statusWrites++
	w.ResponseRecorder.WriteHeader(status)
}

func (w *pageWriteFailure) Write(p []byte) (int, error) {
	w.bodyWrites++
	if w.failFlush {
		return w.ResponseRecorder.Write(p)
	}
	return 0, io.ErrClosedPipe
}

func (w *pageWriteFailure) FlushError() error { return io.ErrClosedPipe }

func TestHTTPResponseFailureAfterCommit(t *testing.T) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(responseHeaderBundle)).WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = r.Close() })
	for _, stream := range []bool{false, true} {
		name, path := "buffered-write", "/"
		if stream {
			name, path = "stream-flush", "/stream"
		}
		t.Run(name, func(t *testing.T) {
			var observed error
			h := Handler(r, HandlerOptions{
				Stream: stream, OnError: func(_ *http.Request, err error) { observed = err },
				Fallback: func(http.ResponseWriter, *http.Request, error) { t.Error("wrote fallback after commitment") },
			})
			w := &pageWriteFailure{ResponseRecorder: httptest.NewRecorder(), failFlush: stream}
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			if w.statusWrites != 1 || w.bodyWrites != 1 || !errors.Is(observed, io.ErrClosedPipe) {
				t.Errorf("status writes=%d, body writes=%d, observed error=%v", w.statusWrites, w.bodyWrites, observed)
			}
		})
	}
}

func TestSiteShellFailureAfterCommit(t *testing.T) {
	var observed []error
	site, err := NewSite(SiteConfig{
		FallbackToShell: true,
		PublicFS: fstest.MapFS{
			"index.html": {Data: []byte("<html>shell</html>")},
		},
		Renderer: Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {fetch() { throw new Error("sample error"); }};`)).WithDevReload(),
			},
		},
		OnError: func(_ *http.Request, err error) { observed = append(observed, err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })
	w := &pageWriteFailure{ResponseRecorder: httptest.NewRecorder()}
	site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/page", nil))
	if w.statusWrites != 1 || w.bodyWrites != 1 || len(observed) != 2 || !errors.Is(observed[1], io.ErrClosedPipe) {
		t.Fatalf("status writes=%d, body writes=%d, observed=%v", w.statusWrites, w.bodyWrites, observed)
	}
}

func TestSiteHandleProtectsCommittedHostResponse(t *testing.T) {
	var observed error
	site, err := NewSite(SiteConfig{
		PublicFS: fstest.MapFS{
			"index.html": {Data: []byte("<html>shell</html>")},
		},
		Renderer: Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(responseHeaderBundle)).WithDevReload(),
			},
		},
		OnError:  func(_ *http.Request, err error) { observed = err },
		Fallback: func(http.ResponseWriter, *http.Request, error) { t.Error("wrote fallback after commitment") },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })
	h := site.Handle(func(w http.ResponseWriter, _ *http.Request, render RenderPage) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "host response")
		if err := render(FetchOptions{}); !errors.Is(err, errResponseCommitted) {
			t.Errorf("render after host write = %v", err)
		}
	})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/page", nil))
	if w.Code != http.StatusAccepted || w.Body.String() != "host response" || !errors.Is(observed, errResponseCommitted) {
		t.Fatalf("status=%d body=%q observed=%v", w.Code, w.Body.String(), observed)
	}
}

func TestHTTPResponseLengthOnCacheHit(t *testing.T) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {fetch() {
	  return new Response("café", {headers: {"Content-Length": "800"}});
	}};`)).WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = r.Close() })
	cache := NewResponseCache(r, CacheConfig{})
	t.Cleanup(func() { _ = cache.Close() })
	handler := Handler(r, HandlerOptions{Cache: cache, Options: func(*http.Request) (FetchOptions, error) {
		return FetchOptions{Policy: RenderPolicy{Visibility: Public}}, nil
	}})
	for range 2 {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/page", nil))
		res := w.Result()
		res.Body.Close()
		if res.StatusCode != http.StatusOK || res.ContentLength != 5 || w.Body.String() != "café" {
			t.Fatalf("status=%d length=%d body=%q", res.StatusCode, res.ContentLength, w.Body.String())
		}
	}
	if got := r.Stats().TotalRenders; got != 1 {
		t.Fatalf("total renders = %d, want one render and a cache hit", got)
	}
}
