package main

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/matched"
)

type distribution struct {
	Count  int     `json:"count"`
	MinMS  float64 `json:"min_ms"`
	MeanMS float64 `json:"mean_ms"`
	P50MS  float64 `json:"p50_ms"`
	P95MS  float64 `json:"p95_ms"`
	P99MS  float64 `json:"p99_ms"`
	MaxMS  float64 `json:"max_ms"`
}

func summarizeSamples(samples []float64) distribution {
	if len(samples) == 0 {
		return distribution{}
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	sum := 0.0
	for _, value := range sorted {
		sum += value
	}
	quantile := func(p float64) float64 {
		index := int(math.Ceil(p*float64(len(sorted)))) - 1
		if index < 0 {
			index = 0
		}
		if index >= len(sorted) {
			index = len(sorted) - 1
		}
		return round3(sorted[index])
	}
	return distribution{
		Count:  len(sorted),
		MinMS:  round3(sorted[0]),
		MeanMS: round3(sum / float64(len(sorted))),
		P50MS:  quantile(0.50),
		P95MS:  quantile(0.95),
		P99MS:  quantile(0.99),
		MaxMS:  round3(sorted[len(sorted)-1]),
	}
}

type loadMode struct {
	Name         string
	PBSSRMode    string
	NodeCache    bool
	NodeFresh    bool
	GoTemplate   bool
	RequireCache bool
}

func parseLoadModes(raw string) ([]loadMode, error) {
	known := map[string]loadMode{
		"pbssr-fresh":  {Name: "pbssr-fresh", PBSSRMode: "fresh"},
		"pbssr-pooled": {Name: "pbssr-pooled", PBSSRMode: "pooled"},
		"pbssr-cache":  {Name: "pbssr-cache", PBSSRMode: "cache", RequireCache: true},
		"node-sidecar": {Name: "node-sidecar"},
		"node-cache":   {Name: "node-cache", NodeCache: true, RequireCache: true},
		"node-fresh":   {Name: "node-fresh", NodeFresh: true},
		"go-template":  {Name: "go-template", GoTemplate: true},
	}
	if strings.TrimSpace(raw) == "" {
		raw = "pbssr-pooled,node-sidecar"
	}
	out := make([]loadMode, 0, 4)
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		mode, ok := known[name]
		if !ok {
			return nil, fmt.Errorf("unknown load mode %q", name)
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, mode)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no load modes selected")
	}
	return out, nil
}

func parseLoadVariants(raw string) ([]matched.Variant, error) {
	raw = strings.TrimSpace(raw)
	if raw == "go-template" {
		return []matched.Variant{{Name: "go-template"}}, nil
	}
	if raw == "" || raw == "all" {
		return matched.ParseVariantList("all", false)
	}
	return matched.ParseVariantList(raw, true)
}

func defaultRate(page matched.PageCase) float64 {
	switch page.Name {
	case "genuine-20", "limit-20":
		return 100
	case "genuine-100", "limit-100":
		return 50
	case "genuine-1000":
		return 15
	default:
		return 15
	}
}

type arrivalOutcome struct {
	Scheduled      int
	Succeeded      int
	Errors         int
	Timeouts       int
	StatusCounts   map[string]int
	ErrorSamples   []string
	LatencySamples []float64
	TTFBSamples    []float64
	TotalBodyBytes int64
	MaxLagMS       float64
	ActualMS       float64
}

func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return os.IsTimeout(err)
}

func arrivalRequest(client *http.Client, target string, expectedBytes int64, requireCache bool) (status int, latencyMS, ttfbMS float64, bodyBytes int64, timeout bool, err error) {
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return 0, 0, 0, 0, false, err
	}
	start := time.Now()
	res, err := client.Do(req)
	if err != nil {
		return 0, 0, 0, 0, isTimeoutError(err), err
	}
	defer res.Body.Close()
	status = res.StatusCode
	cacheOK := true
	if requireCache && res.Header.Get("X-Bench-Cache") != "HIT" {
		cacheOK = false
	}
	buf := make([]byte, 32*1024)
	var firstByte time.Time
	readFailed := false
	var readErr error
	for {
		n, readErrLoop := res.Body.Read(buf)
		if n > 0 {
			if firstByte.IsZero() {
				firstByte = time.Now()
			}
			bodyBytes += int64(n)
		}
		if readErrLoop != nil {
			if !errors.Is(readErrLoop, io.EOF) {
				readFailed = true
				readErr = readErrLoop
			}
			break
		}
	}
	end := time.Now()
	latencyMS = float64(end.Sub(start).Nanoseconds()) / 1e6
	if !firstByte.IsZero() {
		ttfbMS = float64(firstByte.Sub(start).Nanoseconds()) / 1e6
	} else {
		ttfbMS = latencyMS
	}
	if readFailed {
		return status, latencyMS, ttfbMS, bodyBytes, false, readErr
	}
	if status != http.StatusOK {
		return status, latencyMS, ttfbMS, bodyBytes, false, fmt.Errorf("status %d", status)
	}
	if !cacheOK {
		return status, latencyMS, ttfbMS, bodyBytes, false, fmt.Errorf("cache header = %q, want HIT", res.Header.Get("X-Bench-Cache"))
	}
	if expectedBytes >= 0 && bodyBytes != expectedBytes {
		return status, latencyMS, ttfbMS, bodyBytes, false, fmt.Errorf("body bytes = %d, want %d", bodyBytes, expectedBytes)
	}
	return status, latencyMS, ttfbMS, bodyBytes, false, nil
}

func runOpenArrival(client *http.Client, target string, rate float64, duration time.Duration, expectedBytes int64, requireCache bool) arrivalOutcome {
	scheduled := int(math.Round(rate * duration.Seconds()))
	if scheduled < 1 {
		scheduled = 1
	}
	outcome := arrivalOutcome{
		Scheduled:    scheduled,
		StatusCounts: make(map[string]int),
	}
	start := time.Now()
	results := make(chan arrivalResult, scheduled)
	var wg sync.WaitGroup
	for i := 0; i < scheduled; i++ {
		targetTime := start.Add(time.Duration(float64(i) * float64(time.Second) / rate))
		if wait := time.Until(targetTime); wait > 0 {
			time.Sleep(wait)
		} else if lag := -wait; lag > 0 {
			lagMS := float64(lag.Nanoseconds()) / 1e6
			if lagMS > outcome.MaxLagMS {
				outcome.MaxLagMS = lagMS
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, latencyMS, ttfbMS, bodyBytes, timeout, err := arrivalRequest(client, target, expectedBytes, requireCache)
			results <- arrivalResult{
				status:    status,
				latency:   latencyMS,
				ttfb:      ttfbMS,
				bodyBytes: bodyBytes,
				timeout:   timeout,
				err:       err,
			}
		}()
	}
	wg.Wait()
	close(results)
	outcome.ActualMS = float64(time.Since(start).Nanoseconds()) / 1e6
	for result := range results {
		if result.status != 0 {
			outcome.StatusCounts[fmt.Sprintf("%d", result.status)]++
		}
		if result.err != nil {
			outcome.Errors++
			if result.timeout {
				outcome.Timeouts++
			}
			if len(outcome.ErrorSamples) < 5 {
				outcome.ErrorSamples = append(outcome.ErrorSamples, result.err.Error())
			}
			continue
		}
		outcome.Succeeded++
		outcome.LatencySamples = append(outcome.LatencySamples, round3(result.latency))
		outcome.TTFBSamples = append(outcome.TTFBSamples, round3(result.ttfb))
		outcome.TotalBodyBytes += result.bodyBytes
	}
	return outcome
}

type arrivalResult struct {
	status    int
	latency   float64
	ttfb      float64
	bodyBytes int64
	timeout   bool
	err       error
}

func warmupCell(client *http.Client, target string, count int, requireCache bool) (int64, error) {
	var expectedBytes int64 = -1
	for i := 0; i < count; i++ {
		req, err := http.NewRequest(http.MethodGet, target, nil)
		if err != nil {
			return 0, err
		}
		res, err := client.Do(req)
		if err != nil {
			return 0, fmt.Errorf("warmup %d: %w", i, err)
		}
		body, readErr := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if readErr != nil {
			return 0, fmt.Errorf("warmup %d read: %w", i, readErr)
		}
		if res.StatusCode != http.StatusOK {
			return 0, fmt.Errorf("warmup %d status=%d body=%s", i, res.StatusCode, truncate(string(body), 160))
		}
		if requireCache {
			got := res.Header.Get("X-Bench-Cache")
			if i == 0 && got != "MISS" {
				return 0, fmt.Errorf("warmup 0 cache header = %q, want MISS", got)
			}
			if i > 0 && got != "HIT" {
				return 0, fmt.Errorf("warmup %d cache header = %q, want HIT", i, got)
			}
		}
		if expectedBytes < 0 {
			expectedBytes = int64(len(body))
		} else if int64(len(body)) != expectedBytes {
			return 0, fmt.Errorf("warmup %d body bytes = %d, want %d", i, len(body), expectedBytes)
		}
	}
	if expectedBytes < 0 {
		expectedBytes = 0
	}
	return expectedBytes, nil
}

type loadRecord struct {
	Run               int                `json:"run"`
	Mode              string             `json:"mode"`
	Variant           string             `json:"variant"`
	Case              string             `json:"case"`
	Charset           string             `json:"charset"`
	Items             int                `json:"items"`
	RenderedItems     int                `json:"rendered_items"`
	Total             int                `json:"total"`
	RateRPS           float64            `json:"rate_rps"`
	ConfiguredMS      float64            `json:"configured_ms"`
	ActualMS          float64            `json:"actual_ms"`
	Warmup            int                `json:"warmup"`
	Scheduled         int                `json:"scheduled"`
	Succeeded         int                `json:"succeeded"`
	Errors            int                `json:"errors"`
	Timeouts          int                `json:"timeouts"`
	StatusCounts      map[string]int     `json:"status_counts"`
	ErrorSamples      []string           `json:"error_samples,omitempty"`
	ExpectedBodyBytes int64              `json:"body_bytes"`
	TotalBodyBytes    int64              `json:"total_body_bytes"`
	AchievedRPS       float64            `json:"achieved_rps"`
	MaxScheduleLagMS  float64            `json:"max_schedule_lag_ms"`
	Latency           distribution       `json:"latency_ms"`
	TTFB              distribution       `json:"ttfb_ms"`
	Metrics           cellProcessMetrics `json:"process_metrics"`
	LatencySamplesMS  []float64          `json:"latency_samples_ms,omitempty"`
	TTFBSamplesMS     []float64          `json:"ttfb_samples_ms,omitempty"`
}

type loadAggregate struct {
	Mode              string         `json:"mode"`
	Variant           string         `json:"variant"`
	Case              string         `json:"case"`
	Charset           string         `json:"charset"`
	Runs              int            `json:"runs"`
	RateRPS           float64        `json:"rate_rps"`
	Scheduled         int            `json:"scheduled"`
	Succeeded         int            `json:"succeeded"`
	Errors            int            `json:"errors"`
	Timeouts          int            `json:"timeouts"`
	StatusCounts      map[string]int `json:"status_counts"`
	AchievedRPS       float64        `json:"achieved_rps"`
	ExpectedBodyBytes int64          `json:"body_bytes"`
	Latency           distribution   `json:"latency_ms"`
	TTFB              distribution   `json:"ttfb_ms"`
	CPUAvgCoresMedian float64        `json:"cpu_avg_cores_median"`
	CPUTotalMSMedian  float64        `json:"cpu_total_ms_median"`
	IdleRSSKBMedian   int64          `json:"idle_rss_kb_median"`
	PeakRSSKBMedian   int64          `json:"peak_rss_kb_median"`
	PeakRSSKBMax      int64          `json:"peak_rss_kb_max"`
}

type loadReport struct {
	GeneratedAt string          `json:"generated_at"`
	Config      map[string]any  `json:"config"`
	Records     []loadRecord    `json:"records"`
	Aggregate   []loadAggregate `json:"aggregate"`
	ElapsedMS   float64         `json:"elapsed_ms"`
}

func aggregateRecords(records []loadRecord) []loadAggregate {
	type groupKey struct{ mode, variant, page, charset string }
	groups := map[groupKey][]loadRecord{}
	order := make([]groupKey, 0)
	for _, record := range records {
		key := groupKey{record.Mode, record.Variant, record.Case, record.Charset}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], record)
	}
	out := make([]loadAggregate, 0, len(order))
	for _, key := range order {
		group := groups[key]
		agg := loadAggregate{
			Mode:         key.mode,
			Variant:      key.variant,
			Case:         key.page,
			Charset:      key.charset,
			Runs:         len(group),
			StatusCounts: make(map[string]int),
		}
		var latencies, ttfbs []float64
		var cpuCores, cpuTotals []float64
		var idleRSS, peakRSS []int64
		totalDurationMS := 0.0
		for _, record := range group {
			agg.RateRPS = record.RateRPS
			agg.ExpectedBodyBytes = record.ExpectedBodyBytes
			agg.Scheduled += record.Scheduled
			agg.Succeeded += record.Succeeded
			agg.Errors += record.Errors
			agg.Timeouts += record.Timeouts
			for status, count := range record.StatusCounts {
				agg.StatusCounts[status] += count
			}
			latencies = append(latencies, record.LatencySamplesMS...)
			ttfbs = append(ttfbs, record.TTFBSamplesMS...)
			cpuCores = append(cpuCores, record.Metrics.CPUAvgCores)
			cpuTotals = append(cpuTotals, record.Metrics.CPUTotalMS)
			idleRSS = append(idleRSS, record.Metrics.IdleRSSKB)
			peakRSS = append(peakRSS, record.Metrics.PeakRSSKB)
			totalDurationMS += record.ActualMS
		}
		if totalDurationMS > 0 {
			agg.AchievedRPS = round3(float64(agg.Succeeded) / (totalDurationMS / 1000.0))
		}
		agg.Latency = summarizeSamples(latencies)
		agg.TTFB = summarizeSamples(ttfbs)
		agg.CPUAvgCoresMedian = round3(medianFloat(cpuCores))
		agg.CPUTotalMSMedian = round3(medianFloat(cpuTotals))
		agg.IdleRSSKBMedian = medianInt(idleRSS)
		agg.PeakRSSKBMedian = medianInt(peakRSS)
		agg.PeakRSSKBMax = maxInt(peakRSS)
		out = append(out, agg)
	}
	return out
}

func medianFloat(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func medianInt(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]int64(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func maxInt(values []int64) int64 {
	max := int64(0)
	for _, value := range values {
		if value > max {
			max = value
		}
	}
	return max
}

func runLoad(opts options) error {
	started := time.Now()
	variants, err := parseLoadVariants(opts.variants)
	if err != nil {
		return err
	}
	pages := []matched.PageCase{}
	if opts.cases == "" {
		for _, page := range matched.PageCases[:3] {
			pages = append(pages, page)
		}
	} else {
		pages, err = matched.ParseCaseList(opts.cases)
		if err != nil {
			return err
		}
	}
	charsets, err := parseCharsets(opts.charsets, []string{"ascii"})
	if err != nil {
		return err
	}
	modes, err := parseLoadModes(opts.modes)
	if err != nil {
		return err
	}
	for _, mode := range modes {
		if mode.GoTemplate && (len(variants) != 1 || variants[0].Name != "go-template") {
			return fmt.Errorf("go-template mode requires -variants go-template")
		}
	}
	client := newHTTPClient(opts.requestTimeout)
	defer client.CloseIdleConnections()

	records := make([]loadRecord, 0)
	for run := 1; run <= opts.runs; run++ {
		runModes := append([]loadMode(nil), modes...)
		if run%2 == 0 {
			for i, j := 0, len(runModes)-1; i < j; i, j = i+1, j-1 {
				runModes[i], runModes[j] = runModes[j], runModes[i]
			}
		}
		runVariants := append([]matched.Variant(nil), variants...)
		if len(runVariants) > 1 && run > 1 {
			shift := (run - 1) % len(runVariants)
			runVariants = append(runVariants[shift:], runVariants[:shift]...)
		}
		for _, mode := range runModes {
			for _, variant := range runVariants {
				if mode.RequireCache && variant.Name == matched.StreamVariant.Name {
					continue
				}
				var stack *processStack
				switch {
				case mode.GoTemplate:
					stack, err = startGoTemplateStack(opts)
				case mode.Name == "node-sidecar" || mode.Name == "node-cache" || mode.Name == "node-fresh":
					stack, err = startNodeStack(opts, []matched.Variant{variant}, mode.NodeCache, mode.NodeFresh)
				default:
					stack, err = startPBSSRStack(opts, []matched.Variant{variant}, mode.PBSSRMode)
				}
				if err != nil {
					return fmt.Errorf("run %d start %s/%s: %w", run, mode.Name, variant.Name, err)
				}
				for _, page := range pages {
					for _, charset := range charsets {
						query := matched.Query(variant.Name, page, charset)
						target := strings.TrimRight(stack.baseURL, "/") + "/render?" + query
						warmupCount := opts.warmup
						if mode.RequireCache && warmupCount < 2 {
							warmupCount = 2
						}
						warmup, err := warmupCell(client, target, warmupCount, mode.RequireCache)
						if err != nil {
							stack.stop()
							return fmt.Errorf("run %d %s/%s/%s/%s warmup: %w", run, mode.Name, variant.Name, page.Name, charset, err)
						}
						rate := opts.rateRPS
						if rate <= 0 {
							rate = defaultRate(page)
						}
						var outcome arrivalOutcome
						metrics, err := measureCell(stack.processes, opts.sampleInterval, func() error {
							outcome = runOpenArrival(client, target, rate, opts.duration, warmup, mode.RequireCache)
							return nil
						})
						if err != nil {
							stack.stop()
							return fmt.Errorf("run %d %s/%s/%s/%s measure: %w", run, mode.Name, variant.Name, page.Name, charset, err)
						}
						latency := summarizeSamples(outcome.LatencySamples)
						ttfb := summarizeSamples(outcome.TTFBSamples)
						achieved := 0.0
						if outcome.ActualMS > 0 {
							achieved = round3(float64(outcome.Succeeded) / (outcome.ActualMS / 1000.0))
						}
						record := loadRecord{
							Run:               run,
							Mode:              mode.Name,
							Variant:           variant.Name,
							Case:              page.Name,
							Charset:           charset,
							Items:             page.Items,
							RenderedItems:     page.RenderedItems,
							Total:             page.Total,
							RateRPS:           rate,
							ConfiguredMS:      float64(opts.duration.Nanoseconds()) / 1e6,
							ActualMS:          round3(outcome.ActualMS),
							Warmup:            warmupCount,
							Scheduled:         outcome.Scheduled,
							Succeeded:         outcome.Succeeded,
							Errors:            outcome.Errors,
							Timeouts:          outcome.Timeouts,
							StatusCounts:      outcome.StatusCounts,
							ErrorSamples:      outcome.ErrorSamples,
							ExpectedBodyBytes: warmup,
							TotalBodyBytes:    outcome.TotalBodyBytes,
							AchievedRPS:       achieved,
							MaxScheduleLagMS:  round3(outcome.MaxLagMS),
							Latency:           latency,
							TTFB:              ttfb,
							Metrics:           metrics,
							LatencySamplesMS:  outcome.LatencySamples,
							TTFBSamplesMS:     outcome.TTFBSamples,
						}
						records = append(records, record)
						fmt.Fprintf(os.Stderr, "run=%d mode=%s variant=%s case=%s charset=%s rate=%.0f succeeded=%d errors=%d latency_p50=%.3fms p99=%.3fms\n",
							run, mode.Name, variant.Name, page.Name, charset, rate,
							outcome.Succeeded, outcome.Errors, latency.P50MS, latency.P99MS)
					}
				}
				stack.stop()
			}
		}
	}
	aggregate := aggregateRecords(records)
	if !opts.includeSamples {
		for i := range records {
			records[i].LatencySamplesMS = nil
			records[i].TTFBSamplesMS = nil
		}
	}
	report := loadReport{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Config:      opts.config(),
		Records:     records,
		Aggregate:   aggregate,
		ElapsedMS:   round3(float64(time.Since(started).Nanoseconds()) / 1e6),
	}
	if err := writeJSON(opts.outPath, report); err != nil {
		return err
	}
	summaryText := formatLoadSummary(report)
	if opts.summaryPath != "" {
		if err := writeText(opts.summaryPath, summaryText); err != nil {
			return err
		}
	}
	fmt.Print(summaryText)
	return nil
}

func formatLoadSummary(report loadReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "mode\tvariant\tcase\tcharset\truns\trate_rps\tscheduled\tsucceeded\terrors\ttimeouts\tachieved_rps\tbody_bytes\tp50_ms\tp95_ms\tp99_ms\tmax_ms\tttfb_p50_ms\tttfb_p95_ms\tttfb_p99_ms\tcpu_avg_cores\tcpu_total_ms\tidle_rss_kb\tpeak_rss_kb_median\tpeak_rss_kb_max\n")
	for _, row := range report.Aggregate {
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%d\t%.0f\t%d\t%d\t%d\t%d\t%.3f\t%d\t%.3f\t%.3f\t%.3f\t%.3f\t%.3f\t%.3f\t%.3f\t%.3f\t%.3f\t%d\t%d\t%d\n",
			row.Mode, row.Variant, row.Case, row.Charset, row.Runs, row.RateRPS,
			row.Scheduled, row.Succeeded, row.Errors, row.Timeouts, row.AchievedRPS,
			row.ExpectedBodyBytes, row.Latency.P50MS, row.Latency.P95MS, row.Latency.P99MS, row.Latency.MaxMS,
			row.TTFB.P50MS, row.TTFB.P95MS, row.TTFB.P99MS,
			row.CPUAvgCoresMedian, row.CPUTotalMSMedian, row.IdleRSSKBMedian,
			row.PeakRSSKBMedian, row.PeakRSSKBMax)
	}
	return b.String()
}
