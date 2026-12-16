package pbssr

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestRenderPolicyCanonicalDecisionTable(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/policy", nil)
	visibilities := []struct {
		name  string
		value Visibility
	}{
		{"Auto", Auto},
		{"Public", Public},
		{"Private", Private},
	}
	isolations := []struct {
		name  string
		value IsolationPolicy
	}{
		{"Fresh", IsolationFresh},
		{"AllowPooled", IsolationAllowPooled},
	}
	caches := []struct {
		name  string
		value CachePolicy
	}{
		{"Auto", CachePolicyAuto},
		{"Bypass", CachePolicyBypass},
	}
	for _, vis := range visibilities {
		for _, iso := range isolations {
			for _, cache := range caches {
				name := fmt.Sprintf("%s/%s/%s", vis.name, iso.name, cache.name)
				t.Run(name, func(t *testing.T) {
					opts := FetchOptions{Policy: RenderPolicy{
						Visibility: vis.value,
						Isolation:  iso.value,
						Cache:      cache.value,
					}}
					decision := EvaluateRequestPrivacy(req, opts)
					wantPublic := vis.value == Public
					wantVisibility := Public
					if !wantPublic {
						wantVisibility = Private
					}
					wantFresh := !wantPublic || iso.value != IsolationAllowPooled
					wantCache := wantPublic && cache.value == CachePolicyAuto
					if decision.Visibility != wantVisibility || decision.FreshVM != wantFresh ||
						decision.SharedCacheEligible != wantCache {
						t.Fatalf("decision = %+v, want visibility=%v fresh=%v cache=%v",
							decision, wantVisibility, wantFresh, wantCache)
					}
					if vis.value != Public {
						wantReason := ReasonAuto
						if vis.value == Private {
							wantReason = ReasonExplicitPrivate
						}
						if !slices.Contains(decision.Reasons, wantReason) {
							t.Fatalf("reasons = %v, want %q", decision.Reasons, wantReason)
						}
					}
					if cache.value == CachePolicyBypass && !slices.Contains(decision.Reasons, ReasonBypassCache) {
						t.Fatalf("reasons = %v, want %q", decision.Reasons, ReasonBypassCache)
					}
				})
			}
		}
	}
}

func TestRenderPolicyHostSignalsOverridePublic(t *testing.T) {
	type fixture struct {
		name   string
		req    func() *http.Request
		edit   func(*FetchOptions)
		reason PrivacyReason
	}
	for _, tc := range []fixture{
		{
			name: "request credentials",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/private", nil)
				r.Header.Set("Authorization", "Bearer synthetic")
				return r
			},
			reason: ReasonRequestCredentials,
		},
		{
			name: "host response privacy header",
			req:  func() *http.Request { return httptest.NewRequest(http.MethodGet, "/private", nil) },
			edit: func(o *FetchOptions) {
				o.HostResponseHeaders = http.Header{"Cache-Control": {"private"}}
			},
			reason: ReasonHostPrivacyHeaders,
		},
		{
			name: "unclassified context",
			req:  func() *http.Request { return httptest.NewRequest(http.MethodGet, "/private", nil) },
			edit: func(o *FetchOptions) {
				o.Context = map[string]string{"user": "alice"}
			},
			reason: ReasonUnclassifiedContext,
		},
		{
			name: "subrequest credentials",
			req:  func() *http.Request { return httptest.NewRequest(http.MethodGet, "/private", nil) },
			edit: func(o *FetchOptions) {
				o.SubrequestHeaders = http.Header{"Cookie": {"session=synthetic"}}
			},
			reason: ReasonSubrequestCredentials,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := FetchOptions{Policy: RenderPolicy{
				Visibility: Public,
				Isolation:  IsolationAllowPooled,
				Cache:      CachePolicyAuto,
			}}
			if tc.edit != nil {
				tc.edit(&opts)
			}
			decision := EvaluateRequestPrivacy(tc.req(), opts)
			if decision.Visibility != Private || !decision.FreshVM || decision.SharedCacheEligible ||
				!slices.Contains(decision.Reasons, tc.reason) {
				t.Fatalf("decision = %+v, want private fresh bypass containing %q", decision, tc.reason)
			}
		})
	}
}

func TestRenderPolicyConcurrentUsersAndPrivateLateResponse(t *testing.T) {
	const bundle = `
globalThis.__PB_SSR__ = {
  async fetch(req, ctx) {
    const u = new URL(req.url);
    if (u.pathname === "/hold") {
      await fetch("/backend/hold");
    }
    if (u.pathname === "/late-private") {
      return new Response("late-private", {
        headers: { "Content-Type": "text/html", "Cache-Control": "private, max-age=60" }
      });
    }
    const user = ctx && ctx.user ? ctx.user : "anon";
    return new Response("user=" + user, {
      headers: { "Content-Type": "text/html", "Cache-Control": "public, max-age=60" }
    });
  }
};`
	var arrived atomic.Int32
	release := make(chan struct{})
	r := New(Config{
		Runtime: runtime.Config{
			Bundle:   runtime.BundleBytes("", []byte(bundle)).WithDevReload(),
			PoolSize: 2,
		},
		Fetch: fetch.Config{
			AllowFetch: func(req *http.Request) bool { return req.URL.Path == "/backend/hold" },
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if arrived.Add(1) == 3 {
					close(release)
				}
				select {
				case <-release:
					_, _ = w.Write([]byte("ok"))
				case <-req.Context().Done():
				}
			}),
		},
	})
	t.Cleanup(func() { _ = r.Close() })
	if err := r.Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
	cache := NewResponseCache(r, CacheConfig{TTL: time.Minute})
	t.Cleanup(func() { _ = cache.Close() })

	before := r.Stats()

	type requestCase struct {
		name string
		opts FetchOptions
		body string
	}
	cases := []requestCase{
		{
			name: "anonymous",
			opts: FetchOptions{
				Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled, Cache: CachePolicyAuto},
				Context:         map[string]string{"user": "anon"},
				ContextIsPublic: true,
				CachePartition:  "anon",
			},
			body: "user=anon",
		},
		{
			name: "alice",
			opts: FetchOptions{
				Policy:  RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled, Cache: CachePolicyAuto},
				Context: map[string]string{"user": "alice"},
			},
			body: "user=alice",
		},
		{
			name: "bob",
			opts: FetchOptions{
				Policy:  RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled, Cache: CachePolicyAuto},
				Context: map[string]string{"user": "bob"},
			},
			body: "user=bob",
		},
	}
	var wg sync.WaitGroup
	results := make([]string, len(cases))
	errs := make(chan error, len(cases))
	for i, tc := range cases {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, _, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "/hold", nil), tc.opts)
			if err != nil {
				errs <- fmt.Errorf("%s: %w", tc.name, err)
				return
			}
			body, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil {
				errs <- fmt.Errorf("%s read: %w", tc.name, err)
				return
			}
			results[i] = string(body)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	for i, tc := range cases {
		if results[i] != tc.body {
			t.Fatalf("%s body = %q, want %q", tc.name, results[i], tc.body)
		}
	}
	after := r.Stats()
	if renders := after.TotalRenders - before.TotalRenders; renders != 3 {
		t.Fatalf("concurrent renders = %d, want 3 (after=%+v)", renders, after)
	}
	if creations := after.VMCreations - before.VMCreations; creations != 3 {
		t.Fatalf("concurrent VM creations = %d, want 3 (after=%+v)", creations, after)
	}
	if after.IdleVMs != 1 {
		t.Fatalf("after concurrent policy IdleVMs = %d, want 1 pooled idle VM (%+v)", after.IdleVMs, after)
	}
	if stats := cache.Stats(); stats.Misses != 1 || stats.Hits != 0 || stats.Entries != 1 || stats.Bypasses != 2 {
		t.Fatalf("cache stats = %+v, want one public miss/entry and two private bypasses", stats)
	}

	// The anonymous public request is served from cache without acquiring a VM.
	res, status, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "/hold", nil), cases[0].opts)
	if err != nil || status != CacheHit {
		t.Fatalf("anonymous cache hit = %q %v", status, err)
	}
	if body := readBodyString(t, res); body != "user=anon" {
		t.Fatalf("anonymous hit body = %q", body)
	}
	if st := r.Stats(); st.VMCreations != after.VMCreations || st.TotalRenders != after.TotalRenders || st.IdleVMs != after.IdleVMs {
		t.Fatalf("cache hit changed VM stats: %+v -> %+v", after, st)
	}

	// A late private response is never shared/stored even for a Public policy.
	lateOpts := FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationFresh, Cache: CachePolicyAuto}}
	for i := 0; i < 2; i++ {
		res, status, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "/late-private", nil), lateOpts)
		if err != nil || status != CacheMiss {
			t.Fatalf("late private fetch %d = %q %v", i, status, err)
		}
		if body := readBodyString(t, res); body != "late-private" {
			t.Fatalf("late private body = %q", body)
		}
	}
	if stats := cache.Stats(); stats.Entries != 1 {
		t.Fatalf("late private response was stored: %+v", stats)
	}
}

// TestRenderPolicySitePublicFreshCacheHit verifies the same Public + fresh
// policy path through Site (template context and partition):
// cache hit serves without VM, miss renders fresh.
func TestRenderPolicySitePublicFreshCacheHit(t *testing.T) {
	bundle := `
let count = 0;
globalThis.__PB_SSR__ = {
  fetch(req, ctx) {
    count += 1;
    return new Response(ctx.template.replace("<!--ssr-->", "fresh-" + count), {
      headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "public, max-age=60" }
    });
  }
};`
	site, err := NewSite(SiteConfig{
		PublicFS: fstest.MapFS{
			"index.html":              {Data: []byte("<html><!--ssr--></html>")},
			"server/ssr/entry-server.cjs": {Data: []byte(bundle)},
		},
		Origin: "https://example.test",
		Cache:  &CacheConfig{TTL: time.Minute},
		Options: func(*http.Request) (FetchOptions, error) {
			return FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationFresh, Cache: CachePolicyAuto}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })

	w := httptest.NewRecorder()
	site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.test/page", nil))
	if w.Code != http.StatusOK || w.Body.String() != "<html>fresh-1</html>" {
		t.Fatalf("miss = %d %q", w.Code, w.Body.String())
	}
	afterMiss := site.Renderer().Stats()
	if afterMiss.IdleVMs != 0 || afterMiss.TotalRenders != 1 {
		t.Fatalf("fresh miss stats = %+v", afterMiss)
	}
	w = httptest.NewRecorder()
	site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.test/page", nil))
	if w.Code != http.StatusOK || w.Body.String() != "<html>fresh-1</html>" {
		t.Fatalf("hit = %d %q", w.Code, w.Body.String())
	}
	afterHit := site.Renderer().Stats()
	if afterHit.VMCreations != afterMiss.VMCreations || afterHit.TotalRenders != afterMiss.TotalRenders {
		t.Fatalf("cache hit acquired VM: %+v -> %+v", afterMiss, afterHit)
	}
	if stats := site.Cache().Stats(); stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("cache stats = %+v", stats)
	}
}
