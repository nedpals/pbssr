package pbssr

import (
	"bytes"
	"errors"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func writeSiteFiles(t *testing.T, dir string, withManifest bool) {
	t.Helper()
	for _, sub := range []string{"server", "server/ssr", "client/assets", "client/sub"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{
		"client/index.html":           "<!doctype html><html><body>SHELL<!--ssr--></body></html>",
		"client/assets/app.js":        "console.log('hi')",
		"client/sw.js":                "// sw",
		"client/manifest.webmanifest": `{"name":"app"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	entryRel := "server/ssr/entry-server.cjs"
	globalName := "__PB_SSR__"
	if withManifest {
		entryRel = "server/ssr/custom.cjs"
		globalName = "__CUSTOM_SSR__"
	}
	manifest := `{"version":2,"kind":"ssr","entry":"` + entryRel + `","global":"` + globalName + `","template":"client/index.html","clientDir":"client"}`
	if err := writeTestBuildManifest(t, dir, []byte(manifest)); err != nil {
		t.Fatal(err)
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
		PublicDir:       dir,
		Origin:          "https://site.example",
		Cache:           &CacheConfig{TTL: time.Minute},
		FallbackToShell: true,
		FallbackOn5xx:   true,
	})
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}
	defer site.Close()

	if site.Renderer() == nil || site.Cache() == nil {
		t.Fatal("expected non-nil Renderer and Cache")
	}

	// Blocked paths and subrequests.
	for _, blocked := range []string{"/server/ssr/custom.cjs", "/server/ssr/custom.cjs.map", "/api/x", "/_/admin", "/.vite/manifest.json", "/missing.css"} {
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, blocked, nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", blocked, w.Code)
		}
	}
	subProbe := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = { async fetch() { const r = await globalThis.fetch('/'); return new Response(String(r.status), { status: 200 }); } };`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			Handler:    site,
			AllowFetch: allowFixtureRoutes("GET /"),
		},
	})
	defer subProbe.Close()
	subRes, err := subProbe.Fetch(httptest.NewRequest(http.MethodGet, "/probe", nil), FetchOptions{})
	if err != nil {
		t.Fatalf("subrequest probe failed: %v", err)
	}
	subBody, _ := io.ReadAll(subRes.Body)
	_ = subRes.Body.Close()
	if string(subBody) != "404" {
		t.Fatalf("subrequest = %q, want 404", string(subBody))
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

	// Fallback on 500 to ServeShell (Cache-Control: no-store); non-HTML 2xx passes through.
	w500 := httptest.NewRecorder()
	site.ServeHTTP(w500, httptest.NewRequest(http.MethodGet, "/err500", nil))
	if w500.Code != http.StatusOK || !strings.Contains(w500.Body.String(), "SHELL") || w500.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("fallback /err500 = %d %q cc=%q", w500.Code, w500.Body.String(), w500.Header().Get("Cache-Control"))
	}
	wJSON := httptest.NewRecorder()
	site.ServeHTTP(wJSON, httptest.NewRequest(http.MethodGet, "/json200", nil))
	if wJSON.Code != http.StatusOK || wJSON.Body.String() != `{"ok":true}` || wJSON.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("passthrough /json200 = %d %q ct=%q", wJSON.Code, wJSON.Body.String(), wJSON.Header().Get("Content-Type"))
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
		"index.html":                  {Data: []byte("<html><!--ssr--></html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = { fetch: (req, ctx) => new Response(ctx.template.replace('<!--ssr-->', req.headers.get('content-type') || 'none'), { status: 200, headers: { 'content-type': 'text/html', 'vary': 'Accept-Encoding', 'cache-control': 'max-age=60' } }) };`)},
	}

	site, err := NewSite(SiteConfig{
		PublicDir:    "/should/not/be/used",
		PublicFS:     fsys,
		Dev:          true, // Cache is disabled in Dev mode.
		AllowMethods: []string{http.MethodGet, http.MethodPost},
	})
	if err != nil {
		t.Fatalf("NewSite(PublicFS): %v", err)
	}
	defer site.Close()

	if got := site.Renderer().cfg.Runtime.Bundle.FSPath(); got != "server/ssr/entry-server.cjs" {
		t.Fatalf("unexpected embedded source %q", got)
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
	if gotCC := w.Header().Get("Cache-Control"); gotCC != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want private, no-store", gotCC)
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
	if err := os.WriteFile(filepath.Join(dir, "client", "index.html"), []byte("<html>UPDATED<!--ssr--></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	tpl2, err := siteDev.Template()
	if err != nil || !strings.Contains(tpl2, "UPDATED") {
		t.Fatalf("Template 2 = %q, %v", tpl2, err)
	}
}

func TestSiteSplitClientDirIsolationAndWarmup(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"client/assets", "server", "server/ssr"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "client", "index.html"), []byte("<html><body>CLIENT_SHELL<!--ssr--></body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "client", "assets", "main.js"), []byte("console.log('split')"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server", "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"version":2,"kind":"ssr","entry":"server/app.cjs","global":"__SPLIT_SSR__","template":"client/index.html","clientDir":"client"}`
	if err := writeTestBuildManifest(t, dir, []byte(manifest)); err != nil {
		t.Fatal(err)
	}
	bundle := `globalThis.__SPLIT_SSR__ = {
  fetch(req, ctx) {
    const u = new URL(req.url);
    if (u.pathname === '/err500') {
      return new Response('err', { status: 500, headers: { 'content-type': 'text/html' } });
    }
    return new Response(ctx.template.replace('<!--ssr-->', 'SPLIT:' + u.pathname), {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' },
    });
  }
};`
	if err := os.WriteFile(filepath.Join(dir, "server", "app.cjs"), []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}

	site, err := NewSite(SiteConfig{
		PublicDir: dir,
		Renderer: Config{
			Runtime: runtime.Config{
				Execution: runtime.PoolConfig{MaxIdle: 2, Warmup: 2},
			},
		},
		FallbackToShell: true,
		FallbackOn5xx:   true,
	})
	if err != nil {
		t.Fatalf("NewSite(split): %v", err)
	}
	defer site.Close()

	// Warmup pre-initialized 2 VMs.
	if st := site.Renderer().Stats(); st.IdleVMs != 2 {
		t.Fatalf("Warmup idle VMs = %d, want 2", st.IdleVMs)
	}

	// StaticFS is physically isolated to client/.
	if _, err := fs.Stat(site.StaticFS(), "index.html"); err != nil {
		t.Fatalf("StaticFS index.html: %v", err)
	}
	if _, err := fs.Stat(site.StaticFS(), "server/app.cjs"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("StaticFS exposed server/app.cjs: %v", err)
	}
	if _, err := fs.Stat(site.StaticFS(), "server/secret.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("StaticFS exposed server/secret.txt: %v", err)
	}

	// /index.html serves client/index.html, /assets/main.js serves client/assets/main.js, /server/... is 404.
	wIdx := httptest.NewRecorder()
	site.ServeHTTP(wIdx, httptest.NewRequest(http.MethodGet, "/index.html", nil))
	if wIdx.Code != http.StatusOK || !strings.Contains(wIdx.Body.String(), "CLIENT_SHELL") {
		t.Fatalf("/index.html = %d %q", wIdx.Code, wIdx.Body.String())
	}
	wAsset := httptest.NewRecorder()
	site.ServeHTTP(wAsset, httptest.NewRequest(http.MethodGet, "/assets/main.js", nil))
	if wAsset.Code != http.StatusOK || wAsset.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("/assets/main.js = %d cc=%q", wAsset.Code, wAsset.Header().Get("Cache-Control"))
	}
	wSrv := httptest.NewRecorder()
	site.ServeHTTP(wSrv, httptest.NewRequest(http.MethodGet, "/server/secret.txt", nil))
	if wSrv.Code != http.StatusNotFound {
		t.Fatalf("/server/secret.txt = %d, want 404", wSrv.Code)
	}

	// SSR receives client/index.html template.
	wSSR := httptest.NewRecorder()
	site.ServeHTTP(wSSR, httptest.NewRequest(http.MethodGet, "/about", nil))
	if wSSR.Code != http.StatusOK || !strings.Contains(wSSR.Body.String(), "CLIENT_SHELLSPLIT:/about") {
		t.Fatalf("SSR /about = %d %q", wSSR.Code, wSSR.Body.String())
	}

	// Fallback serves client/index.html shell.
	wFB := httptest.NewRecorder()
	site.ServeHTTP(wFB, httptest.NewRequest(http.MethodGet, "/err500", nil))
	if wFB.Code != http.StatusOK || !strings.Contains(wFB.Body.String(), "CLIENT_SHELL") {
		t.Fatalf("fallback /err500 = %d %q", wFB.Code, wFB.Body.String())
	}

	// Warmup with AllowMissingBuild ignores missing bundle cleanly.
	missingSite, err := NewSite(SiteConfig{
		PublicDir:         filepath.Join(dir, "client"), // has index.html, no server/ssr/entry-server.cjs
		AllowMissingBuild: true,
		Renderer:          Config{Execution: PoolConfig{Warmup: 1}},
	})
	if err != nil {
		t.Fatalf("NewSite(AllowMissingBuild, Warmup): %v", err)
	}
	defer missingSite.Close()
}

func TestSiteHandlerPrecedence(t *testing.T) {
	files := fstest.MapFS{
		"index.html": {Data: []byte(`<!doctype html><html><body>SHELL</body></html>`)},
		"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = {
			async fetch(req) {
				const res = await fetch('/api/ping');
				return new Response(await res.text(), { headers: { 'content-type': 'text/html' } });
			}
		};`)},
	}

	siteHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("from-site-handler"))
	})
	rendererHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("from-renderer-handler"))
	})

	// 1. SiteConfig.Handler populates Renderer.Handler when Renderer.Handler is nil.
	s1, err := NewSite(SiteConfig{
		PublicFS: files,
		Origin:   "https://example.test",
		Handler:  siteHandler,
		Renderer: Config{
			Fetch: fetch.Config{
				AllowFetch: allowFixtureRoutes("GET /api/ping"),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()

	w1 := httptest.NewRecorder()
	s1.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/", nil))
	if w1.Code != http.StatusOK || w1.Body.String() != "from-site-handler" {
		t.Fatalf("SiteConfig.Handler: %d %q", w1.Code, w1.Body.String())
	}

	// 2. Renderer.Handler takes precedence over SiteConfig.Handler.
	s2, err := NewSite(SiteConfig{
		PublicFS: files,
		Origin:   "https://example.test",
		Handler:  siteHandler,
		Renderer: Config{
			Fetch: fetch.Config{
				Handler:    rendererHandler,
				AllowFetch: allowFixtureRoutes("GET /api/ping"),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()

	w2 := httptest.NewRecorder()
	s2.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/", nil))
	if w2.Code != http.StatusOK || w2.Body.String() != "from-renderer-handler" {
		t.Fatalf("Renderer.Handler precedence: %d %q", w2.Code, w2.Body.String())
	}
}

func TestSiteStreamingAndFallback(t *testing.T) {
	files := fstest.MapFS{
		"index.html": {Data: []byte(`<!doctype html><html><body>SHELL_FALLBACK</body></html>`)},
		"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = {
			fetch(req) {
				const u = new URL(req.url);
				if (u.pathname === '/fail-before') {
					throw new Error('boom before commit');
				}
				if (u.pathname === '/fail-after') {
					let sent = false;
					const stream = new ReadableStream({
						pull(controller) {
							if (!sent) {
								sent = true;
								controller.enqueue(new TextEncoder().encode('PARTIAL:'));
								return;
							}
							controller.error(new Error('boom after commit'));
						}
					});
					return new Response(stream, { status: 200, headers: { 'content-type': 'text/html' } });
				}
				const stream = new ReadableStream({
					start(controller) {
						controller.enqueue(new TextEncoder().encode('chunk1-'));
						controller.enqueue(new TextEncoder().encode('chunk2'));
						controller.close();
					}
				});
				return new Response(stream, { status: u.pathname === '/unavailable' ? 503 : 200, headers: { 'content-type': 'text/html' } });
			}
		};`)},
	}

	var mu sync.Mutex
	var observed []error
	site, err := NewSite(SiteConfig{
		PublicFS:        files,
		Stream:          true,
		Cache:           &CacheConfig{TTL: time.Minute},
		FallbackToShell: true,
		FallbackOn5xx:   true,
		OnError: func(_ *http.Request, err error) {
			mu.Lock()
			observed = append(observed, err)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()

	// Successful stream.
	wOK := httptest.NewRecorder()
	site.ServeHTTP(wOK, httptest.NewRequest(http.MethodGet, "/", nil))
	if wOK.Code != http.StatusOK || wOK.Body.String() != "chunk1-chunk2" {
		t.Fatalf("stream OK: %d %q", wOK.Code, wOK.Body.String())
	}
	wStatus := httptest.NewRecorder()
	site.ServeHTTP(wStatus, httptest.NewRequest(http.MethodGet, "/unavailable", nil))
	if wStatus.Code != http.StatusServiceUnavailable || wStatus.Body.String() != "chunk1-chunk2" {
		t.Fatalf("stream 503: %d %q", wStatus.Code, wStatus.Body.String())
	}

	// Error before headers commit invokes fallback/shell.
	wBefore := httptest.NewRecorder()
	site.ServeHTTP(wBefore, httptest.NewRequest(http.MethodGet, "/fail-before", nil))
	if wBefore.Code != http.StatusOK || !strings.Contains(wBefore.Body.String(), "SHELL_FALLBACK") {
		t.Fatalf("fail-before: %d %q", wBefore.Code, wBefore.Body.String())
	}

	// Error after headers commit reports to OnError without rewriting committed body/headers.
	wAfter := httptest.NewRecorder()
	site.ServeHTTP(wAfter, httptest.NewRequest(http.MethodGet, "/fail-after", nil))
	if wAfter.Code != http.StatusOK || strings.Contains(wAfter.Body.String(), "SHELL_FALLBACK") || !strings.Contains(wAfter.Body.String(), "PARTIAL:") {
		t.Fatalf("fail-after: %d %q", wAfter.Code, wAfter.Body.String())
	}

	mu.Lock()
	errCount := len(observed)
	mu.Unlock()
	if errCount != 2 {
		t.Fatalf("expected 2 observed errors, got %d (%v)", errCount, observed)
	}
}

func TestSiteDevErrorVisibility(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "client"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "server", "ssr"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "client", "index.html"), []byte(`<html>SHELL</html>`), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/ssr/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html"}`
	if err := writeTestBuildManifest(t, dir, []byte(manifest)); err != nil {
		t.Fatal(err)
	}
	bundle := `globalThis.__PB_SSR__ = {
		fetch(req) {
			if (new URL(req.url).pathname === '/500') {
				return new Response('err', { status: 500, headers: { 'content-type': 'text/html' } });
			}
			throw new Error('dev boom');
		}
	};`
	if err := os.WriteFile(filepath.Join(dir, "server", "ssr", "entry-server.cjs"), []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Dev=true with Renderer.Logger logs when OnError is nil.
	var mu sync.Mutex
	var logged []string
	devSite, err := NewSite(SiteConfig{
		PublicDir:     dir,
		Dev:           true,
		FallbackOn5xx: true,
		Renderer: Config{
			Runtime: runtime.Config{
				Logger: func(level string, args ...any) {
					mu.Lock()
					logged = append(logged, level+":"+strings.TrimSpace(strings.Join(func() []string {
						s := make([]string, len(args))
						for i, a := range args {
							s[i] = strings.TrimSpace(strings.ReplaceAll(func() string {
								if err, ok := a.(error); ok {
									return err.Error()
								}
								if str, ok := a.(string); ok {
									return str
								}
								return ""
							}(), "\n", " "))
						}
						return s
					}(), " ")))
					mu.Unlock()
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer devSite.Close()

	w1 := httptest.NewRecorder()
	devSite.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/throw", nil))
	w2 := httptest.NewRecorder()
	devSite.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/500", nil))

	mu.Lock()
	gotLogs := strings.Join(logged, "\n")
	mu.Unlock()
	if !strings.Contains(gotLogs, "dev boom") || !strings.Contains(gotLogs, "status 500") {
		t.Fatalf("expected dev logs for throw and 500, got:\n%s", gotLogs)
	}

	// 2. Dev=true without Renderer.Logger falls back to slog.Default().Error.
	var slogBuf bytes.Buffer
	origLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&slogBuf, nil)))
	defer slog.SetDefault(origLogger)

	devSiteSlog, err := NewSite(SiteConfig{
		PublicDir: dir,
		Dev:       true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer devSiteSlog.Close()

	w3 := httptest.NewRecorder()
	devSiteSlog.ServeHTTP(w3, httptest.NewRequest(http.MethodGet, "/throw", nil))
	if !strings.Contains(slogBuf.String(), "pbssr dev SSR error") || !strings.Contains(slogBuf.String(), "dev boom") {
		t.Fatalf("expected slog output, got %q", slogBuf.String())
	}

	// 3. Dev=false (production) does not log when OnError is nil.
	slogBuf.Reset()
	prodLogged := 0
	prodSite, err := NewSite(SiteConfig{
		PublicDir: dir,
		Dev:       false,
		Renderer: Config{
			Runtime: runtime.Config{
				Logger: func(level string, args ...any) {
					if level == "error" {
						prodLogged++
					}
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer prodSite.Close()

	w4 := httptest.NewRecorder()
	prodSite.ServeHTTP(w4, httptest.NewRequest(http.MethodGet, "/throw", nil))
	if prodLogged != 0 || slogBuf.Len() != 0 {
		t.Fatalf("expected silent production fallback when OnError is nil, got prodLogged=%d slog=%q", prodLogged, slogBuf.String())
	}
}

func TestSiteDevFallbackHeader(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "client"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "server", "ssr"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "client", "index.html"), []byte("<html>SHELL</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/ssr/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html"}`
	if err := writeTestBuildManifest(t, dir, []byte(manifest)); err != nil {
		t.Fatal(err)
	}
	bundle := `globalThis.__PB_SSR__ = {
		fetch(req) {
			const p = new URL(req.url).pathname;
			if (p === '/throw') {
				throw new Error('dev boom');
			}
			if (p === '/500') {
				return new Response('err', { status: 500, headers: { 'content-type': 'text/html' } });
			}
			return new Response('<html>SSR OK</html>', { status: 200, headers: { 'content-type': 'text/html' } });
		}
	};`
	if err := os.WriteFile(filepath.Join(dir, "server", "ssr", "entry-server.cjs"), []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}

	devSite, err := NewSite(SiteConfig{PublicDir: dir, Dev: true, FallbackToShell: true, FallbackOn5xx: true})
	if err != nil {
		t.Fatal(err)
	}
	defer devSite.Close()

	// Normal SSR render in dev mode must NOT set X-PBSSR-Fallback.
	wOK := httptest.NewRecorder()
	devSite.ServeHTTP(wOK, httptest.NewRequest(http.MethodGet, "/", nil))
	if wOK.Code != http.StatusOK || wOK.Body.String() != "<html>SSR OK</html>" {
		t.Fatalf("dev normal SSR = %d %q", wOK.Code, wOK.Body.String())
	}
	if got := wOK.Header().Get("X-PBSSR-Fallback"); got != "" {
		t.Fatalf("expected no X-PBSSR-Fallback on normal dev SSR, got %q", got)
	}

	// Dev fallback on thrown error sets X-PBSSR-Fallback: 1.
	wThrow := httptest.NewRecorder()
	devSite.ServeHTTP(wThrow, httptest.NewRequest(http.MethodGet, "/throw", nil))
	if wThrow.Code != http.StatusOK || wThrow.Body.String() != "<html>SHELL</html>" {
		t.Fatalf("dev throw fallback = %d %q", wThrow.Code, wThrow.Body.String())
	}
	if got := wThrow.Header().Get("X-PBSSR-Fallback"); got != "1" {
		t.Fatalf("expected X-PBSSR-Fallback=1 on dev throw fallback, got %q", got)
	}

	// Dev fallback on 5xx sets X-PBSSR-Fallback: 1.
	w500 := httptest.NewRecorder()
	devSite.ServeHTTP(w500, httptest.NewRequest(http.MethodGet, "/500", nil))
	if w500.Code != http.StatusOK || w500.Body.String() != "<html>SHELL</html>" {
		t.Fatalf("dev 500 fallback = %d %q", w500.Code, w500.Body.String())
	}
	if got := w500.Header().Get("X-PBSSR-Fallback"); got != "1" {
		t.Fatalf("expected X-PBSSR-Fallback=1 on dev 500 fallback, got %q", got)
	}

	// Production fallback must NOT set X-PBSSR-Fallback.
	prodSite, err := NewSite(SiteConfig{PublicDir: dir, FallbackToShell: true})
	if err != nil {
		t.Fatal(err)
	}
	defer prodSite.Close()

	wProd := httptest.NewRecorder()
	prodSite.ServeHTTP(wProd, httptest.NewRequest(http.MethodGet, "/throw", nil))
	if wProd.Code != http.StatusOK || wProd.Body.String() != "<html>SHELL</html>" {
		t.Fatalf("prod throw fallback = %d %q", wProd.Code, wProd.Body.String())
	}
	if got := wProd.Header().Get("X-PBSSR-Fallback"); got != "" {
		t.Fatalf("expected no X-PBSSR-Fallback on prod fallback, got %q", got)
	}
}

func TestSiteHandleAndMountsWithServeMux(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "shared")
	})
	register := func(mount, name string) *Site {
		t.Helper()
		site, err := NewSite(SiteConfig{
			MountPath: mount,
			Origin:    "https://example.test",
			Handler:   mux,
			Renderer: Config{
				Fetch: fetch.Config{
					AllowFetch: allowFixtureRoutes("GET /api/ping", "GET /console/login"),
				},
			},
			AllowMethods: []string{http.MethodGet, http.MethodHead, http.MethodPost},
			PublicFS: fstest.MapFS{
				"index.html":    {Data: []byte("<html>" + name + "-shell</html>")},
				"assets/app.js": {Data: []byte(name + "-asset")},
				"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = {
  async fetch(req, ctx) {
    const url = new URL(req.url);
    if (url.pathname.endsWith('/fallback')) {
      return new Response('unavailable', { status: 503 });
    }
    const api = await fetch('/api/ping');
    const guard = await fetch('/console/login?subrequest=1');
    return new Response(ctx.template + '|' + url.pathname + url.search + '|' +
      (ctx.label || 'catch-all') + '|' + await api.text() + '|' + guard.status,
      { headers: { 'content-type': 'text/html', 'cache-control': 'public, max-age=60' } });
  }
};`)},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = site.Close() })
		prefix := strings.TrimSuffix(mount, "/")
		mux.Handle(prefix+"/", site)
		mux.Handle("GET "+prefix+"/login", site.Handle(func(w http.ResponseWriter, r *http.Request, render RenderPage) {
			if r.URL.Query().Has("subrequest") {
				t.Error("an SSR subrequest reached the page callback")
			}
			if r.URL.Query().Has("redirect") {
				http.Redirect(w, r, prefix+"/", http.StatusFound)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			if err := render(FetchOptions{Context: map[string]any{"label": "login"}}); err != nil {
				t.Error(err)
			}
		}))
		return site
	}
	register("", "main")
	console := register("/console/", "console")

	for _, tt := range []struct {
		method, path        string
		code                int
		body, cache, target string
	}{
		{http.MethodGet, "/login", 200, "<html>main-shell</html>|/login|login|shared|404", "no-store", ""},
		{http.MethodGet, "/console/login?q=1", 200, "<html>console-shell</html>|/console/login?q=1|login|shared|404", "no-store", ""},
		{http.MethodHead, "/console/login", 200, "", "no-store", ""},
		{http.MethodGet, "/console/login?redirect=1", 302, "", "", "/console/"},
		{http.MethodGet, "/console/home", 200, "<html>console-shell</html>|/console/home|catch-all|shared|404", "public, max-age=60", ""},
		{http.MethodPost, "/console/home", 200, "<html>console-shell</html>|/console/home|catch-all|shared|404", "public, max-age=60", ""},
		{http.MethodPost, "/console/assets/app.js", 405, "", "", ""},
		{http.MethodGet, "/assets/app.js", 200, "main-asset", "public, max-age=31536000, immutable", ""},
		{http.MethodGet, "/console/assets/app.js", 200, "console-asset", "public, max-age=31536000, immutable", ""},
		{http.MethodGet, "/console/index.html", 200, "<html>console-shell</html>", "no-cache", ""},
		{http.MethodGet, "/console/fallback", 503, "unavailable", "private, no-store", ""},
		{http.MethodGet, "/console/server/ssr/entry-server.cjs", 404, "", "", ""},
		{http.MethodGet, "/console/server/ssr/pbssr-manifest.json", 404, "", "", ""},
		{http.MethodGet, "/console/server/ssr/.pbssr-generations/gen-1/entry-server.cjs", 404, "", "", ""},
		{http.MethodGet, "/console/server/email/.pbssr-generations/gen-1/entry-email.cjs", 404, "", "", ""},
	} {
		t.Run(tt.method+tt.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, nil))
			if w.Code != tt.code || (tt.body != "" && w.Body.String() != tt.body) ||
				w.Header().Get("Cache-Control") != tt.cache || w.Header().Get("Location") != tt.target {
				t.Fatalf("response = %d %q %v", w.Code, w.Body.String(), w.Header())
			}
		})
	}

	w := httptest.NewRecorder()
	console.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/console-other/login", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("site served a URL outside its mount: %d", w.Code)
	}
}

func TestSiteValidateAssets(t *testing.T) {
	const manifest = `{"version":2,"kind":"ssr","entry":"server/app.js","global":"App","template":"server/page.html","clientDir":"public"}`
	const bundle = `var App = {fetch(req, ctx) { return new Response(ctx.template) }}`
	for _, tc := range []struct {
		name, want string
		fallback   bool
	}{
		{"valid", "", true},
		{"optional shell", "", false},
		{"missing shell", "shell", true},
		{"blank shell", "shell", true},
		{"blank template", "page.html", false},
		{"invalid template", "page.html", false},
		{"missing template", "page.html", false},
		{"missing client", "public", false},
		{"client file", "directory", false},
		{"missing export", "fetch", false},
		{"bad bundle", "compile", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := fstest.MapFS{
				SSRManifestPath:     {Data: []byte(manifest)},
				"server/app.js":     {Data: []byte(bundle)},
				"server/page.html":  {Data: []byte("page template")},
				"public/index.html": {Data: []byte("shell")},
				"public/app.js":     {Data: []byte("client")},
			}
			switch tc.name {
			case "missing shell", "optional shell":
				delete(files, "public/index.html")
			case "blank shell":
				files["public/index.html"].Data = nil
			case "blank template":
				files["server/page.html"].Data = []byte(" \n")
			case "invalid template":
				files["server/page.html"].Data = []byte{0xff}
			case "missing template":
				delete(files, "server/page.html")
			case "client file", "missing client":
				delete(files, "public/index.html")
				delete(files, "public/app.js")
				if tc.name == "client file" {
					files["public"] = &fstest.MapFile{}
				}
			case "missing export":
				files["server/app.js"].Data = []byte("var App = {}")
			case "bad bundle":
				files["server/app.js"].Data = []byte("var App =")
			}
			site, err := NewSite(SiteConfig{PublicFS: files, AllowMissingBuild: true, FallbackToShell: tc.fallback,
				Options: func(*http.Request) (FetchOptions, error) {
					t.Fatal("unexpected route")
					return FetchOptions{}, nil
				}})
			if err != nil {
				t.Fatal(err)
			}
			defer site.Close()
			err = site.Validate(t.Context())
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) || site.Renderer().Runtime().Revision() != 0 {
					t.Fatalf("Validate = %v, stats=%+v", err, site.Renderer().Stats())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if st := site.Renderer().Stats(); st.VMCreations != 1 || st.TotalRenders != 0 {
				t.Fatalf("Validate stats=%+v", st)
			}
			w := httptest.NewRecorder()
			err = site.ServePage(w, httptest.NewRequest("GET", "/", nil), FetchOptions{})
			if err != nil || w.Body.String() != "page template" {
				t.Fatalf("page: %q, %v", w.Body.String(), err)
			}
		})
	}
}

func TestSiteValidateDevTemplate(t *testing.T) {
	dir := t.TempDir()
	writeSiteFiles(t, dir, true)
	template := filepath.Join(dir, "client", "index.html")
	if err := os.Remove(template); err != nil {
		t.Fatal(err)
	}
	s, err := NewSite(SiteConfig{PublicDir: dir, Dev: true, AllowMissingBuild: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Validate(t.Context()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.WriteFile(template, []byte("restored"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(template); err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(t.Context()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}
