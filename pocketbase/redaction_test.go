package pocketbase_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr/email"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/nedpals/playground/pbssr/runtime"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

func TestDefaultDiagnosticsRedactProductionPayloads(t *testing.T) {
	for _, tc := range []struct {
		name string
		dev  bool
	}{
		{name: "production"},
		{name: "development", dev: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testApp, err := tests.NewTestAppWithConfig(core.BaseAppConfig{IsDev: tc.dev})
			if err != nil {
				t.Fatal(err)
			}
			defer testApp.Cleanup()
			var logged bytes.Buffer
			app := &loggerCaptureApp{TestApp: testApp, logger: slog.New(slog.NewTextHandler(&logged, nil))}
			pbadapter.RegisterSite(app, pbadapter.SiteConfig{PublicFS: fstest.MapFS{
				"index.html": {Data: []byte("<html>shell</html>")},
				"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = { fetch() {
					console.warn("synthetic-js-arg");
					throw new Error("synthetic-render-error");
				} };`)},
			}})
			mux := buildTestMux(t, app)
			res := httptest.NewRecorder()
			mux.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/sample", nil))
			if res.Code != http.StatusInternalServerError || strings.Contains(res.Body.String(), "synthetic-render-error") {
				t.Fatalf("unexpected SSR error response: %d %s", res.Code, res.Body.String())
			}
			mailer := pbadapter.NewMailer(app, pbadapter.MailerConfig{Email: email.Config{
				Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(`globalThis.__PB_EMAIL__ = { render(name, props) {
					console.error(props.token);
					return { html: "<p>ok</p>", text: "ok" };
				}, list() { return [{ name: "example" }]; } };`))},
			}})
			defer mailer.Close()
			if _, err := mailer.Render(t.Context(), "example", map[string]string{"token": "synthetic-email-token"}); err != nil {
				t.Fatal(err)
			}
			for _, marker := range []string{"synthetic-js-arg", "synthetic-render-error", "synthetic-email-token"} {
				if got := strings.Contains(logged.String(), marker); got != tc.dev {
					t.Errorf("log includes %q = %v, want %v", marker, got, tc.dev)
				}
			}
			for _, message := range []string{"pbssr render failed", "pbssr/email"} {
				if !strings.Contains(logged.String(), message) {
					t.Errorf("log missing diagnostic %q", message)
				}
			}
		})
	}
}
