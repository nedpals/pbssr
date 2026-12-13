package fetch_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestAllowRoutesValidation(t *testing.T) {
	for _, pattern := range []string{"", "GET", "get /x", "GET  /x", "GET x", "GET /a//b", "GET /a/..", "GET /a/%2f", "GET /a?x=1", "GET /a/{x...}", "GET /a/{}", "GET /a/{1x}", "GET /a/{x}/{x}", "GET /a/pre{x}", "GET /a/{x"} {
		t.Run(pattern, func(t *testing.T) {
			if _, err := fetch.AllowRoutes(pattern); err == nil {
				t.Fatal("accepted invalid pattern")
			}
		})
	}
}

func TestAllowRoutes(t *testing.T) {
	allow, err := fetch.AllowRoutes("GET /", "GET /api/site/info", "GET /api/site/issues/{slug}", "POST /api/site/issues/{slug}", "GET /exact/")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		method, path, raw, uri, query string
		want                          bool
	}{
		{"GET", "/", "", "", "", true}, {"GET", "/api/site/info", "", "", "q=1", true},
		{"HEAD", "/api/site/info", "", "", "", false}, {"get", "/api/site/info", "", "", "", false},
		{"GET", "/api/site/issues/december", "", "", "", true}, {"POST", "/api/site/issues/december", "", "", "", true},
		{"GET", "/api/site/issues/", "", "", "", false}, {"GET", "/api/site/issues/a/b", "", "", "", false},
		{"GET", "/api/site/issues/..", "", "", "", false}, {"GET", "/api/site/issues/.", "", "", "", false},
		{"GET", "/api/site/issues/a\\b", "", "", "", false}, {"GET", "/api/site/issues/%2Fsecret", "", "", "", false},
		{"GET", "/api/site/issues/a/b", "/api/site/issues/a%2Fb", "", "", false},
		{"GET", "/api/site/issues/a", "/incorrect%zz", "", "", false},
		{"GET", "/api/site/issues/a", "", "/api/site/issues/b", "", false},
		{"GET", "/api/site/issues/a", "", "/api/site/issues/a?q=1", "q=1", true},
		{"GET", "/exact/", "", "", "", true}, {"GET", "/exact", "", "", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.method+" "+tc.path+" "+tc.raw+" "+tc.uri, func(t *testing.T) {
			req := &http.Request{Method: tc.method, URL: &url.URL{Path: tc.path, RawPath: tc.raw, RawQuery: tc.query}, RequestURI: tc.uri}
			if got := allow(req); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
	if allow(nil) || allow(&http.Request{}) || allow(&http.Request{Method: "GET", URL: &url.URL{Path: "/", Opaque: "other"}}) {
		t.Fatal("accepted nil request or URL")
	}
	none, err := fetch.AllowRoutes()
	if err != nil || none(&http.Request{Method: "GET", URL: &url.URL{Path: "/"}}) {
		t.Fatal("empty policy should deny")
	}
}

func TestAllowRoutesFetchIntegration(t *testing.T) {
	allow, err := fetch.AllowRoutes("GET /api/items/{id}")
	if err != nil {
		t.Fatal(err)
	}
	rt := newTestRuntime(t, authorizationBundle, fetch.Config{AllowFetch: allow, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })})
	for _, tc := range []struct{ target, method, want string }{
		{"/api/items/one?view=full", "GET", "204:"},
		{"/api/items/one", "POST", "denied"},
		{"/api/items/one/two", "GET", "denied"},
		{"/api/items/a%2Fb", "GET", "denied"},
	} {
		got, err := runtime.Call[string](rt, t.Context(), "request", tc.target, map[string]string{"method": tc.method})
		if err != nil || got != tc.want {
			t.Errorf("%s %s: got %q, err %v, want %q", tc.method, tc.target, got, err, tc.want)
		}
	}
}
