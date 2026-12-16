package pbssr_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
)

type siteTraceKey struct{}
type siteSecretKey struct{}

type siteContextCapture struct {
	mu       sync.Mutex
	contexts []context.Context
	events   []pbssr.DecisionEvent
}

func (c *siteContextCapture) observe(ctx context.Context, ev pbssr.DecisionEvent) {
	c.mu.Lock()
	c.contexts = append(c.contexts, ctx)
	c.events = append(c.events, ev)
	c.mu.Unlock()
}

func (c *siteContextCapture) snapshot() ([]context.Context, []pbssr.DecisionEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]context.Context(nil), c.contexts...), append([]pbssr.DecisionEvent(nil), c.events...)
}

type siteTraceHandler struct {
	mu    sync.Mutex
	lines []string
}

func (h *siteTraceHandler) Enabled(ctx context.Context, _ slog.Level) bool {
	return ctx != nil && ctx.Value(siteTraceKey{}) != nil
}

func (h *siteTraceHandler) Handle(ctx context.Context, record slog.Record) error {
	trace, _ := ctx.Value(siteTraceKey{}).(string)
	var parts []string
	record.Attrs(func(attr slog.Attr) bool {
		parts = append(parts, attr.Key+"="+attr.Value.String())
		return true
	})
	h.mu.Lock()
	h.lines = append(h.lines, trace+" "+strings.Join(parts, " "))
	h.mu.Unlock()
	return nil
}

func (h *siteTraceHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *siteTraceHandler) WithGroup(string) slog.Handler      { return h }

func (h *siteTraceHandler) snapshot() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.lines...)
}

func TestSiteObserverRequestContextCorrelation(t *testing.T) {
	bundle := `globalThis.__PB_SSR__ = {
		async fetch(req) {
			const u = new URL(req.url);
			if (u.pathname === "/sub") {
				const res = await fetch("/api/echo");
				return new Response("sub:" + res.status, { status: 200 });
			}
			if (u.pathname === "/boom") throw new Error("SENTINEL_SITE_JS_ERROR");
			return new Response("ok", { status: 200 });
		}
	};`
	files := fstest.MapFS{
		"index.html":              {Data: []byte("<html>SHELL</html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(bundle)},
	}
	var cap siteContextCapture
	handler := &siteTraceHandler{}
	obs := pbssr.CombineObservers(cap.observe, pbssr.NewSlogObserverWithLevel(slog.New(handler), slog.LevelInfo))
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicFS:        files,
		FallbackToShell: true,
		Observer:        obs,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("pong"))
		}),
		Renderer: pbssr.Config{
			Fetch: fetch.Config{
				AllowFetch: func(req *http.Request) bool {
					return req.Method == http.MethodGet && req.URL.Path == "/api/echo"
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })

	ctx := context.WithValue(context.Background(), siteTraceKey{}, "TRACE-SITE-1")
	ctx = context.WithValue(ctx, siteSecretKey{}, "SENTINEL_CONTEXT_SECRET_SITE")
	req := httptest.NewRequest(http.MethodGet, "https://app.example/sub?invite=SENTINEL_QUERY", nil)
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()
	site.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Body.String() != "sub:200" {
		t.Fatalf("sub render = %d %q", w.Code, w.Body.String())
	}

	boomReq := httptest.NewRequest(http.MethodGet, "https://app.example/boom", nil).WithContext(ctx)
	boomRec := httptest.NewRecorder()
	site.ServeHTTP(boomRec, boomReq)
	if boomRec.Code != http.StatusOK || boomRec.Body.String() != "<html>SHELL</html>" {
		t.Fatalf("fallback render = %d %q", boomRec.Code, boomRec.Body.String())
	}

	contexts, events := cap.snapshot()
	if len(events) == 0 {
		t.Fatal("expected observer events")
	}
	seenDomains := map[pbssr.DecisionEventKind]bool{}
	for i, ev := range events {
		if contexts[i] == nil {
			t.Fatalf("event %d received nil context: %+v", i, ev)
		}
		trace, _ := contexts[i].Value(siteTraceKey{}).(string)
		if trace != "TRACE-SITE-1" {
			t.Fatalf("event %d lost request trace context: %+v trace=%q", i, ev, trace)
		}
		seenDomains[ev.Event] = true
	}
	for _, domain := range []pbssr.DecisionEventKind{
		pbssr.EventIsolationDecision,
		pbssr.EventFetchDecision,
		pbssr.EventFallbackDecision,
		pbssr.EventLifecycle,
	} {
		if !seenDomains[domain] {
			t.Fatalf("missing event domain %q (seen=%v)", domain, seenDomains)
		}
	}
	lines := handler.snapshot()
	if len(lines) == 0 {
		t.Fatal("custom slog handler saw no request-context events")
	}
	for _, line := range lines {
		if !strings.HasPrefix(line, "TRACE-SITE-1 ") {
			t.Fatalf("custom slog handler lost trace correlation: %q", line)
		}
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	combined := string(rawEvents) + "\n" + strings.Join(lines, "\n")
	for _, sentinel := range []string{"SENTINEL_CONTEXT_SECRET_SITE", "SENTINEL_QUERY", "SENTINEL_SITE_JS_ERROR"} {
		if strings.Contains(combined, sentinel) {
			t.Fatalf("observer or slog leaked %q:\n%s", sentinel, combined)
		}
	}
}

func TestCacheObserverHitContextAndBackgroundLifecycleContext(t *testing.T) {
	files := fstest.MapFS{
		"index.html":              {Data: []byte("<html>SHELL</html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response("cached", { status: 200 }); } };`)},
	}
	var cap siteContextCapture
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicFS: files,
		Cache:    &pbssr.CacheConfig{TTL: time.Hour},
		Observer: cap.observe,
		Options: func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{
				Policy:          pbssr.RenderPolicy{Visibility: pbssr.Public},
				ContextIsPublic: true,
				CachePartition:  "ctx-test",
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Shutdown(context.Background()) })

	makeReq := func() *http.Request {
		ctx := context.WithValue(context.Background(), siteTraceKey{}, "TRACE-CACHE")
		ctx = context.WithValue(ctx, siteSecretKey{}, "SENTINEL_CONTEXT_SECRET_CACHE")
		return httptest.NewRequest(http.MethodGet, "https://app.example/", nil).WithContext(ctx)
	}
	for range 2 {
		w := httptest.NewRecorder()
		site.ServeHTTP(w, makeReq())
		if w.Code != http.StatusOK || w.Body.String() != "cached" {
			t.Fatalf("cache response = %d %q", w.Code, w.Body.String())
		}
	}
	contexts, events := cap.snapshot()
	sawHit := false
	for i, ev := range events {
		if contexts[i] == nil {
			t.Fatalf("cache event %d received nil context: %+v", i, ev)
		}
		if ev.Event == pbssr.EventCacheDecision && ev.Outcome == "hit" {
			sawHit = true
			if trace, _ := contexts[i].Value(siteTraceKey{}).(string); trace != "TRACE-CACHE" {
				t.Fatalf("cache hit lost request trace: %q", trace)
			}
		}
		if ev.Event == pbssr.EventFetchDecision {
			// Cache-owned miss/render work runs with a documented lifecycle
			// context that deliberately does not retain request values.
			if trace, _ := contexts[i].Value(siteTraceKey{}).(string); trace != "" {
				t.Fatalf("background cache render unexpectedly retained trace values: %q", trace)
			}
		}
	}
	if !sawHit {
		t.Fatal("expected cache hit event")
	}
	raw, _ := json.Marshal(events)
	if strings.Contains(string(raw), "SENTINEL_CONTEXT_SECRET_CACHE") {
		t.Fatalf("cache events leaked secret context value: %s", raw)
	}
}
