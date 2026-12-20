package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type procHandle struct {
	name   string
	cmd    *exec.Cmd
	pid    int
	url    string
	stderr bytes.Buffer
}

func startProcess(name string, cmd *exec.Cmd) (*procHandle, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("start %s: stdout pipe: %w", name, err)
	}
	p := &procHandle{name: name, cmd: cmd}
	cmd.Stderr = &p.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	p.pid = cmd.Process.Pid
	ready := make(chan string, 1)
	readErr := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		sentReady := false
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if value, ok := strings.CutPrefix(line, "READY "); ok && !sentReady {
				ready <- strings.TrimSpace(value)
				sentReady = true
			}
		}
		if err := scanner.Err(); err != nil {
			if !sentReady {
				readErr <- err
			}
			return
		}
		if !sentReady {
			readErr <- fmt.Errorf("process exited before READY")
		}
	}()
	select {
	case readyURL := <-ready:
		p.url = readyURL
		return p, nil
	case err := <-readErr:
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("start %s: %w (stderr: %s)", name, err, strings.TrimSpace(p.stderr.String()))
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("start %s: timed out waiting for READY (stderr: %s)", name, strings.TrimSpace(p.stderr.String()))
	}
}

func stopProcess(p *procHandle) {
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

type processStack struct {
	processes []*procHandle
	baseURL   string
}

func (s *processStack) stop() {
	if s == nil {
		return
	}
	for i := len(s.processes) - 1; i >= 0; i-- {
		stopProcess(s.processes[i])
	}
}

func appendEnv(extra ...string) []string {
	env := os.Environ()
	return append(env, extra...)
}

func processRSSAndCPU(pid int) (rssKB int64, cpuMS float64, err error) {
	out, err := exec.Command("ps", "-o", "rss=", "-o", "time=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, 0, fmt.Errorf("ps pid %d: %w", pid, err)
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return 0, 0, fmt.Errorf("ps pid %d: unexpected output %q", pid, strings.TrimSpace(string(out)))
	}
	rss, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("ps pid %d rss %q: %w", pid, fields[0], err)
	}
	cpu, err := parseCPUTime(fields[1])
	if err != nil {
		return 0, 0, fmt.Errorf("ps pid %d time %q: %w", pid, fields[1], err)
	}
	return rss, cpu, nil
}

// parseCPUTime parses ps TIME output such as "0:00.00", "12:34.56", or
// "1-02:03:04".
func parseCPUTime(raw string) (float64, error) {
	days := 0.0
	rest := raw
	if idx := strings.IndexByte(rest, '-'); idx >= 0 {
		parsed, err := strconv.ParseFloat(rest[:idx], 64)
		if err != nil {
			return 0, err
		}
		days = parsed
		rest = rest[idx+1:]
	}
	parts := strings.Split(rest, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, fmt.Errorf("unsupported CPU time format")
	}
	totalSeconds := 0.0
	for i, part := range parts {
		if i == len(parts)-1 {
			seconds, err := strconv.ParseFloat(part, 64)
			if err != nil {
				return 0, err
			}
			totalSeconds += seconds
			continue
		}
		value, err := strconv.ParseFloat(part, 64)
		if err != nil {
			return 0, err
		}
		if i == len(parts)-2 {
			totalSeconds += value * 60
		} else {
			totalSeconds += value * 3600
		}
	}
	totalSeconds += days * 86400
	return totalSeconds * 1000, nil
}

type processUsage struct {
	Name      string  `json:"name"`
	PID       int     `json:"pid"`
	IdleRSSKB int64   `json:"idle_rss_kb"`
	PeakRSSKB int64   `json:"peak_rss_kb"`
	CPUTimeMS float64 `json:"cpu_time_ms"`
}

type cellProcessMetrics struct {
	CPUTotalMS  float64        `json:"cpu_total_ms"`
	CPUAvgCores float64        `json:"cpu_avg_cores"`
	IdleRSSKB   int64          `json:"idle_rss_kb"`
	PeakRSSKB   int64          `json:"peak_rss_kb"`
	Processes   []processUsage `json:"processes,omitempty"`
}

type processBaseline struct {
	idleRSSKB int64
	cpuMS     float64
}

// measureCell runs work while sampling target process RSS and measuring each
// process's cumulative CPU time delta across the call.
func measureCell(procs []*procHandle, interval time.Duration, work func() error) (cellProcessMetrics, error) {
	if len(procs) == 0 {
		return cellProcessMetrics{}, fmt.Errorf("no target processes")
	}
	baselines := make([]processBaseline, len(procs))
	combinedIdle := int64(0)
	for i, p := range procs {
		rss, cpu, err := processRSSAndCPU(p.pid)
		if err != nil {
			return cellProcessMetrics{}, err
		}
		baselines[i] = processBaseline{idleRSSKB: rss, cpuMS: cpu}
		combinedIdle += rss
	}

	peaks := make([]int64, len(procs))
	for i := range peaks {
		peaks[i] = baselines[i].idleRSSKB
	}
	combinedPeak := combinedIdle
	stop := make(chan struct{})
	var samplerWG sync.WaitGroup
	samplerWG.Add(1)
	go func() {
		defer samplerWG.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				combined := int64(0)
				for i, p := range procs {
					rss, _, err := processRSSAndCPU(p.pid)
					if err != nil {
						continue
					}
					if rss > peaks[i] {
						peaks[i] = rss
					}
					combined += rss
				}
				if combined > combinedPeak {
					combinedPeak = combined
				}
			}
		}
	}()

	start := time.Now()
	workErr := work()
	elapsed := time.Since(start)
	close(stop)
	samplerWG.Wait()

	usages := make([]processUsage, len(procs))
	cpuTotal := 0.0
	for i, p := range procs {
		rss, cpu, err := processRSSAndCPU(p.pid)
		if err != nil {
			return cellProcessMetrics{}, err
		}
		peak := peaks[i]
		if rss > peak {
			peak = rss
		}
		delta := cpu - baselines[i].cpuMS
		if delta < 0 {
			delta = 0
		}
		cpuTotal += delta
		usages[i] = processUsage{
			Name:      p.name,
			PID:       p.pid,
			IdleRSSKB: baselines[i].idleRSSKB,
			PeakRSSKB: peak,
			CPUTimeMS: round3(delta),
		}
	}
	avgCores := 0.0
	if elapsed > 0 {
		avgCores = (cpuTotal / 1000) / elapsed.Seconds()
	}
	if workErr != nil {
		return cellProcessMetrics{}, workErr
	}
	return cellProcessMetrics{
		CPUTotalMS:  round3(cpuTotal),
		CPUAvgCores: round3(avgCores),
		IdleRSSKB:   combinedIdle,
		PeakRSSKB:   combinedPeak,
		Processes:   usages,
	}, nil
}
