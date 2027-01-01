package prerender_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/prerender"
)

func newTestSite(t *testing.T, cfg pbssr.SiteConfig, bundleJS string) *pbssr.Site {
	t.Helper()
	if cfg.PublicDir == "" && cfg.PublicFS == nil {
		cfg.PublicFS = fstest.MapFS{
			"server/ssr/pbssr-manifest.json": {Data: []byte(`{"version":2,"kind":"ssr","entry":"server/ssr/entry.cjs","global":"__SSR__","template":"client/index.html","clientDir":"client"}`)},
			"server/ssr/entry.cjs":           {Data: []byte(bundleJS)},
			"server/ssr/entry.cjs.map":       {Data: []byte(`{}`)},
			"client/index.html":              {Data: []byte(`<!doctype html><html><body>SHELL<!--ssr--></body></html>`)},
			"client/assets/app.js":           {Data: []byte(`console.log("app")`)},
			"client/sw.js":                   {Data: []byte(`// sw`)},
			"client/api/secret.json":         {Data: []byte(`{"secret":true}`)},
			"client/server/internal.js":      {Data: []byte(`// internal`)},
			"client/_/admin.html":            {Data: []byte(`admin`)},
			"client/.vite/manifest.json":     {Data: []byte(`{}`)},
		}
	}
	site, err := pbssr.NewSite(cfg)
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}
	t.Cleanup(func() { _ = site.Close() })
	return site
}

func TestExportBasicMountedSite(t *testing.T) {
	bundle := `globalThis.__SSR__ = {
  fetch(req, ctx) {
    const u = new URL(req.url);
    const body = ctx.template.replace('<!--ssr-->', req.method + ' ' + u.origin + u.pathname);
    return new Response(body, {
      status: 200,
      headers: {
        'content-type': 'text/html; charset=utf-8',
        'cache-control': 'public, max-age=60',
        'vary': 'Accept-Encoding',
      },
    });
  }
};`
	site := newTestSite(t, pbssr.SiteConfig{MountPath: "/pbssr"}, bundle)
	dest := filepath.Join(t.TempDir(), "out")

	err := prerender.Export(context.Background(), site, prerender.Options{
		BaseURL:     "https://example.com/pbssr/",
		Routes:      []string{"/", "/about/", "/docs/guide/"},
		Destination: dest,
	})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	wantPages := map[string]string{
		"index.html":            "GET https://example.com/pbssr/",
		"about/index.html":      "GET https://example.com/pbssr/about/",
		"docs/guide/index.html": "GET https://example.com/pbssr/docs/guide/",
	}
	for rel, want := range wantPages {
		data, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if !strings.Contains(string(data), want) {
			t.Fatalf("%s = %q, want substring %q", rel, string(data), want)
		}
	}

	for _, rel := range []string{"assets/app.js", "sw.js"} {
		if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("expected public file %s: %v", rel, err)
		}
	}
	for _, excluded := range []string{"api/secret.json", "server/internal.js", "_/admin.html", ".vite/manifest.json"} {
		if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(excluded))); err == nil {
			t.Fatalf("private file %s must not be exported", excluded)
		}
	}

	// Verify ownership marker exists and shell index.html was replaced by SSR output.
	if _, err := os.Stat(filepath.Join(dest, ".pbssr-prerender")); err != nil {
		t.Fatalf("expected ownership marker: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dest)
		if err != nil {
			t.Fatalf("stat dest: %v", err)
		}
		if perm := info.Mode().Perm(); perm&0o555 != 0o555 {
			t.Fatalf("dest mode = %o, want readable and traversable (0755)", perm)
		}
	}
	rootHTML, _ := os.ReadFile(filepath.Join(dest, "index.html"))
	if strings.Contains(string(rootHTML), "<!--ssr-->") {
		t.Fatalf("root index.html looks like unrendered shell: %q", string(rootHTML))
	}

	// Confirm no leftover staging or lock files in parent dir.
	entries, err := os.ReadDir(filepath.Dir(dest))
	if err != nil {
		t.Fatalf("ReadDir parent: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "out" {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Fatalf("unexpected sibling entries after Export: %v", names)
	}
}

func basicHTMLBundle(extraHeaders string) string {
	if extraHeaders != "" {
		extraHeaders = ", " + extraHeaders
	}
	return `globalThis.__SSR__ = {
  fetch(req, ctx) {
    const u = new URL(req.url);
    const extra = (ctx && ctx.label) ? ':' + ctx.label : '';
    const html = ctx.template.replace('<!--ssr-->', u.pathname + extra);
    return new Response(html, {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8', 'cache-control': 'public, max-age=60'` + extraHeaders + ` },
    });
  }
};`
}

func TestExportSiteConfigRequirements(t *testing.T) {
	bundle := basicHTMLBundle("")
	dest := filepath.Join(t.TempDir(), "out")

	// Nil site.
	if err := prerender.Export(context.Background(), nil, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/"},
		Destination: dest,
	}); err == nil {
		t.Fatal("expected error for nil site")
	}

	// Caching enabled.
	cachedSite := newTestSite(t, pbssr.SiteConfig{Cache: &pbssr.CacheConfig{TTL: time.Minute}}, bundle)
	if err := prerender.Export(context.Background(), cachedSite, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/"},
		Destination: dest,
	}); err == nil || !strings.Contains(err.Error(), "caching") {
		t.Fatalf("expected caching error, got %v", err)
	}

	// Streaming enabled.
	streamSite := newTestSite(t, pbssr.SiteConfig{Stream: true}, bundle)
	if err := prerender.Export(context.Background(), streamSite, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/"},
		Destination: dest,
	}); err == nil || !strings.Contains(err.Error(), "streaming") {
		t.Fatalf("expected streaming error, got %v", err)
	}

	// Closed site.
	closedSite := newTestSite(t, pbssr.SiteConfig{}, bundle)
	_ = closedSite.Close()
	if err := prerender.Export(context.Background(), closedSite, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/"},
		Destination: dest,
	}); err == nil || !errors.Is(err, pbssr.ErrClosed) {
		t.Fatalf("expected ErrClosed, got %v", err)
	}
}

func TestExportBaseURLAndMountValidation(t *testing.T) {
	site := newTestSite(t, pbssr.SiteConfig{MountPath: "/pbssr"}, basicHTMLBundle(""))
	dest := filepath.Join(t.TempDir(), "out")

	badBaseURLs := []string{
		"",
		"/pbssr/",
		"ftp://example.com/pbssr/",
		"https://user:pass@example.com/pbssr/",
		"https://example.com/pbssr/?a=1",
		"https://example.com/pbssr/#frag",
		"https://example.com/pbssr%2F/",
		"https://example.com//pbssr/",
		"https://example.com/",           // mount mismatch: site expects /pbssr
		"https://example.com/other/",     // mount mismatch
		"https://example.com/pbssr/sub/", // mount mismatch
	}
	for _, base := range badBaseURLs {
		t.Run(base, func(t *testing.T) {
			err := prerender.Export(context.Background(), site, prerender.Options{
				BaseURL:     base,
				Routes:      []string{"/"},
				Destination: dest,
			})
			if err == nil {
				t.Fatalf("expected error for BaseURL %q", base)
			}
		})
	}
}

func TestExportRouteValidation(t *testing.T) {
	site := newTestSite(t, pbssr.SiteConfig{}, basicHTMLBundle(""))
	dest := filepath.Join(t.TempDir(), "out")

	cases := []struct {
		name   string
		routes []string
	}{
		{"empty slice", nil},
		{"empty route", []string{""}},
		{"missing leading slash", []string{"about/"}},
		{"missing trailing slash", []string{"/about"}},
		{"double slash", []string{"/a//b/"}},
		{"dot segment", []string{"/a/./b/"}},
		{"dotdot segment", []string{"/a/../b/"}},
		{"query", []string{"/about/?a=1"}},
		{"fragment", []string{"/about/#x"}},
		{"percent encoded", []string{"/about%20me/"}},
		{"backslash", []string{`/about\x/`}},
		{"duplicate", []string{"/about/", "/about/"}},
		{"private api", []string{"/api/"}},
		{"private server", []string{"/server/"}},
		{"private underscore", []string{"/_/"}},
		{"private vite", []string{"/.vite/"}},
		{"reserved marker", []string{"/.pbssr-prerender/"}},
		{"reserved marker case", []string{"/.PBSSR-PRERENDER/"}},
		{"case-insensitive duplicate", []string{"/Docs/", "/docs/"}},
		{"root vs index.html dir", []string{"/", "/index.html/"}},
		{"index.html dir vs root", []string{"/index.html/", "/"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := prerender.Export(context.Background(), site, prerender.Options{
				BaseURL:     "https://example.com/",
				Routes:      tc.routes,
				Destination: dest,
			})
			if err == nil {
				t.Fatalf("expected error for routes %v", tc.routes)
			}
		})
	}
}

func TestExportOptionsCallbackAndCredentialRejection(t *testing.T) {
	site := newTestSite(t, pbssr.SiteConfig{}, basicHTMLBundle(""))
	parent := t.TempDir()

	// Valid callback supplies Context and leaves Origin empty.
	dest := filepath.Join(parent, "ok")
	var seenCount int
	err := prerender.Export(context.Background(), site, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/", "/about/"},
		Destination: dest,
		Options: func(req *http.Request) (pbssr.FetchOptions, error) {
			seenCount++
			if req.Method != http.MethodGet || req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" {
				t.Errorf("expected fresh anonymous GET, got %s cookie=%q auth=%q", req.Method, req.Header.Get("Cookie"), req.Header.Get("Authorization"))
			}
			return pbssr.FetchOptions{
				Context: map[string]any{"label": "from-opts"},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("Export with valid Options callback: %v", err)
	}
	if seenCount != 2 {
		t.Fatalf("Options callback invoked %d times, want 2", seenCount)
	}
	data, _ := os.ReadFile(filepath.Join(dest, "about/index.html"))
	if !strings.Contains(string(data), "/about/:from-opts") {
		t.Fatalf("about/index.html = %q, want context label", string(data))
	}

	// Rejections via callback.
	cbCases := []struct {
		name string
		fn   func(*http.Request) (pbssr.FetchOptions, error)
	}{
		{"callback error", func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{}, errors.New("boom")
		}},
		{"mismatched origin", func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{Origin: "https://other.example"}, nil
		}},
		{"RequestHeaders Cookie", func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{RequestHeaders: http.Header{"Cookie": {"sid=1"}}}, nil
		}},
		{"RequestHeaders Authorization", func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{RequestHeaders: http.Header{"Authorization": {"Bearer secret"}}}, nil
		}},
		{"SubrequestHeaders Authorization", func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{SubrequestHeaders: http.Header{"Proxy-Authorization": {"Basic x"}}}, nil
		}},
		{"mutated req Cookie", func(r *http.Request) (pbssr.FetchOptions, error) {
			r.Header.Set("Cookie", "sid=1")
			return pbssr.FetchOptions{}, nil
		}},
		{"mutated req Method", func(r *http.Request) (pbssr.FetchOptions, error) {
			r.Method = http.MethodPost
			return pbssr.FetchOptions{}, nil
		}},
		{"mutated req URL", func(r *http.Request) (pbssr.FetchOptions, error) {
			r.URL.RawQuery = "admin=1"
			return pbssr.FetchOptions{}, nil
		}},
		{"unsafe HostResponseHeaders private", func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{HostResponseHeaders: http.Header{"Cache-Control": {"private, no-store"}}}, nil
		}},
		{"unsafe HostResponseHeaders Set-Cookie", func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{HostResponseHeaders: http.Header{"Set-Cookie": {"a=1"}}}, nil
		}},
		{"unsafe HostResponseHeaders Vary", func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{HostResponseHeaders: http.Header{"Vary": {"Cookie"}}}, nil
		}},
		{"unsafe HostResponseHeaders Content-Encoding", func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{HostResponseHeaders: http.Header{"Content-Encoding": {"gzip"}}}, nil
		}},
	}
	for _, tc := range cbCases {
		t.Run(tc.name, func(t *testing.T) {
			err := prerender.Export(context.Background(), site, prerender.Options{
				BaseURL:     "https://example.com/",
				Routes:      []string{"/about/"},
				Destination: filepath.Join(parent, "fail-"+strings.ReplaceAll(tc.name, " ", "-")),
				Options:     tc.fn,
			})
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), "/about/") {
				t.Fatalf("error %q does not report route path /about/", err.Error())
			}
		})
	}
}

func TestExportStrictResponsePolicy(t *testing.T) {
	bundle := `globalThis.__SSR__ = {
  fetch(req) {
    const p = new URL(req.url).pathname;
    const h = (extra) => Object.assign({
      'content-type': 'text/html; charset=utf-8',
      'cache-control': 'public, max-age=60',
    }, extra);
    switch (p) {
      case '/redirect/': return new Response(null, { status: 302, headers: { location: '/other/' } });
      case '/perm-redirect/': return new Response(null, { status: 308, headers: { location: '/other/' } });
      case '/notfound/': return new Response('nope', { status: 404, headers: h({}) });
      case '/error/': return new Response('boom', { status: 500, headers: h({}) });
      case '/created/': return new Response('ok', { status: 201, headers: h({}) });
      case '/json/': return new Response('{}', { status: 200, headers: { 'content-type': 'application/json', 'cache-control': 'public, max-age=60' } });
      case '/no-ct/': return new Response('ok', { status: 200, headers: { 'cache-control': 'public, max-age=60' } });
      case '/no-cc/': return new Response('ok', { status: 200, headers: { 'content-type': 'text/html' } });
      case '/max-age-only/': return new Response('ok', { status: 200, headers: { 'content-type': 'text/html', 'cache-control': 'max-age=60' } });
      case '/cc-private/': return new Response('ok', { status: 200, headers: h({ 'cache-control': 'public, private, max-age=60' }) });
      case '/cc-nostore/': return new Response('ok', { status: 200, headers: h({ 'cache-control': 'public, no-store' }) });
      case '/cc-nocache/': return new Response('ok', { status: 200, headers: h({ 'cache-control': 'public, no-cache' }) });
      case '/cc-must-reval/': return new Response('ok', { status: 200, headers: h({ 'cache-control': 'public, must-revalidate' }) });
      case '/cc-zero/': return new Response('ok', { status: 200, headers: h({ 'cache-control': 'public, max-age=0' }) });
      case '/cc-conflict-num/': return new Response('ok', { status: 200, headers: h({ 'cache-control': 'public, max-age=60, max-age=30' }) });
      case '/cc-multi-conflict/': {
        const headers = new Headers();
        headers.append('content-type', 'text/html');
        headers.append('cache-control', 'public, max-age=60');
        headers.append('cache-control', 'private');
        return new Response('ok', { status: 200, headers });
      }
      case '/set-cookie/': return new Response('ok', { status: 200, headers: h({ 'set-cookie': 'a=b' }) });
      case '/pragma/': return new Response('ok', { status: 200, headers: h({ 'pragma': 'no-cache' }) });
      case '/vary-star/': return new Response('ok', { status: 200, headers: h({ 'vary': '*' }) });
      case '/vary-cookie/': return new Response('ok', { status: 200, headers: h({ 'vary': 'Cookie' }) });
      case '/vary-lang/': return new Response('ok', { status: 200, headers: h({ 'vary': 'Accept-Encoding, Accept-Language' }) });
      case '/location-200/': return new Response('ok', { status: 200, headers: h({ 'location': '/elsewhere/' }) });
      case '/enc-gzip/': return new Response('ok', { status: 200, headers: h({ 'content-encoding': 'gzip' }) });
      case '/enc-br/': return new Response('ok', { status: 200, headers: h({ 'content-encoding': 'br' }) });
      case '/enc-empty/': return new Response('ok', { status: 200, headers: h({ 'content-encoding': '' }) });
      case '/enc-identity/': return new Response('ok', { status: 200, headers: h({ 'content-encoding': 'identity', 'vary': 'Accept-Encoding' }) });
      default: return new Response('ok', { status: 200, headers: h({ 'cache-control': 'public, max-age=300, immutable', 'vary': 'Accept-Encoding' }) });
    }
  }
};`
	site := newTestSite(t, pbssr.SiteConfig{}, bundle)
	parent := t.TempDir()

	// Valid immutable + Vary: Accept-Encoding and explicit identity Content-Encoding pass.
	for _, route := range []string{"/good/", "/enc-identity/"} {
		if err := prerender.Export(context.Background(), site, prerender.Options{
			BaseURL:     "https://example.com/",
			Routes:      []string{route},
			Destination: filepath.Join(parent, strings.Trim(route, "/")),
		}); err != nil {
			t.Fatalf("expected %s to succeed: %v", route, err)
		}
	}

	rejected := []string{
		"/redirect/",
		"/perm-redirect/",
		"/notfound/",
		"/error/",
		"/created/",
		"/json/",
		"/no-ct/",
		"/no-cc/",
		"/max-age-only/",
		"/cc-private/",
		"/cc-nostore/",
		"/cc-nocache/",
		"/cc-must-reval/",
		"/cc-zero/",
		"/cc-conflict-num/",
		"/cc-multi-conflict/",
		"/set-cookie/",
		"/pragma/",
		"/vary-star/",
		"/vary-cookie/",
		"/vary-lang/",
		"/location-200/",
		"/enc-gzip/",
		"/enc-br/",
		"/enc-empty/",
	}
	for _, route := range rejected {
		t.Run(route, func(t *testing.T) {
			err := prerender.Export(context.Background(), site, prerender.Options{
				BaseURL:     "https://example.com/",
				Routes:      []string{route},
				Destination: filepath.Join(parent, strings.Trim(route, "/")),
			})
			if err == nil {
				t.Fatalf("expected route %s to be rejected", route)
			}
			if !strings.Contains(err.Error(), route) {
				t.Fatalf("error %q should mention route %q", err.Error(), route)
			}
		})
	}
}

func TestExportCollisionsAndSymlinks(t *testing.T) {
	bundle := basicHTMLBundle("")

	// Route vs static exact file collision: /about/ -> about/index.html.
	collisionSite := newTestSite(t, pbssr.SiteConfig{
		PublicFS: fstest.MapFS{
			"server/ssr/pbssr-manifest.json": {Data: []byte(`{"version":2,"kind":"ssr","entry":"server/ssr/entry.cjs","global":"__SSR__","template":"client/index.html","clientDir":"client"}`)},
			"server/ssr/entry.cjs":           {Data: []byte(bundle)},
			"client/index.html":              {Data: []byte(`SHELL<!--ssr-->`)},
			"client/about/index.html":        {Data: []byte(`STATIC`)},
			"client/docs":                    {Data: []byte(`FILE`)},
		},
	}, "")
	dest := filepath.Join(t.TempDir(), "out")
	if err := prerender.Export(context.Background(), collisionSite, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/about/"},
		Destination: dest,
	}); err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatalf("expected exact collision error, got %v", err)
	}
	if err := prerender.Export(context.Background(), collisionSite, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/docs/guide/"},
		Destination: dest,
	}); err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatalf("expected file-vs-dir collision error, got %v", err)
	}
	if err := prerender.Export(context.Background(), collisionSite, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/About/"},
		Destination: dest,
	}); err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatalf("expected case-insensitive route-vs-static collision error, got %v", err)
	}

	// Case-insensitive static asset collision rejected on all platforms.
	dupStaticSite := newTestSite(t, pbssr.SiteConfig{
		PublicFS: fstest.MapFS{
			"server/ssr/pbssr-manifest.json": {Data: []byte(`{"version":2,"kind":"ssr","entry":"server/ssr/entry.cjs","global":"__SSR__","template":"client/index.html","clientDir":"client"}`)},
			"server/ssr/entry.cjs":           {Data: []byte(bundle)},
			"client/index.html":              {Data: []byte(`SHELL<!--ssr-->`)},
			"client/assets/App.js":           {Data: []byte(`upper`)},
			"client/assets/app.js":           {Data: []byte(`lower`)},
		},
	}, "")
	if err := prerender.Export(context.Background(), dupStaticSite, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/"},
		Destination: dest,
	}); err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatalf("expected case-insensitive static asset collision error, got %v", err)
	}

	// Reserved root ownership marker in static assets rejected case-insensitively.
	markerStaticSite := newTestSite(t, pbssr.SiteConfig{
		PublicFS: fstest.MapFS{
			"server/ssr/pbssr-manifest.json": {Data: []byte(`{"version":2,"kind":"ssr","entry":"server/ssr/entry.cjs","global":"__SSR__","template":"client/index.html","clientDir":"client"}`)},
			"server/ssr/entry.cjs":           {Data: []byte(bundle)},
			"client/index.html":              {Data: []byte(`SHELL<!--ssr-->`)},
			"client/.PBSSR-PRERENDER":        {Data: []byte(`spoof`)},
		},
	}, "")
	if err := prerender.Export(context.Background(), markerStaticSite, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/"},
		Destination: dest,
	}); err == nil || !strings.Contains(err.Error(), "ownership marker") {
		t.Fatalf("expected ownership marker collision error, got %v", err)
	}

	if runtime.GOOS == "windows" {
		if err := prerender.Export(context.Background(), collisionSite, prerender.Options{
			BaseURL:     "https://example.com/",
			Routes:      []string{"/CON/"},
			Destination: dest,
		}); err == nil {
			t.Fatal("expected Windows reserved route name /CON/ to be rejected")
		}
	}

	// Disk site: symlink in client dir is skipped; destination overlapping client dir is rejected.
	buildDir := t.TempDir()
	for _, sub := range []string{"server/ssr", "client/assets"} {
		if err := os.MkdirAll(filepath.Join(buildDir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		"server/ssr/pbssr-manifest.json": `{"version":2,"kind":"ssr","entry":"server/ssr/entry.cjs","global":"__SSR__","template":"client/index.html","clientDir":"client"}`,
		"server/ssr/entry.cjs":           bundle,
		"client/index.html":              `SHELL<!--ssr-->`,
		"client/assets/ok.js":            `ok`,
	} {
		if err := os.WriteFile(filepath.Join(buildDir, filepath.FromSlash(name)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	secretPath := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secretPath, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretPath, filepath.Join(buildDir, "client", "leak.txt")); err != nil {
		t.Fatal(err)
	}

	diskSite, err := pbssr.NewSite(pbssr.SiteConfig{PublicDir: buildDir})
	if err != nil {
		t.Fatalf("NewSite disk: %v", err)
	}
	defer diskSite.Close()

	// Destination equal to or inside client dir rejected.
	for _, overlap := range []string{
		filepath.Join(buildDir, "client"),
		filepath.Join(buildDir, "client", "nested-out"),
	} {
		if err := prerender.Export(context.Background(), diskSite, prerender.Options{
			BaseURL:     "https://example.com/",
			Routes:      []string{"/"},
			Destination: overlap,
		}); err == nil || !strings.Contains(err.Error(), "overlaps") {
			t.Fatalf("expected overlap error for %s, got %v", overlap, err)
		}
	}

	// Normal export skips symlink leak.txt.
	out := filepath.Join(t.TempDir(), "export")
	if err := prerender.Export(context.Background(), diskSite, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/"},
		Destination: out,
	}); err != nil {
		t.Fatalf("disk export: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "leak.txt")); err == nil {
		t.Fatal("symlink file leak.txt must not be copied")
	}
	if _, err := os.Stat(filepath.Join(out, "assets/ok.js")); err != nil {
		t.Fatalf("expected assets/ok.js: %v", err)
	}
}

type cancelOnReadFS struct {
	base   fs.FS
	cancel context.CancelFunc
	target string
}

func (c *cancelOnReadFS) Open(name string) (fs.File, error) {
	f, err := c.base.Open(name)
	if err != nil || name != c.target {
		return f, err
	}
	return &cancelOnReadFile{File: f, cancel: c.cancel}, nil
}

type cancelOnReadFile struct {
	fs.File
	cancel context.CancelFunc
	once   sync.Once
}

func (f *cancelOnReadFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	f.once.Do(f.cancel)
	return n, err
}

func TestExportCancellationAndFailedRenderPreservePriorExport(t *testing.T) {
	bundle := `globalThis.__SSR__ = {
  fetch(req, ctx) {
    const p = new URL(req.url).pathname;
    if (p === '/fail/') {
      return new Response('nope', { status: 500, headers: { 'content-type': 'text/html' } });
    }
    const html = ctx.template.replace('<!--ssr-->', 'v:' + (ctx.ver || '1') + ':' + p);
    return new Response(html, {
      status: 200,
      headers: { 'content-type': 'text/html', 'cache-control': 'public, max-age=60' },
    });
  }
};`
	baseFS := fstest.MapFS{
		"server/ssr/pbssr-manifest.json": {Data: []byte(`{"version":2,"kind":"ssr","entry":"server/ssr/entry.cjs","global":"__SSR__","template":"client/index.html","clientDir":"client"}`)},
		"server/ssr/entry.cjs":           {Data: []byte(bundle)},
		"client/index.html":              {Data: []byte(`SHELL<!--ssr-->`)},
		"client/assets/big.bin":          {Data: bytes.Repeat([]byte("A"), 128<<10)},
	}
	parent := t.TempDir()
	dest := filepath.Join(parent, "site")

	// First export publishes / and /old/.
	site1 := newTestSite(t, pbssr.SiteConfig{PublicFS: baseFS}, "")
	if err := prerender.Export(context.Background(), site1, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/", "/old/"},
		Destination: dest,
	}); err != nil {
		t.Fatalf("initial Export: %v", err)
	}

	// Failed render preserves prior export and cleans staging dir.
	err := prerender.Export(context.Background(), site1, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/", "/fail/"},
		Destination: dest,
		Options: func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{Context: map[string]any{"ver": "2"}}, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "/fail/") {
		t.Fatalf("expected /fail/ error, got %v", err)
	}
	rootHTML, _ := os.ReadFile(filepath.Join(dest, "index.html"))
	if !strings.Contains(string(rootHTML), "v:1:/") {
		t.Fatalf("prior export corrupted after failed render: %q", string(rootHTML))
	}
	if _, err := os.Stat(filepath.Join(dest, "old/index.html")); err != nil {
		t.Fatalf("prior /old/ missing after failed render: %v", err)
	}

	// Cancellation mid-copy aborts, preserves prior export, and removes staging dir.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelFS := &cancelOnReadFS{base: baseFS, cancel: cancel, target: "client/assets/big.bin"}
	siteCancel := newTestSite(t, pbssr.SiteConfig{PublicFS: cancelFS}, "")
	if err := prerender.Export(ctx, siteCancel, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/"},
		Destination: dest,
		Options: func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{Context: map[string]any{"ver": "3"}}, nil
		},
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled during copy, got %v", err)
	}
	rootHTML, _ = os.ReadFile(filepath.Join(dest, "index.html"))
	if !strings.Contains(string(rootHTML), "v:1:/") {
		t.Fatalf("prior export corrupted after mid-copy cancel: %q", string(rootHTML))
	}

	// Successful replacement drops stale /old/.
	if err := prerender.Export(context.Background(), site1, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/", "/new/"},
		Destination: dest,
		Options: func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{Context: map[string]any{"ver": "2"}}, nil
		},
	}); err != nil {
		t.Fatalf("replacement Export: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "old/index.html")); err == nil {
		t.Fatal("stale route /old/ should have been dropped on replacement")
	}
	newHTML, _ := os.ReadFile(filepath.Join(dest, "new/index.html"))
	if !strings.Contains(string(newHTML), "v:2:/new/") {
		t.Fatalf("new/index.html = %q", string(newHTML))
	}

	// No stray siblings remain.
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "site" {
		t.Fatalf("unexpected sibling entries: %v", entries)
	}
}

func TestExportOwnershipUnsafeTargetsAndConcurrency(t *testing.T) {
	bundle := basicHTMLBundle("")
	site := newTestSite(t, pbssr.SiteConfig{}, bundle)
	parent := t.TempDir()

	// Unowned non-empty dir is rejected without deleting its contents.
	unowned := filepath.Join(parent, "unowned")
	if err := os.Mkdir(unowned, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(unowned, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := prerender.Export(context.Background(), site, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/"},
		Destination: unowned,
	}); err == nil {
		t.Fatal("expected error for unowned non-empty destination")
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "precious" {
		t.Fatalf("unowned file was disturbed: data=%q err=%v", string(data), err)
	}

	// Symlink destination and file destination rejected.
	realTarget := filepath.Join(parent, "real")
	_ = os.Mkdir(realTarget, 0o755)
	symlinkDest := filepath.Join(parent, "link")
	if err := os.Symlink(realTarget, symlinkDest); err != nil {
		t.Fatal(err)
	}
	if err := prerender.Export(context.Background(), site, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/"},
		Destination: symlinkDest,
	}); err == nil {
		t.Fatal("expected error for symlink destination")
	}
	fileDest := filepath.Join(parent, "file")
	_ = os.WriteFile(fileDest, []byte("x"), 0o600)
	if err := prerender.Export(context.Background(), site, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/"},
		Destination: fileDest,
	}); err == nil {
		t.Fatal("expected error for file destination")
	}

	// CWD rejected.
	if cwd, err := os.Getwd(); err == nil {
		if err := prerender.Export(context.Background(), site, prerender.Options{
			BaseURL:     "https://example.com/",
			Routes:      []string{"/"},
			Destination: cwd,
		}); err == nil {
			t.Fatal("expected error for cwd destination")
		}
	}

	// Concurrent in-process exports succeed cleanly with no leftover files.
	concDest := filepath.Join(parent, "conc")
	var wg sync.WaitGroup
	var errCount atomic.Int32
	for i := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			err := prerender.Export(context.Background(), site, prerender.Options{
				BaseURL:     "https://example.com/",
				Routes:      []string{"/"},
				Destination: concDest,
				Options: func(*http.Request) (pbssr.FetchOptions, error) {
					return pbssr.FetchOptions{Context: map[string]any{"label": "w" + string(rune('0'+id))}}, nil
				},
			})
			if err != nil {
				t.Errorf("concurrent Export %d: %v", id, err)
				errCount.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if errCount.Load() != 0 {
		t.Fatalf("%d concurrent exports failed", errCount.Load())
	}
	if _, err := os.Stat(filepath.Join(concDest, ".pbssr-prerender")); err != nil {
		t.Fatalf("missing marker after concurrent export: %v", err)
	}

	// Pre-existing sibling lock file blocks publication without disturbing prior export.
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Base(concDest))))
	lockPath := filepath.Join(parent, ".pbssr-prerender-"+hex.EncodeToString(sum[:8])+".lock")
	if err := os.WriteFile(lockPath, []byte("pid=999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(lockPath)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := prerender.Export(ctx, site, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/"},
		Destination: concDest,
	}); err == nil {
		t.Fatal("expected lock contention error")
	}
	if _, err := os.Stat(filepath.Join(concDest, "index.html")); err != nil {
		t.Fatalf("existing export missing after locked attempt: %v", err)
	}
}

func TestExportRejectsEmptyReservedMarkerDir(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"server/ssr", "client/.PBSSR-PRERENDER"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		"server/ssr/pbssr-manifest.json": `{"version":2,"kind":"ssr","entry":"server/ssr/entry.cjs","global":"__SSR__","template":"client/index.html","clientDir":"client"}`,
		"server/ssr/entry.cjs":           basicHTMLBundle(""),
		"client/index.html":              `SHELL<!--ssr-->`,
	} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	site, err := pbssr.NewSite(pbssr.SiteConfig{PublicDir: dir})
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}
	defer site.Close()

	err = prerender.Export(context.Background(), site, prerender.Options{
		BaseURL:     "https://example.com/",
		Routes:      []string{"/"},
		Destination: filepath.Join(t.TempDir(), "out"),
	})
	if err == nil || !strings.Contains(err.Error(), "ownership marker") {
		t.Fatalf("expected ownership marker error for empty reserved dir, got %v", err)
	}
}

func TestGenerateMemorySinkOrderAndSafety(t *testing.T) {
	bundle := `globalThis.__SSR__ = {
  fetch(req, ctx) {
    const u = new URL(req.url);
    const body = ctx.template.replace('<!--ssr-->', req.method + ' ' + u.origin + u.pathname);
    return new Response(body, {
      status: 200,
      headers: {
        'content-type': 'text/html; charset=utf-8',
        'cache-control': 'public, max-age=60',
        'vary': 'Accept-Encoding',
      },
    });
  }
};`
	site := newTestSite(t, pbssr.SiteConfig{
		MountPath: "/pbssr",
		PublicFS: fstest.MapFS{
			"server/ssr/pbssr-manifest.json": {Data: []byte(`{"version":2,"kind":"ssr","entry":"server/ssr/entry.cjs","global":"__SSR__","template":"client/index.html","clientDir":"client"}`)},
			"server/ssr/entry.cjs":           {Data: []byte(bundle)},
			"server/ssr/entry.cjs.map":       {Data: []byte(`{}`)},
			"client/index.html":              {Data: []byte(`<!doctype html><html><body>SHELL<!--ssr--></body></html>`)},
			"client/z.txt":                   {Data: []byte(`z`)},
			"client/assets/b.css":            {Data: []byte(`body{}`)},
			"client/assets/a.js":             {Data: []byte(`console.log("app")`)},
			"client/api/secret.json":         {Data: []byte(`{"secret":true}`)},
			"client/server/internal.js":      {Data: []byte(`// internal`)},
			"client/_/admin.html":            {Data: []byte(`admin`)},
			"client/.vite/manifest.json":     {Data: []byte(`{}`)},
		},
	}, "")

	// Verify Generate does not write to the working directory.
	prevCWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	emptyCWD := t.TempDir()
	if err := os.Chdir(emptyCWD); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(prevCWD) })

	var order []string
	got := make(map[string]string)
	err = prerender.Generate(context.Background(), site, prerender.GenerateOptions{
		BaseURL: "https://example.com/pbssr/",
		Routes:  []string{"/docs/guide/", "/", "/about/"},
	}, func(name string, body io.Reader) error {
		data, err := io.ReadAll(body)
		if err != nil {
			return err
		}
		order = append(order, name)
		got[name] = string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	wantOrder := []string{
		"docs/guide/index.html",
		"index.html",
		"about/index.html",
		"assets/a.js",
		"assets/b.css",
		"z.txt",
	}
	if !slices.Equal(order, wantOrder) {
		t.Fatalf("order = %v, want %v", order, wantOrder)
	}
	for rel, want := range map[string]string{
		"index.html":            "GET https://example.com/pbssr/",
		"about/index.html":      "GET https://example.com/pbssr/about/",
		"docs/guide/index.html": "GET https://example.com/pbssr/docs/guide/",
		"assets/a.js":           `console.log("app")`,
		"assets/b.css":          `body{}`,
		"z.txt":                 `z`,
	} {
		if !strings.Contains(got[rel], want) {
			t.Fatalf("%s = %q, want substring %q", rel, got[rel], want)
		}
	}
	if strings.Contains(got["index.html"], "<!--ssr-->") {
		t.Fatalf("root index.html looks like unrendered shell: %q", got["index.html"])
	}
	for _, excluded := range []string{".pbssr-prerender", "api/secret.json", "server/internal.js", "_/admin.html", ".vite/manifest.json"} {
		if _, ok := got[excluded]; ok {
			t.Fatalf("entry %s must not be emitted", excluded)
		}
	}

	entries, err := os.ReadDir(emptyCWD)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("Generate created filesystem entries in cwd: %v", entries)
	}
}

func TestGenerateSkipsSymlinksAndAllowsExportOnlyMarkerName(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"server/ssr", "client/assets"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		"server/ssr/pbssr-manifest.json": `{"version":2,"kind":"ssr","entry":"server/ssr/entry.cjs","global":"__SSR__","template":"client/index.html","clientDir":"client"}`,
		"server/ssr/entry.cjs":           basicHTMLBundle(""),
		"client/index.html":              `SHELL<!--ssr-->`,
		"client/assets/ok.js":            `ok`,
	} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "client", "leak.txt")); err != nil {
		t.Fatal(err)
	}
	site, err := pbssr.NewSite(pbssr.SiteConfig{PublicDir: dir})
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}
	defer site.Close()

	var names []string
	err = prerender.Generate(context.Background(), site, prerender.GenerateOptions{
		BaseURL: "https://example.com/",
		Routes:  []string{"/", "/.pbssr-prerender/"},
	}, func(name string, body io.Reader) error {
		names = append(names, name)
		_, err := io.Copy(io.Discard, body)
		return err
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	want := []string{"index.html", ".pbssr-prerender/index.html", "assets/ok.js"}
	if !slices.Equal(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
}

func TestGeneratePreflightZeroCallbacks(t *testing.T) {
	site := newTestSite(t, pbssr.SiteConfig{
		PublicFS: fstest.MapFS{
			"server/ssr/pbssr-manifest.json": {Data: []byte(`{"version":2,"kind":"ssr","entry":"server/ssr/entry.cjs","global":"__SSR__","template":"client/index.html","clientDir":"client"}`)},
			"server/ssr/entry.cjs":           {Data: []byte(basicHTMLBundle(""))},
			"client/index.html":              {Data: []byte(`SHELL<!--ssr-->`)},
			"client/about/index.html":        {Data: []byte(`STATIC`)},
			"client/assets/app.js":           {Data: []byte(`ok`)},
		},
	}, "")

	var calls int
	noEmit := func(string, io.Reader) error {
		calls++
		return nil
	}

	if err := prerender.Generate(context.Background(), site, prerender.GenerateOptions{BaseURL: "https://example.com/", Routes: []string{"/"}}, nil); err == nil {
		t.Fatal("expected error for nil emit")
	}

	for name, opts := range map[string]prerender.GenerateOptions{
		"bad baseURL":      {BaseURL: "https://example.com/wrong/", Routes: []string{"/"}},
		"duplicate route":  {BaseURL: "https://example.com/", Routes: []string{"/Docs/", "/docs/"}},
		"private route":    {BaseURL: "https://example.com/", Routes: []string{"/api/"}},
		"static collision": {BaseURL: "https://example.com/", Routes: []string{"/", "/about/"}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := prerender.Generate(context.Background(), site, opts, noEmit); err == nil {
				t.Fatalf("expected preflight error for %s", name)
			}
			if calls != 0 {
				t.Fatalf("emit called %d times on preflight failure %s", calls, name)
			}
		})
	}
}

func TestGenerateSinkErrorAndCancellationStopImmediately(t *testing.T) {
	bundle := basicHTMLBundle("")
	baseFS := fstest.MapFS{
		"server/ssr/pbssr-manifest.json": {Data: []byte(`{"version":2,"kind":"ssr","entry":"server/ssr/entry.cjs","global":"__SSR__","template":"client/index.html","clientDir":"client"}`)},
		"server/ssr/entry.cjs":           {Data: []byte(bundle)},
		"client/index.html":              {Data: []byte(`SHELL<!--ssr-->`)},
		"client/assets/a.bin":            {Data: bytes.Repeat([]byte("A"), 128<<10)},
		"client/assets/b.bin":            {Data: []byte("B")},
	}
	site := newTestSite(t, pbssr.SiteConfig{PublicFS: baseFS}, "")
	errSink := errors.New("disk full")

	// Sink failure on route stops before subsequent routes/assets and retains errors.Is + label.
	var seen []string
	err := prerender.Generate(context.Background(), site, prerender.GenerateOptions{
		BaseURL: "https://example.com/",
		Routes:  []string{"/", "/second/"},
	}, func(name string, body io.Reader) error {
		seen = append(seen, name)
		return errSink
	})
	if !errors.Is(err, errSink) || !strings.Contains(err.Error(), "/") || !strings.Contains(err.Error(), "index.html") {
		t.Fatalf("unexpected route sink error: %v", err)
	}
	if !slices.Equal(seen, []string{"index.html"}) {
		t.Fatalf("callbacks continued after route sink failure: %v", seen)
	}

	// Sink failure on asset stops before next asset and retains errors.Is + entry label.
	seen = nil
	err = prerender.Generate(context.Background(), site, prerender.GenerateOptions{
		BaseURL: "https://example.com/",
		Routes:  []string{"/"},
	}, func(name string, body io.Reader) error {
		seen = append(seen, name)
		if name == "assets/a.bin" {
			return errSink
		}
		_, err := io.Copy(io.Discard, body)
		return err
	})
	if !errors.Is(err, errSink) || !strings.Contains(err.Error(), "assets/a.bin") {
		t.Fatalf("unexpected asset sink error: %v", err)
	}
	if !slices.Equal(seen, []string{"index.html", "assets/a.bin"}) {
		t.Fatalf("callbacks continued after asset sink failure: %v", seen)
	}

	// Pre-canceled context makes zero callbacks.
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	seen = nil
	err = prerender.Generate(preCtx, site, prerender.GenerateOptions{
		BaseURL: "https://example.com/",
		Routes:  []string{"/"},
	}, func(name string, body io.Reader) error {
		seen = append(seen, name)
		return nil
	})
	if !errors.Is(err, context.Canceled) || len(seen) != 0 {
		t.Fatalf("expected immediate context.Canceled with no callbacks, got err=%v seen=%v", err, seen)
	}

	// Cancellation mid-read stops streaming and prevents subsequent callbacks.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelFS := &cancelOnReadFS{base: baseFS, cancel: cancel, target: "client/assets/a.bin"}
	cancelSite := newTestSite(t, pbssr.SiteConfig{PublicFS: cancelFS}, "")
	seen = nil
	err = prerender.Generate(ctx, cancelSite, prerender.GenerateOptions{
		BaseURL: "https://example.com/",
		Routes:  []string{"/"},
	}, func(name string, body io.Reader) error {
		seen = append(seen, name)
		_, err := io.Copy(io.Discard, body)
		return err
	})
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "assets/a.bin") {
		t.Fatalf("expected labeled context.Canceled mid-read, got %v", err)
	}
	if !slices.Equal(seen, []string{"index.html", "assets/a.bin"}) {
		t.Fatalf("callbacks continued after mid-read cancel: %v", seen)
	}

	// Cancellation inside emit returning nil still stops before the next entry.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	seen = nil
	err = prerender.Generate(ctx2, site, prerender.GenerateOptions{
		BaseURL: "https://example.com/",
		Routes:  []string{"/", "/second/"},
	}, func(name string, body io.Reader) error {
		seen = append(seen, name)
		cancel2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "index.html") {
		t.Fatalf("expected labeled context.Canceled after emit returned nil, got %v", err)
	}
	if !slices.Equal(seen, []string{"index.html"}) {
		t.Fatalf("callbacks continued after cancel in emit: %v", seen)
	}
}
