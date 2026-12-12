package pbssr

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDiskClientRootContainment(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"client", "server"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{
		"client/index.html": "public", "client/ok.txt": "asset", "server/app.cjs": "bundle", "server/secret.txt": "private",
		BuildManifestPath: `{"version":1,"entry":"server/app.cjs","globalName":"app","template":"client/index.html","clientDir":"client"}`,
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
	if _, err := fs.ReadFile(site.StaticFS(), "ok.txt"); err == nil {
		t.Error("root remains open after Close")
	}
}

func TestDiskClientRootRejectsPrivateAlias(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "server"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("server", filepath.Join(dir, "client")); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"server/index.html": "shell", "server/app.cjs": "bundle", BuildManifestPath: `{"version":1,"entry":"server/app.cjs","globalName":"app","template":"client/index.html","clientDir":"client"}`} {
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
