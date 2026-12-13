package pbssr

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestEvaluateRequestPrivacy(t *testing.T) {
	type edit func(*http.Request, *FetchOptions)
	private := RequestPrivacyDecision{Visibility: Private, FreshVM: true}
	fresh := RequestPrivacyDecision{Visibility: Public, FreshVM: true, SharedCacheEligible: true}
	pooled := RequestPrivacyDecision{Visibility: Public, SharedCacheEligible: true}
	type testCase struct {
		name   string
		edit   edit
		want   RequestPrivacyDecision
		reason PrivacyReason
	}
	tests := []testCase{
		{"auto", func(_ *http.Request, o *FetchOptions) { o.Visibility = Auto }, private, ReasonAuto},
		{"explicit private", func(_ *http.Request, o *FetchOptions) { o.Visibility = Private }, private, ReasonExplicitPrivate},
		{"invalid visibility", func(_ *http.Request, o *FetchOptions) { o.Visibility = 99 }, private, ReasonInvalidVisibility},
		{"public audited pooling", nil, pooled, ""},
		{"public fresh on a miss", func(_ *http.Request, o *FetchOptions) { o.AllowPooledVM = false }, fresh, ""},
		{"custom auth or private URL", func(_ *http.Request, o *FetchOptions) { o.Sensitive = true }, private, ReasonHostSensitive},
		{"request cookie", func(r *http.Request, _ *FetchOptions) { r.Header.Set("Cookie", "session=fake") }, private, ReasonRequestCredentials},
		{"authorization with non-canonical key", func(r *http.Request, _ *FetchOptions) {
			r.Header = http.Header{"authorization": {"synthetic"}}
		}, private, ReasonRequestCredentials},
		{"client certificate", func(r *http.Request, _ *FetchOptions) {
			r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{}}}
		}, private, ReasonRequestCredentials},
		{"credentials exposed to JS", func(_ *http.Request, o *FetchOptions) {
			o.RequestHeaders = http.Header{"cookie2": {"synthetic"}}
		}, private, ReasonJSRequestCredentials},
		{"selected credentials for subrequest", func(_ *http.Request, o *FetchOptions) {
			o.SubrequestHeaders = http.Header{"Authorization": {"synthetic"}}
		}, private, ReasonSubrequestCredentials},
		{"unclassified context", func(_ *http.Request, o *FetchOptions) {
			o.Context = map[string]string{"message": "synthetic"}
		}, private, ReasonUnclassifiedContext},
		{"opaque context with partition", func(_ *http.Request, o *FetchOptions) {
			o.Context = struct{ Message string }{"synthetic"}
			o.CachePartition = "common"
		}, private, ReasonUnclassifiedContext},
		{"classified context with partition", func(_ *http.Request, o *FetchOptions) {
			o.Context, o.ContextIsPublic, o.CachePartition = "en", true, "locale:en"
		}, pooled, ""},
		{"classified context without partition", func(_ *http.Request, o *FetchOptions) {
			o.Context, o.ContextIsPublic = "en", true
		}, RequestPrivacyDecision{Visibility: Public}, ReasonMissingCachePartition},
		{"forced fresh", func(_ *http.Request, o *FetchOptions) { o.FreshVM = true },
			RequestPrivacyDecision{Visibility: Public, FreshVM: true}, ReasonFreshVM},
		{"cache bypass keeps pooling", func(_ *http.Request, o *FetchOptions) { o.BypassCache = true },
			RequestPrivacyDecision{Visibility: Public}, ReasonBypassCache},
		{"client cache bypass keeps pooling", func(r *http.Request, _ *FetchOptions) { r.Header.Set("Cache-Control", "no-cache") },
			RequestPrivacyDecision{Visibility: Public}, ReasonRequestCacheControl},
		{"post bypasses cache", func(r *http.Request, _ *FetchOptions) { r.Method = http.MethodPost },
			RequestPrivacyDecision{Visibility: Public}, ReasonUncacheableMethod},
		{"handler override bypasses cache", func(_ *http.Request, o *FetchOptions) { o.Handler = http.NotFoundHandler() },
			RequestPrivacyDecision{Visibility: Public}, ReasonHandlerOverride},
	}
	for _, directive := range []string{"private", "public, NO-STORE", "max-age=0", `no-cache="Set-Cookie"`, "public, unknown", "max-age=bogus"} {
		tests = append(tests, testCase{"host " + directive, func(_ *http.Request, o *FetchOptions) {
			o.HostResponseHeaders = http.Header{"cache-control": {"public, max-age=60", directive}}
		}, private, ReasonHostPrivacyHeaders})
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			opts := FetchOptions{Visibility: Public, AllowPooledVM: true}
			if test.edit != nil {
				test.edit(req, &opts)
			}
			decision := EvaluateRequestPrivacy(req, opts)
			var reasons []PrivacyReason
			if test.reason != "" {
				reasons = []PrivacyReason{test.reason}
			}
			if decision.Visibility != test.want.Visibility || decision.FreshVM != test.want.FreshVM ||
				decision.SharedCacheEligible != test.want.SharedCacheEligible || !slices.Equal(decision.Reasons, reasons) {
				t.Fatalf("decision = %+v, want %+v with reasons %v", decision, test.want, reasons)
			}
		})
	}
}

const privacyBundle = `
let count = 0;
globalThis.__PB_SSR__ = { fetch(req, ctx) {
  return new Response(String(++count) + (ctx && ctx.template ? "|template" : ""), {
    headers: { "Content-Type": "text/html", "Cache-Control": "public, max-age=60" }
  });
} };
`

func TestPrivateResponseHeadersThroughRenderPaths(t *testing.T) {
	for _, path := range []string{"direct", "stream", "handler", "site", "site stream"} {
		t.Run(path, func(t *testing.T) {
			files := fstest.MapFS{
				"index.html": {Data: []byte("<html>")}, "server/entry-server.cjs": {Data: []byte(privacyBundle)},
			}
			site, err := NewSite(SiteConfig{PublicFS: files, Cache: &CacheConfig{}, Stream: path == "site stream"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = site.Close() })
			renderer := site.Renderer()
			for i := 0; i < 2; i++ {
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				rec := httptest.NewRecorder()
				rec.Header().Set("Content-Security-Policy", "default-src 'none'")
				rec.Header()["cache-control"] = []string{"no-store"}
				opts := FetchOptions{Visibility: Public, AllowPooledVM: true}
				var body string
				var cc []string
				switch path {
				case "direct":
					opts.HostResponseHeaders = rec.Header()
					res, err := renderer.Fetch(req, opts)
					if err != nil {
						t.Fatal(err)
					}
					all, err := io.ReadAll(res.Body)
					res.Body.Close()
					if err != nil {
						t.Fatal(err)
					}
					body, cc = string(all), res.Header.Values("Cache-Control")
				default:
					switch path {
					case "stream":
						err = renderer.ServeFetch(rec, req, opts)
					case "handler":
						Handler(renderer, HandlerOptions{Cache: site.Cache(), Options: func(*http.Request) (FetchOptions, error) {
							return opts, nil
						}}).ServeHTTP(rec, req)
					default:
						err = site.ServePage(rec, req, opts)
					}
					if err != nil {
						t.Fatal(err)
					}
					body, cc = rec.Body.String(), rec.Result().Header.Values("Cache-Control")
					if _, exists := rec.Result().Header["cache-control"]; exists {
						t.Fatal("non-canonical Cache-Control survived")
					}
					if got := rec.Result().Header.Get("Content-Security-Policy"); got != "default-src 'none'" {
						t.Fatalf("host CSP = %q", got)
					}
				}
				want := "1"
				if strings.HasPrefix(path, "site") {
					want += "|template"
				}
				if body != want || !slices.Equal(cc, []string{"private, no-store"}) {
					t.Fatalf("render %d body=%q Cache-Control=%v, want %q and private, no-store", i, body, cc, want)
				}
			}
			if stats := renderer.Stats(); stats.IdleVMs != 0 || stats.VMCreations != 2 {
				t.Fatalf("private render used pooled state: %+v", stats)
			}
		})
	}
}

func TestSitePrivacyPrecedesTemplateAndCustomCacheKey(t *testing.T) {
	keyCalls := 0
	site, err := NewSite(SiteConfig{
		PublicFS: fstest.MapFS{
			"index.html": {Data: []byte("<html>")}, "server/entry-server.cjs": {Data: []byte(privacyBundle)},
		},
		Cache: &CacheConfig{KeyFunc: func(*http.Request, FetchOptions) (string, bool) {
			keyCalls++
			return "shared", true
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })
	public := FetchOptions{Visibility: Public, AllowPooledVM: true}
	opaque := public
	opaque.Context, opaque.CachePartition = map[string]any{"data": "opaque"}, "shared"
	nilContext := public
	nilContext.Context = map[string]any(nil)
	claimedPublic := public
	claimedPublic.Sensitive = true
	for _, step := range []struct {
		opts       FetchOptions
		cookie     bool
		hostHeader string
		private    bool
	}{
		{opts: public}, // Populate cache and pool.
		{opts: FetchOptions{AllowPooledVM: true}, private: true},
		{opts: opaque, private: true},
		{opts: nilContext, private: true},
		{opts: claimedPublic, private: true},
		{opts: public, cookie: true, private: true},
		{opts: public, hostHeader: "no-store", private: true},
		{opts: public}, // Reuse the original public response.
	} {
		req := httptest.NewRequest(http.MethodGet, "/invite/synthetic", nil)
		if step.cookie {
			req.AddCookie(&http.Cookie{Name: "session", Value: "synthetic"})
		}
		rec := httptest.NewRecorder()
		if step.hostHeader != "" {
			rec.Header().Set("Cache-Control", step.hostHeader)
		}
		if err := site.ServePage(rec, req, step.opts); err != nil {
			t.Fatal(err)
		}
		wantCC := "public, max-age=60"
		if step.private {
			wantCC = "private, no-store"
		}
		if rec.Body.String() != "1|template" || rec.Header().Get("Cache-Control") != wantCC {
			t.Fatalf("body=%q headers=%v, want 1|template and %q", rec.Body.String(), rec.Header(), wantCC)
		}
	}
	if stats := site.Cache().Stats(); keyCalls != 2 || stats.Hits != 1 || stats.Misses != 1 || stats.Bypasses != 6 || stats.Entries != 1 {
		t.Fatalf("custom key called %d times, cache stats %+v", keyCalls, stats)
	}
}
