package pocketbase_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

func writeSite(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"index.html":    "<html><body><div id=\"root\"></div></body></html>",
		"assets/app.js": "console.log('client');",
		"sw.js":         "// worker",
		"server/entry-server.cjs": `globalThis.__PB_SSR__={async fetch(request,context){
   if(request.method==='POST'){const form=await request.formData();return new Response(null,{status:303,headers:{location:'/?saved='+form.get('name')}});}
   if(new URL(request.url).pathname==='/loop')return fetch('/loop');
   const data=await(await fetch('/api/collections/posts/records')).json();
   return new Response(context.template.replace('<div id="root"></div>','<div id="root">posts='+data.totalItems+'</div>'),{headers:{'content-type':'text/html'}});
  }};`,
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
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicDir: dir, Cache: &pbssr.CacheConfig{}, InvalidateCollections: []string{"posts"}})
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
	w := httptest.NewRecorder()
	formRequest := httptest.NewRequest("POST", "/submit", strings.NewReader("name=one"))
	formRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mux.ServeHTTP(w, formRequest)
	if w.Code != 303 || w.Header().Get("Location") != "/?saved=one" {
		t.Fatalf("action: %d %v", w.Code, w.Header())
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
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicDir: dir, Cache: &pbssr.CacheConfig{}})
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
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<html><body><h1>Updated template</h1><div id="root"></div></body></html>`), 0600); err != nil {
		t.Fatal(err)
	}
	if body := fetch(); !strings.Contains(body, "Updated template") {
		t.Fatalf("template not reloaded: %s", body)
	}
	if err := os.WriteFile(filepath.Join(dir, "server", "entry-server.cjs"), []byte(`globalThis.__PB_SSR__={fetch(req,ctx){return new Response(ctx.template+'updated bundle')}};`), 0600); err != nil {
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
				if err := os.Remove(filepath.Join(dir, "index.html")); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, "custom.cjs"), []byte("private server code"), 0600); err != nil {
				t.Fatal(err)
			}
			pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicDir: dir, AllowMissingBuild: partial, Renderer: pbssr.Config{BundlePath: filepath.Join(dir, "custom.cjs")}})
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
	if err := os.WriteFile(filepath.Join(dir, "compiled", "app.cjs"), []byte(`globalThis.CustomApp=(request,ctx)=>new Response(ctx.template);`), 0600); err != nil {
		t.Fatal(err)
	}
	manifest := pbssr.BuildManifest{Version: 1, Entry: "compiled/app.cjs", GlobalName: "CustomApp", Template: "page.html", Base: "/"}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(pbssr.BuildManifestPath)), data, 0600); err != nil {
		t.Fatal(err)
	}
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicDir: dir})
	mux := buildTestMux(t, app)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 || w.Body.String() != "<main>custom template</main>" {
		t.Fatalf("descriptor ignored: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{"/compiled/app.cjs", "/compiled/app.cjs.map", "/server/pbssr-manifest.json", "/.vite/manifest.json"} {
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
		"compiled/app.cjs":      {Data: []byte(`globalThis.Embedded=(req,ctx)=>new Response(ctx.template);`)},
		pbssr.BuildManifestPath: {Data: []byte(`{"version":1,"entry":"compiled/app.cjs","template":"index.html","globalName":"Embedded","base":"/"}`)},
	}
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicFS: files})
	mux := buildTestMux(t, app)
	for path, want := range map[string]int{"/": 200, "/assets/app.js": 200, "/compiled/app.cjs": 404, "/server/pbssr-manifest.json": 404} {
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
		"server/pbssr-manifest.json": {Data: []byte(`{"version":1,"entry":"server/entry-server.cjs","globalName":"__PB_SSR__","template":"server/template.html"}`)},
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
