package pbssr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

type cacheProbe struct {
	apps      atomic.Int64
	renders   atomic.Int64
	keyCalls  atomic.Int64
	keyMu     sync.Mutex
	keyRaw    string
	keyHeader []string
}

func (p *cacheProbe) module() runtime.Module {
	return runtime.ModuleFunc(func(v *runtime.VM) error {
		vm := v.Goja()
		if err := vm.Set("__countApp", func() goja.Value {
			p.apps.Add(1)
			return goja.Undefined()
		}); err != nil {
			return err
		}
		return vm.Set("__countRender", func() goja.Value {
			p.renders.Add(1)
			return goja.Undefined()
		})
	})
}

func newCacheProbeRenderer(t *testing.T, bundle string, probe *cacheProbe, opts ...func(*Config)) *Renderer {
	t.Helper()
	cfg := Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(bundle)).WithDevReload(),
		},
	}
	if probe != nil {
		cfg.Runtime.Modules = append(cfg.Runtime.Modules, probe.module())
	}
	for _, mutate := range opts {
		mutate(&cfg)
	}
	r := New(cfg)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestCacheHitBypassesVMAndAppConstruction(t *testing.T) {
	const bundle = `
function createApp(ctx) {
  __countApp();
  return {
    store: new Map([["seed", ctx.seed]]),
    router: { path: "/page" },
    query: { key: ctx.seed },
  };
}
globalThis.__PB_SSR__ = {
  async fetch(req, ctx) {
    __countRender();
    const app = createApp(ctx);
    return new Response(JSON.stringify({
      seed: app.store.get("seed"),
      path: app.router.path,
      query: app.query.key,
    }), {
      headers: { "content-type": "application/json", "cache-control": "public, max-age=60" },
    });
  },
};`
	for _, tc := range []struct {
		name      string
		isolation IsolationPolicy
		warm      bool
	}{
		{name: "audited pooled", isolation: IsolationAllowPooled, warm: true},
		{name: "fresh default", isolation: IsolationFresh, warm: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &cacheProbe{}
			r := newCacheProbeRenderer(t, bundle, probe)
			if tc.warm {
				if err := r.Warmup(context.Background(), 1); err != nil {
					t.Fatalf("warmup: %v", err)
				}
			}
			cache := NewResponseCache(r, CacheConfig{TTL: time.Minute})
			t.Cleanup(func() { _ = cache.Close() })
			opts := FetchOptions{
				Policy:          RenderPolicy{Visibility: Public, Isolation: tc.isolation, Cache: CachePolicyAuto},
				Context:         map[string]string{"seed": "public-seed"},
				ContextIsPublic: true,
				CachePartition:  "public",
			}
			beforeMiss := r.Stats()
			miss, status, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.test/page", nil), opts)
			if err != nil || status != CacheMiss {
				t.Fatalf("miss = %s err=%v", status, err)
			}
			missBody := readBodyString(t, miss)
			var missResult map[string]string
			if err := json.Unmarshal([]byte(missBody), &missResult); err != nil || missResult["seed"] != "public-seed" {
				t.Fatalf("miss body = %q err=%v", missBody, err)
			}
			afterMiss := r.Stats()
			if afterMiss.TotalRenders-beforeMiss.TotalRenders != 1 {
				t.Fatalf("miss renders = %d, want 1", afterMiss.TotalRenders-beforeMiss.TotalRenders)
			}
			if tc.isolation == IsolationFresh && afterMiss.IdleVMs != 0 {
				t.Fatalf("fresh miss pooled VM: %+v", afterMiss)
			}
			if tc.isolation == IsolationAllowPooled && afterMiss.IdleVMs != 1 {
				t.Fatalf("pooled miss did not reuse/idle VM: %+v", afterMiss)
			}
			if probe.apps.Load() != 1 || probe.renders.Load() != 1 {
				t.Fatalf("miss construction apps=%d renders=%d", probe.apps.Load(), probe.renders.Load())
			}

			hit, status, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.test/page", nil), opts)
			if err != nil || status != CacheHit {
				t.Fatalf("hit = %s err=%v", status, err)
			}
			if body := readBodyString(t, hit); body != missBody {
				t.Fatalf("hit body %q != miss %q", body, missBody)
			}
			afterHit := r.Stats()
			if afterHit.VMCreations != afterMiss.VMCreations || afterHit.TotalRenders != afterMiss.TotalRenders ||
				afterHit.IdleVMs != afterMiss.IdleVMs || probe.apps.Load() != 1 || probe.renders.Load() != 1 {
				t.Fatalf("cache hit acquired VM or app construction: before=%+v after=%+v apps=%d renders=%d",
					afterMiss, afterHit, probe.apps.Load(), probe.renders.Load())
			}
			if stats := cache.Stats(); stats.Hits != 1 || stats.Misses != 1 || stats.Entries != 1 {
				t.Fatalf("cache stats = %+v", stats)
			}
		})
	}
}

func TestCachePreparedInputSnapshotSharedAcrossKeyRenderAndSWR(t *testing.T) {
	t.Run("miss mutation cannot race key or render", func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		var renders atomic.Int32
		probe := &cacheProbe{}
		r := newCacheProbeRenderer(t, `
globalThis.__PB_SSR__ = {
  async fetch(req, ctx) {
    __countRender();
    pause();
    return new Response(JSON.stringify(ctx), {
      headers: { "content-type": "application/json", "cache-control": "public, max-age=60" },
    });
  },
};`, probe, func(cfg *Config) {
			cfg.Runtime.OnInitVM = func(vm *goja.Runtime) error {
				return vm.Set("pause", func() {
					if renders.Add(1) == 1 {
						close(started)
						<-release
					}
				})
			}
		})
		keyFunc := func(req *http.Request, opts FetchOptions) (string, bool) {
			probe.keyCalls.Add(1)
			raw, ok := opts.Context.(json.RawMessage)
			if !ok {
				return "", false
			}
			probe.keyMu.Lock()
			probe.keyRaw = string(raw)
			probe.keyHeader = append([]string(nil), opts.RequestHeaders.Values("X-Test")...)
			probe.keyMu.Unlock()
			var decoded struct {
				Label  string `json:"label"`
				Nested struct {
					Value string `json:"value"`
				} `json:"nested"`
			}
			if err := json.Unmarshal(raw, &decoded); err != nil {
				return "", false
			}
			// Host callbacks receive defensive copies; mutating them must not
			// change the rendering or SWR refresh snapshot.
			for i := range raw {
				raw[i] = 'x'
			}
			for key := range opts.RequestHeaders {
				delete(opts.RequestHeaders, key)
			}
			return decoded.Label + "|" + decoded.Nested.Value, true
		}
		cache := NewResponseCache(r, CacheConfig{TTL: time.Minute, KeyFunc: keyFunc})
		t.Cleanup(func() { _ = cache.Close() })

		data := map[string]any{
			"label":  "original",
			"nested": map[string]string{"value": "v1"},
		}
		opts := FetchOptions{
			Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled},
			Context:         data,
			ContextIsPublic: true,
			CachePartition:  "snap",
		}
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		type fetchResult struct {
			res    *http.Response
			status CacheStatus
			err    error
		}
		done := make(chan fetchResult, 1)
		go func() {
			res, status, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.test/snap", nil), opts)
			done <- fetchResult{res, status, err}
		}()
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("render did not start")
		}
		// Mutate the caller-owned context after the request entered rendering.
		// The prepared snapshot must already be isolated.
		data["label"] = "mutated"
		data["nested"].(map[string]string)["value"] = "mutated-nested"
		data["new"] = "late"
		unblock()
		got := <-done
		if got.err != nil || got.status != CacheMiss {
			t.Fatalf("fetch = %s err=%v", got.status, got.err)
		}
		body := readBodyString(t, got.res)
		var decoded struct {
			Label  string `json:"label"`
			Nested struct {
				Value string `json:"value"`
			} `json:"nested"`
			New string `json:"new"`
		}
		if err := json.Unmarshal([]byte(body), &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.Label != "original" || decoded.Nested.Value != "v1" || decoded.New != "" {
			t.Fatalf("render saw mutated context: %s", body)
		}
		probe.keyMu.Lock()
		keyRaw := probe.keyRaw
		probe.keyMu.Unlock()
		if !strings.Contains(keyRaw, `"original"`) || strings.Contains(keyRaw, "mutated") {
			t.Fatalf("key callback snapshot = %s", keyRaw)
		}
		if probe.keyCalls.Load() != 1 {
			t.Fatalf("key calls = %d, want 1", probe.keyCalls.Load())
		}
	})

	t.Run("stale SWR refresh uses snapshot taken before stale return", func(t *testing.T) {
		refreshStarted, releaseRefresh := make(chan struct{}), make(chan struct{})
		var clock atomic.Int64
		var renders atomic.Int32
		probe := &cacheProbe{}
		r := newCacheProbeRenderer(t, `
globalThis.__PB_SSR__ = {
  async fetch(req, ctx) {
    __countRender();
    pause();
    return new Response(JSON.stringify({ label: ctx.label, nested: ctx.nested.value }), {
      headers: { "content-type": "application/json", "cache-control": "public, max-age=60" },
    });
  },
};`, probe, func(cfg *Config) {
			cfg.Runtime.OnInitVM = func(vm *goja.Runtime) error {
				return vm.Set("pause", func() {
					if renders.Add(1) == 2 {
						close(refreshStarted)
						<-releaseRefresh
					}
				})
			}
		})
		keyFunc := func(req *http.Request, opts FetchOptions) (string, bool) {
			probe.keyCalls.Add(1)
			raw, ok := opts.Context.(json.RawMessage)
			if !ok {
				return "", false
			}
			probe.keyMu.Lock()
			probe.keyRaw = string(raw)
			probe.keyMu.Unlock()
			var decoded struct {
				Label string `json:"label"`
			}
			if err := json.Unmarshal(raw, &decoded); err != nil {
				return "", false
			}
			return decoded.Label, true
		}
		cache := NewResponseCache(r, CacheConfig{
			TTL:                  time.Second,
			StaleWhileRevalidate: time.Minute,
			Now:                  func() time.Time { return time.Unix(clock.Load(), 0) },
			KeyFunc:              keyFunc,
		})
		t.Cleanup(func() { _ = cache.Close() })
		unblock := sync.OnceFunc(func() { close(releaseRefresh) })
		defer unblock()

		data := map[string]any{"label": "public", "nested": map[string]string{"value": "before"}}
		opts := FetchOptions{
			Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled},
			Context:         data,
			ContextIsPublic: true,
			CachePartition:  "page",
		}
		check := func(want CacheStatus, wantBody string) {
			t.Helper()
			res, status, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.test/swr", nil), opts)
			if err != nil {
				t.Fatal(err)
			}
			if body := readBodyString(t, res); status != want || body != wantBody {
				t.Fatalf("status=%s body=%q, want %s %q", status, body, want, wantBody)
			}
		}
		check(CacheMiss, `{"label":"public","nested":"before"}`)
		clock.Store(1)
		check(CacheStale, `{"label":"public","nested":"before"}`)
		select {
		case <-refreshStarted:
		case <-time.After(time.Second):
			t.Fatal("SWR refresh did not start")
		}
		// Mutate caller-only maps after the stale response has already returned.
		data["label"] = "mutated-after-return"
		data["nested"].(map[string]string)["value"] = "mutated"
		unblock()
		cache.bgWg.Wait()
		data["label"] = "public"
		data["nested"].(map[string]string)["value"] = "before"
		check(CacheHit, `{"label":"public","nested":"before"}`)
		if probe.renders.Load() != 2 {
			t.Fatalf("renders = %d, want initial + one refresh", probe.renders.Load())
		}
		probe.keyMu.Lock()
		keyRaw := probe.keyRaw
		probe.keyMu.Unlock()
		if strings.Contains(keyRaw, "mutated") || !strings.Contains(keyRaw, `"before"`) {
			t.Fatalf("SWR key snapshot = %s", keyRaw)
		}
	})
}

func TestCacheInvalidContextFailsClosedBeforeVMOrCache(t *testing.T) {
	probe := &cacheProbe{}
	r := newCacheProbeRenderer(t, `
globalThis.__PB_SSR__ = {
  fetch(req, ctx) {
    __countRender();
    return new Response("rendered", {
      headers: { "content-type": "text/html", "cache-control": "public, max-age=60" },
    });
  },
};`, probe)
	cache := NewResponseCache(r, CacheConfig{TTL: time.Minute})
	t.Cleanup(func() { _ = cache.Close() })
	cycle := map[string]any{}
	cycle["self"] = cycle
	invalid := []struct {
		name    string
		context any
		large   bool
	}{
		{name: "channel", context: make(chan int)},
		{name: "func", context: func() {}},
		{name: "nan", context: math.NaN()},
		{name: "complex", context: complex(1, 2)},
		{name: "cycle", context: cycle},
		{name: "oversized", context: strings.Repeat("x", int(maxRequestContextBytes)+1), large: true},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			probe = &cacheProbe{}
			r = newCacheProbeRenderer(t, `
globalThis.__PB_SSR__ = {
  fetch(req, ctx) {
    __countRender();
    return new Response("rendered", {
      headers: { "content-type": "text/html", "cache-control": "public, max-age=60" },
    });
  },
};`, probe)
			cache = NewResponseCache(r, CacheConfig{TTL: time.Minute})
			t.Cleanup(func() { _ = cache.Close() })
			opts := FetchOptions{
				Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled, Cache: CachePolicyAuto},
				Context:         tc.context,
				ContextIsPublic: true,
				CachePartition:  "secret-partition",
			}
			checkErr := func(err error) {
				t.Helper()
				if err == nil {
					t.Fatal("expected fail-closed error")
				}
				if tc.large && !errors.Is(err, ErrRequestContextTooLarge) {
					t.Fatalf("error = %v, want ErrRequestContextTooLarge", err)
				}
			}
			_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "https://example.test/invalid", nil), opts)
			checkErr(err)
			rw := httptest.NewRecorder()
			err = r.ServeFetch(rw, httptest.NewRequest(http.MethodGet, "https://example.test/invalid", nil), opts)
			checkErr(err)
			if rw.Header().Get("Cache-Control") != privateCacheControl {
				t.Fatalf("ServeFetch headers = %v, want private", rw.Header())
			}
			_, _, err = cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.test/invalid", nil), opts)
			checkErr(err)
			if _, ok := cache.Key(httptest.NewRequest(http.MethodGet, "https://example.test/invalid", nil), opts); ok {
				t.Fatal("cache.Key accepted invalid context")
			}
			if _, ok := DefaultCacheKey(httptest.NewRequest(http.MethodGet, "https://example.test/invalid", nil), opts); ok {
				t.Fatal("DefaultCacheKey accepted invalid context")
			}
			rec := httptest.NewRecorder()
			Handler(r, HandlerOptions{Options: func(*http.Request) (FetchOptions, error) { return opts, nil }, Cache: cache}).
				ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://example.test/invalid", nil))
			if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "rendered") ||
				rec.Header().Get("Cache-Control") != privateCacheControl {
				t.Fatalf("Handler fail-closed response = %d %v %q", rec.Code, rec.Header(), rec.Body.String())
			}
			if stats := r.Stats(); stats.VMCreations != 0 || stats.TotalRenders != 0 || stats.IdleVMs != 0 {
				t.Fatalf("invalid context acquired VM: %+v", stats)
			}
			if stats := cache.Stats(); stats.Misses != 0 || stats.Hits != 0 || stats.Entries != 0 || stats.Bypasses != 0 {
				t.Fatalf("invalid context touched cache: %+v", stats)
			}
			if probe.apps.Load() != 0 || probe.renders.Load() != 0 {
				t.Fatalf("invalid context rendered: apps=%d renders=%d", probe.apps.Load(), probe.renders.Load())
			}
		})
	}
}

type cacheBackend struct {
	mu sync.Mutex
	v  string
}

func (b *cacheBackend) get() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.v
}

func (b *cacheBackend) set(v string) {
	b.mu.Lock()
	b.v = v
	b.mu.Unlock()
}

func TestCacheVariantsInvalidationConcurrencyAndSWR(t *testing.T) {
	const bundle = `
function createApp(ctx) {
  __countApp();
  return { query: { locale: ctx.locale }, router: { path: "/page" } };
}
globalThis.__PB_SSR__ = {
  async fetch(req, ctx) {
    __countRender();
    const app = createApp(ctx);
    const url = new URL(req.url);
    const sub = await globalThis.fetch("/backend?path=" + encodeURIComponent(url.pathname));
    const data = await sub.json();
    return new Response(JSON.stringify({
      locale: app.query.locale,
      router: app.router.path,
      backend: data.value,
      path: url.pathname,
    }), {
      headers: { "content-type": "application/json", "cache-control": "public, max-age=60" },
    });
  },
};`
	backend := &cacheBackend{v: "v1"}
	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = fmt.Fprintf(w, `{"value":%q}`, backend.get())
	})
	probe := &cacheProbe{}
	r := newCacheProbeRenderer(t, bundle, probe, func(cfg *Config) {
		cfg.Fetch = fetch.Config{
			Handler:    handler,
			AllowFetch: func(req *http.Request) bool { return req.URL.Path == "/backend" },
		}
	})
	cache := NewResponseCache(r, CacheConfig{TTL: time.Hour})
	t.Cleanup(func() { _ = cache.Close() })

	type result struct {
		Locale  string `json:"locale"`
		Router  string `json:"router"`
		Backend string `json:"backend"`
		Path    string `json:"path"`
	}
	fetchVariant := func(path, locale string, want CacheStatus, wantBackend string) result {
		t.Helper()
		opts := FetchOptions{
			Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled, Cache: CachePolicyAuto},
			Context:         map[string]string{"locale": locale},
			ContextIsPublic: true,
			CachePartition:  locale,
		}
		res, status, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.test"+path, nil), opts)
		if err != nil {
			t.Fatalf("fetch %s %s: %v", path, locale, err)
		}
		if status != want {
			t.Fatalf("fetch %s %s status = %s, want %s", path, locale, status, want)
		}
		var out result
		if err := json.Unmarshal([]byte(readBodyString(t, res)), &out); err != nil {
			t.Fatal(err)
		}
		if out.Locale != locale || out.Backend != wantBackend {
			t.Fatalf("fetch %s %s = %+v, want locale %s backend %s", path, locale, out, locale, wantBackend)
		}
		return out
	}

	fetchVariant("/page", "en", CacheMiss, "v1")
	fetchVariant("/page", "fr", CacheMiss, "v1")
	afterMisses := r.Stats()
	fetchVariant("/page", "en", CacheHit, "v1")
	fetchVariant("/page", "fr", CacheHit, "v1")
	if st := r.Stats(); st.TotalRenders != afterMisses.TotalRenders || st.VMCreations != afterMisses.VMCreations {
		t.Fatalf("cache hit acquired VM: %+v -> %+v", afterMisses, st)
	}
	if probe.apps.Load() != 2 || probe.renders.Load() != 2 {
		t.Fatalf("variant construction apps=%d renders=%d, want 2", probe.apps.Load(), probe.renders.Load())
	}

	// Changed backend data remains old until explicit invalidation of that variant.
	backend.set("v2")
	fetchVariant("/page", "en", CacheHit, "v1")
	fetchVariant("/page", "fr", CacheHit, "v1")
	enOpts := FetchOptions{
		Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled, Cache: CachePolicyAuto},
		Context:         map[string]string{"locale": "en"},
		ContextIsPublic: true,
		CachePartition:  "en",
	}
	key, ok := cache.Key(httptest.NewRequest(http.MethodGet, "https://example.test/page", nil), enOpts)
	if !ok {
		t.Fatal("missing en key")
	}
	cache.Invalidate(key)
	fetchVariant("/page", "en", CacheMiss, "v2")
	fetchVariant("/page", "fr", CacheHit, "v1")
	cache.InvalidatePrefix("partition=fr|")
	fetchVariant("/page", "fr", CacheMiss, "v2")

	// Concurrent misses coalesce; a canceled waiter leaves no leak and the
	// remaining callers share only the single public render.
	t.Run("coalescing cancellation", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		var renders atomic.Int32
		backend2 := &cacheBackend{v: "shared"}
		var once sync.Once
		blockingHandler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Query().Get("path") == "/slow" {
				if renders.Add(1) == 1 {
					once.Do(func() { close(entered) })
					select {
					case <-release:
					case <-req.Context().Done():
						return
					}
				}
			}
			w.Header().Set("content-type", "application/json")
			_, _ = fmt.Fprintf(w, `{"value":%q}`, backend2.get())
		})
		probe2 := &cacheProbe{}
		r2 := newCacheProbeRenderer(t, bundle, probe2, func(cfg *Config) {
			cfg.Fetch = fetch.Config{
				Handler:    blockingHandler,
				AllowFetch: func(req *http.Request) bool { return req.URL.Path == "/backend" },
			}
		})
		cache2 := NewResponseCache(r2, CacheConfig{TTL: time.Hour})
		t.Cleanup(func() { _ = cache2.Close() })
		opts := FetchOptions{
			Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled, Cache: CachePolicyAuto},
			Context:         map[string]string{"locale": "en"},
			ContextIsPublic: true,
			CachePartition:  "coalesce",
		}
		type result struct {
			res    *http.Response
			status CacheStatus
			err    error
		}
		// Start the initiating miss.
		initCh := make(chan result, 1)
		go func() {
			res, status, err := cache2.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.test/slow", nil), opts)
			initCh <- result{res, status, err}
		}()
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("miss render did not reach backend barrier")
		}
		waiterCtx, cancelWaiter := context.WithCancel(context.Background())
		canceledCh := make(chan result, 1)
		go func() {
			req := httptest.NewRequest(http.MethodGet, "https://example.test/slow", nil).WithContext(waiterCtx)
			res, status, err := cache2.FetchWithStatus(req, opts)
			canceledCh <- result{res, status, err}
		}()
		liveCh := make(chan result, 1)
		go func() {
			res, status, err := cache2.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.test/slow", nil), opts)
			liveCh <- result{res, status, err}
		}()
		// Wait until both waiters are parked on the in-flight call.
		deadline := time.Now().Add(time.Second)
		for cache2.Stats().Coalesced == 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		cancelWaiter()
		select {
		case got := <-canceledCh:
			if got.err == nil || !errors.Is(got.err, context.Canceled) {
				t.Fatalf("canceled waiter = %+v", got)
			}
		case <-time.After(time.Second):
			t.Fatal("canceled waiter did not return")
		}
		close(release)
		gotInit := <-initCh
		if gotInit.err != nil || gotInit.status != CacheMiss {
			t.Fatalf("initiator = %+v", gotInit)
		}
		initBody := readBodyString(t, gotInit.res)
		select {
		case gotLive := <-liveCh:
			if gotLive.err != nil || gotLive.status != CacheCoalesced {
				t.Fatalf("live waiter = %+v", gotLive)
			}
			if body := readBodyString(t, gotLive.res); body != initBody {
				t.Fatalf("coalesced body %q != initiator %q", body, initBody)
			}
		case <-time.After(time.Second):
			t.Fatal("live waiter did not return")
		}
		if probe2.apps.Load() != 1 || probe2.renders.Load() != 1 {
			t.Fatalf("coalesced miss constructed %d apps / %d renders", probe2.apps.Load(), probe2.renders.Load())
		}
		hit, status, err := cache2.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.test/slow", nil), opts)
		if err != nil || status != CacheHit {
			t.Fatalf("post-coalesce hit = %s %v", status, err)
		}
		if body := readBodyString(t, hit); body != initBody {
			t.Fatalf("post-coalesce hit body changed: %q", body)
		}
	})

	// TTL + SWR: stale hits return old data and one refresh publishes new data.
	t.Run("ttl and swr", func(t *testing.T) {
		var clock atomic.Int64
		enteredRefresh, releaseRefresh := make(chan struct{}), make(chan struct{})
		var refreshRenders atomic.Int32
		swrBackend := &cacheBackend{v: "old"}
		swrHandler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("content-type", "application/json")
			_, _ = fmt.Fprintf(w, `{"value":%q}`, swrBackend.get())
		})
		// Use a bundle that pauses only during SWR refresh render count 2.
		swrBundle := strings.Replace(bundle, "const app = createApp(ctx);", "const app = createApp(ctx); __swrPause();", 1)
		probe3 := &cacheProbe{}
		r3 := newCacheProbeRenderer(t, swrBundle, probe3, func(cfg *Config) {
			cfg.Fetch = fetch.Config{
				Handler:    swrHandler,
				AllowFetch: func(req *http.Request) bool { return req.URL.Path == "/backend" },
			}
			cfg.Runtime.OnInitVM = func(vm *goja.Runtime) error {
				return vm.Set("__swrPause", func() goja.Value {
					if refreshRenders.Add(1) == 2 {
						close(enteredRefresh)
						<-releaseRefresh
					}
					return goja.Undefined()
				})
			}
		})
		cache3 := NewResponseCache(r3, CacheConfig{
			TTL:                  10 * time.Second,
			StaleWhileRevalidate: time.Minute,
			Now:                  func() time.Time { return time.Unix(clock.Load(), 0) },
		})
		t.Cleanup(func() { _ = cache3.Close() })
		unblock := sync.OnceFunc(func() { close(releaseRefresh) })
		defer unblock()
		opts := FetchOptions{
			Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled, Cache: CachePolicyAuto},
			Context:         map[string]string{"locale": "en"},
			ContextIsPublic: true,
			CachePartition:  "swr",
		}
		fetch := func(want CacheStatus, wantBackend string) string {
			t.Helper()
			res, status, err := cache3.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.test/page", nil), opts)
			if err != nil {
				t.Fatal(err)
			}
			body := readBodyString(t, res)
			if status != want {
				t.Fatalf("status=%s body=%s, want %s", status, body, want)
			}
			var out result
			if err := json.Unmarshal([]byte(body), &out); err != nil {
				t.Fatal(err)
			}
			if out.Backend != wantBackend {
				t.Fatalf("backend=%s want %s body=%s", out.Backend, wantBackend, body)
			}
			return body
		}
		oldBody := fetch(CacheMiss, "old")
		clock.Store(11)
		swrBackend.set("new")
		staleBody := fetch(CacheStale, "old")
		if staleBody != oldBody {
			t.Fatalf("stale body changed before refresh: %q vs %q", staleBody, oldBody)
		}
		select {
		case <-enteredRefresh:
		case <-time.After(time.Second):
			t.Fatal("SWR refresh did not start")
		}
		// A second concurrent stale hit must not start a duplicate refresh.
		secondStale := fetch(CacheStale, "old")
		if secondStale != oldBody {
			t.Fatalf("second stale body = %q", secondStale)
		}
		unblock()
		cache3.bgWg.Wait()
		newBody := fetch(CacheHit, "new")
		if newBody == oldBody {
			t.Fatalf("refresh did not publish new backend body")
		}
		if refreshRenders.Load() != 2 || probe3.apps.Load() != 2 || probe3.renders.Load() != 2 {
			t.Fatalf("SWR refresh count renders=%d apps=%d", refreshRenders.Load(), probe3.apps.Load())
		}
	})
}

func TestCacheBuildReloadInvalidatesAndRejectsStalePublication(t *testing.T) {
	dir := t.TempDir()
	bundlePath := filepath.Join(dir, "entry.cjs")
	const v1Bundle = `
globalThis.__PB_SSR__ = {
  async fetch(req) {
    const sub = await globalThis.fetch("/gate");
    return new Response("v1:" + await sub.text(), {
      headers: { "content-type": "text/plain", "cache-control": "public, max-age=60" },
    });
  },
};`
	const v2Bundle = `
globalThis.__PB_SSR__ = {
  async fetch(req) {
    return new Response("v2", {
      headers: { "content-type": "text/plain", "cache-control": "public, max-age=60" },
    });
  },
};`
	if err := os.WriteFile(bundlePath, []byte(v1Bundle), 0o600); err != nil {
		t.Fatal(err)
	}
	gateEntered := make(chan struct{})
	gateRelease := make(chan struct{})
	var once sync.Once
	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		once.Do(func() { close(gateEntered) })
		select {
		case <-gateRelease:
			_, _ = io.WriteString(w, "gate")
		case <-req.Context().Done():
		}
	})
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFile(bundlePath).WithDevReload(),
		},
		Fetch: fetch.Config{
			Handler:    handler,
			AllowFetch: func(req *http.Request) bool { return req.URL.Path == "/gate" },
		},
	})
	t.Cleanup(func() { _ = r.Close() })
	cache := NewResponseCache(r, CacheConfig{TTL: time.Hour})
	t.Cleanup(func() { _ = cache.Close() })
	opts := FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled, Cache: CachePolicyAuto}}
	req := func() *http.Request { return httptest.NewRequest(http.MethodGet, "https://example.test/reload", nil) }
	type result struct {
		res    *http.Response
		status CacheStatus
		err    error
	}
	v1Done := make(chan result, 1)
	go func() {
		res, status, err := cache.FetchWithStatus(req(), opts)
		v1Done <- result{res, status, err}
	}()
	select {
	case <-gateEntered:
	case <-time.After(time.Second):
		t.Fatal("v1 render did not reach gate")
	}
	// Publish v2 while the v1 render is still in flight.
	if err := os.WriteFile(bundlePath, []byte(v2Bundle), 0o600); err != nil {
		t.Fatal(err)
	}
	v2Res, status, err := cache.FetchWithStatus(req(), opts)
	if err != nil || status != CacheMiss {
		t.Fatalf("v2 fetch = %s err=%v", status, err)
	}
	if body := readBodyString(t, v2Res); body != "v2" {
		t.Fatalf("v2 body = %q", body)
	}
	// Let the superseded v1 render finish; it may answer its initiator but must
	// never overwrite the new generation's cache entry.
	close(gateRelease)
	v1 := <-v1Done
	if v1.err != nil || v1.status != CacheMiss {
		t.Fatalf("v1 initiator = %+v", v1)
	}
	if body := readBodyString(t, v1.res); body != "v1:gate" {
		t.Fatalf("v1 body = %q", body)
	}
	hit, status, err := cache.FetchWithStatus(req(), opts)
	if err != nil || status != CacheHit {
		t.Fatalf("post-reload hit = %s err=%v", status, err)
	}
	if body := readBodyString(t, hit); body != "v2" {
		t.Fatalf("post-reload hit body = %q, want v2 (stale v1 published)", body)
	}
	if stats := cache.Stats(); stats.Entries != 1 {
		t.Fatalf("post-reload cache stats = %+v", stats)
	}
}

func TestCacheUnsafeResponsesNeverStoreOrShare(t *testing.T) {
	for _, tc := range []struct {
		name   string
		header http.Header
	}{
		{"vary unsupported", http.Header{"Vary": {"Accept-Language"}}},
		{"private", http.Header{"Cache-Control": {"private, max-age=60"}}},
		{"no-store", http.Header{"Cache-Control": {"no-store"}}},
		{"set-cookie", http.Header{"Set-Cookie": {"sid=secret; HttpOnly"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			var renders atomic.Int32
			bundle := `
globalThis.__PB_SSR__ = {
  async fetch(req, ctx) {
    __countRender();
    const sub = await globalThis.fetch("/backend");
    const headers = new Headers();
    sub.headers.forEach((value, key) => {
      if (key.toLowerCase() === "x-fixture") headers.set("Set-Cookie", value);
      else headers.set(key, value);
    });
    return new Response(await sub.text(), { headers });
  },
};`
			handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				n := renders.Add(1)
				if n == 1 {
					close(started)
					<-release
				} else {
					<-started
				}
				if n == 1 {
					for k, values := range tc.header {
						for _, value := range values {
							if strings.EqualFold(k, "Set-Cookie") {
								w.Header().Add("X-Fixture", value)
							} else {
								w.Header().Set(k, value)
							}
						}
					}
				}
				_, _ = fmt.Fprintf(w, "render-%d", n)
			})
			probe := &cacheProbe{}
			r := newCacheProbeRenderer(t, bundle, probe, func(cfg *Config) {
				cfg.Fetch = fetch.Config{
					Handler:    handler,
					AllowFetch: func(req *http.Request) bool { return req.URL.Path == "/backend" },
				}
			})
			cache := NewResponseCache(r, CacheConfig{TTL: time.Hour})
			t.Cleanup(func() { _ = cache.Close() })
			opts := FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled, Cache: CachePolicyAuto}}
			var wg sync.WaitGroup
			results := make([]struct {
				res    *http.Response
				status CacheStatus
				err    error
			}, 2)
			for i := range 2 {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					res, status, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.test/unsafe", nil), opts)
					results[i] = struct {
						res    *http.Response
						status CacheStatus
						err    error
					}{res, status, err}
				}(i)
			}
			select {
			case <-started:
				close(release)
			case <-time.After(time.Second):
				t.Fatal("unsafe render did not start")
			}
			wg.Wait()
			misses, bypasses := 0, 0
			bodies := map[string]bool{}
			for i, got := range results {
				if got.err != nil {
					t.Fatalf("result %d err = %v", i, got.err)
				}
				switch got.status {
				case CacheMiss:
					misses++
				case CacheBypass:
					bypasses++
				default:
					t.Fatalf("result %d status = %s, want MISS or BYPASS", i, got.status)
				}
				body := readBodyString(t, got.res)
				bodies[body] = true
				if got.status == CacheBypass && got.res.Header.Get("Set-Cookie") != "" {
					t.Fatalf("bypass waiter received Set-Cookie: %v", got.res.Header)
				}
			}
			if misses != 1 || bypasses != 1 || len(bodies) != 2 {
				t.Fatalf("unsafe results misses=%d bypasses=%d bodies=%v", misses, bypasses, bodies)
			}
			if stats := cache.Stats(); stats.Entries != 0 || stats.Hits != 0 || stats.Misses != 1 || stats.Bypasses != 1 {
				t.Fatalf("unsafe response cache stats = %+v", stats)
			}
			if probe.apps.Load() != 0 || probe.renders.Load() != 2 {
				t.Fatalf("unsafe renders apps=%d renders=%d", probe.apps.Load(), probe.renders.Load())
			}
		})
	}
}
