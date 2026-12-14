package pbssr

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeLegacyFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		name := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLegacyStaticPrivatePaths(t *testing.T) {
	for _, clientDir := range []string{"", "."} {
		t.Run("clientDir="+clientDir, func(t *testing.T) {
			dir := t.TempDir()
			writeLegacyFiles(t, dir, map[string]string{
				"index.html": "shell", "assets/app.js": "asset", "assets/app.js.map": "client map",
				"manifest.webmanifest": "web app manifest", "assets/server/client.js": "client asset",
				"server/entry-server.cjs": "default bundle", ".vite/ssr-manifest.json": "Vite manifest",
				"compiled/manifest-entry.cjs": "manifest bundle", "compiled/manifest-entry.cjs.map": "manifest map",
				"compiled/override.cjs": "renderer bundle", "compiled/override.cjs.map": "renderer map",
				BuildManifestPath: `{"version":1,"entry":"compiled/manifest-entry.cjs","globalName":"app","template":"index.html","clientDir":"` + clientDir + `"}`,
			})
			site, err := NewSite(SiteConfig{
				PublicDir: dir, MountPath: "/console",
				Renderer: Config{BundlePath: filepath.Join(dir, "compiled/override.cjs")},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer site.Close()
			if site.IsPrivatePath("//compiled/override.cjs") {
				t.Error("malformed path was classified as a private filename")
			}
			for _, name := range []string{
				"server/entry-server.cjs", BuildManifestPath, ".vite/ssr-manifest.json",
				"compiled/manifest-entry.cjs", "compiled/manifest-entry.cjs.map",
				"compiled/override.cjs", "compiled/override.cjs.map", "COMPILED/OVERRIDE.CJS",
				"../outside.txt", "assets/../index.html",
			} {
				if file, err := site.StaticFS().Open(name); err == nil {
					file.Close()
					t.Errorf("StaticFS opened %s", name)
				}
				if !fs.ValidPath(name) {
					continue
				}
				req := httptest.NewRequest(http.MethodGet, "/console/"+name, nil)
				req.Header.Set("Accept", "text/html")
				w := httptest.NewRecorder()
				site.ServeHTTP(w, req)
				if w.Code != http.StatusNotFound {
					t.Errorf("GET %s = %d, want 404", req.URL.Path, w.Code)
				}
			}
			for name, want := range map[string]string{
				"index.html": "shell", "assets/app.js": "asset", "assets/app.js.map": "client map",
				"manifest.webmanifest": "web app manifest", "assets/server/client.js": "client asset",
			} {
				body, err := fs.ReadFile(site.StaticFS(), name)
				if err != nil || string(body) != want {
					t.Errorf("StaticFS %s = %q, %v", name, body, err)
				}
				w := httptest.NewRecorder()
				site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/console/"+name, nil))
				if w.Code != http.StatusOK || w.Body.String() != want {
					t.Errorf("GET %s = %d %q", name, w.Code, w.Body.String())
				}
			}
		})
	}
}

func TestLegacyStaticAliases(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "dist")
	writeLegacyFiles(t, base, map[string]string{"outside.txt": "outside"})
	writeLegacyFiles(t, dir, map[string]string{
		"index.html": "shell", "assets/app.js": "asset",
		"other-vite/ssr-manifest.json": "private manifest",
		"details.json":                 `{"version":1,"entry":"build.cjs","globalName":"app","template":"index.html"}`,
		"real.cjs":                     "private bundle", "real.cjs.map": "private bundle map",
	})
	if err := os.Mkdir(filepath.Join(dir, "server"), 0755); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"elsewhere.txt": "../outside.txt", "absolute.txt": filepath.Join(base, "outside.txt"),
		"public-alias.js": "assets/app.js", "assets-alias": "assets", ".vite": "other-vite",
		BuildManifestPath: "../details.json", "build.cjs": filepath.Join(dir, "real.cjs"),
		"assets/private.txt": "../real.cjs",
	} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{
		"hardlinked-bundle.txt": "real.cjs", "hardlinked-map.txt": "real.cjs.map",
		"hardlinked-manifest.txt": "details.json", "hardlinked-asset.js": "assets/app.js",
	} {
		if err := os.Link(filepath.Join(dir, target), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	site, err := NewSite(SiteConfig{PublicDir: dir, Dev: true, FallbackToShell: true})
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()

	denied := []string{
		"elsewhere.txt", "absolute.txt", "public-alias.js", "assets-alias/app.js",
		"other-vite/ssr-manifest.json", "details.json", "build.cjs", "real.cjs", "real.cjs.map",
		"assets/private.txt", "hardlinked-bundle.txt", "hardlinked-map.txt", "hardlinked-manifest.txt",
	}
	for _, name := range denied {
		if _, err := fs.ReadFile(site.StaticFS(), name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("StaticFS %s: want not found, got %v", name, err)
		}
		req := httptest.NewRequest(http.MethodGet, "/"+name, nil)
		req.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		site.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", name, w.Code)
		}
	}
	if body, err := fs.ReadFile(site.StaticFS(), "hardlinked-asset.js"); err != nil || string(body) != "asset" {
		t.Errorf("public hard link = %q, %v", body, err)
	}

	for _, test := range []struct {
		dir, public string
		private     []string
	}{
		{".", "hardlinked-asset.js", []string{
			"server", ".vite", "other-vite", "details.json", "elsewhere.txt",
			"build.cjs", "real.cjs", "real.cjs.map", "hardlinked-bundle.txt",
			"hardlinked-map.txt", "hardlinked-manifest.txt", "assets-alias",
		}},
		{"assets", "app.js", []string{"private.txt"}},
	} {
		t.Run("listing "+test.dir, func(t *testing.T) {
			check := func(listed map[string]bool) {
				t.Helper()
				if !listed[test.public] {
					t.Errorf("missing public entry %s", test.public)
				}
				for _, name := range test.private {
					if listed[name] {
						t.Errorf("listed private entry %s", name)
					}
				}
			}
			entries, err := fs.ReadDir(site.StaticFS(), test.dir)
			if err != nil {
				t.Fatal(err)
			}
			listed := make(map[string]bool)
			for _, entry := range entries {
				listed[entry.Name()] = true
			}
			check(listed)

			file, err := site.StaticFS().Open(test.dir)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			streamed := make(map[string]bool)
			for {
				entries, err := file.(fs.ReadDirFile).ReadDir(1)
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil || len(entries) != 1 {
					t.Fatalf("ReadDir(1) = %v, %v", entries, err)
				}
				streamed[entries[0].Name()] = true
			}
			check(streamed)
		})
	}
	if err := os.Remove(filepath.Join(dir, "index.html")); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	http.FileServerFS(site.StaticFS()).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "hardlinked-asset.js") ||
		strings.Contains(w.Body.String(), "hardlinked-bundle.txt") ||
		strings.Contains(w.Body.String(), "other-vite") || strings.Contains(w.Body.String(), "server/") {
		t.Errorf("unexpected FileServerFS listing: %d %q", w.Code, w.Body.String())
	}
}

func TestLegacyStaticRootLifetime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("an open Windows root prevents renaming the build directory")
	}
	base := t.TempDir()
	dir := filepath.Join(base, "dist")
	const privateName = "server/entry-server.cjs"
	writeLegacyFiles(t, dir, map[string]string{"index.html": "shell", "app.js": "original", privateName: "private"})
	site, err := NewSite(SiteConfig{PublicDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()

	moved := filepath.Join(base, "previous")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	writeLegacyFiles(t, dir, map[string]string{"app.js": "replacement"})
	if err := os.Link(filepath.Join(moved, privateName), filepath.Join(moved, "late-alias.js")); err != nil {
		t.Fatal(err)
	}
	if body, err := fs.ReadFile(site.StaticFS(), "app.js"); err != nil || string(body) != "original" {
		t.Fatalf("StaticFS after root rename = %q, %v", body, err)
	}
	if _, err := fs.ReadFile(site.StaticFS(), "late-alias.js"); err == nil {
		t.Error("StaticFS lost track of the private bundle after root rename")
	}
	for range 2 {
		if err := site.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := fs.ReadFile(site.StaticFS(), "app.js"); err == nil {
		t.Error("StaticFS still open after Close")
	}
}

func TestLegacyStaticTrustsCallerFS(t *testing.T) {
	dir := t.TempDir()
	writeLegacyFiles(t, dir, map[string]string{"index.html": "shell", "app.js": "asset", "server/entry-server.cjs": "bundle"})
	if err := os.Symlink("app.js", filepath.Join(dir, "alias.js")); err != nil {
		t.Fatal(err)
	}
	files := os.DirFS(dir)
	site, err := NewSite(SiteConfig{PublicFS: files})
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()
	if site.StaticFS() != files {
		t.Fatal("StaticFS changed the caller-supplied filesystem")
	}
	w := httptest.NewRecorder()
	site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/alias.js", nil))
	if w.Code != http.StatusOK || w.Body.String() != "asset" {
		t.Errorf("GET caller-managed symlink = %d %q", w.Code, w.Body.String())
	}
}

func TestLegacyStaticMissingDevelopmentBuild(t *testing.T) {
	base := t.TempDir()
	missing := filepath.Join(base, "missing")
	partial := filepath.Join(base, "partial")
	if err := os.Mkdir(partial, 0755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{missing, partial} {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			site, err := NewSite(SiteConfig{PublicDir: dir, Dev: true, AllowMissingBuild: true})
			if err != nil {
				t.Fatal(err)
			}
			defer site.Close()
			w := httptest.NewRecorder()
			site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
			if w.Code != http.StatusServiceUnavailable {
				t.Errorf("GET / = %d, want 503", w.Code)
			}
			writeLegacyFiles(t, dir, map[string]string{"index.html": "shell", "app.js": "late asset", "server/entry-server.cjs": "late bundle"})
			if dir == missing {
				if site.StaticFS() != nil {
					t.Error("StaticFS activated for a build root absent at construction")
				}
				return
			}
			if err := os.Link(filepath.Join(dir, "server/entry-server.cjs"), filepath.Join(dir, "alias.js")); err != nil {
				t.Fatal(err)
			}
			w = httptest.NewRecorder()
			site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/app.js", nil))
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "late asset") {
				t.Errorf("GET late asset = %d %q", w.Code, w.Body.String())
			}
			if _, err := fs.ReadFile(site.StaticFS(), "alias.js"); err == nil {
				t.Error("StaticFS opened a link to the late bundle")
			}
		})
	}
}
