package pbssr

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func writeSiteFiles(t *testing.T, dir string, withManifest bool) {
	t.Helper()
	for _, sub := range []string{"server", "assets", "sub"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><html><body>SHELL<!--ssr--></body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "app.js"), []byte("console.log('hi')"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sw.js"), []byte("// sw"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.webmanifest"), []byte(`{"name":"app"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	entryRel := "server/entry-server.cjs"
	globalName := "__PB_SSR__"
	if withManifest {
		entryRel = "server/custom.cjs"
		globalName = "__CUSTOM_SSR__"
		manifest := `{"version":1,"entry":"` + entryRel + `","globalName":"` + globalName + `","template":"index.html"}`
		if err := os.WriteFile(filepath.Join(dir, BuildManifestPath), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bundle := `globalThis.` + globalName + ` = {
  fetch(request, ctx) {
    const u = new URL(request.url);
    if (u.pathname === '/err500') {
      return new Response('boom', { status: 500, headers: { 'content-type': 'text/html' } });
    }
    if (u.pathname === '/json200') {
      return new Response('{"ok":true}', { status: 200, headers: { 'content-type': 'application/json' } });
    }
    if (u.pathname === '/redirect') {
      return new Response(null, { status: 303, headers: { location: '/' } });
    }
    const ct = request.headers.get('content-type') || 'none';
    const html = (ctx && ctx.template ? ctx.template.replace('<!--ssr-->', 'SSR:' + u.origin + u.pathname + ':ct=' + ct) : 'no-tpl');
    return new Response(html, {
      status: 200,
      headers: {
        'content-type': 'text/html; charset=utf-8',
        'vary': 'Accept-Encoding',
        'cache-control': 'max-age=60',
      },
    });
  }
};`
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(entryRel)), []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(entryRel)+".map"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSitePublicDirRoutingCachingAndSecurity(t *testing.T) {
	dir := t.TempDir()
	writeSiteFiles(t, dir, true)

	site, err := NewSite(SiteConfig{
		PublicDir: dir,
		Origin:    "https://site.example",
		Cache:     &CacheConfig{TTL: time.Minute},
	})
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}
	defer site.Close()

	if site.Renderer() == nil || site.Cache() == nil {
		t.Fatal("expected non-nil Renderer and Cache")
	}

	// Blocked paths and subrequests.
	for _, blocked := range []string{"/server/custom.cjs", "/server/custom.cjs.map", "/api/x", "/_/admin", "/.vite/manifest.json", "/missing.css"} {
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, blocked, nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", blocked, w.Code)
		}
	}
	subReq := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(context.WithValue(t.Context(), subrequestContextKey{}, true))
	wSub := httptest.NewRecorder()
	site.ServeHTTP(wSub, subReq)
	if wSub.Code != http.StatusNotFound {
		t.Fatalf("subrequest = %d, want 404", wSub.Code)
	}

	// Static files & Cache-Control headers.
	for path, wantCC := range map[string]string{
		"/index.html":           "no-cache",
		"/sw.js":                "no-cache",
		"/manifest.webmanifest": "no-cache",
		"/assets/app.js":        "public, max-age=31536000, immutable",
	} {
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, w.Code)
		}
		if got := w.Header().Get("Cache-Control"); got != wantCC {
			t.Fatalf("GET %s Cache-Control = %q, want %q", path, got, wantCC)
		}
	}

	// Directory path (/sub) is not treated as static; routes to SSR.
	wDir := httptest.NewRecorder()
	reqDir := httptest.NewRequest(http.MethodGet, "/sub", nil)
	reqDir.Header.Set("Content-Type", "application/json")
	site.ServeHTTP(wDir, reqDir)
	if wDir.Code != http.StatusOK || !strings.Contains(wDir.Body.String(), "SSR:https://site.example/sub:ct=none") {
		t.Fatalf("GET /sub = %d %q (expected SSR with GET Content-Type stripped)", wDir.Code, wDir.Body.String())
	}

	// Default disallows POST unless AllowMethods includes it.
	wPost := httptest.NewRecorder()
	site.ServeHTTP(wPost, httptest.NewRequest(http.MethodPost, "/sub", nil))
	if wPost.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /sub = %d, want 405", wPost.Code)
	}

	// Fallback on 500 and non-HTML 200 to ServeShell (Cache-Control: no-store).
	for _, path := range []string{"/err500", "/json200"} {
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "SHELL") || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("fallback %s = %d %q cc=%q", path, w.Code, w.Body.String(), w.Header().Get("Cache-Control"))
		}
	}

	// Redirect 303 should pass through without triggering non-HTML fallback.
	wRedir := httptest.NewRecorder()
	site.ServeHTTP(wRedir, httptest.NewRequest(http.MethodGet, "/redirect", nil))
	if wRedir.Code != http.StatusSeeOther || wRedir.Header().Get("Location") != "/" {
		t.Fatalf("redirect = %d loc=%q", wRedir.Code, wRedir.Header().Get("Location"))
	}
}

func TestSitePublicFSNeverSetsBuildDirAndPreservesHeaders(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":             {Data: []byte("<html><!--ssr--></html>")},
		"server/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = { fetch: (req, ctx) => new Response(ctx.template.replace('<!--ssr-->', req.headers.get('content-type') || 'none'), { status: 200, headers: { 'content-type': 'text/html', 'vary': 'Accept-Encoding', 'cache-control': 'max-age=60' } }) };`)},
	}

	site, err := NewSite(SiteConfig{
		PublicDir:    "/should/not/be/used",
		PublicFS:     fsys,
		Dev:          true, // Cache disabled in Dev, FixedBundle still true because PublicFS != nil.
		AllowMethods: []string{http.MethodGet, http.MethodPost},
	})
	if err != nil {
		t.Fatalf("NewSite(PublicFS): %v", err)
	}
	defer site.Close()

	if site.Renderer().cfg.BuildDir != "" {
		t.Fatalf("BuildDir = %q, want empty when PublicFS is set", site.Renderer().cfg.BuildDir)
	}
	if !site.Renderer().cfg.FixedBundle {
		t.Fatal("FixedBundle = false, want true when PublicFS != nil")
	}
	if site.Cache() != nil {
		t.Fatal("Cache should be nil in Dev mode")
	}

	// ServePage preserves pre-set Vary and Cache-Control and forwards Content-Type on POST.
	w := httptest.NewRecorder()
	w.Header().Add("Vary", "Origin")
	w.Header().Set("Cache-Control", "private, no-cache")
	req := httptest.NewRequest(http.MethodPost, "/submit", strings.NewReader("a=1"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := site.ServePage(w, req, FetchOptions{}); err != nil {
		t.Fatalf("ServePage: %v", err)
	}
	if w.Body.String() != "<html>application/x-www-form-urlencoded</html>" {
		t.Fatalf("body = %q", w.Body.String())
	}
	if gotCC := w.Header().Get("Cache-Control"); gotCC != "private, no-cache" {
		t.Fatalf("Cache-Control = %q, want private, no-cache", gotCC)
	}
	if vary := strings.Join(w.Header().Values("Vary"), ","); !strings.Contains(vary, "Origin") || !strings.Contains(vary, "Accept-Encoding") {
		t.Fatalf("Vary = %q, want both Origin and Accept-Encoding", vary)
	}
}

func TestSiteDevReloadsTemplateAndAllowMissingBuild(t *testing.T) {
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	siteMissing, err := NewSite(SiteConfig{
		PublicDir:         missingDir,
		AllowMissingBuild: true,
	})
	if err != nil {
		t.Fatalf("AllowMissingBuild: %v", err)
	}
	defer siteMissing.Close()

	w := httptest.NewRecorder()
	siteMissing.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing build GET / = %d, want 503", w.Code)
	}

	// Dev mode reloads index.html from disk.
	dir := t.TempDir()
	writeSiteFiles(t, dir, false)
	siteDev, err := NewSite(SiteConfig{PublicDir: dir, Dev: true})
	if err != nil {
		t.Fatalf("NewSite(Dev): %v", err)
	}
	defer siteDev.Close()

	tpl1, err := siteDev.Template()
	if err != nil || !strings.Contains(tpl1, "SHELL") {
		t.Fatalf("Template 1 = %q, %v", tpl1, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>UPDATED<!--ssr--></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	tpl2, err := siteDev.Template()
	if err != nil || !strings.Contains(tpl2, "UPDATED") {
		t.Fatalf("Template 2 = %q, %v", tpl2, err)
	}
}
