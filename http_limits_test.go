package pbssr

import (
	"errors"
	"github.com/nedpals/playground/pbssr/runtime"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/dop251/goja"
)

const ssrLimitBundle = `globalThis.__PB_SSR__ = {async fetch(req) {
  const path = new URL(req.url).pathname;
  if (req.method === "POST") return new Response(await req.text());
  if (path === "/fixed") return new Response("ééé", {status: 503, headers: {"Content-Type": "x"}});
  const stream = new ReadableStream({
    pull(c) {
      const index = markPull();
      if (index === 1) {
        const bytes = new Uint8Array([120, 65, 66, 120]);
        c.enqueue(path === "/exact-view" ? new DataView(bytes.buffer, 1, 2) : bytes.subarray(1, 3));
      }
      else if (index === 2) c.enqueue(path === "/text-overflow" ? "éé" : "é");
      else if (index === 3 && !path.startsWith("/exact")) c.enqueue("🚀");
      else c.close();
    },
    cancel() { markCancel(); }
  }, {highWaterMark: 0});
  const response = new Response(stream, {status: 201});
  if (path === "/exact-headers") {
    response.headers = [["X", "é"], ["X", "12345678"]];
  } else if (path === "/shim-headers") {
    response.headers.append("Set-Cookie", "a");
    response.headers.append("Set-Cookie", "é");
  } else if (path === "/tuple-headers") {
    response.headers = [["X", "é"], ["X", "é"], ["X", "é"]];
  } else if (path === "/object-headers") {
    response.headers = {"X": "éééééééééééééé"};
  }
  return response;
}};`

type countedRequestBody struct {
	left, read, closes int
	lastErr            error
}

func (b *countedRequestBody) Read(p []byte) (int, error) {
	n := min(len(p), b.left)
	for i := range p[:n] {
		p[i] = 'a'
	}
	b.left -= n
	b.read += n
	if b.left == 0 {
		if b.lastErr != nil {
			return n, b.lastErr
		}
		return n, io.EOF
	}
	return n, nil
}

func (b *countedRequestBody) Close() error {
	b.closes++
	return nil
}

func TestSSRHTTPIncomingBodyLimit(t *testing.T) {
	readErr := errors.New("fixture read failed")
	for _, tc := range []struct {
		name               string
		limit, length      int64
		input, wantRead    int
		sourceErr, wantErr error
	}{
		{name: "exact streamed", limit: 4, length: -1, input: 4, wantRead: 4},
		{name: "declared oversized", limit: 4, length: 5, input: 20, wantErr: ErrRequestBodyTooLarge},
		{name: "unknown oversized", limit: 4, length: -1, input: 20, wantRead: 5, wantErr: ErrRequestBodyTooLarge},
		{name: "understated length", limit: 4, length: 2, input: 20, wantRead: 5, wantErr: ErrRequestBodyTooLarge},
		{name: "max int", limit: math.MaxInt64, length: -1, input: 4, wantRead: 4},
		{name: "disabled", limit: -1, length: -1, input: 12, wantRead: 12},
		{name: "read failure", limit: 4, length: -1, input: 2, wantRead: 2, sourceErr: readErr, wantErr: readErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New(Config{
				Runtime: runtime.Config{
					Bundle: runtime.BundleBytes("", []byte(ssrLimitBundle)).WithDevReload(),
				},
				MaxRequestBodyBytes: tc.limit,
			})
			t.Cleanup(func() { _ = r.Close() })
			for _, stream := range []bool{false, true} {
				body := &countedRequestBody{left: tc.input, lastErr: tc.sourceErr}
				req := httptest.NewRequest(http.MethodPost, "/", body)
				req.ContentLength = tc.length
				w := httptest.NewRecorder()
				var err error
				if stream {
					err = r.ServeFetch(w, req, FetchOptions{})
				} else {
					var res *http.Response
					res, err = r.Fetch(req, FetchOptions{})
					if err == nil {
						defer res.Body.Close()
						_, err = io.Copy(w, res.Body)
					}
				}
				if !errors.Is(err, tc.wantErr) || body.read != tc.wantRead {
					t.Fatalf("stream=%v: read %d, got %v, want %d, %v", stream, body.read, err, tc.wantRead, tc.wantErr)
				}
				if err != nil && (body.closes != 1 || w.Body.Len() != 0) {
					t.Fatalf("stream=%v: closes=%d, output=%q", stream, body.closes, w.Body.String())
				}
				if err == nil && (body.closes != 0 || w.Body.String() != strings.Repeat("a", tc.input)) {
					t.Fatalf("stream=%v: closes=%d, output=%q", stream, body.closes, w.Body.String())
				}
			}
		})
	}
}

func TestSSRHTTPResponseLimits(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, tc := range []struct {
			path, method, body string
			status, pulls      int
			canceled           bool
			err                error
		}{
			{"/exact", "GET", "ABé", 201, 3, false, nil},
			{"/exact-view", "GET", "ABé", 201, 3, false, nil},
			{"/exact-headers", "GET", "ABé", 201, 3, false, nil},
			{"/overflow", "GET", "ABé", 201, 3, true, ErrResponseBodyTooLarge},
			{"/text-overflow", "GET", "AB", 201, 2, true, ErrResponseBodyTooLarge},
			{"/fixed", "GET", "", 502, 0, false, ErrResponseBodyTooLarge},
			{"/fixed", "HEAD", "", 503, 0, false, nil},
			{"/overflow", "HEAD", "", 201, 0, false, nil},
			{"/shim-headers", "GET", "", 502, 0, true, ErrResponseHeadersTooLarge},
			{"/tuple-headers", "GET", "", 502, 0, true, ErrResponseHeadersTooLarge},
			{"/object-headers", "HEAD", "", 502, 0, true, ErrResponseHeadersTooLarge},
		} {
			t.Run(tc.method+tc.path+map[bool]string{true: "/stream", false: "/buffer"}[stream], func(t *testing.T) {
				pulls, cancels := 0, 0
				r := New(Config{
					Runtime: runtime.Config{
						Bundle: runtime.BundleBytes("", []byte(ssrLimitBundle)).WithDevReload(),
						OnInitVM: func(vm *goja.Runtime) error {
							if err := vm.Set("markPull", func() int { pulls++; return pulls }); err != nil {
								return err
							}
							return vm.Set("markCancel", func() { cancels++ })
						},
					},
					MaxResponseBodyBytes:   4,
					MaxResponseHeaderBytes: 20,
				})
				t.Cleanup(func() { _ = r.Close() })
				var observed error
				w := httptest.NewRecorder()
				w.Header().Set("X-Host", strings.Repeat("h", 100))
				Handler(r, HandlerOptions{Stream: stream, OnError: func(_ *http.Request, err error) { observed = err }}).
					ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
				wantStatus, wantBody := tc.status, tc.body
				if !stream && errors.Is(tc.err, ErrResponseBodyTooLarge) {
					wantStatus = http.StatusBadGateway
				}
				if wantStatus == http.StatusBadGateway {
					wantBody = "Bad Gateway\n"
				}
				if w.Code != wantStatus || w.Body.String() != wantBody || !errors.Is(observed, tc.err) {
					t.Fatalf("got %d %q (%v), want %d %q (%v)", w.Code, w.Body.String(), observed, wantStatus, wantBody, tc.err)
				}
				if pulls != tc.pulls || (cancels == 1) != tc.canceled || cancels > 1 {
					t.Fatalf("pulls=%d, cancels=%d, want %d, canceled=%v", pulls, cancels, tc.pulls, tc.canceled)
				}
				if tc.method == "HEAD" && tc.path == "/fixed" && w.Header().Get("Content-Length") != "6" {
					t.Fatalf("HEAD framing = %v", w.Header())
				}
				if len(w.Header().Get("X-Host")) != 100 || w.Header().Get("Cache-Control") != privateCacheControl {
					t.Fatalf("host headers = %v", w.Header())
				}
				if tc.path == "/exact-headers" && strings.Join(w.Header().Values("X"), "|") != "é|12345678" {
					t.Fatalf("exact headers = %v", w.Header())
				}
				if tc.err != nil && (len(w.Header().Values("Set-Cookie")) != 0 || w.Header().Get("X") != "") {
					t.Fatalf("partial frontend headers escaped: %v", w.Header())
				}
			})
		}
	}
}

func TestSSRHTTPHeaderLimitBeforeCacheAndSiteFallback(t *testing.T) {
	var keyCalls int
	site, err := NewSite(SiteConfig{
		PublicFS: fstest.MapFS{"index.html": {Data: []byte("shell")}},
		Renderer: Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {fetch() { return new Response("render", {headers: {"Content-Type": "text/html"}}); }};`)).WithDevReload(),
			},
			MaxRequestHeaderBytes: 20,
		},
		Cache: &CacheConfig{KeyFunc: func(*http.Request, FetchOptions) (string, bool) {
			keyCalls++
			return "fixture", true
		}},
		FallbackToShell: true,
		AllowMethods:    []string{"GET", "POST"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })
	w := httptest.NewRecorder()
	if err := site.ServePage(w, httptest.NewRequest("GET", "/", nil), FetchOptions{Policy: RenderPolicy{Visibility: Public}}); err != nil {
		t.Fatal(err)
	}
	if w.Body.String() != "render" || keyCalls != 1 {
		t.Fatalf("cache prime: body=%q, key calls=%d", w.Body.String(), keyCalls)
	}

	for _, tc := range []struct {
		name    string
		method  string
		headers http.Header
		opts    FetchOptions
	}{
		{name: "public cache hit", method: "GET", headers: http.Header{"X": {"12345678", "123"}}, opts: FetchOptions{Policy: RenderPolicy{Visibility: Public}}},
		{name: "credentials", method: "GET", headers: http.Header{"Cookie": {"12345678901"}}, opts: FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}},
		{name: "JS-selected", method: "GET", opts: FetchOptions{RequestHeaders: http.Header{"X": {"1234567890123456"}}}},
		{name: "backend-selected", method: "GET", opts: FetchOptions{SubrequestHeaders: http.Header{"X": {"1234567890123456"}}}},
		{name: "site content type", method: "POST", headers: http.Header{"Content-Type": {"a/b"}}, opts: FetchOptions{RequestHeaders: http.Header{"X": {""}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &countedRequestBody{left: 4}
			req := httptest.NewRequest(tc.method, "/", body)
			req.Header = tc.headers
			w := httptest.NewRecorder()
			err := site.ServePage(w, req, tc.opts)
			if !errors.Is(err, ErrRequestHeadersTooLarge) || w.Code != http.StatusRequestHeaderFieldsTooLarge ||
				w.Header().Get("Cache-Control") != privateCacheControl || body.read != 0 || body.closes != 1 || keyCalls != 1 {
				t.Fatalf("got status %d, headers %v, err %v, read=%d, closed=%d, key calls=%d",
					w.Code, w.Header(), err, body.read, body.closes, keyCalls)
			}
		})
	}
}

func TestSSRHTTPStreamFailureCancelsWithoutFallback(t *testing.T) {
	for _, failFlush := range []bool{false, true} {
		pulls, cancels := 0, 0
		r := New(Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(ssrLimitBundle)).WithDevReload(),
				OnInitVM: func(vm *goja.Runtime) error {
					if err := vm.Set("markPull", func() int { pulls++; return pulls }); err != nil {
						return err
					}
					return vm.Set("markCancel", func() { cancels++ })
				},
			},
		})
		t.Cleanup(func() { _ = r.Close() })
		w := &pageWriteFailure{ResponseRecorder: httptest.NewRecorder(), failFlush: failFlush}
		var observed error
		Handler(r, HandlerOptions{
			Stream:   true,
			OnError:  func(_ *http.Request, err error) { observed = err },
			Fallback: func(http.ResponseWriter, *http.Request, error) { t.Error("fallback after stream commitment") },
		}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/exact", nil))
		if !errors.Is(observed, io.ErrClosedPipe) || w.Code != 201 || cancels != 1 || pulls != 1 {
			t.Fatalf("failFlush=%v: status=%d, pulls=%d, cancels=%d, error=%v", failFlush, w.Code, pulls, cancels, observed)
		}
	}
}
