package pocketbase_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

func writeSite(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"client/index.html":    "<html><body><div id=\"root\"></div></body></html>",
		"client/assets/app.js": "console.log('client');",
		"client/sw.js":         "// worker",
		"server/ssr/entry-server.cjs": `globalThis.__PB_SSR__={async fetch(request,context){
   if(request.method==='POST'){const form=await request.formData();return new Response(null,{status:303,headers:{location:'/?saved='+form.get('name')}});}
   if(new URL(request.url).pathname==='/loop')return fetch('/loop');
   const data=await(await fetch('/api/collections/posts/records')).json();
   return new Response(context.template.replace('<div id="root"></div>','<div id="root">posts='+data.totalItems+'</div>'),{headers:{'content-type':'text/html'}});
  }};`,
		pbssr.SSRManifestPath: `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/ssr/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html"}`,
	} {
		filename := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(filename), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestSiteOwnsRoutingTemplateCacheAndInvalidation(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	seedPostsCollection(t, app)
	var renders atomic.Int64
	app.OnRecordsListRequest("posts").BindFunc(func(e *core.RecordsListRequestEvent) error {
		if pbssr.IsSubrequest(e.Request) {
			renders.Add(1)
		}
		return e.Next()
	})
	dir := writeSite(t)
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicDir: dir, Renderer: pbssr.Config{
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/collections/posts/records", "GET /loop"),
		},
	}, Cache: &pbssr.CacheConfig{}, InvalidateCollections: []string{"posts"}, Handler: pbadapter.HandlerOptions{
		Options: func(*core.RequestEvent) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}}, nil
		},
	}})
	mux := buildTestMux(t, app)
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	for _, path := range []string{"/", "/articles"} {
		res := get(path)
		if res.Code != 200 || !strings.Contains(res.Body.String(), "posts=2") {
			t.Fatalf("%s: %d %s", path, res.Code, res.Body)
		}
	}
	_ = get("/")
	if got := renders.Load(); got != 2 {
		t.Fatalf("cache did not coalesce public template context: %d renders", got)
	}
	// Save after cache population: collection hooks must invalidate the old document.
	post, err := app.FindFirstRecordByData("posts", "title", "First Post")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(post); err != nil {
		t.Fatal(err)
	}
	if body := get("/").Body.String(); !strings.Contains(body, "posts=1") {
		t.Fatalf("invalidation failed: %s", body)
	}
	for _, path := range []string{"/server/entry-server.cjs", "/SERVER/entry-server.cjs", "/missing.js", "/loop", "/api/missing"} {
		if res := get(path); res.Code != 404 {
			t.Fatalf("private/missing route %s: %d %s", path, res.Code, res.Body)
		}
	}
	if res := get("/assets/app.js"); res.Code != 200 || !strings.Contains(res.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("static: %d %v", res.Code, res.Header())
	}
	if res := get("/index.html"); res.Code != 200 || strings.Contains(res.Body.String(), "posts=") || res.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("bare shell: %d %s", res.Code, res.Body)
	}
	// Default AllowMethods rejects non-GET/HEAD requests.
	w := httptest.NewRecorder()
	formRequest := httptest.NewRequest("POST", "/submit", strings.NewReader("name=one"))
	formRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mux.ServeHTTP(w, formRequest)
	if w.Code != 405 {
		t.Fatalf("default POST /submit: %d %s, want 405", w.Code, w.Body.String())
	}
}

func TestSiteCustomPageAndTermination(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	var site *pbadapter.Site
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicDir: writeSite(t), Page: func(re *core.RequestEvent, current *pbadapter.Site) error {
		site = current
		template, err := site.Template()
		if err != nil {
			return err
		}
		return re.String(200, fmt.Sprintf("custom %d", len(template)))
	}})
	mux := buildTestMux(t, app)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 || site == nil {
		t.Fatal(w)
	}
	if err := app.OnTerminate().Trigger(&core.TerminateEvent{App: app}); err != nil {
		t.Fatal(err)
	}
	if _, err := site.Fetch(httptest.NewRequest("GET", "/", nil), pbssr.FetchOptions{}); err != pbssr.ErrClosed {
		t.Fatalf("renderer not closed: %v", err)
	}
}

func TestSiteShutdownDelegatesAndIsConcurrentRepeated(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	var site *pbadapter.Site
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicFS: fstest.MapFS{
			"index.html":              {Data: []byte("<html>SHELL</html>")},
			"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response("<html>ok</html>", { headers: { "Content-Type": "text/html" } }); } };`)},
		},
		OnReady: func(current *pbadapter.Site) { site = current },
	})
	mux := buildTestMux(t, app)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 || site == nil {
		t.Fatalf("GET / = %d, site=%v", w.Code, site)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := range 4 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				errs <- site.Close()
			} else {
				errs <- site.Shutdown(context.Background())
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Close/Shutdown: %v", err)
		}
	}
	if _, err := site.Fetch(httptest.NewRequest("GET", "/", nil), pbssr.FetchOptions{}); err != pbssr.ErrClosed {
		t.Fatalf("Fetch after Shutdown = %v, want ErrClosed", err)
	}
}

func TestSiteCanSkipMissingDevelopmentBuild(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicDir: filepath.Join(t.TempDir(), "not-built"), AllowMissingBuild: true})
	_ = buildTestMux(t, app)
	// API startup is sufficient; no frontend renderer was created.
}

func TestSiteDevelopmentReloadsTemplateAndBundleWithoutCaching(t *testing.T) {
	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{IsDev: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	seedPostsCollection(t, app)
	dir := writeSite(t)
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicDir: dir, Renderer: pbssr.Config{
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/collections/posts/records", "GET /loop"),
		},
	}, Cache: &pbssr.CacheConfig{}})
	mux := buildTestMux(t, app)
	fetch := func() string {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != 200 {
			t.Fatalf("status=%d %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	if body := fetch(); !strings.Contains(body, "posts=2") {
		t.Fatal(body)
	}
	if err := os.WriteFile(filepath.Join(dir, "client", "index.html"), []byte(`<html><body><h1>Updated template</h1><div id="root"></div></body></html>`), 0600); err != nil {
		t.Fatal(err)
	}
	if body := fetch(); !strings.Contains(body, "Updated template") {
		t.Fatalf("template not reloaded: %s", body)
	}
	if err := os.WriteFile(filepath.Join(dir, "server", "ssr", "entry-server.cjs"), []byte(`globalThis.__PB_SSR__={fetch(req,ctx){return new Response(ctx.template+'updated bundle',{headers:{'content-type':'text/html'}})}};`), 0600); err != nil {
		t.Fatal(err)
	}
	if body := fetch(); !strings.Contains(body, "updated bundle") {
		t.Fatalf("bundle not reloaded: %s", body)
	}
}

func TestSiteProtectsCustomBundleAndPartialBuild(t *testing.T) {
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprint(partial), func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()
			dir := writeSite(t)
			if partial {
				if err := os.Remove(filepath.Join(dir, "client", "index.html")); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, "custom.cjs"), []byte("private server code"), 0600); err != nil {
				t.Fatal(err)
			}
			pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicDir: dir, AllowMissingBuild: partial, Renderer: pbssr.Config{
				Runtime: runtime.Config{
					Bundle: runtime.BundleFile(filepath.Join(dir, "custom.cjs")).WithDevReload(),
				},
			}})
			mux := buildTestMux(t, app)
			for _, path := range []string{"/custom.cjs", "/custom.cjs.map", "/server/entry-server.cjs"} {
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
				if w.Code != 404 {
					t.Fatalf("%s exposed: %d %s", path, w.Code, w.Body)
				}
			}
		})
	}
}

func TestSiteUsesBuildDescriptorWithoutDuplicatingBuildPaths(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	dir := writeSite(t)
	if err := os.MkdirAll(filepath.Join(dir, "compiled"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "page.html"), []byte("<main>custom template</main>"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compiled", "app.cjs"), []byte(`globalThis.CustomApp=(request,ctx)=>new Response(ctx.template,{headers:{'content-type':'text/html'}});`), 0600); err != nil {
		t.Fatal(err)
	}
	manifest := pbssr.BuildManifest{Version: 2, Kind: pbssr.ManifestKindSSR, Entry: "compiled/app.cjs", Global: "CustomApp", Template: "page.html", ClientDir: "client"}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifestFile := filepath.Join(dir, filepath.FromSlash(pbssr.SSRManifestPath))
	if err := os.MkdirAll(filepath.Dir(manifestFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicDir: dir})
	mux := buildTestMux(t, app)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 || w.Body.String() != "<main>custom template</main>" {
		t.Fatalf("descriptor ignored: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{"/compiled/app.cjs", "/compiled/app.cjs.map", "/server/ssr/pbssr-manifest.json", "/.vite/manifest.json"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 404 {
			t.Fatalf("private artifact %s: %d", path, w.Code)
		}
	}
}

func TestSiteCanEmbedAnEntireFrontendBuild(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	files := fstest.MapFS{
		"index.html":            {Data: []byte("<main>embedded frontend</main>")},
		"assets/app.js":         {Data: []byte("console.log('embedded')")},
		"compiled/app.cjs":      {Data: []byte(`globalThis.Embedded=(req,ctx)=>new Response(ctx.template,{headers:{'content-type':'text/html'}});`)},
		pbssr.SSRManifestPath: {Data: []byte(`{"version":2,"kind":"ssr","entry":"compiled/app.cjs","template":"index.html","global":"Embedded","base":"/"}`)},
	}
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicFS: files})
	mux := buildTestMux(t, app)
	for path, want := range map[string]int{"/": 200, "/assets/app.js": 200, "/compiled/app.cjs": 404, "/server/ssr/pbssr-manifest.json": 404} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		if path == "/" && w.Body.String() != "<main>embedded frontend</main>" {
			t.Fatal(w.Body)
		}
	}
}

func TestSiteServesFrontendBuiltFallbackSeparatelyFromTemplate(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	files := fstest.MapFS{
		"index.html":                 {Data: []byte(`<html><head><title>Frontend fallback</title></head><body><div id="root"></div></body></html>`)},
		"server/template.html":       {Data: []byte(`<html><head><!--pbssr-head--></head><body><div id="root"></div></body></html>`)},
		"server/ssr/pbssr-manifest.json": {Data: []byte(`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","global":"__PB_SSR__","template":"server/template.html"}`)},
	}
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicFS: files, Page: func(re *core.RequestEvent, site *pbadapter.Site) error {
		template, err := site.Template()
		if err != nil {
			return err
		}
		if !strings.Contains(template, "<!--pbssr-head-->") || strings.Contains(template, "Frontend fallback") {
			t.Errorf("SSR template overwritten: %s", template)
		}
		return site.ServeShell(re, 503)
	}})
	router := buildTestMux(t, app)
	for _, tc := range []struct {
		path    string
		status  int
		content string
	}{
		{"/page", 503, "<title>Frontend fallback</title>"},
		{"/index.html?__WB_REVISION__=abc", 200, "<title>Frontend fallback</title>"},
		{"/server/template.html", 404, ""},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest("GET", tc.path, nil))
		if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.content) || strings.Contains(response.Body.String(), "<!--pbssr-head-->") {
			t.Errorf("%s = %d %s", tc.path, response.Code, response.Body)
		}
		if tc.status == 200 && response.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("index cache header = %s", response.Header().Get("Cache-Control"))
		}
	}
}

func TestSiteServePageComposableHelper(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	usersCol, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	authRecord := core.NewRecord(usersCol)
	authRecord.SetEmail("embed@example.com")
	authRecord.SetPassword("password123")
	if err := app.Save(authRecord); err != nil {
		t.Fatal(err)
	}

	files := fstest.MapFS{
		"index.html": {Data: []byte("<html><body>shell</body></html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(`
let vmCounter = 0;
globalThis.__PB_SSR__ = {
  fetch(req, ctx) {
    vmCounter += 1;
    const p = new URL(req.url).pathname;
    if (p === "/err") {
      throw new Error("boom");
    }
    if (p === "/500") {
      return new Response("bad", { status: 500, headers: { "Content-Type": "text/html" } });
    }
    if (p === "/json") {
      return new Response('{"ok":true}', { status: 200, headers: { "Content-Type": "application/json" } });
    }
    return new Response("tpl=" + ctx.template + "|extra=" + (ctx.extra || "") + "|vm=" + vmCounter, {
      status: 200,
      headers: {
        "Content-Type": "text/html; charset=utf-8",
        "Cache-Control": "public, max-age=60",
        "Vary": "Accept-Encoding"
      }
    });
  }
};
`)},
	}

	var siteRef *pbadapter.Site
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicFS:        files,
		Cache:           &pbssr.CacheConfig{TTL: time.Minute},
		FallbackToShell: true,
		Handler:         pbadapter.HandlerOptions{FallbackOn5xx: true},
		Renderer: pbssr.Config{
			Runtime: runtime.Config{
				PoolSize: 1,
			},
		},
		Page: func(re *core.RequestEvent, site *pbadapter.Site) error {
			siteRef = site
			switch re.Request.URL.Path {
			case "/nil-ctx":
				return site.ServePage(re, pbssr.FetchOptions{})
			case "/map-ctx":
				return site.ServePage(re, pbssr.FetchOptions{
					Context: map[string]any{"extra": "ok"},
				})
			case "/custom-tpl":
				return site.ServePage(re, pbssr.FetchOptions{
					Context: map[string]any{"template": "CUSTOM"},
				})
			case "/preserve-headers":
				re.Response.Header().Set("Cache-Control", "no-store")
				re.Response.Header().Add("Vary", "Cookie")
				return site.ServePage(re, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}})
			case "/embed-authed":
				re.Auth = authRecord
				return site.ServePage(re, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}})
			default:
				return site.ServePage(re, pbssr.FetchOptions{})
			}
		},
	})

	mux := buildTestMux(t, app)

	// 1. Nil context injects template.
	req := httptest.NewRequest("GET", "/nil-ctx", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "tpl=<html><body>shell</body></html>") {
		t.Fatalf("/nil-ctx: %d %s", w.Code, w.Body.String())
	}

	// 2. map[string]any context clones & injects template.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/map-ctx", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "tpl=<html><body>shell</body></html>|extra=ok") {
		t.Fatalf("/map-ctx: %d %s", w.Code, w.Body.String())
	}

	// 3. Existing template key in map[string]any is not overwritten.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/custom-tpl", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "tpl=CUSTOM|") {
		t.Fatalf("/custom-tpl: %d %s", w.Code, w.Body.String())
	}

	// 4. Error and 5xx fall back to ServeShell(re, 200); non-HTML 2xx passes through.
	for _, p := range []string{"/err", "/500"} {
		w = httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		if w.Code != 200 || w.Body.String() != "<html><body>shell</body></html>" {
			t.Fatalf("fallback %s: %d %s", p, w.Code, w.Body.String())
		}
		if cc := w.Header().Get("Cache-Control"); cc != "private, no-store" {
			t.Fatalf("fallback %s Cache-Control = %q, want private, no-store", p, cc)
		}
	}
	wJSON := httptest.NewRecorder()
	mux.ServeHTTP(wJSON, httptest.NewRequest("GET", "/json", nil))
	if wJSON.Code != 200 || wJSON.Body.String() != `{"ok":true}` || wJSON.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("passthrough /json: %d %s %v", wJSON.Code, wJSON.Body.String(), wJSON.Header())
	}

	// 5. Host privacy headers override Public while both Vary values survive.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/preserve-headers", nil))
	if w.Code != 200 {
		t.Fatalf("/preserve-headers: %d", w.Code)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control clobbered: %q, want private, no-store", cc)
	}
	if vary := strings.Join(w.Header().Values("Vary"), ", "); !strings.Contains(vary, "Cookie") || !strings.Contains(vary, "Accept-Encoding") {
		t.Fatalf("Vary = %q, want Cookie and Accept-Encoding", vary)
	}

	// 6. PocketBase auth overrides the host's requested public pooling and caching.
	before := siteRef.Renderer().Stats().TotalRenders
	for i := 0; i < 2; i++ {
		w = httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/embed-authed", nil))
		if w.Code != 200 || !strings.HasSuffix(w.Body.String(), "|vm=1") || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("/embed-authed #%d: %d %s %v", i, w.Code, w.Body.String(), w.Header())
		}
	}
	if got := siteRef.Renderer().Stats().TotalRenders - before; got != 2 {
		t.Fatalf("authenticated render count = %d, want 2", got)
	}
}

func TestSiteServePageGETCacheNotBrokenByContentType(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	var siteRef *pbadapter.Site
	files := fstest.MapFS{
		"index.html": {Data: []byte("<html>shell</html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(`
globalThis.__PB_SSR__ = {
  fetch() {
    return new Response("<div>cached-page</div>", {
      headers: { "Content-Type": "text/html" }
    });
  }
};
`)},
	}

	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicFS: files,
		Cache:    &pbssr.CacheConfig{TTL: time.Minute},
		Page: func(re *core.RequestEvent, site *pbadapter.Site) error {
			siteRef = site
			return site.ServePage(re, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}})
		},
	})

	mux := buildTestMux(t, app)

	for _, ct := range []string{"application/json", "text/plain", "multipart/form-data"} {
		req := httptest.NewRequest("GET", "/page", nil)
		req.Header.Set("Content-Type", ct)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != 200 || w.Body.String() != "<div>cached-page</div>" {
			t.Fatalf("GET /page (%s): %d %s", ct, w.Code, w.Body.String())
		}
	}

	if got := siteRef.Renderer().Stats().TotalRenders; got != 1 {
		t.Fatalf("TotalRenders = %d, want 1 (GET Content-Type must not bust cache)", got)
	}
}

func TestSiteDirectoryNameCollisionRoutesToSSR(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	files := fstest.MapFS{
		"index.html": {Data: []byte("<html>shell</html>")},
		"r/info.txt": {Data: []byte("static file inside r")},
		"server/ssr/entry-server.cjs": {Data: []byte(`
globalThis.__PB_SSR__ = {
  fetch(req) {
    return new Response("ssr:" + new URL(req.url).pathname, {
      headers: { "Content-Type": "text/html" }
    });
  }
};
`)},
	}

	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicFS: files})
	mux := buildTestMux(t, app)

	// Directory path "/r" must route to SSR, not static 404.
	req := httptest.NewRequest("GET", "/r", nil)
	req.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 200 || w.Body.String() != "ssr:/r" {
		t.Fatalf("GET /r: %d %s", w.Code, w.Body.String())
	}

	// Actual static file "/r/info.txt" still serves statically.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/r/info.txt", nil))
	if w.Code != 200 || w.Body.String() != "static file inside r" {
		t.Fatalf("GET /r/info.txt: %d %s", w.Code, w.Body.String())
	}
}

func TestSiteAllowMethods(t *testing.T) {
	t.Run("default rejects non-GET/HEAD", func(t *testing.T) {
		app, err := tests.NewTestApp()
		if err != nil {
			t.Fatal(err)
		}
		defer app.Cleanup()

		pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicDir: writeSite(t)})
		mux := buildTestMux(t, app)

		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(method, "/submit", nil))
			if w.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s /submit: %d %s, want 405", method, w.Code, w.Body.String())
			}
		}
	})

	t.Run("AllowMethods permits POST", func(t *testing.T) {
		app, err := tests.NewTestApp()
		if err != nil {
			t.Fatal(err)
		}
		defer app.Cleanup()

		pbadapter.RegisterSite(app, pbadapter.SiteConfig{
			PublicDir: writeSite(t), Renderer: pbssr.Config{
				Fetch: fetch.Config{
					AllowFetch: allowFixtureRoutes("GET /api/collections/posts/records", "GET /loop"),
				},
			},
			AllowMethods: []string{http.MethodGet, http.MethodHead, http.MethodPost},
		})
		mux := buildTestMux(t, app)

		formRequest := httptest.NewRequest("POST", "/submit", strings.NewReader("name=one"))
		formRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, formRequest)
		if w.Code != 303 || w.Header().Get("Location") != "/?saved=one" {
			t.Fatalf("POST /submit with AllowMethods: %d %v", w.Code, w.Header())
		}

		w = httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/assets/app.js", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST /assets/app.js with AllowMethods: %d, want 405", w.Code)
		}
	})
}

func TestSiteCanonicalOriginPrecedence(t *testing.T) {
	files := fstest.MapFS{
		"index.html": {Data: []byte("<html>shell</html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(`
globalThis.__PB_SSR__ = {
  fetch(req) {
    return new Response("origin=" + new URL(req.url).origin, {
      headers: { "Content-Type": "text/html" }
    });
  }
};
`)},
	}

	for _, tc := range []struct {
		name, perRequest, site, handler, want string
	}{
		{name: "Application URL", want: "https://myplace.example.com"},
		{name: "handler config", handler: "https://handler.example", want: "https://handler.example"},
		{name: "site config", handler: "https://handler.example", site: "https://site.example", want: "https://site.example"},
		{name: "request options", handler: "https://handler.example", site: "https://site.example", perRequest: "https://options.example", want: "https://options.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()
			app.Settings().Meta.AppURL = "https://myplace.example.com/subpath"

			pbadapter.RegisterSite(app, pbadapter.SiteConfig{
				PublicFS: files,
				Origin:   tc.site,
				Handler: pbadapter.HandlerOptions{
					Origin: tc.handler,
					Options: func(*core.RequestEvent) (pbssr.FetchOptions, error) {
						return pbssr.FetchOptions{Origin: tc.perRequest}, nil
					},
				},
			})
			mux := buildTestMux(t, app)

			req := httptest.NewRequest(http.MethodGet, "http://spoof.example/", nil)
			req.Header.Set("Forwarded", "host=spoof.example;proto=https")
			req.Header.Set("X-Forwarded-Host", "spoof.example")
			req.Header.Set("X-Forwarded-Proto", "https")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != http.StatusOK || w.Body.String() != "origin="+tc.want {
				t.Fatalf("GET /: %d %s, want origin=%s", w.Code, w.Body.String(), tc.want)
			}
		})
	}
}

func TestSiteDefaultLoggerForwardsToAppLogger(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	files := fstest.MapFS{
		"index.html": {Data: []byte("<html>shell</html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(`
globalThis.__PB_SSR__ = {
  fetch() {
    console.warn("pbssr-warn-test");
    console.error("pbssr-error-test");
    return new Response("<div>logged</div>", {
      headers: { "Content-Type": "text/html" }
    });
  }
};
`)},
	}

	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicFS: files})
	mux := buildTestMux(t, app)

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 || w.Body.String() != "<div>logged</div>" {
		t.Fatalf("GET /: %d %s", w.Code, w.Body.String())
	}
}

func TestSitePublicFSInDevModeKeepsFirstBundle(t *testing.T) {
	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{IsDev: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	files := fstest.MapFS{
		"index.html": {Data: []byte("<html>embedded-dev</html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(`
globalThis.__PB_SSR__ = {
  fetch(req, ctx) {
    return new Response(ctx.template + "|dev-embedded", {
      headers: { "Content-Type": "text/html" }
    });
  }
};
`)},
	}

	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicFS: files})
	mux := buildTestMux(t, app)

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 || w.Body.String() != "<html>embedded-dev</html>|dev-embedded" {
		t.Fatalf("GET /: %d %s", w.Code, w.Body.String())
	}
}

func TestSiteSplitClientDirWarmupAndOnReady(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	files := fstest.MapFS{
		"client/index.html":       {Data: []byte("<html><body>SPLIT_SHELL<!--ssr--></body></html>")},
		"client/assets/app.js":    {Data: []byte("console.log('split-pb')")},
		"server/secret.txt":       {Data: []byte("secret")},
		"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__SPLIT_PB__={fetch(req,ctx){return new Response(ctx.template.replace('<!--ssr-->','SSR:'+new URL(req.url).pathname),{headers:{'content-type':'text/html'}})}};`)},
		pbssr.SSRManifestPath:   {Data: []byte(`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","global":"__SPLIT_PB__","template":"client/index.html","clientDir":"client"}`)},
	}

	var readySite *pbadapter.Site
	var readyIdle int
	var readyCache *pbssr.ResponseCache
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicFS: files,
		Cache:    &pbssr.CacheConfig{TTL: time.Minute},
		Warmup:   2,
		Renderer: pbssr.Config{
			Runtime: runtime.Config{
				PoolSize: 2,
			},
		},
		OnReady: func(s *pbadapter.Site) {
			readySite = s
			readyIdle = s.Renderer().Stats().IdleVMs
			readyCache = s.Cache()
		},
	})
	mux := buildTestMux(t, app)

	if readySite == nil || readyIdle != 2 || readyCache == nil {
		t.Fatalf("OnReady not properly called: site=%v idle=%d cache=%v", readySite, readyIdle, readyCache)
	}

	for path, want := range map[string]struct {
		code int
		body string
		cc   string
	}{
		"/":                        {200, "SPLIT_SHELLSSR:/", ""},
		"/index.html":              {200, "SPLIT_SHELL", "no-cache"},
		"/assets/app.js":           {200, "console.log('split-pb')", "public, max-age=31536000, immutable"},
		"/server/secret.txt":       {404, "", ""},
		"/client/index.html":       {404, "", ""},
		"/server/entry-server.cjs": {404, "", ""},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want.code {
			t.Fatalf("%s: got %d, want %d (%s)", path, w.Code, want.code, w.Body.String())
		}
		if want.body != "" && !strings.Contains(w.Body.String(), want.body) {
			t.Fatalf("%s: body=%q, want substring %q", path, w.Body.String(), want.body)
		}
		if want.cc != "" && w.Header().Get("Cache-Control") != want.cc {
			t.Fatalf("%s: Cache-Control=%q, want %q", path, w.Header().Get("Cache-Control"), want.cc)
		}
	}
}

type loggerCaptureApp struct {
	*tests.TestApp
	logger *slog.Logger
}

func (a *loggerCaptureApp) Logger() *slog.Logger {
	return a.logger
}

func TestSiteCatchAllConflictLogsWarning(t *testing.T) {
	baseApp, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer baseApp.Cleanup()

	var logBuf bytes.Buffer
	app := &loggerCaptureApp{
		TestApp: baseApp,
		logger:  slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}

	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		e.Router.GET("/{path...}", func(re *core.RequestEvent) error {
			return re.String(http.StatusOK, "existing-catch-all")
		})
		return e.Next()
	})

	var readyCalled atomic.Bool
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicFS: fstest.MapFS{
			"index.html":              {Data: []byte("<html>shell</html>")},
			"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__={fetch(){return new Response('ssr')}};`)},
		},
		OnReady: func(*pbadapter.Site) {
			readyCalled.Store(true)
		},
	})

	mux := buildTestMux(t, app)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/hello", nil))
	if w.Code != http.StatusOK || w.Body.String() != "existing-catch-all" {
		t.Fatalf("GET /hello = %d %q, want existing-catch-all", w.Code, w.Body.String())
	}
	if readyCalled.Load() {
		t.Fatal("expected RegisterSite to skip initialization when GET /{path...} is already registered")
	}

	gotLog := logBuf.String()
	if !strings.Contains(gotLog, "level=WARN") || !strings.Contains(gotLog, "RegisterSite skipped") || !strings.Contains(gotLog, "GET /{path...}") {
		t.Fatalf("expected catch-all warning in logger, got %q", gotLog)
	}
}

func TestSiteStreamingAndPrecedence(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	customHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("custom-api-handler"))
	})

	files := fstest.MapFS{
		"index.html": {Data: []byte("<html>SHELL</html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = {
			async fetch(req) {
				const u = new URL(req.url);
				if (u.pathname === '/fail-before') {
					throw new Error('stream fail before');
				}
				const apiRes = await fetch('/api/custom');
				const apiText = await apiRes.text();
				const stream = new ReadableStream({
					start(c) {
						c.enqueue(new TextEncoder().encode('STREAM:' + req.url + '|'));
						c.enqueue(new TextEncoder().encode(apiText));
						c.close();
					}
				});
				return new Response(stream, { status: 200, headers: { 'content-type': 'text/html' } });
			}
		};`)},
	}

	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicFS: files,
		Origin:   "https://site-origin.example",
		Renderer: pbssr.Config{
			Fetch: fetch.Config{
				AllowFetch: allowFixtureRoutes("GET /api/custom"),
				Handler:    customHandler,
			},
		},
		Handler: pbadapter.HandlerOptions{
			Origin: "https://handler-origin.example",
			Stream: true,
		},
	})

	mux := buildTestMux(t, app)

	// 1. Streaming works and uses SiteConfig.Origin + Renderer.Handler precedence.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/hello", nil))
	if w.Code != http.StatusOK || w.Body.String() != "STREAM:https://site-origin.example/hello|custom-api-handler" {
		t.Fatalf("GET /hello = %d %q", w.Code, w.Body.String())
	}

	// 2. Streaming error before commit returns the default API error.
	wErr := httptest.NewRecorder()
	mux.ServeHTTP(wErr, httptest.NewRequest("GET", "/fail-before", nil))
	if wErr.Code != http.StatusInternalServerError || !strings.Contains(wErr.Body.String(), `"status":500`) {
		t.Fatalf("GET /fail-before = %d %q", wErr.Code, wErr.Body.String())
	}
}

func TestSiteServePageStreamingAndPostCommitError(t *testing.T) {
	baseApp, err := tests.NewTestAppWithConfig(core.BaseAppConfig{IsDev: true})
	if err != nil {
		t.Fatal(err)
	}
	defer baseApp.Cleanup()

	var logBuf bytes.Buffer
	app := &loggerCaptureApp{
		TestApp: baseApp,
		logger:  slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}

	var onErrorMu sync.Mutex
	var onErrors []error

	files := fstest.MapFS{
		"index.html": {Data: []byte("<html>SHELL</html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = {
			fetch(req) {
				const u = new URL(req.url);
				if (u.pathname === '/fail-before') {
					throw new Error('pre-commit boom');
				}
				if (u.pathname === '/fail-after') {
					const stream = new ReadableStream({
						start(c) {
							c.enqueue(new TextEncoder().encode('PARTIAL:'));
						},
						pull(c) {
							c.error(new Error('post-commit boom'));
						}
					});
					return new Response(stream, { status: 200, headers: { 'content-type': 'text/html' } });
				}
				const stream = new ReadableStream({
					start(c) {
						c.enqueue(new TextEncoder().encode('CHUNK1|'));
						c.enqueue(new TextEncoder().encode('CHUNK2'));
						c.close();
					}
				});
				return new Response(stream, { status: 200, headers: { 'content-type': 'text/html' } });
			}
		};`)},
	}

	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicFS:        files,
		FallbackToShell: true,
		Page: func(re *core.RequestEvent, site *pbadapter.Site) error {
			return site.ServePage(re, pbssr.FetchOptions{})
		},
		Handler: pbadapter.HandlerOptions{
			Stream:        true,
			FallbackOn5xx: true,
			OnError: func(re *core.RequestEvent, err error) {
				onErrorMu.Lock()
				onErrors = append(onErrors, err)
				onErrorMu.Unlock()
			},
		},
	})

	mux := buildTestMux(t, app)

	// 1. Custom Page calling site.ServePage streams chunks when Handler.Stream is true.
	wOK := httptest.NewRecorder()
	mux.ServeHTTP(wOK, httptest.NewRequest("GET", "/ok", nil))
	if wOK.Code != http.StatusOK || wOK.Body.String() != "CHUNK1|CHUNK2" {
		t.Fatalf("GET /ok = %d %q", wOK.Code, wOK.Body.String())
	}
	if got := wOK.Header().Get("X-PBSSR-Fallback"); got != "" {
		t.Fatalf("expected no X-PBSSR-Fallback on streamed SSR, got %q", got)
	}

	// 2. Pre-commit error falls back via handlePageError with X-PBSSR-Fallback: 1 in dev.
	wBefore := httptest.NewRecorder()
	mux.ServeHTTP(wBefore, httptest.NewRequest("GET", "/fail-before", nil))
	if wBefore.Code != http.StatusOK || wBefore.Body.String() != "<html>SHELL</html>" {
		t.Fatalf("GET /fail-before = %d %q", wBefore.Code, wBefore.Body.String())
	}
	if got := wBefore.Header().Get("X-PBSSR-Fallback"); got != "1" {
		t.Fatalf("expected X-PBSSR-Fallback=1 on dev pre-commit fallback, got %q", got)
	}

	// 3. Post-commit stream error logs via app.Logger().Error and reports via OnError without replacing body.
	wAfter := httptest.NewRecorder()
	mux.ServeHTTP(wAfter, httptest.NewRequest("GET", "/fail-after", nil))
	if wAfter.Code != http.StatusOK || wAfter.Body.String() != "PARTIAL:" {
		t.Fatalf("GET /fail-after = %d %q, want 200 PARTIAL:", wAfter.Code, wAfter.Body.String())
	}
	if !strings.Contains(logBuf.String(), "level=ERROR") || !strings.Contains(logBuf.String(), "post-commit boom") {
		t.Fatalf("expected ERROR log for post-commit stream error, got %q", logBuf.String())
	}
	onErrorMu.Lock()
	errCount := len(onErrors)
	onErrorMu.Unlock()
	if errCount != 2 {
		t.Fatalf("expected 2 OnError calls (pre-commit + post-commit), got %d", errCount)
	}
}

func TestSiteDevFallbackHeaderAndMissingBuildWarning(t *testing.T) {
	// 1. Dev mode logs WARN on missing bundle and sets X-PBSSR-Fallback: 1.
	devBase, err := tests.NewTestAppWithConfig(core.BaseAppConfig{IsDev: true})
	if err != nil {
		t.Fatal(err)
	}
	defer devBase.Cleanup()

	var devLogBuf bytes.Buffer
	devApp := &loggerCaptureApp{
		TestApp: devBase,
		logger:  slog.New(slog.NewTextHandler(&devLogBuf, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}

	pbadapter.RegisterSite(devApp, pbadapter.SiteConfig{
		FallbackToShell: true,
		PublicFS: fstest.MapFS{
			"index.html": {Data: []byte("<html>SHELL</html>")},
		},
		AllowMissingBuild: true,
	})

	devMux := buildTestMux(t, devApp)
	wDev := httptest.NewRecorder()
	devMux.ServeHTTP(wDev, httptest.NewRequest("GET", "/", nil))
	if wDev.Code != http.StatusOK || wDev.Body.String() != "<html>SHELL</html>" {
		t.Fatalf("dev missing bundle = %d %q", wDev.Code, wDev.Body.String())
	}
	if got := wDev.Header().Get("X-PBSSR-Fallback"); got != "1" {
		t.Fatalf("expected X-PBSSR-Fallback=1 in dev mode, got %q", got)
	}
	if !strings.Contains(devLogBuf.String(), "level=WARN") || !strings.Contains(devLogBuf.String(), "bundle not found") {
		t.Fatalf("expected WARN log for missing bundle in dev mode, got %q", devLogBuf.String())
	}

	// 2. Non-dev mode keeps missing-build quiet and omits X-PBSSR-Fallback.
	prodBase, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer prodBase.Cleanup()

	var prodLogBuf bytes.Buffer
	prodApp := &loggerCaptureApp{
		TestApp: prodBase,
		logger:  slog.New(slog.NewTextHandler(&prodLogBuf, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}

	pbadapter.RegisterSite(prodApp, pbadapter.SiteConfig{
		PublicFS: fstest.MapFS{
			"index.html": {Data: []byte("<html>SHELL</html>")},
		},
		AllowMissingBuild: true,
	})

	prodMux := buildTestMux(t, prodApp)
	wProd := httptest.NewRecorder()
	prodMux.ServeHTTP(wProd, httptest.NewRequest("GET", "/", nil))
	if wProd.Code != http.StatusServiceUnavailable || strings.Contains(wProd.Body.String(), "SHELL") {
		t.Fatalf("prod missing bundle = %d %q", wProd.Code, wProd.Body.String())
	}
	if got := wProd.Header().Get("X-PBSSR-Fallback"); got != "" {
		t.Fatalf("expected no X-PBSSR-Fallback in prod mode, got %q", got)
	}
	if prodLogBuf.Len() != 0 {
		t.Fatalf("expected no WARN/ERROR logs for missing bundle in prod mode, got %q", prodLogBuf.String())
	}
}
