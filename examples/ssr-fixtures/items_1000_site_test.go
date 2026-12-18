package ssrfixtures_test

import (
	"bytes"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr"
)

const (
	items1000SiteOrigin = "https://items.example"
	items1000SitePath   = "/items"
	items1000SiteTTL    = 10 * time.Second
	items1000SiteSWR    = 2 * time.Minute
)

type items1000SiteAPI struct {
	mu           sync.RWMutex
	raw          []byte
	calls        atomic.Int64
	firstStarted chan struct{}
	releaseFirst chan struct{}
	firstOnce    sync.Once
}

func newItems1000SiteAPI(raw []byte) *items1000SiteAPI {
	return &items1000SiteAPI{raw: bytes.Clone(raw)}
}

func (a *items1000SiteAPI) setRaw(raw []byte) {
	a.mu.Lock()
	a.raw = bytes.Clone(raw)
	a.mu.Unlock()
}

func (a *items1000SiteAPI) callCount() int64 {
	return a.calls.Load()
}

func (a *items1000SiteAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/items" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	n := a.calls.Add(1)
	if n == 1 && a.firstStarted != nil {
		a.firstOnce.Do(func() { close(a.firstStarted) })
		select {
		case <-a.releaseFirst:
		case <-r.Context().Done():
			return
		}
	}
	a.mu.RLock()
	raw := a.raw
	a.mu.RUnlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	_, _ = w.Write(raw)
}

type items1000FakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newItems1000FakeClock() *items1000FakeClock {
	return &items1000FakeClock{now: time.Unix(1_700_000_000, 0)}
}

func (c *items1000FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *items1000FakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func defaultItems1000SiteOptions(_ *http.Request) (pbssr.FetchOptions, error) {
	return pbssr.FetchOptions{}, nil
}

func items1000SiteFS(tb testing.TB) fstest.MapFS {
	tb.Helper()
	ensureBuilt(tb)
	bundle, err := os.ReadFile(items1000BundlePath)
	if err != nil {
		tb.Fatalf("read items bundle: %v", err)
	}
	return fstest.MapFS{
		"client/index.html":           {Data: []byte("<!doctype html><html><head><title>Items shell</title></head><body><div id=\"root\"></div></body></html>")},
		"server/ssr/entry-server.cjs": {Data: bundle},
		"server/ssr/pbssr-manifest.json": {Data: []byte(`{
  "version": 2,
  "kind": "ssr",
  "clientDir": "client",
  "entry": "server/ssr/entry-server.cjs",
  "global": "__PB_SSR__",
  "template": "client/index.html"
}`)},
	}
}

func newItems1000Site(tb testing.TB, handler http.Handler, cache *pbssr.CacheConfig, options func(*http.Request) (pbssr.FetchOptions, error)) *pbssr.Site {
	tb.Helper()
	if options == nil {
		options = defaultItems1000SiteOptions
	}
	if cache != nil && cache.Allow == nil {
		cache.Allow = func(req *http.Request) bool { return req.URL.Path == items1000SitePath }
	}
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicFS: items1000SiteFS(tb),
		Origin:   items1000SiteOrigin,
		Handler:  handler,
		Cache:    cache,
		Renderer: pbssr.Config{
			Runtime: runtime.Config{
				RenderTimeout:  10 * time.Second,
				Execution:      runtime.PoolConfig{MaxIdle: 4, Warmup: 1},
				MaxConcurrent:  4,
				AcquireTimeout: 5 * time.Second,
			},
			Fetch: fetch.Config{
				AllowFetch: allowFixtureRoutes(items1000Route),
			},
		},
		Options: options,
	})
	if err != nil {
		tb.Fatalf("NewSite(items): %v", err)
	}
	tb.Cleanup(func() { _ = site.Close() })
	return site
}

func items1000SiteRequest(path string) *http.Request {
	return httptest.NewRequest(http.MethodGet, path, nil)
}

func serveItems1000Site(tb testing.TB, site *pbssr.Site, req *http.Request) (int, []byte, http.Header) {
	tb.Helper()
	rec := httptest.NewRecorder()
	site.ServeHTTP(rec, req)
	body := rec.Body.Bytes()
	if rec.Code != http.StatusOK {
		tb.Fatalf("GET %s status = %d, want 200 (body=%q)", req.URL.RequestURI(), rec.Code, body)
	}
	return rec.Code, bytes.Clone(body), rec.Header().Clone()
}

func warmItems1000Site(tb testing.TB, site *pbssr.Site) []byte {
	tb.Helper()
	_, body, _ := serveItems1000Site(tb, site, items1000SiteRequest(items1000SitePath))
	if got := strings.Count(string(body), "data-item-id="); got != items1000Count {
		tb.Fatalf("warmed site rendered items = %d, want %d", got, items1000Count)
	}
	stats := site.Cache().Stats()
	if stats.Misses != 1 || stats.Entries != 1 || stats.Bytes != int64(len(body)) {
		tb.Fatalf("warm site cache stats = %+v, want misses=1 entries=1 bytes=%d", stats, len(body))
	}
	return body
}

func items1000SiteCacheKey(tb testing.TB, site *pbssr.Site, req *http.Request) string {
	tb.Helper()
	opts := pbssr.FetchOptions{}
	prepared, err := site.PreparePageOptions(req, opts)
	if err != nil {
		tb.Fatalf("PreparePageOptions: %v", err)
	}
	key, ok := site.Cache().Key(req, prepared)
	if !ok {
		tb.Fatalf("site page request was not cacheable: %s", req.URL.RequestURI())
	}
	return key
}

func TestItems1000SiteCachedLifecycle(t *testing.T) {
	payloadRaw := mustMarshalProfilePayload(t, buildProfilePayload(items1000Count))
	api := newItems1000SiteAPI(payloadRaw)
	clock := newItems1000FakeClock()
	site := newItems1000Site(t, api, &pbssr.CacheConfig{
		TTL: items1000SiteTTL,
		Now: clock.Now,
	}, nil)

	firstBody := warmItems1000Site(t, site)
	if got := api.callCount(); got != 1 {
		t.Fatalf("API calls after initial miss = %d, want 1", got)
	}

	_, hitBody, hitHeaders := serveItems1000Site(t, site, items1000SiteRequest(items1000SitePath))
	if !bytes.Equal(hitBody, firstBody) {
		t.Fatalf("cache hit body differs from rendered body")
	}
	if got := hitHeaders.Get("Content-Type"); !strings.Contains(got, "text/html") {
		t.Fatalf("cache hit Content-Type = %q, want text/html", got)
	}
	if got := api.callCount(); got != 1 {
		t.Fatalf("API calls after cache hit = %d, want 1", got)
	}
	stats := site.Cache().Stats()
	if stats.Hits != 1 || stats.Misses != 1 || stats.Entries != 1 || stats.Bytes != int64(len(firstBody)) {
		t.Fatalf("cache stats after hit = %+v", stats)
	}

	// Data change hook: invalidate the prepared Site cache key so the next
	// request renders fresh content.
	nextPayload := buildProfilePayload(items1000Count)
	nextPayload.GeneratedAt = "2026-12-15T00:00:01.000Z"
	nextRaw := mustMarshalProfilePayload(t, nextPayload)
	api.setRaw(nextRaw)
	req := items1000SiteRequest(items1000SitePath)
	key := items1000SiteCacheKey(t, site, req)
	if err := site.Cache().Invalidate(t.Context(), key); err != nil {
		t.Fatal(err)
	}

	_, refreshed, _ := serveItems1000Site(t, site, items1000SiteRequest(items1000SitePath))
	if !strings.Contains(string(refreshed), `data-generated-at="2026-12-15T00:00:01.000Z"`) {
		t.Fatalf("invalidated page did not pick up updated payload")
	}
	if got := api.callCount(); got != 2 {
		t.Fatalf("API calls after invalidation = %d, want 2", got)
	}
	stats = site.Cache().Stats()
	if stats.Hits != 1 || stats.Misses != 2 || stats.Entries != 1 {
		t.Fatalf("cache stats after invalidation refresh = %+v", stats)
	}

	// The refreshed entry is cacheable again.
	_, cachedAgain, _ := serveItems1000Site(t, site, items1000SiteRequest(items1000SitePath))
	if !bytes.Equal(cachedAgain, refreshed) {
		t.Fatalf("cached response after invalidation mismatch")
	}
	if got := api.callCount(); got != 2 {
		t.Fatalf("API calls after refreshed hit = %d, want 2", got)
	}
	stats = site.Cache().Stats()
	if stats.Hits != 2 {
		t.Fatalf("cache hits after refreshed hit = %d, want 2", stats.Hits)
	}
}

func TestItems1000SiteCachePrivacyAndBypass(t *testing.T) {
	payloadRaw := mustMarshalProfilePayload(t, buildProfilePayload(items1000Count))
	api := newItems1000SiteAPI(payloadRaw)
	site := newItems1000Site(t, api, &pbssr.CacheConfig{TTL: time.Hour}, nil)
	warmItems1000Site(t, site)

	// A credential-bearing request is private by mandatory policy: it bypasses
	// the shared cache and receives private, no-store response headers.
	privateReq := items1000SiteRequest(items1000SitePath)
	privateReq.Header.Set("Cookie", "session=secret")
	privateRec := httptest.NewRecorder()
	site.ServeHTTP(privateRec, privateReq)
	if privateRec.Code != http.StatusOK {
		t.Fatalf("private request status = %d, want 200", privateRec.Code)
	}
	if got := privateRec.Header().Get("Cache-Control"); !strings.Contains(got, "private") || !strings.Contains(got, "no-store") {
		t.Fatalf("private response Cache-Control = %q, want private, no-store", got)
	}
	if got := api.callCount(); got != 2 {
		t.Fatalf("API calls after private bypass = %d, want 2", got)
	}
	stats := site.Cache().Stats()
	if stats.Bypasses != 1 || stats.Hits != 0 || stats.Misses != 1 || stats.Entries != 1 {
		t.Fatalf("cache stats after private bypass = %+v", stats)
	}

	// A later public request still uses the cached public entry.
	_, publicBody, _ := serveItems1000Site(t, site, items1000SiteRequest(items1000SitePath))
	if got := strings.Count(string(publicBody), "data-item-id="); got != items1000Count {
		t.Fatalf("public items after private bypass = %d, want %d", got, items1000Count)
	}
	if got := api.callCount(); got != 2 {
		t.Fatalf("API calls after public cached request = %d, want 2", got)
	}
	stats = site.Cache().Stats()
	if stats.Hits != 1 || stats.Bypasses != 1 {
		t.Fatalf("cache stats after public cached request = %+v", stats)
	}
}

func TestItems1000SiteCacheCoalescesConcurrentMisses(t *testing.T) {
	payloadRaw := mustMarshalProfilePayload(t, buildProfilePayload(items1000Count))
	api := newItems1000SiteAPI(payloadRaw)
	api.firstStarted = make(chan struct{})
	api.releaseFirst = make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(api.releaseFirst) }) }
	t.Cleanup(release)

	const workers = 4
	optionsEntered := make(chan struct{}, workers)
	site := newItems1000Site(t, api, &pbssr.CacheConfig{TTL: time.Hour}, func(r *http.Request) (pbssr.FetchOptions, error) {
		optionsEntered <- struct{}{}
		return defaultItems1000SiteOptions(r)
	})

	type result struct {
		status int
		body   []byte
	}
	results := make(chan result, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			site.ServeHTTP(rec, items1000SiteRequest(items1000SitePath))
			results <- result{status: rec.Code, body: rec.Body.Bytes()}
		}()
	}
	for i := 0; i < workers; i++ {
		select {
		case <-optionsEntered:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for request %d to enter Site options", i)
		}
	}
	select {
	case <-api.firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for first render to reach API")
	}
	// Let the other waiters reach the cache inflight lookup while the first
	// render is held open in the API handler.
	time.Sleep(50 * time.Millisecond)
	release()
	wg.Wait()
	close(results)

	var first []byte
	for res := range results {
		if res.status != http.StatusOK {
			t.Fatalf("coalesced request status = %d, want 200", res.status)
		}
		if first == nil {
			first = res.body
			continue
		}
		if !bytes.Equal(res.body, first) {
			t.Fatalf("coalesced response body mismatch")
		}
	}
	if got := api.callCount(); got != 1 {
		t.Fatalf("API calls for coalesced misses = %d, want 1", got)
	}
	stats := site.Cache().Stats()
	if stats.Misses != 1 || stats.Coalesced != workers-1 || stats.Hits != 0 || stats.Entries != 1 {
		t.Fatalf("cache stats for coalesced misses = %+v, want misses=1 coalesced=%d hits=0 entries=1", stats, workers-1)
	}
}

func TestItems1000SiteCacheStaleWhileRevalidate(t *testing.T) {
	firstPayload := buildProfilePayload(items1000Count)
	firstRaw := mustMarshalProfilePayload(t, firstPayload)
	api := newItems1000SiteAPI(firstRaw)
	clock := newItems1000FakeClock()
	site := newItems1000Site(t, api, &pbssr.CacheConfig{
		TTL:                  items1000SiteTTL,
		StaleWhileRevalidate: items1000SiteSWR,
		Now:                  clock.Now,
	}, nil)

	firstBody := warmItems1000Site(t, site)
	if !bytes.Contains(firstBody, []byte(`data-generated-at="2026-12-15T00:00:00.000Z"`)) {
		t.Fatalf("initial site page missing first generated timestamp")
	}

	secondPayload := buildProfilePayload(items1000Count)
	secondPayload.GeneratedAt = "2026-12-15T00:00:01.000Z"
	api.setRaw(mustMarshalProfilePayload(t, secondPayload))
	clock.Advance(items1000SiteTTL + time.Second)

	_, staleBody, _ := serveItems1000Site(t, site, items1000SiteRequest(items1000SitePath))
	if !bytes.Contains(staleBody, []byte(`data-generated-at="2026-12-15T00:00:00.000Z"`)) {
		t.Fatalf("stale request did not serve the previous cached body")
	}
	stats := site.Cache().Stats()
	if stats.StaleHits != 1 || stats.Misses != 1 || stats.Entries != 1 {
		t.Fatalf("cache stats after stale hit = %+v, want stale_hits=1 misses=1 entries=1", stats)
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		_, body, _ := serveItems1000Site(t, site, items1000SiteRequest(items1000SitePath))
		if bytes.Contains(body, []byte(`data-generated-at="2026-12-15T00:00:01.000Z"`)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for stale-while-revalidate refresh; stats=%+v calls=%d", site.Cache().Stats(), api.callCount())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := api.callCount(); got != 2 {
		t.Fatalf("API calls after SWR refresh = %d, want 2", got)
	}
	stats = site.Cache().Stats()
	if stats.Hits == 0 || stats.StaleHits == 0 || stats.Misses != 1 || stats.Entries != 1 {
		t.Fatalf("cache stats after SWR refresh = %+v", stats)
	}
}

type items1000BenchWriter struct {
	header http.Header
	status int
	bytes  int64
}

func (w *items1000BenchWriter) Header() http.Header { return w.header }
func (w *items1000BenchWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *items1000BenchWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.bytes += int64(len(p))
	return len(p), nil
}

func BenchmarkItems1000SiteCachedHit(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	site := newItems1000Site(b, newItems1000Handler(payloadRaw), &pbssr.CacheConfig{TTL: time.Hour}, nil)
	pageLen := len(warmItems1000Site(b, site))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := &items1000BenchWriter{header: make(http.Header, 8)}
		site.ServeHTTP(w, items1000SiteRequest(items1000SitePath))
		if w.status != http.StatusOK || w.bytes != int64(pageLen) {
			b.Fatalf("site cached hit: status=%d bytes=%d want=%d", w.status, w.bytes, pageLen)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(len(payloadRaw)), "json-B")
	b.ReportMetric(float64(pageLen), "page-B")
}

func BenchmarkItems1000SiteCachedHitRecorded(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	site := newItems1000Site(b, newItems1000Handler(payloadRaw), &pbssr.CacheConfig{TTL: time.Hour}, nil)
	pageLen := len(warmItems1000Site(b, site))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		site.ServeHTTP(rec, items1000SiteRequest(items1000SitePath))
		if rec.Code != http.StatusOK || rec.Body.Len() != pageLen {
			b.Fatalf("recorded site cached hit: status=%d bytes=%d want=%d", rec.Code, rec.Body.Len(), pageLen)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(len(payloadRaw)), "json-B")
	b.ReportMetric(float64(pageLen), "page-B")
}

func BenchmarkItems1000SiteCachedHitParallel(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	site := newItems1000Site(b, newItems1000Handler(payloadRaw), &pbssr.CacheConfig{TTL: time.Hour}, nil)
	pageLen := len(warmItems1000Site(b, site))

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			w := &items1000BenchWriter{header: make(http.Header, 8)}
			site.ServeHTTP(w, items1000SiteRequest(items1000SitePath))
			if w.status != http.StatusOK || w.bytes != int64(pageLen) {
				b.Errorf("parallel site cached hit: status=%d bytes=%d want=%d", w.status, w.bytes, pageLen)
				return
			}
		}
	})
	b.StopTimer()
	b.ReportMetric(float64(len(payloadRaw)), "json-B")
	b.ReportMetric(float64(pageLen), "page-B")
}

// TestProfileItems1000SiteCache reports actual Site cached-path latency,
// throughput, and hit ratio through net/http ResponseWriters. Enable it with
// PBSSR_PROFILE_ITEMS=1 (the profiling script runs all TestProfileItems1000*
// tests).
func TestProfileItems1000SiteCache(t *testing.T) {
	if os.Getenv("PBSSR_PROFILE_ITEMS") != "1" {
		t.Skip("set PBSSR_PROFILE_ITEMS=1 or run scripts/profile-1000-items.sh")
	}
	ensureBuilt(t)
	iterations := envInt("PBSSR_PROFILE_ITERS", 20)
	payloadRaw := mustMarshalProfilePayload(t, buildProfilePayload(items1000Count))
	site := newItems1000Site(t, newItems1000Handler(payloadRaw), &pbssr.CacheConfig{TTL: time.Hour}, nil)
	pageLen := len(warmItems1000Site(t, site))

	discardSamples := make([]float64, 0, iterations)
	recordedSamples := make([]float64, 0, iterations)
	for i := 0; i < iterations; i++ {
		start := time.Now()
		w := &items1000BenchWriter{header: make(http.Header, 8)}
		site.ServeHTTP(w, items1000SiteRequest(items1000SitePath))
		elapsed := time.Since(start)
		if w.status != http.StatusOK || w.bytes != int64(pageLen) {
			t.Fatalf("site discard hit: status=%d bytes=%d want=%d", w.status, w.bytes, pageLen)
		}
		discardSamples = append(discardSamples, float64(elapsed.Nanoseconds())/1e6)

		start = time.Now()
		rec := httptest.NewRecorder()
		site.ServeHTTP(rec, items1000SiteRequest(items1000SitePath))
		elapsed = time.Since(start)
		if rec.Code != http.StatusOK || rec.Body.Len() != pageLen {
			t.Fatalf("site recorded hit: status=%d bytes=%d want=%d", rec.Code, rec.Body.Len(), pageLen)
		}
		recordedSamples = append(recordedSamples, float64(elapsed.Nanoseconds())/1e6)
	}
	discardWall := summarizeDurations(discardSamples)
	recordedWall := summarizeDurations(recordedSamples)
	stats := site.Cache().Stats()

	t.Logf("site-cache-hit: page=%dB iterations=%d discard-p50=%.4fms discard-p95=%.4fms recorded-p50=%.4fms recorded-p95=%.4fms hits=%d misses=%d entries=%d bytes=%d",
		pageLen, iterations,
		discardWall.P50, discardWall.P95, recordedWall.P50, recordedWall.P95,
		stats.Hits, stats.Misses, stats.Entries, stats.Bytes)
	t.Logf("site-cache-hit discard wall (ms): %+v", discardWall)
	t.Logf("site-cache-hit recorded wall (ms): %+v", recordedWall)
}
