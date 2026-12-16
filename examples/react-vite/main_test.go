package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReactViteSSR(t *testing.T) {
	bundlePath := filepath.Join("web", "dist", "server", "ssr", "entry-server.cjs")
	if _, err := os.Stat(bundlePath); os.IsNotExist(err) {
		if os.Getenv("PBSSR_REQUIRE_FIXTURES") == "1" {
			t.Fatalf("missing built SSR bundle at %s (run `cd web && pnpm run build`)", bundlePath)
		}
		t.Skipf("skipping integration test: %s not built", bundlePath)
	}

	handler, site, err := newApp(false, "http://example.test")
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()

	srv := httptest.NewServer(handler)
	defer srv.Close()
	client := srv.Client()

	// 1. GET / returns SSR HTML with posts fetched in-process and __PB_SSR_DATA__ bootstrap.
	res, err := client.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	body := string(bodyBytes)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /: got status %d, want 200\n%s", res.StatusCode, body)
	}
	if !strings.Contains(body, "Server-rendered in Goja") {
		t.Fatalf("GET /: expected SSR HTML to contain post title, got:\n%s", body)
	}
	if !strings.Contains(body, `id="__PB_SSR_DATA__"`) || !strings.Contains(body, "Hydrated in React 19") {
		t.Fatalf("GET /: expected __PB_SSR_DATA__ bootstrap JSON, got:\n%s", body)
	}

	// 2. Private server artifacts must return 404.
	for _, privatePath := range []string{"/server/entry-server.cjs", "/server/ssr/entry-server.cjs", "/server/ssr/pbssr-manifest.json", "/server/email/entry-email.cjs", "/server/email/pbssr-manifest.json"} {
		privRes, err := client.Get(srv.URL + privatePath)
		if err != nil {
			t.Fatal(err)
		}
		privRes.Body.Close()
		if privRes.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s: got status %d, want 404", privatePath, privRes.StatusCode)
		}
	}

	// 3. GET /index.html returns the bare SPA shell with Cache-Control: no-cache.
	shellRes, err := client.Get(srv.URL + "/index.html")
	if err != nil {
		t.Fatal(err)
	}
	shellBytes, err := io.ReadAll(shellRes.Body)
	shellRes.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	shell := string(shellBytes)
	if shellRes.StatusCode != http.StatusOK {
		t.Fatalf("GET /index.html: got status %d, want 200", shellRes.StatusCode)
	}
	if got := shellRes.Header.Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("GET /index.html: got Cache-Control %q, want %q", got, "no-cache")
	}
	if strings.Contains(shell, "Server-rendered in Goja") {
		t.Fatalf("GET /index.html: expected bare SPA shell without SSR content, got:\n%s", shell)
	}

	// 4. The production HTML uses built assets, and dev URLs serve no dev files.
	for _, devPath := range []string{"/@vite/client", "/@react-refresh", "/__vite_ping", "/src/main.tsx"} {
		if strings.Contains(body, devPath) || strings.Contains(shell, devPath) {
			t.Errorf("production HTML references %s", devPath)
		}
		devRes, err := client.Get(srv.URL + devPath)
		if err != nil {
			t.Fatal(err)
		}
		devBody, err := io.ReadAll(devRes.Body)
		devRes.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		// Extensionless paths may be handled by the application's SSR routing.
		if devRes.StatusCode != http.StatusNotFound &&
			!(devRes.StatusCode == http.StatusOK && string(devBody) == body) {
			t.Errorf("GET %s: expected 404 or SSR HTML, got status %d and Content-Type %q",
				devPath, devRes.StatusCode, devRes.Header.Get("Content-Type"))
		}
	}
}
