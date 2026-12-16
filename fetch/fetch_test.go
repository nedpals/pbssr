package fetch_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func newTestRuntime(t *testing.T, js string, cfg fetch.Config, rtCfg ...runtime.Config) *runtime.Runtime {
	t.Helper()
	rc := runtime.Config{
		Modules: []runtime.Module{fetch.New(cfg)},
		Bundle:  runtime.BundleBytes("", []byte(js)).WithDevReload(),
	}
	if len(rtCfg) > 0 {
		rc = rtCfg[0]
		rc.Bundle = runtime.BundleBytes("", []byte(js))
		rc.Modules = append([]runtime.Module{fetch.New(cfg)}, rc.Modules...)
	}
	rt := runtime.New(rc)
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestSameOriginFetchAndRequestScope(t *testing.T) {
	defaultHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !fetch.IsSubrequest(r) {
			http.Error(w, "not a subrequest", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Add("Set-Cookie", "secret=1; HttpOnly")
		_, _ = w.Write([]byte(`{"from":"default","host":"` + r.Host + `","auth":"` + r.Header.Get("X-Forwarded-User") + `","path":"` + r.URL.Path + `"}`))
	})

	overrideHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"from":"override","isSub":` + func() string {
			if fetch.IsSubrequest(r) {
				return "true"
			}
			return "false"
		}() + `}`))
	})

	rt := newTestRuntime(t, `
		globalThis.__PB_SSR__ = {
			async run() {
				const res = await fetch('/api/hello?x=1');
				const data = await res.json();
				return {
					status: res.status,
					ok: res.ok,
					url: res.url,
					setCookie: res.headers.get('set-cookie'),
					data,
					loc: {
						href: location.href,
						origin: location.origin,
						protocol: location.protocol,
						host: location.host,
						hostname: location.hostname,
						port: location.port,
						pathname: location.pathname,
						search: location.search,
						hash: location.hash,
						str: location.toString(),
					}
				};
			}
		};
	`, fetch.Config{AllowFetch: allowFixtureRoutes("GET /api/hello"), Handler: defaultHandler})

	// 1. Default location (no RequestScope)
	type result struct {
		Status    int               `json:"status"`
		OK        bool              `json:"ok"`
		URL       string            `json:"url"`
		SetCookie *string           `json:"setCookie"`
		Data      map[string]any    `json:"data"`
		Loc       map[string]string `json:"loc"`
	}
	out, err := runtime.Call[result](rt, context.Background(), "run")
	if err != nil {
		t.Fatalf("Call(default) failed: %v", err)
	}
	if out.Status != 200 || !out.OK {
		t.Fatalf("unexpected status: %+v", out)
	}
	if out.SetCookie != nil {
		t.Fatalf("expected Set-Cookie to be stripped from fetch response, got %q", *out.SetCookie)
	}
	if out.Data["from"] != "default" || out.Data["host"] != "127.0.0.1" {
		t.Fatalf("unexpected data: %+v", out.Data)
	}
	if out.Loc["href"] != "http://127.0.0.1/" || out.Loc["origin"] != "http://127.0.0.1" {
		t.Fatalf("unexpected default location: %+v", out.Loc)
	}

	// 2. WithRequest (custom Location + SubrequestHeaders)
	locURL, _ := url.Parse("https://app.example.com:8443/posts/42?draft=1#top")
	ctx := fetch.WithRequest(context.Background(), fetch.RequestScope{
		Location:          locURL,
		SubrequestHeaders: http.Header{"X-Forwarded-User": []string{"alice"}},
	})
	out2, err := runtime.Call[result](rt, ctx, "run")
	if err != nil {
		t.Fatalf("Call(WithRequest) failed: %v", err)
	}
	if out2.URL != "https://app.example.com:8443/api/hello?x=1" {
		t.Fatalf("unexpected resolved url: %q", out2.URL)
	}
	if out2.Data["host"] != "app.example.com:8443" || out2.Data["auth"] != "alice" || out2.Data["path"] != "/api/hello" {
		t.Fatalf("unexpected data with scope: %+v", out2.Data)
	}
	if out2.Loc["origin"] != "https://app.example.com:8443" ||
		out2.Loc["protocol"] != "https:" ||
		out2.Loc["hostname"] != "app.example.com" ||
		out2.Loc["port"] != "8443" ||
		out2.Loc["pathname"] != "/posts/42" ||
		out2.Loc["search"] != "?draft=1" ||
		out2.Loc["hash"] != "#top" {
		t.Fatalf("unexpected location accessors: %+v", out2.Loc)
	}

	// 3. Per-run Handler override
	ctxOverride := fetch.WithRequest(context.Background(), fetch.RequestScope{
		Handler: overrideHandler,
	})
	out3, err := runtime.Call[result](rt, ctxOverride, "run")
	if err != nil {
		t.Fatalf("Call(override) failed: %v", err)
	}
	if out3.Data["from"] != "override" || out3.Data["isSub"] != true {
		t.Fatalf("expected override handler, got %+v", out3.Data)
	}

	// 4. IsSubrequest on nil and plain request
	if fetch.IsSubrequest(nil) {
		t.Fatal("IsSubrequest(nil) should be false")
	}
	plainReq := httptest.NewRequest(http.MethodGet, "/", nil)
	if fetch.IsSubrequest(plainReq) {
		t.Fatal("IsSubrequest(plainReq) should be false")
	}
}

func TestAllowFetchAndCredentialsAndLimits(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok:" + r.Header.Get("Cookie") + ":" + r.Header.Get("Authorization")))
	})

	js := `
		globalThis.__PB_SSR__ = {
			async fetchURL(u, init) {
				const res = await fetch(u, init);
				return await res.text();
			},
			async fetchMany(n) {
				const out = [];
				for (let i = 0; i < n; i++) {
					const res = await fetch('/ok');
					out.push(await res.text());
				}
				return out.length;
			}
		};
	`

	t.Run("AllowFetch blocks disallowed path", func(t *testing.T) {
		rt := newTestRuntime(t, js, fetch.Config{
			Handler: handler,
			AllowFetch: func(r *http.Request) bool {
				return r.URL.Path != "/secret"
			},
		})
		if _, err := runtime.Call[string](rt, context.Background(), "fetchURL", "/secret"); err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Fatalf("expected AllowFetch error, got %v", err)
		}
		got, err := runtime.Call[string](rt, context.Background(), "fetchURL", "/public")
		if err != nil || !strings.HasPrefix(got, "ok:") {
			t.Fatalf("expected allowed path to succeed, got %q, %v", got, err)
		}
	})

	t.Run("AllowJSCredentials false vs true", func(t *testing.T) {
		rtBlocked := newTestRuntime(t, js, fetch.Config{Handler: handler, AllowFetch: allowFixtureRoutes("GET /ok")})
		if _, err := runtime.Call[string](rtBlocked, context.Background(), "fetchURL", "/ok", map[string]any{
			"headers": map[string]string{"Cookie": "a=1"},
		}); err == nil || !strings.Contains(err.Error(), "credentials") {
			t.Fatalf("expected JS Cookie to be rejected, got %v", err)
		}
		if _, err := runtime.Call[string](rtBlocked, context.Background(), "fetchURL", "/ok", map[string]any{
			"headers": map[string]string{"Authorization": "Bearer tok"},
		}); err == nil || !strings.Contains(err.Error(), "credentials") {
			t.Fatalf("expected JS Authorization to be rejected, got %v", err)
		}

		rtAllowed := newTestRuntime(t, js, fetch.Config{
			Handler: handler, AllowFetch: allowFixtureRoutes("GET /ok"),
			AllowJSCredentials: true,
		})
		got, err := runtime.Call[string](rtAllowed, context.Background(), "fetchURL", "/ok", map[string]any{
			"headers": map[string]string{"Cookie": "a=1", "Authorization": "Bearer tok"},
		})
		if err != nil || got != "ok:a=1:Bearer tok" {
			t.Fatalf("expected JS credentials to pass when allowed, got %q, %v", got, err)
		}
	})

	t.Run("MaxFetchCount resets across pooled VM reuse", func(t *testing.T) {
		rt := newTestRuntime(t, js, fetch.Config{
			Handler: handler, AllowFetch: allowFixtureRoutes("GET /ok"),
			MaxFetchCount: 2,
		}, runtime.Config{
			PoolSize:      1,
			MaxConcurrent: 1,
		})
		// First run: 2 fetches succeed.
		n, err := runtime.Call[int](rt, context.Background(), "fetchMany", 2)
		if err != nil || n != 2 {
			t.Fatalf("first run failed: n=%d err=%v", n, err)
		}
		// Second run on the SAME pooled VM: 2 fetches must succeed again!
		n, err = runtime.Call[int](rt, context.Background(), "fetchMany", 2)
		if err != nil || n != 2 {
			t.Fatalf("second run failed (fetchCount not reset?): n=%d err=%v", n, err)
		}
		// Third run: 3 fetches must fail with ErrFetchLimitExceeded.
		if _, err := runtime.Call[int](rt, context.Background(), "fetchMany", 3); err == nil || !strings.Contains(err.Error(), fetch.ErrFetchLimitExceeded.Error()) {
			t.Fatalf("expected fetch limit exceeded, got %v", err)
		}
	})

	t.Run("MaxFetchResponseBytes", func(t *testing.T) {
		bigHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("1234567890"))
		})
		rt := newTestRuntime(t, js, fetch.Config{
			Handler: bigHandler, AllowFetch: allowFixtureRoutes("GET /big"),
			MaxFetchResponseBytes: 5,
		})
		if _, err := runtime.Call[string](rt, context.Background(), "fetchURL", "/big"); err == nil || !strings.Contains(err.Error(), "buffer limit") {
			t.Fatalf("expected response buffer limit error, got %v", err)
		}
	})
}

func TestOutboundFetchSSRFAndRedirects(t *testing.T) {
	js := `
		globalThis.__PB_SSR__ = {
			async fetchJSON(u, init) {
				const res = await fetch(u, init);
				return {
					status: res.status,
					url: res.url,
					redirected: res.redirected,
					location: res.headers.get('location'),
					text: await res.text(),
				};
			}
		};
	`
	origin, _ := fetch.ParseOrigin("https://app.example.com")
	ctx := fetch.WithRequest(context.Background(), fetch.RequestScope{Location: origin})

	t.Run("DisableOutboundFetch", func(t *testing.T) {
		rt := newTestRuntime(t, js, fetch.Config{DisableOutboundFetch: true})
		if _, err := runtime.Call[any](rt, ctx, "fetchJSON", "https://api.other.com/data"); err == nil || !strings.Contains(err.Error(), "external network requests are disabled") {
			t.Fatalf("expected disabled outbound error, got %v", err)
		}
	})

	t.Run("AllowOutboundFetch", func(t *testing.T) {
		rt := newTestRuntime(t, js, fetch.Config{
			AllowOutboundFetch: func(r *http.Request) bool { return false },
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				t.Fatal("transport should not be called when AllowOutboundFetch returns false")
				return nil, nil
			}),
		})
		if _, err := runtime.Call[any](rt, ctx, "fetchJSON", "https://api.other.com/data"); err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Fatalf("expected AllowOutboundFetch rejection, got %v", err)
		}
	})

	t.Run("Default SSRF blocks loopback and private IPs", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("should not reach"))
		}))
		defer srv.Close()

		rt := newTestRuntime(t, js, fetch.Config{AllowOutboundFetch: func(r *http.Request) bool { return r.URL.String() == srv.URL+"/" }})
		// Because Location is https://app.example.com, srv.URL (http://127.0.0.1:PORT) is cross-origin!
		// Wait: note in executeSubrequest: inMemoryOrigin := resolved.Scheme == "http" && resolved.Host == "127.0.0.1"
		// httptest.NewServer includes a port (127.0.0.1:xxxxx), so inMemoryOrigin is false -> outbound -> SSRF blocks!
		if _, err := runtime.Call[any](rt, ctx, "fetchJSON", srv.URL); err == nil || !strings.Contains(err.Error(), "SSRF protection blocked") {
			t.Fatalf("expected SSRF protection error for loopback, got %v", err)
		}
	})

	t.Run("Custom Transport and Redirects", func(t *testing.T) {
		var seen []string
		tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.Method+" "+r.URL.String()+" auth="+r.Header.Get("Authorization"))
			switch r.URL.String() {
			case "https://a.example.com/start":
				h := make(http.Header)
				h.Set("Location", "https://b.example.com/final")
				return &http.Response{StatusCode: 302, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
			case "https://b.example.com/final":
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("done"))}, nil
			default:
				return &http.Response{StatusCode: 404, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("nope"))}, nil
			}
		})

		rt := newTestRuntime(t, js, fetch.Config{Transport: tr, AllowOutboundFetch: func(r *http.Request) bool {
			return r.URL.Host == "a.example.com" && r.URL.Path == "/start" || r.URL.Host == "b.example.com" && r.URL.Path == "/final"
		}})

		// Follow: 302 POST -> GET, strips Authorization on cross-origin hop.
		type resp struct {
			Status     int     `json:"status"`
			URL        string  `json:"url"`
			Redirected bool    `json:"redirected"`
			Location   *string `json:"location"`
			Text       string  `json:"text"`
		}
		out, err := runtime.Call[resp](rt, ctx, "fetchJSON", "https://a.example.com/start", map[string]any{
			"method":  "POST",
			"headers": map[string]string{"Authorization": "Bearer secret"},
			"body":    "payload",
		})
		if err != nil {
			t.Fatalf("follow redirect failed: %v", err)
		}
		if out.Status != 200 || !out.Redirected || out.URL != "https://b.example.com/final" || out.Text != "done" {
			t.Fatalf("unexpected follow result: %+v", out)
		}
		if len(seen) != 2 || seen[1] != "GET https://b.example.com/final auth=" {
			t.Fatalf("expected POST->GET and stripped Authorization on cross-origin hop, got %v", seen)
		}

		// Manual: returns 302 with Location header.
		outManual, err := runtime.Call[resp](rt, ctx, "fetchJSON", "https://a.example.com/start", map[string]any{
			"redirect": "manual",
		})
		if err != nil {
			t.Fatalf("manual redirect failed: %v", err)
		}
		if outManual.Status != 302 || outManual.Redirected || outManual.Location == nil || *outManual.Location != "https://b.example.com/final" {
			t.Fatalf("unexpected manual redirect result: %+v", outManual)
		}

		// Error: rejects.
		if _, err := runtime.Call[resp](rt, ctx, "fetchJSON", "https://a.example.com/start", map[string]any{
			"redirect": "error",
		}); err == nil || !strings.Contains(err.Error(), "unexpected redirect") {
			t.Fatalf("expected error redirect rejection, got %v", err)
		}
	})
}

func TestConcurrentPromiseAllFetch(t *testing.T) {
	var inFlight atomic.Int32
	var maxSeen atomic.Int32
	bothArrived := make(chan struct{})

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxSeen.Load()
			if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
				break
			}
		}
		if cur == 2 {
			close(bothArrived)
		}
		select {
		case <-bothArrived:
		case <-time.After(2 * time.Second):
		}
		inFlight.Add(-1)
		_, _ = w.Write([]byte(r.URL.Path))
	})

	rt := newTestRuntime(t, `
		globalThis.__PB_SSR__ = {
			async run() {
				const [a, b] = await Promise.all([fetch('/one'), fetch('/two')]);
				return [await a.text(), await b.text()];
			}
		};
	`, fetch.Config{AllowFetch: allowFixtureRoutes("GET /one", "GET /two"), Handler: handler})

	out, err := runtime.Call[[]string](rt, context.Background(), "run")
	if err != nil {
		t.Fatalf("Promise.all failed: %v", err)
	}
	if len(out) != 2 || out[0] != "/one" || out[1] != "/two" {
		t.Fatalf("unexpected Promise.all output: %v", out)
	}
	if maxSeen.Load() < 2 {
		t.Fatalf("expected concurrent execution (maxSeen >= 2), got %d", maxSeen.Load())
	}
}

func TestAbortControllerCancelsBlockedFetch(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(canceled)
	})

	rt := newTestRuntime(t, `
		globalThis.__PB_SSR__ = {
			async abortInFlight() {
				const ac = new AbortController();
				const p = fetch('/slow', { signal: ac.signal });
				setTimeout(() => ac.abort(new Error('user canceled')), 0);
				try {
					await p;
					return 'unexpected-success';
				} catch (e) {
					return 'caught:' + e.message;
				}
			},
			async alreadyAborted() {
				const ac = new AbortController();
				ac.abort(new Error('pre-aborted'));
				try {
					await fetch('/slow', { signal: ac.signal });
					return 'unexpected-success';
				} catch (e) {
					return 'caught:' + e.message;
				}
			}
		};
	`, fetch.Config{AllowFetch: allowFixtureRoutes("GET /slow"), Handler: handler})

	out, err := runtime.Call[string](rt, context.Background(), "alreadyAborted")
	if err != nil || out != "caught:pre-aborted" {
		t.Fatalf("alreadyAborted failed: out=%q err=%v", out, err)
	}

	start := time.Now()
	out2, err := runtime.Call[string](rt, context.Background(), "abortInFlight")
	if err != nil {
		t.Fatalf("abortInFlight failed: %v", err)
	}
	if out2 != "caught:user canceled" {
		t.Fatalf("unexpected abortInFlight result: %q", out2)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("abortInFlight took too long: %v", time.Since(start))
	}
	select {
	case <-started:
		select {
		case <-canceled:
		case <-time.After(time.Second):
			t.Fatal("expected handler request context to be canceled after AbortController.abort()")
		}
	default:
		// Zero timer may have fired before goroutine reached handler; that's also valid.
	}
}

func TestAbortSignalTimeoutCancelsInFlightFetch(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(canceled)
	})

	rt := newTestRuntime(t, `
		globalThis.__PB_SSR__ = {
			async timeoutInFlight() {
				try {
					await fetch('/slow', { signal: AbortSignal.timeout(200) });
					return 'unexpected-success';
				} catch (e) {
					return e.name + ':' + e.message + ':' + e.code;
				}
			}
		};
	`, fetch.Config{AllowFetch: allowFixtureRoutes("GET /slow"), Handler: handler})

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	start := time.Now()
	out, err := runtime.Call[string](rt, ctx, "timeoutInFlight")
	if err != nil {
		t.Fatalf("timeoutInFlight failed: %v", err)
	}
	if out != "TimeoutError:The operation timed out.:23" {
		t.Fatalf("unexpected abort reason %q", out)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("timeoutInFlight took too long: %v", time.Since(start))
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler request never started")
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("host fetch subrequest was not canceled when AbortSignal.timeout fired")
	}
}

func TestAbortSignalTimeoutNormalCompletionClearsTimer(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("fast"))
	})

	rt := newTestRuntime(t, `
		let saved;
		globalThis.__PB_SSR__ = {
			async normal() {
				saved = AbortSignal.timeout(5000);
				const res = await fetch('/fast', { signal: saved });
				return (await res.text()) + ':' + saved.aborted;
			},
			state() {
				return saved ? String(saved.aborted) : 'none';
			}
		};
	`, fetch.Config{AllowFetch: allowFixtureRoutes("GET /fast"), Handler: handler}, runtime.Config{
		PoolSize:      1,
		MaxConcurrent: 1,
	})

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	out, err := runtime.CallWithOptions[string](rt, ctx, runtime.CallOptions{AllowPooledVM: true}, "normal")
	if err != nil {
		t.Fatalf("normal fetch failed: %v", err)
	}
	if out != "fast:false" {
		t.Fatalf("normal fetch = %q, want fast:false", out)
	}
	state, err := runtime.CallWithOptions[string](rt, ctx, runtime.CallOptions{AllowPooledVM: true}, "state")
	if err != nil || state != "false" {
		t.Fatalf("state = %q, %v, want false", state, err)
	}
}

func TestHeadersFormDataRequestResponseBodies(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", r.Header.Get("Content-Type"))
		_, _ = w.Write(body)
	})

	rt := newTestRuntime(t, `
		globalThis.__PB_SSR__ = {
			async testHeaders() {
				const h = new Headers();
				h.append('Set-Cookie', 'a=1');
				h.append('Set-Cookie', 'b=2');
				h.set('X-Custom', 'val');
				return {
					cookies: h.getSetCookie(),
					custom: h.get('x-custom'),
				};
			},
			async testFormDataRoundTrip() {
				const fd = new FormData();
				fd.append('name', 'alice');
				fd.append('file', new File(['hello-file'], 'note.txt', { type: 'text/plain' }));
				const req = new Request('http://127.0.0.1/upload', { method: 'POST', body: fd });
				const res = await fetch(req);
				const parsed = await res.formData();
				const file = parsed.get('file');
				return {
					name: parsed.get('name'),
					fileName: file.name,
					fileType: file.type,
					fileText: await file.text(),
				};
			},
			async testStreamAndBlobAndUint8() {
				const stream = new ReadableStream({
					start(c) {
						c.enqueue(new TextEncoder().encode('hel'));
						c.enqueue(new TextEncoder().encode('lo'));
						c.close();
					}
				});
				const r1 = await (await fetch('/echo', { method: 'POST', body: stream })).text();
				const r2 = await (await fetch('/echo', { method: 'POST', body: new Blob(['blob-body'], { type: 'text/plain' }) })).text();
				const r3 = await (await fetch('/echo', { method: 'POST', body: new Uint8Array([65, 66, 67]) })).text();
				return [r1, r2, r3];
			},
			async testStreamTooLarge() {
				const stream = new ReadableStream({
					start(c) {
						c.enqueue(new Uint8Array(1025));
						c.close();
					}
				});
				await fetch('/echo', { method: 'POST', body: stream });
			}
		};
	`, fetch.Config{
		AllowFetch: allowFixtureRoutes("POST /upload", "POST /echo"), Handler: handler,
		MaxRequestBodyBytes: 1024,
	})

	type headersRes struct {
		Cookies []string `json:"cookies"`
		Custom  string   `json:"custom"`
	}
	hOut, err := runtime.Call[headersRes](rt, context.Background(), "testHeaders")
	if err != nil {
		t.Fatalf("testHeaders failed: %v", err)
	}
	if len(hOut.Cookies) != 2 || hOut.Cookies[0] != "a=1" || hOut.Cookies[1] != "b=2" || hOut.Custom != "val" {
		t.Fatalf("unexpected headers output: %+v", hOut)
	}

	type fdRes struct {
		Name     string `json:"name"`
		FileName string `json:"fileName"`
		FileType string `json:"fileType"`
		FileText string `json:"fileText"`
	}
	fdOut, err := runtime.Call[fdRes](rt, context.Background(), "testFormDataRoundTrip")
	if err != nil {
		t.Fatalf("testFormDataRoundTrip failed: %v", err)
	}
	if fdOut.Name != "alice" || fdOut.FileName != "note.txt" || fdOut.FileType != "text/plain" || fdOut.FileText != "hello-file" {
		t.Fatalf("unexpected FormData round-trip: %+v", fdOut)
	}

	bodies, err := runtime.Call[[]string](rt, context.Background(), "testStreamAndBlobAndUint8")
	if err != nil {
		t.Fatalf("testStreamAndBlobAndUint8 failed: %v", err)
	}
	if len(bodies) != 3 || bodies[0] != "hello" || bodies[1] != "blob-body" || bodies[2] != "ABC" {
		t.Fatalf("unexpected bodies: %v", bodies)
	}

	if _, err := runtime.Call[any](rt, context.Background(), "testStreamTooLarge"); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("expected request body too large error, got %v", err)
	}
}

func TestHelpersAndOutsideRunGuard(t *testing.T) {
	// ParseOrigin
	u, err := fetch.ParseOrigin("")
	if err != nil || u.String() != "http://127.0.0.1/" {
		t.Fatalf("ParseOrigin('') = %v, %v", u, err)
	}
	u2, err := fetch.ParseOrigin("https://example.com:8443")
	if err != nil || u2.String() != "https://example.com:8443/" {
		t.Fatalf("ParseOrigin(https) = %v, %v", u2, err)
	}
	for _, bad := range []string{"ftp://example.com", "https://example.com/path", "https://example.com?a=1", "https://example.com#frag", "https://user@example.com", "not-a-url"} {
		if _, err := fetch.ParseOrigin(bad); err == nil {
			t.Fatalf("expected ParseOrigin(%q) to fail", bad)
		}
	}

	// ExtractHeadersInto & Enable
	rt := runtime.New(runtime.Config{
		Modules: []runtime.Module{
			runtime.ModuleFunc(func(v *runtime.VM) error {
				return fetch.Enable(v, fetch.Config{})
			}),
		},
		OnInitVM: func(vm *goja.Runtime) error {

			res, err := vm.RunString(`
				(() => {
					let msg = '';
					fetch('/x').catch(e => { msg = e.message; });
					return () => msg;
				})()
			`)
			if err != nil {
				return err
			}
			_ = vm.Set("__getInitErr", res)
			return nil
		},
		Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = { ping() { return "pong"; } };`)).WithDevReload(),
	})
	defer func() { _ = rt.Close() }()

	err = rt.Run(context.Background(), runtime.RunOptions{}, func(_ context.Context, v *runtime.VM) error {
		vm := v.Goja()
		val, err := vm.RunString(`__getInitErr()`)
		if err != nil {
			return err
		}
		if !strings.Contains(val.String(), "no active request context") {
			return errors.New("expected no active request context, got: " + val.String())
		}

		hVal, err := vm.RunString(`new Headers([['X-One', '1'], ['Set-Cookie', 'c1=1'], ['Set-Cookie', 'c2=2']])`)
		if err != nil {
			return err
		}
		dst := make(http.Header)
		fetch.ExtractHeadersInto(vm, hVal, dst)
		if dst.Get("X-One") != "1" || len(dst.Values("Set-Cookie")) != 2 {
			t.Fatalf("unexpected ExtractHeadersInto result: %+v", dst)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
}

// allowFixtureRoutes grants only the methods and paths exercised by a test bundle.
func allowFixtureRoutes(routes ...string) func(*http.Request) bool {
	return func(r *http.Request) bool {
		for _, route := range routes {
			if route == r.Method+" "+r.URL.Path {
				return true
			}
		}
		return false
	}
}
