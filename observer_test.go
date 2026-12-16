package pbssr_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/fetch"
	pbruntime "github.com/nedpals/playground/pbssr/runtime"
)

type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type decisionCapture struct {
	mu     sync.Mutex
	events []pbssr.DecisionEvent
}

func (c *decisionCapture) observe(_ context.Context, ev pbssr.DecisionEvent) {
	c.mu.Lock()
	c.events = append(c.events, ev)
	c.mu.Unlock()
}

func (c *decisionCapture) snapshot() []pbssr.DecisionEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]pbssr.DecisionEvent, len(c.events))
	copy(out, c.events)
	return out
}

func (c *decisionCapture) has(kind pbssr.DecisionEventKind, outcome, reason string) bool {
	for _, ev := range c.snapshot() {
		if ev.Event == kind && ev.Outcome == outcome && (reason == "" || ev.Reason == reason) {
			return true
		}
	}
	return false
}

// observerWaitContext signals when a cache lookup reaches its wait select.
// It removes timing sleeps from coalescing observer tests.
type observerWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *observerWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestIsolationObserverDecisions(t *testing.T) {
	proxy, err := pbssr.NewTrustedProxyPolicy(
		[]netip.Addr{netip.MustParseAddr("192.0.2.10")},
		[]string{"https://allowed.example"},
	)
	if err != nil {
		t.Fatal(err)
	}
	bundle := []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response("ok"); } };`)
	for _, tc := range []struct {
		name      string
		request   func() *http.Request
		opts      pbssr.FetchOptions
		wantErr   error
		anyErr    bool
		outcome   string
		reason    string
		logAbsent string
	}{
		{
			name:    "auto uses fresh VM",
			request: func() *http.Request { return httptest.NewRequest(http.MethodGet, "https://allowed.example/", nil) },
			opts:    pbssr.FetchOptions{Origin: "https://allowed.example"},
			outcome: "fresh_vm", reason: "auto",
		},
		{
			name:    "public defaults to fresh VM",
			request: func() *http.Request { return httptest.NewRequest(http.MethodGet, "https://allowed.example/", nil) },
			opts:    pbssr.FetchOptions{Origin: "https://allowed.example", Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}},
			outcome: "fresh_vm", reason: "public_fresh_default",
		},
		{
			name:    "public with explicit pooling",
			request: func() *http.Request { return httptest.NewRequest(http.MethodGet, "https://allowed.example/", nil) },
			opts:    pbssr.FetchOptions{Origin: "https://allowed.example", Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}},
			outcome: "reusable_vm", reason: "public_pooled",
		},
		{
			name: "public credentials override pooling",
			request: func() *http.Request {
				req := httptest.NewRequest(http.MethodGet, "https://allowed.example/", nil)
				req.Header.Set("Cookie", "sid=secret")
				return req
			},
			opts:    pbssr.FetchOptions{Origin: "https://allowed.example", Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}},
			outcome: "fresh_vm", reason: "request_credentials",
		},
		{
			name: "invalid proxy origin is denied",
			request: func() *http.Request {
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				req.RemoteAddr = "192.0.2.10:12345"
				req.Header.Set("X-Forwarded-Host", "evil.example")
				req.Header.Set("X-Forwarded-Proto", "https")
				return req
			},
			wantErr: pbssr.ErrInvalidProxyOrigin,
			outcome: "denied", reason: "invalid_proxy_origin",
		},
		{
			name: "oversized headers are denied",
			request: func() *http.Request {
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				req.Header.Set("X-Huge", strings.Repeat("a", 400))
				return req
			},
			wantErr: pbssr.ErrRequestHeadersTooLarge,
			outcome: "denied", reason: "request_headers_too_large",
		},
		{
			name: "oversized body is denied",
			request: func() *http.Request {
				return httptest.NewRequest(http.MethodPost, "/", strings.NewReader("0123456789abcdef"))
			},
			wantErr: pbssr.ErrRequestBodyTooLarge,
			outcome: "denied", reason: "request_body_too_large",
		},
		{
			name: "unsupported method is denied without logging it",
			request: func() *http.Request {
				return httptest.NewRequest("CUSTOMMETHOD", "/", nil)
			},
			anyErr:  true,
			outcome: "denied", reason: "unsupported_method", logAbsent: "CUSTOMMETHOD",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var capture decisionCapture
			var logBuf syncBuf
			obs := pbssr.CombineObservers(capture.observe, pbssr.NewSlogObserver(slog.New(slog.NewJSONHandler(&logBuf, nil))))
			r := pbssr.New(pbssr.Config{
				Runtime: pbruntime.Config{
					Bundle: pbruntime.BundleBytes("", bundle).WithDevReload(),
				},
				TrustedProxy:          proxy,
				MaxRequestHeaderBytes: 256,
				MaxRequestBodyBytes:   8,
				Observer:              obs,
			})
			t.Cleanup(func() { _ = r.Close() })

			res, err := r.Fetch(tc.request(), tc.opts)
			if res != nil && res.Body != nil {
				_ = res.Body.Close()
			}
			switch {
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Fetch error = %v, want %v", err, tc.wantErr)
				}
			case tc.anyErr:
				if err == nil {
					t.Fatal("Fetch error = nil, want error")
				}
			default:
				if err != nil {
					t.Fatalf("Fetch: %v", err)
				}
			}
			if !capture.has(pbssr.EventIsolationDecision, tc.outcome, tc.reason) {
				t.Fatalf("missing %s/%s isolation event: %+v", tc.outcome, tc.reason, capture.snapshot())
			}
			if tc.logAbsent != "" && strings.Contains(logBuf.String(), tc.logAbsent) {
				t.Fatalf("slog output leaked %q: %s", tc.logAbsent, logBuf.String())
			}
		})
	}
}

func TestCacheObserverDecisions(t *testing.T) {
	dir := t.TempDir()
	bundlePath := filepath.Join(dir, "entry.cjs")
	bundleSrc := `globalThis.__PB_SSR__ = {
		async fetch(req) {
			const u = new URL(req.url);
			if (u.pathname === "/slow") {
				await fetch("/api/hold");
				return new Response("slow-ok");
			}
			if (u.pathname === "/status404") return new Response("nope", { status: 404 });
			if (u.pathname === "/setcookie") return new Response("ok", { headers: { "Set-Cookie": "a=b" } });
			if (u.pathname === "/privatecc") return new Response("ok", { headers: { "Cache-Control": "private, no-store" } });
			if (u.pathname === "/vary") return new Response("ok", { headers: { "Vary": "User-Agent" } });
			if (u.pathname === "/big") return new Response("x".repeat(512));
			if (u.pathname === "/veto") return new Response("veto", { headers: { "X-Veto": "1" } });
			return new Response("ok:" + u.pathname);
		}
	};`
	if err := os.WriteFile(bundlePath, []byte(bundleSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once

	var cap decisionCapture
	var logBuf syncBuf
	obs := pbssr.CombineObservers(cap.observe, pbssr.NewSlogObserver(slog.New(slog.NewJSONHandler(&logBuf, nil))))

	r := pbssr.New(pbssr.Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleFile(bundlePath).WithDevReload(),
		},
		Fetch: fetch.Config{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				startOnce.Do(func() { close(started) })
				<-release
				w.WriteHeader(http.StatusOK)
			}),
			AllowFetch: func(r *http.Request) bool { return r.URL.Path == "/api/hold" },
		},
		Observer: obs,
	})
	defer r.Close()

	var nowMu sync.Mutex
	now := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	cache := pbssr.NewResponseCache(r, pbssr.CacheConfig{
		TTL:                  time.Second,
		StaleWhileRevalidate: 5 * time.Second,
		MaxBytes:             1024, // MaxBytes/4 = 256
		CacheableResponse: func(res *http.Response) bool {
			return res.Header.Get("X-Veto") == ""
		},
		Now: func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return now
		},
	})
	defer cache.Close()

	pub := pbssr.FetchOptions{Origin: "https://app.example", Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}}

	// 1. Bypass reasons: private_request, method, cache_control, bypass_cache
	res, st, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "/p", nil), pbssr.FetchOptions{Origin: "https://app.example"})
	if err != nil || st != pbssr.CacheBypass {
		t.Fatalf("auto bypass = %v %v", st, err)
	}
	_ = res.Body.Close()
	if !cap.has(pbssr.EventCacheDecision, "bypass", "private_request") {
		t.Fatalf("missing bypass/private_request: %+v", cap.snapshot())
	}

	res, st, err = cache.FetchWithStatus(httptest.NewRequest(http.MethodPost, "/p", nil), pub)
	if err != nil || st != pbssr.CacheBypass {
		t.Fatalf("method bypass = %v %v", st, err)
	}
	_ = res.Body.Close()
	if !cap.has(pbssr.EventCacheDecision, "bypass", "method") {
		t.Fatalf("missing bypass/method: %+v", cap.snapshot())
	}

	noStoreReq := httptest.NewRequest(http.MethodGet, "/p", nil)
	noStoreReq.Header.Set("Cache-Control", "no-store")
	res, st, err = cache.FetchWithStatus(noStoreReq, pub)
	if err != nil || st != pbssr.CacheBypass {
		t.Fatalf("cc bypass = %v %v", st, err)
	}
	_ = res.Body.Close()
	if !cap.has(pbssr.EventCacheDecision, "bypass", "cache_control") {
		t.Fatalf("missing bypass/cache_control: %+v", cap.snapshot())
	}

	res, st, err = cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "/p", nil), pbssr.FetchOptions{
		Origin: "https://app.example",
		Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Cache: pbssr.CachePolicyBypass},
	})
	if err != nil || st != pbssr.CacheBypass {
		t.Fatalf("explicit bypass = %v %v", st, err)
	}
	_ = res.Body.Close()
	if !cap.has(pbssr.EventCacheDecision, "bypass", "bypass_cache") {
		t.Fatalf("missing bypass/bypass_cache: %+v", cap.snapshot())
	}

	// 2. Miss -> Hit -> Stale
	res, st, err = cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "/home", nil), pub)
	if err != nil || st != pbssr.CacheMiss {
		t.Fatalf("miss = %v %v", st, err)
	}
	_ = res.Body.Close()
	if !cap.has(pbssr.EventCacheDecision, "miss", "not_found") {
		t.Fatalf("missing miss/not_found: %+v", cap.snapshot())
	}

	res, st, err = cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "/home", nil), pub)
	if err != nil || st != pbssr.CacheHit {
		t.Fatalf("hit = %v %v", st, err)
	}
	_ = res.Body.Close()
	if !cap.has(pbssr.EventCacheDecision, "hit", "fresh") {
		t.Fatalf("missing hit/fresh: %+v", cap.snapshot())
	}

	nowMu.Lock()
	now = now.Add(2 * time.Second)
	nowMu.Unlock()
	res, st, err = cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "/home", nil), pub)
	if err != nil || st != pbssr.CacheStale {
		t.Fatalf("stale = %v %v", st, err)
	}
	_ = res.Body.Close()
	if !cap.has(pbssr.EventCacheDecision, "stale", "stale_while_revalidate") {
		t.Fatalf("missing stale/stale_while_revalidate: %+v", cap.snapshot())
	}

	// 3. Coalesced singleflight
	var wg sync.WaitGroup
	flightErrs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		resp, _, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "/slow", nil), pub)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		flightErrs <- err
	}()
	<-started
	waiterCtx := &observerWaitContext{Context: t.Context(), waiting: make(chan struct{})}
	go func() {
		defer wg.Done()
		req := httptest.NewRequestWithContext(waiterCtx, http.MethodGet, "/slow", nil)
		resp, _, err := cache.FetchWithStatus(req, pub)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		flightErrs <- err
	}()
	<-waiterCtx.waiting
	close(release)
	wg.Wait()
	close(flightErrs)
	for err := range flightErrs {
		if err != nil {
			t.Fatalf("coalesced fetch: %v", err)
		}
	}
	if !cap.has(pbssr.EventCacheDecision, "coalesced", "inflight_shared") {
		t.Fatalf("missing coalesced/inflight_shared: %+v", cap.snapshot())
	}

	// 4. Store rejections
	for path, wantReason := range map[string]string{
		"/status404": "status",
		"/setcookie": "set_cookie",
		"/privatecc": "cache_control",
		"/vary":      "vary",
		"/big":       "response_too_large",
		"/veto":      "predicate_rejected",
	} {
		resp, _, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, path, nil), pub)
		if err != nil {
			t.Fatalf("fetch %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if !cap.has(pbssr.EventCacheDecision, "store_rejected", wantReason) {
			t.Fatalf("missing store_rejected/%s for %s: %+v", wantReason, path, cap.snapshot())
		}
	}

	// 5. Explicit invalidations
	if key, ok := cache.Key(httptest.NewRequest(http.MethodGet, "/home", nil), pub); ok {
		cache.Invalidate(key)
	}
	cache.InvalidatePrefix("GET|")
	cache.Purge()
	for _, reason := range []string{"key", "prefix", "purge"} {
		if !cap.has(pbssr.EventCacheDecision, "invalidated", reason) {
			t.Fatalf("missing invalidated/%s: %+v", reason, cap.snapshot())
		}
	}

	// 6. Revision change invalidation
	if err := os.WriteFile(bundlePath, []byte(bundleSrc+"\n// rev 2"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp, _, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "/home", nil), pub)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if !cap.has(pbssr.EventCacheDecision, "invalidated", "revision_changed") {
		t.Fatalf("missing invalidated/revision_changed: %+v", cap.snapshot())
	}

	// 7. Close invalidation
	if err := cache.Close(); err != nil {
		t.Fatal(err)
	}
	if !cap.has(pbssr.EventCacheDecision, "invalidated", "close") {
		t.Fatalf("missing invalidated/close: %+v", cap.snapshot())
	}
}

func TestFallbackObserverDecisions(t *testing.T) {
	bundle := []byte(`globalThis.__PB_SSR__ = {
		fetch(req) {
			const u = new URL(req.url);
			if (u.pathname === "/boom") throw new Error("render boom");
			if (u.pathname === "/status503") return new Response("unavailable", { status: 503 });
			if (u.pathname === "/json200") return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
			if (u.pathname === "/streamfail") {
				const stream = new ReadableStream({
					start(ctrl) {
						ctrl.enqueue(new TextEncoder().encode("PARTIAL:"));
						ctrl.error(new Error("stream boom"));
					}
				});
				return new Response(stream, { status: 200, headers: { "Content-Type": "text/html" } });
			}
			return new Response("<html>ok</html>", { status: 200, headers: { "Content-Type": "text/html" } });
		}
	};`)

	t.Run("Handler", func(t *testing.T) {
		proxy, err := pbssr.NewTrustedProxyPolicy(
			[]netip.Addr{netip.MustParseAddr("192.0.2.10")},
			[]string{"https://allowed.example"},
		)
		if err != nil {
			t.Fatal(err)
		}

		var cap decisionCapture
		r := pbssr.New(pbssr.Config{
			Runtime: pbruntime.Config{
				Bundle: pbruntime.BundleBytes("", bundle).WithDevReload(),
			},
			TrustedProxy:          proxy,
			MaxRequestHeaderBytes: 200,
			Observer:              cap.observe,
		})
		defer r.Close()

		// Custom fallback on render_error + status_5xx
		hWithFB := pbssr.Handler(r, pbssr.HandlerOptions{
			FallbackOn5xx: true,
			Fallback: func(w http.ResponseWriter, _ *http.Request, _ error) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("fallback"))
			},
		})
		w := httptest.NewRecorder()
		hWithFB.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/boom", nil))
		if !cap.has(pbssr.EventFallbackDecision, "served", "render_error") {
			t.Fatalf("missing served/render_error: %+v", cap.snapshot())
		}
		w = httptest.NewRecorder()
		hWithFB.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/status503", nil))
		if !cap.has(pbssr.EventFallbackDecision, "served", "status_5xx") {
			t.Fatalf("missing served/status_5xx: %+v", cap.snapshot())
		}

		// Denied proxy origin + request headers too large
		badProxy := httptest.NewRequest(http.MethodGet, "/ok", nil)
		badProxy.RemoteAddr = "192.0.2.10:1234"
		badProxy.Header.Set("X-Forwarded-Host", "evil.example")
		badProxy.Header.Set("X-Forwarded-Proto", "https")
		hWithFB.ServeHTTP(httptest.NewRecorder(), badProxy)
		if !cap.has(pbssr.EventFallbackDecision, "denied", "invalid_proxy_origin") {
			t.Fatalf("missing denied/invalid_proxy_origin: %+v", cap.snapshot())
		}
		bigHdr := httptest.NewRequest(http.MethodGet, "/ok", nil)
		bigHdr.Header.Set("X-Huge", strings.Repeat("z", 300))
		hWithFB.ServeHTTP(httptest.NewRecorder(), bigHdr)
		if !cap.has(pbssr.EventFallbackDecision, "denied", "request_headers_too_large") {
			t.Fatalf("missing denied/request_headers_too_large: %+v", cap.snapshot())
		}

		// No fallback -> skipped/no_fallback
		hNoFB := pbssr.Handler(r, pbssr.HandlerOptions{})
		hNoFB.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/boom", nil))
		if !cap.has(pbssr.EventFallbackDecision, "skipped", "no_fallback") {
			t.Fatalf("missing skipped/no_fallback: %+v", cap.snapshot())
		}

		// Stream post-commit failure -> skipped/headers_committed
		hStream := pbssr.Handler(r, pbssr.HandlerOptions{Stream: true})
		hStream.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/streamfail", nil))
		if !cap.has(pbssr.EventFallbackDecision, "skipped", "headers_committed") {
			t.Fatalf("missing skipped/headers_committed: %+v", cap.snapshot())
		}
	})

	t.Run("Site", func(t *testing.T) {
		var cap decisionCapture
		fb5xx := true
		siteShell, err := pbssr.NewSite(pbssr.SiteConfig{
			PublicFS: fstest.MapFS{"index.html": {Data: []byte("<html>SHELL</html>")}},
			Renderer: pbssr.Config{
				Runtime: pbruntime.Config{
					Bundle: pbruntime.BundleBytes("", bundle).WithDevReload(),
				},
			},
			FallbackToShell: true,
			FallbackOn5xx:   fb5xx,
			Observer:        cap.observe,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer siteShell.Close()

		w := httptest.NewRecorder()
		siteShell.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/boom", nil))
		if w.Code != http.StatusOK || w.Body.String() != "<html>SHELL</html>" {
			t.Fatalf("expected shell fallback, got %d %q", w.Code, w.Body.String())
		}
		if !cap.has(pbssr.EventFallbackDecision, "served", "explicit_shell") {
			t.Fatalf("missing served/explicit_shell: %+v", cap.snapshot())
		}

		siteNoShell, err := pbssr.NewSite(pbssr.SiteConfig{
			PublicFS: fstest.MapFS{"index.html": {Data: []byte("<html>SHELL</html>")}},
			Renderer: pbssr.Config{
				Runtime: pbruntime.Config{
					Bundle: pbruntime.BundleBytes("", bundle).WithDevReload(),
				},
			},
			Options: func(r *http.Request) (pbssr.FetchOptions, error) {
				if r.URL.Path == "/optfail" {
					return pbssr.FetchOptions{}, errors.New("options rejected")
				}
				return pbssr.FetchOptions{}, nil
			},
			Observer: cap.observe,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer siteNoShell.Close()

		siteNoShell.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/boom", nil))
		if !cap.has(pbssr.EventFallbackDecision, "skipped", "no_shell") {
			t.Fatalf("missing skipped/no_shell: %+v", cap.snapshot())
		}

		siteNoShell.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/optfail", nil))
		if !cap.has(pbssr.EventFallbackDecision, "denied", "options_error") {
			t.Fatalf("missing denied/options_error: %+v", cap.snapshot())
		}

		siteStream, err := pbssr.NewSite(pbssr.SiteConfig{
			PublicFS: fstest.MapFS{"index.html": {Data: []byte("<html>SHELL</html>")}},
			Renderer: pbssr.Config{
				Runtime: pbruntime.Config{
					Bundle: pbruntime.BundleBytes("", bundle).WithDevReload(),
				},
			},
			Stream:          true,
			FallbackToShell: true,
			Observer:        cap.observe,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer siteStream.Close()

		siteStream.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/streamfail", nil))
		if !cap.has(pbssr.EventFallbackDecision, "skipped", "headers_committed") {
			t.Fatalf("missing site skipped/headers_committed: %+v", cap.snapshot())
		}
	})
}

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEndToEndRedactionAllDomains(t *testing.T) {
	secretDir := filepath.Join(t.TempDir(), "SENTINEL_FS_SECRET_DIR")
	if err := os.MkdirAll(filepath.Join(secretDir, "server", "ssr"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(secretDir, "client"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secretDir, "client", "index.html"), []byte("<html>SENTINEL_SHELL_HTML</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html"}`
	if err := os.WriteFile(filepath.Join(secretDir, "server", "ssr", "pbssr-manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	ssrBundle := `globalThis.__PB_SSR__ = {
		async fetch(req, ctx) {
			const u = new URL(req.url);
			// Trigger allowed in-process fetch + denied outbound fetch
			await fetch("/api/item?token=SENTINEL_SUBREQ_QUERY", {
				method: "POST",
				headers: { "X-Sub": "SENTINEL_FETCH_REQ_HDR" },
				body: "SENTINEL_FETCH_REQ_BODY"
			});
			try {
				await fetch("https://SENTINEL_URL_USER:SENTINEL_URL_PASS@blocked.example/SENTINEL_OUT_PATH?secret=SENTINEL_OUT_QUERY");
			} catch (_) {}
			if (u.pathname.includes("boom")) {
				const err = new Error("SENTINEL_JS_ERROR:" + JSON.stringify(ctx));
				err.stack = "SENTINEL_JS_STACK";
				throw err;
			}
			const headers = { "Content-Type": "text/html" };
			if (u.pathname.includes("setcookie")) {
				headers["Set-Cookie"] = "sid=SENTINEL_RESP_SET_COOKIE";
			}
			return new Response("SENTINEL_BUNDLE_OUTPUT", { status: 200, headers });
		}
	};`
	if err := os.WriteFile(filepath.Join(secretDir, "server", "entry-server.cjs"), []byte(ssrBundle), 0o600); err != nil {
		t.Fatal(err)
	}

	var cap decisionCapture
	var logBuf syncBuf
	obs := pbssr.CombineObservers(cap.observe, pbssr.NewSlogObserver(slog.New(slog.NewJSONHandler(&logBuf, nil))))

	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicDir:       secretDir,
		Origin:          "https://app.example",
		FallbackToShell: true,
		Cache:           &pbssr.CacheConfig{TTL: time.Minute},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Set-Cookie", "sub=SENTINEL_FETCH_SET_COOKIE")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("SENTINEL_FETCH_RESP_BODY"))
		}),
		Renderer: pbssr.Config{
			Fetch: fetch.Config{
				AllowFetch: func(r *http.Request) bool { return r.URL.Path == "/api/item" },
				Transport: fakeTransport(func(*http.Request) (*http.Response, error) {
					return nil, errors.New("SENTINEL_TRANSPORT_ERR")
				}),
			},
		},
		Options: func(r *http.Request) (pbssr.FetchOptions, error) {
			if strings.Contains(r.URL.Path, "public") {
				return pbssr.FetchOptions{
					Policy:          pbssr.RenderPolicy{Visibility: pbssr.Public},
					ContextIsPublic: true,
					CachePartition:  "v1",
					Context:         map[string]any{"bootstrap": "SENTINEL_BOOTSTRAP"},
				}, nil
			}
			return pbssr.FetchOptions{
				Context: map[string]any{
					"bootstrap": "SENTINEL_BOOTSTRAP",
					"apiKey":    "SENTINEL_API_KEY",
				},
				RequestHeaders:    http.Header{"Cookie": {"c=SENTINEL_JS_COOKIE"}},
				SubrequestHeaders: http.Header{"Authorization": {"Bearer SENTINEL_SUBREQ_AUTH"}},
			}, nil
		},
		Observer: obs,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()

	// 1. Private request with adversarial Cookie, Authorization, Proxy-Authorization, query invite token
	req1 := httptest.NewRequest(http.MethodGet, "https://SENTINEL_REQ_USER:SENTINEL_REQ_PASS@app.example/invite/SENTINEL_PATH_INVITE?invite_token=SENTINEL_INVITE&reset=SENTINEL_RESET", nil)
	req1.Header.Set("Cookie", "session=SENTINEL_COOKIE")
	req1.Header.Set("Cookie2", "c2=SENTINEL_COOKIE2")
	req1.Header.Set("Authorization", "Bearer SENTINEL_AUTH")
	req1.Header.Set("Proxy-Authorization", "Basic SENTINEL_PROXY_AUTH")
	site.ServeHTTP(httptest.NewRecorder(), req1)

	// 2. Public request -> cache miss + hit
	site.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "https://app.example/public?invite_token=SENTINEL_PUBLIC_QUERY", nil))
	site.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "https://app.example/public?invite_token=SENTINEL_PUBLIC_QUERY", nil))

	// 3. Public request with Set-Cookie -> cache store_rejected
	site.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "https://app.example/public-setcookie", nil))

	// 4. Error request -> JS error + fallback shell
	site.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "https://app.example/boom?invite_token=SENTINEL_BOOM_TOKEN", nil))

	// 5. Email renderer sharing the same observer -> must not leak email props/recipient/body
	em := email.New(email.Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("entry-email.cjs", []byte(`globalThis.__PB_EMAIL__ = {
			render(name, props) { return { html: "<p>" + props.secret + "</p>", text: props.secret, subject: props.subject }; },
			list() { return [{ name: "invite" }]; }
		};`)),
			Observer: obs,
		},
	})
	defer em.Close()
	if _, err := em.Render(context.Background(), "invite", map[string]any{
		"recipient": "SENTINEL_EMAIL_RECIPIENT@example.com",
		"secret":    "SENTINEL_EMAIL_PROP",
		"subject":   "SENTINEL_EMAIL_SUBJECT",
	}); err != nil {
		t.Fatal(err)
	}

	if err := site.Close(); err != nil {
		t.Fatal(err)
	}

	// Assert ALL 5 domains emitted events.
	seenDomains := map[pbssr.DecisionEventKind]bool{}
	for _, ev := range cap.snapshot() {
		seenDomains[ev.Event] = true
	}
	for _, domain := range []pbssr.DecisionEventKind{
		pbssr.EventIsolationDecision,
		pbssr.EventCacheDecision,
		pbssr.EventFetchDecision,
		pbssr.EventFallbackDecision,
		pbssr.EventLifecycle,
	} {
		if !seenDomains[domain] {
			t.Fatalf("missing events for domain %q (seen=%v)", domain, seenDomains)
		}
	}

	// Verify strict redaction across BOTH captured events and JSON slog output.
	eventsJSON, err := json.Marshal(cap.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	slogRaw := logBuf.String()
	for _, line := range strings.Split(strings.TrimSpace(slogRaw), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("invalid slog JSON line %q: %v", line, err)
		}
	}

	combined := string(eventsJSON) + "\n" + slogRaw
	for _, sentinel := range []string{
		"SENTINEL_FS_SECRET_DIR",
		"SENTINEL_SHELL_HTML",
		"SENTINEL_SUBREQ_QUERY",
		"SENTINEL_FETCH_REQ_HDR",
		"SENTINEL_FETCH_REQ_BODY",
		"SENTINEL_FETCH_RESP_BODY",
		"SENTINEL_FETCH_SET_COOKIE",
		"SENTINEL_URL_USER",
		"SENTINEL_URL_PASS",
		"SENTINEL_OUT_PATH",
		"SENTINEL_OUT_QUERY",
		"SENTINEL_JS_ERROR",
		"SENTINEL_JS_STACK",
		"SENTINEL_RESP_SET_COOKIE",
		"SENTINEL_BUNDLE_OUTPUT",
		"SENTINEL_TRANSPORT_ERR",
		"SENTINEL_BOOTSTRAP",
		"SENTINEL_API_KEY",
		"SENTINEL_JS_COOKIE",
		"SENTINEL_SUBREQ_AUTH",
		"SENTINEL_REQ_USER",
		"SENTINEL_REQ_PASS",
		"SENTINEL_PATH_INVITE",
		"SENTINEL_INVITE",
		"SENTINEL_RESET",
		"SENTINEL_COOKIE",
		"SENTINEL_COOKIE2",
		"SENTINEL_AUTH",
		"SENTINEL_PROXY_AUTH",
		"SENTINEL_PUBLIC_QUERY",
		"SENTINEL_BOOM_TOKEN",
		"SENTINEL_EMAIL_RECIPIENT",
		"SENTINEL_EMAIL_PROP",
		"SENTINEL_EMAIL_SUBJECT",
	} {
		if strings.Contains(combined, sentinel) {
			t.Fatalf("structured events or slog output leaked %q:\n%s", sentinel, combined)
		}
	}
}

func TestObserverReentrantAndRace(t *testing.T) {
	dir := t.TempDir()
	bundlePath := filepath.Join(dir, "entry.cjs")
	v1 := `globalThis.__PB_SSR__ = {
		async fetch(req) {
			const u = new URL(req.url);
			if (u.pathname === "/sub") {
				await fetch("/api/ping");
			}
			if (u.pathname === "/fail") {
				throw new Error("boom");
			}
			return new Response("ok:" + u.pathname);
		}
	};`
	if err := os.WriteFile(bundlePath, []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.RWMutex
	var r *pbssr.Renderer
	var cache *pbssr.ResponseCache
	var logBuf syncBuf

	reentrantObs := pbssr.CombineObservers(
		func(_ context.Context, ev pbssr.DecisionEvent) {
			mu.RLock()
			curR := r
			curCache := cache
			mu.RUnlock()
			if curR != nil {
				_ = curR.Stats()
				_ = curR.EffectiveConfig()
				_ = curR.Runtime().Revision()
			}
			if curCache != nil {
				_ = curCache.Stats()
			}
		},
		pbssr.NewSlogObserver(slog.New(slog.NewJSONHandler(&logBuf, nil))),
	)

	renderer := pbssr.New(pbssr.Config{
		Runtime: pbruntime.Config{
			Bundle:          pbruntime.BundleFile(bundlePath).WithDevReload(),
			PoolSize:        4,
			MaxConcurrent:   4,
			MaxRendersPerVM: 3,
		},
		Fetch: fetch.Config{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, "pong")
			}),
			AllowFetch: func(r *http.Request) bool { return r.URL.Path == "/api/ping" },
		},
		Observer: reentrantObs,
	})
	respCache := pbssr.NewResponseCache(renderer, pbssr.CacheConfig{
		TTL:                  50 * time.Millisecond,
		StaleWhileRevalidate: 200 * time.Millisecond,
	})

	mu.Lock()
	r = renderer
	cache = respCache
	mu.Unlock()

	h := pbssr.Handler(renderer, pbssr.HandlerOptions{
		Origin: "https://app.example",
		Cache:  respCache,
		Options: func(req *http.Request) (pbssr.FetchOptions, error) {
			if strings.HasPrefix(req.URL.Path, "/pub") {
				return pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}}, nil
			}
			return pbssr.FetchOptions{}, nil
		},
		Fallback: func(w http.ResponseWriter, _ *http.Request, _ error) {
			w.WriteHeader(http.StatusServiceUnavailable)
		},
	})

	var wg sync.WaitGroup
	paths := []string{"/pub/1", "/pub/2", "/sub", "/fail", "/priv"}
	for g := range 6 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 8 {
				p := paths[(id+i)%len(paths)]
				h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
				if i == 3 && id == 0 {
					respCache.Purge()
				}
			}
		}(g)
	}
	wg.Wait()

	if err := respCache.Close(); err != nil {
		t.Fatal(err)
	}
	if err := renderer.Close(); err != nil {
		t.Fatal(err)
	}
	if logBuf.String() == "" {
		t.Fatal("expected structured slog output during concurrent stress test")
	}
}

func TestObserverConfigComposition(t *testing.T) {
	var rootCap, runtimeCap, fetchCap decisionCapture

	// Nested Runtime.Observer and Fetch.Observer override flat Config.Observer without
	// dropping flat Fetch grants (Handler / AllowFetch).
	r := pbssr.New(pbssr.Config{
		Runtime: pbruntime.Config{
			Observer: runtimeCap.observe,
			Bundle: pbruntime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {
			async fetch() {
				const res = await fetch("/api/ping");
				return new Response(await res.text());
			}
		};`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			Observer: fetchCap.observe,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "pong")
			}),
			AllowFetch: func(r *http.Request) bool { return r.URL.Path == "/api/ping" },
		},
		Observer: rootCap.observe,
	})
	defer r.Close()

	res, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/", nil), pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch failed (flat grants should remain active when Fetch.Observer is set): %v", err)
	}
	_ = res.Body.Close()

	if !rootCap.has(pbssr.EventIsolationDecision, "fresh_vm", "auto") {
		t.Fatalf("root observer missed isolation_decision: %+v", rootCap.snapshot())
	}
	if rootCap.has(pbssr.EventLifecycle, "", "") || rootCap.has(pbssr.EventFetchDecision, "", "") {
		t.Fatalf("root observer should be overridden by nested observers: %+v", rootCap.snapshot())
	}
	if !runtimeCap.has(pbssr.EventLifecycle, "revision_published", "initial") {
		t.Fatalf("runtime observer missed lifecycle event: %+v", runtimeCap.snapshot())
	}
	if !fetchCap.has(pbssr.EventFetchDecision, "allowed", "policy_allowed") {
		t.Fatalf("fetch observer missed fetch_decision event: %+v", fetchCap.snapshot())
	}
}
