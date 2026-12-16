package ssrfixtures_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
)

const (
	items1000PreactBundlePath = "dist/items-1000-preact.cjs"
	items1000PlainBundlePath  = "dist/items-1000-plain.cjs"
	items1000StreamBundlePath = "dist/items-1000-stream.cjs"
	items1000PaginatedCount   = 100
)

type items1000RenderVariant struct {
	name       string
	bundlePath string
	limit      int
	wantItems  int
}

var items1000RenderVariants = []items1000RenderVariant{
	{name: "react", bundlePath: items1000BundlePath, wantItems: items1000Count},
	{name: "preact", bundlePath: items1000PreactBundlePath, wantItems: items1000Count},
	{name: "plain", bundlePath: items1000PlainBundlePath, wantItems: items1000Count},
	{name: "react-limit-100", bundlePath: items1000BundlePath, limit: items1000PaginatedCount, wantItems: items1000PaginatedCount},
}

func items1000VariantRequest(variant items1000RenderVariant) *http.Request {
	target := "http://127.0.0.1/"
	if variant.limit > 0 {
		target = fmt.Sprintf("http://127.0.0.1/?limit=%d", variant.limit)
	}
	return httptest.NewRequest(http.MethodGet, target, nil)
}

type items1000TTFBWriter struct {
	header     http.Header
	status     int
	body       bytes.Buffer
	capture    bool
	bytes      int64
	writes     int
	flushes    int
	started    time.Time
	firstWrite time.Time
}

func newItems1000TTFBWriter(capture bool) *items1000TTFBWriter {
	return &items1000TTFBWriter{
		header:  make(http.Header, 8),
		capture: capture,
		started: time.Now(),
	}
}

func (w *items1000TTFBWriter) Header() http.Header { return w.header }
func (w *items1000TTFBWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *items1000TTFBWriter) Write(p []byte) (int, error) {
	if w.firstWrite.IsZero() {
		w.firstWrite = time.Now()
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.bytes += int64(len(p))
	w.writes++
	if w.capture {
		_, _ = w.body.Write(p)
	}
	return len(p), nil
}
func (w *items1000TTFBWriter) Flush() {
	w.flushes++
}

func (w *items1000TTFBWriter) timeToFirstByte() time.Duration {
	if w.firstWrite.IsZero() {
		return 0
	}
	return w.firstWrite.Sub(w.started)
}

func (w *items1000TTFBWriter) totalDuration() time.Duration {
	return time.Since(w.started)
}

func TestItems1000RenderVariants(t *testing.T) {
	ensureBuilt(t)
	payloadRaw := mustMarshalProfilePayload(t, buildProfilePayload(items1000Count))

	for _, variant := range items1000RenderVariants {
		t.Run(variant.name, func(t *testing.T) {
			r := newItems1000RendererForBundle(payloadRaw, variant.bundlePath)
			t.Cleanup(func() { _ = r.Close() })

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := r.Warmup(ctx, 1); err != nil {
				t.Fatalf("warmup %s: %v", variant.name, err)
			}

			res, err := r.Fetch(items1000VariantRequest(variant), pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}})
			if err != nil {
				t.Fatalf("fetch %s: %v", variant.name, err)
			}
			body, readErr := io.ReadAll(res.Body)
			_ = res.Body.Close()
			if readErr != nil {
				t.Fatalf("read %s: %v", variant.name, readErr)
			}
			if res.StatusCode != http.StatusOK {
				t.Fatalf("%s status = %d, want 200", variant.name, res.StatusCode)
			}
			if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
				t.Fatalf("%s content-type = %q, want text/html", variant.name, ct)
			}
			html := string(body)
			if got := strings.Count(html, "data-item-id="); got != variant.wantItems {
				t.Fatalf("%s rendered items = %d, want %d", variant.name, got, variant.wantItems)
			}
			if wantTitle := fmt.Sprintf("<title>Items (%d)</title>", variant.wantItems); !strings.Contains(html, wantTitle) {
				t.Fatalf("%s missing %q", variant.name, wantTitle)
			}
			if !strings.Contains(html, `<script id="__PB_SSR_DATA__" type="application/json">`) {
				t.Fatalf("%s missing SSR bootstrap script", variant.name)
			}
			timings := parseServerTiming(res.Header.Get("Server-Timing"))
			for _, name := range []string{"fetch", "text", "parse", "render", "serialize", "total"} {
				if _, ok := timings[name]; !ok {
					t.Fatalf("%s Server-Timing missing %q phase: %q", variant.name, name, res.Header.Get("Server-Timing"))
				}
			}
		})
	}
}

func newItems1000StreamRenderer(payloadRaw []byte) *pbssr.Renderer {
	return newItems1000RendererForBundle(payloadRaw, items1000StreamBundlePath)
}

func serveItems1000Stream(tb testing.TB, r *pbssr.Renderer, capture bool) *items1000TTFBWriter {
	tb.Helper()
	w := newItems1000TTFBWriter(capture)
	if err := r.ServeFetch(w, items1000VariantRequest(items1000RenderVariant{}), pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}}); err != nil {
		tb.Fatalf("ServeFetch stream: %v", err)
	}
	if w.status != http.StatusOK || w.bytes == 0 {
		tb.Fatalf("stream response: status=%d bytes=%d writes=%d", w.status, w.bytes, w.writes)
	}
	return w
}

func TestItems1000StreamingTTFB(t *testing.T) {
	ensureBuilt(t)
	payloadRaw := mustMarshalProfilePayload(t, buildProfilePayload(items1000Count))
	r := newItems1000StreamRenderer(payloadRaw)
	t.Cleanup(func() { _ = r.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.Warmup(ctx, 1); err != nil {
		t.Fatalf("warmup stream renderer: %v", err)
	}

	w := serveItems1000Stream(t, r, true)
	ttfb := w.timeToFirstByte()
	total := w.totalDuration()
	html := w.body.String()
	if got := strings.Count(html, "data-item-id="); got != items1000Count {
		t.Fatalf("streamed rendered items = %d, want %d", got, items1000Count)
	}
	if !strings.Contains(html, `<script id="__PB_SSR_DATA__" type="application/json">`) {
		t.Fatalf("streamed page missing SSR bootstrap script")
	}
	if !strings.Contains(html, "Loading items...") {
		t.Fatalf("streamed page missing Suspense fallback shell")
	}
	if w.writes < 2 {
		t.Fatalf("stream writes = %d, want multiple chunks", w.writes)
	}
	if w.flushes == 0 {
		t.Fatalf("stream did not flush any chunks")
	}
	if ttfb <= 0 || total <= 0 {
		t.Fatalf("stream timings: ttfb=%v total=%v", ttfb, total)
	}
	t.Logf("streamed page: ttfb=%v total=%v bytes=%d writes=%d flushes=%d", ttfb, total, w.bytes, w.writes, w.flushes)
}

func runItems1000StreamVariant(b *testing.B, r *pbssr.Renderer) (int64, int, int) {
	b.Helper()
	var ttfbTotal time.Duration
	var lastBytes int64
	var lastWrites, lastFlushes int
	for i := 0; i < b.N; i++ {
		w := newItems1000TTFBWriter(false)
		if err := r.ServeFetch(w, items1000VariantRequest(items1000RenderVariant{}), pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}}); err != nil {
			b.Fatalf("stream ServeFetch: %v", err)
		}
		if w.status != http.StatusOK || w.bytes == 0 || w.firstWrite.IsZero() {
			b.Fatalf("stream response: status=%d bytes=%d writes=%d", w.status, w.bytes, w.writes)
		}
		ttfbTotal += w.timeToFirstByte()
		lastBytes = w.bytes
		lastWrites = w.writes
		lastFlushes = w.flushes
	}
	return int64(ttfbTotal / time.Duration(b.N)), int(lastBytes), lastWrites + lastFlushes
}

func BenchmarkItems1000RenderVariants(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	for _, variant := range items1000RenderVariants {
		b.Run(variant.name, func(b *testing.B) {
			ensureBuilt(b)
			r := newItems1000RendererForBundle(payloadRaw, variant.bundlePath)
			b.Cleanup(func() { _ = r.Close() })
			if err := r.Warmup(context.Background(), 4); err != nil {
				b.Fatalf("warmup %s: %v", variant.name, err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			var bodyLen int
			for i := 0; i < b.N; i++ {
				res, err := r.Fetch(items1000VariantRequest(variant), pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}})
				if err != nil {
					b.Fatalf("fetch %s: %v", variant.name, err)
				}
				n, readErr := io.Copy(io.Discard, res.Body)
				closeErr := res.Body.Close()
				if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || n == 0 {
					b.Fatalf("read %s: status=%d bytes=%d readErr=%v closeErr=%v", variant.name, res.StatusCode, n, readErr, closeErr)
				}
				bodyLen = int(n)
			}
			b.StopTimer()
			b.ReportMetric(float64(len(payloadRaw)), "json-B")
			b.ReportMetric(float64(bodyLen), "body-B")
		})
	}
}

func BenchmarkItems1000StreamServeFetch(b *testing.B) {
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	r := newItems1000StreamRenderer(payloadRaw)
	b.Cleanup(func() { _ = r.Close() })
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatalf("warmup stream renderer: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	ttfb, bodyLen, chunks := runItems1000StreamVariant(b, r)
	b.StopTimer()
	b.ReportMetric(float64(ttfb)/1e6, "ttfb-ms/op")
	b.ReportMetric(float64(len(payloadRaw)), "json-B")
	b.ReportMetric(float64(bodyLen), "body-B")
	b.ReportMetric(float64(chunks), "writes+flushes")
}

// TestProfileItems1000RenderVariants compares full-page wall and render phase
// timings for React, Preact, plain markup, and paginated React, plus streaming
// time-to-first-byte. It requires PBSSR_PROFILE_ITEMS=1.
func TestProfileItems1000RenderVariants(t *testing.T) {
	if os.Getenv("PBSSR_PROFILE_ITEMS") != "1" {
		t.Skip("set PBSSR_PROFILE_ITEMS=1 or run scripts/profile-1000-items.sh")
	}
	ensureBuilt(t)
	iterations := envInt("PBSSR_PROFILE_ITERS", 20)
	warmupRenders := envInt("PBSSR_PROFILE_WARMUP", 2)
	payloadRaw := mustMarshalProfilePayload(t, buildProfilePayload(items1000Count))

	t.Logf("render variants: iterations=%d warmup=%d items=%d json=%dB", iterations, warmupRenders, items1000Count, len(payloadRaw))
	t.Logf("variant       wall-p50 wall-p95 | fetch-p50 text-p50 parse-p50 render-p50 serialize-p50 total-p50 | body-B")
	for _, variant := range items1000RenderVariants {
		r := newItems1000RendererForBundle(payloadRaw, variant.bundlePath)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		if err := r.Warmup(ctx, 4); err != nil {
			cancel()
			_ = r.Close()
			t.Fatalf("warmup %s: %v", variant.name, err)
		}
		cancel()
		opts := pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}}
		phases := make(map[string][]float64)
		wallSamples := make([]float64, 0, iterations)
		var bodyLen int
		for i := 0; i < warmupRenders+iterations; i++ {
			start := time.Now()
			res, err := r.Fetch(items1000VariantRequest(variant), opts)
			if err != nil {
				_ = r.Close()
				t.Fatalf("variant %s render %d: %v", variant.name, i, err)
			}
			body, readErr := io.ReadAll(res.Body)
			closeErr := res.Body.Close()
			elapsed := time.Since(start)
			if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK {
				_ = r.Close()
				t.Fatalf("variant %s render %d: status=%d readErr=%v closeErr=%v", variant.name, i, res.StatusCode, readErr, closeErr)
			}
			if i < warmupRenders {
				continue
			}
			wallSamples = append(wallSamples, float64(elapsed.Nanoseconds())/1e6)
			for name, ms := range parseServerTiming(res.Header.Get("Server-Timing")) {
				phases[name] = append(phases[name], ms)
			}
			bodyLen = len(body)
		}
		_ = r.Close()
		wall := summarizeDurations(wallSamples)
		phaseP50 := func(name string) float64 {
			if len(phases[name]) > 0 {
				return summarizeDurations(phases[name]).P50
			}
			return 0
		}
		t.Logf("%-13s %8.3f %9.3f | %9.3f %8.3f %9.3f %10.3f %13.3f %9.3f | %d",
			variant.name, wall.P50, wall.P95,
			phaseP50("fetch"), phaseP50("text"), phaseP50("parse"), phaseP50("render"), phaseP50("serialize"), phaseP50("total"),
			bodyLen)
	}

	r := newItems1000StreamRenderer(payloadRaw)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	if err := r.Warmup(ctx, 4); err != nil {
		cancel()
		_ = r.Close()
		t.Fatalf("warmup stream: %v", err)
	}
	cancel()
	ttfbSamples := make([]float64, 0, iterations)
	totalSamples := make([]float64, 0, iterations)
	var lastBytes int64
	var lastWrites, lastFlushes int
	for i := 0; i < warmupRenders+iterations; i++ {
		w := serveItems1000Stream(t, r, false)
		if i < warmupRenders {
			continue
		}
		ttfbSamples = append(ttfbSamples, float64(w.timeToFirstByte().Nanoseconds())/1e6)
		totalSamples = append(totalSamples, float64(w.totalDuration().Nanoseconds())/1e6)
		lastBytes = w.bytes
		lastWrites = w.writes
		lastFlushes = w.flushes
	}
	_ = r.Close()
	ttfbWall := summarizeDurations(ttfbSamples)
	totalWall := summarizeDurations(totalSamples)
	t.Logf("streaming    ttfb-p50=%.3fms ttfb-p95=%.3fms total-p50=%.3fms total-p95=%.3fms body=%dB writes=%d flushes=%d",
		ttfbWall.P50, ttfbWall.P95, totalWall.P50, totalWall.P95, lastBytes, lastWrites, lastFlushes)
	t.Logf("streaming ttfb wall (ms): %+v", ttfbWall)
	t.Logf("streaming total wall (ms): %+v", totalWall)
}
