package redis_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	pbredis "github.com/nedpals/playground/pbssr/cache/redis"
	"github.com/nedpals/playground/pbssr/internal/cachebench"
	"github.com/nedpals/playground/pbssr/runtime"
)

func BenchmarkResponseCacheLocalHit(b *testing.B) {
	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("entry.cjs", []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response("<html>ok</html>"); } };`)),
		},
	})
	defer r.Close()
	c := pbssr.NewResponseCache(r, pbssr.CacheConfig{TTL: time.Hour})
	defer c.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/bench", nil)
	opts := pbssr.FetchOptions{Origin: "https://example.com"}
	if res, _, err := c.FetchWithStatus(req, opts); err != nil {
		b.Fatal(err)
	} else {
		_ = res.Body.Close()
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, _, err := c.FetchWithStatus(req, opts)
		if err != nil {
			b.Fatal(err)
		}
		_ = res.Body.Close()
	}
}

func BenchmarkResponseCacheRedisHit(b *testing.B) {
	rh := startRedis(b)
	store, err := pbredis.New(pbredis.Config{Client: rh.client})
	if err != nil {
		b.Fatal(err)
	}
	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("entry.cjs", []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response("<html>ok</html>"); } };`)),
		},
	})
	defer r.Close()
	c := pbssr.NewResponseCache(r, pbssr.CacheConfig{
		Store:     store,
		Namespace: "bench",
		TTL:       time.Hour,
	})
	defer c.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/bench", nil)
	opts := pbssr.FetchOptions{Origin: "https://example.com"}
	if res, _, err := c.FetchWithStatus(req, opts); err != nil {
		b.Fatal(err)
	} else {
		_ = res.Body.Close()
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, _, err := c.FetchWithStatus(req, opts)
		if err != nil {
			b.Fatal(err)
		}
		_ = res.Body.Close()
	}
}

func BenchmarkResponseCacheLargeRedisReplicaHit(b *testing.B) {
	rh := startRedis(b)
	store, err := pbredis.New(pbredis.Config{Client: rh.client})
	if err != nil {
		b.Fatal(err)
	}
	newCache := func() (*pbssr.ResponseCache, func()) {
		r := pbssr.New(pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("entry.cjs", []byte(cachebench.BundleSource())),
			},
		})
		c := pbssr.NewResponseCache(r, pbssr.CacheConfig{
			Store:     store,
			Namespace: "bench-large",
			TTL:       time.Hour,
		})
		return c, func() {
			_ = c.Close()
			_ = r.Close()
		}
	}
	cA, closeA := newCache()
	defer closeA()
	cB, closeB := newCache()
	defer closeB()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/items", nil)
	opts := pbssr.FetchOptions{Origin: "https://example.com"}
	res, status, err := cA.FetchWithStatus(req, opts)
	if err != nil || status != pbssr.CacheMiss {
		b.Fatalf("replica A warm: status=%q err=%v", status, err)
	}
	bodyLen, readErr := io.Copy(io.Discard, res.Body)
	closeErr := res.Body.Close()
	if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || bodyLen == 0 {
		b.Fatalf("replica A warm read: status=%d bytes=%d readErr=%v closeErr=%v", res.StatusCode, bodyLen, readErr, closeErr)
	}

	// Replica B serves the large entry through Redis; verify one hit before timing.
	res, status, err = cB.FetchWithStatus(req, opts)
	if err != nil || status != pbssr.CacheHit {
		b.Fatalf("replica B warm hit: status=%q err=%v", status, err)
	}
	n, readErr := io.Copy(io.Discard, res.Body)
	closeErr = res.Body.Close()
	if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || n != bodyLen {
		b.Fatalf("replica B warm hit read: status=%d bytes=%d want=%d readErr=%v closeErr=%v", res.StatusCode, n, bodyLen, readErr, closeErr)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, status, err := cB.FetchWithStatus(req, opts)
		if err != nil || status != pbssr.CacheHit {
			b.Fatalf("hit: status=%q err=%v", status, err)
		}
		n, readErr := io.Copy(io.Discard, res.Body)
		closeErr := res.Body.Close()
		if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || n != bodyLen {
			b.Fatalf("hit read: status=%d bytes=%d want=%d readErr=%v closeErr=%v", res.StatusCode, n, bodyLen, readErr, closeErr)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(bodyLen), "page-B")
}

func BenchmarkLargeCacheDocumentRedisStoreGet(b *testing.B) {
	rh := startRedis(b)
	store, err := pbredis.New(pbredis.Config{Client: rh.client})
	if err != nil {
		b.Fatal(err)
	}
	document := cachebench.Document()
	now := time.Now()
	record := pbssr.CacheRecord{
		StatusCode:    http.StatusOK,
		Status:        "200 OK",
		Header:        http.Header{"Content-Type": {"text/html; charset=utf-8"}},
		Body:          document,
		ContentLength: int64(len(document)),
		FreshUntil:    now.Add(time.Hour),
		StaleUntil:    now.Add(time.Hour),
	}
	const namespace, scope, key = "bench-store", "scope", "large-page"
	ctx := context.Background()
	lookup, err := store.Get(ctx, namespace, scope, key)
	if err != nil || lookup.Outcome != pbssr.CacheLookupMiss {
		b.Fatalf("warm lookup: outcome=%v err=%v", lookup.Outcome, err)
	}
	outcome, err := store.Put(ctx, namespace, scope, key, lookup.Token, record)
	if err != nil || outcome != pbssr.CachePutStored {
		b.Fatalf("warm put: outcome=%v err=%v", outcome, err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := store.Get(ctx, namespace, scope, key)
		if err != nil || res.Outcome != pbssr.CacheLookupHit {
			b.Fatalf("store get: outcome=%v err=%v", res.Outcome, err)
		}
		n, readErr := io.Copy(io.Discard, bytes.NewReader(res.Record.Body))
		if readErr != nil || n != int64(len(document)) {
			b.Fatalf("store get body: bytes=%d want=%d err=%v", n, len(document), readErr)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(len(document)), "page-B")
}
