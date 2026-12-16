package pbssr_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestCapabilitiesReportAndImmutability(t *testing.T) {
	deny := func(*http.Request) bool {
		t.Fatal("capability inspection invoked policy")
		return false
	}
	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle:       runtime.BundleBytes("synthetic-secret-entry.cjs", []byte(`globalThis.__PB_SSR__ = () => new Response("ok")`)),
			ExposeWindow: false,
		},
		Fetch: fetch.Config{
			AllowFetch:           deny,
			Handler:              http.NotFoundHandler(),
			AllowOutboundFetch:   deny,
			DisableOutboundFetch: true,
		},
	})
	t.Cleanup(func() { _ = r.Close() })

	report := r.Capabilities()
	if r.Stats() != (pbssr.Stats{}) || r.Runtime().Revision() != 0 {
		t.Fatalf("Capabilities initialized runtime: %+v", r.Stats())
	}

	// Verify honest status distinctions: supported, partial, unsupported.
	wantStatuses := map[string]pbssr.CapabilitySupport{
		"web.fetch":                pbssr.CapabilitySupported,
		"web.fetch.inprocess":      pbssr.CapabilitySupported,
		"web.fetch.outbound":       pbssr.CapabilityUnsupported,
		"web.fetch.js_credentials": pbssr.CapabilityUnsupported,
		"web.streams.readable":     pbssr.CapabilitySupported,
		"web.url":                  pbssr.CapabilitySupported,
		"web.encoding":             pbssr.CapabilitySupported,
		"web.crypto.random":        pbssr.CapabilitySupported,
		"web.crypto":               pbssr.CapabilityPartial,
		"web.crypto.subtle":        pbssr.CapabilityPartial,
		"web.intl":                 pbssr.CapabilityPartial,
		"web.timers":               pbssr.CapabilityPartial,
		"web.storage":              pbssr.CapabilityPartial,
		"web.performance":          pbssr.CapabilityPartial,
		"node.process":             pbssr.CapabilityPartial,
		"web.window":               pbssr.CapabilityUnsupported,
		"web.dom":                  pbssr.CapabilityUnsupported,
		"node.fs":                  pbssr.CapabilityUnsupported,
		"node.net":                 pbssr.CapabilityUnsupported,
		"node.stream":              pbssr.CapabilityUnsupported,
		"node.async_hooks":         pbssr.CapabilityUnsupported,
		"node.compat":              pbssr.CapabilityUnsupported,
	}
	for id, want := range wantStatuses {
		got := report.Probe(id)
		if got.Status != want {
			t.Errorf("Probe(%q) = %q (%s), want %q", id, got.Status, got.Notes, want)
		}
	}

	// Unknown capability reports unsupported without panicking or guessing.
	if unknown := report.Probe("custom.magic"); unknown.Status != pbssr.CapabilityUnsupported || !strings.Contains(unknown.Notes, "unknown") {
		t.Fatalf("Probe(custom.magic) = %+v, want unsupported unknown", unknown)
	}

	// Mutating a returned snapshot must not affect future snapshots.
	if len(report.Capabilities) == 0 {
		t.Fatal("empty capabilities report")
	}
	firstID := report.Capabilities[0].ID
	report.Capabilities[0].Status = pbssr.CapabilityUnsupported
	fresh := r.Capabilities()
	if got, ok := fresh.Lookup(firstID); !ok || got.Status == pbssr.CapabilityUnsupported {
		t.Fatalf("mutating snapshot affected subsequent report: %+v", got)
	}

	// Serialized report stays redacted and never discloses bundle names/secrets.
	raw, err := json.Marshal(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("synthetic-secret-entry.cjs")) {
		t.Fatalf("capabilities report leaked bundle name: %s", raw)
	}
}

func TestCapabilitiesConfigReconciliation(t *testing.T) {
	allow := func(*http.Request) bool { return false }

	t.Run("policy without default handler is partial", func(t *testing.T) {
		r := pbssr.New(pbssr.Config{
			Fetch: fetch.Config{AllowFetch: allow},
		})
		defer r.Close()
		if got := r.Capabilities().Probe("web.fetch.inprocess"); got.Status != pbssr.CapabilityPartial {
			t.Fatalf("got %+v, want partial", got)
		}
	})

	t.Run("outbound policy active and js credentials and expose window", func(t *testing.T) {
		r := pbssr.New(pbssr.Config{
			Runtime: runtime.Config{ExposeWindow: true},
			Fetch: fetch.Config{
				AllowOutboundFetch: allow,
				AllowJSCredentials: true,
			},
		})
		defer r.Close()
		rep := r.Capabilities()
		if got := rep.Probe("web.fetch.outbound"); got.Status != pbssr.CapabilitySupported {
			t.Fatalf("outbound: %+v", got)
		}
		if got := rep.Probe("web.fetch.js_credentials"); got.Status != pbssr.CapabilitySupported {
			t.Fatalf("js_credentials: %+v", got)
		}
		// ExposeWindow must remain partial, never full DOM compliance.
		if got := rep.Probe("web.window"); got.Status != pbssr.CapabilityPartial {
			t.Fatalf("window: %+v, want partial", got)
		}
		if got := rep.Probe("web.dom"); got.Status != pbssr.CapabilityUnsupported {
			t.Fatalf("dom: %+v, want unsupported", got)
		}
	})
}

func TestCheckRequiresValidation(t *testing.T) {
	r := pbssr.New(pbssr.Config{})
	defer r.Close()

	// Supported requirements pass; partial capabilities require explicit .partial opt-in.
	res := r.Capabilities().CheckRequires([]string{"web.fetch", "web.streams.readable", "web.crypto.partial", "web.intl.partial", "web.fetch"})
	if !res.OK() || res.Err() != nil {
		t.Fatalf("expected OK, got %+v", res)
	}
	if len(res.Satisfied) != 2 || len(res.Partial) != 2 {
		t.Fatalf("unexpected counts (should deduplicate): satisfied=%+v partial=%+v", res.Satisfied, res.Partial)
	}

	// Plain requirement for partial-only capabilities fails cleanly and reports partial status.
	strict := r.Capabilities().CheckRequires([]string{"web.crypto", "web.intl"})
	if strict.OK() || strict.Err() == nil {
		t.Fatalf("expected strict partial requirements to fail, got %+v", strict)
	}
	if len(strict.Partial) != 0 || len(strict.Unsupported) != 2 || strict.Unsupported[0].Status != pbssr.CapabilityPartial {
		t.Fatalf("unexpected strict partial result: %+v", strict)
	}
	if !strings.Contains(strict.Err().Error(), "web.crypto.partial") {
		t.Fatalf("strict partial error lacks migration hint: %v", strict.Err())
	}
	if got := r.Capabilities().CheckRequires([]string{"web.crypto.partial.partial"}); got.OK() {
		t.Fatalf("double .partial suffix must be invalid: %+v", got)
	}

	// Unsupported, disabled, unknown, and invalid capability IDs all fail cleanly.
	err := r.ValidateCapabilities([]string{"web.fetch", "web.fetch.inprocess", "node.fs", "custom.unknown", "BAD"})
	if !errors.Is(err, pbssr.ErrUnsupportedCapability) {
		t.Fatalf("got %v, want ErrUnsupportedCapability", err)
	}
	var capErr *pbssr.CapabilityError
	if !errors.As(err, &capErr) || len(capErr.Issues) != 4 {
		t.Fatalf("got capErr=%+v, want 4 issues", capErr)
	}
	for _, want := range []string{"web.fetch.inprocess", "node.fs", "custom.unknown", "BAD"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err.Error(), want)
		}
	}
}

func TestSiteManifestCapabilitiesAndKindValidation(t *testing.T) {
	const okBundle = `globalThis.__PB_SSR__ = { fetch() { return new Response("ok"); } };`

	t.Run("rejects unsupported manifest requires at NewSite", func(t *testing.T) {
		files := fstest.MapFS{
			"client/index.html":       {Data: []byte("<html></html>")},
			"server/entry-server.cjs": {Data: []byte(okBundle)},
			pbssr.SSRManifestPath: {Data: []byte(`{
				"version": 2,
				"kind": "ssr",
				"clientDir": "client",
				"entry": "server/entry-server.cjs",
				"global": "__PB_SSR__",
				"template": "client/index.html",
				"requires": ["web.fetch", "web.fetch.inprocess", "node.fs"]
			}`)},
		}
		site, err := pbssr.NewSite(pbssr.SiteConfig{PublicFS: files})
		if err == nil {
			_ = site.Close()
			t.Fatal("expected NewSite to reject unsupported capabilities")
		}
		if !errors.Is(err, pbssr.ErrUnsupportedCapability) {
			t.Fatalf("got %v, want ErrUnsupportedCapability", err)
		}
		for _, want := range []string{"web.fetch.inprocess", "node.fs"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("err=%q missing %q", err.Error(), want)
			}
		}
	})

	t.Run("accepts satisfied manifest requires including Site-composed Fetch handler", func(t *testing.T) {
		files := fstest.MapFS{
			"client/index.html":       {Data: []byte("<html></html>")},
			"server/entry-server.cjs": {Data: []byte(okBundle)},
			pbssr.SSRManifestPath: {Data: []byte(`{
				"version": 2,
				"kind": "ssr",
				"clientDir": "client",
				"entry": "server/entry-server.cjs",
				"global": "__PB_SSR__",
				"template": "client/index.html",
				"requires": ["web.fetch", "web.fetch.inprocess", "web.streams.readable", "web.crypto.partial"]
			}`)},
		}
		site, err := pbssr.NewSite(pbssr.SiteConfig{
			PublicFS: files,
			Handler:  http.NotFoundHandler(),
			Renderer: pbssr.Config{
				Fetch: fetch.Config{AllowFetch: func(*http.Request) bool { return false }},
			},
		})
		if err != nil {
			t.Fatalf("NewSite failed: %v", err)
		}
		defer site.Close()
		if err := site.Validate(t.Context()); err != nil {
			t.Fatalf("Site.Validate failed: %v", err)
		}
		if got := site.Capabilities().Probe("web.fetch.inprocess"); got.Status != pbssr.CapabilitySupported {
			t.Fatalf("Site.Capabilities().Probe(web.fetch.inprocess) = %+v", got)
		}
	})

	t.Run("rejects email kind manifest in NewSite", func(t *testing.T) {
		files := fstest.MapFS{
			"server/entry-email.cjs": {Data: []byte(`globalThis.__PB_EMAIL__ = { render() {}, list() { return []; } };`)},
			pbssr.SSRManifestPath:  {Data: []byte(`{"version":2,"kind":"email","entry":"server/entry-email.cjs","global":"__PB_EMAIL__"}`)},
		}
		site, err := pbssr.NewSite(pbssr.SiteConfig{PublicFS: files})
		if err == nil {
			_ = site.Close()
			t.Fatal("expected NewSite to reject email manifest")
		}
		if !strings.Contains(err.Error(), `kind "email"`) {
			t.Fatalf("err=%q missing kind \"email\"", err.Error())
		}
	})

	t.Run("dev Site.Validate catches newly added unsupported capability on disk", func(t *testing.T) {
		dir := t.TempDir()
		for _, sub := range []string{"client", "server"} {
			if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		write := func(rel, data string) {
			target := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		write("client/index.html", "<html></html>")
		write("server/entry-server.cjs", okBundle)
		write(pbssr.SSRManifestPath, `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html","requires":["web.fetch"]}`)

		site, err := pbssr.NewSite(pbssr.SiteConfig{PublicDir: dir, Dev: true})
		if err != nil {
			t.Fatalf("NewSite failed: %v", err)
		}
		defer site.Close()
		if err := site.Validate(t.Context()); err != nil {
			t.Fatalf("initial Validate failed: %v", err)
		}

		// Update manifest on disk to require an unsupported capability.
		write(pbssr.SSRManifestPath, `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html","requires":["web.fetch","node.fs"]}`)
		err = site.Validate(t.Context())
		if !errors.Is(err, pbssr.ErrUnsupportedCapability) || !strings.Contains(err.Error(), "node.fs") {
			t.Fatalf("dev Validate after manifest update: got %v, want node.fs ErrUnsupportedCapability", err)
		}
	})
}
