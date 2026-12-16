package ssrfixtures_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/asynccontext"
	"github.com/nedpals/playground/pbssr/runtime"
)

func newFixtureSite(t *testing.T, framework string) *httptest.Server {
	t.Helper()
	return newFixtureSiteWithRenderer(t, framework, pbssr.Config{})
}

func newFixtureSiteWithRenderer(t *testing.T, framework string, renderer pbssr.Config) *httptest.Server {
	t.Helper()
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicDir: "dist/" + framework,
		Origin:    "http://example.test",
		Renderer:  renderer,
	})
	if err != nil {
		t.Fatalf("NewSite(%s): %v", framework, err)
	}
	t.Cleanup(func() { _ = site.Close() })
	server := httptest.NewServer(site)
	t.Cleanup(server.Close)
	return server
}

func fixtureAssetURL(t *testing.T, body, pattern string) string {
	t.Helper()
	match := regexp.MustCompile(pattern).FindStringSubmatch(body)
	if len(match) != 2 {
		t.Fatalf("expected asset matching %q in HTML:\n%s", pattern, body)
	}
	return match[1]
}

func requireAsset(t *testing.T, baseURL, assetURL, contentTypePart, bodyPart string) {
	t.Helper()
	resp, err := http.Get(baseURL + assetURL)
	if err != nil {
		t.Fatalf("GET %s: %v", assetURL, err)
	}
	defer resp.Body.Close()
	body := string(readBody(t, resp))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d", assetURL, resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, contentTypePart) {
		t.Fatalf("GET %s Content-Type = %q, want %q", assetURL, ct, contentTypePart)
	}
	if !strings.Contains(body, bodyPart) {
		t.Fatalf("GET %s body missing %q:\n%s", assetURL, bodyPart, body)
	}
}

func TestSvelte5SyncSSRInGoja(t *testing.T) {
	ensureBuilt(t)
	server := newFixtureSite(t, "svelte")

	resp, err := http.Get(server.URL + "/?label=Goja+Svelte&count=9")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body := string(readBody(t, resp))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("Content-Type = %q", ct)
	}
	for _, want := range []string{
		"<title>Goja Svelte inside Goja</title>",
		`data-framework="svelte"`,
		`data-request-url="/?label=Goja+Svelte&amp;count=9"`,
		`data-initial-count="9"`,
		`<button type="button" id="counter" class="svelte-`,
		"Count: 9",
		"SSR content from Goja Svelte",
		`id="__PB_SSR_DATA__" type="application/json" nonce="pbssr-svelte-nonce"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in HTML:\n%s", want, body)
		}
	}
	for _, forbidden := range []string{
		"<!--pbssr-head-->",
		"<!--/pbssr-head-->",
		"<!--ssr-outlet-->",
		"Svelte fallback",
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("HTML contains unreplaced marker/fallback %q:\n%s", forbidden, body)
		}
	}
	headEnd := strings.Index(body, "</head>")
	titleIndex := strings.Index(body, "<title>Goja Svelte inside Goja</title>")
	if titleIndex < 0 || headEnd < 0 || titleIndex > headEnd {
		t.Fatalf("expected Svelte render().head title inside <head>:\n%s", body)
	}
	scriptURL := fixtureAssetURL(t, body, `src="(/assets/index-[\w-]+\.js)"`)
	cssURL := fixtureAssetURL(t, body, `href="(/assets/index-[\w-]+\.css)"`)
	requireAsset(t, server.URL, scriptURL, "javascript", "hydrate")
	requireAsset(t, server.URL, cssURL, "text/css", "rgb(12, 34, 56)")

	privateResp, err := http.Get(server.URL + "/server/ssr/entry-server.cjs")
	if err != nil {
		t.Fatalf("GET private server artifact: %v", err)
	}
	privateResp.Body.Close()
	if privateResp.StatusCode != http.StatusNotFound {
		t.Fatalf("private server artifact status = %d, want 404", privateResp.StatusCode)
	}
}

func TestSvelte5AsyncSSRInGoja(t *testing.T) {
	ensureBuilt(t)
	server := newFixtureSiteWithRenderer(t, "svelte", pbssr.Config{
		Runtime: runtime.Config{
			Modules: []runtime.Module{asynccontext.New()},
		},
	})

	resp, err := http.Get(server.URL + "/async?label=Goja+Async&count=4")
	if err != nil {
		t.Fatalf("GET /async: %v", err)
	}
	body := string(readBody(t, resp))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	for _, want := range []string{
		"<title>Goja Async async inside Goja</title>",
		`data-framework="svelte"`,
		`data-request-url="/async?label=Goja+Async&amp;count=4"`,
		`data-async="true"`,
		`<p id="async-content">async data for Goja Async</p>`,
		"Count: 4",
		`id="__PB_SSR_DATA__" type="application/json" nonce="pbssr-svelte-nonce"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in async HTML:\n%s", want, body)
		}
	}
	for _, forbidden := range []string{
		"<!--pbssr-head-->",
		"<!--/pbssr-head-->",
		"<!--ssr-outlet-->",
		"Svelte fallback",
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("async HTML contains unreplaced marker/fallback %q:\n%s", forbidden, body)
		}
	}
	scriptURL := fixtureAssetURL(t, body, `src="(/assets/index-[\w-]+\.js)"`)
	cssURL := fixtureAssetURL(t, body, `href="(/assets/index-[\w-]+\.css)"`)
	requireAsset(t, server.URL, scriptURL, "javascript", "AsyncApp")
	requireAsset(t, server.URL, cssURL, "text/css", "rgb(12, 34, 56)")
}

func TestSvelte5AsyncRequiresAsyncLocalStorage(t *testing.T) {
	ensureBuilt(t)
	template, err := os.ReadFile("dist/svelte/client/index.html")
	if err != nil {
		t.Fatal(err)
	}
	renderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFile("dist/svelte/server/ssr/entry-server.cjs").WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = renderer.Close() })
	_, err = renderer.Fetch(
		httptest.NewRequest(http.MethodGet, "http://127.0.0.1/async?label=NoStore", nil),
		pbssr.FetchOptions{Context: map[string]any{"template": string(template)}},
	)
	if err == nil || !strings.Contains(err.Error(), "async_local_storage_unavailable") {
		t.Fatalf("expected Svelte async render to require AsyncLocalStorage, got: %v", err)
	}
}

func TestSolidSyncSSRInGoja(t *testing.T) {
	ensureBuilt(t)
	server := newFixtureSite(t, "solid")

	resp, err := http.Get(server.URL + "/?label=Goja+Solid&count=7")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body := string(readBody(t, resp))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	for _, want := range []string{
		"<title>Goja Solid inside Goja</title>",
		`data-framework="solid"`,
		`data-request-url="/?label=Goja+Solid&amp;count=7"`,
		`data-hk="00"`,
		`data-initial-count="7"`,
		"Count: ",
		"SSR content from ",
		`id="__PB_SSR_DATA__" type="application/json" nonce="pbssr-solid-nonce"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in HTML:\n%s", want, body)
		}
	}
	for _, forbidden := range []string{
		"<!--pbssr-head-->",
		"<!--/pbssr-head-->",
		"<!--ssr-outlet-->",
		"Solid fallback",
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("HTML contains unreplaced marker/fallback %q:\n%s", forbidden, body)
		}
	}
	headEnd := strings.Index(body, "</head>")
	hydrationIndex := strings.Index(body, `window._$HY`)
	moduleIndex := strings.Index(body, `<script type="module"`)
	if headEnd < 0 || hydrationIndex < 0 || moduleIndex < 0 || hydrationIndex > headEnd || hydrationIndex > moduleIndex {
		t.Fatalf("expected Solid hydration script in <head> before module script:\n%s", body)
	}
	if !strings.Contains(body, `<script nonce="pbssr-solid-nonce">window._$HY`) {
		t.Fatalf("expected nonce on Solid hydration script:\n%s", body)
	}
	if strings.Count(body, "window._$HY") != 1 {
		t.Fatalf("expected one Solid hydration script:\n%s", body)
	}
	scriptURL := fixtureAssetURL(t, body, `src="(/assets/index-[\w-]+\.js)"`)
	cssURL := fixtureAssetURL(t, body, `href="(/assets/index-[\w-]+\.css)"`)
	requireAsset(t, server.URL, scriptURL, "javascript", "hydrate")
	requireAsset(t, server.URL, cssURL, "text/css", "rgb(30, 120, 200)")
}

func TestSolidAsyncSSRInGoja(t *testing.T) {
	ensureBuilt(t)
	server := newFixtureSite(t, "solid")

	resp, err := http.Get(server.URL + "/async?label=Goja+Async&count=4")
	if err != nil {
		t.Fatalf("GET /async: %v", err)
	}
	body := string(readBody(t, resp))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	for _, want := range []string{
		"<title>Goja Async async inside Goja</title>",
		`data-framework="solid"`,
		`data-request-url="/async?label=Goja+Async&amp;count=4"`,
		`data-async="true"`,
		`id="async-content"`,
		"async data for Goja Async</p>",
		`id="__PB_SSR_DATA__" type="application/json" nonce="pbssr-solid-nonce"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in async HTML:\n%s", want, body)
		}
	}
	for _, forbidden := range []string{
		"Loading async data...",
		"<!--pbssr-head-->",
		"<!--/pbssr-head-->",
		"<!--ssr-outlet-->",
		"Solid fallback",
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("async HTML contains unexpected %q:\n%s", forbidden, body)
		}
	}
	scriptURL := fixtureAssetURL(t, body, `src="(/assets/index-[\w-]+\.js)"`)
	cssURL := fixtureAssetURL(t, body, `href="(/assets/index-[\w-]+\.css)"`)
	requireAsset(t, server.URL, scriptURL, "javascript", "AsyncApp")
	requireAsset(t, server.URL, cssURL, "text/css", "rgb(30, 120, 200)")
}

func TestSolidStreamingSSRInGoja(t *testing.T) {
	ensureBuilt(t)
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicDir: "dist/solid",
		Origin:    "http://example.test",
		Stream:    true,
	})
	if err != nil {
		t.Fatalf("NewSite(solid stream): %v", err)
	}
	t.Cleanup(func() { _ = site.Close() })
	server := httptest.NewServer(site)
	t.Cleanup(server.Close)

	resp, err := http.Get(server.URL + "/stream?label=Goja+Stream&count=6")
	if err != nil {
		t.Fatalf("GET /stream: %v", err)
	}
	body := string(readBody(t, resp))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	for _, want := range []string{
		"<title>Goja Stream async inside Goja</title>",
		`data-framework="solid"`,
		`data-request-url="/stream?label=Goja+Stream&amp;count=6"`,
		`data-async="true"`,
		`<template id="pl-`,
		"$df(",
		">async data for Goja Stream</p>",
		`id="__PB_SSR_DATA__" type="application/json" nonce="pbssr-solid-nonce"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in streaming HTML:\n%s", want, body)
		}
	}
	for _, forbidden := range []string{
		"<!--pbssr-head-->",
		"<!--/pbssr-head-->",
		"<!--ssr-outlet-->",
		"Solid fallback",
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("streaming HTML contains unexpected %q:\n%s", forbidden, body)
		}
	}
	scriptURL := fixtureAssetURL(t, body, `src="(/assets/index-[\w-]+\.js)"`)
	cssURL := fixtureAssetURL(t, body, `href="(/assets/index-[\w-]+\.css)"`)
	requireAsset(t, server.URL, scriptURL, "javascript", "AsyncApp")
	requireAsset(t, server.URL, cssURL, "text/css", "rgb(30, 120, 200)")
}

func TestSvelteSolidFixtureBundleConditions(t *testing.T) {
	ensureBuilt(t)

	solidServer, err := os.ReadFile("dist/solid/server/ssr/entry-server.cjs")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(solidServer), "data-hk") || !strings.Contains(string(solidServer), "generateHydrationScript") {
		t.Fatalf("expected Solid server bundle to use the Server/hydratable compiler output")
	}
	solidClient, err := os.ReadFile(fixtureClientJS(t, "dist/solid/client", "dist/solid/client/index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(solidClient), "getNextElement") {
		t.Fatalf("expected Solid client bundle to compile the hydratable DOM path")
	}
	svelteServer, err := os.ReadFile("dist/svelte/server/ssr/entry-server.cjs")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(svelteServer), "als_import ??= import(") ||
		strings.Contains(string(svelteServer), "(module_name) => import(") {
		t.Fatalf("Svelte server bundle contains dynamic import syntax unsupported by Goja")
	}
}

func fixtureClientJS(t *testing.T, clientDir, htmlPath string) string {
	t.Helper()
	raw, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`src="(/assets/index-[\w-]+\.js)"`).FindStringSubmatch(string(raw))
	if len(match) != 2 {
		t.Fatalf("no client script in %s", htmlPath)
	}
	return clientDir + match[1]
}

func TestSvelteSolidBrowser(t *testing.T) {
	if os.Getenv("PBSSR_VERIFY_BROWSER") != "1" {
		t.Skip("set PBSSR_VERIFY_BROWSER=1 and install Playwright Chromium")
	}
	ensureBuilt(t)

	type fixtureCase struct {
		name string
		csp  string
		dir  string
	}
	cases := []fixtureCase{
		{
			name: "svelte",
			dir:  "dist/svelte",
			csp:  "default-src 'self'; script-src 'self' 'nonce-pbssr-svelte-nonce'; style-src 'self'; base-uri 'none'; object-src 'none'",
		},
		{
			name: "solid",
			dir:  "dist/solid",
			csp:  "default-src 'self'; script-src 'self' 'nonce-pbssr-solid-nonce'; style-src 'self'; base-uri 'none'; object-src 'none'",
		},
	}
	urls := make([]string, 0, len(cases))
	for _, tc := range cases {
		renderer := pbssr.Config{}
		if tc.name == "svelte" {
			renderer.Runtime.Modules = []runtime.Module{asynccontext.New()}
		}
		site, err := pbssr.NewSite(pbssr.SiteConfig{
			PublicDir: tc.dir,
			Origin:    "http://example.test",
			Renderer:  renderer,
		})
		if err != nil {
			t.Fatalf("NewSite(%s): %v", tc.name, err)
		}
		t.Cleanup(func() { _ = site.Close() })
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Security-Policy", tc.csp)
			site.ServeHTTP(w, req)
		}))
		t.Cleanup(server.Close)
		urls = append(urls, server.URL)
	}

	cmd := exec.CommandContext(t.Context(), "node", "testdata/svelte-solid-browser.mjs", urls[0], urls[1])
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Svelte/Solid browser checks: %v\n%s", err, out)
	}
	t.Log(string(out))
}
