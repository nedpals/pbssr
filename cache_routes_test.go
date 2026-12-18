package pbssr

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr/runtime"
)

func TestAllowCacheRoutes(t *testing.T) {
	for _, pattern := range []string{"POST /events", "PUT /events", "events", "GET /events/{a}/{a}", "GET /a/../events", "GET /events?x=1", "/events?x=1"} {
		if _, err := AllowCacheRoutes(pattern); err == nil {
			t.Errorf("accepted %q", pattern)
		}
	}
	allow, err := AllowCacheRoutes("GET /events/{slug}", "HEAD /events/", "/newsletter/{slug}")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/events/launch", true}, {"GET", "https://example.test/events/launch", true}, {"GET", "https://example.test/events/launch?", false}, {"HEAD", "/events/", true},
		{"GET", "/newsletter/issue-1", true}, {"HEAD", "/newsletter/issue-1", true}, {"POST", "/newsletter/issue-1", false},
		{"HEAD", "/events/launch", false}, {"GET", "/events/launch?q=1", false}, {"GET", "/events/%61", false},
		{"GET", "/events/a%20b", false}, {"GET", "/events/%2f", false}, {"GET", "/join/token", false},
		{"GET", "/events/..", false}, {"GET", "/events/", false}, {"POST", "/events/launch", false},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if got := allow(req); got != tc.want {
			t.Errorf("%s %s returned %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestRouteComposition(t *testing.T) {
	allow, err := AllowCacheRoutes("GET /events/{slug}")
	if err != nil {
		t.Fatal(err)
	}
	site, err := NewSite(SiteConfig{PublicFS: fstest.MapFS{"index.html": {Data: []byte("index")}, "server/ssr/entry-server.cjs": {Data: []byte(counterJS)}}, Cache: &CacheConfig{Allow: allow}})
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()
	cache := site.Cache()
	for _, target := range []string{"/events/a", "/events/a", "/events/a?q=1", "/join/secret", "/join/secret"} {
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
		if w.Code != 200 || w.Header().Get("Cache-Control") != privateCacheControl {
			t.Fatalf("%s %v", target, w.Result())
		}
	}
	if st := cache.Stats(); st.Hits != 1 || st.Misses != 1 || st.Bypasses != 3 {
		t.Fatal(st)
	}
	for _, handler := range []http.Handler{cache.Handler(HandlerOptions{}), Handler(site.Renderer(), HandlerOptions{Cache: cache}), http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := cache.ServeFetch(w, req, FetchOptions{}); err != nil {
			t.Fatal(err)
		}
	})} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/events/b", nil))
		if w.Code != 200 || w.Body.String() != "1" || w.Header().Get("Cache-Control") != privateCacheControl {
			t.Fatal(w.Result())
		}
	}
	before := site.Renderer().Stats()
	if st := cache.Stats(); st.Hits != 3 || st.Misses != 2 {
		t.Fatal(st)
	}
	for _, h := range []http.Handler{cache.Handler(HandlerOptions{Stream: true}), cache.Handler(HandlerOptions{})} {
		w := httptest.NewRecorder()
		w.Header().Set("Set-Cookie", "host=1")
		h.ServeHTTP(w, httptest.NewRequest("GET", "/events/b", nil))
	}
	if cache.Stats().Bypasses != 5 || site.Renderer().Stats().TotalRenders != before.TotalRenders+2 {
		t.Fatal(cache.Stats())
	}
}

func TestCacheControlWhenUnset(t *testing.T) {
	for _, tc := range []struct{ host, js, want string }{
		{"", "", privateCacheControl},
		{"private, max-age=60", "", "private, max-age=60"},
		{"public, max-age=0, must-revalidate", "", "public, max-age=0, must-revalidate"},
		{"", "public, max-age=0, must-revalidate", "public, max-age=0, must-revalidate"},
		{"", "private, max-age=60", "private, max-age=60"},
		{"", "public, max-age=300", "public, max-age=300"},
	} {
		t.Run(tc.host+"_"+tc.js, func(t *testing.T) {
			js := fmt.Sprintf(`globalThis.__PB_SSR__={fetch(){const cc=%q;return new Response("ok",{headers:cc?{"cache-control":cc}:{}})}}`, tc.js)
			r := New(Config{Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry", []byte(js))}})
			defer r.Close()
			c := NewResponseCache(r, CacheConfig{})
			defer c.Close()
			for _, path := range []string{"fetch", "stream", "handler", "cache", "cache-hit", "cache-options"} {
				req := httptest.NewRequest("GET", "/page", nil)
				w := httptest.NewRecorder()
				opts := FetchOptions{}
				if tc.host != "" {
					w.Header().Set("Cache-Control", tc.host)
					opts.HostResponseHeaders = w.Header().Clone()
				}
				var err error
				var got http.Header
				switch path {
				case "fetch", "cache-options":
					var res *http.Response
					if path == "fetch" {
						res, err = r.Fetch(req, opts)
					} else {
						res, err = c.Fetch(req, opts)
					}
					if err == nil {
						res.Body.Close()
						got = res.Header
					}
				case "stream":
					err = r.ServeFetch(w, req, FetchOptions{})
					got = w.Result().Header
				case "handler":
					Handler(r, HandlerOptions{}).ServeHTTP(w, req)
					got = w.Result().Header
				default:
					err = c.ServeFetch(w, req, FetchOptions{})
					got = w.Result().Header
				}
				if err != nil || got.Get("Cache-Control") != tc.want || len(got.Values("Cache-Control")) != 1 {
					t.Errorf("%s %v %v", path, got, err)
				}
			}
			if st := c.Stats(); (tc.want == "private, max-age=60" || tc.want == "public, max-age=0, must-revalidate") && st.Entries != 0 {
				t.Fatal(st)
			}
		})
	}
}

func TestCachedPageDoesNotAuthorizeNestedPage(t *testing.T) {
	var site *Site
	classify := func(req *http.Request, _ FetchOptions) bool {
		if req.URL.Path == "/r/1" {
			nested := httptest.NewRequestWithContext(req.Context(), "GET", "/join/token", nil)
			if err := site.ServePage(httptest.NewRecorder(), nested, FetchOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		return true
	}
	var err error
	site, err = NewSite(SiteConfig{
		PublicFS: fstest.MapFS{"index.html": {Data: []byte("index")}, "server/ssr/entry-server.cjs": {Data: []byte(counterJS)}},
		Cache:    &CacheConfig{},
		Renderer: Config{Execution: AutoConfig{Classify: classify}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()
	if err := site.ServeCachedPage(httptest.NewRecorder(), httptest.NewRequest("GET", "/r/1", nil), FetchOptions{}); err != nil {
		t.Fatal(err)
	}
	if st := site.Cache().Stats(); st.Bypasses != 1 || st.Entries != 1 {
		t.Fatal(st)
	}
}
