package pbssr

import (
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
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

	// Verify actionable diagnostics include BuildManifestPath and exact missing fields.
	for _, tc := range []struct {
		name string
		raw  string
		want []string
	}{
		{"bad-json", `{not json`, []string{BuildManifestPath, "decode build manifest"}},
		{"bad-version", `{"version":2}`, []string{BuildManifestPath, "version 2"}},
		{"bad-path", `{"version":1,"entry":"../secret.js","template":"index.html","globalName":"app"}`, []string{BuildManifestPath, "../secret.js"}},
		{"missing-all", `{"version":1}`, []string{BuildManifestPath, "entry", "template", "globalName"}},
		{"missing-global", `{"version":1,"entry":"server/app.cjs","template":"index.html"}`, []string{BuildManifestPath, "missing globalName"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadBuildManifest(fstest.MapFS{BuildManifestPath: &fstest.MapFile{Data: []byte(tc.raw)}})
			if err == nil {
				t.Fatal("expected error")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("err=%q missing %q", err.Error(), w)
				}
			}
		})
	}
}

func TestBuildManifestPathValidation(t *testing.T) {
	base := BuildManifest{Version: 1, Entry: "server/app.cjs", Template: "client/index.html", GlobalName: "app", ClientDir: "client"}
	for _, tc := range []struct {
		name  string
		edit  func(*BuildManifest)
		valid bool
	}{
		{"split", func(*BuildManifest) {}, true},
		{"legacy empty", func(m *BuildManifest) { m.ClientDir = "" }, true},
		{"legacy dot", func(m *BuildManifest) { m.ClientDir = "." }, true},
		{"template outside client", func(m *BuildManifest) { m.Template = "server/template.html" }, true},
		{"entry sibling prefix", func(m *BuildManifest) { m.Entry = "client-private/app.cjs" }, true},
		{"manifest sibling prefix", func(m *BuildManifest) { m.ClientDir = "serve" }, true},
		{"entry in client", func(m *BuildManifest) { m.Entry = "client/app.cjs" }, false},
		{"entry equals client", func(m *BuildManifest) { m.Entry = "client" }, false},
		{"manifest in client", func(m *BuildManifest) { m.ClientDir = "server"; m.Entry = "other/app.cjs" }, false},
		{"manifest equals client", func(m *BuildManifest) { m.ClientDir = BuildManifestPath; m.Entry = "other/app.cjs" }, false},
		{"entry backslash", func(m *BuildManifest) { m.Entry = `server\app.cjs` }, false},
		{"template backslash", func(m *BuildManifest) { m.Template = `client\index.html` }, false},
		{"client backslash", func(m *BuildManifest) { m.ClientDir = `client\nested` }, false},
		{"entry nul", func(m *BuildManifest) { m.Entry = "server/\x00app.cjs" }, false},
		{"template nul", func(m *BuildManifest) { m.Template = "client/\x00index.html" }, false},
		{"client nul", func(m *BuildManifest) { m.ClientDir = "client/\x00nested" }, false},
		{"entry traversal", func(m *BuildManifest) { m.Entry = "../app.cjs" }, false},
		{"template absolute", func(m *BuildManifest) { m.Template = "/index.html" }, false},
		{"client traversal", func(m *BuildManifest) { m.ClientDir = "client/../server" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := base
			tc.edit(&m)
			data, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			got, err := LoadBuildManifest(fstest.MapFS{BuildManifestPath: &fstest.MapFile{Data: data}})
			if tc.valid && (err != nil || got == nil || *got != m) {
				t.Fatalf("got %+v, %v; want %+v", got, err, m)
			}
			if !tc.valid && err == nil {
				t.Fatalf("accepted %+v", m)
			}
		})
	}
}
