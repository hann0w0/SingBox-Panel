package agent

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

const latencyProbeTimeout = 3 * time.Second

var pingTimeRegexp = regexp.MustCompile(`time[=<]\s*([0-9]+(?:\.[0-9]+)?)\s*ms`)

type latencyRunner struct {
	syncMu  sync.Mutex
	mu      sync.Mutex
	tasks   []protocol.LatencyTaskSpec
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	rootCtx context.Context
	report  func(samples []protocol.LatencySample)
}

func newLatencyRunner(report func(samples []protocol.LatencySample)) *latencyRunner {
	return &latencyRunner{report: report}
}

func (r *latencyRunner) start(ctx context.Context) {
	r.mu.Lock()
	r.rootCtx = ctx
	tasks := append([]protocol.LatencyTaskSpec(nil), r.tasks...)
	r.mu.Unlock()
	if len(tasks) > 0 {
		r.sync(tasks)
	}
	<-ctx.Done()
	r.stop()
}

func (r *latencyRunner) stop() {
	r.syncMu.Lock()
	defer r.syncMu.Unlock()
	r.mu.Lock()
	cancel := r.cancel
	r.cancel = nil
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	r.wg.Wait()
}

func (r *latencyRunner) sync(tasks []protocol.LatencyTaskSpec) {
	r.syncMu.Lock()
	defer r.syncMu.Unlock()
	r.mu.Lock()
	r.tasks = append([]protocol.LatencyTaskSpec(nil), tasks...)
	rootCtx := r.rootCtx
	oldCancel := r.cancel
	r.cancel = nil
	r.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	r.wg.Wait()

	if rootCtx == nil || rootCtx.Err() != nil || len(tasks) == 0 {
		return
	}

	runCtx, cancel := context.WithCancel(rootCtx)
	r.mu.Lock()
	r.cancel = cancel
	r.mu.Unlock()

	for _, task := range tasks {
		t := task
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			r.runTask(runCtx, t)
		}()
	}
}

func (r *latencyRunner) runTask(ctx context.Context, task protocol.LatencyTaskSpec) {
	interval := time.Duration(task.IntervalSec) * time.Second
	if interval < 10*time.Second {
		interval = 60 * time.Second
	}
	r.probeAndSend(ctx, task)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.probeAndSend(ctx, task)
		}
	}
}

func (r *latencyRunner) probeAndSend(ctx context.Context, task protocol.LatencyTaskSpec) {
	ms, loss := probeLatency(ctx, task.Type, task.Target)
	if ctx.Err() != nil {
		return
	}
	if r.report != nil {
		r.report([]protocol.LatencySample{{
			TaskID:    task.ID,
			LatencyMs: ms,
			Loss:      loss,
			SampledAt: time.Now().UTC().Unix(),
		}})
	}
}

func probeLatency(ctx context.Context, kind, target string) (float64, bool) {
	probeCtx, cancel := context.WithTimeout(ctx, latencyProbeTimeout)
	defer cancel()
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "icmp":
		return probeLatencyICMP(probeCtx, target)
	case "http":
		return probeLatencyHTTP(probeCtx, target)
	default:
		return probeLatencyTCP(probeCtx, target)
	}
}

func probeLatencyTCP(ctx context.Context, target string) (float64, bool) {
	addr := strings.TrimSpace(target)
	if addr == "" {
		return -1, true
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(strings.Trim(addr, "[]"), "80")
	}
	dialer := net.Dialer{Timeout: latencyProbeTimeout}
	start := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return -1, true
	}
	_ = conn.Close()
	return float64(time.Since(start).Microseconds()) / 1000.0, false
}

func probeLatencyHTTP(ctx context.Context, target string) (float64, bool) {
	u := strings.TrimSpace(target)
	if u == "" {
		return -1, true
	}
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		u = "https://" + u
	}
	client := &http.Client{
		Timeout: latencyProbeTimeout,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // latency probe only
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
	if err != nil {
		return -1, true
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return -1, true
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	_ = resp.Body.Close()
	return float64(time.Since(start).Microseconds()) / 1000.0, false
}

func isSafeICMPHost(host string) bool {
	if host == "" || len(host) > 253 || strings.HasPrefix(host, "-") {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func probeLatencyICMP(ctx context.Context, target string) (float64, bool) {
	host := strings.TrimSpace(target)
	if host == "" {
		return -1, true
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if !isSafeICMPHost(host) {
		return -1, true
	}
	args := []string{"-c", "1", "-W", "3", host}
	if runtime.GOOS == "darwin" {
		args = []string{"-c", "1", "-t", "3", host}
	}
	cmd := exec.CommandContext(ctx, "ping", args...)
	start := time.Now()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return -1, true
	}
	if ms, ok := parsePingTimeMs(string(out)); ok {
		return ms, false
	}
	return float64(time.Since(start).Microseconds()) / 1000.0, false
}

func parsePingTimeMs(output string) (float64, bool) {
	m := pingTimeRegexp.FindStringSubmatch(output)
	if len(m) < 2 {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}
