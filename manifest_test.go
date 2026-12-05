package pbssr

import (
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestBuildManifestContract(t *testing.T) {
	valid := `{"version":1,"entry":"server/app.cjs","globalName":"app","template":"index.html","base":"/","clientManifest":".vite/manifest.json","ssrManifest":".vite/ssr-manifest.json"}`
	manifest, err := LoadBuildManifest(fstest.MapFS{BuildManifestPath: &fstest.MapFile{Data: []byte(valid)}})
	if err != nil || manifest.Entry != "server/app.cjs" {
		t.Fatalf("%+v %v", manifest, err)
	}
	for _, invalid := range []string{`{}`, `{"version":2}`, `{"version":1,"entry":"../secret.js","template":"index.html","globalName":"app"}`, `{"version":1,"entry":"/absolute.js","template":"index.html","globalName":"app"}`} {
		if _, err := LoadBuildManifest(fstest.MapFS{BuildManifestPath: &fstest.MapFile{Data: []byte(invalid)}}); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	if _, err := LoadBuildManifest(fstest.MapFS{}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}
