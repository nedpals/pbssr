package redis_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	pbredis "github.com/nedpals/playground/pbssr/cache/redis"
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
