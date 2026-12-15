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
	"testing/fstest"
)

func TestBuildManifestGenerationContract(t *testing.T) {
	raw := `{
		"version": 2,
		"kind": "ssr",
		"clientDir": "client",
		"entry": "server/entry-server.cjs",
		"global": "__PB_SSR__",
		"template": "client/index.html",
		"generation": {
			"id": "gen-1",
			"dir": "server/.pbssr-generations/gen-1",
			"entry": "server/.pbssr-generations/gen-1/entry-server.cjs",
			"map": "server/.pbssr-generations/gen-1/entry-server.cjs.map",
			"template": "server/.pbssr-generations/gen-1/index.html"
		}
	}`
	manifest, err := LoadBuildManifest(fstest.MapFS{BuildManifestPath: {Data: []byte(raw)}})
	if err != nil {
		t.Fatalf("LoadBuildManifest: %v", err)
	}
	if manifest.GenerationID() != "gen-1" ||
		manifest.EffectiveEntry() != "server/.pbssr-generations/gen-1/entry-server.cjs" ||
		manifest.EffectiveMap() != "server/.pbssr-generations/gen-1/entry-server.cjs.map" ||
		manifest.EffectiveTemplate() != "server/.pbssr-generations/gen-1/index.html" {
		t.Fatalf("unexpected effective generation paths: %+v", manifest)
	}

	// A legacy manifest keeps using its stable paths and reports no generation.
	legacy, err := LoadBuildManifest(fstest.MapFS{BuildManifestPath: {Data: []byte(
		`{"version":1,"entry":"server/app.cjs","globalName":"app","template":"client/index.html"}`,
	)}})
	if err != nil {
		t.Fatal(err)
	}
	if legacy.GenerationID() != "" || legacy.EffectiveEntry() != "server/app.cjs" || legacy.EffectiveTemplate() != "client/index.html" {
		t.Fatalf("unexpected legacy effective paths: %+v", legacy)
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
			_, err := LoadBuildManifest(fstest.MapFS{BuildManifestPath: {Data: tc.data}})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func writeSiteGeneration(t *testing.T, root, id string) {
	t.Helper()
	dir := filepath.Join(root, "server", ".pbssr-generations", id)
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
		"version":    2,
		"kind":       "ssr",
		"clientDir":  "client",
		"entry":      "server/entry-server.cjs",
		"globalName": "__PB_SSR__",
		"global":     "__PB_SSR__",
		"template":   "client/index.html",
		"generation": map[string]any{
			"id":       id,
			"dir":      "server/.pbssr-generations/" + id,
			"entry":    "server/.pbssr-generations/" + id + "/entry-server.cjs",
			"map":      "server/.pbssr-generations/" + id + "/entry-server.cjs.map",
			"template": "server/.pbssr-generations/" + id + "/index.html",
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
	data, err := os.ReadFile(filepath.Join(root, "server", ".pbssr-generations", id, "pbssr-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(root, "server", "pbssr-manifest.json")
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
