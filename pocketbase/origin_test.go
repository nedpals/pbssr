package pocketbase_test

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/router"
)

func TestPocketBaseTrustedProxyPreservesRouteAuth(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	app.Settings().Meta.AppURL = ""

	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(users)
	record.SetEmail("proxy-auth@example.com")
	record.SetPassword("fixture-password")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	token, err := record.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := pbssr.NewTrustedProxyPolicy(
		[]netip.Addr{netip.MustParseAddr("192.0.2.10")}, []string{"https://edge.example"},
	)
	if err != nil {
		t.Fatal(err)
	}

	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		e.Router.GET("/api/private-origin", func(re *core.RequestEvent) error {
			return re.String(http.StatusOK, re.Request.Host)
		}).Bind(apis.RequireAuth("users"))
		return e.Next()
	})
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicFS: fstest.MapFS{
			"index.html": {Data: []byte("<html>shell</html>")},
			"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = {
				async fetch(req) {
					const api = await fetch("/api/private-origin");
					const remoteDenied = await fetch("https://spoof.example/api/private-origin")
						.then(() => false, () => true);
					const host = api.ok ? await api.text() : "-";
					return new Response(new URL(req.url).origin + "|" + api.status + "|" + host + "|" + remoteDenied,
						{headers: {"Content-Type": "text/html"}});
				}
			};`)},
		},
		Renderer: pbssr.Config{
			TrustedProxy: proxy,
			Fetch:        fetch.Config{AllowFetch: allowFixtureRoutes("GET /api/private-origin")},
		},
		Cache:           &pbssr.CacheConfig{},
		FallbackToShell: true,
		Routes: func(routes *router.RouterGroup[*core.RequestEvent], site *pbadapter.Site) {
			t.Cleanup(func() { _ = site.Close() })
			routes.GET("/selected", site.Handle(func(re *core.RequestEvent, render pbadapter.RenderPage) error {
				return render(pbssr.FetchOptions{
					Policy: pbssr.RenderPolicy{Visibility: pbssr.Public},
					SubrequestHeaders: http.Header{
						"Authorization": {re.Request.Header.Get("Authorization")},
					},
				})
			}))
			routes.GET("/stream", pbadapter.Handler(site.Renderer(), pbadapter.HandlerOptions{Stream: true}))
		},
	})
	mux := buildTestMux(t, app)

	for _, tc := range []struct {
		path, peer, host, want string
		status                 int
	}{
		{"/", "192.0.2.10:12345", "edge.example", "https://edge.example|401|-|true", http.StatusOK},
		{"/selected", "192.0.2.10:12345", "edge.example", "https://edge.example|200|edge.example|true", http.StatusOK},
		{"/stream", "192.0.2.10:12345", "edge.example", "https://edge.example|401|-|true", http.StatusOK},
		{"/selected", "192.0.2.11:12345", "edge.example", "http://127.0.0.1|200|127.0.0.1|true", http.StatusOK},
		{"/", "192.0.2.10:12345", "edge.example,spoof.example", "", http.StatusBadRequest},
		{"/stream", "192.0.2.10:12345", "spoof.example", "", http.StatusBadRequest},
	} {
		req := httptest.NewRequest(http.MethodGet, "https://spoof.example"+tc.path, nil)
		req.RemoteAddr = tc.peer
		req.Header.Set("X-Forwarded-Host", tc.host)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-For", "192.0.2.10")
		req.Header.Set("Authorization", token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != tc.status || tc.want != "" && rec.Body.String() != tc.want || strings.Contains(rec.Body.String(), "shell") {
			t.Fatalf("%s via %s host %q = %d %q, want %d %q", tc.path, tc.peer, tc.host, rec.Code, rec.Body.String(), tc.status, tc.want)
		}
		if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
			t.Fatalf("%s Cache-Control = %q, want private, no-store", tc.path, got)
		}
	}
}
