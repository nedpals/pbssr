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

func TestRoutingSSR(t *testing.T) {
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

	for _, tc := range []struct {
		path   string
		status int
		want   []string
		absent []string
	}{
		{
			path:   "/",
			status: http.StatusOK,
			want:   []string{">Todos</title>", "Read the quickstart", "Add a second page", `id="__PB_SSR_DATA__"`, `"page":"list"`},
		},
		{
			path:   "/todos/2",
			status: http.StatusOK,
			want:   []string{">Add a second page</title>", "Status: <!-- -->Open", `"page":"todo"`},
		},
		{
			path:   "/todos/999",
			status: http.StatusNotFound,
			want:   []string{">Not found</title>", "That todo does not exist.", `"page":"notFound"`},
		},
		{
			path:   "/not-a-page",
			status: http.StatusNotFound,
			want:   []string{">Not found</title>", "That page does not exist."},
		},
		{
			path:   "/index.html",
			status: http.StatusOK,
			want:   []string{`<div id="root"></div>`},
			absent: []string{"Read the quickstart", `id="__PB_SSR_DATA__"`},
		},
		{
			path:   "/server/ssr/entry-server.cjs",
			status: http.StatusNotFound,
		},
		{
			path:   "/server/ssr/pbssr-manifest.json",
			status: http.StatusNotFound,
		},
	} {
		t.Run(tc.path, func(t *testing.T) {
			res, err := client.Get(srv.URL + tc.path)
			if err != nil {
				t.Fatal(err)
			}
			bodyBytes, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			body := string(bodyBytes)
			if res.StatusCode != tc.status {
				t.Fatalf("GET %s: got status %d, want %d\n%s", tc.path, res.StatusCode, tc.status, body)
			}
			for _, want := range tc.want {
				if !strings.Contains(body, want) {
					t.Errorf("GET %s: missing %q in body:\n%s", tc.path, want, body)
				}
			}
			for _, absent := range tc.absent {
				if strings.Contains(body, absent) {
					t.Errorf("GET %s: unexpected %q in body", tc.path, absent)
				}
			}
			if tc.path == "/index.html" && res.Header.Get("Cache-Control") != "no-cache" {
				t.Errorf("GET /index.html: got Cache-Control %q, want no-cache", res.Header.Get("Cache-Control"))
			}
		})
	}
}

func TestTodoAPI(t *testing.T) {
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

	res, err := srv.Client().Get(srv.URL + "/api/todos/999")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /api/todos/999: got status %d, want 404", res.StatusCode)
	}
}
