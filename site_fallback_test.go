package pbssr

import (
	"errors"
	"github.com/nedpals/playground/pbssr/runtime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const fallbackTestBundle = `globalThis.__PB_SSR__ = { fetch(req) {
  switch (new URL(req.url).pathname) {
    case '/throw': throw new Error('internal detail');
    case '/stream-empty':
    case '/stream-partial':
      const partial = new URL(req.url).pathname === '/stream-partial';
      return new Response(new ReadableStream({
        start(c) {
          if (partial) c.enqueue('first');
          else c.error(new Error('fixture stream failure'));
        },
        pull(c) { c.error(new Error('fixture stream failure')); }
      }), { status: 202 });
    case '/unavailable': return new Response('upstream unavailable', { status: 503, headers: { 'Retry-After': '60' } });
    case '/json': return new Response('{"page":true}', { headers: { 'Content-Type': 'application/json' } });
    case '/denied': return new Response('denied', { status: 403, headers: { 'Content-Type': 'text/plain' } });
    case '/redirect': return Response.redirect('https://example.test/login', 303);
    case '/empty': return new Response(null, { status: 204, headers: { 'Content-Type': 'application/json' } });
  }
}};`

func TestSiteStreamFailureCommitBoundary(t *testing.T) {
	var observed []error
	site, err := NewSite(SiteConfig{
		Stream:          true,
		FallbackToShell: true,
		PublicFS:        fstest.MapFS{"index.html": {Data: []byte("shell marker")}},
		Renderer: Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(fallbackTestBundle)).WithDevReload(),
			},
		},
		OnError: func(_ *http.Request, err error) { observed = append(observed, err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })
	for _, tc := range []struct {
		path, body, detail string
		status             int
		flushed            bool
	}{
		{"/throw", "shell marker", "internal detail", http.StatusOK, false},
		{"/stream-empty", "", "fixture stream failure", http.StatusAccepted, false},
		{"/stream-partial", "first", "fixture stream failure", http.StatusAccepted, true},
	} {
		t.Run(tc.path, func(t *testing.T) {
			observed = nil
			w := httptest.NewRecorder()
			site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if w.Code != tc.status || w.Body.String() != tc.body || w.Flushed != tc.flushed {
				t.Fatalf("response = %d %q, flushed=%t", w.Code, w.Body.String(), w.Flushed)
			}
			if len(observed) != 1 || !strings.Contains(observed[0].Error(), tc.detail) {
				t.Fatalf("OnError = %v, want one error containing %q", observed, tc.detail)
			}
		})
	}
}

func TestSiteDefaultPreservesSSRResponses(t *testing.T) {
	site, err := NewSite(SiteConfig{
		PublicFS: fstest.MapFS{"index.html": {Data: []byte("shell marker")}},
		Renderer: Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(fallbackTestBundle)).WithDevReload(),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })

	for _, tc := range []struct {
		path, body string
		status     int
	}{
		{"/throw", "Internal Server Error\n", 500},
		{"/unavailable", "upstream unavailable", 503},
		{"/json", `{"page":true}`, 200},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if w.Code != tc.status || w.Body.String() != tc.body {
				t.Fatalf("got %d %q, want %d %q", w.Code, w.Body.String(), tc.status, tc.body)
			}
		})
	}
}

func TestSiteExplicitFallbackPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, body   string
		shell, statuses, callback  bool
		wantStatus, fallbackStatus int
	}{
		{name: "render shell only", method: "GET", path: "/throw", body: "shell marker", shell: true, wantStatus: 200},
		{name: "render shell does not select statuses", method: "GET", path: "/unavailable", body: "upstream unavailable", shell: true, wantStatus: 503},
		{name: "status flag alone forwards the response", method: "GET", path: "/unavailable", body: "upstream unavailable", statuses: true, wantStatus: 503},
		{name: "callback receives render error and takes precedence", method: "GET", path: "/throw", body: "callback", shell: true, callback: true, wantStatus: 502},
		{name: "callback alone forwards 5xx", method: "GET", path: "/unavailable", body: "upstream unavailable", callback: true, wantStatus: 503},
		{name: "callback receives status error", method: "GET", path: "/unavailable", body: "callback", shell: true, statuses: true, callback: true, wantStatus: 502, fallbackStatus: 503},
		{name: "HEAD JSON passes through", method: "HEAD", path: "/json", shell: true, statuses: true, wantStatus: 200},
		{name: "POST render error keeps status", method: "POST", path: "/throw", body: "Internal Server Error\n", shell: true, statuses: true, wantStatus: 500},
		{name: "denial keeps status", method: "GET", path: "/denied", body: "denied", shell: true, statuses: true, callback: true, wantStatus: 403},
		{name: "redirect keeps status", method: "GET", path: "/redirect", shell: true, statuses: true, callback: true, wantStatus: 303},
		{name: "no content keeps status", method: "GET", path: "/empty", shell: true, statuses: true, callback: true, wantStatus: 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := SiteConfig{
				PublicFS: fstest.MapFS{"index.html": {Data: []byte("shell marker")}},
				Renderer: Config{
					Runtime: runtime.Config{
						Bundle: runtime.BundleBytes("", []byte(fallbackTestBundle)).WithDevReload(),
					},
				},
				AllowMethods:    []string{"GET", "HEAD", "POST"},
				FallbackToShell: tc.shell, FallbackOn5xx: tc.statuses,
			}
			if tc.callback {
				cfg.Fallback = func(w http.ResponseWriter, _ *http.Request, err error) {
					var statusErr *PageStatusError
					if errors.As(err, &statusErr) {
						if statusErr.StatusCode != tc.fallbackStatus {
							t.Errorf("unexpected fallback status %d", statusErr.StatusCode)
						}
					} else if tc.fallbackStatus != 0 || !strings.Contains(err.Error(), "internal detail") {
						t.Errorf("unexpected fallback error %v", err)
					}
					w.WriteHeader(http.StatusBadGateway)
					_, _ = w.Write([]byte("callback"))
				}
			}
			site, err := NewSite(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = site.Close() })
			w := httptest.NewRecorder()
			site.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != tc.wantStatus || w.Body.String() != tc.body {
				t.Fatalf("got %d %q, want %d %q", w.Code, w.Body.String(), tc.wantStatus, tc.body)
			}
			if tc.path == "/redirect" && w.Header().Get("Location") != "https://example.test/login" {
				t.Fatalf("Location = %q", w.Header().Get("Location"))
			}
			if tc.method == "HEAD" && (w.Header().Get("Content-Length") != "13" || w.Header().Get("Cache-Control") != "private, no-store" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json")) {
				t.Fatalf("HEAD JSON headers = %v", w.Header())
			}
		})
	}
}

func TestSiteStatusFallbackWithoutShellPreservesResponse(t *testing.T) {
	site, err := NewSite(SiteConfig{
		Dev: true,
		PublicFS: fstest.MapFS{
			"server/ssr/pbssr-manifest.json": {Data: []byte(`{"version":2,"kind":"ssr","entry":"server/entry-server.cjs","global":"__PB_SSR__","template":"server/template.html"}`)},
			"server/template.html":       {Data: []byte("template marker")},
		},
		Renderer: Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(fallbackTestBundle)).WithDevReload(),
			},
		},
		FallbackToShell: true, FallbackOn5xx: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })
	w := httptest.NewRecorder()
	site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/unavailable", nil))
	if w.Code != 503 || w.Body.String() != "upstream unavailable" || w.Header().Get("Retry-After") != "60" || w.Header().Get("X-PBSSR-Fallback") != "" {
		t.Fatalf("got %d %q, headers %v", w.Code, w.Body.String(), w.Header())
	}

	w = httptest.NewRecorder()
	if err := site.ServeShell(w, http.StatusAccepted); err != nil || w.Code != http.StatusAccepted || w.Body.String() != "template marker" {
		t.Fatalf("direct ServeShell got %d %q, error %v", w.Code, w.Body.String(), err)
	}
}

func TestTryServeFallbackShellRejectsCommittedResponse(t *testing.T) {
	site, err := NewSite(SiteConfig{
		PublicFS:        fstest.MapFS{"index.html": {Data: []byte("shell marker")}},
		FallbackToShell: true, Dev: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })
	rec := httptest.NewRecorder()
	w := &responseTracker{ResponseWriter: rec}
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte("already committed"))
	handled, err := site.TryServeFallbackShell(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if handled || !errors.Is(err, errResponseCommitted) || rec.Code != http.StatusAccepted || rec.Body.String() != "already committed" || rec.Header().Get("X-PBSSR-Fallback") != "" {
		t.Fatalf("handled=%v err=%v, response=%d %q %v", handled, err, rec.Code, rec.Body.String(), rec.Header())
	}
}
