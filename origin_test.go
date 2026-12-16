package pbssr_test

import (
	"errors"
	"github.com/nedpals/playground/pbssr/runtime"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr"
)

const originBundle = `globalThis.__PB_SSR__ = {
	fetch(req) {
		return new Response(new URL(req.url).origin + "|" + location.origin, {
			headers: {"Content-Type": "text/html"}
		});
	}
};`

func TestSiteFetchUsesConfiguredOrigin(t *testing.T) {
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicFS: fstest.MapFS{"index.html": {Data: []byte("<html>shell</html>")}},
		Renderer: pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(originBundle)).WithDevReload(),
			},
		},
		Origin: "https://SITE.example:443/",
		Cache:  &pbssr.CacheConfig{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })
	req := httptest.NewRequest(http.MethodGet, "http://spoof.example/page", nil)
	req.Header.Set("Forwarded", "host=spoof.example;proto=https")
	req.Header.Set("X-Forwarded-Host", "spoof.example")
	req.Header.Set("X-Forwarded-Proto", "https")
	res, err := site.Fetch(req, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}})
	if err != nil {
		t.Fatal(err)
	}
	if got := readRespBody(t, res); got != "https://site.example|https://site.example" {
		t.Fatalf("SSR origins = %q", got)
	}
}

func testProxyPolicy(t *testing.T) *pbssr.TrustedProxyPolicy {
	t.Helper()
	policy, err := pbssr.NewTrustedProxyPolicy(
		[]netip.Addr{netip.MustParseAddr("192.0.2.10")},
		[]string{"https://a.example", "https://b.example:8443"},
	)
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func proxyRequest(peer, host string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "http://spoof.example/page?view=full", nil)
	req.RemoteAddr = peer
	req.Header.Set("X-Forwarded-Host", host)
	req.Header.Set("X-Forwarded-Proto", "HTTPS")
	req.Header.Set("X-Forwarded-For", "192.0.2.10")
	return req
}

func TestTrustedProxyOrigin(t *testing.T) {
	const peer = "192.0.2.10:12345"
	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(originBundle)).WithDevReload(),
		},
		TrustedProxy: testProxyPolicy(t),
	})
	t.Cleanup(func() { _ = r.Close() })
	direct := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(originBundle)).WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = direct.Close() })

	for _, tc := range []struct {
		name, peer, host, explicit, want string
		edit                             func(http.Header)
	}{
		{name: "trusted direct peer", peer: peer, host: "A.Example:0443", want: "https://a.example"},
		{name: "mapped peer", peer: "[::ffff:192.0.2.10]:12345", host: "a.example", want: "https://a.example"},
		{name: "forwarded for cannot assert peer", peer: "192.0.2.11:12345", host: "a.example", want: "http://127.0.0.1"},
		{name: "malformed peer", peer: "192.0.2.10", host: "a.example", want: "http://127.0.0.1"},
		{name: "explicit origin wins over bad metadata", peer: peer, host: "a.example,b.example", explicit: "https://configured.example", want: "https://configured.example"},
		{name: "allowlist excludes host", peer: peer, host: "spoof.example"},
		{name: "allowlist includes port", peer: peer, host: "b.example"},
		{name: "host list", peer: peer, host: "a.example,b.example"},
		{name: "host must be just authority", peer: peer, host: "a.example/"},
		{name: "host may not contain userinfo", peer: peer, host: "spoof.example@a.example"},
		{name: "host port must be valid", peer: peer, host: "a.example:65536"},
		{name: "duplicate host", peer: peer, host: "a.example", edit: func(h http.Header) { h.Add("X-Forwarded-Host", "a.example") }},
		{name: "case insensitive duplicate host", peer: peer, host: "a.example", edit: func(h http.Header) { h["x-forwarded-host"] = []string{"a.example"} }},
		{name: "missing scheme", peer: peer, host: "a.example", edit: func(h http.Header) { h.Del("X-Forwarded-Proto") }},
		{name: "scheme list", peer: peer, host: "a.example", edit: func(h http.Header) { h.Set("X-Forwarded-Proto", "https,http") }},
		{name: "unknown scheme", peer: peer, host: "a.example", edit: func(h http.Header) { h.Set("X-Forwarded-Proto", "file") }},
		{name: "conflicting Forwarded", peer: peer, host: "a.example", edit: func(h http.Header) { h.Set("Forwarded", "proto=http;host=spoof.example") }},
		{name: "conflicting port", peer: peer, host: "a.example", edit: func(h http.Header) { h.Set("X-Forwarded-Port", "8443") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := proxyRequest(tc.peer, tc.host)
			if tc.edit != nil {
				tc.edit(req.Header)
			}
			opts := pbssr.FetchOptions{Origin: tc.explicit}
			res, err := r.Fetch(req, opts)
			if tc.want == "" {
				if !errors.Is(err, pbssr.ErrInvalidProxyOrigin) {
					t.Fatalf("expected proxy origin error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := tc.want + "|" + tc.want
			if got := readRespBody(t, res); got != want {
				t.Fatalf("buffered origin = %q, want %q", got, want)
			}
			w := httptest.NewRecorder()
			if err := r.ServeFetch(w, req, opts); err != nil || w.Body.String() != want {
				t.Fatalf("streamed origin = %q, err = %v, want %q", w.Body.String(), err, want)
			}
		})
	}

	req := proxyRequest(peer, "a.example")
	req.Header.Set("Forwarded", "host=a.example;proto=https")
	res, err := direct.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := readRespBody(t, res); got != "http://127.0.0.1|http://127.0.0.1" {
		t.Fatalf("origin without proxy policy = %q", got)
	}
	for _, bad := range []string{"https://configured.example/page", "http://127.1"} {
		if _, err := r.Fetch(req, pbssr.FetchOptions{Origin: bad}); err == nil || errors.Is(err, pbssr.ErrInvalidProxyOrigin) {
			t.Fatalf("invalid explicit origin %q should fail with a configuration error, got %v", bad, err)
		}
	}
}

func TestCacheUsesResolvedProxyOrigin(t *testing.T) {
	const peer = "192.0.2.10:12345"
	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(originBundle)).WithDevReload(),
		},
		TrustedProxy: testProxyPolicy(t),
	})
	t.Cleanup(func() { _ = r.Close() })
	var seen []string
	cache := pbssr.NewResponseCache(r, pbssr.CacheConfig{
		KeyFunc: func(_ *http.Request, opts pbssr.FetchOptions) (string, bool) {
			seen = append(seen, opts.Origin)
			return "same-variant", true
		},
	})
	t.Cleanup(func() { _ = cache.Close() })
	opts := pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}}

	check := func(req *http.Request, origin string, want pbssr.CacheStatus) {
		t.Helper()
		res, status, err := cache.FetchWithStatus(req, opts)
		if err != nil {
			t.Fatal(err)
		}
		if body := readRespBody(t, res); status != want || body != origin+"|"+origin || seen[len(seen)-1] != origin {
			t.Fatalf("response = %s %q, key origin %q, want %s %q", status, body, seen[len(seen)-1], want, origin)
		}
	}
	check(proxyRequest(peer, "a.example"), "https://a.example", pbssr.CacheMiss)
	check(proxyRequest(peer, "A.Example:443"), "https://a.example", pbssr.CacheHit)
	check(proxyRequest(peer, "b.example:8443"), "https://b.example:8443", pbssr.CacheMiss)
	check(proxyRequest("192.0.2.11:12345", "a.example"), "http://127.0.0.1", pbssr.CacheMiss)
	check(proxyRequest("192.0.2.11:12345", "b.example:8443"), "http://127.0.0.1", pbssr.CacheHit)

	before := len(seen)
	bad := proxyRequest(peer, "a.example,b.example")
	if _, _, err := cache.FetchWithStatus(bad, opts); !errors.Is(err, pbssr.ErrInvalidProxyOrigin) {
		t.Fatalf("invalid proxy metadata got %v", err)
	}
	if _, ok := cache.Key(bad, opts); ok || len(seen) != before {
		t.Fatal("invalid proxy metadata reached key selection")
	}

	key, ok := cache.Key(proxyRequest(peer, "A.Example:443"), opts)
	if !ok {
		t.Fatal("unable to reproduce proxy cache key")
	}
	cache.Invalidate(key)
	check(proxyRequest(peer, "a.example"), "https://a.example", pbssr.CacheMiss)
	check(proxyRequest(peer, "b.example:8443"), "https://b.example:8443", pbssr.CacheHit)
}

func TestSiteRejectsInvalidProxyOriginBeforeFallback(t *testing.T) {
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicFS: fstest.MapFS{"index.html": {Data: []byte("<html>shell</html>")}},
		Renderer: pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(originBundle)).WithDevReload(),
			},
			TrustedProxy: testProxyPolicy(t),
		},
		FallbackToShell: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })
	w := httptest.NewRecorder()
	site.ServeHTTP(w, proxyRequest("192.0.2.10:12345", "a.example,b.example"))
	if w.Code != http.StatusBadRequest || w.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(w.Body.String(), "shell") {
		t.Fatalf("invalid proxy response = %d, %v, %q", w.Code, w.Header(), w.Body)
	}
}
