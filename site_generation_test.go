package pbssr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBuildManifestGenerationContract(t *testing.T) {
	raw := `{
		"version": 2,
		"kind": "ssr",
		"clientDir": "client",
		"entry": "server/ssr/entry-server.cjs",
		"global": "__PB_SSR__",
		"template": "client/index.html",
		"generation": {
			"id": "gen-1",
			"dir": "server/ssr/.pbssr-generations/gen-1",
			"entry": "server/ssr/.pbssr-generations/gen-1/entry-server.cjs",
			"map": "server/ssr/.pbssr-generations/gen-1/entry-server.cjs.map",
			"template": "server/ssr/.pbssr-generations/gen-1/index.html"
		}
	}`
	manifest, err := LoadTargetManifest(manifestFS(SSRManifestPath, raw), ManifestKindSSR)
	if err != nil {
		t.Fatalf("LoadTargetManifest: %v", err)
	}
	if manifest.GenerationID() != "gen-1" ||
		manifest.EffectiveEntry() != "server/ssr/.pbssr-generations/gen-1/entry-server.cjs" ||
		manifest.EffectiveMap() != "server/ssr/.pbssr-generations/gen-1/entry-server.cjs.map" ||
		manifest.EffectiveTemplate() != "server/ssr/.pbssr-generations/gen-1/index.html" {
		t.Fatalf("unexpected effective generation paths: %+v", manifest)
	}

	// A manifest without an immutable generation keeps using its stable paths.
	stable, err := LoadTargetManifest(manifestFS(SSRManifestPath,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","global":"app","template":"client/index.html","clientDir":"client"}`), ManifestKindSSR)
	if err != nil {
		t.Fatal(err)
	}
	if stable.GenerationID() != "" || stable.EffectiveEntry() != "server/ssr/entry-server.cjs" || stable.EffectiveTemplate() != "client/index.html" {
		t.Fatalf("unexpected stable effective paths: %+v", stable)
	}

	base := func(mutate func(map[string]any)) []byte {
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		mutate(m)
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	generation := func(m map[string]any) map[string]any {
		return m["generation"].(map[string]any)
	}
	invalid := []struct {
		name string
		data []byte
		want string
	}{
		{"missing id", base(func(m map[string]any) { generation(m)["id"] = "" }), "generation id"},
		{"traversal id", base(func(m map[string]any) { generation(m)["id"] = "../gen" }), "invalid generation id"},
		{"escaping dir", base(func(m map[string]any) { generation(m)["dir"] = "../outside" }), "invalid generation directory"},
		{"outside server", base(func(m map[string]any) {
			g := generation(m)
			g["dir"] = "public/gens/gen-1"
			g["entry"] = "public/gens/gen-1/entry-server.cjs"
			g["map"] = "public/gens/gen-1/entry-server.cjs.map"
			g["template"] = "public/gens/gen-1/index.html"
		}), "must live under the private server/ directory"},
		{"entry outside dir", base(func(m map[string]any) { generation(m)["entry"] = "server/other.cjs" }), "must be inside generation directory"},
		{"missing ssr template", base(func(m map[string]any) { delete(generation(m), "template") }), "generation template path"},
		{"client overlap", base(func(m map[string]any) {
			m["clientDir"] = "client"
			g := generation(m)
			g["dir"] = "client/.pbssr-generations/gen-1"
			g["entry"] = "client/.pbssr-generations/gen-1/entry-server.cjs"
			g["map"] = "client/.pbssr-generations/gen-1/entry-server.cjs.map"
			g["template"] = "client/.pbssr-generations/gen-1/index.html"
		}), "overlaps clientDir"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadTargetManifest(manifestFS(SSRManifestPath, string(tc.data)), ManifestKindSSR)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func writeSiteGeneration(t *testing.T, root, id string) {
	t.Helper()
	dir := filepath.Join(root, "server", "ssr", ".pbssr-generations", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bundle := `globalThis.__PB_SSR__ = {
		fetch(req, ctx) {
			return new Response(ctx.template.replace("<!--ssr-->", "BUNDLE-` + id + `"), {
				status: 200,
				headers: { "content-type": "text/html; charset=utf-8" },
			});
		},
	};`
	if err := os.WriteFile(filepath.Join(dir, "entry-server.cjs"), []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "entry-server.cjs.map"), []byte(`{"version":3,"sources":["src/entry.ts"],"names":[],"mappings":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	template := "<!doctype html><html><body>TEMPLATE-" + id + "<!--ssr--></body></html>"
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(template), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"version":   2,
		"kind":      "ssr",
		"clientDir": "client",
		"entry":     "server/ssr/entry-server.cjs",
		"global":    "__PB_SSR__",
		"template":  "client/index.html",
		"generation": map[string]any{
			"id":       id,
			"dir":      "server/ssr/.pbssr-generations/" + id,
			"entry":    "server/ssr/.pbssr-generations/" + id + "/entry-server.cjs",
			"map":      "server/ssr/.pbssr-generations/" + id + "/entry-server.cjs.map",
			"template": "server/ssr/.pbssr-generations/" + id + "/index.html",
		},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pbssr-manifest.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func swapSiteGenerationPointer(t *testing.T, root, id string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "server", "ssr", ".pbssr-generations", id, "pbssr-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(root, "server", "ssr", "pbssr-manifest.json")
	if err := os.MkdirAll(filepath.Dir(manifestPath), 0o755); err != nil {
		t.Fatal(err)
	}
	tmp := manifestPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, manifestPath); err != nil {
		t.Fatal(err)
	}
}

func setupSiteGenerations(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "client"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "client", "index.html"), []byte("<html><body>SHELL<!--ssr--></body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeSiteGeneration(t, root, "gen-1")
	writeSiteGeneration(t, root, "gen-2")
	swapSiteGenerationPointer(t, root, "gen-1")
	return root
}

func TestSiteGenerationDevPinsConsistentRevision(t *testing.T) {
	root := setupSiteGenerations(t)
	site, err := NewSite(SiteConfig{PublicDir: root, Dev: true, FallbackToShell: true})
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}
	defer site.Close()

	if err := site.Validate(t.Context()); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	render := func() string {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		site.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET / = %d %q", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	assertConsistent := func(wantGen string) {
		body := render()
		gen := strings.TrimPrefix(wantGen, "BUNDLE-")
		if !strings.Contains(body, "TEMPLATE-"+gen) || !strings.Contains(body, "BUNDLE-"+gen) {
			t.Fatalf("inconsistent generation response: %q (want gen %s)", body, gen)
		}
	}

	assertConsistent("BUNDLE-gen-1")

	swapSiteGenerationPointer(t, root, "gen-2")
	assertConsistent("BUNDLE-gen-2")

	// Concurrent publication while requests are in flight must never mix template
	// content from one generation with bundle output from another.
	stop := make(chan struct{})
	var readers sync.WaitGroup
	errs := make(chan string, 16)
	for r := 0; r < 4; r++ {
		readers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				body := render()
				gen1 := strings.Contains(body, "TEMPLATE-gen-1") && strings.Contains(body, "BUNDLE-gen-1")
				gen2 := strings.Contains(body, "TEMPLATE-gen-2") && strings.Contains(body, "BUNDLE-gen-2")
				if !gen1 && !gen2 {
					select {
					case errs <- body:
					default:
					}
					return
				}
			}
		})
	}
	for i := 0; i < 80; i++ {
		if i%2 == 0 {
			swapSiteGenerationPointer(t, root, "gen-1")
		} else {
			swapSiteGenerationPointer(t, root, "gen-2")
		}
	}
	close(stop)
	readers.Wait()
	close(errs)
	for body := range errs {
		t.Fatalf("mixed-generation response observed: %q", body)
	}
}

func TestSiteProductionGenerationPinsManifestAtConstruction(t *testing.T) {
	root := setupSiteGenerations(t)
	site, err := NewSite(SiteConfig{PublicDir: root})
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}
	defer site.Close()
	swapSiteGenerationPointer(t, root, "gen-2")

	w := httptest.NewRecorder()
	site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET / = %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "TEMPLATE-gen-1") || !strings.Contains(w.Body.String(), "BUNDLE-gen-1") {
		t.Fatalf("production site did not stay pinned to its initial generation: %q", w.Body.String())
	}
}

func TestSiteGenerationDirectHTTPPrivatePathsReturn404(t *testing.T) {
	root := setupSiteGenerations(t)
	if err := os.MkdirAll(filepath.Join(root, "server", "email", ".pbssr-generations", "gen-e"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "server", "email", ".pbssr-generations", "gen-e", "entry-email.cjs"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "server", "email", "entry-email.cjs"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "server", "email", "entry-email.cjs.map"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "server", "email", "pbssr-manifest.json"), []byte(`{"version":2,"kind":"email","entry":"server/email/entry-email.cjs","global":"__PB_EMAIL__"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "server", "library", ".pbssr-generations", "gen-l"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "server", "library", "entry-library.cjs"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "server", "library", "pbssr-manifest.json"), []byte(`{"version":2,"kind":"library","entry":"server/library/entry-library.cjs","global":"__PB_LIBRARY__"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	site, err := NewSite(SiteConfig{PublicDir: root, Dev: true})
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}
	defer site.Close()

	for _, privatePath := range []string{
		"/server/ssr/.pbssr-generations/gen-1/entry-server.cjs",
		"/server/ssr/.pbssr-generations/gen-1/entry-server.cjs.map",
		"/server/ssr/.pbssr-generations/gen-1/index.html",
		"/server/ssr/.pbssr-generations/gen-1/pbssr-manifest.json",
		"/server/ssr/entry-server.cjs",
		"/server/ssr/entry-server.cjs.map",
		"/server/ssr/pbssr-manifest.json",
		"/server/email/.pbssr-generations/gen-e/entry-email.cjs",
		"/server/email/entry-email.cjs",
		"/server/email/entry-email.cjs.map",
		"/server/email/pbssr-manifest.json",
		"/server/library/.pbssr-generations/gen-l/entry-library.cjs",
		"/server/library/entry-library.cjs",
		"/server/library/pbssr-manifest.json",
		"/SERVER/ssr/.pbssr-generations/gen-1/entry-server.cjs",
	} {
		t.Run(privatePath, func(t *testing.T) {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				rec := httptest.NewRecorder()
				site.ServeHTTP(rec, httptest.NewRequest(method, privatePath, nil))
				if rec.Code != http.StatusNotFound {
					t.Fatalf("%s %s = %d, want 404 (body %q)", method, privatePath, rec.Code, rec.Body.String())
				}
				if strings.Contains(rec.Body.String(), "BUNDLE-") || strings.Contains(rec.Body.String(), "secret") {
					t.Fatalf("%s %s leaked private content: %q", method, privatePath, rec.Body.String())
				}
			}
		})
	}
}

func TestSiteGenerationOldTemplateKeepsOldHashedClientAssets(t *testing.T) {
	root := setupSiteGenerations(t)
	if err := os.MkdirAll(filepath.Join(root, "client", "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	for id, content := range map[string]string{"gen-1": "console.log('old')", "gen-2": "console.log('new')"} {
		dir := filepath.Join(root, "server", "ssr", ".pbssr-generations", id)
		oldAsset := filepath.Join(root, "client", "assets", "app-"+id+".js")
		if err := os.WriteFile(oldAsset, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		templatePath := filepath.Join(dir, "index.html")
		template := "<!doctype html><html><head><script type=\"module\" src=\"/assets/app-" + id + ".js\"></script></head><body>TEMPLATE-" + id + "<!--ssr--></body></html>"
		if err := os.WriteFile(templatePath, []byte(template), 0o600); err != nil {
			t.Fatal(err)
		}
		manifestPath := filepath.Join(dir, "pbssr-manifest.json")
		data, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		// Keep generation metadata in sync with the updated template path (same file name).
		if err := os.WriteFile(manifestPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	site, err := NewSite(SiteConfig{PublicDir: root})
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}
	defer site.Close()
	swapSiteGenerationPointer(t, root, "gen-2")

	// Production site pins gen-1; its template references app-gen-1.js while the
	// new deploy pointer points at gen-2. Both hashed assets remain fetchable.
	w := httptest.NewRecorder()
	site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "TEMPLATE-gen-1") || !strings.Contains(w.Body.String(), "/assets/app-gen-1.js") {
		t.Fatalf("pinned old template = %d %q", w.Code, w.Body.String())
	}
	for _, id := range []string{"gen-1", "gen-2"} {
		aw := httptest.NewRecorder()
		site.ServeHTTP(aw, httptest.NewRequest(http.MethodGet, "/assets/app-"+id+".js", nil))
		if aw.Code != http.StatusOK {
			t.Fatalf("GET /assets/app-%s.js = %d", id, aw.Code)
		}
	}
}

func TestSiteCacheRemainsValidAcrossEmailTargetRebuilds(t *testing.T) {
	root := setupSiteGenerations(t)
	site, err := NewSite(SiteConfig{
		PublicDir: root,
		Cache:     &CacheConfig{Allow: func(*http.Request) bool { return true }, TTL: time.Hour},
		Options: func(*http.Request) (FetchOptions, error) {
			return FetchOptions{CachePartition: "cache-gen-test"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}
	defer site.Close()

	render := func() string {
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET / = %d %q", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	first := render()
	if !strings.Contains(first, "BUNDLE-gen-1") {
		t.Fatalf("first body = %q", first)
	}
	// Rebuild only the email target (new manifest + generation) while the SSR
	// pointer/generation remain unchanged.
	emailDir := filepath.Join(root, "server", "email")
	if err := os.MkdirAll(filepath.Join(emailDir, ".pbssr-generations", "gen-e2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emailDir, ".pbssr-generations", "gen-e2", "entry-email.cjs"), []byte("globalThis.__PB_EMAIL__={render(){return{html:'x',text:'x'}},list(){return[]}};"), 0o600); err != nil {
		t.Fatal(err)
	}
	emailManifest := `{"version":2,"kind":"email","entry":"server/email/entry-email.cjs","global":"__PB_EMAIL__","generation":{"id":"gen-e2","dir":"server/email/.pbssr-generations/gen-e2","entry":"server/email/.pbssr-generations/gen-e2/entry-email.cjs"}}`
	if err := os.WriteFile(filepath.Join(emailDir, "pbssr-manifest.json"), []byte(emailManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	second := render()
	if second != first {
		t.Fatalf("second body = %q, want cached %q", second, first)
	}
	stats := site.Cache().Stats()
	if stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("cache stats after email rebuild = %+v, want 1 hit and 1 miss", stats)
	}
}
