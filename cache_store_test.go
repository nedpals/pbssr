package pbssr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

type fakeStoreEntry struct {
	record CacheRecord
	token  CacheToken
}

type fakeCacheStore struct {
	mu       sync.Mutex
	epoch    string
	nsGen    map[string]int64
	keyGen   map[string]int64
	entries  map[string]fakeStoreEntry
	getCalls atomic.Int64
	putCalls atomic.Int64
	invCalls atomic.Int64
	preCalls atomic.Int64
	purCalls atomic.Int64

	onGet   func(ctx context.Context, namespace, scope, key string) (CacheLookupResult, error, bool)
	onPut   func(ctx context.Context, namespace, scope, key string, token CacheToken, record CacheRecord) (CachePutOutcome, error, bool)
	getErr  error
	putErr  error
	invErr  error
	preErr  error
	purErr  error
	getGate chan struct{}
}

func newFakeCacheStore() *fakeCacheStore {
	return &fakeCacheStore{
		epoch:   "e1",
		nsGen:   make(map[string]int64),
		keyGen:  make(map[string]int64),
		entries: make(map[string]fakeStoreEntry),
	}
}

func fakeEntryKey(namespace, scope, key string) string {
	return namespace + "\x00" + scope + "\x00" + key
}

func fakeKeyGenKey(namespace, key string) string {
	return namespace + "\x00" + key
}

func (s *fakeCacheStore) currentTokenLocked(namespace, key string) CacheToken {
	return CacheToken(fmt.Sprintf("%s:%d:%d", s.epoch, s.nsGen[namespace], s.keyGen[fakeKeyGenKey(namespace, key)]))
}

func cloneRecord(rec CacheRecord) CacheRecord {
	var hdr http.Header
	if rec.Header != nil {
		hdr = rec.Header.Clone()
	}
	return CacheRecord{
		StatusCode:    rec.StatusCode,
		Status:        rec.Status,
		Header:        hdr,
		Body:          bytes.Clone(rec.Body),
		ContentLength: rec.ContentLength,
		FreshUntil:    rec.FreshUntil,
		StaleUntil:    rec.StaleUntil,
	}
}

func (s *fakeCacheStore) Get(ctx context.Context, namespace, scope, key string) (CacheLookupResult, error) {
	s.getCalls.Add(1)
	if s.getGate != nil {
		select {
		case <-s.getGate:
		case <-ctx.Done():
			return CacheLookupResult{}, ctx.Err()
		}
	}
	if s.onGet != nil {
		if res, err, handled := s.onGet(ctx, namespace, scope, key); handled {
			return res, err
		}
	}
	if s.getErr != nil {
		return CacheLookupResult{}, s.getErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tok := s.currentTokenLocked(namespace, key)
	ent, ok := s.entries[fakeEntryKey(namespace, scope, key)]
	if !ok {
		return CacheLookupResult{Outcome: CacheLookupMiss, Token: tok}, nil
	}
	return CacheLookupResult{
		Outcome: CacheLookupHit,
		Record:  cloneRecord(ent.record),
		Token:   tok,
	}, nil
}

func (s *fakeCacheStore) Put(ctx context.Context, namespace, scope, key string, token CacheToken, record CacheRecord) (CachePutOutcome, error) {
	s.putCalls.Add(1)
	if s.onPut != nil {
		if out, err, handled := s.onPut(ctx, namespace, scope, key, token, record); handled {
			return out, err
		}
	}
	if s.putErr != nil {
		return CachePutStored, s.putErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.currentTokenLocked(namespace, key)
	if token != cur {
		return CachePutStaleToken, nil
	}
	s.entries[fakeEntryKey(namespace, scope, key)] = fakeStoreEntry{
		record: cloneRecord(record),
		token:  cur,
	}
	return CachePutStored, nil
}

func (s *fakeCacheStore) Invalidate(ctx context.Context, namespace, scope, key string) error {
	s.invCalls.Add(1)
	if s.invErr != nil {
		return s.invErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keyGen[fakeKeyGenKey(namespace, key)]++
	delete(s.entries, fakeEntryKey(namespace, scope, key))
	return nil
}

func (s *fakeCacheStore) InvalidatePrefix(ctx context.Context, namespace, scope, prefix string) error {
	s.preCalls.Add(1)
	if s.preErr != nil {
		return s.preErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nsGen[namespace]++
	fullPrefix := fakeEntryKey(namespace, scope, prefix)
	for k := range s.entries {
		if strings.HasPrefix(k, fullPrefix) {
			delete(s.entries, k)
		}
	}
	return nil
}

func (s *fakeCacheStore) Purge(ctx context.Context, namespace string) error {
	s.purCalls.Add(1)
	if s.purErr != nil {
		return s.purErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nsGen[namespace]++
	prefix := namespace + "\x00"
	for k := range s.entries {
		if strings.HasPrefix(k, prefix) {
			delete(s.entries, k)
		}
	}
	return nil
}

func newTestRendererForStore(t *testing.T, bundleSrc string, handler http.Handler) *Renderer {
	t.Helper()
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("entry.cjs", []byte(bundleSrc)),
		},
		Fetch: fetch.Config{
			Handler:    handler,
			AllowFetch: func(*http.Request) bool { return true },
		},
	})
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestCacheConfigStoreValidation(t *testing.T) {
	store := newFakeCacheStore()

	cases := []struct {
		name string
		cfg  CacheConfig
	}{
		{
			name: "store without namespace",
			cfg:  CacheConfig{Store: store},
		},
		{
			name: "whitespace namespace",
			cfg:  CacheConfig{Store: store, Namespace: "my site"},
		},
		{
			name: "control char namespace",
			cfg:  CacheConfig{Store: store, Namespace: "site\n1"},
		},
		{
			name: "negative store timeout",
			cfg:  CacheConfig{Store: store, Namespace: "site-1", StoreTimeout: -time.Millisecond},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.ValidateConfig()
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("ValidateConfig() = %v, want ErrInvalidConfig", err)
			}
		})
	}

	valid := CacheConfig{Store: store, Namespace: "site-1", StoreTimeout: 50 * time.Millisecond}
	if err := valid.ValidateConfig(); err != nil {
		t.Fatalf("valid.ValidateConfig() = %v", err)
	}
}

func TestCacheStoreCrossReplicaHitWithoutVM(t *testing.T) {
	store := newFakeCacheStore()
	bundle := `globalThis.__PB_SSR__ = {
		fetch(req) {
			return new Response("hello:" + new URL(req.url).pathname, {
				headers: { "content-type": "text/plain" }
			});
		}
	};`

	rA := newTestRendererForStore(t, bundle, nil)
	rB := newTestRendererForStore(t, bundle, nil)

	cA := NewResponseCache(rA, CacheConfig{Store: store, Namespace: "prod", TTL: time.Minute})
	defer cA.Close()
	cB := NewResponseCache(rB, CacheConfig{Store: store, Namespace: "prod", TTL: time.Minute})
	defer cB.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/posts/1", nil)
	resA, stA, err := cA.FetchWithStatus(req, FetchOptions{Origin: "https://example.com"})
	if err != nil || stA != CacheMiss {
		t.Fatalf("Pod A: status=%q err=%v", stA, err)
	}
	bodyA, _ := io.ReadAll(resA.Body)
	_ = resA.Body.Close()
	if string(bodyA) != "hello:/posts/1" {
		t.Fatalf("Pod A body = %q", bodyA)
	}

	// Pod B should hit the shared store without creating any Goja VM or rendering.
	if err := rB.Validate(t.Context()); err != nil {
		t.Fatal(err)
	}
	beforeB := rB.Stats()
	resB, stB, err := cB.FetchWithStatus(req, FetchOptions{Origin: "https://example.com"})
	if err != nil || stB != CacheHit {
		t.Fatalf("Pod B: status=%q err=%v", stB, err)
	}
	bodyB, _ := io.ReadAll(resB.Body)
	_ = resB.Body.Close()
	if string(bodyB) != "hello:/posts/1" {
		t.Fatalf("Pod B body = %q", bodyB)
	}

	afterB := rB.Stats()
	if afterB.TotalRenders != beforeB.TotalRenders || afterB.VMCreations != beforeB.VMCreations {
		t.Fatalf("Pod B acquired VM on cache hit: before=%+v after=%+v", beforeB, afterB)
	}
}

func TestCacheStoreScopeIsolationAndRevisionIndependence(t *testing.T) {
	store := newFakeCacheStore()
	bundleV1 := `globalThis.__PB_SSR__ = { fetch() { return new Response("v1"); } };`
	bundleV2 := `globalThis.__PB_SSR__ = { fetch() { return new Response("v2"); } };`

	// Different bundles with identical local revision (both rev 1) stay isolated.
	r1 := newTestRendererForStore(t, bundleV1, nil)
	r2 := newTestRendererForStore(t, bundleV2, nil)
	c1 := NewResponseCache(r1, CacheConfig{Store: store, Namespace: "app", TTL: time.Minute})
	defer c1.Close()
	c2 := NewResponseCache(r2, CacheConfig{Store: store, Namespace: "app", TTL: time.Minute})
	defer c2.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	res1, st1, err := c1.FetchWithStatus(req, FetchOptions{})
	if err != nil || st1 != CacheMiss {
		t.Fatalf("c1: st=%q err=%v", st1, err)
	}
	b1, _ := io.ReadAll(res1.Body)
	_ = res1.Body.Close()

	res2, st2, err := c2.FetchWithStatus(req, FetchOptions{})
	if err != nil || st2 != CacheMiss {
		t.Fatalf("c2 should miss due to different bundle digest: st=%q err=%v", st2, err)
	}
	b2, _ := io.ReadAll(res2.Body)
	_ = res2.Body.Close()
	if string(b1) != "v1" || string(b2) != "v2" {
		t.Fatalf("unexpected bodies: %q %q", b1, b2)
	}

	// Different ArtifactIdentity / StatusCodes stay isolated.
	c1AltID := NewResponseCache(r1, CacheConfig{Store: store, Namespace: "app", TTL: time.Minute, ArtifactIdentity: "tpl-2"})
	defer c1AltID.Close()
	resAlt, stAlt, err := c1AltID.FetchWithStatus(req, FetchOptions{})
	if err != nil || stAlt != CacheMiss {
		t.Fatalf("different ArtifactIdentity should miss: st=%q err=%v", stAlt, err)
	}
	_ = resAlt.Body.Close()

	c1AltStatus := NewResponseCache(r1, CacheConfig{Store: store, Namespace: "app", TTL: time.Minute, StatusCodes: []int{http.StatusOK}})
	defer c1AltStatus.Close()
	resStatus, stStatus, err := c1AltStatus.FetchWithStatus(req, FetchOptions{})
	if err != nil || stStatus != CacheMiss {
		t.Fatalf("different StatusCodes should miss: st=%q err=%v", stStatus, err)
	}
	_ = resStatus.Body.Close()

	// Identical bundle with different local revision (e.g., rev 1 vs rev 2) shares entries.
	dir := t.TempDir()
	bundlePath := dir + "/entry.cjs"
	writeFileTest(t, bundlePath, bundleV1)
	rDev := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFile(bundlePath).WithDevReload(),
		},
	})
	defer rDev.Close()
	cDev := NewResponseCache(rDev, CacheConfig{Store: store, Namespace: "app", TTL: time.Minute})
	defer cDev.Close()
	// Trigger rev 1 -> rev 2 -> rev 3 (back to bundleV1).
	resR1, _ := rDev.Fetch(httptest.NewRequest(http.MethodGet, "https://example.com/", nil), FetchOptions{})
	if resR1 != nil {
		_ = resR1.Body.Close()
	}
	writeFileTest(t, bundlePath, bundleV2)
	resR2, _ := rDev.Fetch(httptest.NewRequest(http.MethodGet, "https://example.com/", nil), FetchOptions{})
	if resR2 != nil {
		_ = resR2.Body.Close()
	}
	writeFileTest(t, bundlePath, bundleV1)
	resR3, _ := rDev.Fetch(httptest.NewRequest(http.MethodGet, "https://example.com/", nil), FetchOptions{})
	if resR3 != nil {
		_ = resR3.Body.Close()
	}
	if rDev.Runtime().Revision() != 3 {
		t.Fatalf("Revision() = %d, want 3", rDev.Runtime().Revision())
	}
	resDev, stDev, err := cDev.FetchWithStatus(req, FetchOptions{})
	if err != nil || stDev != CacheHit {
		t.Fatalf("rev 3 with identical bundleV1 should hit rev 1 entry: st=%q err=%v", stDev, err)
	}
	_ = resDev.Body.Close()
}

func writeFileTest(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCacheStoreStaleTokenBlocksLateRenderAndSWRResurrection(t *testing.T) {
	store := newFakeCacheStore()
	started := make(chan struct{})
	release := make(chan struct{})
	var renderNum atomic.Int32

	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := renderNum.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		_, _ = fmt.Fprintf(w, "render-%d", n)
	})
	bundle := `globalThis.__PB_SSR__ = {
		async fetch(req) {
			const res = await fetch("/api/data");
			return new Response(await res.text());
		}
	};`

	rA := newTestRendererForStore(t, bundle, api)
	rB := newTestRendererForStore(t, bundle, api)

	var obsEvents []DecisionEvent
	var obsMu sync.Mutex
	obs := DecisionObserver(func(_ context.Context, ev DecisionEvent) {
		obsMu.Lock()
		obsEvents = append(obsEvents, ev)
		obsMu.Unlock()
	})

	cA := NewResponseCache(rA, CacheConfig{Store: store, Namespace: "app", TTL: time.Minute, Observer: obs})
	defer cA.Close()
	cB := NewResponseCache(rB, CacheConfig{Store: store, Namespace: "app", TTL: time.Minute})
	defer cB.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/page", nil)
	opts := FetchOptions{Origin: "https://example.com"}
	key, ok := cA.Key(req, opts)
	if !ok {
		t.Fatal("missing key")
	}

	type result struct {
		body   string
		status CacheStatus
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		res, st, err := cA.FetchWithStatus(req, opts)
		if err != nil {
			ch <- result{err: err}
			return
		}
		b, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		ch <- result{body: string(b), status: st}
	}()

	<-started
	// Pod B invalidates while Pod A is rendering.
	if err := cB.Invalidate(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	close(release)

	got := <-ch
	if got.err != nil || got.status != CacheMiss || got.body != "render-1" {
		t.Fatalf("Pod A result = %+v", got)
	}

	// Next request on Pod B must miss and render fresh ("render-2"), never "render-1".
	resB, stB, err := cB.FetchWithStatus(req, opts)
	if err != nil || stB != CacheMiss {
		t.Fatalf("Pod B after race: st=%q err=%v", stB, err)
	}
	bB, _ := io.ReadAll(resB.Body)
	_ = resB.Body.Close()
	if string(bB) != "render-2" {
		t.Fatalf("Pod B body = %q, want render-2 (resurrection occurred!)", bB)
	}

	obsMu.Lock()
	foundStaleToken := false
	for _, ev := range obsEvents {
		if ev.Event == EventCacheDecision && ev.Outcome == "store_rejected" && ev.Reason == "stale_token" {
			foundStaleToken = true
			break
		}
	}
	obsMu.Unlock()
	if !foundStaleToken {
		t.Fatalf("expected store_rejected/stale_token event, got %+v", obsEvents)
	}
}

func TestCacheStorePublicToPrivateRefreshInvalidatesStore(t *testing.T) {
	store := newFakeCacheStore()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	curTime := now
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return curTime
	}

	var mode atomic.Int32
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode.Load() == 1 {
			w.Header().Set("X-Private", "1")
		}
		_, _ = io.WriteString(w, "ok")
	})
	bundle := `globalThis.__PB_SSR__ = {
		async fetch() {
			const res = await fetch("/api/item");
			const hdr = new Headers();
			if (res.headers.get("x-private")) {
				hdr.set("set-cookie", "sid=secret; HttpOnly");
			}
			return new Response(await res.text(), { headers: hdr });
		}
	};`

	r := newTestRendererForStore(t, bundle, api)
	c := NewResponseCache(r, CacheConfig{
		Store:                store,
		Namespace:            "app",
		TTL:                  10 * time.Second,
		StaleWhileRevalidate: 30 * time.Second,
		Now:                  clock,
	})
	defer c.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/item", nil)
	opts := FetchOptions{Origin: "https://example.com"}
	res1, st1, err := c.FetchWithStatus(req, opts)
	if err != nil || st1 != CacheMiss {
		t.Fatalf("first fetch: st=%q err=%v", st1, err)
	}
	_ = res1.Body.Close()

	// Advance into SWR window and flip response to Set-Cookie.
	mu.Lock()
	curTime = now.Add(15 * time.Second)
	mu.Unlock()
	mode.Store(1)

	invBefore := store.invCalls.Load()
	res2, st2, err := c.FetchWithStatus(req, opts)
	if err != nil || st2 != CacheStale {
		t.Fatalf("SWR fetch: st=%q err=%v", st2, err)
	}
	_ = res2.Body.Close()

	// Wait for background SWR to complete and invalidate the store.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if store.invCalls.Load() > invBefore {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if store.invCalls.Load() <= invBefore {
		t.Fatal("expected Store.Invalidate to be called when SWR refresh became private")
	}

	// Next request must miss and bypass (never serve stale public entry).
	res3, st3, err := c.FetchWithStatus(req, opts)
	if err != nil || st3 != CacheBypass {
		t.Fatalf("post-private fetch: st=%q err=%v", st3, err)
	}
	_ = res3.Body.Close()
}

func TestCacheStorePrivateRequestsNeverTouchStore(t *testing.T) {
	store := newFakeCacheStore()
	bundle := `globalThis.__PB_SSR__ = { fetch() { return new Response("ok"); } };`
	r := newTestRendererForStore(t, bundle, nil)
	c := NewResponseCache(r, CacheConfig{
		Store:     store,
		Namespace: "app",
		KeyFunc: func(req *http.Request, opts FetchOptions) (string, bool) {
			if req.URL.Path == "/rejected" {
				return "", false
			}
			return "v1", true
		},
	})
	defer c.Close()

	requests := []struct {
		name string
		req  *http.Request
		opts FetchOptions
	}{
		{
			name: "cookie",
			req: func() *http.Request {
				req := httptest.NewRequest(http.MethodGet, "https://example.com/private", nil)
				req.Header.Set("Cookie", "session=abc")
				return req
			}(),
			opts: FetchOptions{Context: map[string]any{"user": "alice"}},
		},
		{
			name: "authorization",
			req: func() *http.Request {
				req := httptest.NewRequest(http.MethodGet, "https://example.com/private", nil)
				req.Header.Set("Authorization", "Bearer tok")
				return req
			}(),
			opts: FetchOptions{},
		},
		{
			name: "post",
			req:  httptest.NewRequest(http.MethodPost, "https://example.com/submit", nil),
			opts: FetchOptions{},
		},
		{
			name: "keyfunc_rejected",
			req:  httptest.NewRequest(http.MethodGet, "https://example.com/rejected", nil),
			opts: FetchOptions{},
		},
	}

	for _, tc := range requests {
		res, st, err := c.FetchWithStatus(tc.req, tc.opts)
		if err != nil || st != CacheBypass {
			t.Fatalf("%s: st=%q err=%v", tc.name, st, err)
		}
		_ = res.Body.Close()
	}

	if store.getCalls.Load() != 0 || store.putCalls.Load() != 0 {
		t.Fatalf("private requests touched store: get=%d put=%d", store.getCalls.Load(), store.putCalls.Load())
	}
}

func TestCacheStoreMalformedAndPolicyRejectedRecordsFailClosed(t *testing.T) {
	store := newFakeCacheStore()
	bundle := `globalThis.__PB_SSR__ = { fetch() { return new Response("fresh-origin"); } };`
	r := newTestRendererForStore(t, bundle, nil)
	c := NewResponseCache(r, CacheConfig{
		Store:     store,
		Namespace: "app",
		MaxBytes:  40, // MaxBytes/4 = 10
	})
	defer c.Close()

	now := time.Now()
	badRecords := []struct {
		name string
		rec  CacheRecord
	}{
		{
			name: "zero_fresh_until",
			rec:  CacheRecord{StatusCode: 200, Body: []byte("bad"), StaleUntil: now.Add(time.Minute)},
		},
		{
			name: "stale_before_fresh",
			rec:  CacheRecord{StatusCode: 200, Body: []byte("bad"), FreshUntil: now.Add(time.Minute), StaleUntil: now},
		},
		{
			name: "oversized",
			rec:  CacheRecord{StatusCode: 200, Body: []byte("0123456789abcdef"), FreshUntil: now.Add(time.Minute), StaleUntil: now.Add(time.Minute)},
		},
		{
			name: "set_cookie_header",
			rec: CacheRecord{
				StatusCode: 200,
				Header:     http.Header{"Set-Cookie": {"a=b"}},
				Body:       []byte("bad"),
				FreshUntil: now.Add(time.Minute),
				StaleUntil: now.Add(time.Minute),
			},
		},
		{
			name: "disallowed_status",
			rec:  CacheRecord{StatusCode: 500, Body: []byte("err"), FreshUntil: now.Add(time.Minute), StaleUntil: now.Add(time.Minute)},
		},
	}

	for _, tc := range badRecords {
		t.Run(tc.name, func(t *testing.T) {
			store.onGet = func(context.Context, string, string, string) (CacheLookupResult, error, bool) {
				return CacheLookupResult{Outcome: CacheLookupHit, Record: tc.rec, Token: "t1"}, nil, true
			}
			req := httptest.NewRequest(http.MethodGet, "https://example.com/"+tc.name, nil)
			res, st, err := c.FetchWithStatus(req, FetchOptions{})
			if err != nil || st != CacheBypass {
				t.Fatalf("%s: st=%q err=%v", tc.name, st, err)
			}
			body, _ := io.ReadAll(res.Body)
			_ = res.Body.Close()
			if string(body) != "fresh-origin" {
				t.Fatalf("%s: served store record instead of origin: %q", tc.name, body)
			}
		})
	}
}

func TestCacheStoreDistinguishesInvalidRecordFromPolicyRejection(t *testing.T) {
	now := time.Now()
	invalidFresh := CacheRecord{StatusCode: 200, Body: []byte("stored"), StaleUntil: now.Add(time.Minute)}
	policySetCookie := CacheRecord{
		StatusCode: 200,
		Header:     http.Header{"Set-Cookie": {"sid=secret; HttpOnly"}},
		Body:       []byte("stored"),
		FreshUntil: now.Add(time.Minute),
		StaleUntil: now.Add(time.Minute),
	}
	policyStatus := CacheRecord{
		StatusCode: 500,
		Body:       []byte("stored"),
		FreshUntil: now.Add(time.Minute),
		StaleUntil: now.Add(time.Minute),
	}

	cases := []struct {
		name       string
		rec        CacheRecord
		getErr     error
		wantReason string
	}{
		{name: "structurally_invalid", rec: invalidFresh, wantReason: "store_invalid_record"},
		{name: "set_cookie_policy", rec: policySetCookie, wantReason: "store_policy_rejected"},
		{name: "status_policy", rec: policyStatus, wantReason: "store_policy_rejected"},
		{name: "storage_unavailable", getErr: errors.New("redis down"), wantReason: "store_error"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeCacheStore()
			store.onGet = func(context.Context, string, string, string) (CacheLookupResult, error, bool) {
				if tc.getErr != nil {
					return CacheLookupResult{}, tc.getErr, true
				}
				return CacheLookupResult{Outcome: CacheLookupHit, Record: tc.rec, Token: "t1"}, nil, true
			}
			var events []DecisionEvent
			obs := DecisionObserver(func(_ context.Context, ev DecisionEvent) {
				events = append(events, ev)
			})
			bundle := `globalThis.__PB_SSR__ = { fetch() { return new Response("fresh-origin"); } };`
			r := newTestRendererForStore(t, bundle, nil)
			c := NewResponseCache(r, CacheConfig{
				Store: store, Namespace: "app", Observer: obs,
			})
			defer c.Close()

			req := httptest.NewRequest(http.MethodGet, "https://example.com/item", nil)
			res, st, err := c.FetchWithStatus(req, FetchOptions{})
			if err != nil || st != CacheBypass {
				t.Fatalf("FetchWithStatus: st=%q err=%v", st, err)
			}
			body, _ := io.ReadAll(res.Body)
			_ = res.Body.Close()
			if string(body) != "fresh-origin" {
				t.Fatalf("body = %q, want fresh origin", body)
			}
			if store.putCalls.Load() != 0 || store.invCalls.Load() != 0 {
				t.Fatalf("core rewrote rejected record: put=%d invalidate=%d", store.putCalls.Load(), store.invCalls.Load())
			}
			found := false
			for _, ev := range events {
				if ev.Event == EventCacheDecision && ev.Outcome == "bypass" && ev.Reason == tc.wantReason {
					found = true
				}
			}
			if !found {
				t.Fatalf("missing bypass reason %q in events %+v", tc.wantReason, events)
			}
		})
	}
}

func TestCacheStoreFaultsDegradeSafelyAndPropagateInvalidationErrors(t *testing.T) {
	store := newFakeCacheStore()
	bundle := `globalThis.__PB_SSR__ = { fetch() { return new Response("origin-ok"); } };`
	r := newTestRendererForStore(t, bundle, nil)
	c := NewResponseCache(r, CacheConfig{
		Store:        store,
		Namespace:    "app",
		StoreTimeout: 20 * time.Millisecond,
	})
	defer c.Close()

	// Get error falls back to independent render.
	store.getErr = errors.New("redis down")
	req := httptest.NewRequest(http.MethodGet, "https://example.com/a", nil)
	res, st, err := c.FetchWithStatus(req, FetchOptions{})
	if err != nil || st != CacheBypass {
		t.Fatalf("getErr: st=%q err=%v", st, err)
	}
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if string(b) != "origin-ok" {
		t.Fatalf("getErr body = %q", b)
	}
	store.getErr = nil

	// Put error still returns valid rendered response to initiator.
	store.putErr = errors.New("write failed")
	res2, st2, err := c.FetchWithStatus(req, FetchOptions{})
	if err != nil || st2 != CacheMiss {
		t.Fatalf("putErr: st=%q err=%v", st2, err)
	}
	b2, _ := io.ReadAll(res2.Body)
	_ = res2.Body.Close()
	if string(b2) != "origin-ok" {
		t.Fatalf("putErr body = %q", b2)
	}
	store.putErr = nil

	// Invalidate / InvalidatePrefix / Purge errors propagate to caller.
	store.invErr = errors.New("inv err")
	if err := c.Invalidate(t.Context(), "k"); !errors.Is(err, store.invErr) {
		t.Fatalf("Invalidate err = %v", err)
	}
	store.preErr = errors.New("pre err")
	if err := c.InvalidatePrefix(t.Context(), "p"); !errors.Is(err, store.preErr) {
		t.Fatalf("InvalidatePrefix err = %v", err)
	}
	store.purErr = errors.New("pur err")
	if err := c.Purge(t.Context()); !errors.Is(err, store.purErr) {
		t.Fatalf("Purge err = %v", err)
	}
}

func TestCacheStoreCloseDoesNotPurgeExternalStore(t *testing.T) {
	store := newFakeCacheStore()
	bundle := `globalThis.__PB_SSR__ = { fetch() { return new Response("shared"); } };`
	rA := newTestRendererForStore(t, bundle, nil)
	rB := newTestRendererForStore(t, bundle, nil)

	cA := NewResponseCache(rA, CacheConfig{Store: store, Namespace: "app", TTL: time.Minute})
	cB := NewResponseCache(rB, CacheConfig{Store: store, Namespace: "app", TTL: time.Minute})
	defer cB.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/home", nil)
	res, st, err := cA.FetchWithStatus(req, FetchOptions{})
	if err != nil || st != CacheMiss {
		t.Fatalf("Pod A: st=%q err=%v", st, err)
	}
	_ = res.Body.Close()

	if err := cA.Shutdown(t.Context()); err != nil {
		t.Fatalf("Pod A Shutdown: %v", err)
	}
	if store.purCalls.Load() != 0 {
		t.Fatalf("Shutdown called Store.Purge %d times, want 0", store.purCalls.Load())
	}

	// Pod B still hits the shared store.
	resB, stB, err := cB.FetchWithStatus(req, FetchOptions{})
	if err != nil || stB != CacheHit {
		t.Fatalf("Pod B after Pod A shutdown: st=%q err=%v", stB, err)
	}
	_ = resB.Body.Close()
}

func TestSiteComputesArtifactIdentityAcrossInstances(t *testing.T) {
	store := newFakeCacheStore()
	makeFS := func(tpl string) fstest.MapFS {
		return fstest.MapFS{
			"client/index.html": {Data: []byte(tpl)},
			"server/ssr/pbssr-manifest.json": {Data: []byte(`{
				"version": 2,
				"kind": "ssr",
				"global": "__PB_SSR__",
				"entry": "server/ssr/entry-server.cjs",
				"template": "client/index.html",
				"clientDir": "client"
			}`)},
			"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response("site-ok"); } };`)},
		}
	}

	sA, err := NewSite(SiteConfig{
		PublicFS: makeFS("<html><!--ssr-outlet-->v1</html>"),
		Cache:    &CacheConfig{Store: store, Namespace: "site-ns", Allow: func(*http.Request) bool { return true }},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sA.Close()

	sB, err := NewSite(SiteConfig{
		PublicFS: makeFS("<html><!--ssr-outlet-->v1</html>"),
		Cache:    &CacheConfig{Store: store, Namespace: "site-ns", Allow: func(*http.Request) bool { return true }},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sB.Close()

	sC, err := NewSite(SiteConfig{
		PublicFS: makeFS("<html><!--ssr-outlet-->v2</html>"),
		Cache:    &CacheConfig{Store: store, Namespace: "site-ns", Allow: func(*http.Request) bool { return true }},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sC.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	recA := httptest.NewRecorder()
	sA.ServeHTTP(recA, req)
	if recA.Code != http.StatusOK {
		t.Fatalf("sA code=%d", recA.Code)
	}

	recB := httptest.NewRecorder()
	sB.ServeHTTP(recB, req)
	if recB.Code != http.StatusOK {
		t.Fatalf("sB code=%d", recB.Code)
	}
	if sB.Renderer().Stats().TotalRenders != 0 {
		t.Fatalf("sB should hit shared cache from sA, got TotalRenders=%d", sB.Renderer().Stats().TotalRenders)
	}

	recC := httptest.NewRecorder()
	sC.ServeHTTP(recC, req)
	if recC.Code != http.StatusOK {
		t.Fatalf("sC code=%d", recC.Code)
	}
	if sC.Renderer().Stats().TotalRenders != 1 {
		t.Fatalf("sC with changed template should miss shared cache, got TotalRenders=%d", sC.Renderer().Stats().TotalRenders)
	}
}
