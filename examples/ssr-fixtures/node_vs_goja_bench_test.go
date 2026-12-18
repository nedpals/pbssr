package ssrfixtures_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	pbruntime "github.com/nedpals/playground/pbssr/runtime"
)

type nodeVsGojaVariant struct {
	name       string
	bundlePath string
}

var nodeVsGojaVariants = []nodeVsGojaVariant{
	{name: "react", bundlePath: items1000BundlePath},
	{name: "preact", bundlePath: items1000PreactBundlePath},
	{name: "plain", bundlePath: items1000PlainBundlePath},
}

func nodeVsGojaRenderer(tb testing.TB, payloadRaw []byte, bundlePath string, execution pbruntime.Execution) *pbssr.Renderer {
	tb.Helper()
	r := pbssr.New(pbssr.Config{
		Runtime: pbruntime.Config{
			Bundle:         pbruntime.BundleFile(bundlePath),
			RenderTimeout:  10 * time.Second,
			Execution:      execution,
			MaxConcurrent:  4,
			AcquireTimeout: 5 * time.Second,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes(items1000Route),
			Handler:    newItems1000Handler(payloadRaw),
		},
	})
	tb.Cleanup(func() { _ = r.Close() })
	return r
}

func drainNodeVsGojaFetch(tb testing.TB, r *pbssr.Renderer, req *http.Request) int {
	tb.Helper()
	res, err := r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		tb.Fatalf("fetch: %v", err)
	}
	n, readErr := io.Copy(io.Discard, res.Body)
	closeErr := res.Body.Close()
	if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || n == 0 {
		tb.Fatalf("read: status=%d bytes=%d readErr=%v closeErr=%v", res.StatusCode, n, readErr, closeErr)
	}
	return int(n)
}

func drainNodeVsGojaCacheHit(tb testing.TB, cache *pbssr.ResponseCache, req *http.Request, wantBytes int) {
	tb.Helper()
	res, status, err := cache.FetchWithStatus(req, pbssr.FetchOptions{})
	if err != nil {
		tb.Fatalf("cached fetch: %v", err)
	}
	n, readErr := io.Copy(io.Discard, res.Body)
	closeErr := res.Body.Close()
	if status != pbssr.CacheHit {
		tb.Fatalf("cache status = %q, want %q", status, pbssr.CacheHit)
	}
	if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || int(n) != wantBytes {
		tb.Fatalf("read: status=%d bytes=%d want=%d readErr=%v closeErr=%v", res.StatusCode, n, wantBytes, readErr, closeErr)
	}
}

func nodeVsGojaRequest(items int) *http.Request {
	return items1000VariantRequest(items1000RenderVariant{limit: items})
}

// BenchmarkNodeVsGojaAllocs measures Go allocations for the PBSSR modes used by
// scripts/bench-node-vs-goja.sh. Run with -benchmem and a fixed iteration count.
func BenchmarkNodeVsGojaAllocs(b *testing.B) {
	ensureBuilt(b)
	for _, items := range []int{20, 1000} {
		payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items))
		for _, variant := range nodeVsGojaVariants {
			for _, mode := range []string{"fresh", "pooled", "cache-hit"} {
				name := fmt.Sprintf("%d/%s/%s", items, variant.name, mode)
				b.Run(name, func(b *testing.B) {
					req := nodeVsGojaRequest(items)
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()

					if mode == "cache-hit" {
						r := nodeVsGojaRenderer(b, payloadRaw, variant.bundlePath, pbruntime.PoolConfig{MaxIdle: 4, Warmup: 2})
						if err := r.Warmup(ctx, 2); err != nil {
							b.Fatalf("warmup: %v", err)
						}
						cache := pbssr.NewResponseCache(r, pbssr.CacheConfig{
							Allow: func(req *http.Request) bool {
								return req.Method == http.MethodGet && req.URL.Path == "/"
							},
							TTL: time.Hour,
						})
						b.Cleanup(func() { _ = cache.Close() })
						res, status, err := cache.FetchWithStatus(req, pbssr.FetchOptions{})
						if err != nil {
							b.Fatalf("warm cache: %v", err)
						}
						wantBytes, readErr := io.Copy(io.Discard, res.Body)
						closeErr := res.Body.Close()
						if readErr != nil || closeErr != nil || status != pbssr.CacheMiss || res.StatusCode != http.StatusOK {
							b.Fatalf("warm cache read: statusKind=%q status=%d bytes=%d readErr=%v closeErr=%v", status, res.StatusCode, wantBytes, readErr, closeErr)
						}
						b.ReportAllocs()
						b.ResetTimer()
						for i := 0; i < b.N; i++ {
							drainNodeVsGojaCacheHit(b, cache, req, int(wantBytes))
						}
						b.StopTimer()
						b.ReportMetric(float64(len(payloadRaw)), "json-B")
						b.ReportMetric(float64(wantBytes), "page-B")
						return
					}

					var execution pbruntime.Execution = pbruntime.Fresh()
					if mode == "pooled" {
						execution = pbruntime.PoolConfig{MaxIdle: 4, Warmup: 2}
					}
					r := nodeVsGojaRenderer(b, payloadRaw, variant.bundlePath, execution)
					if mode == "fresh" {
						if err := r.Validate(ctx); err != nil {
							b.Fatalf("validate: %v", err)
						}
					} else if err := r.Warmup(ctx, 2); err != nil {
						b.Fatalf("warmup: %v", err)
					}
					pageBytes := drainNodeVsGojaFetch(b, r, req)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						drainNodeVsGojaFetch(b, r, req)
					}
					b.StopTimer()
					b.ReportMetric(float64(len(payloadRaw)), "json-B")
					b.ReportMetric(float64(pageBytes), "page-B")
				})
			}
		}
	}
}
