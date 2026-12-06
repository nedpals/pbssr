package ssrfixtures_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nedpals/playground/pbssr"
)

func buildTanStackExperimentBundle(t *testing.T) string {
	t.Helper()

	esbuildDir := filepath.Join("node_modules", "esbuild")
	if _, err := os.Stat(esbuildDir); err != nil {
		t.Skip("node_modules/esbuild not installed in pbssr/examples/ssr-fixtures")
	}
	placeAppModules := filepath.Join("..", "..", "..", "place-app", "web", "node_modules")
	if _, err := os.Stat(filepath.Join(placeAppModules, "@tanstack", "react-router")); err != nil {
		t.Skip("@tanstack/react-router not installed in place-app/web/node_modules")
	}

	outFile := filepath.Join(t.TempDir(), "tanstack-app.cjs")
	script := `
const esbuild = require('./node_modules/esbuild');
const stubNodeStream = {
  name: 'stub-node-stream',
  setup(build) {
    build.onResolve({ filter: /^node:stream$/ }, (args) => ({
      path: args.path,
      namespace: 'stub-node-stream',
    }));
    build.onLoad({ filter: /.*/, namespace: 'stub-node-stream' }, () => ({
      contents: 'export const Readable = {}; export const PassThrough = {};',
      loader: 'js',
    }));
  },
};
esbuild.build({
  entryPoints: ['src/tanstack-app.tsx'],
  outfile: process.argv[1],
  bundle: true,
  format: 'iife',
  globalName: '__PB_SSR__',
  target: 'es2020',
  platform: 'browser',
  conditions: ['worker', 'browser', 'module', 'import', 'default'],
  nodePaths: [process.argv[2]],
  jsx: 'automatic',
  define: { 'process.env.NODE_ENV': '"production"' },
  plugins: [stubNodeStream],
  footer: {
    js: "if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }",
  },
}).catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	cmd := exec.Command("node", "-e", script, outFile, placeAppModules)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to bundle tanstack-app.tsx: %v\n%s", err, string(out))
	}
	return outFile
}

func TestTanStackRouterInGoja(t *testing.T) {
	bundlePath := buildTanStackExperimentBundle(t)

	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/hello" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "from-go-api"})
			return
		}
		http.NotFound(w, r)
	})

	r := pbssr.New(pbssr.Config{
		BundlePath:    bundlePath,
		Handler:       apiHandler,
		MaxConcurrent: 4,
	})
	defer r.Close()

	// 1. Home route with loader fetch('/api/hello'), head tags, and router dehydration.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)
	resp, err := r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch /: %v", err)
	}
	body := string(readBody(t, resp))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "Home: <!-- -->from-go-api") && !strings.Contains(body, "Home: from-go-api") {
		t.Fatalf("expected loader data in body, got:\n%s", body)
	}
	if !strings.Contains(body, "<title>Home - TanStack Goja</title>") {
		t.Fatalf("expected route head title in body, got:\n%s", body)
	}
	if !strings.Contains(body, `$_TSR.router=`) || !strings.Contains(body, `"from-go-api"`) {
		t.Fatalf("expected dehydrated router state in body, got:\n%s", body)
	}

	// 2. Explicit redirect route (/old -> /).
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1/old", nil)
	resp, err = r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch /old: %v", err)
	}
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusTemporaryRedirect && resp.StatusCode != http.StatusFound {
		t.Fatalf("expected 307 or 302 on /old, got %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Fatalf("expected Location=/, got %q", loc)
	}

	// 3. validateSearch canonicalization redirect (/search?q=bad -> /search).
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1/search?q=bad", nil)
	resp, err = r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch /search?q=bad: %v", err)
	}
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("expected 307 on /search?q=bad, got %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/search" {
		t.Fatalf("expected Location=/search, got %q", loc)
	}

	// 4. 404 notFound route (/missing).
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1/missing", nil)
	resp, err = r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch /missing: %v", err)
	}
	mBody := string(readBody(t, resp))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on /missing, got %d: %s", resp.StatusCode, mBody)
	}
	if !strings.Contains(mBody, "404 Not Found") {
		t.Fatalf("expected 404 Not Found component in body, got:\n%s", mBody)
	}
}
