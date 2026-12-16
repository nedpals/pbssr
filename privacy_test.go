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
	"time"

	"github.com/nedpals/playground/pbssr/runtime"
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
		{"auto", func(_ *http.Request, o *FetchOptions) { o.Policy.Visibility = Auto }, private, ReasonAuto},
		{"explicit private", func(_ *http.Request, o *FetchOptions) { o.Policy.Visibility = Private }, private, ReasonExplicitPrivate},
		{"invalid visibility", func(_ *http.Request, o *FetchOptions) { o.Policy.Visibility = 99 }, private, ReasonInvalidVisibility},
		{"public audited pooling", nil, pooled, ""},
		{"public fresh on a miss", func(_ *http.Request, o *FetchOptions) { o.Policy.Isolation = IsolationFresh }, fresh, ""},
		{"public cache auto stays eligible when fresh", func(_ *http.Request, o *FetchOptions) {
			o.Policy.Isolation = IsolationFresh
			o.Policy.Cache = CachePolicyAuto
		}, fresh, ""},
		{"custom auth or private URL", func(_ *http.Request, o *FetchOptions) { o.Policy.Visibility = Private }, private, ReasonExplicitPrivate},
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
		{"invalid isolation fails closed to fresh", func(_ *http.Request, o *FetchOptions) { o.Policy.Isolation = 99 },
			RequestPrivacyDecision{Visibility: Public, FreshVM: true, SharedCacheEligible: true}, ReasonInvalidIsolation},
		{"invalid cache fails closed to bypass", func(_ *http.Request, o *FetchOptions) { o.Policy.Cache = 99 },
			RequestPrivacyDecision{Visibility: Public}, ReasonInvalidCache},
		{"cache bypass keeps pooling", func(_ *http.Request, o *FetchOptions) { o.Policy.Cache = CachePolicyBypass },
			RequestPrivacyDecision{Visibility: Public}, ReasonBypassCache},
		{"cache bypass without pooling stays fresh", func(_ *http.Request, o *FetchOptions) {
			o.Policy.Isolation = IsolationFresh
			o.Policy.Cache = CachePolicyBypass
		}, RequestPrivacyDecision{Visibility: Public, FreshVM: true}, ReasonBypassCache},
		{"client cache bypass keeps pooling", func(r *http.Request, _ *FetchOptions) { r.Header.Set("Cache-Control", "no-cache") },
			RequestPrivacyDecision{Visibility: Public}, ReasonRequestCacheControl},
		{"post is private and bypasses cache", func(r *http.Request, _ *FetchOptions) { r.Method = http.MethodPost },
			private, ReasonUncacheableMethod},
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
			opts := FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}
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

func TestRenderPolicyZeroValueAndInvalidEnums(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	decision := EvaluateRequestPrivacy(req, FetchOptions{})
	if decision.Visibility != Private || !decision.FreshVM || decision.SharedCacheEligible ||
		!slices.Contains(decision.Reasons, ReasonAuto) {
		t.Fatalf("zero policy decision = %+v, want private fresh cache-denied with auto reason", decision)
	}

	for _, tc := range []struct {
		name   string
		policy RenderPolicy
		want   RequestPrivacyDecision
		reason PrivacyReason
	}{
		{
			name:   "invalid visibility fails closed to private",
			policy: RenderPolicy{Visibility: 250, Isolation: IsolationAllowPooled, Cache: CachePolicyAuto},
			want:   RequestPrivacyDecision{Visibility: Private, FreshVM: true},
			reason: ReasonInvalidVisibility,
		},
		{
			name:   "invalid isolation fails closed to fresh and stays cache eligible",
			policy: RenderPolicy{Visibility: Public, Isolation: 250, Cache: CachePolicyAuto},
			want:   RequestPrivacyDecision{Visibility: Public, FreshVM: true, SharedCacheEligible: true},
			reason: ReasonInvalidIsolation,
		},
		{
			name:   "invalid cache fails closed to bypass and keeps isolation",
			policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled, Cache: 250},
			want:   RequestPrivacyDecision{Visibility: Public, FreshVM: false},
			reason: ReasonInvalidCache,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decision := EvaluateRequestPrivacy(req, FetchOptions{Policy: tc.policy})
			if decision.Visibility != tc.want.Visibility || decision.FreshVM != tc.want.FreshVM ||
				decision.SharedCacheEligible != tc.want.SharedCacheEligible ||
				!slices.Contains(decision.Reasons, tc.reason) {
				t.Fatalf("decision = %+v, want %+v containing reason %q", decision, tc.want, tc.reason)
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
				"index.html": {Data: []byte("<html>")}, "server/ssr/entry-server.cjs": {Data: []byte(privacyBundle)},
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
				opts := FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}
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
			"index.html": {Data: []byte("<html>")}, "server/ssr/entry-server.cjs": {Data: []byte(privacyBundle)},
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
	public := FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}
	opaque := public
	opaque.Context, opaque.CachePartition = map[string]any{"data": "opaque"}, "shared"
	nilContext := public
	nilContext.Context = map[string]any(nil)
	claimedPrivate := public
	claimedPrivate.Policy.Visibility = Private
	for _, step := range []struct {
		opts       FetchOptions
		cookie     bool
		hostHeader string
		private    bool
	}{
		{opts: public}, // Populate cache and pool.
		{opts: FetchOptions{Policy: RenderPolicy{Isolation: IsolationAllowPooled}}, private: true},
		{opts: opaque, private: true},
		{opts: nilContext, private: true},
		{opts: claimedPrivate, private: true},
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

// TestRenderPolicyPublicFreshIsCacheEligible verifies that Public +
// IsolationFresh + CachePolicyAuto serves cache hits without acquiring a VM and
// renders misses on a fresh VM before storing the shared response.
func TestRenderPolicyPublicFreshIsCacheEligible(t *testing.T) {
	bundle := `
let moduleCount = 0;
globalThis.__PB_SSR__ = {
  fetch() {
    moduleCount += 1;
    return new Response("count=" + moduleCount, {
      headers: { "Content-Type": "text/html", "Cache-Control": "public, max-age=60" }
    });
  }
};`
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(bundle)).WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = r.Close() })
	cache := NewResponseCache(r, CacheConfig{TTL: time.Minute})
	t.Cleanup(func() { _ = cache.Close() })

	opts := FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationFresh, Cache: CachePolicyAuto}}
	res, status, err := cache.FetchWithStatus(httptest.NewRequest("GET", "/page", nil), opts)
	if err != nil || status != CacheMiss {
		t.Fatalf("miss = %q %v", status, err)
	}
	if body := readBodyString(t, res); body != "count=1" {
		t.Fatalf("miss body = %q, want count=1", body)
	}
	afterMiss := r.Stats()
	if afterMiss.IdleVMs != 0 || afterMiss.TotalRenders != 1 {
		t.Fatalf("fresh miss stats = %+v, want one fresh render and no idle reuse", afterMiss)
	}

	res, status, err = cache.FetchWithStatus(httptest.NewRequest("GET", "/page", nil), opts)
	if err != nil || status != CacheHit {
		t.Fatalf("hit = %q %v", status, err)
	}
	if body := readBodyString(t, res); body != "count=1" {
		t.Fatalf("hit body = %q, want count=1", body)
	}
	if st := r.Stats(); st.VMCreations != afterMiss.VMCreations || st.TotalRenders != afterMiss.TotalRenders || st.IdleVMs != 0 {
		t.Fatalf("cache hit acquired a VM: %+v (after miss %+v)", st, afterMiss)
	}

	// CachePolicyBypass skips lookup/storage/coalescing and does not grant pooling.
	bypassOpts := opts
	bypassOpts.Policy.Cache = CachePolicyBypass
	res, status, err = cache.FetchWithStatus(httptest.NewRequest("GET", "/page", nil), bypassOpts)
	if err != nil || status != CacheBypass {
		t.Fatalf("bypass = %q %v", status, err)
	}
	if body := readBodyString(t, res); body != "count=1" {
		t.Fatalf("fresh bypass body = %q, want fresh module count=1", body)
	}
	if st := r.Stats(); st.IdleVMs != 0 {
		t.Fatalf("CachePolicyBypass used pooled VM: %+v", st)
	}
}
