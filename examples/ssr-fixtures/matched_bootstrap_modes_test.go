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
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/benchfixture"
	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/matched"
)

func matchedBootstrapRequest(variant string, page matched.PageCase, charset, mode string) *http.Request {
	return httptest.NewRequest(http.MethodGet, "http://127.0.0.1/render?"+matched.QueryWithBootstrap(variant, page, charset, mode), nil)
}

func matchedFetchBootstrapBody(tb testing.TB, r *pbssr.Renderer, req *http.Request) ([]byte, http.Header) {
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
	return body, res.Header
}

func matchedRequireBootstrapPhases(tb testing.TB, header string) map[string]float64 {
	tb.Helper()
	phases := parseServerTiming(header)
	for _, name := range []string{"fetch", "text", "parse", "render", "serialize", "total"} {
		if _, ok := phases[name]; !ok {
			tb.Fatalf("Server-Timing missing %q: %q", name, header)
		}
	}
	return phases
}

// matchedRawReuseEligible mirrors the fixture's raw JSON reuse conditions for
// the deterministic API payload: no pagination or projection, exact public
// keys from the typed payload, safe integers, finite numbers and strings.
func matchedRawReuseEligible(page matched.PageCase, payload benchfixture.Payload) bool {
	if page.Limit > 0 || payload.Total != len(payload.Items) {
		return false
	}
	const maxSafeInteger = int64(1<<53 - 1)
	if int64(payload.Total) > maxSafeInteger || int64(payload.Total) < -maxSafeInteger {
		return false
	}
	for _, item := range payload.Items {
		if int64(item.ID) > maxSafeInteger || int64(item.ID) < -maxSafeInteger {
			return false
		}
		if int64(item.Stock) > maxSafeInteger || int64(item.Stock) < -maxSafeInteger {
			return false
		}
		if math.IsNaN(item.Price) || math.IsInf(item.Price, 0) || math.IsNaN(item.Rating) || math.IsInf(item.Rating, 0) {
			return false
		}
	}
	return true
}

type matchedBootstrapPayloadInfo struct {
	Key              string `json:"key"`
	Items            int    `json:"items"`
	Charset          string `json:"charset"`
	Bytes            int    `json:"bytes"`
	SHA256           string `json:"sha256"`
	RawReuseEligible bool   `json:"raw_reuse_eligible"`
	RawReuseScope    string `json:"raw_reuse_scope"`
}

type matchedBootstrapCell struct {
	Run             int                            `json:"run"`
	Variant         string                         `json:"variant"`
	Case            string                         `json:"case"`
	Charset         string                         `json:"charset"`
	Bootstrap       string                         `json:"bootstrap"`
	Items           int                            `json:"items"`
	RenderedItems   int                            `json:"rendered_items"`
	Total           int                            `json:"total"`
	Iterations      int                            `json:"iterations"`
	Warmup          int                            `json:"warmup"`
	PayloadBytes    int                            `json:"payload_bytes"`
	PayloadSHA256   string                         `json:"payload_sha256"`
	BodyBytes       int                            `json:"body_bytes"`
	BodySHA256      string                         `json:"body_sha256"`
	BootstrapBytes  int                            `json:"bootstrap_bytes"`
	BootstrapSHA256 string                         `json:"bootstrap_sha256"`
	DOMSHA256       string                         `json:"dom_sha256"`
	ExpectedDOMSHA  string                         `json:"expected_dom_sha256"`
	WallMS          matchedDistribution            `json:"wall_ms"`
	PhasesMS        map[string]matchedDistribution `json:"phases_ms"`
	WallSamplesMS   []float64                      `json:"wall_samples_ms,omitempty"`
}

type matchedBootstrapReport struct {
	GeneratedAt  string                        `json:"generated_at"`
	Config       map[string]any                `json:"config"`
	Payloads     []matchedBootstrapPayloadInfo `json:"payloads"`
	Cells        []matchedBootstrapCell        `json:"cells"`
	AllVerified  bool                          `json:"all_verified"`
	AllModeEqual bool                          `json:"all_mode_equal"`
	ElapsedMS    float64                       `json:"elapsed_ms"`
}

func rotatedCopy(values []string, shift int) []string {
	out := append([]string(nil), values...)
	if len(out) < 2 {
		return out
	}
	shift %= len(out)
	return append(out[shift:], out[:shift]...)
}

func rotatedVariants(values []matched.Variant, shift int) []matched.Variant {
	out := append([]matched.Variant(nil), values...)
	if len(out) < 2 {
		return out
	}
	shift %= len(out)
	return append(out[shift:], out[:shift]...)
}

func matchedBootstrapSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// TestProfileMatchedBootstrapModes writes repeated in-process Goja wall and
// stage timings for the legacy, escape, raw, and combined bootstrap controls on
// the 1,000-item ASCII and escaping API payloads. Set
// PBSSR_MATCHED_BOOTSTRAP_OUT to a JSON output path.
func TestProfileMatchedBootstrapModes(t *testing.T) {
	outPath := os.Getenv("PBSSR_MATCHED_BOOTSTRAP_OUT")
	if outPath == "" {
		t.Skip("set PBSSR_MATCHED_BOOTSTRAP_OUT to write matched bootstrap mode profile results")
	}
	ensureBuilt(t)
	started := time.Now()
	iterations := envInt("PBSSR_MATCHED_BOOTSTRAP_ITERS", 10)
	warmup := envInt("PBSSR_MATCHED_BOOTSTRAP_WARMUP", 2)
	runs := envInt("PBSSR_MATCHED_BOOTSTRAP_RUNS", 3)
	if iterations <= 0 || warmup <= 0 || runs <= 0 {
		t.Fatalf("iterations, warmup, and runs must be positive")
	}
	page, ok := matched.FindPageCase("genuine-1000")
	if !ok {
		t.Fatal("missing genuine-1000 page case")
	}
	charsets := []string{"ascii", "escape"}

	payloadInfo := make([]matchedBootstrapPayloadInfo, 0, len(charsets))
	for _, charset := range charsets {
		raw := matchedPayloadJSON(t, page, charset)
		payload := matched.APIPayload(page, charset)
		payloadInfo = append(payloadInfo, matchedBootstrapPayloadInfo{
			Key:              fmt.Sprintf("%d|%s", page.Items, charset),
			Items:            page.Items,
			Charset:          charset,
			Bytes:            len(raw),
			SHA256:           matchedBootstrapSHA(raw),
			RawReuseEligible: matchedRawReuseEligible(page, payload),
			RawReuseScope:    "exact selected public snapshot; full 1000-item payload; no pagination or projection; safe integers; finite numbers",
		})
	}

	referenceBody := map[string]string{}
	referenceBootstrap := map[string]string{}
	cells := make([]matchedBootstrapCell, 0, runs*len(matched.BootstrapModeVariants)*len(charsets)*len(matched.BootstrapModes))
	for run := 1; run <= runs; run++ {
		variants := rotatedVariants(matched.BootstrapModeVariants, run-1)
		modes := rotatedCopy(matched.BootstrapModes, run-1)
		for _, variant := range variants {
			r := newMatchedFixtureRenderer(t, variant)
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			err := r.Warmup(ctx, 4)
			cancel()
			if err != nil {
				_ = r.Close()
				t.Fatalf("warmup %s run %d: %v", variant.Name, run, err)
			}
			for _, charset := range charsets {
				for _, mode := range modes {
					req := matchedBootstrapRequest(variant.Name, page, charset, mode)
					body, header := matchedFetchBootstrapBody(t, r, req)
					check, err := matched.Verify(string(body), variant.Name, page, charset)
					if err != nil {
						_ = r.Close()
						t.Fatalf("%s/%s/%s bootstrap=%s verify: %v", variant.Name, page.Name, charset, mode, err)
					}
					if check.DOMSHA256 != check.ExpectedDOMSHA256 {
						_ = r.Close()
						t.Fatalf("%s/%s/%s bootstrap=%s DOM mismatch", variant.Name, page.Name, charset, mode)
					}
					matchedRequireBootstrapPhases(t, header.Get("Server-Timing"))
					bodySHA := matchedBootstrapSHA(body)
					key := variant.Name + "|" + charset
					if ref, seen := referenceBody[key]; seen {
						if bodySHA != ref {
							_ = r.Close()
							t.Fatalf("%s/%s bootstrap=%s body differs from another mode", variant.Name, charset, mode)
						}
					} else {
						referenceBody[key] = bodySHA
					}
					if ref, seen := referenceBootstrap[key]; seen {
						if check.BootstrapSHA256 != ref {
							_ = r.Close()
							t.Fatalf("%s/%s bootstrap=%s bootstrap script differs from another mode", variant.Name, charset, mode)
						}
					} else {
						referenceBootstrap[key] = check.BootstrapSHA256
					}
					expectedBytes := len(body)
					for i := 1; i < warmup; i++ {
						n, _ := matchedDrain(t, r, req)
						if n != expectedBytes {
							_ = r.Close()
							t.Fatalf("%s/%s/%s bootstrap=%s warmup bytes=%d want=%d", variant.Name, page.Name, charset, mode, n, expectedBytes)
						}
					}

					wallSamples := make([]float64, 0, iterations)
					phaseSamples := make(map[string][]float64)
					bodyBytes := 0
					for i := 0; i < iterations; i++ {
						start := time.Now()
						n, measuredHeader := matchedDrain(t, r, req)
						elapsed := float64(time.Since(start).Nanoseconds()) / 1e6
						if n != expectedBytes {
							_ = r.Close()
							t.Fatalf("%s/%s/%s bootstrap=%s iteration %d bytes=%d want=%d", variant.Name, page.Name, charset, mode, i, n, expectedBytes)
						}
						bodyBytes = n
						wallSamples = append(wallSamples, matchedRound3(elapsed))
						for name, duration := range matchedRequireBootstrapPhases(t, measuredHeader.Get("Server-Timing")) {
							phaseSamples[name] = append(phaseSamples[name], duration)
						}
					}
					measurementPhases := make(map[string]matchedDistribution, len(phaseSamples))
					for name, samples := range phaseSamples {
						measurementPhases[name] = matchedQuantiles(samples)
					}
					wall := matchedQuantiles(wallSamples)
					renderP50 := measurementPhases["render"].P50MS
					serializeP50 := measurementPhases["serialize"].P50MS
					payloadRaw := matchedPayloadJSON(t, page, charset)
					cells = append(cells, matchedBootstrapCell{
						Run:             run,
						Variant:         variant.Name,
						Case:            page.Name,
						Charset:         charset,
						Bootstrap:       mode,
						Items:           page.Items,
						RenderedItems:   page.RenderedItems,
						Total:           page.Total,
						Iterations:      iterations,
						Warmup:          warmup,
						PayloadBytes:    len(payloadRaw),
						PayloadSHA256:   matchedBootstrapSHA(payloadRaw),
						BodyBytes:       bodyBytes,
						BodySHA256:      bodySHA,
						BootstrapBytes:  check.BootstrapBytes,
						BootstrapSHA256: check.BootstrapSHA256,
						DOMSHA256:       check.DOMSHA256,
						ExpectedDOMSHA:  check.ExpectedDOMSHA256,
						WallMS:          wall,
						PhasesMS:        measurementPhases,
						WallSamplesMS:   wallSamples,
					})
					t.Logf("matched-goja-bootstrap run=%d variant=%s charset=%s bootstrap=%s wall-p50=%.3fms render-p50=%.3fms serialize-p50=%.3fms body=%d",
						run, variant.Name, charset, mode, wall.P50MS, renderP50, serializeP50, bodyBytes)
				}
			}
			if err := r.Close(); err != nil {
				t.Fatalf("close %s run %d: %v", variant.Name, run, err)
			}
		}
	}

	report := matchedBootstrapReport{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Config: map[string]any{
			"variants":        "seven bootstrap mode renderers",
			"case":            page.Name,
			"charsets":        charsets,
			"bootstrap_modes": matched.BootstrapModes,
			"iterations":      iterations,
			"warmup":          warmup,
			"runs":            runs,
			"go_version":      os.Getenv("PBSSR_MATCHED_GO_VERSION"),
		},
		Payloads:     payloadInfo,
		Cells:        cells,
		AllVerified:  true,
		AllModeEqual: true,
		ElapsedMS:    matchedRound3(float64(time.Since(started).Nanoseconds()) / 1e6),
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

// BenchmarkMatchedBootstrapModes measures the full in-process pipeline for the
// shared bootstrap controls on the 1,000-item payloads. Run with -benchmem.
func BenchmarkMatchedBootstrapModes(b *testing.B) {
	ensureBuilt(b)
	page, ok := matched.FindPageCase("genuine-1000")
	if !ok {
		b.Fatal("missing genuine-1000 page case")
	}
	for _, charset := range []string{"ascii", "escape"} {
		for _, variant := range matched.BootstrapModeVariants {
			for _, mode := range matched.BootstrapModes {
				name := fmt.Sprintf("%s/%s/%s", variant.Name, charset, mode)
				b.Run(name, func(b *testing.B) {
					r := newMatchedFixtureRenderer(b, variant)
					ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
					err := r.Warmup(ctx, 4)
					cancel()
					if err != nil {
						b.Fatalf("warmup: %v", err)
					}
					req := matchedBootstrapRequest(variant.Name, page, charset, mode)
					body, header := matchedFetchBootstrapBody(b, r, req)
					check, err := matched.Verify(string(body), variant.Name, page, charset)
					if err != nil {
						b.Fatalf("%s/%s/%s verify: %v", variant.Name, charset, mode, err)
					}
					matchedRequireBootstrapPhases(b, header.Get("Server-Timing"))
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
					if bodyLen != len(body) {
						b.Fatalf("%s/%s/%s body bytes=%d want=%d", variant.Name, charset, mode, bodyLen, len(body))
					}
					b.ReportMetric(float64(len(payloadJSON)), "json-B")
					b.ReportMetric(float64(check.BootstrapBytes), "bootstrap-B")
					b.ReportMetric(float64(bodyLen), "page-B")
				})
			}
		}
	}
}
