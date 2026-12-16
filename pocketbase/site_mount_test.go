package pocketbase_test

import (
	"fmt"
	"github.com/nedpals/playground/pbssr/fetch"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/router"
)

func TestMountedSitesOwnTheirRoutesAndBuilds(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		e.Router.GET("/api/shared-test", func(re *core.RequestEvent) error {
			return re.String(http.StatusOK, "shared")
		})
		return e.Next()
	})

	register := func(name, mount string) {
		pbadapter.RegisterSite(app, pbadapter.SiteConfig{
			MountPath: mount,
			Renderer: pbssr.Config{
				Fetch: fetch.Config{
					AllowFetch: allowFixtureRoutes("GET /api/shared-test", "GET /console/login"),
				},
			},
			PublicFS: fstest.MapFS{
				"index.html":    {Data: []byte("<html>" + name + "-shell</html>")},
				"assets/app.js": {Data: []byte(name + "-asset")},
				"server/ssr/entry-server.cjs": {Data: []byte(fmt.Sprintf(`globalThis.__PB_SSR__ = {
  async fetch(req, context) {
    const path = new URL(req.url).pathname;
    if (path.endsWith('/fallback')) throw new Error('fallback');
    const data = await fetch('/api/shared-test');
    const guarded = await fetch('/console/login?subrequest=1');
    return new Response(%q + '|' + path + '|' + (context.route || 'catchall') + '|' +
      await data.text() + '|' + guarded.status,
      { headers: { 'content-type': 'text/html', 'x-frontend': %q, 'cache-control': 'public, max-age=60' } });
  }
};`, name, name))},
			},
			Routes: func(routes *router.RouterGroup[*core.RequestEvent], site *pbadapter.Site) {
				routes.GET("/login", site.Handle(func(re *core.RequestEvent, render pbadapter.RenderPage) error {
					if re.Request.URL.Query().Has("subrequest") {
						t.Error("explicit page handler ran for SSR subrequest")
					}
					if re.Request.URL.Query().Has("redirect") {
						return re.Redirect(http.StatusFound, strings.TrimSuffix(mount, "/")+"/welcome")
					}
					re.Response.Header().Set("Cache-Control", "no-store")
					return render(pbssr.FetchOptions{Context: map[string]any{"route": "login"}})
				}))
			},
		})
	}
	register("main", "")
	register("console", "/console/")
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		MountPath: "/missing", PublicDir: t.TempDir() + "/not-built", AllowMissingBuild: true,
	})

	mux := buildTestMux(t, app)
	for _, tc := range []struct {
		method, path                    string
		status                          int
		body, frontend, cache, location string
	}{
		{http.MethodGet, "/login", 200, "main|/login|login|shared|404", "main", "private, no-store", ""},
		{http.MethodGet, "/console/login", 200, "console|/console/login|login|shared|404", "console", "private, no-store", ""},
		{http.MethodHead, "/console/login", 200, "", "console", "private, no-store", ""},
		{http.MethodGet, "/console/login?redirect=1", 302, "", "", "", "/console/welcome"},
		{http.MethodGet, "/console/home", 200, "console|/console/home|catchall|shared|404", "console", "private, no-store", ""},
		{http.MethodGet, "/console?x=1", 307, "", "", "", "/console/?x=1"},
		{http.MethodGet, "/assets/app.js", 200, "main-asset", "", "public, max-age=31536000, immutable", ""},
		{http.MethodGet, "/console/assets/app.js", 200, "console-asset", "", "public, max-age=31536000, immutable", ""},
		{http.MethodGet, "/console/index.html", 200, "<html>console-shell</html>", "", "no-cache", ""},
		{http.MethodGet, "/fallback", 500, "", "", "private, no-store", ""},
		{http.MethodGet, "/console/fallback", 500, "", "", "private, no-store", ""},
		{http.MethodGet, "/console/server/entry-server.cjs", 404, "", "", "", ""},
		{http.MethodGet, "/missing/login", 404, "", "", "", ""},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != tc.status ||
				(tc.status == 200 && w.Body.String() != tc.body) ||
				w.Header().Get("X-Frontend") != tc.frontend ||
				w.Header().Get("Cache-Control") != tc.cache ||
				w.Header().Get("Location") != tc.location {
				t.Fatalf("response = %d %q %v", w.Code, w.Body.String(), w.Header())
			}
		})
	}
}

func TestSiteRejectsConflictingMounts(t *testing.T) {
	for _, mounts := range [][]string{{"/api/console"}, {"/_/console"}, {"/{var}"}, {"/console", "/console/"}} {
		t.Run(strings.Join(mounts, ","), func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()

			for _, mount := range mounts {
				pbadapter.RegisterSite(app, pbadapter.SiteConfig{
					MountPath: mount,
					PublicFS:  fstest.MapFS{"index.html": {Data: []byte("<html>shell</html>")}},
				})
			}
			routes, err := apis.NewRouter(app)
			if err != nil {
				t.Fatal(err)
			}
			if err := app.OnServe().Trigger(&core.ServeEvent{App: app, Router: routes}); err == nil {
				t.Fatal("expected conflicting or invalid mount to fail registration")
			}
		})
	}
}
