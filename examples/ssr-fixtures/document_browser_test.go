package ssrfixtures_test

import (
	"github.com/nedpals/playground/pbssr/runtime"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"

	"github.com/nedpals/playground/pbssr"
)

func TestDocumentBrowser(t *testing.T) {
	if os.Getenv("PBSSR_VERIFY_BROWSER") != "1" {
		t.Skip("set PBSSR_VERIFY_BROWSER=1 and install the TanStack example's Playwright Chromium")
	}
	ensureBuilt(t)

	renderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFile("dist/web-platform.cjs").WithDevReload(),
		},
	})
	t.Cleanup(func() { renderer.Close() })
	reportError := func(req *http.Request, err error) {
		t.Errorf("render %s: %v", req.URL, err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /buffered", pbssr.Handler(renderer, pbssr.HandlerOptions{OnError: reportError}))
	mux.Handle("GET /streamed", pbssr.Handler(renderer, pbssr.HandlerOptions{Stream: true, OnError: reportError}))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		mux.ServeHTTP(w, req)
	}))
	t.Cleanup(server.Close)

	cmd := exec.CommandContext(t.Context(), "node", "testdata/document-browser.mjs", server.URL)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("document browser checks: %v\n%s", err, out)
	}
	t.Log(string(out))
}
