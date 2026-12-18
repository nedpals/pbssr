package pbssr_test

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func ExampleNew() {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"message":"from go api"}`)
	})

	renderer := pbssr.New(pbssr.Config{Execution: pbssr.Auto(),
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("entry-server.cjs", []byte(`
				globalThis.__PB_SSR__ = {
					async fetch(request) {
						const res = await fetch("/api/greeting");
						const data = await res.json();
						return new Response("<h1>" + data.message + "</h1>", {
							headers: { "content-type": "text/html; charset=utf-8" },
						});
					},
				};
			`)),
		},
		Fetch: fetch.Config{
			AllowFetch: func(r *http.Request) bool {
				return strings.HasPrefix(r.URL.Path, "/api/")
			},
			Handler: api,
		},
	})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = renderer.Shutdown(ctx)
	}()

	req := httptest.NewRequest(http.MethodGet, "https://example.test/", nil)
	res, err := renderer.Fetch(req, pbssr.FetchOptions{Origin: "https://example.test"})
	if err != nil {
		log.Fatal(err)
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.StatusCode, string(body))
	// Output: 200 <h1>from go api</h1>
}

func ExampleNewSite() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/greeting", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"greeting":"hello net/http"}`)
	})

	distFS := fstest.MapFS{
		"server/ssr/pbssr-manifest.json": {Data: []byte(`{
			"version": 2,
			"kind": "ssr",
			"entry": "server/ssr/entry-server.cjs",
			"global": "__PB_SSR__",
			"clientDir": "client",
			"template": "client/index.html"
		}`)},
		"client/index.html": {Data: []byte(`<!doctype html><html><body><div id="app"><!--ssr-outlet--></div></body></html>`)},
		"server/ssr/entry-server.cjs": {Data: []byte(`
			globalThis.__PB_SSR__ = {
				async fetch(request) {
					const res = await fetch("/api/greeting");
					const data = await res.json();
					return new Response("<main>" + data.greeting + "</main>", {
						headers: { "content-type": "text/html; charset=utf-8" },
					});
				},
			};
		`)},
	}

	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicFS: distFS,
		Origin:   "https://example.test",
		Handler:  mux,
		Renderer: pbssr.Config{
			Fetch: fetch.Config{
				AllowFetch: func(r *http.Request) bool {
					return strings.HasPrefix(r.URL.Path, "/api/")
				},
			},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = site.Shutdown(ctx)
	}()

	mux.Handle("/", site)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://example.test/about", nil))
	fmt.Println(rec.Code, rec.Body.String())
	// Output: 200 <main>hello net/http</main>
}

func ExampleResponseCache_Handler() {
	renderer := pbssr.New(pbssr.Config{Runtime: runtime.Config{Bundle: runtime.BundleFile("dist/server/ssr/entry-server.cjs")}})
	defer renderer.Close()
	cached := pbssr.NewResponseCache(renderer, pbssr.CacheConfig{TTL: time.Minute})
	defer cached.Close()
	mux := http.NewServeMux()
	mux.Handle("GET /events/", cached.Handler(pbssr.HandlerOptions{}))
	mux.Handle("/", pbssr.Handler(renderer, pbssr.HandlerOptions{}))
}
