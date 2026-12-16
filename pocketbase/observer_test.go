package pocketbase_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/nedpals/playground/pbssr/runtime"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/router"
)

type pbSyncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *pbSyncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *pbSyncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type pbEventCapture struct {
	mu     sync.Mutex
	events []pbssr.DecisionEvent
}

func (c *pbEventCapture) observe(_ context.Context, ev pbssr.DecisionEvent) {
	c.mu.Lock()
	c.events = append(c.events, ev)
	c.mu.Unlock()
}

func (c *pbEventCapture) snapshot() []pbssr.DecisionEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]pbssr.DecisionEvent, len(c.events))
	copy(out, c.events)
	return out
}

func (c *pbEventCapture) has(kind pbssr.DecisionEventKind, outcome, reason string) bool {
	for _, ev := range c.snapshot() {
		if ev.Event == kind && ev.Outcome == outcome && (reason == "" || ev.Reason == reason) {
			return true
		}
	}
	return false
}

func TestPocketBaseObserverFallbackAndRedaction(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	app.Settings().Meta.AppURL = ""

	proxy, err := pbssr.NewTrustedProxyPolicy(
		[]netip.Addr{netip.MustParseAddr("192.0.2.10")},
		[]string{"https://app.example"},
	)
	if err != nil {
		t.Fatal(err)
	}

	var cap pbEventCapture
	var logBuf pbSyncBuf
	obs := pbssr.CombineObservers(cap.observe, pbssr.NewSlogObserver(slog.New(slog.NewJSONHandler(&logBuf, nil))))

	bundle := []byte(`globalThis.__PB_SSR__ = {
		async fetch(req, ctx) {
			const u = new URL(req.url);
			if (u.pathname === "/boom") throw new Error("SENTINEL_PB_JS_ERR:" + JSON.stringify(ctx));
			if (u.pathname === "/status502") return new Response("bad", { status: 502 });
			if (u.pathname === "/streamfail") {
				const s = new ReadableStream({
					start(ctrl) {
						ctrl.enqueue(new TextEncoder().encode("CHUNK:"));
						ctrl.error(new Error("SENTINEL_PB_STREAM_ERR"));
					}
				});
				return new Response(s, { status: 200, headers: { "Content-Type": "text/html" } });
			}
			return new Response("<html>ok</html>", { status: 200, headers: { "Content-Type": "text/html" } });
		}
	};`)

	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicFS: fstest.MapFS{
			"index.html":              {Data: []byte("<html>PB_SHELL</html>")},
			"server/ssr/entry-server.cjs": {Data: bundle},
		},
		FallbackToShell: true,
		Cache:           &pbssr.CacheConfig{TTL: time.Minute},
		Renderer: pbssr.Config{
			TrustedProxy: proxy,
		},
		Handler: pbadapter.HandlerOptions{
			FallbackOn5xx: true,
			Options: func(re *core.RequestEvent) (pbssr.FetchOptions, error) {
				switch re.Request.URL.Path {
				case "/forbidden":
					return pbssr.FetchOptions{}, router.NewForbiddenError("SENTINEL_FORBIDDEN_MSG", nil)
				case "/optfail":
					return pbssr.FetchOptions{}, errors.New("SENTINEL_OPT_ERR")
				case "/badproxy":
					return pbssr.FetchOptions{}, nil
				case "/public":
					return pbssr.FetchOptions{
						Origin: "https://app.example",
						Policy: pbssr.RenderPolicy{Visibility: pbssr.Public},
					}, nil
				default:
					return pbssr.FetchOptions{
						Origin:  "https://app.example",
						Context: map[string]any{"secret": "SENTINEL_PB_BOOTSTRAP"},
					}, nil
				}
			},
		},
		Observer: obs,
	})

	mux := buildTestMux(t, app)

	// 1. Public cache miss + hit
	mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/public?invite_token=SENTINEL_PB_INVITE", nil))
	mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/public?invite_token=SENTINEL_PB_INVITE", nil))
	if !cap.has(pbssr.EventCacheDecision, "miss", "not_found") || !cap.has(pbssr.EventCacheDecision, "hit", "fresh") {
		t.Fatalf("missing cache miss/hit in pocketbase site: %+v", cap.snapshot())
	}

	// 2. Render error -> explicit_shell fallback
	boomReq := httptest.NewRequest(http.MethodGet, "/boom?invite_token=SENTINEL_PB_INVITE2", nil)
	boomReq.Header.Set("Cookie", "pb_auth=SENTINEL_PB_COOKIE")
	boomReq.Header.Set("Authorization", "Bearer SENTINEL_PB_AUTH")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, boomReq)
	if w.Code != http.StatusOK || w.Body.String() != "<html>PB_SHELL</html>" {
		t.Fatalf("expected shell fallback, got %d %q", w.Code, w.Body.String())
	}
	if !cap.has(pbssr.EventFallbackDecision, "served", "explicit_shell") {
		t.Fatalf("missing served/explicit_shell: %+v", cap.snapshot())
	}

	// 3. 5xx response -> explicit_shell fallback
	w502 := httptest.NewRecorder()
	mux.ServeHTTP(w502, httptest.NewRequest(http.MethodGet, "/status502", nil))
	if w502.Code != http.StatusOK || w502.Body.String() != "<html>PB_SHELL</html>" {
		t.Fatalf("expected 502 shell fallback, got %d %q", w502.Code, w502.Body.String())
	}

	// 4. Options 403 -> denied/privacy_denied
	mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/forbidden", nil))
	if !cap.has(pbssr.EventFallbackDecision, "denied", "privacy_denied") {
		t.Fatalf("missing denied/privacy_denied: %+v", cap.snapshot())
	}

	// 5. Options generic error -> denied/options_error
	mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/optfail", nil))
	if !cap.has(pbssr.EventFallbackDecision, "denied", "options_error") {
		t.Fatalf("missing denied/options_error: %+v", cap.snapshot())
	}

	// 6. Invalid proxy origin -> denied/invalid_proxy_origin
	badProxyReq := httptest.NewRequest(http.MethodGet, "/badproxy", nil)
	badProxyReq.RemoteAddr = "192.0.2.10:4444"
	badProxyReq.Header.Set("X-Forwarded-Host", "evil.example")
	badProxyReq.Header.Set("X-Forwarded-Proto", "https")
	mux.ServeHTTP(httptest.NewRecorder(), badProxyReq)
	if !cap.has(pbssr.EventFallbackDecision, "denied", "invalid_proxy_origin") {
		t.Fatalf("missing denied/invalid_proxy_origin: %+v", cap.snapshot())
	}

	// 7. Handler directly: stream post-commit -> skipped/headers_committed, and no_fallback
	renderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", bundle).WithDevReload(),
		},
		Observer: obs,
	})
	defer renderer.Close()

	streamHandler := pbadapter.Handler(renderer, pbadapter.HandlerOptions{Stream: true})
	streamRec := httptest.NewRecorder()
	streamRe := &core.RequestEvent{
		Event: router.Event{
			Request:  httptest.NewRequest(http.MethodGet, "/streamfail", nil),
			Response: streamRec,
		},
	}
	_ = streamHandler(streamRe)
	if !cap.has(pbssr.EventFallbackDecision, "skipped", "headers_committed") {
		t.Fatalf("missing skipped/headers_committed: %+v", cap.snapshot())
	}

	noFBHandler := pbadapter.Handler(renderer, pbadapter.HandlerOptions{})
	noFBRe := &core.RequestEvent{
		Event: router.Event{
			Request:  httptest.NewRequest(http.MethodGet, "/boom", nil),
			Response: httptest.NewRecorder(),
		},
	}
	_ = noFBHandler(noFBRe)
	if !cap.has(pbssr.EventFallbackDecision, "skipped", "no_fallback") {
		t.Fatalf("missing skipped/no_fallback: %+v", cap.snapshot())
	}

	// Strict redaction across both captured events and slog JSON output
	eventsJSON, err := json.Marshal(cap.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	combined := string(eventsJSON) + "\n" + logBuf.String()
	for _, sentinel := range []string{
		"SENTINEL_PB_JS_ERR",
		"SENTINEL_PB_STREAM_ERR",
		"SENTINEL_FORBIDDEN_MSG",
		"SENTINEL_OPT_ERR",
		"SENTINEL_PB_BOOTSTRAP",
		"SENTINEL_PB_INVITE",
		"SENTINEL_PB_INVITE2",
		"SENTINEL_PB_COOKIE",
		"SENTINEL_PB_AUTH",
	} {
		if strings.Contains(combined, sentinel) {
			t.Fatalf("pocketbase observer or slog leaked %q:\n%s", sentinel, combined)
		}
	}
}
