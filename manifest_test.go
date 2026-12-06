package pbssr

import (
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestBuildManifestContract(t *testing.T) {
	valid := `{"version":1,"entry":"server/app.cjs","globalName":"app","template":"index.html"}`
	manifest, err := LoadBuildManifest(fstest.MapFS{BuildManifestPath: &fstest.MapFile{Data: []byte(valid)}})
	if err != nil || manifest.Entry != "server/app.cjs" || manifest.GlobalName != "app" || manifest.Template != "index.html" || manifest.ClientDir != "" {
		t.Fatalf("%+v %v", manifest, err)
	}

	split := `{"version":1,"entry":"server/app.cjs","globalName":"app","template":"client/index.html","clientDir":"client"}`
	manifest, err = LoadBuildManifest(fstest.MapFS{BuildManifestPath: &fstest.MapFile{Data: []byte(split)}})
	if err != nil || manifest.Entry != "server/app.cjs" || manifest.GlobalName != "app" || manifest.Template != "client/index.html" || manifest.ClientDir != "client" {
		t.Fatalf("%+v %v", manifest, err)
	}

	dotClient := `{"version":1,"entry":"server/app.cjs","globalName":"app","template":"index.html","clientDir":"."}`
	manifest, err = LoadBuildManifest(fstest.MapFS{BuildManifestPath: &fstest.MapFile{Data: []byte(dotClient)}})
	if err != nil || manifest.ClientDir != "." {
		t.Fatalf("%+v %v", manifest, err)
	}

	for _, invalid := range []string{
		`{}`,
		`{"version":2}`,
		`{"version":1,"entry":"../secret.js","template":"index.html","globalName":"app"}`,
		`{"version":1,"entry":"/absolute.js","template":"index.html","globalName":"app"}`,
		`{"version":1,"entry":"server/app.cjs","template":"client/index.html","globalName":"app","clientDir":"../client"}`,
		`{"version":1,"entry":"server/app.cjs","template":"client/index.html","globalName":"app","clientDir":"/client"}`,
	} {
		if _, err := LoadBuildManifest(fstest.MapFS{BuildManifestPath: &fstest.MapFile{Data: []byte(invalid)}}); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	if _, err := LoadBuildManifest(fstest.MapFS{}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}
