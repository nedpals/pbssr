package pocketbase_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase/tests"
)

func TestPocketBasePrivateGenerationAndTargetPathsReturn404(t *testing.T) {
	dir := t.TempDir()
	writeFile := func(rel, data string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("client/index.html", "<html><body><div id=\"root\"><!--ssr--></div></body></html>")
	ssrBundle := `globalThis.__PB_SSR__ = { fetch(req, ctx) { return new Response(ctx.template.replace("<!--ssr-->", "PINNED-SSR"), { status: 200, headers: { "content-type": "text/html" } }); } };`
	writeFile("server/ssr/entry-server.cjs", ssrBundle)
	writeFile("server/ssr/.pbssr-generations/gen-1/entry-server.cjs", ssrBundle)
	writeFile("server/ssr/.pbssr-generations/gen-1/entry-server.cjs.map", `{"version":3}`)
	writeFile("server/ssr/.pbssr-generations/gen-1/index.html", "<html><!--ssr--></html>")
	writeFile("server/ssr/.pbssr-generations/gen-1/pbssr-manifest.json", `{"version":2,"kind":"ssr"}`)
	writeFile("server/ssr/pbssr-manifest.json", `{
		"version": 2,
		"kind": "ssr",
		"clientDir": "client",
		"entry": "server/ssr/entry-server.cjs",
		"global": "__PB_SSR__",
		"template": "client/index.html",
		"generation": {
			"id": "gen-1",
			"dir": "server/ssr/.pbssr-generations/gen-1",
			"entry": "server/ssr/.pbssr-generations/gen-1/entry-server.cjs",
			"map": "server/ssr/.pbssr-generations/gen-1/entry-server.cjs.map",
			"template": "server/ssr/.pbssr-generations/gen-1/index.html"
		}
	}`)
	emailBundle := `globalThis.__PB_EMAIL__ = { render() { return { html: "<p>mail</p>", text: "mail" }; }, list() { return []; } };`
	writeFile("server/email/entry-email.cjs", emailBundle)
	writeFile("server/email/.pbssr-generations/gen-e/entry-email.cjs", emailBundle)
	writeFile("server/email/pbssr-manifest.json", `{"version":2,"kind":"email","entry":"server/email/entry-email.cjs","global":"__PB_EMAIL__","generation":{"id":"gen-e","dir":"server/email/.pbssr-generations/gen-e","entry":"server/email/.pbssr-generations/gen-e/entry-email.cjs"}}`)
	writeFile("server/library/entry-library.cjs", `globalThis.__PB_LIBRARY__ = { add() { return 2; } };`)
	writeFile("server/library/pbssr-manifest.json", `{"version":2,"kind":"library","entry":"server/library/entry-library.cjs","global":"__PB_LIBRARY__"}`)

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicDir: dir})
	mux := buildTestMux(t, app)

	// SSR root still works.
	root := httptest.NewRecorder()
	mux.ServeHTTP(root, httptest.NewRequest(http.MethodGet, "/", nil))
	if root.Code != http.StatusOK || !strings.Contains(root.Body.String(), "PINNED-SSR") {
		t.Fatalf("GET / = %d %q", root.Code, root.Body.String())
	}

	privatePaths := []string{
		"/server/ssr/.pbssr-generations/gen-1/entry-server.cjs",
		"/server/ssr/.pbssr-generations/gen-1/entry-server.cjs.map",
		"/server/ssr/.pbssr-generations/gen-1/index.html",
		"/server/ssr/.pbssr-generations/gen-1/pbssr-manifest.json",
		"/server/ssr/entry-server.cjs",
		"/server/ssr/pbssr-manifest.json",
		"/server/email/.pbssr-generations/gen-e/entry-email.cjs",
		"/server/email/entry-email.cjs",
		"/server/email/pbssr-manifest.json",
		"/server/library/entry-library.cjs",
		"/server/library/pbssr-manifest.json",
		"/SERVER/ssr/.pbssr-generations/gen-1/entry-server.cjs",
	}
	for _, privatePath := range privatePaths {
		t.Run(privatePath, func(t *testing.T) {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest(method, privatePath, nil))
				if w.Code != http.StatusNotFound {
					t.Fatalf("%s %s = %d, want 404 (body %q)", method, privatePath, w.Code, w.Body.String())
				}
				body := w.Body.String()
				for _, secret := range []string{"PINNED-SSR", "__PB_EMAIL__", "entry-email.cjs", "entry-server.cjs", "pbssr-manifest"} {
					if strings.Contains(body, secret) {
						t.Fatalf("%s %s leaked private marker %q: %q", method, privatePath, secret, body)
					}
				}
			}
		})
	}

}
