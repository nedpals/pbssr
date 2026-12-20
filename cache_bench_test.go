package pbssr

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr/internal/cachebench"
	"github.com/nedpals/playground/pbssr/runtime"
)

func newBenchCacheBundle(b *testing.B, size int) string {
	b.Helper()
	var buf bytes.Buffer
	buf.WriteString(`globalThis.__PB_SSR__ = {fetch(){ return new Response("cached-body") }};`)
	if buf.Len() < size {
		buf.WriteByte('\n')
		buf.WriteString("// ")
		buf.Write(bytes.Repeat([]byte("a"), size-buf.Len()))
	}
	path := filepath.Join(b.TempDir(), "bundle.cjs")
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		b.Fatal(err)
	}
	return path
}

func benchmarkCacheLookup(b *testing.B, devReload bool) {
	b.Helper()
	path := newBenchCacheBundle(b, 600<<10)
	bundle := runtime.BundleFile(path)
	if devReload {
		bundle = bundle.WithDevReload()
	}
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: bundle,
		},
	})
	defer r.Close()
	c := NewResponseCache(r, CacheConfig{TTL: time.Hour})
	defer c.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/items", nil)
	opts := FetchOptions{}
	res, st, err := c.FetchWithStatus(req, opts)
	if err != nil || st != CacheMiss {
		b.Fatalf("warm cache: st=%q err=%v", st, err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, st, err := c.FetchWithStatus(req, opts)
		if err != nil || st != CacheHit {
			b.Fatalf("hit: st=%q err=%v", st, err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}
}

func BenchmarkResponseCacheLookupImmutable(b *testing.B) {
	benchmarkCacheLookup(b, false)
}

func BenchmarkResponseCacheLookupDevReload(b *testing.B) {
	benchmarkCacheLookup(b, true)
}

func BenchmarkResponseCacheInvalidate(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("entry.cjs", []byte(`globalThis.__PB_SSR__ = {fetch(){ return new Response("ok") }};`)),
		},
	})
	defer r.Close()
	c := NewResponseCache(r, CacheConfig{TTL: time.Hour, MaxEntries: 1024})
	defer c.Close()

	opts := FetchOptions{Origin: "https://example.com"}
	const entries = 256
	keys := make([]string, entries)
	for i := 0; i < entries; i++ {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("https://example.com/items/%d", i), nil)
		res, _, err := c.FetchWithStatus(req, opts)
		if err != nil {
			b.Fatal(err)
		}
		_ = res.Body.Close()
		key, ok := c.Key(req, opts)
		if !ok {
			b.Fatal("expected cacheable key")
		}
		keys[i] = key
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := c.Invalidate(b.Context(), keys[i%entries]); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkResponseCacheInvalidatePrefix(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("entry.cjs", []byte(`globalThis.__PB_SSR__ = {fetch(){ return new Response("ok") }};`)),
		},
	})
	defer r.Close()
	c := NewResponseCache(r, CacheConfig{TTL: time.Hour, MaxEntries: 1024})
	defer c.Close()

	opts := FetchOptions{Origin: "https://example.com"}
	for i := 0; i < 64; i++ {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("https://example.com/items/%d", i), nil)
		res, _, err := c.FetchWithStatus(req, opts)
		if err != nil {
			b.Fatal(err)
		}
		_ = res.Body.Close()
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := c.InvalidatePrefix(b.Context(), "GET|https://example.com|/missing/"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkResponseCachePurge(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("entry.cjs", []byte(`globalThis.__PB_SSR__ = {fetch(){ return new Response("ok") }};`)),
		},
	})
	defer r.Close()
	c := NewResponseCache(r, CacheConfig{TTL: time.Hour, MaxEntries: 1024})
	defer c.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := c.Purge(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkResponseCacheLargeLocalHit(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("entry.cjs", []byte(cachebench.BundleSource())),
		},
	})
	defer r.Close()
	c := NewResponseCache(r, CacheConfig{TTL: time.Hour})
	defer c.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/items", nil)
	opts := FetchOptions{Origin: "https://example.com"}
	res, status, err := c.FetchWithStatus(req, opts)
	if err != nil || status != CacheMiss {
		b.Fatalf("warm cache: status=%q err=%v", status, err)
	}
	bodyLen, readErr := io.Copy(io.Discard, res.Body)
	closeErr := res.Body.Close()
	if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || bodyLen == 0 {
		b.Fatalf("warm cache read: status=%d bytes=%d readErr=%v closeErr=%v", res.StatusCode, bodyLen, readErr, closeErr)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, status, err := c.FetchWithStatus(req, opts)
		if err != nil || status != CacheHit {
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
