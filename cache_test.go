package pbssr

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func readBodyString(t *testing.T, res *http.Response) string {
	t.Helper()
	if res.Body == nil {
		return ""
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return string(b)
}

func newTestCacheRenderer(t *testing.T, handler http.Handler) *Renderer {
	t.Helper()
	js := `globalThis.__PB_SSR__ = {
  default: {
    async fetch(request) {
      const u = new URL(request.url);
      const sub = await fetch('/backend' + u.pathname + u.search, {
        method: request.method,
      });
      const body = await sub.text();
      const headers = new Headers(sub.headers);
      if (u.pathname === '/set-cookie') {
        headers.append('Set-Cookie', 'sid=abc; HttpOnly');
      }
      return new Response(body, {
        status: sub.status,
        headers,
      });
    },
  },
};`
	r := New(Config{
		BundleBytes: []byte(js),
		Handler:     handler,
		AllowFetch: func(r *http.Request) bool {
			return strings.HasPrefix(r.URL.Path, "/backend/")
		},
	})
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestResponseCacheBypassesRequestState(t *testing.T) {
	r := New(Config{BundleBytes: []byte(`globalThis.__PB_SSR__ = {
 fetch(request, context) { return new Response(context ? context.user : 'public'); }
};`)})
	defer r.Close()
	cache := NewResponseCache(r, CacheConfig{})
	defer cache.Close()
	for _, fresh := range []bool{false, true} {
		for _, user := range []string{"alice", "bob"} {
			res, status, err := cache.FetchWithStatus(httptest.NewRequest("GET", "/", nil), FetchOptions{
				Visibility: Public, Context: map[string]string{"user": user}, FreshVM: fresh,
			})
			if err != nil {
				t.Fatal(err)
			}
			if body := readBodyString(t, res); body != user || status != CacheBypass {
				t.Fatalf("fresh=%v user=%s: body=%q status=%s", fresh, user, body, status)
			}
		}
	}
}

func TestResponseCacheSingleflightCoalescing(t *testing.T) {
	var renders atomic.Int64
	r := newTestCacheRenderer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := renders.Add(1)
		time.Sleep(30 * time.Millisecond)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprintf(w, "popular-%d", n)
	}))

	cache := NewResponseCache(r, CacheConfig{
		TTL: 10 * time.Second,
	})
	defer cache.Close()

	const workers = 50
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)

	type result struct {
		statusCode int
		body       string
		cacheStat  CacheStatus
		err        error
	}
	results := make([]result, workers)

	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodGet, "https://example.com/popular", nil)
			res, st, err := cache.FetchWithStatus(req, FetchOptions{Visibility: Public, Origin: "https://example.com"})
			if err != nil {
				results[idx] = result{err: err}
				return
			}
			results[idx] = result{
				statusCode: res.StatusCode,
				body:       readBodyString(t, res),
				cacheStat:  st,
			}
		}(i)
	}

	close(start)
	wg.Wait()

	if got := renders.Load(); got != 1 {
		t.Fatalf("expected exactly 1 render, got %d", got)
	}

	var missCount, coalescedCount int
	for i, res := range results {
		if res.err != nil {
			t.Fatalf("worker %d failed: %v", i, res.err)
		}
		if res.statusCode != http.StatusOK {
			t.Fatalf("worker %d status = %d, want 200", i, res.statusCode)
		}
		if res.body != "popular-1" {
			t.Fatalf("worker %d body = %q, want %q", i, res.body, "popular-1")
		}
		switch res.cacheStat {
		case CacheMiss:
			missCount++
		case CacheCoalesced:
			coalescedCount++
		default:
			t.Fatalf("worker %d unexpected cache status %q", i, res.cacheStat)
		}
	}

	if missCount != 1 || coalescedCount != workers-1 {
		t.Fatalf("missCount=%d coalescedCount=%d, want 1 and %d", missCount, coalescedCount, workers-1)
	}

	stats := cache.Stats()
	if stats.Misses != 1 || stats.Coalesced != workers-1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestResponseCacheFreshHitAndExpiry(t *testing.T) {
	var renders atomic.Int64
	r := newTestCacheRenderer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := renders.Add(1)
		_, _ = fmt.Fprintf(w, "render-%d", n)
	}))

	var mu sync.Mutex
	now := time.Unix(1_700_000_000, 0)
	fakeNow := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	cache := NewResponseCache(r, CacheConfig{
		TTL: 5 * time.Second,
		Now: fakeNow,
	})
	defer cache.Close()

	req := func() *http.Request {
		return httptest.NewRequest(http.MethodGet, "https://example.com/page", nil)
	}
	opts := FetchOptions{Visibility: Public, Origin: "https://example.com"}

	res1, st1, err := cache.FetchWithStatus(req(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if st1 != CacheMiss || readBodyString(t, res1) != "render-1" {
		t.Fatalf("first fetch: status=%q", st1)
	}

	advance(4 * time.Second)
	res2, st2, err := cache.FetchWithStatus(req(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if st2 != CacheHit || readBodyString(t, res2) != "render-1" {
		t.Fatalf("second fetch: status=%q", st2)
	}
	if renders.Load() != 1 {
		t.Fatalf("expected 1 render before TTL expiry, got %d", renders.Load())
	}

	advance(1 * time.Second) // now == freshUntil -> expired
	res3, st3, err := cache.FetchWithStatus(req(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if st3 != CacheMiss || readBodyString(t, res3) != "render-2" {
		t.Fatalf("third fetch after expiry: status=%q", st3)
	}
	if renders.Load() != 2 {
		t.Fatalf("expected 2 renders after TTL expiry, got %d", renders.Load())
	}
}

func TestResponseCacheStaleWhileRevalidate(t *testing.T) {
	var renders atomic.Int64
	bgStarted := make(chan struct{})
	bgRelease := make(chan struct{})

	r := newTestCacheRenderer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := renders.Add(1)
		if n == 2 {
			close(bgStarted)
			<-bgRelease
		}
		_, _ = fmt.Fprintf(w, "v%d", n)
	}))

	var mu sync.Mutex
	now := time.Unix(1_700_000_000, 0)
	fakeNow := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	cache := NewResponseCache(r, CacheConfig{
		TTL:                  5 * time.Second,
		StaleWhileRevalidate: 10 * time.Second,
		Now:                  fakeNow,
	})
	defer cache.Close()

	req := func() *http.Request {
		return httptest.NewRequest(http.MethodGet, "https://example.com/swr", nil)
	}
	opts := FetchOptions{Visibility: Public, Origin: "https://example.com"}

	// Initial miss populates v1.
	res1, st1, err := cache.FetchWithStatus(req(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if st1 != CacheMiss || readBodyString(t, res1) != "v1" {
		t.Fatalf("initial fetch: status=%q", st1)
	}

	// Move into SWR window [5s, 15s).
	advance(6 * time.Second)

	// Multiple concurrent stale hits should immediately return v1 with STALE
	// and trigger only 1 background refresh.
	for i := 0; i < 3; i++ {
		res, st, err := cache.FetchWithStatus(req(), opts)
		if err != nil {
			t.Fatal(err)
		}
		if st != CacheStale {
			t.Fatalf("stale fetch %d status = %q, want STALE", i, st)
		}
		if body := readBodyString(t, res); body != "v1" {
			t.Fatalf("stale fetch %d body = %q, want v1", i, body)
		}
	}

	<-bgStarted
	close(bgRelease)

	// Wait until background refresh updates the cache to v2.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		res, st, err := cache.FetchWithStatus(req(), opts)
		if err != nil {
			t.Fatal(err)
		}
		body := readBodyString(t, res)
		if st == CacheHit && body == "v2" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	if renders.Load() != 2 {
		t.Fatalf("expected exactly 2 renders (1 initial + 1 background SWR), got %d", renders.Load())
	}
	resFinal, stFinal, err := cache.FetchWithStatus(req(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if stFinal != CacheHit || readBodyString(t, resFinal) != "v2" {
		t.Fatalf("final fetch: status=%q body=%q", stFinal, readBodyString(t, resFinal))
	}
}

func TestResponseCacheBypassesPrivateAndMutating(t *testing.T) {
	var renders atomic.Int64
	r := newTestCacheRenderer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := renders.Add(1)
		switch req.URL.Path {
		case "/backend/set-cookie":
			w.Header().Add("Set-Cookie", "sid=abc; HttpOnly")
		case "/backend/no-store":
			w.Header().Set("Cache-Control", "public, No-Store, max-age=60")
		case "/backend/private":
			w.Header().Set("Cache-Control", `max-age=60, Private="set-cookie"`)
		case "/backend/err500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/backend/not-found":
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = fmt.Fprintf(w, "resp-%d", n)
	}))

	cache := NewResponseCache(r, CacheConfig{TTL: 30 * time.Second})
	defer cache.Close()
	opts := FetchOptions{Visibility: Public, Origin: "https://example.com"}

	// 1. Mutating method POST -> BYPASS every time.
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "https://example.com/submit", strings.NewReader("a=1"))
		res, st, err := cache.FetchWithStatus(req, opts)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if st != CacheBypass {
			t.Fatalf("POST status = %q, want BYPASS", st)
		}
	}

	// 2. Request with Cookie or Authorization -> BYPASS.
	for _, hdr := range []struct{ k, v string }{
		{"Cookie", "session=1"},
		{"Authorization", "Bearer tok"},
	} {
		req := httptest.NewRequest(http.MethodGet, "https://example.com/me", nil)
		req.Header.Set(hdr.k, hdr.v)
		res, st, err := cache.FetchWithStatus(req, opts)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if st != CacheBypass {
			t.Fatalf("%s header status = %q, want BYPASS", hdr.k, st)
		}
	}

	// 3. Request with RequestHeaders or SubrequestHeaders -> BYPASS.
	res, st, err := cache.FetchWithStatus(
		httptest.NewRequest(http.MethodGet, "https://example.com/hdr", nil),
		FetchOptions{Visibility: Public, Origin: "https://example.com", RequestHeaders: http.Header{"X-Test": {"1"}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if st != CacheBypass {
		t.Fatalf("RequestHeaders status = %q, want BYPASS", st)
	}

	// 4. Uncacheable responses: Set-Cookie, no-store, private, 500.
	for _, path := range []string{"/set-cookie", "/no-store", "/private", "/err500"} {
		for i := 0; i < 2; i++ {
			req := httptest.NewRequest(http.MethodGet, "https://example.com"+path, nil)
			res, st, err := cache.FetchWithStatus(req, opts)
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			if st != CacheMiss {
				t.Fatalf("%s attempt %d: status = %q, want MISS (never cached)", path, i, st)
			}
		}
	}

	// 5. Cacheable 404 IS cached.
	req404 := func() *http.Request {
		return httptest.NewRequest(http.MethodGet, "https://example.com/not-found", nil)
	}
	res404a, st404a, err := cache.FetchWithStatus(req404(), opts)
	if err != nil {
		t.Fatal(err)
	}
	_ = res404a.Body.Close()
	res404b, st404b, err := cache.FetchWithStatus(req404(), opts)
	if err != nil {
		t.Fatal(err)
	}
	_ = res404b.Body.Close()
	if st404a != CacheMiss || st404b != CacheHit {
		t.Fatalf("404 caching: first=%q second=%q, want MISS then HIT", st404a, st404b)
	}
}

func TestResponseCacheLRUEvictionByEntriesAndBytes(t *testing.T) {
	var renders atomic.Int64
	r := newTestCacheRenderer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		renders.Add(1)
		switch req.URL.Path {
		case "/backend/big":
			_, _ = io.WriteString(w, strings.Repeat("x", 30)) // > MaxBytes/4 (20)
		case "/backend/a", "/backend/b", "/backend/c":
			_, _ = io.WriteString(w, strings.Repeat(strings.TrimPrefix(req.URL.Path, "/backend/"), 15))
		default:
			if strings.HasPrefix(req.URL.Path, "/backend/byte-") {
				_, _ = io.WriteString(w, strings.Repeat("y", 20)) // == MaxBytes/4
				return
			}
			_, _ = io.WriteString(w, "ok")
		}
	}))

	// Part 1: MaxEntries = 2, verify LRU promotion.
	cache1 := NewResponseCache(r, CacheConfig{
		TTL:        30 * time.Second,
		MaxEntries: 2,
		MaxBytes:   1024,
	})
	defer cache1.Close()
	opts := FetchOptions{Visibility: Public, Origin: "https://example.com"}

	mustFetch := func(c *ResponseCache, path string, wantStatus CacheStatus) string {
		t.Helper()
		res, st, err := c.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.com"+path, nil), opts)
		if err != nil {
			t.Fatal(err)
		}
		body := readBodyString(t, res)
		if st != wantStatus {
			t.Fatalf("%s: status=%q, want %q", path, st, wantStatus)
		}
		return body
	}

	mustFetch(cache1, "/a", CacheMiss) // LRU: [a]
	mustFetch(cache1, "/b", CacheMiss) // LRU: [b, a]
	mustFetch(cache1, "/a", CacheHit)  // LRU: [a, b]
	mustFetch(cache1, "/c", CacheMiss) // evicts b -> LRU: [c, a]

	mustFetch(cache1, "/a", CacheHit)
	mustFetch(cache1, "/b", CacheMiss) // b was evicted

	if st := cache1.Stats(); st.Evictions != 2 || st.Entries != 2 {
		t.Fatalf("unexpected MaxEntries stats: %+v", st)
	}

	// Part 2: MaxBytes = 80 (max single entry = 20).
	// /big (30 bytes) > 20 -> served without caching, does not evict existing entries.
	// /a (15) + /b (15) + /c (15) = 45 <= 80; adding 4 more 15-byte entries triggers byte eviction.
	cache2 := NewResponseCache(r, CacheConfig{
		TTL:        30 * time.Second,
		MaxEntries: 100,
		MaxBytes:   80,
	})
	defer cache2.Close()

	mustFetch(cache2, "/a", CacheMiss)
	mustFetch(cache2, "/b", CacheMiss)
	if body := mustFetch(cache2, "/big", CacheMiss); len(body) != 30 {
		t.Fatalf("big body len = %d, want 30", len(body))
	}
	if body := mustFetch(cache2, "/big", CacheMiss); len(body) != 30 {
		t.Fatalf("big body should not be cached, len = %d", len(body))
	}
	mustFetch(cache2, "/a", CacheHit)
	mustFetch(cache2, "/b", CacheHit)

	// Fill past MaxBytes=80 using 20-byte entries (30 + 4*20 = 110 > 80 -> byte eviction).
	for i := 0; i < 4; i++ {
		mustFetch(cache2, fmt.Sprintf("/byte-%d", i), CacheMiss)
	}
	if st := cache2.Stats(); st.Bytes > 80 || st.Evictions == 0 {
		t.Fatalf("expected byte eviction keeping Bytes <= 80, got %+v", st)
	}
	// /a was the oldest entry before /byte-0..3 and must have been evicted by byte limit.
	mustFetch(cache2, "/a", CacheMiss)
}

func TestResponseCacheInvalidatePrefixPurgeAndClose(t *testing.T) {
	var renders atomic.Int64
	r := newTestCacheRenderer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := renders.Add(1)
		_, _ = fmt.Fprintf(w, "r-%d", n)
	}))

	cache := NewResponseCache(r, CacheConfig{TTL: 30 * time.Second})
	opts := FetchOptions{Visibility: Public, Origin: "https://example.com"}

	fetch := func(path string) CacheStatus {
		t.Helper()
		res, st, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.com"+path, nil), opts)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return st
	}

	if st := fetch("/posts/1"); st != CacheMiss {
		t.Fatalf("got %q, want MISS", st)
	}
	if st := fetch("/posts/2"); st != CacheMiss {
		t.Fatalf("got %q, want MISS", st)
	}
	if st := fetch("/about"); st != CacheMiss {
		t.Fatalf("got %q, want MISS", st)
	}

	key1, _ := DefaultCacheKey(httptest.NewRequest(http.MethodGet, "https://example.com/posts/1", nil), opts)
	cache.Invalidate(key1)
	if st := fetch("/posts/1"); st != CacheMiss {
		t.Fatalf("after Invalidate, got %q, want MISS", st)
	}
	if st := fetch("/posts/2"); st != CacheHit {
		t.Fatalf("unrelated key got %q, want HIT", st)
	}

	cache.InvalidatePrefix("GET|https://example.com|/posts/")
	if st := fetch("/posts/1"); st != CacheMiss {
		t.Fatalf("after InvalidatePrefix /posts/1 got %q, want MISS", st)
	}
	if st := fetch("/posts/2"); st != CacheMiss {
		t.Fatalf("after InvalidatePrefix /posts/2 got %q, want MISS", st)
	}
	if st := fetch("/about"); st != CacheHit {
		t.Fatalf("after InvalidatePrefix /about got %q, want HIT", st)
	}

	cache.Purge()
	if st := cache.Stats(); st.Entries != 0 || st.Bytes != 0 {
		t.Fatalf("after Purge stats = %+v, want 0 entries and 0 bytes", st)
	}
	if st := fetch("/about"); st != CacheMiss {
		t.Fatalf("after Purge /about got %q, want MISS", st)
	}

	if err := cache.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := cache.Close(); err != nil {
		t.Fatalf("second Close (idempotent): %v", err)
	}
	if _, err := cache.Fetch(httptest.NewRequest(http.MethodGet, "https://example.com/about", nil), opts); err != ErrClosed {
		t.Fatalf("Fetch after Close = %v, want ErrClosed", err)
	}
	if _, _, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.com/about", nil), opts); err != ErrClosed {
		t.Fatalf("FetchWithStatus after Close = %v, want ErrClosed", err)
	}
}

func TestResponseCachePartitionsAndExplicitBypass(t *testing.T) {
	r := New(Config{BundleBytes: []byte(`globalThis.__PB_SSR__ = {
 fetch(request, context) { return new Response(context.user); }
};`)})
	defer r.Close()
	cache := NewResponseCache(r, CacheConfig{})
	defer cache.Close()
	for _, user := range []string{"alice", "bob"} {
		for _, want := range []CacheStatus{CacheMiss, CacheHit} {
			res, status, err := cache.FetchWithStatus(httptest.NewRequest("GET", "/", nil), FetchOptions{Visibility: Public, ContextIsPublic: true, Context: map[string]string{"user": user}, CachePartition: user})
			if err != nil {
				t.Fatal(err)
			}
			if body := readBodyString(t, res); body != user || status != want {
				t.Fatalf("user=%s: body=%q status=%s want=%s", user, body, status, want)
			}
		}
	}
	custom := NewResponseCache(r, CacheConfig{KeyFunc: func(*http.Request, FetchOptions) (string, bool) { return "shared", true }})
	defer custom.Close()
	for _, opts := range []FetchOptions{{Visibility: Public, BypassCache: true}, {Visibility: Public, FreshVM: true}} {
		opts.Context = map[string]string{"user": "private"}
		res, status, err := custom.FetchWithStatus(httptest.NewRequest("GET", "/", nil), opts)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if status != CacheBypass || custom.Stats().Entries != 0 {
			t.Fatalf("isolation overridden: %s", status)
		}
	}
	req := httptest.NewRequest("GET", "/", nil)
	if _, ok := DefaultCacheKey(req, FetchOptions{Visibility: Public, Handler: http.NotFoundHandler()}); ok {
		t.Fatal("handler overrides must bypass caching")
	}
}

func TestResponseCacheInvalidationDuringRender(t *testing.T) {
	for _, stale := range []bool{false, true} {
		for _, operation := range []string{"key", "prefix", "purge"} {
			t.Run(fmt.Sprintf("stale=%v/%s", stale, operation), func(t *testing.T) {
				started, release := make(chan struct{}), make(chan struct{})
				var renders atomic.Int64
				blocked := int64(1)
				if stale {
					blocked = 2
				}
				r := newTestCacheRenderer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					n := renders.Add(1)
					if n == blocked {
						close(started)
						select {
						case <-release:
						case <-req.Context().Done():
							return
						}
					}
					fmt.Fprintf(w, "v%d", n)
				}))
				var clock atomic.Int64
				clock.Store(time.Now().UnixNano())
				cache := NewResponseCache(r, CacheConfig{TTL: time.Second, StaleWhileRevalidate: time.Minute, Now: func() time.Time { return time.Unix(0, clock.Load()) }})
				defer cache.Close()
				fetch := func() string {
					res, err := cache.Fetch(httptest.NewRequest("GET", "/page", nil), FetchOptions{Visibility: Public})
					if err != nil {
						t.Fatal(err)
					}
					return readBodyString(t, res)
				}
				oldDone := make(chan struct{})
				if stale {
					if got := fetch(); got != "v1" {
						t.Fatal(got)
					}
					clock.Add(int64(2 * time.Second))
					if got := fetch(); got != "v1" {
						t.Fatal(got)
					}
					close(oldDone)
				} else {
					go func() {
						res, err := cache.Fetch(httptest.NewRequest("GET", "/page", nil), FetchOptions{Visibility: Public})
						if err == nil {
							res.Body.Close()
						}
						close(oldDone)
					}()
				}
				select {
				case <-started:
				case <-time.After(time.Second):
					t.Fatal("render did not start")
				}
				switch operation {
				case "key":
					key, _ := DefaultCacheKey(httptest.NewRequest("GET", "/page", nil), FetchOptions{Visibility: Public})
					cache.Invalidate(key)
				case "prefix":
					cache.InvalidatePrefix("GET||/pa")
				case "purge":
					cache.Purge()
				}
				// New callers must not join work from before invalidation.
				next := make(chan string, 1)
				go func() {
					res, _, err := cache.FetchWithStatus(httptest.NewRequest("GET", "/page", nil), FetchOptions{Visibility: Public})
					if err != nil {
						next <- err.Error()
						return
					}
					b, _ := io.ReadAll(res.Body)
					res.Body.Close()
					next <- string(b)
				}()
				want := fmt.Sprintf("v%d", blocked+1)
				select {
				case got := <-next:
					if got != want {
						t.Fatalf("new request=%q want=%q", got, want)
					}
				case <-time.After(time.Second):
					t.Fatal("new request joined invalidated render")
				}
				close(release)
				<-oldDone
				cache.bgWg.Wait()
				if got := fetch(); got != want {
					t.Fatalf("old render restored stale content: %q want %q", got, want)
				}
			})
		}
	}
}

func TestResponseCacheDropsStaleWhenRefreshBecomesPrivate(t *testing.T) {
	var renders atomic.Int64
	r := newTestCacheRenderer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if renders.Add(1) > 1 {
			w.Header().Set("Cache-Control", "private")
		}
		fmt.Fprint(w, "page")
	}))
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	cache := NewResponseCache(r, CacheConfig{TTL: time.Second, StaleWhileRevalidate: time.Minute, Now: func() time.Time { return time.Unix(0, clock.Load()) }})
	defer cache.Close()
	for i := 0; i < 2; i++ {
		res, err := cache.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{Visibility: Public})
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		clock.Add(int64(2 * time.Second))
	}
	cache.bgWg.Wait()
	if got := cache.Stats().Entries; got != 0 {
		t.Fatalf("private refresh left %d stale entries", got)
	}
}

func TestDefaultCachePolicyRejectsRevalidationAndWildcardVary(t *testing.T) {
	for _, header := range []http.Header{{"Cache-Control": {"no-cache"}}, {"Cache-Control": {"public, no-cache=\"set-cookie\""}}, {"Vary": {"Accept-Encoding", "*"}}} {
		if DefaultCacheableResponse(&http.Response{StatusCode: 200, Header: header}) {
			t.Fatalf("unsafe response accepted: %v", header)
		}
	}
	for _, directive := range []string{"no-cache", "no-store"} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("Cache-Control", directive)
		if _, ok := DefaultCacheKey(req, FetchOptions{Visibility: Public}); ok {
			t.Fatalf("request %s ignored", directive)
		}
	}
}

func TestDefaultCacheableResponseVaryPolicy(t *testing.T) {
	cases := []struct {
		name      string
		vary      []string
		cacheable bool
	}{
		{name: "accept-encoding", vary: []string{"Accept-Encoding"}, cacheable: true},
		{name: "cookie", vary: []string{"Cookie"}, cacheable: true},
		{name: "authorization-lowercase", vary: []string{"authorization"}, cacheable: true},
		{name: "accept-encoding-and-cookie", vary: []string{"Accept-Encoding, Cookie"}, cacheable: true},
		{name: "accept-language", vary: []string{"Accept-Language"}, cacheable: false},
		{name: "origin", vary: []string{"Origin"}, cacheable: false},
		{name: "accept-encoding-and-accept-language", vary: []string{"Accept-Encoding, Accept-Language"}, cacheable: false},
		{name: "wildcard", vary: []string{"*"}, cacheable: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hdr := http.Header{}
			for _, v := range tc.vary {
				hdr.Add("Vary", v)
			}
			got := DefaultCacheableResponse(&http.Response{StatusCode: http.StatusOK, Header: hdr})
			if got != tc.cacheable {
				t.Fatalf("DefaultCacheableResponse(Vary=%v) = %v, want %v", tc.vary, got, tc.cacheable)
			}
		})
	}
}
