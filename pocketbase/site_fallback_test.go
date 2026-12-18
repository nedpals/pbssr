package pocketbase_test

import (
	"errors"
	"fmt"
	"github.com/nedpals/playground/pbssr/runtime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/router"
)

const siteFallbackBundle = `globalThis.__PB_SSR__ = {fetch(req) {
  switch (new URL(req.url).pathname) {
    case '/throw': throw new Error('internal detail');
    case '/503': return new Response('ssr unavailable', {status: 503, headers: {'Retry-After': '60'}});
    case '/json': return new Response('{"page":true}', {headers: {'Content-Type': 'application/json'}});
    case '/denied': return new Response('denied', {status: 403, headers: {'Content-Type': 'text/plain'}});
    case '/private-missing': return new Response('hidden', {status: 404, headers: {'Content-Type': 'text/plain'}});
    case '/redirect': return Response.redirect('https://example.test/login', 303);
  }
  return new Response('unexpected render');
}};`

func TestPocketBaseSiteFallbackPolicy(t *testing.T) {
	for _, mode := range []string{"default", "shell", "callback", "unavailable shell"} {
		t.Run(mode, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Cleanup)
			files := fstest.MapFS{
				"index.html":                     {Data: []byte("shell marker")},
				"server/ssr/pbssr-manifest.json": {Data: []byte(`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","global":"__PB_SSR__","template":"server/template.html"}`)},
				"server/template.html":           {Data: []byte("template marker")},
				"server/ssr/entry-server.cjs":    {Data: []byte(siteFallbackBundle)},
			}
			if mode == "unavailable shell" {
				delete(files, "index.html")
			}
			cfg := pbadapter.SiteConfig{
				PublicFS:        files,
				FallbackToShell: mode != "default",
				Handler: pbadapter.HandlerOptions{
					FallbackOn5xx: mode != "default",
					Options: func(re *core.RequestEvent) (pbssr.FetchOptions, error) {
						opts := pbssr.FetchOptions{}
						switch re.Request.URL.Path {
						case "/auth-required":
							re.Response.Header().Set("WWW-Authenticate", "Bearer")
							return opts, fmt.Errorf("page authorization: %w", router.NewUnauthorizedError("", nil))
						case "/not-allowed":
							return opts, router.NewForbiddenError("", nil)
						case "/auth-failed":
							return opts, errors.New("internal authorization failure")
						case "/auth-redirect":
							re.Response.Header().Set("Cache-Control", "private, no-store")
							if err := re.Redirect(http.StatusSeeOther, "/login"); err != nil {
								return opts, err
							}
							return opts, errors.New("authorization ended the request")
						}
						return opts, nil
					},
				},
			}
			if mode == "callback" {
				cfg.Handler.Fallback = func(re *core.RequestEvent, err error) error {
					var statusErr *pbssr.PageStatusError
					if errors.As(err, &statusErr) {
						return re.String(http.StatusBadGateway, fmt.Sprintf("fallback status %d", statusErr.StatusCode))
					}
					if !strings.Contains(err.Error(), "internal detail") {
						t.Errorf("unexpected fallback error %v", err)
					}
					return re.String(http.StatusBadGateway, "render fallback")
				}
			}
			pbadapter.RegisterSite(app, cfg)
			mux := buildTestMux(t, app)
			assertResponse := func(path string, code int, body, header, value string) {
				t.Helper()
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
				result := w.Result()
				defer result.Body.Close()
				wantControl := "private, no-store"
				if body == "shell marker" {
					wantControl = "no-store"
				}
				if w.Code != code || !strings.Contains(w.Body.String(), body) || strings.Contains(w.Body.String(), "internal detail") ||
					result.Header.Get(header) != value || result.Header.Get("Cache-Control") != wantControl {
					t.Errorf("%s = %d %q %v", path, w.Code, w.Body.String(), result.Header)
				}
			}

			switch mode {
			case "shell":
				for _, path := range []string{"/throw", "/503"} {
					assertResponse(path, 200, "shell marker", "Retry-After", "")
				}
				assertResponse("/json", 200, `{"page":true}`, "Content-Type", "application/json")
			case "callback":
				assertResponse("/throw", 502, "render fallback", "Retry-After", "")
				assertResponse("/503", 502, "fallback status 503", "Retry-After", "")
				assertResponse("/json", 200, `{"page":true}`, "Content-Type", "application/json")
			default:
				assertResponse("/throw", 500, `"status":500`, "X-PBSSR-Fallback", "")
				assertResponse("/503", 503, "ssr unavailable", "Retry-After", "60")
				assertResponse("/json", 200, `{"page":true}`, "Content-Type", "application/json")
			}
			assertResponse("/auth-required", 401, `"status":401`, "WWW-Authenticate", "Bearer")
			assertResponse("/not-allowed", 403, `"status":403`, "X-PBSSR-Fallback", "")
			assertResponse("/auth-failed", 500, `"status":500`, "X-PBSSR-Fallback", "")
			assertResponse("/auth-redirect", 303, "", "Location", "/login")
			assertResponse("/denied", 403, "denied", "X-PBSSR-Fallback", "")
			assertResponse("/private-missing", 404, "hidden", "X-PBSSR-Fallback", "")
			assertResponse("/redirect", 303, "", "Location", "https://example.test/login")
		})
	}
}

func TestPocketBaseHandlerOptionErrorPreservesAuthorizationStatus(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	renderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(siteFallbackBundle)).WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = renderer.Close() })
	denied := router.NewForbiddenError("", nil)
	handler := pbadapter.Handler(renderer, pbadapter.HandlerOptions{
		Options: func(*core.RequestEvent) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{}, denied
		},
		Fallback: func(*core.RequestEvent, error) error {
			t.Error("fallback ran after authorization failed")
			return nil
		},
	})
	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		e.Router.GET("/protected", handler)
		return e.Next()
	})
	w := httptest.NewRecorder()
	buildTestMux(t, app).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/protected", nil))
	if w.Code != http.StatusForbidden || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("authorization response = %d %s %v", w.Code, w.Body, w.Header())
	}
}
