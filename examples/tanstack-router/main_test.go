package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestTanStackRouter(t *testing.T) {
	const bundle = "web/dist/server/ssr/entry-server.cjs"
	if _, err := os.Stat(bundle); err != nil {
		if os.IsNotExist(err) && os.Getenv("PBSSR_REQUIRE_FIXTURES") != "1" {
			t.Skip("run make build before the integration test")
		}
		t.Fatalf("SSR bundle unavailable: %v", err)
	}
	handler, site, err := newApp(false, "https://example.test")
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()
	server := httptest.NewServer(handler)
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	for _, tc := range []struct {
		path         string
		status       int
		want, absent []string
	}{
		{"/", 200, []string{"<!DOCTYPE html><html", "<title>Field notes | PBSSR</title>", "Walk to the river", "Market shortcut", "$_TSR.router=", "queryHash", "/assets/"}, []string{"data-pbssr-head", "__PB_SSR_DATA__", "PBSSR_EXCLUDED_QUERY_SENTINEL"}},
		{"/notes/1", 200, []string{"<title>Walk to the river | PBSSR</title>", "Take the footbridge beside the market.", "$_TSR.router=", "Clicks: "}, []string{"data-pbssr-head"}},
		{"/old", 307, nil, nil},
		{"/notes/missing", 404, []string{"Note not found", "$_TSR.router="}, nil},
		{"/does-not-exist", 404, []string{"Note not found"}, nil},
		{"/notes/1?headOnly=1", 200, []string{"<title>Walk to the river | PBSSR</title>", `<div id="root"></div>`, "/assets/"}, []string{"$_TSR", "Take the footbridge", "queryHash"}},
		{"/notes/missing?headOnly=1", 404, []string{`<div id="root"></div>`}, []string{"$_TSR"}},
		{"/index.html", 200, []string{`<div id="root"></div>`, "noindex, nofollow"}, []string{"$_TSR", "Walk to the river"}},
		{"/server/entry-server.cjs", 404, nil, []string{"$_TSR"}},
		{"/server/ssr/entry-server.cjs", 404, nil, []string{"$_TSR"}},
		{"/server/pbssr-manifest.json", 404, nil, nil},
		{"/server/ssr/pbssr-manifest.json", 404, nil, nil},
	} {
		t.Run(tc.path, func(t *testing.T) {
			response, err := client.Get(server.URL + tc.path)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			data, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			body := string(data)
			if response.StatusCode != tc.status {
				t.Fatalf("status=%d, want %d: %s", response.StatusCode, tc.status, body)
			}
			for _, want := range tc.want {
				if !strings.Contains(body, want) {
					t.Errorf("missing %q in %s", want, body)
				}
			}
			for _, absent := range tc.absent {
				if strings.Contains(body, absent) {
					t.Errorf("unexpected %q in response", absent)
				}
			}
			if tc.path == "/old" && response.Header.Get("Location") != "/notes/1" {
				t.Errorf("redirect Location=%q", response.Header.Get("Location"))
			}
			if tc.path == "/notes/1" && response.Header.Get("X-Example-Route") != "note" {
				t.Error("router response headers were lost")
			}
			if tc.path == "/index.html" && response.Header.Get("Cache-Control") != "no-cache" {
				t.Error("shell must be revalidated")
			}
		})
	}
}
