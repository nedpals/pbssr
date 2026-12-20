package unicodeescaping

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
	xhtml "golang.org/x/net/html"
)

func controlledCaseHandler(tb testing.TB) http.Handler {
	tb.Helper()
	raws := make(map[string][]byte)
	for _, tc := range controlledCases(tb) {
		raws[tc.Name] = tc.Raw
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/items" {
			http.NotFound(w, r)
			return
		}
		name := r.URL.Query().Get("case")
		if name == "" {
			name = "ascii-clean"
		}
		raw, ok := raws[name]
		if !ok {
			http.Error(w, "unknown case", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		_, _ = w.Write(raw)
	})
}

func newControlledRenderer(tb testing.TB, execution runtime.Execution, modules ...runtime.Module) *pbssr.Renderer {
	tb.Helper()
	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle:         runtime.BundleFile(controlledBundlePath),
			RenderTimeout:  15 * time.Second,
			Execution:      execution,
			MaxConcurrent:  4,
			AcquireTimeout: 5 * time.Second,
			Modules:        modules,
		},
		Fetch: fetch.Config{
			AllowFetch: func(req *http.Request) bool {
				return req.Method == http.MethodGet && req.URL.Path == "/api/items"
			},
			Handler: controlledCaseHandler(tb),
		},
	})
	tb.Cleanup(func() { _ = r.Close() })
	return r
}

func controlledHTTPRequest(caseName, mode, stage string) *http.Request {
	target := "http://127.0.0.1/?case=" + caseName + "&mode=" + mode
	if stage != "" {
		target += "&stage=" + stage
	}
	return httptest.NewRequest(http.MethodGet, target, nil)
}

func controlledFetch(tb testing.TB, r *pbssr.Renderer, caseName, mode, stage string) ([]byte, http.Header) {
	tb.Helper()
	res, err := r.Fetch(controlledHTTPRequest(caseName, mode, stage), pbssr.FetchOptions{})
	if err != nil {
		tb.Fatalf("fetch %s/%s/%s: %v", caseName, mode, stage, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		tb.Fatalf("read %s/%s/%s: %v", caseName, mode, stage, err)
	}
	if res.StatusCode != http.StatusOK {
		tb.Fatalf("status %s/%s/%s = %d, want 200", caseName, mode, stage, res.StatusCode)
	}
	return body, res.Header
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
				ms, err := strconv.ParseFloat(value, 64)
				if err == nil {
					out[name] = ms
				}
			}
		}
	}
	return out
}

func htmlElementAttr(node *xhtml.Node, key string) string {
	for _, attr := range node.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

func htmlFind(node *xhtml.Node, tag string) *xhtml.Node {
	if node.Type == xhtml.ElementNode && node.Data == tag {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := htmlFind(child, tag); found != nil {
			return found
		}
	}
	return nil
}

func htmlText(node *xhtml.Node) string {
	var out strings.Builder
	var walk func(*xhtml.Node)
	walk = func(current *xhtml.Node) {
		if current.Type == xhtml.TextNode {
			out.WriteString(current.Data)
			return
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return out.String()
}

func validateControlledHTML(t testing.TB, markup string, want controlledPayload) {
	t.Helper()
	doc, err := xhtml.Parse(strings.NewReader(markup))
	if err != nil {
		t.Fatalf("parse HTML: %v", err)
	}
	mainNode := htmlFind(doc, "main")
	if mainNode == nil {
		t.Fatal("HTML missing main")
	}
	if got := htmlElementAttr(mainNode, "data-total"); got != strconv.Itoa(want.Total) {
		t.Fatalf("data-total = %q, want %d", got, want.Total)
	}
	if got := htmlElementAttr(mainNode, "data-generated-at"); got != want.GeneratedAt {
		t.Fatalf("data-generated-at mismatch: got %q, want %q", got, want.GeneratedAt)
	}
	list := htmlFind(mainNode, "ul")
	if list == nil {
		t.Fatal("HTML missing ul")
	}
	index := 0
	for child := list.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != xhtml.ElementNode {
			continue
		}
		if child.Data != "li" {
			t.Fatalf("unexpected list child %q", child.Data)
		}
		if index >= len(want.Items) {
			t.Fatal("HTML has more items than expected")
		}
		item := want.Items[index]
		if got := htmlElementAttr(child, "data-item-id"); got != strconv.Itoa(item.ID) {
			t.Fatalf("item %d id attr = %q", index, got)
		}
		article := htmlFind(child, "article")
		if article == nil {
			t.Fatalf("item %d missing article", index)
		}
		title := htmlText(htmlFind(article, "h2"))
		summary := htmlText(htmlFind(article, "p"))
		if title != item.Title {
			t.Fatalf("item %d title = %q, want %q", index, title, item.Title)
		}
		if summary != item.Summary {
			t.Fatalf("item %d summary mismatch", index)
		}
		values := make([]string, 0, 4)
		for field := article.FirstChild; field != nil; field = field.NextSibling {
			if field.Type == xhtml.ElementNode && field.Data == "dl" {
				for dd := field.FirstChild; dd != nil; dd = dd.NextSibling {
					if dd.Type == xhtml.ElementNode && dd.Data == "dd" {
						values = append(values, htmlText(dd))
					}
				}
			}
		}
		if len(values) != 4 {
			t.Fatalf("item %d dd values = %d, want 4", index, len(values))
		}
		if values[0] != item.Category {
			t.Fatalf("item %d category = %q, want %q", index, values[0], item.Category)
		}
		if values[1] != fmt.Sprintf("$%.2f", item.Price) {
			t.Fatalf("item %d price = %q", index, values[1])
		}
		if values[2] != fmt.Sprintf("%.1f", item.Rating) {
			t.Fatalf("item %d rating = %q", index, values[2])
		}
		if values[3] != strconv.Itoa(item.Stock) {
			t.Fatalf("item %d stock = %q", index, values[3])
		}
		index++
	}
	if index != len(want.Items) {
		t.Fatalf("HTML items = %d, want %d", index, len(want.Items))
	}
	bootstrapRaw := extractBootstrapInner(t, markup)
	if strings.ContainsAny(bootstrapRaw, "<>&\u2028\u2029") {
		t.Fatal("bootstrap contains raw escape trigger")
	}
	var got controlledPayload
	if err := json.Unmarshal([]byte(bootstrapRaw), &got); err != nil {
		t.Fatalf("parse bootstrap JSON: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("bootstrap payload mismatch: got %d items total=%d generatedAt=%q, want %d items total=%d generatedAt=%q",
			len(got.Items), got.Total, got.GeneratedAt,
			len(want.Items), want.Total, want.GeneratedAt)
	}
}

func TestControlledHTTPRenderAndDOM(t *testing.T) {
	r := newControlledRenderer(t, pooledExecution(), nativeEscapeModule())
	for _, tc := range controlledCases(t) {
		jsBody, jsHeader := controlledFetch(t, r, tc.Name, "js", "full")
		nativeBody, nativeHeader := controlledFetch(t, r, tc.Name, "native", "full")
		if !bytes.Equal(jsBody, nativeBody) {
			t.Fatalf("%s: native response bytes differ from js (%d vs %d)", tc.Name, len(nativeBody), len(jsBody))
		}
		for _, header := range []http.Header{jsHeader, nativeHeader} {
			timings := parseServerTiming(header.Get("Server-Timing"))
			for _, name := range []string{"fetch", "text", "parse", "render", "serialize", "response", "total"} {
				if _, ok := timings[name]; !ok {
					t.Fatalf("%s missing Server-Timing phase %q: %q", tc.Name, name, header.Get("Server-Timing"))
				}
			}
		}
		validateControlledHTML(t, string(jsBody), tc.Payload)

		renderBody, _ := controlledFetch(t, r, tc.Name, "js", "render")
		expectedRender := callRenderFull(t, r.Runtime(), string(tc.Raw), "js")
		if string(renderBody) != expectedRender.Markup {
			t.Fatalf("%s render stage body differs from runtime markup", tc.Name)
		}
		parseBody, _ := controlledFetch(t, r, tc.Name, "js", "parse")
		if string(parseBody) != strconv.Itoa(controlledItemCount) {
			t.Fatalf("%s parse stage body = %q", tc.Name, parseBody)
		}
	}
}

func summarizeSamples(samples []float64) (min, p50, p95, max float64) {
	if len(samples) == 0 {
		return 0, 0, 0, 0
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	quantile := func(q float64) float64 {
		if len(sorted) == 1 {
			return sorted[0]
		}
		pos := q * float64(len(sorted)-1)
		lo := int(math.Floor(pos))
		hi := int(math.Ceil(pos))
		if lo == hi {
			return sorted[lo]
		}
		frac := pos - float64(lo)
		return sorted[lo]*(1-frac) + sorted[hi]*frac
	}
	return sorted[0], quantile(0.5), quantile(0.95), sorted[len(sorted)-1]
}

func envInt(name string, fallback int) int {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return fallback
	}
	return value
}

func TestProfileControlledEscaping(t *testing.T) {
	if os.Getenv("PBSSR_UNICODE_PROFILE") != "1" {
		t.Skip("set PBSSR_UNICODE_PROFILE=1 to run the controlled profiling report")
	}
	iterations := envInt("PBSSR_UNICODE_ITERS", 20)
	warmup := envInt("PBSSR_UNICODE_WARMUP", 3)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	r := newControlledRenderer(t, runtime.PoolConfig{MaxIdle: 4, Warmup: 2}, nativeEscapeModule())
	if err := r.Warmup(ctx, 2); err != nil {
		t.Fatalf("warmup renderer: %v", err)
	}
	for _, tc := range controlledCases(t) {
		for _, mode := range []string{"js", "native"} {
			for i := 0; i < warmup; i++ {
				controlledFetch(t, r, tc.Name, mode, "full")
			}
		}
	}
	t.Logf("go=%s items=%d iterations=%d warmup=%d", runtimeVersion(), controlledItemCount, iterations, warmup)
	for _, tc := range controlledCases(t) {
		t.Logf("payload case=%-14s field_units=%d special_units=%d json_bytes=%d field_specials=%v bootstrap_triggers=%v",
			tc.Name, tc.FieldCodeUnits, tc.SpecialCodeUnitsTotal, tc.PayloadUTF8Bytes,
			tc.FieldSpecialCounts, tc.RawBootstrapTrigger)
	}
	for _, mode := range []string{"js", "native"} {
		for _, stage := range []string{"parse", "render", "full"} {
			for _, tc := range controlledCases(t) {
				wall := make([]float64, 0, iterations)
				phases := map[string][]float64{}
				var bodyBytes int
				for i := 0; i < iterations; i++ {
					start := time.Now()
					body, header := controlledFetch(t, r, tc.Name, mode, stage)
					wall = append(wall, float64(time.Since(start).Nanoseconds())/1e6)
					bodyBytes = len(body)
					for name, ms := range parseServerTiming(header.Get("Server-Timing")) {
						phases[name] = append(phases[name], ms)
					}
				}
				min, p50, p95, max := summarizeSamples(wall)
				t.Logf("RAW http mode=%-6s stage=%-6s case=%-14s wall_ms=%.3f bytes=%d wall_samples=%v",
					mode, stage, tc.Name, p50, bodyBytes, roundSamples(wall))
				t.Logf("HTTP  mode=%-6s stage=%-6s case=%-14s p50=%.3f p95=%.3f min=%.3f max=%.3f bytes=%d %s",
					mode, stage, tc.Name, p50, p95, min, max, bodyBytes, summarizePhases(phases))
			}
		}
	}

	rt := newControlledRuntime(t, runtime.PoolConfig{MaxIdle: 1, MaxRunsPerVM: runtime.Unlimited, MaxIdleTime: runtime.NoTimeout}, nativeEscapeModule())
	warmupRuntime(t, rt)
	for _, mode := range []string{"js", "native"} {
		for _, tc := range controlledCases(t) {
			samples := sampleEntryMetrics(t, rt, warmup, iterations, "measurePipeline", string(tc.Raw), mode)
			t.Logf("PIPE  mode=%-6s case=%-14s %s", mode, tc.Name, summarizeMetricMap(samples))
		}
	}
	for _, mode := range []string{"js", "native"} {
		for _, tc := range controlledCases(t) {
			samples := sampleEntryMetrics(t, rt, warmup, iterations, "measureEscapeStages", string(tc.Raw), mode)
			t.Logf("ESC   mode=%-6s case=%-14s %s", mode, tc.Name, summarizeMetricMap(samples))
		}
	}
	for _, tc := range controlledCases(t) {
		samples := sampleEntryMetrics(t, rt, warmup, iterations, "measureIdentityMarkup", string(tc.Raw))
		t.Logf("IDENT case=%-14s %s", tc.Name, summarizeMetricMap(samples))
	}
	boundaryPatterns := []struct {
		name    string
		pattern string
		repeat  int
	}{
		{"ascii-clean", "abcdefghij", 16384},
		{"ascii-escape", "a<&b>\"'c", 12000},
		{"unicode-clean", "aé中😀日", 16384},
		{"unicode-escape", "aé中😀<&\"'\u2028\u2029", 8000},
	}
	for _, pattern := range boundaryPatterns {
		if err := callEntry(context.Background(), rt, "prepareBoundaryInput",
			[]any{pattern.pattern, pattern.repeat}, nil); err != nil {
			t.Fatalf("prepare boundary %s: %v", pattern.name, err)
		}
		for _, kind := range []string{"html", "bootstrap"} {
			for _, mode := range []string{"js", "native"} {
				var samples []float64
				var inputUnits, outputUnits float64
				for i := 0; i < 3; i++ {
					out := callEntryMap(t, rt, "measurePreparedBoundary", mode, kind)
					samples = append(samples, out["escapeMs"])
					inputUnits = out["inputUnits"]
					outputUnits = out["outputUnits"]
				}
				_, p50, _, max := summarizeSamples(samples)
				t.Logf("BOUNDARY pattern=%-14s kind=%-9s mode=%-6s input_units=%.0f output_units=%.0f escape_ms_p50=%.3f max=%.3f",
					pattern.name, kind, mode, inputUnits, outputUnits, p50, max)
			}
		}
	}
}

func sampleEntryMetrics(t testing.TB, rt *runtime.Runtime, warmup, iterations int, method string, args ...any) map[string][]float64 {
	t.Helper()
	samples := make(map[string][]float64)
	for i := 0; i < warmup+iterations; i++ {
		out := callEntryMap(t, rt, method, args...)
		if i < warmup {
			continue
		}
		for key, value := range out {
			samples[key] = append(samples[key], value)
		}
	}
	return samples
}

func roundSamples(samples []float64) []string {
	out := make([]string, len(samples))
	for i, sample := range samples {
		out[i] = strconv.FormatFloat(sample, 'f', 3, 64)
	}
	return out
}

func summarizePhases(phases map[string][]float64) string {
	names := make([]string, 0, len(phases))
	for name := range phases {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		_, p50, _, _ := summarizeSamples(phases[name])
		parts = append(parts, fmt.Sprintf("%s-p50=%.3f", name, p50))
	}
	return strings.Join(parts, " ")
}

func summarizeMetricMap(samples map[string][]float64) string {
	names := make([]string, 0, len(samples))
	for name := range samples {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		_, p50, p95, _ := summarizeSamples(samples[name])
		parts = append(parts, fmt.Sprintf("%s=%.3f/%.3f", name, p50, p95))
	}
	return strings.Join(parts, " ")
}

func benchmarkControlledHTTPFetch(b *testing.B, execution runtime.Execution, executionName string) {
	cases := controlledCases(b)
	for _, mode := range []string{"js", "native"} {
		for _, tc := range cases {
			b.Run(executionName+"/"+mode+"/"+tc.Name, func(b *testing.B) {
				r := newControlledRenderer(b, execution, nativeEscapeModule())
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if executionName == "fresh" {
					if err := r.Validate(ctx); err != nil {
						b.Fatalf("validate: %v", err)
					}
				} else if err := r.Warmup(ctx, 2); err != nil {
					b.Fatalf("warmup: %v", err)
				}
				pageBody, _ := controlledFetch(b, r, tc.Name, mode, "full")
				pageBytes := len(pageBody)
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					body, _ := controlledFetch(b, r, tc.Name, mode, "full")
					if len(body) != pageBytes {
						b.Fatalf("body bytes = %d, want %d", len(body), pageBytes)
					}
				}
				b.StopTimer()
				b.ReportMetric(float64(pageBytes), "page-B")
			})
		}
	}
}

func BenchmarkControlledHTTPFetchPooled(b *testing.B) {
	benchmarkControlledHTTPFetch(b, runtime.PoolConfig{MaxIdle: 4, Warmup: 2}, "pooled")
}

func BenchmarkControlledHTTPFetchFresh(b *testing.B) {
	benchmarkControlledHTTPFetch(b, runtime.Fresh(), "fresh")
}

func benchmarkRuntimeMetrics(b *testing.B, method, metricKey, metricName string) {
	b.Helper()
	cases := controlledCases(b)
	for _, mode := range []string{"js", "native"} {
		for _, tc := range cases {
			b.Run(mode+"/"+tc.Name, func(b *testing.B) {
				rt := newControlledRuntime(b, pooledExecution(), nativeEscapeModule())
				warmupRuntime(b, rt)
				var out map[string]float64
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if err := callEntry(context.Background(), rt, method, []any{string(tc.Raw), mode}, &out); err != nil {
						b.Fatal(err)
					}
				}
				b.StopTimer()
				b.ReportMetric(out[metricKey], metricName)
			})
		}
	}
}

func BenchmarkControlledMeasurePipeline(b *testing.B) {
	benchmarkRuntimeMetrics(b, "measurePipeline", "htmlUnits", "html-units")
}

func BenchmarkControlledEscapeStages(b *testing.B) {
	benchmarkRuntimeMetrics(b, "measureEscapeStages", "calls", "escape-calls")
}
