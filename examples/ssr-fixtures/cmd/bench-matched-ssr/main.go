package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/matched"
)

type options struct {
	phase          string
	pbssrBin       string
	apiBin         string
	nodeBin        string
	goTemplateBin  string
	sidecarScript  string
	fixturesDir    string
	outPath        string
	summaryPath    string
	variants       string
	cases          string
	charsets       string
	modes          string
	runs           int
	duration       time.Duration
	rateRPS        float64
	warmup         int
	requestTimeout time.Duration
	gomaxprocs     int
	sampleInterval time.Duration
	includeSamples bool
}

func (o options) config() map[string]any {
	return map[string]any{
		"phase":              o.phase,
		"variants":           o.variants,
		"cases":              o.cases,
		"charsets":           o.charsets,
		"modes":              o.modes,
		"runs":               o.runs,
		"duration_ms":        o.duration.Milliseconds(),
		"rate_rps":           o.rateRPS,
		"warmup":             o.warmup,
		"request_timeout_ms": o.requestTimeout.Milliseconds(),
		"gomaxprocs":         o.gomaxprocs,
		"sample_interval_ms": o.sampleInterval.Milliseconds(),
		"include_samples":    o.includeSamples,
	}
}

func round3(value float64) float64 {
	return math.Round(value*1000) / 1000
}

func resolveExecutable(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("empty executable path")
	}
	if strings.ContainsRune(raw, os.PathSeparator) {
		return filepath.Abs(raw)
	}
	return exec.LookPath(raw)
}

func resolvePath(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("empty path")
	}
	return filepath.Abs(raw)
}

func parseCharsets(raw string, defaults []string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return defaults, nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, 2)
	for _, part := range strings.Split(raw, ",") {
		charset, err := matched.ParseCharset(part)
		if err != nil {
			return nil, err
		}
		if !seen[charset] {
			seen[charset] = true
			out = append(out, charset)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no charsets selected")
	}
	return out, nil
}

func writeJSON(path string, value any) error {
	if path == "" {
		return nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode JSON: %w", err)
	}
	encoded = append(encoded, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}
	if err := os.WriteFile(path, encoded, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func writeText(path, text string) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create directory for %s: %w", path, err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func newHTTPClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{
		MaxIdleConns:        512,
		MaxIdleConnsPerHost: 256,
		IdleConnTimeout:     60 * time.Second,
		DisableCompression:  true,
	}
	return &http.Client{Transport: transport, Timeout: timeout}
}

func main() {
	var opts options
	flag.StringVar(&opts.phase, "phase", "all", "phase: verify, load, or all")
	flag.StringVar(&opts.pbssrBin, "pbssr-bin", "", "path to bench-pbssr-server binary")
	flag.StringVar(&opts.apiBin, "api-bin", "", "path to bench-go-api binary")
	flag.StringVar(&opts.nodeBin, "node-bin", "node", "path to node executable")
	flag.StringVar(&opts.goTemplateBin, "go-template-bin", "", "path to native Go html/template reference server binary")
	flag.StringVar(&opts.sidecarScript, "sidecar-script", "", "path to bench-node-sidecar.mjs")
	flag.StringVar(&opts.fixturesDir, "fixtures-dir", ".", "path to ssr-fixtures directory")
	flag.StringVar(&opts.outPath, "out", "", "path for raw JSON results")
	flag.StringVar(&opts.summaryPath, "summary", "", "path for summary text output")
	flag.StringVar(&opts.variants, "variants", "all", "comma-separated variants or all")
	flag.StringVar(&opts.cases, "cases", "", "comma-separated page cases (default: all for verify, genuine cases for load)")
	flag.StringVar(&opts.charsets, "charsets", "", "comma-separated charsets (default: ascii,escape for verify; ascii for load)")
	flag.StringVar(&opts.modes, "modes", "pbssr-pooled,node-sidecar", "comma-separated load modes")
	flag.IntVar(&opts.runs, "runs", 3, "repeated measurement runs")
	flag.DurationVar(&opts.duration, "duration", 3*time.Second, "target load duration per cell")
	flag.Float64Var(&opts.rateRPS, "rps", 0, "fixed arrival rate; 0 selects per-case default")
	flag.IntVar(&opts.warmup, "warmup", 5, "sequential warmup requests per cell")
	flag.DurationVar(&opts.requestTimeout, "request-timeout", 30*time.Second, "per-request timeout")
	flag.IntVar(&opts.gomaxprocs, "gomaxprocs", 4, "GOMAXPROCS for Go server processes")
	flag.DurationVar(&opts.sampleInterval, "sample-interval", 50*time.Millisecond, "process RSS/CPU sampling interval")
	flag.BoolVar(&opts.includeSamples, "include-samples", false, "include per-request latency and TTFB samples in load JSON")
	flag.Parse()

	if opts.pbssrBin == "" || opts.apiBin == "" || opts.sidecarScript == "" {
		fmt.Fprintln(os.Stderr, "pbssr-bin, api-bin, and sidecar-script are required")
		os.Exit(2)
	}
	if opts.runs <= 0 || opts.duration <= 0 || opts.warmup <= 0 || opts.requestTimeout <= 0 || opts.sampleInterval <= 0 {
		fmt.Fprintln(os.Stderr, "runs, duration, warmup, request-timeout, and sample-interval must be positive")
		os.Exit(2)
	}
	var err error
	if opts.pbssrBin, err = resolveExecutable(opts.pbssrBin); err != nil {
		fmt.Fprintf(os.Stderr, "resolve pbssr-bin: %v\n", err)
		os.Exit(1)
	}
	if opts.apiBin, err = resolveExecutable(opts.apiBin); err != nil {
		fmt.Fprintf(os.Stderr, "resolve api-bin: %v\n", err)
		os.Exit(1)
	}
	if opts.nodeBin, err = resolveExecutable(opts.nodeBin); err != nil {
		fmt.Fprintf(os.Stderr, "resolve node-bin: %v\n", err)
		os.Exit(1)
	}
	if opts.goTemplateBin != "" {
		if opts.goTemplateBin, err = resolveExecutable(opts.goTemplateBin); err != nil {
			fmt.Fprintf(os.Stderr, "resolve go-template-bin: %v\n", err)
			os.Exit(1)
		}
	}
	if opts.sidecarScript, err = resolvePath(opts.sidecarScript); err != nil {
		fmt.Fprintf(os.Stderr, "resolve sidecar-script: %v\n", err)
		os.Exit(1)
	}
	if opts.fixturesDir, err = resolvePath(opts.fixturesDir); err != nil {
		fmt.Fprintf(os.Stderr, "resolve fixtures-dir: %v\n", err)
		os.Exit(1)
	}
	if opts.outPath != "" {
		if opts.outPath, err = resolvePath(opts.outPath); err != nil {
			fmt.Fprintf(os.Stderr, "resolve out: %v\n", err)
			os.Exit(1)
		}
	}
	if opts.summaryPath != "" {
		if opts.summaryPath, err = resolvePath(opts.summaryPath); err != nil {
			fmt.Fprintf(os.Stderr, "resolve summary: %v\n", err)
			os.Exit(1)
		}
	}

	switch opts.phase {
	case "verify":
		if err := runVerify(opts); err != nil {
			fmt.Fprintf(os.Stderr, "verify failed: %v\n", err)
			os.Exit(1)
		}
	case "load":
		if err := runLoad(opts); err != nil {
			fmt.Fprintf(os.Stderr, "load failed: %v\n", err)
			os.Exit(1)
		}
	case "all":
		if err := runVerify(opts); err != nil {
			fmt.Fprintf(os.Stderr, "verify failed: %v\n", err)
			os.Exit(1)
		}
		if err := runLoad(opts); err != nil {
			fmt.Fprintf(os.Stderr, "load failed: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown phase %q\n", opts.phase)
		os.Exit(2)
	}
}
