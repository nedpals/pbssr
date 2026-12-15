package pbssr

import (
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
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

	v2SSR := `{"version":2,"kind":"ssr","entry":"server/app.cjs","global":"__APP__","template":"client/index.html","clientDir":"client","requires":["web.fetch","web.streams.readable"]}`
	manifest, err = LoadBuildManifest(fstest.MapFS{BuildManifestPath: &fstest.MapFile{Data: []byte(v2SSR)}})
	if err != nil || manifest.Version != 2 || manifest.Kind != ManifestKindSSR || manifest.EffectiveKind() != ManifestKindSSR ||
		manifest.Global != "__APP__" || manifest.GlobalName != "__APP__" || manifest.EffectiveGlobal() != "__APP__" ||
		!reflect.DeepEqual(manifest.Requires, []string{"web.fetch", "web.streams.readable"}) {
		t.Fatalf("v2 ssr: %+v %v", manifest, err)
	}

	v2Email := `{"version":2,"kind":"email","entry":"server/entry-email.cjs","global":"__PB_EMAIL__","requires":["web.url","web.encoding"]}`
	manifest, err = LoadBuildManifest(fstest.MapFS{BuildManifestPath: &fstest.MapFile{Data: []byte(v2Email)}})
	if err != nil || manifest.Version != 2 || manifest.Kind != ManifestKindEmail || manifest.EffectiveKind() != ManifestKindEmail ||
		manifest.GlobalName != "__PB_EMAIL__" || manifest.Template != "" ||
		!reflect.DeepEqual(manifest.Requires, []string{"web.url", "web.encoding"}) {
		t.Fatalf("v2 email: %+v %v", manifest, err)
	}

	v2Library := `{"version":2,"kind":"library","entry":"server/entry-library.cjs","global":"__PB_LIB__","requires":["web.url","web.encoding"]}`
	manifest, err = LoadBuildManifest(fstest.MapFS{BuildManifestPath: &fstest.MapFile{Data: []byte(v2Library)}})
	if err != nil || manifest.Version != 2 || manifest.Kind != ManifestKindLibrary || manifest.EffectiveKind() != ManifestKindLibrary ||
		manifest.GlobalName != "__PB_LIB__" || manifest.EffectiveGlobal() != "__PB_LIB__" ||
		manifest.Template != "" || manifest.ClientDir != "" ||
		!reflect.DeepEqual(manifest.Requires, []string{"web.url", "web.encoding"}) {
		t.Fatalf("v2 library: %+v %v", manifest, err)
	}

	// NewSite must reject library manifests clearly because Site hosts SSR web bundles.
	if _, err := NewSite(SiteConfig{
		PublicFS: fstest.MapFS{
			BuildManifestPath:          &fstest.MapFile{Data: []byte(v2Library)},
			"server/entry-library.cjs": &fstest.MapFile{Data: []byte(`globalThis.__PB_LIB__ = { add(a, b) { return a + b; } };`)},
		},
	}); err == nil || !strings.Contains(err.Error(), `kind "library"`) {
		t.Fatalf("NewSite with library manifest: got %v, want kind \"library\" error", err)
	}

	matchingGlobals := `{"version":2,"kind":"ssr","entry":"server/app.cjs","globalName":"__APP__","global":"__APP__","template":"index.html"}`
	manifest, err = LoadBuildManifest(fstest.MapFS{BuildManifestPath: &fstest.MapFile{Data: []byte(matchingGlobals)}})
	if err != nil || manifest.GlobalName != "__APP__" || manifest.Global != "__APP__" {
		t.Fatalf("matching globals: %+v %v", manifest, err)
	}

	for _, invalid := range []string{
		`{}`,
		`{"version":3}`,
		`{"version":0,"entry":"server/app.cjs","template":"index.html","globalName":"app"}`,
		`{"version":2,"kind":"worker","entry":"server/app.cjs","template":"index.html","globalName":"app"}`,
		`{"version":2,"kind":"ssr","entry":"server/app.cjs","template":"index.html","globalName":"__A__","global":"__B__"}`,
		`{"version":2,"kind":"ssr","entry":"server/app.cjs","template":"index.html","global":"__A__","requires":[""]}`,
		`{"version":2,"kind":"ssr","entry":"server/app.cjs","template":"index.html","global":"__A__","requires":["web"]}`,
		`{"version":2,"kind":"ssr","entry":"server/app.cjs","template":"index.html","global":"__A__","requires":["WEB.fetch"]}`,
		`{"version":2,"kind":"ssr","entry":"server/app.cjs","template":"index.html","global":"__A__","requires":["web..fetch"]}`,
		`{"version":2,"kind":"ssr","entry":"server/app.cjs","template":"index.html","global":"__A__","requires":["web/fetch"]}`,
		`{"version":2,"kind":"ssr","entry":"server/app.cjs","template":"index.html","global":"__A__","requires":[" web.fetch"]}`,
		`{"version":1,"entry":"../secret.js","template":"index.html","globalName":"app"}`,
		`{"version":1,"entry":"/absolute.js","template":"index.html","globalName":"app"}`,
		`{"version":1,"entry":"server/app.cjs","template":"client/index.html","globalName":"app","clientDir":"../client"}`,
		`{"version":1,"entry":"server/app.cjs","template":"client/index.html","globalName":"app","clientDir":"/client"}`,
		`{"version":1,"entry":"server/app.cjs","template":"client/index.html","globalName":"app","clientDir":"server/public"}`,
		`{"version":1,"entry":"server/app.cjs","template":"client/index.html","globalName":"app","clientDir":"SERVER/public"}`,
		`{"version":1,"entry":"custom/app.cjs","template":"client/index.html","globalName":"app","clientDir":"custom/app.cjs.map"}`,
	} {
		if _, err := LoadBuildManifest(fstest.MapFS{BuildManifestPath: &fstest.MapFile{Data: []byte(invalid)}}); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	if _, err := LoadBuildManifest(fstest.MapFS{}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	// Verify actionable diagnostics include BuildManifestPath and exact missing/invalid fields.
	for _, tc := range []struct {
		name string
		raw  string
		want []string
	}{
		{"bad-json", `{not json`, []string{BuildManifestPath, "decode build manifest"}},
		{"bad-version", `{"version":3}`, []string{BuildManifestPath, "version 3"}},
		{"bad-kind", `{"version":2,"kind":"worker","entry":"server/app.cjs","template":"index.html","global":"app"}`, []string{BuildManifestPath, `kind "worker"`}},
		{"conflicting-global", `{"version":2,"entry":"server/app.cjs","template":"index.html","globalName":"a","global":"b"}`, []string{BuildManifestPath, "conflicting globalName", "global"}},
		{"bad-capability", `{"version":2,"entry":"server/app.cjs","template":"index.html","global":"app","requires":["bad cap"]}`, []string{BuildManifestPath, "capability ID", "bad cap"}},
		{"bad-path", `{"version":1,"entry":"../secret.js","template":"index.html","globalName":"app"}`, []string{BuildManifestPath, "../secret.js"}},
		{"missing-all", `{"version":1}`, []string{BuildManifestPath, "entry", "template", "globalName"}},
		{"missing-global", `{"version":1,"entry":"server/app.cjs","template":"index.html"}`, []string{BuildManifestPath, "missing globalName"}},
		{"v2-missing-global", `{"version":2,"kind":"ssr","entry":"server/app.cjs","template":"index.html"}`, []string{BuildManifestPath, "missing globalName"}},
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
		{"client under server", func(m *BuildManifest) { m.ClientDir = "server/public"; m.Entry = "other/app.cjs" }, false},
		{"client equals entry map", func(m *BuildManifest) { m.ClientDir = "other/app.cjs.map"; m.Entry = "other/app.cjs" }, false},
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
			if tc.valid && (err != nil || got == nil || !reflect.DeepEqual(*got, m)) {
				t.Fatalf("got %+v, %v; want %+v", got, err, m)
			}
			if !tc.valid && err == nil {
				t.Fatalf("accepted %+v", m)
			}
		})
	}
}
