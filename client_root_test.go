package pbssr

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr/runtime"
)

func TestDiskClientRootContainment(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"client", "server", "server/ssr"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{
		"client/index.html": "public", "client/ok.txt": "asset", "server/app.cjs": "bundle", "server/secret.txt": "private",
		SSRManifestPath: `{"version":2,"kind":"ssr","entry":"server/app.cjs","global":"app","template":"client/index.html","clientDir":"client"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"escape.txt": "../server/secret.txt", "outside.txt": outside, "inside.txt": "ok.txt"} {
		if err := os.Symlink(target, filepath.Join(dir, "client", name)); err != nil {
			t.Fatal(err)
		}
	}
	site, err := NewSite(SiteConfig{PublicDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"escape.txt", "outside.txt"} {
		if _, err := fs.ReadFile(site.StaticFS(), name); err == nil {
			t.Errorf("read %s succeeded", name)
		}
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/"+name, nil))
		if w.Code == http.StatusOK {
			t.Errorf("HTTP exposed %s: %q", name, w.Body.String())
		}
	}
	for _, name := range []string{"ok.txt", "inside.txt"} {
		if b, err := fs.ReadFile(site.StaticFS(), name); err != nil || string(b) != "asset" {
			t.Errorf("%s: %q, %v", name, b, err)
		}
	}
	if err := site.Close(); err != nil {
		t.Fatal(err)
	}
	if err := site.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := fs.ReadFile(site.StaticFS(), "ok.txt"); err == nil {
		t.Error("root remains open after Close")
	}
}

func TestDiskClientRootRejectsPrivateAlias(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "server", "ssr"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("server", filepath.Join(dir, "client")); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"server/index.html": "shell", "server/app.cjs": "bundle", SSRManifestPath: `{"version":2,"kind":"ssr","entry":"server/app.cjs","global":"app","template":"client/index.html","clientDir":"client"}`} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	site, err := NewSite(SiteConfig{PublicDir: dir})
	if err == nil {
		site.Close()
		t.Fatal("accepted private client alias")
	}
}

func splitDiskFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"client", "server", "server/ssr"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{
		"client/index.html": "shell", "client/bundle.cjs": "public bundle", "server/app.cjs": "private bundle",
		SSRManifestPath: `{"version":2,"kind":"ssr","entry":"server/app.cjs","global":"app","template":"client/index.html","clientDir":"client"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestDiskClientRootRejectsOutsideBuild(t *testing.T) {
	dir := splitDiskFixture(t)
	sibling := t.TempDir()
	if err := os.WriteFile(filepath.Join(sibling, "index.html"), []byte("sibling"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "client")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sibling, filepath.Join(dir, "client")); err != nil {
		t.Fatal(err)
	}
	site, err := NewSite(SiteConfig{PublicDir: dir})
	if err == nil {
		site.Close()
		t.Fatal("accepted client directory outside build")
	}
}

func TestDiskClientRootRendererBundle(t *testing.T) {
	dir := splitDiskFixture(t)
	alias := filepath.Join(dir, "server", "alias.cjs")
	if err := os.Symlink("../client/bundle.cjs", alias); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		renderer Config
		reject   bool
	}{
		{"public disk bundle", Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleFile(filepath.Join(dir, "client", "bundle.cjs")).WithDevReload(),
			},
		}, true},
		{"explicit alias", Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleFile(alias),
			},
		}, true},
		{"aliased disk bundle", Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleFile(alias).WithDevReload(),
			},
		}, true},
		{"private disk bundle", Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleFile(filepath.Join(dir, "server", "app.cjs")).WithDevReload(),
			},
		}, false},
		{"trusted bytes", Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte("bundle")).WithDevReload(),
			},
		}, false},
		{"trusted fs", Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleFS(fstest.MapFS{}, filepath.Join(dir, "client", "bundle.cjs")).WithDevReload(),
			},
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site, err := NewSite(SiteConfig{PublicDir: dir, Renderer: tc.renderer})
			if err != nil && !tc.reject {
				t.Fatal(err)
			}
			if err == nil {
				defer site.Close()
				if tc.reject {
					t.Fatal("accepted public disk bundle")
				}
			}
		})
	}
}

func TestDiskClientRootAllowsInternalAlias(t *testing.T) {
	dir := splitDiskFixture(t)
	if err := os.Rename(filepath.Join(dir, "client"), filepath.Join(dir, "public")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("public", filepath.Join(dir, "client")); err != nil {
		t.Fatal(err)
	}
	site, err := NewSite(SiteConfig{PublicDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()
	if data, err := fs.ReadFile(site.StaticFS(), "index.html"); err != nil || string(data) != "shell" {
		t.Fatalf("public shell: %q, %v", data, err)
	}
}

func TestDiskClientRootRejectsSymlinkedSourceMapInClientDir(t *testing.T) {
	t.Run("manifest entry map symlink", func(t *testing.T) {
		dir := splitDiskFixture(t)
		if err := os.WriteFile(filepath.Join(dir, "client", "leaked.map"), []byte(`{"version":3}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../client/leaked.map", filepath.Join(dir, "server", "app.cjs.map")); err != nil {
			t.Fatal(err)
		}
		site, err := NewSite(SiteConfig{PublicDir: dir})
		if err == nil {
			_ = site.Close()
			t.Fatal("accepted manifest entry source map symlinked into clientDir")
		}
	})

	t.Run("renderer disk bundle map symlink", func(t *testing.T) {
		dir := splitDiskFixture(t)
		altBundle := filepath.Join(dir, "server", "alt.cjs")
		if err := os.WriteFile(altBundle, []byte("bundle"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "client", "alt.map"), []byte(`{"version":3}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../client/alt.map", altBundle+".map"); err != nil {
			t.Fatal(err)
		}
		site, err := NewSite(SiteConfig{
			PublicDir: dir,
			Renderer:  Config{Runtime: runtime.Config{Bundle: runtime.BundleFile(altBundle)}},
		})
		if err == nil {
			_ = site.Close()
			t.Fatal("accepted renderer bundle source map symlinked into clientDir")
		}
	})
}
