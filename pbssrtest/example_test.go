package pbssrtest_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/pbssrtest"
)

// TestExamplePublicNewsletterSSRAndCache demonstrates testing a public SSR
// route (WebDavao-style newsletter issue page) through standard httptest and
// http.Handler without Node, a browser, or a listening TCP socket:
// status, headers, HTML metadata, XSS-safe bootstrap JSON, and response cache
// hit + API loader-count verification.
func TestExamplePublicNewsletterSSRAndCache(t *testing.T) {
	t.Parallel()

	var loaderCalls atomic.Int32
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /api/issues/{slug}", func(w http.ResponseWriter, r *http.Request) {
		loaderCalls.Add(1)
		slug := r.PathValue("slug")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"slug":    slug,
			"title":   "Issue #1: Goja SSR in Davao",
			"summary": "Fast in-process SSR & static assets",
			"snippet": "</script><b>escaped</b>",
		})
	})

	allowFetch, err := fetch.AllowRoutes("GET /api/issues/{slug}")
	if err != nil {
		t.Fatalf("fetch.AllowRoutes: %v", err)
	}

	const newsletterTemplate = `<!doctype html>
<html>
<head>
	<meta charset="utf-8">
	<!--pbssr-head-->
	<title>Newsletter</title>
	<!--/pbssr-head-->
</head>
<body>
	<div id="root"></div>
</body>
</html>`

	const newsletterBundle = `
function escapeHtml(s) {
	return String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);
}
function serializeBootstrap(v) {
	return JSON.stringify(v).replace(/[<>&\u2028\u2029]/g, (c) => "\\u" + c.charCodeAt(0).toString(16).padStart(4, "0"));
}
globalThis.__PB_SSR__ = {
	async fetch(req, ctx) {
		const url = new URL(req.url);
		const match = /^\/newsletter\/([^/]+)$/.exec(url.pathname);
		if (!match) {
			return new Response("not found", { status: 404, headers: { "content-type": "text/plain" } });
		}
		const apiRes = await fetch("/api/issues/" + match[1]);
		if (!apiRes.ok) {
			return new Response("upstream error", { status: 502 });
		}
		const issue = await apiRes.json();
		const head = '<title>' + escapeHtml(issue.title) + '</title>' +
			'<meta name="description" content="' + escapeHtml(issue.summary) + '">' +
			'<meta property="og:title" content="' + escapeHtml(issue.title) + '">';
		const body = '<article><h1>' + escapeHtml(issue.title) + '</h1><p>' + escapeHtml(issue.summary) + '</p></article>';
		const script = '<script id="__PB_SSR_DATA__" type="application/json">' + serializeBootstrap(issue) + '</script>';
		const html = ctx.template
			.replace(/<!--pbssr-head-->[\s\S]*?<!--\/pbssr-head-->/, head)
			.replace('<div id="root"></div>', '<div id="root">' + body + '</div>\n' + script);
		return new Response(html, {
			status: 200,
			headers: {
				"content-type": "text/html; charset=utf-8",
				"cache-control": "public, max-age=60",
			},
		});
	},
};
`

	cfg, obs := pbssrtest.WithSiteObserver(pbssr.SiteConfig{
		PublicFS: pbssrtest.SiteFS(newsletterTemplate, newsletterBundle),
		Origin:   "https://webdavao.test",
		Handler:  apiMux,
		Cache:    &pbssr.CacheConfig{TTL: time.Minute},
		Renderer: pbssr.Config{
			Fetch: fetch.Config{
				AllowFetch: allowFetch,
			},
		},
		Options: func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{
				Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled},
			}, nil
		},
	})
	site := pbssrtest.NewSite(t, cfg)

	// Request 1: cache miss, runs real Goja SSR + in-process API loader once.
	rec1 := httptest.NewRecorder()
	site.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/newsletter/issue-1", nil))

	pbssrtest.RequireStatus(t, rec1.Code, http.StatusOK)
	pbssrtest.RequireHeaderContains(t, rec1.Header(), "Content-Type", "text/html")
	pbssrtest.RequireHeaderContains(t, rec1.Header(), "Cache-Control", "public")

	html1 := rec1.Body.String()
	pbssrtest.RequireTitle(t, html1, "Issue #1: Goja SSR in Davao")
	pbssrtest.RequireMeta(t, html1, "description", "Fast in-process SSR & static assets")
	pbssrtest.RequireMeta(t, html1, "og:title", "Issue #1: Goja SSR in Davao")
	if !strings.Contains(html1, "<h1>Issue #1: Goja SSR in Davao</h1>") {
		t.Fatalf("missing rendered heading in HTML: %s", html1)
	}

	type issueData struct {
		Slug    string `json:"slug"`
		Title   string `json:"title"`
		Snippet string `json:"snippet"`
	}
	boot := pbssrtest.Bootstrap[issueData](t, html1, "")
	if boot.Slug != "issue-1" || boot.Snippet != "</script><b>escaped</b>" {
		t.Fatalf("unexpected bootstrap payload: %+v", boot)
	}
	if got := loaderCalls.Load(); got != 1 {
		t.Fatalf("loader calls after miss = %d, want 1", got)
	}

	// Request 2: cache hit — same response served with zero extra loader calls.
	rec2 := httptest.NewRecorder()
	site.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/newsletter/issue-1", nil))

	pbssrtest.RequireStatus(t, rec2.Code, http.StatusOK)
	if rec2.Body.String() != html1 {
		t.Fatalf("cached body mismatch")
	}
	if got := loaderCalls.Load(); got != 1 {
		t.Fatalf("loader calls after cache hit = %d, want 1", got)
	}
	cacheStats := site.Cache().Stats()
	if cacheStats.Misses != 1 || cacheStats.Hits != 1 {
		t.Fatalf("cache stats = %+v, want Misses=1 Hits=1", cacheStats)
	}
	if !obs.Has(pbssr.EventCacheDecision, "miss", "not_found") || !obs.Has(pbssr.EventCacheDecision, "hit", "fresh") {
		t.Fatalf("expected cache miss and hit events: %+v", obs.Events())
	}
}

// TestExamplePrivateAuthenticatedAndInviteIsolation demonstrates verifying
// privacy headers, fresh-VM isolation, and shared-cache bypass for
// authenticated and sensitive invite pages (Place App-style).
func TestExamplePrivateAuthenticatedAndInviteIsolation(t *testing.T) {
	t.Parallel()

	var loaderCalls atomic.Int32
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		loaderCalls.Add(1)
		cookie, _ := r.Cookie("session")
		w.Header().Set("Content-Type", "application/json")
		user := "guest"
		if cookie != nil {
			user = cookie.Value
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"user": user})
	})

	allowFetch, err := fetch.AllowRoutes("GET /api/me")
	if err != nil {
		t.Fatalf("fetch.AllowRoutes: %v", err)
	}

	const appBundle = `
let leakedGlobal = null;
globalThis.__PB_SSR__ = {
	async fetch(req) {
		const url = new URL(req.url);
		if (url.pathname.startsWith("/invite/")) {
			// Head-only response for sensitive invite URL: no bootstrap payload.
			return new Response(
				'<!doctype html><html><head><title>Workspace Invite</title><meta name="robots" content="noindex"></head><body><div id="root"></div></body></html>',
				{ headers: { "content-type": "text/html; charset=utf-8" } }
			);
		}
		const me = await (await fetch("/api/me")).json();
		const prior = leakedGlobal;
		leakedGlobal = me.user;
		const payload = JSON.stringify({ user: me.user, prior });
		return new Response(
			'<!doctype html><html><head><title>Dashboard</title></head><body><div id="root">Hello ' + me.user + '</div><script id="__PB_SSR_DATA__" type="application/json">' + payload + '</script></body></html>',
			{
				headers: {
					"content-type": "text/html; charset=utf-8",
					// Even if JS tries to emit public caching, pbssr enforces private, no-store.
					"cache-control": "public, max-age=300",
				},
			}
		);
	},
};
`

	cfg, obs := pbssrtest.WithSiteObserver(pbssr.SiteConfig{
		PublicFS: pbssrtest.SiteFS(minimalIndexHTML, appBundle),
		Origin:   "https://place.test",
		Handler:  apiMux,
		Cache:    &pbssr.CacheConfig{TTL: time.Minute},
		Renderer: pbssr.Config{
			Fetch: fetch.Config{
				AllowFetch: allowFetch,
			},
		},
		Options: func(r *http.Request) (pbssr.FetchOptions, error) {
			if strings.HasPrefix(r.URL.Path, "/invite/") {
				return pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Private}}, nil
			}
			opts := pbssr.FetchOptions{
				// Even if a route mistakenly asked for Public, Cookie forces Private + fresh VM.
				Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled},
			}
			if cookie := r.Header.Get("Cookie"); cookie != "" {
				opts.SubrequestHeaders = http.Header{"Cookie": {cookie}}
			}
			return opts, nil
		},
	})
	site := pbssrtest.NewSite(t, cfg)

	// Two authenticated users hit /dashboard sequentially.
	for _, user := range []string{"alice", "bob"} {
		req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
		req.Header.Set("Cookie", "session="+user)
		rec := httptest.NewRecorder()
		site.ServeHTTP(rec, req)

		pbssrtest.RequireStatus(t, rec.Code, http.StatusOK)
		pbssrtest.RequirePrivateHeaders(t, rec.Header())

		type dashData struct {
			User  string  `json:"user"`
			Prior *string `json:"prior"`
		}
		boot := pbssrtest.Bootstrap[dashData](t, rec.Body.String(), "")
		if boot.User != user || boot.Prior != nil {
			t.Fatalf("user=%s bootstrap=%+v (expected zero state leak)", user, boot)
		}
	}

	// Sensitive invite page emits head-only HTML with private headers and no bootstrap.
	inviteRec := httptest.NewRecorder()
	site.ServeHTTP(inviteRec, httptest.NewRequest(http.MethodGet, "/invite/secret-abc", nil))
	pbssrtest.RequireStatus(t, inviteRec.Code, http.StatusOK)
	pbssrtest.RequirePrivateHeaders(t, inviteRec.Header())
	pbssrtest.RequireTitle(t, inviteRec.Body.String(), "Workspace Invite")
	pbssrtest.RequireMeta(t, inviteRec.Body.String(), "robots", "noindex")
	pbssrtest.RequireNoBootstrap(t, inviteRec.Body.String(), "")

	// Every private request bypassed shared cache and ran in a fresh VM.
	if loaderCalls.Load() != 2 {
		t.Fatalf("loader calls = %d, want 2 (no shared cache between users)", loaderCalls.Load())
	}
	if cs := site.Cache().Stats(); cs.Hits != 0 || cs.Entries != 0 || cs.Bypasses < 3 {
		t.Fatalf("unexpected cache stats for private routes: %+v", cs)
	}
	if fresh := obs.Count(pbssr.EventIsolationDecision, "fresh_vm", ""); fresh < 3 {
		t.Fatalf("fresh_vm isolation decisions = %d, want >= 3 (events=%+v)", fresh, obs.Events())
	}
}

// TestExamplePrebuiltDiskDirectory verifies pbssrtest.NewSite against a
// prebuilt directory on disk (PublicDir) without Node, browser, or TCP socket,
// checking static asset containment alongside SSR rendering.
func TestExamplePrebuiltDiskDirectory(t *testing.T) {
	t.Parallel()

	distDir := t.TempDir()
	files := map[string]string{
		"client/index.html":          minimalIndexHTML,
		"client/assets/app.css":      "body { color: #111; }",
		"server/ssr/entry-server.cjs":    minimalSSRBundle,
		"server/ssr/pbssr-manifest.json": `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/ssr/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html"}`,
	}
	for rel, content := range files {
		full := filepath.Join(distDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	site := pbssrtest.NewSite(t, pbssr.SiteConfig{
		PublicDir: distDir,
		Origin:    "https://disk.test",
	})

	// SSR page renders via real Goja.
	pageRec := httptest.NewRecorder()
	site.ServeHTTP(pageRec, httptest.NewRequest(http.MethodGet, "/about", nil))
	pbssrtest.RequireStatus(t, pageRec.Code, http.StatusOK)
	pbssrtest.RequireTitle(t, pageRec.Body.String(), "OK")

	// Public client asset is served with immutable cache headers.
	cssRec := httptest.NewRecorder()
	site.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/assets/app.css", nil))
	pbssrtest.RequireStatus(t, cssRec.Code, http.StatusOK)
	pbssrtest.RequireHeaderContains(t, cssRec.Header(), "Cache-Control", "immutable")

	// Private server bundle cannot be fetched over HTTP.
	secretRec := httptest.NewRecorder()
	site.ServeHTTP(secretRec, httptest.NewRequest(http.MethodGet, "/server/ssr/entry-server.cjs", nil))
	pbssrtest.RequireStatus(t, secretRec.Code, http.StatusNotFound)
}
