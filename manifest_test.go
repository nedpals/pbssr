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

func manifestFS(path, raw string) fstest.MapFS {
	return fstest.MapFS{path: &fstest.MapFile{Data: []byte(raw)}}
}

func TestBuildManifestContract(t *testing.T) {
	if SSRManifestPath != "server/ssr/pbssr-manifest.json" ||
		EmailManifestPath != "server/email/pbssr-manifest.json" ||
		LibraryManifestPath != "server/library/pbssr-manifest.json" {
		t.Fatalf("unexpected canonical manifest paths: %q %q %q", SSRManifestPath, EmailManifestPath, LibraryManifestPath)
	}
	if SSRManifestPath != SSRManifestPath {
		t.Fatalf("SSRManifestPath = %q, want SSR alias %q", SSRManifestPath, SSRManifestPath)
	}

	valid := `{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","global":"app","template":"index.html"}`
	manifest, err := LoadTargetManifest(manifestFS(SSRManifestPath, valid), ManifestKindSSR)
	if err != nil || manifest.Entry != "server/ssr/entry-server.cjs" || manifest.Global != "app" || manifest.Template != "index.html" || manifest.ClientDir != "" {
		t.Fatalf("%+v %v", manifest, err)
	}
	legacy, err := LoadBuildManifest(manifestFS(SSRManifestPath, valid))
	if err != nil || legacy.Kind != ManifestKindSSR || legacy.Entry != "server/ssr/entry-server.cjs" {
		t.Fatalf("LoadBuildManifest: %+v %v", legacy, err)
	}

	split := `{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","global":"app","template":"client/index.html","clientDir":"client"}`
	manifest, err = LoadTargetManifest(manifestFS(SSRManifestPath, split), ManifestKindSSR)
	if err != nil || manifest.Entry != "server/ssr/entry-server.cjs" || manifest.Global != "app" || manifest.Template != "client/index.html" || manifest.ClientDir != "client" {
		t.Fatalf("%+v %v", manifest, err)
	}

	v2SSR := `{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","global":"__APP__","template":"client/index.html","clientDir":"client","requires":["web.fetch","web.streams.readable"]}`
	manifest, err = LoadTargetManifest(manifestFS(SSRManifestPath, v2SSR), ManifestKindSSR)
	if err != nil || manifest.Version != 2 || manifest.Kind != ManifestKindSSR || manifest.EffectiveKind() != ManifestKindSSR ||
		manifest.Global != "__APP__" || manifest.EffectiveGlobal() != "__APP__" ||
		!reflect.DeepEqual(manifest.Requires, []string{"web.fetch", "web.streams.readable"}) {
		t.Fatalf("v2 ssr: %+v %v", manifest, err)
	}

	v2Email := `{"version":2,"kind":"email","entry":"server/email/entry-email.cjs","global":"__PB_EMAIL__","requires":["web.url","web.encoding"]}`
	manifest, err = LoadTargetManifest(manifestFS(EmailManifestPath, v2Email), ManifestKindEmail)
	if err != nil || manifest.Version != 2 || manifest.Kind != ManifestKindEmail || manifest.EffectiveKind() != ManifestKindEmail ||
		manifest.Global != "__PB_EMAIL__" || manifest.Template != "" ||
		!reflect.DeepEqual(manifest.Requires, []string{"web.url", "web.encoding"}) {
		t.Fatalf("v2 email: %+v %v", manifest, err)
	}

	v2Library := `{"version":2,"kind":"library","entry":"server/library/entry-library.cjs","global":"__PB_LIB__","requires":["web.url","web.encoding"]}`
	manifest, err = LoadTargetManifest(manifestFS(LibraryManifestPath, v2Library), ManifestKindLibrary)
	if err != nil || manifest.Version != 2 || manifest.Kind != ManifestKindLibrary || manifest.EffectiveKind() != ManifestKindLibrary ||
		manifest.Global != "__PB_LIB__" || manifest.EffectiveGlobal() != "__PB_LIB__" ||
		manifest.Template != "" || manifest.ClientDir != "" ||
		!reflect.DeepEqual(manifest.Requires, []string{"web.url", "web.encoding"}) {
		t.Fatalf("v2 library: %+v %v", manifest, err)
	}

	// Mismatched target kind must be rejected clearly rather than reinterpreted.
	for _, tc := range []struct {
		name string
		fs   fs.FS
		kind ManifestKind
		want []string
	}{
		{"email as ssr", manifestFS(SSRManifestPath, v2Email), ManifestKindSSR, []string{SSRManifestPath, `kind "email"`, `expected "ssr"`}},
		{"ssr as email", manifestFS(EmailManifestPath, v2SSR), ManifestKindEmail, []string{EmailManifestPath, `kind "ssr"`, `expected "email"`}},
		{"library as email", manifestFS(EmailManifestPath, v2Library), ManifestKindEmail, []string{EmailManifestPath, `kind "library"`, `expected "email"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadTargetManifest(tc.fs, tc.kind)
			if err == nil {
				t.Fatal("expected kind mismatch error")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("err=%q missing %q", err.Error(), want)
				}
			}
		})
	}
	if _, err := LoadTargetManifest(fstest.MapFS{}, ManifestKind("worker")); err == nil || !strings.Contains(err.Error(), "invalid manifest kind") {
		t.Fatalf("invalid kind: %v", err)
	}

	// NewSite must reject non-SSR manifests because Site hosts SSR web bundles.
	for _, tc := range []struct {
		kind ManifestKind
		path string
		raw  string
	}{
		{ManifestKindLibrary, SSRManifestPath, v2Library},
		{ManifestKindEmail, SSRManifestPath, v2Email},
	} {
		files := manifestFS(tc.path, tc.raw)
		if _, err := NewSite(SiteConfig{PublicFS: files}); err == nil || !strings.Contains(err.Error(), `kind "`+string(tc.kind)+`"`) {
			t.Fatalf("NewSite with %s manifest: got %v, want kind %q error", tc.kind, err, tc.kind)
		}
	}

	for _, invalid := range []string{
		`{}`,
		`{"version":3}`,
		`{"version":1,"entry":"server/ssr/entry-server.cjs","template":"index.html","globalName":"app"}`,
		`{"version":0,"entry":"server/ssr/entry-server.cjs","template":"index.html","globalName":"app"}`,
		`{"version":2,"kind":"worker","entry":"server/ssr/entry-server.cjs","template":"index.html","global":"app"}`,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"index.html","globalName":"app"}`,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"index.html","global":"app","clientDir":"."}`,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"index.html","global":"__A__","requires":[""]}`,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"index.html","global":"__A__","requires":["web"]}`,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"index.html","global":"__A__","requires":["WEB.fetch"]}`,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"index.html","global":"__A__","requires":["web..fetch"]}`,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"index.html","global":"__A__","requires":["web/fetch"]}`,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"index.html","global":"__A__","requires":[" web.fetch"]}`,
		`{"version":2,"kind":"ssr","entry":"../secret.js","template":"index.html","global":"app"}`,
		`{"version":2,"kind":"ssr","entry":"/absolute.js","template":"index.html","global":"app"}`,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"client/index.html","global":"app","clientDir":"../client"}`,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"client/index.html","global":"app","clientDir":"/client"}`,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"client/index.html","global":"app","clientDir":"server/public"}`,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"client/index.html","global":"app","clientDir":"SERVER/public"}`,
		`{"version":2,"kind":"ssr","entry":"custom/app.cjs","template":"client/index.html","global":"app","clientDir":"custom/app.cjs.map"}`,
		`{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"client/index.html","global":"app","clientDir":"server/ssr"}`,
	} {
		if _, err := LoadTargetManifest(manifestFS(SSRManifestPath, invalid), ManifestKindSSR); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	for _, kind := range []ManifestKind{ManifestKindSSR, ManifestKindEmail, ManifestKindLibrary} {
		if _, err := LoadTargetManifest(fstest.MapFS{}, kind); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("missing %s manifest: %v", kind, err)
		}
	}

	// Verify actionable diagnostics include the manifest path and exact fields.
	for _, tc := range []struct {
		name string
		raw  string
		want []string
	}{
		{"bad-json", `{not json`, []string{SSRManifestPath, "decode build manifest"}},
		{"bad-version", `{"version":3}`, []string{SSRManifestPath, "version 3"}},
		{"bad-kind", `{"version":2,"kind":"worker","entry":"server/ssr/entry-server.cjs","template":"index.html","global":"app"}`, []string{SSRManifestPath, `kind "worker"`}},
		{"bad-capability", `{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"index.html","global":"app","requires":["bad cap"]}`, []string{SSRManifestPath, "capability ID", "bad cap"}},
		{"bad-path", `{"version":2,"kind":"ssr","entry":"../secret.js","template":"index.html","global":"app"}`, []string{SSRManifestPath, "../secret.js"}},
		{"missing-all", `{"version":2,"kind":"ssr"}`, []string{SSRManifestPath, "entry", "template", "global"}},
		{"missing-global", `{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","template":"index.html"}`, []string{SSRManifestPath, "missing global"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadTargetManifest(manifestFS(SSRManifestPath, tc.raw), ManifestKindSSR)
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

func TestSSRManifestPathValidation(t *testing.T) {
	base := BuildManifest{Version: 2, Kind: ManifestKindSSR, Entry: "server/ssr/entry-server.cjs", Template: "client/index.html", Global: "app", ClientDir: "client"}
	for _, tc := range []struct {
		name  string
		edit  func(*BuildManifest)
		valid bool
	}{
		{"split", func(*BuildManifest) {}, true},
		{"omitted clientDir", func(m *BuildManifest) { m.ClientDir = "" }, true},
		{"dot clientDir", func(m *BuildManifest) { m.ClientDir = "." }, false},
		{"template outside client", func(m *BuildManifest) { m.Template = "server/template.html" }, true},
		{"entry sibling prefix", func(m *BuildManifest) { m.Entry = "client-private/app.cjs" }, true},
		{"manifest sibling prefix", func(m *BuildManifest) { m.ClientDir = "serve" }, true},
		{"entry in client", func(m *BuildManifest) { m.Entry = "client/app.cjs" }, false},
		{"entry equals client", func(m *BuildManifest) { m.Entry = "client" }, false},
		{"manifest in client", func(m *BuildManifest) { m.ClientDir = "server"; m.Entry = "other/app.cjs" }, false},
		{"client under server", func(m *BuildManifest) { m.ClientDir = "server/public"; m.Entry = "other/app.cjs" }, false},
		{"client equals entry map", func(m *BuildManifest) { m.ClientDir = "other/app.cjs.map"; m.Entry = "other/app.cjs" }, false},
		{"manifest equals client", func(m *BuildManifest) { m.ClientDir = SSRManifestPath; m.Entry = "other/app.cjs" }, false},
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
			got, err := LoadTargetManifest(manifestFS(SSRManifestPath, string(data)), ManifestKindSSR)
			if tc.valid && (err != nil || got == nil || !reflect.DeepEqual(*got, m)) {
				t.Fatalf("got %+v, %v; want %+v", got, err, m)
			}
			if !tc.valid && err == nil {
				t.Fatalf("accepted %+v", m)
			}
		})
	}
}
