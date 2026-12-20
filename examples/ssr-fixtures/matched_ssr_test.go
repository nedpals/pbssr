package ssrfixtures_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/benchfixture"
	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/gotemplatefixture"
	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/matched"
	"github.com/nedpals/playground/pbssr/fetch"
	pbruntime "github.com/nedpals/playground/pbssr/runtime"
)

var matchedFixtureAPI = benchfixture.NewAPIHandler()

func newMatchedFixtureRenderer(tb testing.TB, variant matched.Variant) *pbssr.Renderer {
	tb.Helper()
	r := pbssr.New(pbssr.Config{
		Runtime: pbruntime.Config{
			Bundle:         pbruntime.BundleFile(filepath.Join("dist", variant.Bundle)),
			RenderTimeout:  10 * time.Second,
			Execution:      pbruntime.PoolConfig{MaxIdle: 4, Warmup: 2},
			MaxConcurrent:  4,
			AcquireTimeout: 5 * time.Second,
		},
		Fetch: fetch.Config{
			AllowFetch: func(req *http.Request) bool {
				return req.Method == http.MethodGet && req.URL.Path == "/api/items"
			},
			Handler: matchedFixtureAPI,
		},
	})
	tb.Cleanup(func() { _ = r.Close() })
	return r
}

func matchedFixtureRequest(variant string, page matched.PageCase, charset string) *http.Request {
	return httptest.NewRequest(http.MethodGet, "http://127.0.0.1/render?"+matched.Query(variant, page, charset), nil)
}

func matchedTemplateRequest(page matched.PageCase, charset string) *http.Request {
	return matchedFixtureRequest("go-template", page, charset)
}

func matchedTemplateBody(tb testing.TB, renderer *gotemplatefixture.Renderer, req *http.Request) []byte {
	tb.Helper()
	body, err := renderer.Render(req)
	if err != nil {
		tb.Fatalf("native template render: %v", err)
	}
	if len(body) == 0 {
		tb.Fatal("native template returned empty body")
	}
	return body
}

func matchedPayloadJSON(tb testing.TB, page matched.PageCase, charset string) []byte {
	tb.Helper()
	payload := matched.APIPayload(page, charset)
	var (
		raw []byte
		err error
	)
	if charset == "escape" {
		raw, err = benchfixture.MarshalPayloadNoEscapeHTML(payload)
	} else {
		raw, err = benchfixture.MarshalPayload(payload)
	}
	if err != nil {
		tb.Fatalf("marshal payload: %v", err)
	}
	return raw
}

func matchedDrain(tb testing.TB, r *pbssr.Renderer, req *http.Request) (int, http.Header) {
	tb.Helper()
	res, err := r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		tb.Fatalf("fetch: %v", err)
	}
	body, readErr := io.ReadAll(res.Body)
	closeErr := res.Body.Close()
	if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || len(body) == 0 {
		tb.Fatalf("read: status=%d bytes=%d readErr=%v closeErr=%v", res.StatusCode, len(body), readErr, closeErr)
	}
	return len(body), res.Header
}

// BenchmarkMatchedEngine measures the in-process shared pipeline (in-process
// API fetch, JSON parse, render, bootstrap/document assembly, and full body
// drain) for the matched Goja/Node fixture matrix. Run with -benchmem.
func BenchmarkMatchedEngine(b *testing.B) {
	ensureBuilt(b)
	for _, charset := range []string{"ascii", "escape"} {
		for _, page := range matched.PageCases {
			for _, variant := range matched.BufferedVariants {
				name := fmt.Sprintf("%s/%s/%s", variant.Name, page.Name, charset)
				b.Run(name, func(b *testing.B) {
					r := newMatchedFixtureRenderer(b, variant)
					if err := r.Warmup(context.Background(), 4); err != nil {
						b.Fatalf("warmup: %v", err)
					}
					req := matchedFixtureRequest(variant.Name, page, charset)
					for i := 0; i < 4; i++ {
						matchedDrain(b, r, req)
					}
					payloadJSON := matchedPayloadJSON(b, page, charset)
					b.ReportAllocs()
					b.ResetTimer()
					bodyLen := 0
					for i := 0; i < b.N; i++ {
						bodyLen, _ = matchedDrain(b, r, req)
					}
					b.StopTimer()
					b.ReportMetric(float64(len(payloadJSON)), "json-B")
					b.ReportMetric(float64(bodyLen), "page-B")
				})
			}
			b.Run(fmt.Sprintf("go-template/%s/%s", page.Name, charset), func(b *testing.B) {
				renderer, err := gotemplatefixture.NewRenderer()
				if err != nil {
					b.Fatalf("native template: %v", err)
				}
				req := matchedTemplateRequest(page, charset)
				for i := 0; i < 4; i++ {
					matchedTemplateBody(b, renderer, req)
				}
				payloadJSON := matchedPayloadJSON(b, page, charset)
				b.ReportAllocs()
				b.ResetTimer()
				bodyLen := 0
				for i := 0; i < b.N; i++ {
					bodyLen = len(matchedTemplateBody(b, renderer, req))
				}
				b.StopTimer()
				b.ReportMetric(float64(len(payloadJSON)), "json-B")
				b.ReportMetric(float64(bodyLen), "page-B")
			})
		}
	}
}

type matchedDistribution struct {
	Count  int     `json:"count"`
	MinMS  float64 `json:"min_ms"`
	MeanMS float64 `json:"mean_ms"`
	P50MS  float64 `json:"p50_ms"`
	P95MS  float64 `json:"p95_ms"`
	P99MS  float64 `json:"p99_ms"`
	MaxMS  float64 `json:"max_ms"`
}

type matchedEngineCell struct {
	Run           int                            `json:"run"`
	Variant       string                         `json:"variant"`
	Case          string                         `json:"case"`
	Charset       string                         `json:"charset"`
	Items         int                            `json:"items"`
	RenderedItems int                            `json:"rendered_items"`
	Total         int                            `json:"total"`
	Iterations    int                            `json:"iterations"`
	Warmup        int                            `json:"warmup"`
	PayloadBytes  int                            `json:"payload_bytes"`
	PayloadSHA256 string                         `json:"payload_sha256"`
	BodyBytes     int                            `json:"body_bytes"`
	WallMS        matchedDistribution            `json:"wall_ms"`
	PhasesMS      map[string]matchedDistribution `json:"phases_ms"`
	WallSamplesMS []float64                      `json:"wall_samples_ms,omitempty"`
}

type matchedEngineReport struct {
	GeneratedAt string              `json:"generated_at"`
	Config      map[string]any      `json:"config"`
	Payloads    []map[string]any    `json:"payloads"`
	Cells       []matchedEngineCell `json:"cells"`
}

func matchedQuantiles(samples []float64) matchedDistribution {
	if len(samples) == 0 {
		return matchedDistribution{}
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	sum := 0.0
	for _, value := range sorted {
		sum += value
	}
	quantile := func(p float64) float64 {
		index := int(math.Ceil(float64(len(sorted))*p)) - 1
		if index < 0 {
			index = 0
		}
		if index >= len(sorted) {
			index = len(sorted) - 1
		}
		return matchedRound3(sorted[index])
	}
	return matchedDistribution{
		Count:  len(sorted),
		MinMS:  matchedRound3(sorted[0]),
		MeanMS: matchedRound3(sum / float64(len(sorted))),
		P50MS:  quantile(0.50),
		P95MS:  quantile(0.95),
		P99MS:  quantile(0.99),
		MaxMS:  matchedRound3(sorted[len(sorted)-1]),
	}
}

func matchedRound3(value float64) float64 {
	return math.Round(value*1000) / 1000
}

// TestProfileMatchedEngine writes matched in-process phase timings for the
// shared fixture matrix. Set PBSSR_MATCHED_PROFILE_OUT to a JSON output path.
func TestProfileMatchedEngine(t *testing.T) {
	outPath := os.Getenv("PBSSR_MATCHED_PROFILE_OUT")
	if outPath == "" {
		t.Skip("set PBSSR_MATCHED_PROFILE_OUT to write matched engine profile results")
	}
	ensureBuilt(t)
	iterations := envInt("PBSSR_MATCHED_PROFILE_ITERS", 20)
	warmup := envInt("PBSSR_MATCHED_PROFILE_WARMUP", 2)
	charsets := []string{"ascii", "escape"}

	payloadInfo := make([]map[string]any, 0)
	seenPayload := map[string]bool{}
	for _, page := range matched.PageCases {
		for _, charset := range charsets {
			raw := matchedPayloadJSON(t, page, charset)
			key := fmt.Sprintf("%d|%s", page.Items, charset)
			if seenPayload[key] {
				continue
			}
			seenPayload[key] = true
			sum := sha256.Sum256(raw)
			payloadInfo = append(payloadInfo, map[string]any{
				"key":    key,
				"bytes":  len(raw),
				"sha256": hex.EncodeToString(sum[:]),
			})
		}
	}

	templateRenderer, err := gotemplatefixture.NewRenderer()
	if err != nil {
		t.Fatalf("native template: %v", err)
	}
	cells := make([]matchedEngineCell, 0)
	for _, charset := range charsets {
		for _, page := range matched.PageCases {
			for _, variant := range matched.BufferedVariants {
				r := newMatchedFixtureRenderer(t, variant)
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				if err := r.Warmup(ctx, 4); err != nil {
					cancel()
					t.Fatalf("warmup %s/%s/%s: %v", variant.Name, page.Name, charset, err)
				}
				cancel()
				req := matchedFixtureRequest(variant.Name, page, charset)
				var expectedBytes int
				for i := 0; i < warmup; i++ {
					expectedBytes, _ = matchedDrain(t, r, req)
				}
				wallSamples := make([]float64, 0, iterations)
				phaseSamples := make(map[string][]float64)
				bodyBytes := 0
				for i := 0; i < iterations; i++ {
					start := time.Now()
					n, header := matchedDrain(t, r, req)
					elapsed := float64(time.Since(start).Nanoseconds()) / 1e6
					if n != expectedBytes {
						t.Fatalf("%s/%s/%s iteration %d: bytes=%d want=%d", variant.Name, page.Name, charset, i, n, expectedBytes)
					}
					bodyBytes = n
					wallSamples = append(wallSamples, matchedRound3(elapsed))
					for name, duration := range parseServerTiming(header.Get("Server-Timing")) {
						phaseSamples[name] = append(phaseSamples[name], duration)
					}
				}
				phases := make(map[string]matchedDistribution, len(phaseSamples))
				for name, samples := range phaseSamples {
					phases[name] = matchedQuantiles(samples)
				}
				payloadRaw := matchedPayloadJSON(t, page, charset)
				payloadSum := sha256.Sum256(payloadRaw)
				cells = append(cells, matchedEngineCell{
					Run:           1,
					Variant:       variant.Name,
					Case:          page.Name,
					Charset:       charset,
					Items:         page.Items,
					RenderedItems: page.RenderedItems,
					Total:         page.Total,
					Iterations:    iterations,
					Warmup:        warmup,
					PayloadBytes:  len(payloadRaw),
					PayloadSHA256: hex.EncodeToString(payloadSum[:]),
					BodyBytes:     bodyBytes,
					WallMS:        matchedQuantiles(wallSamples),
					PhasesMS:      phases,
					WallSamplesMS: wallSamples,
				})
				t.Logf("matched-goja variant=%s case=%s charset=%s wall-p50=%.3fms body=%d", variant.Name, page.Name, charset, matchedQuantiles(wallSamples).P50MS, bodyBytes)
			}
			templateReq := matchedTemplateRequest(page, charset)
			var templateExpected int
			for i := 0; i < warmup; i++ {
				templateExpected = len(matchedTemplateBody(t, templateRenderer, templateReq))
			}
			templateWall := make([]float64, 0, iterations)
			templateBodyLen := 0
			for i := 0; i < iterations; i++ {
				start := time.Now()
				body := matchedTemplateBody(t, templateRenderer, templateReq)
				elapsed := float64(time.Since(start).Nanoseconds()) / 1e6
				if len(body) != templateExpected {
					t.Fatalf("go-template %s/%s iteration %d: bytes=%d want=%d", page.Name, charset, i, len(body), templateExpected)
				}
				templateBodyLen = len(body)
				templateWall = append(templateWall, matchedRound3(elapsed))
			}
			payloadRaw := matchedPayloadJSON(t, page, charset)
			payloadSum := sha256.Sum256(payloadRaw)
			cells = append(cells, matchedEngineCell{
				Run:           1,
				Variant:       "go-template",
				Case:          page.Name,
				Charset:       charset,
				Items:         page.Items,
				RenderedItems: page.RenderedItems,
				Total:         page.Total,
				Iterations:    iterations,
				Warmup:        warmup,
				PayloadBytes:  len(payloadRaw),
				PayloadSHA256: hex.EncodeToString(payloadSum[:]),
				BodyBytes:     templateBodyLen,
				WallMS:        matchedQuantiles(templateWall),
				PhasesMS:      map[string]matchedDistribution{},
				WallSamplesMS: templateWall,
			})
			t.Logf("matched-go-template case=%s charset=%s wall-p50=%.3fms body=%d",
				page.Name, charset, matchedQuantiles(templateWall).P50MS, templateBodyLen)
		}
	}

	report := matchedEngineReport{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Config: map[string]any{
			"variants":   "all-buffered",
			"cases":      "all",
			"charsets":   charsets,
			"iterations": iterations,
			"warmup":     warmup,
			"runs":       1,
			"go_version": os.Getenv("PBSSR_MATCHED_GO_VERSION"),
		},
		Payloads: payloadInfo,
		Cells:    cells,
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("encode report: %v", err)
	}
	encoded = append(encoded, '\n')
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatalf("create output dir: %v", err)
	}
	if err := os.WriteFile(outPath, encoded, 0o644); err != nil {
		t.Fatalf("write report: %v", err)
	}
}
