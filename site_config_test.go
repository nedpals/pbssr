package pbssr

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestSiteComposedSource(t *testing.T) {
	for _, reload := range []bool{false, true} {
		files := fstest.MapFS{
			"index.html":    {Data: []byte("template")},
			"custom.js":     {Data: []byte(`globalThis.app = async req => new Response("A:"+req.url+":"+(await (await fetch("/api")).text()))`)},
			"custom.js.map": {Data: []byte("private")},
		}
		bundle := runtime.BundleFS(files, "custom.js")
		want := "A:https://app.example/page:site"
		if reload {
			bundle = bundle.WithDevReload()
			want = "B"
		}
		site, err := NewSite(SiteConfig{
			PublicFS: files, Dev: !reload, Origin: "https://app.example", Warmup: 1,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "site") }),
			Renderer: Config{
				Runtime: runtime.Config{
					Bundle:     bundle,
					GlobalName: "app",
				},
				Fetch: fetch.Config{
					AllowFetch: func(r *http.Request) bool { return r.Method == "GET" && r.URL.Path == "/api" },
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer site.Close()
		if err := site.Validate(t.Context()); err != nil {
			t.Fatal(err)
		}
		render := func(want string) {
			w := httptest.NewRecorder()
			site.ServeHTTP(w, httptest.NewRequest("GET", "https://spoof.example/page", nil))
			if got := w.Body.String(); got != want || w.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatalf("reload=%v got %q %v, want %q", reload, got, w.Header(), want)
			}
		}
		render("A:https://app.example/page:site")
		files["custom.js"].Data = []byte(`globalThis.app = () => new Response("B")`)
		render(want)
		for _, path := range []string{"/custom.js", "/custom.js.map"} {
			w := httptest.NewRecorder()
			site.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			if w.Code != 404 {
				t.Fatalf("served %s", path)
			}
		}
	}
}

func TestSiteExplicitDiskBundlePrivate(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "client"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "server"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "client", "index.html"), []byte("shell"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server", "app.js"), []byte("globalThis.__PB_SSR__ = () => new Response('ok')"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server", "app.js.map"), []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/app.js","global":"__PB_SSR__","template":"client/index.html"}`
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(BuildManifestPath)), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	site, err := NewSite(SiteConfig{PublicDir: dir, Renderer: Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFile(filepath.Join(dir, "server", "app.js")),
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()
	if err := site.Validate(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app.js", "app.js.map"} {
		if _, err := fs.ReadFile(site.StaticFS(), name); err == nil {
			t.Fatalf("read %s", name)
		}
	}
}
