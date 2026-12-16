package pbssr_test

import (
	"fmt"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func readRespBody(t *testing.T, res *http.Response) string {
	t.Helper()
	if res == nil || res.Body == nil {
		return ""
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return string(b)
}

func TestSecurityFreshVMIsolationAndPoolCleanup(t *testing.T) {
	bundle := []byte(`
let moduleCounter = 0;
let moduleSecret = "";
globalThis.__PB_SSR__ = {
  fetch(req) {
    const u = new URL(req.url);
    if (u.pathname === "/mutate") {
      moduleCounter += 1;
      moduleSecret = u.searchParams.get("secret") || "";
      globalThis.__leakedGlobal = moduleSecret;
      localStorage.setItem("k", moduleSecret);
      sessionStorage.setItem("s", moduleSecret);
      setTimeout(() => { globalThis.__timerLeaked = "fired"; }, 0);
      return new Response("mutated:" + moduleCounter + ":" + moduleSecret, { status: 200 });
    }
    return new Response(JSON.stringify({
      counter: moduleCounter,
      secret: moduleSecret,
      leakedGlobal: globalThis.__leakedGlobal ?? null,
      timerLeaked: globalThis.__timerLeaked ?? null,
      local: localStorage.getItem("k"),
      session: sessionStorage.getItem("s"),
    }), { status: 200, headers: { "content-type": "application/json" } });
  },
};
`)

	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle:   runtime.BundleBytes("", bundle).WithDevReload(),
			PoolSize: 1,
		},
	})
	defer r.Close()

	// Fresh/private renders must not leak module-level state into subsequent fresh or pooled VMs.
	res, err := r.Fetch(httptest.NewRequest(http.MethodGet, "https://example.com/mutate?secret=user-a", nil), pbssr.FetchOptions{
		Policy: pbssr.RenderPolicy{Visibility: pbssr.Private},
	})
	if err != nil {
		t.Fatalf("fresh mutate failed: %v", err)
	}
	if body := readRespBody(t, res); body != "mutated:1:user-a" {
		t.Fatalf("fresh mutate body = %q, want mutated:1:user-a", body)
	}

	res, err = r.Fetch(httptest.NewRequest(http.MethodGet, "https://example.com/inspect", nil), pbssr.FetchOptions{
		Policy: pbssr.RenderPolicy{Visibility: pbssr.Private},
	})
	if err != nil {
		t.Fatalf("fresh inspect failed: %v", err)
	}
	wantClean := `{"counter":0,"secret":"","leakedGlobal":null,"timerLeaked":null,"local":null,"session":null}`
	if body := readRespBody(t, res); body != wantClean {
		t.Fatalf("fresh inspect leaked state: %s", body)
	}

	// Pooled VM (PoolSize=1) must clear globalThis additions, timers, and Web Storage between requests.
	res, err = r.Fetch(httptest.NewRequest(http.MethodGet, "https://example.com/mutate?secret=pooled-1", nil), pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}})
	if err != nil {
		t.Fatalf("pooled mutate failed: %v", err)
	}
	_ = readRespBody(t, res)

	res, err = r.Fetch(httptest.NewRequest(http.MethodGet, "https://example.com/inspect", nil), pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}})
	if err != nil {
		t.Fatalf("pooled inspect failed: %v", err)
	}
	// Module-level state persists on pooled VMs by design, but globalThis additions, timers, and storage must be cleared.
	wantPooledClean := `{"counter":1,"secret":"pooled-1","leakedGlobal":null,"timerLeaked":null,"local":null,"session":null}`
	if body := readRespBody(t, res); body != wantPooledClean {
		t.Fatalf("pooled inspect leaked per-request state: %s", body)
	}
}

func TestSecurityResponseCachePrivacyAndAuthBypass(t *testing.T) {
	var renders atomic.Int32
	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {
  fetch(req) {
    const u = new URL(req.url);
    const mode = u.searchParams.get("mode") || "public";
    const headers = { "content-type": "text/html" };
    if (mode === "set-cookie") headers["set-cookie"] = "sid=abc; HttpOnly";
    if (mode === "private") headers["cache-control"] = "private, max-age=60";
    if (mode === "no-store") headers["cache-control"] = "no-store";
    if (mode === "no-cache") headers["cache-control"] = "no-cache";
    if (mode === "vary-star") headers["vary"] = "*";
    if (mode === "vary-lang") headers["vary"] = "Accept-Language";
    return new Response("render:" + mode + ":" + (req.headers.get("x-user") || "anon"), { status: 200, headers });
  },
};`)).WithDevReload(),
		},
	})
	defer r.Close()

	cache := pbssr.NewResponseCache(r, pbssr.CacheConfig{TTL: time.Minute})
	defer cache.Close()

	for _, mode := range []string{"set-cookie", "private", "no-store", "no-cache", "vary-star", "vary-lang"} {
		t.Run("uncacheable_"+mode, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "https://example.com/?mode="+mode, nil)
			res, status, err := cache.FetchWithStatus(req, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}})
			if err != nil {
				t.Fatalf("first fetch failed: %v", err)
			}
			_ = readRespBody(t, res)
			if status != pbssr.CacheMiss {
				t.Fatalf("first status = %s, want MISS", status)
			}

			res, status, err = cache.FetchWithStatus(req, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}})
			if err != nil {
				t.Fatalf("second fetch failed: %v", err)
			}
			_ = readRespBody(t, res)
			if status != pbssr.CacheMiss {
				t.Fatalf("second status = %s, want MISS (must not cache %s)", status, mode)
			}
		})
	}

	// Populate shared cache with an anonymous public response.
	anonReq := httptest.NewRequest(http.MethodGet, "https://example.com/?mode=public", nil)
	res, status, err := cache.FetchWithStatus(anonReq, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}})
	if err != nil || status != pbssr.CacheMiss {
		t.Fatalf("anon seed: status=%s err=%v", status, err)
	}
	_ = readRespBody(t, res)
	renders.Store(1)

	// Authenticated requests must never read from or write to the shared cache.
	for _, hdr := range []struct{ name, val string }{
		{"Cookie", "session=secret"},
		{"Authorization", "Bearer top-secret"},
	} {
		authReq := httptest.NewRequest(http.MethodGet, "https://example.com/?mode=public", nil)
		authReq.Header.Set(hdr.name, hdr.val)
		res, status, err := cache.FetchWithStatus(authReq, pbssr.FetchOptions{
			Policy:         pbssr.RenderPolicy{Visibility: pbssr.Public},
			RequestHeaders: http.Header{"X-User": []string{"authed"}},
		})
		if err != nil {
			t.Fatalf("auth fetch (%s) failed: %v", hdr.name, err)
		}
		body := readRespBody(t, res)
		if status != pbssr.CacheBypass {
			t.Fatalf("auth fetch (%s) status = %s, want BYPASS", hdr.name, status)
		}
		if body != "render:public:authed" {
			t.Fatalf("auth fetch (%s) got %q, want render:public:authed", hdr.name, body)
		}
	}

	// Anonymous request still hits the cached anonymous entry.
	res, status, err = cache.FetchWithStatus(anonReq, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}})
	if err != nil || status != pbssr.CacheHit {
		t.Fatalf("anon hit: status=%s err=%v", status, err)
	}
	if body := readRespBody(t, res); body != "render:public:anon" {
		t.Fatalf("anon hit body = %q, want render:public:anon", body)
	}
}

func TestSecurityConcurrentCacheInvalidation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var seq atomic.Int32

	mux := http.NewServeMux()
	mux.HandleFunc("/api/data", func(w http.ResponseWriter, r *http.Request) {
		n := seq.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		_, _ = fmt.Fprintf(w, "v%d", n)
	})

	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {
  async fetch() {
    const res = await fetch("/api/data");
    return new Response(await res.text(), { status: 200, headers: { "content-type": "text/html" } });
  },
};`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			Handler:    mux,
			AllowFetch: allowFixtureRoutes("GET /api/data"),
		},
	})
	defer r.Close()

	cache := pbssr.NewResponseCache(r, pbssr.CacheConfig{TTL: time.Minute})
	defer cache.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	key, ok := pbssr.DefaultCacheKey(req, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}})
	if !ok {
		t.Fatal("expected request to be cacheable")
	}

	type fetchResult struct {
		body   string
		status pbssr.CacheStatus
		err    error
	}
	done := make(chan fetchResult, 1)
	go func() {
		res, status, err := cache.FetchWithStatus(req, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}})
		done <- fetchResult{body: readRespBody(t, res), status: status, err: err}
	}()

	<-started
	cache.Invalidate(key)
	close(release)

	first := <-done
	if first.err != nil || first.status != pbssr.CacheMiss || first.body != "v1" {
		t.Fatalf("in-flight render: %+v", first)
	}
	if entries := cache.Stats().Entries; entries != 0 {
		t.Fatalf("expected 0 cached entries after in-flight invalidation, got %d", entries)
	}

	res, status, err := cache.FetchWithStatus(req, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}})
	if err != nil || status != pbssr.CacheMiss {
		t.Fatalf("post-invalidation fetch: status=%s err=%v", status, err)
	}
	if body := readRespBody(t, res); body != "v2" {
		t.Fatalf("post-invalidation body = %q, want v2", body)
	}
}

func TestSecurityPrivateServerArtifactsReturn404(t *testing.T) {
	dir := t.TempDir()
	manifestJSON := `{"version":2,"kind":"ssr","entry":"server/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html","clientDir":"client"}`
	for _, sub := range []string{"server", "server/ssr", ".vite", "client"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"client/index.html":           "<!doctype html><html><body><!--ssr--></body></html>",
		"server/entry-server.cjs":     `globalThis.__PB_SSR__ = { fetch: () => new Response("ok", { headers: { "content-type": "text/html" } }) };`,
		"server/entry-server.cjs.map": `{"version":3}`,
		pbssr.SSRManifestPath:         manifestJSON,
		".vite/manifest.json":         `{"index.html":{"file":"assets/app.js"}}`,
	}
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	site, err := pbssr.NewSite(pbssr.SiteConfig{PublicDir: dir})
	if err != nil {
		t.Fatalf("NewSite failed: %v", err)
	}
	defer site.Close()
	for _, p := range []string{"/server/entry-server.cjs", "/server/entry-server.cjs.map", "/server/ssr/entry-server.cjs", "/server/ssr/entry-server.cjs.map", "/server/ssr/pbssr-manifest.json", "/server/ssr/.pbssr-generations/gen-1/entry-server.cjs", "/server/email/entry-email.cjs", "/server/email/pbssr-manifest.json", "/server/library/entry-library.cjs", "/server/library/pbssr-manifest.json", "/.vite/manifest.json"} {
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", p, w.Code)
		}
	}
}

func TestSecuritySubrequestRecursionBlocked(t *testing.T) {
	t.Run("handler", func(t *testing.T) {
		mux := http.NewServeMux()
		r := pbssr.New(pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {
  async fetch(req) {
    if (new URL(req.url).pathname === "/loop") {
      return fetch("/loop");
    }
    return new Response("ok", { headers: { "content-type": "text/html" } });
  },
};`)).WithDevReload(),
			},
			Fetch: fetch.Config{
				Handler:    mux,
				AllowFetch: allowFixtureRoutes("GET /loop"),
			},
		})
		defer r.Close()
		mux.Handle("/", pbssr.Handler(r, pbssr.HandlerOptions{}))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/loop", nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("Handler recursive subrequest status = %d, want 404", w.Code)
		}
	})

	t.Run("site", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "server", "ssr"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "client"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "client", "index.html"), []byte("<!doctype html><html><body><!--ssr--></body></html>"), 0o600); err != nil {
			t.Fatal(err)
		}
		manifest := `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html"}`
		if err := os.WriteFile(filepath.Join(dir, "server", "ssr", "pbssr-manifest.json"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		bundle := `globalThis.__PB_SSR__ = {
  async fetch(req) {
    const u = new URL(req.url);
    if (u.pathname === "/loop") {
      const sub = await fetch("/ssr-target");
      return new Response("sub:" + sub.status, { status: sub.status, headers: { "content-type": "text/html" } });
    }
    return new Response("ok", { headers: { "content-type": "text/html" } });
  },
};`
		if err := os.WriteFile(filepath.Join(dir, "server", "entry-server.cjs"), []byte(bundle), 0o600); err != nil {
			t.Fatal(err)
		}

		mux := http.NewServeMux()
		site, err := pbssr.NewSite(pbssr.SiteConfig{
			PublicDir: dir,
			Renderer: pbssr.Config{
				Fetch: fetch.Config{
					Handler:    mux,
					AllowFetch: allowFixtureRoutes("GET /ssr-target"),
				},
			},
		})
		if err != nil {
			t.Fatalf("NewSite failed: %v", err)
		}
		defer site.Close()
		mux.Handle("/", site)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/loop", nil)
		req.Header.Set("Accept", "text/html")
		site.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Fatalf("Site recursive subrequest status = %d, want 404", w.Code)
		}
	})
}

func TestSecuritySubrequestUsesConfiguredOrigin(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/items", func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "app.example" || r.URL.Scheme != "https" || !pbssr.IsSubrequest(r) {
			t.Errorf("unexpected subrequest origin or marker: host=%q, url=%s", r.Host, r.URL)
		}
		// A client marker or renderer route permission does not authenticate a user.
		if r.Header.Get("Authorization") != "Bearer fixture" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {
			async fetch(req) {
				const local = await fetch('/api/items');
				const forwarded = await fetch('https://forwarded.example/api/items').then(() => false, e => e instanceof TypeError);
				return new Response(new URL(req.url).origin + '|' + local.status + '|' + forwarded);
			}
		};`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			Handler: mux,
			AllowFetch: func(r *http.Request) bool {
				return r.URL.Host == "app.example" && r.Method == http.MethodGet && r.URL.Path == "/api/items"
			},
		},
	})
	defer r.Close()

	for _, test := range []struct {
		headers http.Header
		want    string
	}{
		{nil, "https://app.example|401|true"},
		{http.Header{"Authorization": {"Bearer fixture"}}, "https://app.example|204|true"},
	} {
		req := httptest.NewRequest(http.MethodGet, "https://incoming.example/page", nil)
		req.Header.Set("Forwarded", "proto=https;host=forwarded.example")
		req.Header.Set("X-Forwarded-Host", "forwarded.example")
		req.Header.Set("X-Forwarded-Proto", "http")
		req.Header.Set("X-PBSSR-Subrequest", "true")
		req.Header.Set("Authorization", "Bearer unselected")
		if pbssr.IsSubrequest(req) {
			t.Fatal("incoming header set the in-process context marker")
		}
		res, err := r.Fetch(req, pbssr.FetchOptions{Origin: "https://APP.example:443", SubrequestHeaders: test.headers})
		if err != nil {
			t.Fatal(err)
		}
		if got := readRespBody(t, res); got != test.want {
			t.Fatalf("rendered %q, want %q", got, test.want)
		}
	}
}

func TestSecurityCredentialForwardingPolicy(t *testing.T) {
	var seenSameOriginSubreq int
	var seenSubreqHeader string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/whoami", func(w http.ResponseWriter, r *http.Request) {
		seenSameOriginSubreq++
		seenSubreqHeader = r.Header.Get("X-Internal-Subreq")
		_, _ = w.Write([]byte("ok"))
	})

	var outboundAuthSeen, outboundCookieSeen, outboundSubreqSeen string
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == "https://remote.example/start" {
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{"https://other.example/final"}},
				Body:       http.NoBody,
				Request:    req,
			}, nil
		}
		outboundAuthSeen = req.Header.Get("Authorization")
		outboundCookieSeen = req.Header.Get("Cookie")
		outboundSubreqSeen = req.Header.Get("X-Internal-Subreq")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(strings.NewReader("remote-ok")),
			Request:    req,
		}, nil
	})

	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {
  async fetch(req) {
    const incomingCookie = req.headers.get("cookie") || "";
    const incomingAuth = req.headers.get("authorization") || "";
    const incomingPublic = req.headers.get("x-public") || "";

    let jsCredBlocked = false;
    try {
      await fetch("/api/whoami", {
        headers: {
          "Cookie": "js-cookie=1",
          "Authorization": "Bearer js-token",
        },
      });
    } catch (e) {
      jsCredBlocked = String(e).includes("SSR credentials must come from the host request");
    }

    await fetch("/api/whoami");
    await fetch("https://remote.example/start");
    return new Response(JSON.stringify({ incomingCookie, incomingAuth, incomingPublic, jsCredBlocked }), {
      status: 200,
      headers: { "content-type": "application/json" },
    });
  },
};`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			Handler:            mux,
			AllowFetch:         allowFixtureRoutes("GET /api/whoami"),
			AllowOutboundFetch: func(*http.Request) bool { return true },
			Transport:          transport,
		},
	})
	defer r.Close()

	req := httptest.NewRequest(http.MethodGet, "https://app.example/", nil)
	req.Header.Set("Cookie", "host-sid=secret")
	req.Header.Set("Authorization", "Bearer host-secret")

	res, err := r.Fetch(req, pbssr.FetchOptions{
		Origin:            "https://app.example",
		RequestHeaders:    http.Header{"X-Public": []string{"visible"}},
		SubrequestHeaders: http.Header{"X-Internal-Subreq": []string{"internal-only"}},
	})
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	body := readRespBody(t, res)
	want := `{"incomingCookie":"","incomingAuth":"","incomingPublic":"visible","jsCredBlocked":true}`
	if body != want {
		t.Fatalf("credential policy result = %s, want %s", body, want)
	}
	if seenSameOriginSubreq != 1 {
		t.Fatalf("expected 1 same-origin subrequest (after JS-cred attempt blocked), got %d", seenSameOriginSubreq)
	}
	if seenSubreqHeader != "internal-only" {
		t.Fatalf("same-origin SubrequestHeaders = %q, want internal-only", seenSubreqHeader)
	}
	if outboundAuthSeen != "" || outboundCookieSeen != "" || outboundSubreqSeen != "" {
		t.Fatalf("cross-origin outbound/redirect leaked credentials or SubrequestHeaders: auth=%q cookie=%q subreq=%q",
			outboundAuthSeen, outboundCookieSeen, outboundSubreqSeen)
	}
}

func TestSecurityOutboundFetchAndSSRFProtection(t *testing.T) {
	bundle := []byte(`globalThis.__PB_SSR__ = {
  async fetch(req) {
    const target = new URL(req.url).searchParams.get("target");
    try {
      const res = await fetch(target);
      return new Response("status:" + res.status, { status: 200 });
    } catch (e) {
      return new Response("blocked:" + e.message, { status: 502 });
    }
  },
};`)

	// 1. DisableOutboundFetch=true blocks outbound even when AllowOutboundFetch returns true.
	rDisabled := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", bundle).WithDevReload(),
		},
		Fetch: fetch.Config{
			DisableOutboundFetch: true,
			AllowOutboundFetch:   func(*http.Request) bool { return true },
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Fatal("transport should not be called when DisableOutboundFetch is true")
				return nil, nil
			}),
		},
	})
	defer rDisabled.Close()

	res, err := rDisabled.Fetch(httptest.NewRequest(http.MethodGet, "https://app.example/?target=https://public.example/", nil), pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("DisableOutboundFetch fetch failed: %v", err)
	}
	if res.StatusCode != http.StatusBadGateway {
		t.Fatalf("DisableOutboundFetch status = %d, want 502; body=%s", res.StatusCode, readRespBody(t, res))
	}
	_ = readRespBody(t, res)

	// 2. AllowOutboundFetch returning false blocks outbound.
	rDenied := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", bundle).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowOutboundFetch: func(*http.Request) bool { return false },
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Fatal("transport should not be called when AllowOutboundFetch returns false")
				return nil, nil
			}),
		},
	})
	defer rDenied.Close()

	res, err = rDenied.Fetch(httptest.NewRequest(http.MethodGet, "https://app.example/?target=https://public.example/", nil), pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("AllowOutboundFetch=false fetch failed: %v", err)
	}
	if res.StatusCode != http.StatusBadGateway {
		t.Fatalf("AllowOutboundFetch=false status = %d, want 502; body=%s", res.StatusCode, readRespBody(t, res))
	}
	_ = readRespBody(t, res)

	// 3. Default transport rejects loopback, RFC1918 private, and link-local IPs (SSRF protection).
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("loopback server should never be reached through default SSRF-safe transport")
	}))
	defer localSrv.Close()

	rSSRF := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", bundle).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowOutboundFetch: func(*http.Request) bool { return true },
		},
	})
	defer rSSRF.Close()

	for _, target := range []string{
		localSrv.URL + "/secret",
		"http://10.0.0.1/internal",
		"http://169.254.169.254/latest/meta-data/",
	} {
		res, err := rSSRF.Fetch(httptest.NewRequest(http.MethodGet, "https://app.example/?target="+target, nil), pbssr.FetchOptions{})
		if err != nil {
			t.Fatalf("SSRF target %s fetch error: %v", target, err)
		}
		body := readRespBody(t, res)
		if res.StatusCode != http.StatusBadGateway || !strings.HasPrefix(body, "blocked:") {
			t.Fatalf("SSRF target %s was not blocked: status=%d body=%q", target, res.StatusCode, body)
		}
	}
}

func TestSecurityProgressiveEnhancementAndPWAShellSafety(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "server", "ssr"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "client"), 0o755); err != nil {
		t.Fatal(err)
	}
	shellHTML := `<!doctype html><html><body><div id="app"><!--ssr--></div></body></html>`
	if err := os.WriteFile(filepath.Join(dir, "client", "index.html"), []byte(shellHTML), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html"}`
	if err := os.WriteFile(filepath.Join(dir, "server", "ssr", "pbssr-manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle := `globalThis.__PB_SSR__ = {
  fetch(req, ctx) {
    const u = new URL(req.url);
    if (u.pathname === "/boom") {
      return new Response("internal failure", { status: 500, headers: { "content-type": "text/html" } });
    }
    const html = ctx.template.replace("<!--ssr-->", "<h1>Hello " + u.pathname + "</h1>");
    return new Response(html, {
      status: 200,
      headers: { "content-type": "text/html; charset=utf-8" },
    });
  },
};`
	if err := os.WriteFile(filepath.Join(dir, "server", "entry-server.cjs"), []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}

	site, err := pbssr.NewSite(pbssr.SiteConfig{PublicDir: dir, FallbackToShell: true, FallbackOn5xx: true})
	if err != nil {
		t.Fatalf("NewSite failed: %v", err)
	}
	defer site.Close()

	// 1. Meaningful SSR HTML renders without client JS execution.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/posts", nil)
	req.Header.Set("Accept", "text/html")
	site.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<h1>Hello /posts</h1>") {
		t.Fatalf("SSR page: status=%d body=%q", w.Code, w.Body.String())
	}

	// 2. Bare /index.html SPA shell is independently served with Cache-Control: no-cache.
	wShell := httptest.NewRecorder()
	site.ServeHTTP(wShell, httptest.NewRequest(http.MethodGet, "/index.html", nil))
	if wShell.Code != http.StatusOK {
		t.Fatalf("/index.html status = %d, want 200", wShell.Code)
	}
	if wShell.Body.String() != shellHTML {
		t.Fatalf("/index.html body = %q, want bare shell %q", wShell.Body.String(), shellHTML)
	}
	if cc := wShell.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("/index.html Cache-Control = %q, want no-cache", cc)
	}

	// 3. SSR 5xx fallback sets Cache-Control: no-store so SW/caches do not persist fallback responses.
	wFallback := httptest.NewRecorder()
	reqBoom := httptest.NewRequest(http.MethodGet, "/boom", nil)
	reqBoom.Header.Set("Accept", "text/html")
	site.ServeHTTP(wFallback, reqBoom)
	if wFallback.Code != http.StatusOK {
		t.Fatalf("/boom fallback status = %d, want 200", wFallback.Code)
	}
	if cc := wFallback.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("/boom fallback Cache-Control = %q, want private, no-store", cc)
	}
}

// allowFixtureRoutes grants only the methods and paths exercised by a test bundle.
func allowFixtureRoutes(routes ...string) func(*http.Request) bool {
	return func(r *http.Request) bool {
		for _, route := range routes {
			if route == r.Method+" "+r.URL.Path {
				return true
			}
		}
		return false
	}
}
