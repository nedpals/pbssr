package pbssr

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"
)

func FuzzLoadBuildManifestPaths(f *testing.F) {
	f.Add("server/app.cjs", "client/index.html", "client")
	f.Add("app.cjs", "index.html", "")
	f.Add("app.cjs", "index.html", ".")
	f.Add("client/app.cjs", "client/index.html", "client")
	f.Add("client-extra/app.cjs", "client/index.html", "client")
	f.Add("other/app.cjs", "index.html", "server")
	f.Add("server/app.cjs", "client//index.html", "client")
	f.Add("server/app.cjs", ".", "client")
	f.Fuzz(func(t *testing.T, entry, template, client string) {
		// JSON coerces invalid UTF-8. Exercise the path contract on strings
		// that survive encoding without substitution.
		if len(entry)+len(template)+len(client) > 512 ||
			!utf8.ValidString(entry) || !utf8.ValidString(template) || !utf8.ValidString(client) {
			t.Skip()
		}
		portable := func(name string) bool {
			return name != "" && name != "." && !strings.HasPrefix(name, "/") &&
				path.Clean(name) == name && name != ".." && !strings.HasPrefix(name, "../") &&
				!strings.ContainsAny(name, "\\\x00")
		}
		within := func(name, dir string) bool {
			for name != "." {
				if name == dir {
					return true
				}
				name = path.Dir(name)
			}
			return false
		}
		valid := portable(entry) && portable(template)
		if client != "" {
			first, _, _ := strings.Cut(client, "/")
			valid = valid && portable(client) && !strings.EqualFold(first, "server") &&
				!within(entry, client) && !within(entry+".map", client) && !within(BuildManifestPath, client)
		}
		input := BuildManifest{Version: 2, Kind: ManifestKindSSR, Entry: entry, Template: template, Global: "sample", ClientDir: client}
		data, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		got, err := LoadBuildManifest(fstest.MapFS{BuildManifestPath: {Data: data}})
		if !valid {
			if err == nil {
				t.Fatalf("accepted invalid paths: %+v", got)
			}
			return
		}
		if err != nil || got == nil || !reflect.DeepEqual(*got, input) {
			t.Fatalf("loaded %+v, %v, want %+v", got, err, input)
		}
	})
}

func FuzzSiteMountPaths(f *testing.F) {
	f.Add("/docs")
	f.Add("/docs/guide/")
	f.Add("/")
	f.Add("")
	f.Add("//")
	f.Add("docs")
	f.Add("/docs//guide")
	f.Add("/docs/./guide")
	f.Add("/docs with spaces")
	f.Fuzz(func(t *testing.T, configured string) {
		if len(configured) > 128 {
			t.Skip()
		}
		literal := strings.TrimSuffix(configured, "/")
		// A mount consists of literal URL segments with no empty, dot or
		// parent components. An empty literal denotes the root.
		valid := literal == "" || strings.HasPrefix(literal, "/")
		if literal != "" {
			for segment := range strings.SplitSeq(strings.TrimPrefix(literal, "/"), "/") {
				if segment == "" || segment == "." || segment == ".." {
					valid = false
				}
			}
			encoded := url.URL{Path: literal}
			valid = valid && encoded.String() == literal
		}
		mount, err := NormalizeMountPath(configured)
		if !valid {
			if err == nil {
				t.Fatalf("accepted invalid mount %q as %q", configured, mount)
			}
			return
		}
		if err != nil || mount != literal {
			t.Fatalf("NormalizeMountPath(%q) = %q, %v, want %q", configured, mount, err, literal)
		}
		if got, err := NormalizeMountPath(mount); err != nil || got != mount {
			t.Fatalf("normalizing %q again produced %q, %v", mount, got, err)
		}
		site := &Site{cfg: SiteConfig{MountPath: mount}}
		for _, tc := range []struct {
			requestPath, want string
		}{
			{mount + "/", "/"},
			{mount + "/assets/example.css", "/assets/example.css"},
			{mount + "/server/sample.cjs.map", ""},
		} {
			req := &http.Request{URL: &url.URL{Path: tc.requestPath}}
			if got, ok := site.SitePath(req); got != tc.want || ok != (tc.want != "") {
				t.Errorf("SitePath(%q) = %q, %t, want %q", tc.requestPath, got, ok, tc.want)
			}
		}
		if mount != "" {
			req := &http.Request{URL: &url.URL{Path: mount + "-other/assets/example.css"}}
			if _, ok := site.SitePath(req); ok {
				t.Errorf("matched sibling of mount %q", mount)
			}
		}
	})
}
