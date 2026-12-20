package redis_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr"
	pbredis "github.com/nedpals/playground/pbssr/cache/redis"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
	goredis "github.com/redis/go-redis/v9"
)

type redisHarness struct {
	bin    string
	addr   string
	port   int
	dir    string
	cmd    *exec.Cmd
	client goredis.UniversalClient
}

func findRedisServer(tb testing.TB) string {
	tb.Helper()
	if p, err := exec.LookPath("redis-server"); err == nil {
		return p
	}
	if _, err := os.Stat("/opt/homebrew/bin/redis-server"); err == nil {
		return "/opt/homebrew/bin/redis-server"
	}
	if os.Getenv("PBSSR_REQUIRE_REDIS") == "1" {
		tb.Fatal("PBSSR_REQUIRE_REDIS=1 but redis-server not found on PATH")
	}
	tb.Skip("redis-server not found on PATH")
	return ""
}

func freeLocalPort(tb testing.TB) int {
	tb.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatalf("listen ephemeral port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func startRedis(tb testing.TB) *redisHarness {
	tb.Helper()
	bin := findRedisServer(tb)
	port := freeLocalPort(tb)
	dir := tb.TempDir()
	h := &redisHarness{
		bin:  bin,
		addr: fmt.Sprintf("127.0.0.1:%d", port),
		port: port,
		dir:  dir,
	}
	h.startProcess(tb)
	h.client = goredis.NewUniversalClient(&goredis.UniversalOptions{
		Addrs: []string{h.addr},
	})
	h.waitReady(tb)
	tb.Cleanup(func() {
		if h.client != nil {
			_ = h.client.Close()
		}
		h.stopProcess()
	})
	return h
}

func (h *redisHarness) startProcess(tb testing.TB) {
	tb.Helper()
	cmd := exec.Command(h.bin,
		"--bind", "127.0.0.1",
		"--port", strconv.Itoa(h.port),
		"--save", "",
		"--appendonly", "no",
		"--dir", h.dir,
		"--loglevel", "warning",
	)
	if err := cmd.Start(); err != nil {
		tb.Fatalf("start redis-server: %v", err)
	}
	h.cmd = cmd
}

func (h *redisHarness) stopProcess() {
	if h.cmd == nil || h.cmd.Process == nil {
		return
	}
	_ = h.cmd.Process.Kill()
	_ = h.cmd.Wait()
	h.cmd = nil
}

func (h *redisHarness) waitReady(tb testing.TB) {
	tb.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		err := h.client.Ping(ctx).Err()
		cancel()
		if err == nil {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	tb.Fatalf("redis-server at %s did not become ready in time", h.addr)
}

func newRedisStore(t *testing.T, client goredis.UniversalClient, clock func() time.Time) *pbredis.Store {
	t.Helper()
	st, err := pbredis.New(pbredis.Config{
		Client: client,
		Now:    clock,
	})
	if err != nil {
		t.Fatalf("pbredis.New: %v", err)
	}
	return st
}

func newTestRenderer(t *testing.T, bundleSrc string, handler http.Handler) *pbssr.Renderer {
	t.Helper()
	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("entry.cjs", []byte(bundleSrc)),
		},
		Fetch: fetch.Config{
			Handler:    handler,
			AllowFetch: func(*http.Request) bool { return true },
		},
	})
	if err := r.Validate(t.Context()); err != nil {
		_ = r.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func readBody(t *testing.T, res *http.Response) string {
	t.Helper()
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRedisMultiReplicaHitAndInvalidation(t *testing.T) {
	rh := startRedis(t)
	store := newRedisStore(t, rh.client, nil)

	var version atomic.Int32
	version.Store(1)
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "%s:v%d", r.URL.Path, version.Load())
	})
	bundle := `globalThis.__PB_SSR__ = {
		async fetch(req) {
			const u = new URL(req.url);
			const res = await fetch("/api" + u.pathname);
			return new Response(await res.text());
		}
	};`

	rA := newTestRenderer(t, bundle, api)
	rB := newTestRenderer(t, bundle, api)
	cA := pbssr.NewResponseCache(rA, pbssr.CacheConfig{Store: store, Namespace: "site-1", TTL: time.Minute})
	defer cA.Close()
	cB := pbssr.NewResponseCache(rB, pbssr.CacheConfig{Store: store, Namespace: "site-1", TTL: time.Minute})
	defer cB.Close()

	opts := pbssr.FetchOptions{Origin: "https://example.com"}
	reqPosts := httptest.NewRequest(http.MethodGet, "https://example.com/posts/1", nil)
	reqAbout := httptest.NewRequest(http.MethodGet, "https://example.com/about", nil)

	// 1. Pod A miss -> Pod B hit with 0 renders on Pod B.
	resA, stA, err := cA.FetchWithStatus(reqPosts, opts)
	if err != nil || stA != pbssr.CacheMiss || readBody(t, resA) != "/api/posts/1:v1" {
		t.Fatalf("Pod A: st=%q err=%v", stA, err)
	}
	beforeB := rB.Stats()
	resB, stB, err := cB.FetchWithStatus(reqPosts, opts)
	if err != nil || stB != pbssr.CacheHit || readBody(t, resB) != "/api/posts/1:v1" {
		t.Fatalf("Pod B: st=%q err=%v", stB, err)
	}
	if afterB := rB.Stats(); afterB.TotalRenders != beforeB.TotalRenders || afterB.VMCreations != beforeB.VMCreations {
		t.Fatalf("Pod B used VM on hit: before=%+v after=%+v", beforeB, afterB)
	}

	// Cache /about too.
	resAbout, stAbout, err := cA.FetchWithStatus(reqAbout, opts)
	if err != nil || stAbout != pbssr.CacheMiss || readBody(t, resAbout) != "/api/about:v1" {
		t.Fatalf("Pod A /about: st=%q err=%v", stAbout, err)
	}

	// 2. Shared Invalidate(key) -> deletes the entry immediately, bumps kgen, and both pods miss/render v2 for /posts/1 while /about stays v1.
	version.Store(2)
	key, ok := cA.Key(reqPosts, opts)
	if !ok {
		t.Fatal("missing key")
	}
	keySum := sha256.Sum256([]byte(key))
	keyHash := hex.EncodeToString(keySum[:])
	if err := cA.Invalidate(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	remKeys, err := rh.client.Keys(t.Context(), "pbssr:cache:{site-1}:entry:*:"+keyHash).Result()
	if err != nil {
		t.Fatal(err)
	}
	if len(remKeys) != 0 {
		t.Fatalf("Invalidate(key) did not proactively delete Redis entry key: %v", remKeys)
	}
	resB2, stB2, err := cB.FetchWithStatus(reqPosts, opts)
	if err != nil || stB2 != pbssr.CacheMiss || readBody(t, resB2) != "/api/posts/1:v2" {
		t.Fatalf("Pod B after Invalidate: st=%q err=%v", stB2, err)
	}
	resAbout2, stAbout2, err := cB.FetchWithStatus(reqAbout, opts)
	if err != nil || stAbout2 != pbssr.CacheHit || readBody(t, resAbout2) != "/api/about:v1" {
		t.Fatalf("Pod B /about should still hit v1: st=%q err=%v", stAbout2, err)
	}

	// 3. Shared InvalidatePrefix & Purge -> fresh content on both pods.
	version.Store(3)
	if err := cA.InvalidatePrefix(t.Context(), "GET|https://example.com|/about"); err != nil {
		t.Fatal(err)
	}
	resAbout3, stAbout3, err := cB.FetchWithStatus(reqAbout, opts)
	if err != nil || stAbout3 != pbssr.CacheMiss || readBody(t, resAbout3) != "/api/about:v3" {
		t.Fatalf("Pod B /about after InvalidatePrefix: st=%q err=%v", stAbout3, err)
	}

	version.Store(4)
	if err := cB.Purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	resA4, stA4, err := cA.FetchWithStatus(reqPosts, opts)
	if err != nil || stA4 != pbssr.CacheMiss || readBody(t, resA4) != "/api/posts/1:v4" {
		t.Fatalf("Pod A after Purge: st=%q err=%v", stA4, err)
	}
}

func TestRedisStaleTokenRacePreventsResurrection(t *testing.T) {
	rh := startRedis(t)
	store := newRedisStore(t, rh.client, nil)

	started := make(chan struct{})
	release := make(chan struct{})
	var renderNum atomic.Int32
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := renderNum.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		_, _ = fmt.Fprintf(w, "v%d", n)
	})
	bundle := `globalThis.__PB_SSR__ = {
		async fetch() {
			const res = await fetch("/api/data");
			return new Response(await res.text());
		}
	};`

	rA := newTestRenderer(t, bundle, api)
	rB := newTestRenderer(t, bundle, api)
	cA := pbssr.NewResponseCache(rA, pbssr.CacheConfig{Store: store, Namespace: "race", TTL: time.Minute})
	defer cA.Close()
	cB := pbssr.NewResponseCache(rB, pbssr.CacheConfig{Store: store, Namespace: "race", TTL: time.Minute})
	defer cB.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/item", nil)
	opts := pbssr.FetchOptions{Origin: "https://example.com"}
	key, _ := cA.Key(req, opts)

	done := make(chan string, 1)
	go func() {
		res, _, err := cA.FetchWithStatus(req, opts)
		if err != nil {
			done <- "err:" + err.Error()
			return
		}
		done <- readBody(t, res)
	}()

	<-started
	if err := cB.Invalidate(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	close(release)

	if got := <-done; got != "v1" {
		t.Fatalf("Pod A initiator = %q, want v1", got)
	}

	// Next lookup on Pod B must miss and render v2, never v1.
	resB, stB, err := cB.FetchWithStatus(req, opts)
	if err != nil || stB != pbssr.CacheMiss {
		t.Fatalf("Pod B: st=%q err=%v", stB, err)
	}
	if body := readBody(t, resB); body != "v2" {
		t.Fatalf("Pod B body = %q, want v2 (stale token resurrected v1!)", body)
	}
}

func TestRedisRollingDeploymentAndNamespaceIsolation(t *testing.T) {
	rh := startRedis(t)
	store := newRedisStore(t, rh.client, nil)

	bundleV1 := `globalThis.__PB_SSR__ = { fetch() { return new Response("bundle-v1"); } };`
	bundleV2 := `globalThis.__PB_SSR__ = { fetch() { return new Response("bundle-v2"); } };`

	rV1 := newTestRenderer(t, bundleV1, nil)
	rV2 := newTestRenderer(t, bundleV2, nil)
	cV1 := pbssr.NewResponseCache(rV1, pbssr.CacheConfig{Store: store, Namespace: "site-a", TTL: time.Minute})
	defer cV1.Close()
	cV2 := pbssr.NewResponseCache(rV2, pbssr.CacheConfig{Store: store, Namespace: "site-a", TTL: time.Minute})
	defer cV2.Close()
	cSiteB := pbssr.NewResponseCache(rV1, pbssr.CacheConfig{Store: store, Namespace: "site-b", TTL: time.Minute})
	defer cSiteB.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	opts := pbssr.FetchOptions{Origin: "https://example.com"}

	res1, st1, _ := cV1.FetchWithStatus(req, opts)
	if st1 != pbssr.CacheMiss || readBody(t, res1) != "bundle-v1" {
		t.Fatalf("cV1: st=%q", st1)
	}
	// Pod with bundle v2 (also rev 1) must stay isolated.
	res2, st2, _ := cV2.FetchWithStatus(req, opts)
	if st2 != pbssr.CacheMiss || readBody(t, res2) != "bundle-v2" {
		t.Fatalf("cV2: st=%q", st2)
	}
	// Different namespace ("site-b") with identical bundleV1 must stay isolated.
	resB, stB, _ := cSiteB.FetchWithStatus(req, opts)
	if stB != pbssr.CacheMiss || readBody(t, resB) != "bundle-v1" {
		t.Fatalf("cSiteB: st=%q", stB)
	}

	// Identical bundle with different local revision (rev 1 vs rev 2) shares entries.
	dir := t.TempDir()
	path := filepath.Join(dir, "entry.cjs")
	if err := os.WriteFile(path, []byte(bundleV1), 0o600); err != nil {
		t.Fatal(err)
	}
	rDev := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{Bundle: runtime.BundleFile(path).WithDevReload()},
	})
	defer rDev.Close()
	cDev := pbssr.NewResponseCache(rDev, pbssr.CacheConfig{Store: store, Namespace: "site-a", TTL: time.Minute})
	defer cDev.Close()
	if res, err := rDev.Fetch(req, opts); err == nil {
		_ = res.Body.Close()
	}
	_ = os.WriteFile(path, []byte(bundleV2), 0o600)
	if res, err := rDev.Fetch(req, opts); err == nil {
		_ = res.Body.Close()
	}
	_ = os.WriteFile(path, []byte(bundleV1), 0o600)
	if res, err := rDev.Fetch(req, opts); err == nil {
		_ = res.Body.Close()
	}
	if rDev.Runtime().Revision() != 3 {
		t.Fatalf("Revision = %d, want 3", rDev.Runtime().Revision())
	}
	resRev3, stRev3, err := cDev.FetchWithStatus(req, opts)
	if err != nil || stRev3 != pbssr.CacheHit || readBody(t, resRev3) != "bundle-v1" {
		t.Fatalf("rev 3 with bundleV1 should hit: st=%q err=%v", stRev3, err)
	}
}

func TestRedisSWRCorruptBytesOutageAndShutdown(t *testing.T) {
	rh := startRedis(t)
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	cur := now
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return cur
	}
	store := newRedisStore(t, rh.client, clock)

	var count atomic.Int32
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "gen-%d", count.Add(1))
	})
	bundle := `globalThis.__PB_SSR__ = {
		async fetch() {
			const res = await fetch("/api/item");
			return new Response(await res.text());
		}
	};`

	rA := newTestRenderer(t, bundle, api)
	rB := newTestRenderer(t, bundle, api)
	cA := pbssr.NewResponseCache(rA, pbssr.CacheConfig{
		Store:                store,
		Namespace:            "swr",
		TTL:                  10 * time.Second,
		StaleWhileRevalidate: 20 * time.Second,
		Now:                  clock,
		StoreTimeout:         200 * time.Millisecond,
	})
	defer cA.Close()
	cB := pbssr.NewResponseCache(rB, pbssr.CacheConfig{
		Store:                store,
		Namespace:            "swr",
		TTL:                  10 * time.Second,
		StaleWhileRevalidate: 20 * time.Second,
		Now:                  clock,
		StoreTimeout:         200 * time.Millisecond,
	})
	defer cB.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/item", nil)
	opts := pbssr.FetchOptions{Origin: "https://example.com"}

	// Miss -> gen-1.
	res1, st1, _ := cA.FetchWithStatus(req, opts)
	if st1 != pbssr.CacheMiss || readBody(t, res1) != "gen-1" {
		t.Fatalf("st1=%q", st1)
	}

	// Advance into SWR window -> STALE gen-1, triggers background refresh to gen-2.
	mu.Lock()
	cur = now.Add(15 * time.Second)
	mu.Unlock()
	res2, st2, _ := cB.FetchWithStatus(req, opts)
	if st2 != pbssr.CacheStale || readBody(t, res2) != "gen-1" {
		t.Fatalf("st2=%q", st2)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if count.Load() >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	res3, st3, _ := cA.FetchWithStatus(req, opts)
	if st3 != pbssr.CacheHit || readBody(t, res3) != "gen-2" {
		t.Fatalf("after SWR refresh: st=%q", st3)
	}

	// Corrupt Redis entry bytes directly (both corrupt hash payload and wrong-type SET) -> the affected key is conditionally repaired and hits again.
	key, _ := cA.Key(req, opts)
	keySum := sha256.Sum256([]byte(key))
	keyHash := hex.EncodeToString(keySum[:])
	// Find the entry key in Redis (test-only inspection) and overwrite payload field with garbage.
	keys, err := rh.client.Keys(t.Context(), "pbssr:cache:{swr}:entry:*:"+keyHash).Result()
	if err != nil || len(keys) != 1 {
		t.Fatalf("expected 1 entry key, got %v err=%v", keys, err)
	}
	if err := rh.client.HSet(t.Context(), keys[0], "p", "corrupt-bytes").Err(); err != nil {
		t.Fatal(err)
	}
	res4, st4, err := cA.FetchWithStatus(req, opts)
	if err != nil || st4 != pbssr.CacheMiss || readBody(t, res4) != "gen-3" {
		t.Fatalf("corrupt hash payload: st=%q err=%v", st4, err)
	}
	res4hit, st4hit, err := cA.FetchWithStatus(req, opts)
	if err != nil || st4hit != pbssr.CacheHit || readBody(t, res4hit) != "gen-3" {
		t.Fatalf("repaired hash payload: st=%q err=%v", st4hit, err)
	}
	// Wrong-type overwrite (string instead of hash) also recovers cleanly without a Redis restart.
	if err := rh.client.Set(t.Context(), keys[0], "wrong-type-string", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	res4b, st4b, err := cA.FetchWithStatus(req, opts)
	if err != nil || st4b != pbssr.CacheMiss || readBody(t, res4b) != "gen-4" {
		t.Fatalf("wrong-type key: st=%q err=%v", st4b, err)
	}
	res4bhit, st4bhit, err := cA.FetchWithStatus(req, opts)
	if err != nil || st4bhit != pbssr.CacheHit || readBody(t, res4bhit) != "gen-4" {
		t.Fatalf("repaired wrong-type key: st=%q err=%v", st4bhit, err)
	}

	// Replica A Shutdown leaves Pod B + Redis intact.
	if err := cA.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Redis outage & restart: degrades to independent render (BYPASS), then recovers cleanly.
	rh.stopProcess()
	res5, st5, err := cB.FetchWithStatus(req, opts)
	if err != nil || st5 != pbssr.CacheBypass || readBody(t, res5) != "gen-5" {
		t.Fatalf("during outage: st=%q err=%v", st5, err)
	}
	rh.startProcess(t)
	rh.waitReady(t)
	res6, st6, err := cB.FetchWithStatus(req, opts)
	if err != nil || st6 != pbssr.CacheMiss || readBody(t, res6) != "gen-6" {
		t.Fatalf("after restart: st=%q err=%v", st6, err)
	}
	res7, st7, err := cB.FetchWithStatus(req, opts)
	if err != nil || st7 != pbssr.CacheHit || readBody(t, res7) != "gen-6" {
		t.Fatalf("after restart hit: st=%q err=%v", st7, err)
	}
}

func TestRedisWebDavaoAndPlaceAppAcceptance(t *testing.T) {
	rh := startRedis(t)
	store := newRedisStore(t, rh.client, nil)

	var postTitle atomic.Value
	postTitle.Store("Initial Post")
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/me" {
			_, _ = io.WriteString(w, "private:"+r.Header.Get("Cookie"))
			return
		}
		_, _ = io.WriteString(w, postTitle.Load().(string))
	})

	makeSiteFS := func(entryJS string) fstest.MapFS {
		return fstest.MapFS{
			"client/index.html": {Data: []byte("<html><!--ssr-outlet--></html>")},
			"server/ssr/pbssr-manifest.json": {Data: []byte(`{
				"version": 2,
				"kind": "ssr",
				"global": "__PB_SSR__",
				"entry": "server/ssr/entry-server.cjs",
				"template": "client/index.html",
				"clientDir": "client"
			}`)},
			"server/ssr/entry-server.cjs": {Data: []byte(entryJS)},
		}
	}

	entryJS := `globalThis.__PB_SSR__ = {
		async fetch(req) {
			const u = new URL(req.url);
			const res = await fetch(u.pathname === "/me" ? "/api/me" : "/api/post");
			return new Response(await res.text());
		}
	};`

	newReplica := func(ns string) *pbssr.Site {
		s, err := pbssr.NewSite(pbssr.SiteConfig{
			PublicFS: makeSiteFS(entryJS),
			Handler:  api,
			Origin:   "https://example.com",
			Renderer: pbssr.Config{
				Fetch: fetch.Config{AllowFetch: func(*http.Request) bool { return true }},
			},
			Cache: &pbssr.CacheConfig{
				Store:     store,
				Namespace: ns,
				TTL:       time.Minute,
				Allow:     func(r *http.Request) bool { return !strings.HasPrefix(r.URL.Path, "/me") },
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}

	// WebDavao-like multi-replica acceptance: 2 Site replicas share public cache, invalidate, and serve fresh.
	siteA := newReplica("webdavao")
	siteB := newReplica("webdavao")

	recA := httptest.NewRecorder()
	siteA.ServeHTTP(recA, httptest.NewRequest(http.MethodGet, "https://example.com/posts/hello", nil))
	if !strings.Contains(recA.Body.String(), "Initial Post") {
		t.Fatalf("siteA body = %q", recA.Body.String())
	}
	recB := httptest.NewRecorder()
	siteB.ServeHTTP(recB, httptest.NewRequest(http.MethodGet, "https://example.com/posts/hello", nil))
	if !strings.Contains(recB.Body.String(), "Initial Post") || siteB.Renderer().Stats().TotalRenders != 0 {
		t.Fatalf("siteB should hit shared cache: body=%q renders=%d", recB.Body.String(), siteB.Renderer().Stats().TotalRenders)
	}

	postTitle.Store("Updated Post")
	if err := siteA.Cache().Purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	recB2 := httptest.NewRecorder()
	siteB.ServeHTTP(recB2, httptest.NewRequest(http.MethodGet, "https://example.com/posts/hello", nil))
	if !strings.Contains(recB2.Body.String(), "Updated Post") {
		t.Fatalf("siteB after Purge = %q", recB2.Body.String())
	}

	// Place-app-like private-behavior test: authenticated/cookie/private routes never read or write Redis.
	placeSite := newReplica("placeapp")
	privReq := httptest.NewRequest(http.MethodGet, "https://example.com/me", nil)
	privReq.Header.Set("Cookie", "pb_auth=secret")
	recPriv := httptest.NewRecorder()
	placeSite.ServeHTTP(recPriv, privReq)
	if recPriv.Code != http.StatusOK {
		t.Fatalf("private route code=%d", recPriv.Code)
	}
	keys, err := rh.client.Keys(t.Context(), "pbssr:cache:{placeapp}:*").Result()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 0 {
		t.Fatalf("private route wrote Redis keys: %v", keys)
	}
}
