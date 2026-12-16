package pbssr

import (
	"context"
	"fmt"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dop251/goja"
)

// Signal when the caller reaches the wait select with the cache lock released.
type cacheWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (ctx *cacheWaitContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}

type cacheResult struct {
	res    *http.Response
	status CacheStatus
	err    error
}

func startCacheFetch(c *ResponseCache, ctx context.Context, path string) <-chan cacheResult {
	result := make(chan cacheResult, 1)
	go func() {
		req := httptest.NewRequestWithContext(ctx, "GET", path, nil)
		res, status, err := c.FetchWithStatus(req, FetchOptions{Policy: RenderPolicy{Visibility: Public}})
		result <- cacheResult{res, status, err}
	}()
	return result
}

func TestResponseCacheConcurrentPrivacy(t *testing.T) {
	for _, tc := range []struct {
		name, header, value string
		code                int
		share               bool
	}{
		{"public", "", "", 200, true},
		{"cookie", "Set-Cookie", "sid=first", 200, false},
		{"private", "Cache-Control", "private", 200, false},
		{"no-store", "Cache-Control", "no-store", 200, false},
		{"no-cache", "Cache-Control", "no-cache", 200, false},
		{"vary", "Vary", "Accept-Encoding, Accept-Language", 200, false},
		{"missing", "", "", 404, false},
		{"failure", "", "", 500, false},
		{"status-policy", "", "", 301, false},
		{"predicate", "", "", 200, false},
		{"oversized", "", "", 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			var renders, predicates atomic.Int32
			r := New(Config{
				Runtime: runtime.Config{
					Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {async fetch(){
  const sub = await fetch("/backend");
  const headers = new Headers(sub.headers);
  if(headers.has("X-Test-Cookie")) headers.set("Set-Cookie", headers.get("X-Test-Cookie"));
  return new Response(await sub.text(),{status:sub.status,headers});
 }};`)).WithDevReload(),
				},
				Fetch: fetch.Config{
					AllowFetch: func(req *http.Request) bool { return req.URL.Path == "/backend" },
					Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
						n := renders.Add(1)
						if n == 1 {
							close(started)
							select {
							case <-release:
							case <-req.Context().Done():
								return
							}
							if tc.header == "Set-Cookie" {
								w.Header().Set("X-Test-Cookie", tc.value)
							} else if tc.header != "" {
								w.Header().Set(tc.header, tc.value)
							}
							w.WriteHeader(tc.code)
						}
						fmt.Fprintf(w, "render-%d", n)
					}),
				},
			})
			defer r.Close()
			var maxBytes int64
			if tc.name == "oversized" {
				maxBytes = 16
			}
			c := NewResponseCache(r, CacheConfig{
				MaxBytes:          maxBytes,
				StatusCodes:       []int{200, 404, 500},
				CacheableResponse: func(*http.Response) bool { predicates.Add(1); return tc.name != "predicate" },
			})
			defer c.Close()
			first := startCacheFetch(c, t.Context(), "/page")
			<-started
			var waiters []<-chan cacheResult
			for range 2 {
				ctx := &cacheWaitContext{Context: t.Context(), waiting: make(chan struct{})}
				waiters = append(waiters, startCacheFetch(c, ctx, "/page"))
				<-ctx.waiting
			}
			close(release)
			got := <-first
			if got.err != nil || got.status != CacheMiss || got.res.StatusCode != tc.code || readBodyString(t, got.res) != "render-1" || (tc.header != "" && got.res.Header.Get(tc.header) != tc.value) {
				t.Fatalf("initiator: %+v", got)
			}
			bodies := map[string]bool{}
			for _, done := range waiters {
				got := <-done
				if got.err != nil {
					t.Fatal(got.err)
				}
				body := readBodyString(t, got.res)
				if tc.share {
					if body != "render-1" || got.status != CacheCoalesced {
						t.Fatalf("public waiter: %s %q", got.status, body)
					}
				} else if got.status != CacheBypass || got.res.StatusCode != 200 || got.res.Header.Get("Set-Cookie") != "" || (body != "render-2" && body != "render-3") || bodies[body] {
					t.Fatalf("waiter received %s %q headers=%v", got.status, body, got.res.Header)
				}
				bodies[body] = true
			}
			wantCalls := int32(0)
			if tc.share || tc.name == "predicate" {
				wantCalls = 1
			}
			if predicates.Load() != wantCalls {
				t.Errorf("predicate ran %d times, want %d", predicates.Load(), wantCalls)
			}
			if tc.share && (c.Stats().Coalesced != 2 || c.Stats().Misses != 1 || c.Stats().Entries != 1) {
				t.Errorf("public cache stats: %+v", c.Stats())
			}
			if !tc.share && c.Stats().Entries != 0 {
				t.Errorf("stored rejected response: %+v", c.Stats())
			}
		})
	}
}

func TestCacheCustomKeyOnlyNarrows(t *testing.T) {
	r := newTestCacheRenderer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Vary", "Accept-Encoding, Cookie, Authorization")
		fmt.Fprint(w, "page")
	}))
	var keys, checks atomic.Int32
	c := NewResponseCache(r, CacheConfig{
		KeyFunc: func(req *http.Request, opts FetchOptions) (string, bool) {
			keys.Add(1)
			return req.Header.Get("X-Variant"), true
		},
		CacheableResponse: func(*http.Response) bool { checks.Add(1); return true },
	})
	defer c.Close()
	public := FetchOptions{Policy: RenderPolicy{Visibility: Public}}
	request := func() *http.Request {
		req := httptest.NewRequest("GET", "/page", nil)
		req.Header.Set("X-Variant", "constant")
		return req
	}
	check := func(req *http.Request, opts FetchOptions, want CacheStatus) {
		t.Helper()
		res, status, err := c.FetchWithStatus(req, opts)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if status != want {
			t.Fatalf("%v: got %s want %s", req.URL, status, want)
		}
	}
	check(request(), public, CacheMiss)
	for _, opts := range []FetchOptions{
		{Policy: RenderPolicy{Visibility: Public}, RequestHeaders: http.Header{"X-Locale": {"fr"}}},
		{Policy: RenderPolicy{Visibility: Public}, SubrequestHeaders: http.Header{"X-Locale": {"fr"}}},
		{Policy: RenderPolicy{Visibility: Public}, HostResponseHeaders: http.Header{"cache-control": {"public", "NO-STORE"}}},
		{Policy: RenderPolicy{Visibility: Public}, HostResponseHeaders: http.Header{"vary": {"Origin"}}},
		{Policy: RenderPolicy{Visibility: Public}, Context: "unclassified", CachePartition: "partition"},
	} {
		check(request(), opts, CacheBypass)
	}
	req := request()
	req.Header["authorization"] = []string{"synthetic"}
	check(req, public, CacheBypass)
	if keys.Load() != 1 || checks.Load() != 1 {
		t.Fatalf("ineligible callbacks keys=%d checks=%d", keys.Load(), checks.Load())
	}
	req = request()
	req.Header.Del("X-Variant")
	check(req, public, CacheBypass)
	req = request()
	req.Header.Set("X-Variant", "other")
	check(req, public, CacheMiss)
	req = request()
	req.URL.RawQuery = "page=2"
	check(req, public, CacheMiss)
	check(request(), FetchOptions{Policy: RenderPolicy{Visibility: Public}, Origin: "https://site.example"}, CacheMiss)
	check(request(), FetchOptions{Policy: RenderPolicy{Visibility: Public}, Origin: "https://SITE.example:443/"}, CacheHit)
	check(request(), FetchOptions{Policy: RenderPolicy{Visibility: Public}, CachePartition: "other"}, CacheMiss)
	for _, enc := range []string{"gzip", "br", ""} {
		req = request()
		req.Header.Set("Accept-Encoding", enc)
		check(req, public, CacheMiss)
		check(req, public, CacheHit)
	}
	check(request(), public, CacheHit)
	key, ok := c.Key(request(), public)
	if !ok {
		t.Fatal("missing key")
	}
	c.Invalidate(key)
	check(request(), public, CacheMiss)
	c.InvalidatePrefix("GET||/page")
	req = request()
	req.Header.Set("Accept-Encoding", "br")
	check(req, public, CacheMiss)
}

func TestCachePrivateRefreshRetiresOverlappingMiss(t *testing.T) {
	var renders atomic.Int32
	refresh, releaseRefresh := make(chan struct{}), make(chan struct{})
	miss, releaseMiss := make(chan struct{}), make(chan struct{})
	r := newTestCacheRenderer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := renders.Add(1)
		switch n {
		case 2:
			close(refresh)
			select {
			case <-releaseRefresh:
			case <-req.Context().Done():
				return
			}
			w.Header().Set("Cache-Control", "private")
		case 3:
			close(miss)
			select {
			case <-releaseMiss:
			case <-req.Context().Done():
				return
			}
		}
		fmt.Fprintf(w, "v%d", n)
	}))
	var clock atomic.Int64
	c := NewResponseCache(r, CacheConfig{
		TTL:                  time.Second,
		StaleWhileRevalidate: time.Second,
		Now:                  func() time.Time { return time.Unix(clock.Load(), 0) },
		CacheableResponse:    func(*http.Response) bool { return true },
	})
	defer c.Close()
	check := func(got cacheResult, status CacheStatus, body string) {
		t.Helper()
		if got.err != nil || got.status != status || readBodyString(t, got.res) != body {
			t.Fatalf("result=%+v want %s %q", got, status, body)
		}
	}
	check(<-startCacheFetch(c, t.Context(), "/page"), CacheMiss, "v1")
	clock.Store(1)
	check(<-startCacheFetch(c, t.Context(), "/page"), CacheStale, "v1")
	<-refresh
	key, _ := DefaultCacheKey(httptest.NewRequest("GET", "/page", nil), FetchOptions{Policy: RenderPolicy{Visibility: Public}})
	c.mu.Lock()
	done := c.revalidating[key].done
	c.mu.Unlock()
	clock.Store(2)
	first := startCacheFetch(c, t.Context(), "/page")
	<-miss
	ctx := &cacheWaitContext{Context: t.Context(), waiting: make(chan struct{})}
	waiter := startCacheFetch(c, ctx, "/page")
	<-ctx.waiting
	close(releaseRefresh)
	<-done
	close(releaseMiss)
	check(<-first, CacheMiss, "v3")
	check(<-waiter, CacheBypass, "v4")
	if stats := c.Stats(); stats.Entries != 0 || stats.Bytes != 0 {
		t.Fatalf("retired work published: %+v", stats)
	}
	check(<-startCacheFetch(c, t.Context(), "/page"), CacheMiss, "v5")
}

func TestCacheWaiterCancellationAndClose(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	r := newTestCacheRenderer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/backend/slow" {
			close(started)
			<-req.Context().Done()
			close(stopped)
		}
		fmt.Fprint(w, "page")
	}))
	c := NewResponseCache(r, CacheConfig{MaxInFlight: 1})
	defer c.Close()
	first := startCacheFetch(c, t.Context(), "/slow")
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waiting := &cacheWaitContext{Context: ctx, waiting: make(chan struct{})}
	waiter := startCacheFetch(c, waiting, "/slow")
	<-waiting.waiting
	cancel()
	if got := <-waiter; got.err != context.Canceled || got.res != nil {
		t.Fatalf("canceled waiter: %+v", got)
	}
	c.Purge()
	other := <-startCacheFetch(c, t.Context(), "/other")
	if other.err != nil || other.status != CacheBypass {
		t.Fatalf("detached work released capacity: %+v", other)
	}
	other.res.Body.Close()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	<-stopped
	if got := <-first; got.err == nil || got.res != nil {
		t.Fatalf("closed render: %+v", got)
	}
	if stats := c.Stats(); stats.Entries != 0 || stats.Misses != 1 || stats.Coalesced != 0 {
		t.Fatalf("after close: %+v", stats)
	}
}

func TestCacheStatusAndHeaderRestrictions(t *testing.T) {
	for _, code := range []int{200, 301, 308, 302, 401, 403, 404, 500} {
		if got := DefaultCacheableResponse(&http.Response{StatusCode: code}); got != (code == 200 || code == 301 || code == 308) {
			t.Errorf("status %d accepted=%v", code, got)
		}
	}
	for _, h := range []http.Header{
		{"set-cookie": {""}}, {"vary": {"Accept-Encoding", "*"}}, {"Vary": {"Cookie,"}}, {"pragma": {"no-cache"}},
		{"cache-control": {"public", "max-age=0"}}, {"Cache-Control": {"s-maxage=0"}}, {"Cache-Control": {"must-revalidate"}},
	} {
		if DefaultCacheableResponse(&http.Response{StatusCode: 200, Header: h}) {
			t.Errorf("accepted %v", h)
		}
	}
}

func TestCacheRefreshSnapshotsPublicContext(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var renders atomic.Int32
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {
   fetch(req, ctx) { pause(); return new Response(ctx.label) }
  };`)).WithDevReload(),
			OnInitVM: func(vm *goja.Runtime) error {
				return vm.Set("pause", func() {
					if renders.Add(1) == 2 {
						close(started)
						<-release
					}
				})
			},
		},
	})
	defer r.Close()
	var clock atomic.Int64
	c := NewResponseCache(r, CacheConfig{
		TTL: time.Second, StaleWhileRevalidate: time.Minute,
		Now: func() time.Time { return time.Unix(clock.Load(), 0) },
	})
	defer c.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	data := map[string]string{"label": "public"}
	opts := FetchOptions{Policy: RenderPolicy{Visibility: Public}, ContextIsPublic: true, Context: data, CachePartition: "page"}
	check := func(want CacheStatus) {
		t.Helper()
		res, status, err := c.FetchWithStatus(httptest.NewRequest("GET", "/", nil), opts)
		if err != nil {
			t.Fatal(err)
		}
		if body := readBodyString(t, res); status != want || body != "public" {
			t.Fatalf("%s body=%q, want %s public", status, body, want)
		}
	}
	check(CacheMiss)
	clock.Store(1)
	check(CacheStale)
	<-started
	data["label"] = "changed after return"
	unblock()
	c.bgWg.Wait()
	data["label"] = "public"
	check(CacheHit)
}
