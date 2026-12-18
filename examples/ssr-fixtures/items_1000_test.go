package ssrfixtures_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/nedpals/playground/pbssr/fetch"
	pbruntime "github.com/nedpals/playground/pbssr/runtime"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
)

const (
	items1000BundlePath = "dist/items-1000.cjs"
	items1000Count      = 1000
	items1000Route      = "GET /api/items"
)

var items1000Stages = []string{"fetch", "text", "parse", "render", "full"}

type profileItem struct {
	ID       int     `json:"id"`
	Title    string  `json:"title"`
	Category string  `json:"category"`
	Price    float64 `json:"price"`
	Rating   float64 `json:"rating"`
	Stock    int     `json:"stock"`
	Summary  string  `json:"summary"`
}

type profileItemsPayload struct {
	GeneratedAt string        `json:"generatedAt"`
	Total       int           `json:"total"`
	Items       []profileItem `json:"items"`
}

var (
	profileCategories = []string{"Apparel", "Footwear", "Outdoor", "Accessories", "Training", "Recovery"}
	profileSummaries  = []string{
		"Lightweight everyday carry with breathable fabric and reinforced seams for long days.",
		"Balanced cushioning and dependable grip built for mixed terrain and rainy commutes.",
		"Compact, packable design with weather-resistant finish and quick-drying lining.",
	}
)

func buildProfilePayload(count int) profileItemsPayload {
	items := make([]profileItem, count)
	for i := range items {
		id := i + 1
		items[i] = profileItem{
			ID:       id,
			Title:    fmt.Sprintf("Field Gear Model %04d", id),
			Category: profileCategories[i%len(profileCategories)],
			Price:    float64(19+id%480) + float64(id%100)/100,
			Rating:   float64(30+id%20) / 10,
			Stock:    id % 37,
			Summary:  profileSummaries[i%len(profileSummaries)],
		}
	}
	return profileItemsPayload{
		GeneratedAt: "2026-12-15T00:00:00.000Z",
		Total:       count,
		Items:       items,
	}
}

func mustMarshalProfilePayload(tb testing.TB, payload profileItemsPayload) []byte {
	tb.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		tb.Fatalf("marshal items payload: %v", err)
	}
	return raw
}

func buildEscapingProfilePayload(count int) profileItemsPayload {
	items := make([]profileItem, count)
	for i := range items {
		id := i + 1
		items[i] = profileItem{
			ID:       id,
			Title:    fmt.Sprintf("Field <Gear> & \"Model\" 'é' %04d 🧵🚀 東京", id),
			Category: `Outdoor & <Camp> "Gear" 'Café' 中文`,
			Price:    float64(19+id%480) + float64(id%100)/100,
			Rating:   float64(30+id%20) / 10,
			Stock:    id % 37,
			Summary:  `Lightweight <b>carry</b> & "weather" 'ready' </script><img src=x onerror=alert(1)> Café naïve 日本語 🔥`,
		}
	}
	return profileItemsPayload{
		GeneratedAt: `2026-12-15T00:00:00.000Z & "<safe>" '東京'`,
		Total:       count,
		Items:       items,
	}
}

func marshalProfilePayloadNoEscapeHTML(payload profileItemsPayload) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(payload); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func mustMarshalProfilePayloadNoEscapeHTML(tb testing.TB, payload profileItemsPayload) []byte {
	tb.Helper()
	raw, err := marshalProfilePayloadNoEscapeHTML(payload)
	if err != nil {
		tb.Fatalf("marshal escaping items payload: %v", err)
	}
	return raw
}

var (
	escapingItemsPayloadOnce sync.Once
	escapingItemsPayloadRaw  []byte
)

func items1000EscapingPayloadRaw() []byte {
	escapingItemsPayloadOnce.Do(func() {
		raw, err := marshalProfilePayloadNoEscapeHTML(buildEscapingProfilePayload(items1000Count))
		if err != nil {
			panic(fmt.Sprintf("marshal escaping items payload: %v", err))
		}
		escapingItemsPayloadRaw = raw
	})
	return escapingItemsPayloadRaw
}

func newItems1000Handler(payloadRaw []byte) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/items", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		raw := payloadRaw
		if r.URL.Query().Get("charset") == "escape" {
			raw = items1000EscapingPayloadRaw()
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		_, _ = w.Write(raw)
	})
	return mux
}

func newItems1000Renderer(payloadRaw []byte) *pbssr.Renderer {
	return itemsRenderer(payloadRaw, pbruntime.Pooled())
}
func itemsRenderer(payloadRaw []byte, e pbruntime.Execution) *pbssr.Renderer {
	return itemsForBundle(payloadRaw, items1000BundlePath, e)
}

func newItems1000RendererForBundle(payloadRaw []byte, bundlePath string) *pbssr.Renderer {
	return itemsForBundle(payloadRaw, bundlePath, pbruntime.Pooled())
}
func itemsForBundle(payloadRaw []byte, bundlePath string, e pbruntime.Execution) *pbssr.Renderer {
	return itemsForBundleSource(payloadRaw, pbruntime.BundleFile(bundlePath), e)
}

func itemsRendererDevReload(payloadRaw []byte, e pbruntime.Execution) *pbssr.Renderer {
	return itemsForBundleSource(payloadRaw, pbruntime.BundleFile(items1000BundlePath).WithDevReload(), e)
}

func itemsForBundleSource(payloadRaw []byte, bundle pbruntime.Bundle, e pbruntime.Execution) *pbssr.Renderer {
	return pbssr.New(pbssr.Config{
		Runtime: pbruntime.Config{
			Bundle:         bundle,
			RenderTimeout:  10 * time.Second,
			Execution:      e,
			MaxConcurrent:  4,
			AcquireTimeout: 5 * time.Second,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes(items1000Route),
			Handler:    newItems1000Handler(payloadRaw),
		},
	})
}

func parseServerTiming(header string) map[string]float64 {
	out := make(map[string]float64)
	for _, entry := range strings.Split(header, ",") {
		fields := strings.Split(strings.TrimSpace(entry), ";")
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimSpace(fields[0])
		for _, field := range fields[1:] {
			field = strings.TrimSpace(field)
			if value, ok := strings.CutPrefix(field, "dur="); ok {
				if ms, err := strconv.ParseFloat(value, 64); err == nil {
					out[name] = ms
				}
			}
		}
	}
	return out
}

func items1000Request(stage string) *http.Request {
	target := "http://127.0.0.1/"
	if stage != "" {
		target += "?stage=" + stage
	}
	return httptest.NewRequest(http.MethodGet, target, nil)
}

func items1000CacheMissRequest(id int) *http.Request {
	return httptest.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1/?cache-miss=%d", id), nil)
}

func newItems1000Cache(r *pbssr.Renderer) *pbssr.ResponseCache {
	return pbssr.NewResponseCache(r, pbssr.CacheConfig{TTL: time.Hour})
}

func warmItems1000Cache(tb testing.TB, cache *pbssr.ResponseCache, opts pbssr.FetchOptions) int {
	tb.Helper()
	res, status, err := cache.FetchWithStatus(items1000Request("full"), opts)
	if err != nil {
		tb.Fatalf("warm items cache: %v", err)
	}
	bodyLen, readErr := io.Copy(io.Discard, res.Body)
	closeErr := res.Body.Close()
	if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK {
		tb.Fatalf("warm items cache read: status=%d bytes=%d readErr=%v closeErr=%v", res.StatusCode, bodyLen, readErr, closeErr)
	}
	if status != pbssr.CacheMiss {
		tb.Fatalf("warm items cache status = %q, want %q", status, pbssr.CacheMiss)
	}
	return int(bodyLen)
}

func TestItems1000Page(t *testing.T) {
	ensureBuilt(t)
	payloadRaw := mustMarshalProfilePayload(t, buildProfilePayload(items1000Count))
	r := newItems1000Renderer(payloadRaw)
	t.Cleanup(func() { _ = r.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.Warmup(ctx, 1); err != nil {
		t.Fatalf("warmup items page: %v", err)
	}

	req := items1000Request("full")
	res, err := r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("fetch items page: %v", err)
	}
	body, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if err != nil {
		t.Fatalf("read items page: %v", err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("content-type = %q, want text/html", ct)
	}
	html := string(body)
	if !strings.Contains(html, "<title>Items (1000)</title>") {
		t.Fatalf("missing title in rendered page")
	}
	if !strings.Contains(html, `data-total="1000"`) {
		t.Fatalf("missing data-total=1000 marker")
	}
	if got := strings.Count(html, "data-item-id="); got != items1000Count {
		t.Fatalf("rendered items = %d, want %d", got, items1000Count)
	}
	if !strings.Contains(html, `<script id="__PB_SSR_DATA__" type="application/json">`) {
		t.Fatalf("missing SSR bootstrap script")
	}

	timings := parseServerTiming(res.Header.Get("Server-Timing"))
	for _, name := range []string{"fetch", "text", "parse", "render", "serialize", "total"} {
		if _, ok := timings[name]; !ok {
			t.Fatalf("Server-Timing missing %q phase: %q", name, res.Header.Get("Server-Timing"))
		}
	}
	if timings["total"] <= 0 {
		t.Fatalf("Server-Timing total = %v, want > 0", timings["total"])
	}
}

func TestItems1000CachedPath(t *testing.T) {
	ensureBuilt(t)
	payloadRaw := mustMarshalProfilePayload(t, buildProfilePayload(items1000Count))

	for _, tc := range []struct {
		name      string
		opts      pbssr.FetchOptions
		pooled    bool
		devReload bool
	}{
		{
			name:   "pooled",
			opts:   pbssr.FetchOptions{},
			pooled: true,
		},
		{
			name: "fresh",
			opts: pbssr.FetchOptions{},
		},
		{
			name:      "pooled-dev-reload",
			opts:      pbssr.FetchOptions{},
			pooled:    true,
			devReload: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			execution := pbruntime.Fresh()
			if tc.pooled {
				execution = pbruntime.Pooled()
			}
			var r *pbssr.Renderer
			if tc.devReload {
				r = itemsRendererDevReload(payloadRaw, execution)
			} else {
				r = itemsRenderer(payloadRaw, execution)
			}
			t.Cleanup(func() { _ = r.Close() })

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if tc.pooled {
				if err := r.Warmup(ctx, 1); err != nil {
					t.Fatalf("warmup items renderer: %v", err)
				}
			} else if err := r.Validate(ctx); err != nil {
				t.Fatalf("validate items renderer: %v", err)
			}

			cache := newItems1000Cache(r)
			t.Cleanup(func() { _ = cache.Close() })

			fetch := func() ([]byte, pbssr.CacheStatus) {
				t.Helper()
				res, status, err := cache.FetchWithStatus(items1000Request("full"), tc.opts)
				if err != nil {
					t.Fatalf("cached fetch: %v", err)
				}
				body, readErr := io.ReadAll(res.Body)
				closeErr := res.Body.Close()
				if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK {
					t.Fatalf("cached read: status=%d readErr=%v closeErr=%v", res.StatusCode, readErr, closeErr)
				}
				return body, status
			}

			first, firstStatus := fetch()
			if firstStatus != pbssr.CacheMiss {
				t.Fatalf("first fetch status = %q, want %q", firstStatus, pbssr.CacheMiss)
			}
			beforeHit := r.Stats()
			second, secondStatus := fetch()
			if secondStatus != pbssr.CacheHit {
				t.Fatalf("second fetch status = %q, want %q", secondStatus, pbssr.CacheHit)
			}
			afterHit := r.Stats()
			if afterHit.TotalRenders != beforeHit.TotalRenders || afterHit.VMCreations != beforeHit.VMCreations {
				t.Fatalf("cache hit changed runtime stats: before=%+v after=%+v", beforeHit, afterHit)
			}
			if !bytes.Equal(first, second) {
				t.Fatalf("cached response differs from rendered response")
			}
			if got := strings.Count(string(second), "data-item-id="); got != items1000Count {
				t.Fatalf("cached page rendered items = %d, want %d", got, items1000Count)
			}
			stats := cache.Stats()
			if stats.Hits != 1 || stats.Misses != 1 || stats.Entries != 1 || stats.Bytes != int64(len(second)) {
				t.Fatalf("unexpected cache stats: %+v (body=%d)", stats, len(second))
			}
		})
	}
}

func newItems1000BenchRenderer(b *testing.B, payloadRaw []byte) *pbssr.Renderer {
	b.Helper()
	ensureBuilt(b)
	r := newItems1000Renderer(payloadRaw)
	b.Cleanup(func() { _ = r.Close() })
	return r
}

func runItems1000Fetch(b *testing.B, r *pbssr.Renderer, stage string) int {
	b.Helper()
	opts := pbssr.FetchOptions{}
	var lastLen int
	for i := 0; i < b.N; i++ {
		res, err := r.Fetch(items1000Request(stage), opts)
		if err != nil {
			b.Fatalf("fetch stage %q: %v", stage, err)
		}
		n, readErr := io.Copy(io.Discard, res.Body)
		closeErr := res.Body.Close()
		if readErr != nil {
			b.Fatalf("read stage %q: %v", stage, readErr)
		}
		if closeErr != nil {
			b.Fatalf("close stage %q: %v", stage, closeErr)
		}
		if res.StatusCode != http.StatusOK {
			b.Fatalf("stage %q status = %d, want 200", stage, res.StatusCode)
		}
		lastLen = int(n)
	}
	return lastLen
}

func BenchmarkItems1000FullPooled(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	r := newItems1000BenchRenderer(b, payloadRaw)
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatalf("warmup: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	bodyLen := runItems1000Fetch(b, r, "full")
	b.StopTimer()
	b.ReportMetric(float64(len(payloadRaw)), "json-B")
	b.ReportMetric(float64(bodyLen), "page-B")
}

func BenchmarkItems1000FullFresh(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	ensureBuilt(b)
	r := itemsRenderer(payloadRaw, pbruntime.Fresh())
	defer r.Close()
	if err := r.Validate(context.Background()); err != nil {
		b.Fatalf("validate: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	bodyLen := runItems1000Fetch(b, r, "full")
	b.StopTimer()
	b.ReportMetric(float64(len(payloadRaw)), "json-B")
	b.ReportMetric(float64(bodyLen), "page-B")
}

func BenchmarkItems1000FullParallel(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	r := newItems1000BenchRenderer(b, payloadRaw)
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatalf("warmup: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		opts := pbssr.FetchOptions{}
		for pb.Next() {
			res, err := r.Fetch(items1000Request("full"), opts)
			if err != nil {
				b.Errorf("fetch: %v", err)
				return
			}
			n, readErr := io.Copy(io.Discard, res.Body)
			closeErr := res.Body.Close()
			if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || n == 0 {
				b.Errorf("read: status=%d bytes=%d bodyErr=%v closeErr=%v", res.StatusCode, n, readErr, closeErr)
				return
			}
		}
	})
}

func runItems1000CachedHit(b *testing.B, cache *pbssr.ResponseCache, opts pbssr.FetchOptions, pageLen int) {
	b.Helper()
	for i := 0; i < b.N; i++ {
		res, status, err := cache.FetchWithStatus(items1000Request("full"), opts)
		if err != nil {
			b.Fatalf("cached hit fetch: %v", err)
		}
		n, readErr := io.Copy(io.Discard, res.Body)
		closeErr := res.Body.Close()
		if status != pbssr.CacheHit {
			b.Fatalf("cached hit status = %q, want %q", status, pbssr.CacheHit)
		}
		if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || n != int64(pageLen) {
			b.Fatalf("cached hit read: status=%d bytes=%d want=%d readErr=%v closeErr=%v", res.StatusCode, n, pageLen, readErr, closeErr)
		}
	}
}

func BenchmarkItems1000FullCachedHit(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	r := newItems1000BenchRenderer(b, payloadRaw)
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatalf("warmup: %v", err)
	}
	cache := newItems1000Cache(r)
	b.Cleanup(func() { _ = cache.Close() })

	opts := pbssr.FetchOptions{}
	pageLen := warmItems1000Cache(b, cache, opts)

	b.ReportAllocs()
	b.ResetTimer()
	runItems1000CachedHit(b, cache, opts, pageLen)
	b.StopTimer()
	b.ReportMetric(float64(len(payloadRaw)), "json-B")
	b.ReportMetric(float64(pageLen), "page-B")
}

func BenchmarkItems1000FullCachedHitParallel(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	r := newItems1000BenchRenderer(b, payloadRaw)
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatalf("warmup: %v", err)
	}
	cache := newItems1000Cache(r)
	b.Cleanup(func() { _ = cache.Close() })

	opts := pbssr.FetchOptions{}
	pageLen := warmItems1000Cache(b, cache, opts)

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			res, status, err := cache.FetchWithStatus(items1000Request("full"), opts)
			if err != nil {
				b.Errorf("cached parallel hit fetch: %v", err)
				return
			}
			n, readErr := io.Copy(io.Discard, res.Body)
			closeErr := res.Body.Close()
			if status != pbssr.CacheHit || readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || n != int64(pageLen) {
				b.Errorf("cached parallel hit read: statusKind=%q status=%d bytes=%d want=%d readErr=%v closeErr=%v", status, res.StatusCode, n, pageLen, readErr, closeErr)
				return
			}
		}
	})
	b.StopTimer()
	b.ReportMetric(float64(len(payloadRaw)), "json-B")
	b.ReportMetric(float64(pageLen), "page-B")
}

func BenchmarkItems1000FullCachedHitDevReload(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	ensureBuilt(b)
	r := itemsRendererDevReload(payloadRaw, pbruntime.Pooled())
	b.Cleanup(func() { _ = r.Close() })
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatalf("warmup: %v", err)
	}
	cache := newItems1000Cache(r)
	b.Cleanup(func() { _ = cache.Close() })

	opts := pbssr.FetchOptions{}
	pageLen := warmItems1000Cache(b, cache, opts)

	b.ReportAllocs()
	b.ResetTimer()
	runItems1000CachedHit(b, cache, opts, pageLen)
	b.StopTimer()
	b.ReportMetric(float64(len(payloadRaw)), "json-B")
	b.ReportMetric(float64(pageLen), "page-B")
}

func BenchmarkItems1000FullCachedHitDevReloadParallel(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	ensureBuilt(b)
	r := itemsRendererDevReload(payloadRaw, pbruntime.Pooled())
	b.Cleanup(func() { _ = r.Close() })
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatalf("warmup: %v", err)
	}
	cache := newItems1000Cache(r)
	b.Cleanup(func() { _ = cache.Close() })

	opts := pbssr.FetchOptions{}
	pageLen := warmItems1000Cache(b, cache, opts)

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			res, status, err := cache.FetchWithStatus(items1000Request("full"), opts)
			if err != nil {
				b.Errorf("cached parallel dev-reload hit fetch: %v", err)
				return
			}
			n, readErr := io.Copy(io.Discard, res.Body)
			closeErr := res.Body.Close()
			if status != pbssr.CacheHit || readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || n != int64(pageLen) {
				b.Errorf("cached parallel dev-reload hit read: statusKind=%q status=%d bytes=%d want=%d readErr=%v closeErr=%v", status, res.StatusCode, n, pageLen, readErr, closeErr)
				return
			}
		}
	})
	b.StopTimer()
	b.ReportMetric(float64(len(payloadRaw)), "json-B")
	b.ReportMetric(float64(pageLen), "page-B")
}

func runItems1000CachedMiss(b *testing.B, cache *pbssr.ResponseCache, opts pbssr.FetchOptions) int {
	b.Helper()
	var pageLen int64
	for i := 0; i < b.N; i++ {
		res, status, err := cache.FetchWithStatus(items1000CacheMissRequest(i), opts)
		if err != nil {
			b.Fatalf("cached miss fetch: %v", err)
		}
		n, readErr := io.Copy(io.Discard, res.Body)
		closeErr := res.Body.Close()
		if status != pbssr.CacheMiss {
			b.Fatalf("cached miss status = %q, want %q", status, pbssr.CacheMiss)
		}
		if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || n == 0 {
			b.Fatalf("cached miss read: status=%d bytes=%d readErr=%v closeErr=%v", res.StatusCode, n, readErr, closeErr)
		}
		if i == 0 {
			pageLen = n
		} else if n != pageLen {
			b.Fatalf("cached miss bytes = %d, want %d", n, pageLen)
		}
	}
	return int(pageLen)
}

func BenchmarkItems1000FullCachedMissPooled(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	r := newItems1000BenchRenderer(b, payloadRaw)
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatalf("warmup: %v", err)
	}
	cache := newItems1000Cache(r)
	b.Cleanup(func() { _ = cache.Close() })

	b.ReportAllocs()
	b.ResetTimer()
	pageLen := runItems1000CachedMiss(b, cache, pbssr.FetchOptions{})
	b.StopTimer()
	b.ReportMetric(float64(len(payloadRaw)), "json-B")
	b.ReportMetric(float64(pageLen), "page-B")
}

func BenchmarkItems1000FullCachedMissFresh(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	ensureBuilt(b)
	r := itemsRenderer(payloadRaw, pbruntime.Fresh())
	defer r.Close()
	if err := r.Validate(context.Background()); err != nil {
		b.Fatalf("validate: %v", err)
	}
	cache := newItems1000Cache(r)
	b.Cleanup(func() { _ = cache.Close() })

	b.ReportAllocs()
	b.ResetTimer()
	pageLen := runItems1000CachedMiss(b, cache, pbssr.FetchOptions{})
	b.StopTimer()
	b.ReportMetric(float64(len(payloadRaw)), "json-B")
	b.ReportMetric(float64(pageLen), "page-B")
}

func BenchmarkItems1000StagesPooled(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	for _, stage := range items1000Stages[:len(items1000Stages)-1] {
		b.Run(stage, func(b *testing.B) {
			r := newItems1000BenchRenderer(b, payloadRaw)
			if err := r.Warmup(context.Background(), 4); err != nil {
				b.Fatalf("warmup: %v", err)
			}

			b.ReportAllocs()
			b.ResetTimer()
			bodyLen := runItems1000Fetch(b, r, stage)
			b.StopTimer()
			b.ReportMetric(float64(len(payloadRaw)), "json-B")
			b.ReportMetric(float64(bodyLen), "body-B")
		})
	}
}

type durationSummary struct {
	Mean, Min, P50, P95, Max float64
}

func summarizeDurations(samples []float64) durationSummary {
	if len(samples) == 0 {
		return durationSummary{}
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	var total float64
	for _, sample := range sorted {
		total += sample
	}
	idx := func(percentile float64) float64 {
		i := int(percentile * float64(len(sorted)-1))
		if i < 0 {
			i = 0
		}
		if i >= len(sorted) {
			i = len(sorted) - 1
		}
		return sorted[i]
	}
	return durationSummary{
		Mean: total / float64(len(sorted)),
		Min:  sorted[0],
		P50:  idx(0.50),
		P95:  idx(0.95),
		Max:  sorted[len(sorted)-1],
	}
}

func envInt(name string, fallback int) int {
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

// TestProfileItems1000 prints a small, repeatable measurement report for the
// 1000-item page. Run it through scripts/profile-1000-items.sh, or set
// PBSSR_PROFILE_ITEMS=1 and run go test -run '^TestProfileItems1000$' -v .
func TestProfileItems1000(t *testing.T) {
	if os.Getenv("PBSSR_PROFILE_ITEMS") != "1" {
		t.Skip("set PBSSR_PROFILE_ITEMS=1 or run scripts/profile-1000-items.sh")
	}
	ensureBuilt(t)
	iterations := envInt("PBSSR_PROFILE_ITERS", 20)
	warmupRenders := envInt("PBSSR_PROFILE_WARMUP", 2)
	payload := buildProfilePayload(items1000Count)
	payloadRaw := mustMarshalProfilePayload(t, payload)
	r := newItems1000Renderer(payloadRaw)
	t.Cleanup(func() { _ = r.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := r.Warmup(ctx, 4); err != nil {
		t.Fatalf("warmup: %v", err)
	}
	cacheOpts := pbssr.FetchOptions{}
	cache := newItems1000Cache(r)
	t.Cleanup(func() { _ = cache.Close() })
	cachedPageBytes := warmItems1000Cache(t, cache, cacheOpts)

	before := r.Stats()
	var heapBefore runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&heapBefore)

	var pageBytes int
	rows := make(map[string]map[string]durationSummary, len(items1000Stages))
	wall := make(map[string]durationSummary, len(items1000Stages))
	for _, stage := range items1000Stages {
		phases := make(map[string][]float64)
		wallSamples := make([]float64, 0, iterations)
		opts := pbssr.FetchOptions{}
		for i := 0; i < warmupRenders+iterations; i++ {
			start := time.Now()
			res, err := r.Fetch(items1000Request(stage), opts)
			if err != nil {
				t.Fatalf("stage %q render %d: %v", stage, i, err)
			}
			body, readErr := io.ReadAll(res.Body)
			closeErr := res.Body.Close()
			elapsed := time.Since(start)
			if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK {
				t.Fatalf("stage %q render %d: status=%d readErr=%v closeErr=%v", stage, i, res.StatusCode, readErr, closeErr)
			}
			if i < warmupRenders {
				continue
			}
			wallSamples = append(wallSamples, float64(elapsed.Nanoseconds())/1e6)
			for name, ms := range parseServerTiming(res.Header.Get("Server-Timing")) {
				phases[name] = append(phases[name], ms)
			}
			if stage == "full" {
				pageBytes = len(body)
			}
		}
		rows[stage] = make(map[string]durationSummary, len(phases))
		for name, samples := range phases {
			rows[stage][name] = summarizeDurations(samples)
		}
		wall[stage] = summarizeDurations(wallSamples)
	}

	cachedWallSamples := make([]float64, 0, iterations)
	for i := 0; i < iterations; i++ {
		start := time.Now()
		res, status, err := cache.FetchWithStatus(items1000Request("full"), cacheOpts)
		if err != nil {
			t.Fatalf("cached hit %d: %v", i, err)
		}
		n, readErr := io.Copy(io.Discard, res.Body)
		closeErr := res.Body.Close()
		elapsed := time.Since(start)
		if status != pbssr.CacheHit {
			t.Fatalf("cached hit %d status = %q, want %q", i, status, pbssr.CacheHit)
		}
		if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || int(n) != cachedPageBytes {
			t.Fatalf("cached hit %d read: status=%d bytes=%d want=%d readErr=%v closeErr=%v", i, res.StatusCode, n, cachedPageBytes, readErr, closeErr)
		}
		cachedWallSamples = append(cachedWallSamples, float64(elapsed.Nanoseconds())/1e6)
	}
	cachedWall := summarizeDurations(cachedWallSamples)
	cacheStats := cache.Stats()
	if cachedPageBytes != pageBytes {
		t.Fatalf("cached page bytes = %d, rendered page bytes = %d", cachedPageBytes, pageBytes)
	}

	var heapAfter runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&heapAfter)
	after := r.Stats()

	t.Logf("go=%s gomaxprocs=%d items=%d json=%dB page=%dB iterations=%d warmup=%d",
		runtime.Version(), runtime.GOMAXPROCS(0), items1000Count, len(payloadRaw), pageBytes, iterations, warmupRenders)
	t.Logf("stats: renders=%d vm_creations=%d vm_recycles=%d idle_vms=%d heap_delta=%dB",
		after.TotalRenders-before.TotalRenders,
		after.VMCreations-before.VMCreations,
		after.VMRecycles-before.VMRecycles,
		after.IdleVMs,
		int64(heapAfter.HeapAlloc)-int64(heapBefore.HeapAlloc))
	t.Logf("stage        wall-p50  wall-p95 | fetch-p50 text-p50 parse-p50 render-p50 serialize-p50 total-p50 (JS ms)")
	for _, stage := range items1000Stages {
		phase := func(name string) float64 {
			if summary, ok := rows[stage][name]; ok {
				return summary.P50
			}
			return 0
		}
		t.Logf("%-12s %8.3f %9.3f | %9.3f %8.3f %9.3f %10.3f %13.3f %9.3f",
			stage,
			wall[stage].P50, wall[stage].P95,
			phase("fetch"), phase("text"), phase("parse"), phase("render"), phase("serialize"), phase("total"))
	}
	t.Logf("full-stage wall (ms): %+v", wall["full"])
	t.Logf("full-stage phases (ms): fetch=%+v text=%+v parse=%+v render=%+v serialize=%+v total=%+v",
		rows["full"]["fetch"], rows["full"]["text"], rows["full"]["parse"], rows["full"]["render"], rows["full"]["serialize"], rows["full"]["total"])
	cacheSpeedup := 0.0
	if cachedWall.P50 > 0 {
		cacheSpeedup = wall["full"].P50 / cachedWall.P50
	}
	t.Logf("cached-hit: wall-p50=%.4fms wall-p95=%.4fms body=%dB hits=%d misses=%d entries=%d bytes=%d full-vs-cached-p50=%.1fx",
		cachedWall.P50, cachedWall.P95, cachedPageBytes,
		cacheStats.Hits, cacheStats.Misses, cacheStats.Entries, cacheStats.Bytes, cacheSpeedup)
	t.Logf("cached-hit wall (ms): %+v", cachedWall)
}
