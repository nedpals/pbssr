package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type cell struct {
	renderer string
	items    int
}

var cells = []cell{
	{renderer: "react", items: 20},
	{renderer: "preact", items: 20},
	{renderer: "plain", items: 20},
	{renderer: "react", items: 1000},
	{renderer: "preact", items: 1000},
	{renderer: "plain", items: 1000},
}

type latencyResult struct {
	Mode      string  `json:"mode"`
	Renderer  string  `json:"renderer"`
	Items     int     `json:"items"`
	Runs      int     `json:"runs"`
	P50MS     float64 `json:"p50_ms"`
	P95MS     float64 `json:"p95_ms"`
	MinMS     float64 `json:"min_ms"`
	MaxMS     float64 `json:"max_ms"`
	BodyBytes int     `json:"body_bytes"`
	SHA256    string  `json:"sha256"`
}

type memoryResult struct {
	Mode            string `json:"mode"`
	IdleRSSKB       int64  `json:"idle_rss_kb"`
	ActiveRSSKB     int64  `json:"active_rss_kb"`
	FinalRSSKB      int64  `json:"final_rss_kb"`
	APIIdleRSSKB    int64  `json:"api_idle_rss_kb,omitempty"`
	NodeIdleRSSKB   int64  `json:"node_idle_rss_kb,omitempty"`
	APIActiveRSSKB  int64  `json:"api_active_rss_kb,omitempty"`
	NodeActiveRSSKB int64  `json:"node_active_rss_kb,omitempty"`
}

type footprintResult struct {
	PBSSRBinaryBytes      int64 `json:"pbssr_binary_bytes"`
	APIBinaryBytes        int64 `json:"api_binary_bytes"`
	NodeBinaryBytes       int64 `json:"node_binary_bytes"`
	NodeModulesBytes      int64 `json:"node_modules_bytes"`
	PBSSRSingleTotalBytes int64 `json:"pbssr_single_total_bytes"`
	NodeStackTotalBytes   int64 `json:"node_stack_total_bytes"`
}

type report struct {
	Iterations int              `json:"iterations"`
	Warmup     int              `json:"warmup"`
	Latency    []latencyResult  `json:"latency"`
	Memory     []memoryResult   `json:"memory"`
	Footprint  *footprintResult `json:"footprint,omitempty"`
}

type options struct {
	pbssrBin         string
	apiBin           string
	nodeBin          string
	sidecarScript    string
	fixturesDir      string
	iterations       int
	warmup           int
	outPath          string
	pbssrBytes       int64
	apiBytes         int64
	nodeBytes        int64
	nodeModulesBytes int64
}

type serverProcess struct {
	name   string
	cmd    *exec.Cmd
	url    string
	stderr bytes.Buffer
}

func startProcess(name string, cmd *exec.Cmd) (*serverProcess, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("start %s: stdout pipe: %w", name, err)
	}
	p := &serverProcess{name: name, cmd: cmd}
	cmd.Stderr = &p.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	ready := make(chan string, 1)
	readErr := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if value, ok := strings.CutPrefix(line, "READY "); ok {
				ready <- strings.TrimSpace(value)
				return
			}
		}
		if err := scanner.Err(); err != nil {
			readErr <- err
			return
		}
		readErr <- fmt.Errorf("process exited before READY")
	}()
	select {
	case readyURL := <-ready:
		p.url = readyURL
		return p, nil
	case err := <-readErr:
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("start %s: %w (stderr: %s)", name, err, strings.TrimSpace(p.stderr.String()))
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("start %s: timed out waiting for READY (stderr: %s)", name, strings.TrimSpace(p.stderr.String()))
	}
}

func (p *serverProcess) stop() {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		_ = p.cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = p.cmd.Process.Kill()
		<-done
	}
}

func newHTTPClient() *http.Client {
	transport := &http.Transport{
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     30 * time.Second,
		DisableCompression:  true,
	}
	return &http.Client{Transport: transport, Timeout: 2 * time.Minute}
}

func cellURL(base string, c cell) string {
	u, err := url.Parse(strings.TrimRight(base, "/") + "/render")
	if err != nil {
		panic(err)
	}
	q := u.Query()
	q.Set("renderer", c.renderer)
	q.Set("items", strconv.Itoa(c.items))
	u.RawQuery = q.Encode()
	return u.String()
}

func cellKey(c cell) string {
	return fmt.Sprintf("%s/%d", c.renderer, c.items)
}

func sha256Hex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func validateBody(c cell, body []byte) error {
	text := string(body)
	if got := strings.Count(text, "data-item-id="); got != c.items {
		return fmt.Errorf("%s: rendered items = %d, want %d", cellKey(c), got, c.items)
	}
	if wantTitle := fmt.Sprintf("<title>Items (%d)</title>", c.items); !strings.Contains(text, wantTitle) {
		return fmt.Errorf("%s: missing %q", cellKey(c), wantTitle)
	}
	if wantTotal := fmt.Sprintf(`data-total="%d"`, c.items); !strings.Contains(text, wantTotal) {
		return fmt.Errorf("%s: missing %q", cellKey(c), wantTotal)
	}
	if !strings.Contains(text, `<script id="__PB_SSR_DATA__" type="application/json">`) {
		return fmt.Errorf("%s: missing SSR bootstrap script", cellKey(c))
	}
	return nil
}

func doRequest(client *http.Client, target string, requireCacheHit bool) ([]byte, time.Duration, error) {
	start := time.Now()
	resp, err := client.Get(target)
	if err != nil {
		return nil, time.Since(start), err
	}
	body, readErr := io.ReadAll(resp.Body)
	closeErr := resp.Body.Close()
	elapsed := time.Since(start)
	if readErr != nil {
		return nil, elapsed, fmt.Errorf("read body: %w", readErr)
	}
	if closeErr != nil {
		return nil, elapsed, fmt.Errorf("close body: %w", closeErr)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, elapsed, fmt.Errorf("status %d: %s", resp.StatusCode, string(body))
	}
	if requireCacheHit {
		if status := resp.Header.Get("X-Bench-Cache"); status != "HIT" {
			return nil, elapsed, fmt.Errorf("cache status = %q, want HIT", status)
		}
	}
	return body, elapsed, nil
}

func warmupCells(client *http.Client, base string, expected map[string][]byte, makeReference bool, warmup int) error {
	for _, c := range cells {
		key := cellKey(c)
		for i := 0; i < warmup; i++ {
			body, _, err := doRequest(client, cellURL(base, c), false)
			if err != nil {
				return fmt.Errorf("warmup %s (%s): %w", key, base, err)
			}
			if makeReference {
				if i == 0 {
					if err := validateBody(c, body); err != nil {
						return err
					}
					expected[key] = append([]byte(nil), body...)
				} else if !bytes.Equal(body, expected[key]) {
					return fmt.Errorf("warmup %s: response changed within mode", key)
				}
				continue
			}
			want, ok := expected[key]
			if !ok {
				return fmt.Errorf("missing HTML reference for %s", key)
			}
			if !bytes.Equal(body, want) {
				return fmt.Errorf("HTML parity mismatch for %s (%s): got %dB sha=%s, want %dB sha=%s",
					key, base, len(body), sha256Hex(body), len(want), sha256Hex(want))
			}
		}
	}
	return nil
}

func summarizeSamples(samples []float64) (p50, p95, minMS, maxMS float64) {
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	minMS = sorted[0]
	maxMS = sorted[len(sorted)-1]
	idx := func(percentile float64) int {
		i := int(percentile * float64(len(sorted)-1))
		if i < 0 {
			i = 0
		}
		if i >= len(sorted) {
			i = len(sorted) - 1
		}
		return i
	}
	return sorted[idx(0.50)], sorted[idx(0.95)], minMS, maxMS
}

func measureCells(client *http.Client, base, mode string, expected map[string][]byte, requireCacheHit bool, iterations int, afterCell func() error) ([]latencyResult, error) {
	results := make([]latencyResult, 0, len(cells))
	for _, c := range cells {
		key := cellKey(c)
		want := expected[key]
		samples := make([]float64, 0, iterations)
		var bodyBytes int
		var digest string
		for i := 0; i < iterations; i++ {
			body, elapsed, err := doRequest(client, cellURL(base, c), requireCacheHit)
			if err != nil {
				return nil, fmt.Errorf("measure %s %s run %d: %w", mode, key, i, err)
			}
			if !bytes.Equal(body, want) {
				return nil, fmt.Errorf("HTML parity mismatch for %s (%s): got %dB sha=%s, want %dB sha=%s",
					key, mode, len(body), sha256Hex(body), len(want), sha256Hex(want))
			}
			samples = append(samples, float64(elapsed)/float64(time.Millisecond))
			bodyBytes = len(body)
			digest = sha256Hex(body)
		}
		p50, p95, minMS, maxMS := summarizeSamples(samples)
		results = append(results, latencyResult{
			Mode:      mode,
			Renderer:  c.renderer,
			Items:     c.items,
			Runs:      iterations,
			P50MS:     p50,
			P95MS:     p95,
			MinMS:     minMS,
			MaxMS:     maxMS,
			BodyBytes: bodyBytes,
			SHA256:    digest,
		})
		if afterCell != nil {
			if err := afterCell(); err != nil {
				return nil, err
			}
		}
	}
	return results, nil
}

func rssKB(pid int) (int64, error) {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, fmt.Errorf("ps rss pid %d: %w", pid, err)
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return 0, fmt.Errorf("ps rss pid %d: empty output", pid)
	}
	value, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("ps rss pid %d: parse %q: %w", pid, fields[0], err)
	}
	return value, nil
}

func runPBSSRMode(opts options, displayMode, serverMode string, expected map[string][]byte) ([]latencyResult, memoryResult, error) {
	cmd := exec.Command(opts.pbssrBin,
		"-addr", "127.0.0.1:0",
		"-mode", serverMode,
		"-bundles", filepath.Join(opts.fixturesDir, "dist"),
		"-variants", "react,preact,plain",
	)
	cmd.Dir = opts.fixturesDir
	proc, err := startProcess("pbssr-"+serverMode, cmd)
	if err != nil {
		return nil, memoryResult{}, err
	}
	defer proc.stop()

	client := newHTTPClient()
	defer client.CloseIdleConnections()
	if err := warmupCells(client, proc.url, expected, serverMode == "fresh", opts.warmup); err != nil {
		return nil, memoryResult{}, err
	}
	time.Sleep(100 * time.Millisecond)
	idle, err := rssKB(proc.cmd.Process.Pid)
	if err != nil {
		return nil, memoryResult{}, err
	}
	peak := idle
	results, err := measureCells(client, proc.url, displayMode, expected, serverMode == "cache", opts.iterations, func() error {
		current, err := rssKB(proc.cmd.Process.Pid)
		if err != nil {
			return err
		}
		if current > peak {
			peak = current
		}
		return nil
	})
	if err != nil {
		return nil, memoryResult{}, err
	}
	final, err := rssKB(proc.cmd.Process.Pid)
	if err != nil {
		return nil, memoryResult{}, err
	}
	if final > peak {
		peak = final
	}
	mem := memoryResult{
		Mode:        displayMode,
		IdleRSSKB:   idle,
		ActiveRSSKB: peak,
		FinalRSSKB:  final,
	}
	return results, mem, nil
}

func runNodeMode(opts options, expected map[string][]byte) ([]latencyResult, memoryResult, error) {
	apiCmd := exec.Command(opts.apiBin, "-addr", "127.0.0.1:0")
	apiCmd.Dir = opts.fixturesDir
	apiProc, err := startProcess("go-api", apiCmd)
	if err != nil {
		return nil, memoryResult{}, err
	}
	defer apiProc.stop()

	nodeCmd := exec.Command(opts.nodeBin, opts.sidecarScript,
		"--api-url", apiProc.url,
		"--port", "0",
		"--variants", "react,preact,plain",
	)
	nodeCmd.Env = append(os.Environ(), "NODE_ENV=production")
	nodeCmd.Dir = opts.fixturesDir
	nodeProc, err := startProcess("node-sidecar", nodeCmd)
	if err != nil {
		return nil, memoryResult{}, err
	}
	defer nodeProc.stop()

	client := newHTTPClient()
	defer client.CloseIdleConnections()
	if err := warmupCells(client, nodeProc.url, expected, false, opts.warmup); err != nil {
		return nil, memoryResult{}, err
	}
	time.Sleep(100 * time.Millisecond)
	apiIdle, err := rssKB(apiProc.cmd.Process.Pid)
	if err != nil {
		return nil, memoryResult{}, err
	}
	nodeIdle, err := rssKB(nodeProc.cmd.Process.Pid)
	if err != nil {
		return nil, memoryResult{}, err
	}
	apiPeak := apiIdle
	nodePeak := nodeIdle
	combinedPeak := apiIdle + nodeIdle
	results, err := measureCells(client, nodeProc.url, "node-sidecar", expected, false, opts.iterations, func() error {
		apiRSS, err := rssKB(apiProc.cmd.Process.Pid)
		if err != nil {
			return err
		}
		nodeRSS, err := rssKB(nodeProc.cmd.Process.Pid)
		if err != nil {
			return err
		}
		if apiRSS > apiPeak {
			apiPeak = apiRSS
		}
		if nodeRSS > nodePeak {
			nodePeak = nodeRSS
		}
		if combined := apiRSS + nodeRSS; combined > combinedPeak {
			combinedPeak = combined
		}
		return nil
	})
	if err != nil {
		return nil, memoryResult{}, err
	}
	apiFinal, err := rssKB(apiProc.cmd.Process.Pid)
	if err != nil {
		return nil, memoryResult{}, err
	}
	nodeFinal, err := rssKB(nodeProc.cmd.Process.Pid)
	if err != nil {
		return nil, memoryResult{}, err
	}
	if apiFinal > apiPeak {
		apiPeak = apiFinal
	}
	if nodeFinal > nodePeak {
		nodePeak = nodeFinal
	}
	if combined := apiFinal + nodeFinal; combined > combinedPeak {
		combinedPeak = combined
	}
	mem := memoryResult{
		Mode:            "node-sidecar",
		IdleRSSKB:       apiIdle + nodeIdle,
		ActiveRSSKB:     combinedPeak,
		FinalRSSKB:      apiFinal + nodeFinal,
		APIIdleRSSKB:    apiIdle,
		NodeIdleRSSKB:   nodeIdle,
		APIActiveRSSKB:  apiPeak,
		NodeActiveRSSKB: nodePeak,
	}
	return results, mem, nil
}

func mb(bytes int64) float64 {
	return float64(bytes) / 1048576.0
}

func main() {
	var opts options
	flag.StringVar(&opts.pbssrBin, "pbssr-bin", "", "path to compiled PBSSR server binary")
	flag.StringVar(&opts.apiBin, "api-bin", "", "path to compiled Go API binary")
	flag.StringVar(&opts.nodeBin, "node-bin", "node", "path to node executable")
	flag.StringVar(&opts.sidecarScript, "sidecar-script", "", "path to bench-node-sidecar.mjs")
	flag.StringVar(&opts.fixturesDir, "fixtures-dir", ".", "path to ssr-fixtures directory")
	flag.IntVar(&opts.iterations, "iterations", 30, "measured iterations per cell")
	flag.IntVar(&opts.warmup, "warmup", 5, "warmup iterations per cell")
	flag.StringVar(&opts.outPath, "out", "", "path to write JSON results")
	flag.Int64Var(&opts.pbssrBytes, "pbssr-bytes", 0, "PBSSR binary size in bytes")
	flag.Int64Var(&opts.apiBytes, "api-bytes", 0, "Go API binary size in bytes")
	flag.Int64Var(&opts.nodeBytes, "node-bytes", 0, "node executable size in bytes")
	flag.Int64Var(&opts.nodeModulesBytes, "node-modules-bytes", 0, "Node runtime dependency closure size in bytes")
	flag.Parse()

	if opts.pbssrBin == "" || opts.apiBin == "" || opts.sidecarScript == "" {
		fmt.Fprintln(os.Stderr, "pbssr-bin, api-bin, and sidecar-script are required")
		os.Exit(2)
	}
	if opts.iterations <= 0 || opts.warmup <= 0 {
		fmt.Fprintln(os.Stderr, "iterations and warmup must be positive")
		os.Exit(2)
	}
	var err error
	if opts.fixturesDir, err = filepath.Abs(opts.fixturesDir); err != nil {
		fmt.Fprintf(os.Stderr, "resolve fixtures-dir: %v\n", err)
		os.Exit(1)
	}
	if opts.sidecarScript, err = filepath.Abs(opts.sidecarScript); err != nil {
		fmt.Fprintf(os.Stderr, "resolve sidecar-script: %v\n", err)
		os.Exit(1)
	}
	if opts.pbssrBin, err = filepath.Abs(opts.pbssrBin); err != nil {
		fmt.Fprintf(os.Stderr, "resolve pbssr-bin: %v\n", err)
		os.Exit(1)
	}
	if opts.apiBin, err = filepath.Abs(opts.apiBin); err != nil {
		fmt.Fprintf(os.Stderr, "resolve api-bin: %v\n", err)
		os.Exit(1)
	}

	expected := make(map[string][]byte, len(cells))
	final := report{Iterations: opts.iterations, Warmup: opts.warmup}

	for _, run := range []struct {
		display string
		server  string
	}{
		{display: "pbssr-fresh", server: "fresh"},
		{display: "pbssr-pooled", server: "pooled"},
		{display: "pbssr-cache-hit", server: "cache"},
	} {
		results, mem, err := runPBSSRMode(opts, run.display, run.server, expected)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s failed: %v\n", run.display, err)
			os.Exit(1)
		}
		final.Latency = append(final.Latency, results...)
		final.Memory = append(final.Memory, mem)
	}
	nodeResults, nodeMem, err := runNodeMode(opts, expected)
	if err != nil {
		fmt.Fprintf(os.Stderr, "node-sidecar failed: %v\n", err)
		os.Exit(1)
	}
	final.Latency = append(final.Latency, nodeResults...)
	final.Memory = append(final.Memory, nodeMem)

	if opts.pbssrBytes > 0 && opts.apiBytes > 0 && opts.nodeBytes > 0 && opts.nodeModulesBytes > 0 {
		final.Footprint = &footprintResult{
			PBSSRBinaryBytes:      opts.pbssrBytes,
			APIBinaryBytes:        opts.apiBytes,
			NodeBinaryBytes:       opts.nodeBytes,
			NodeModulesBytes:      opts.nodeModulesBytes,
			PBSSRSingleTotalBytes: opts.pbssrBytes,
			NodeStackTotalBytes:   opts.apiBytes + opts.nodeBytes + opts.nodeModulesBytes,
		}
	}

	encoded, err := json.MarshalIndent(final, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode results: %v\n", err)
		os.Exit(1)
	}
	encoded = append(encoded, '\n')
	if opts.outPath != "" {
		if err := os.MkdirAll(filepath.Dir(opts.outPath), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "create output dir: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(opts.outPath, encoded, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write results: %v\n", err)
			os.Exit(1)
		}
	}

	fmt.Printf("\nLatency and HTML parity (warmup=%d, measured=%d per cell)\n", opts.warmup, opts.iterations)
	fmt.Printf("%-6s %-9s %-16s %10s %10s %10s\n", "items", "renderer", "mode", "p50 ms", "p95 ms", "body B")
	for _, r := range final.Latency {
		fmt.Printf("%-6d %-9s %-16s %10.3f %10.3f %10d\n", r.Items, r.Renderer, r.Mode, r.P50MS, r.P95MS, r.BodyBytes)
	}
	fmt.Printf("\nProcess RSS (ps -o rss=; KB and MB)\n")
	fmt.Printf("%-16s %12s %12s %12s\n", "mode", "idle KB", "active KB", "active MB")
	for _, m := range final.Memory {
		fmt.Printf("%-16s %12d %12d %12.2f\n", m.Mode, m.IdleRSSKB, m.ActiveRSSKB, float64(m.ActiveRSSKB)/1024.0)
		if m.Mode == "node-sidecar" {
			fmt.Printf("  components: go-api idle=%dKB active=%dKB; node idle=%dKB active=%dKB\n",
				m.APIIdleRSSKB, m.APIActiveRSSKB, m.NodeIdleRSSKB, m.NodeActiveRSSKB)
		}
	}
	if final.Footprint != nil {
		f := final.Footprint
		fmt.Printf("\nDeployable footprint (MB = 1,048,576 bytes)\n")
		fmt.Printf("PBSSR single binary: %d bytes (%.2f MB)\n", f.PBSSRBinaryBytes, mb(f.PBSSRBinaryBytes))
		fmt.Printf("Go API binary:       %d bytes (%.2f MB)\n", f.APIBinaryBytes, mb(f.APIBinaryBytes))
		fmt.Printf("node executable:     %d bytes (%.2f MB)\n", f.NodeBinaryBytes, mb(f.NodeBinaryBytes))
		fmt.Printf("node_modules closure: %d bytes (%.2f MB)\n", f.NodeModulesBytes, mb(f.NodeModulesBytes))
		fmt.Printf("Go API + node stack: %d bytes (%.2f MB)\n", f.NodeStackTotalBytes, mb(f.NodeStackTotalBytes))
	}
	if opts.outPath != "" {
		fmt.Printf("\nResults written to %s\n", opts.outPath)
	}
}
