package agent

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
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
	r.syncMu.Lock()
	r.mu.Lock()
	r.rootCtx = ctx
	tasks := append([]protocol.LatencyTaskSpec(nil), r.tasks...)
	r.mu.Unlock()
	if len(tasks) > 0 {
		r.syncLocked(tasks)
	}
	r.syncMu.Unlock()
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
	r.syncLocked(tasks)
}

func (r *latencyRunner) syncLocked(tasks []protocol.LatencyTaskSpec) {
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

	// A bounded group of workers shares the schedule, including older
	// installations with more tasks than available probe slots.
	workers := min(len(tasks), 64)
	for i := range workers {
		r.wg.Go(func() {
			assigned := tasks[i:]
			due := make([]time.Time, (len(assigned)+workers-1)/workers)
			timer := time.NewTimer(0)
			defer timer.Stop()
			for {
				select {
				case <-runCtx.Done():
					return
				case <-timer.C:
				}
				var next time.Time
				for j, when := range due {
					if runCtx.Err() != nil {
						return
					}
					if !time.Now().Before(when) {
						task := assigned[j*workers]
						interval := time.Duration(task.IntervalSec) * time.Second
						if interval < 10*time.Second {
							interval = time.Minute
						}
						due[j] = time.Now().Add(interval)
						r.probeAndSend(runCtx, task)
					}
					if next.IsZero() || due[j].Before(next) {
						next = due[j]
					}
				}
				timer.Reset(time.Until(next))
			}
		})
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

func latencyAddresses(ctx context.Context, host string) ([]netip.Addr, error) {
	ips, err := resolveRestrictedOutbound(ctx, host)
	if err != nil {
		return nil, err
	}
	var v4, v6 []netip.Addr
	seen := make(map[netip.Addr]struct{}, len(ips))
	for _, raw := range ips {
		ip := raw.Unmap()
		if !publicRestrictedOutboundAddress(ip) && !(allowLoopbackTargetForTest && ip.IsLoopback()) {
			continue
		}
		if _, dup := seen[ip]; dup {
			continue
		}
		seen[ip] = struct{}{}
		if ip.Is6() {
			v6 = append(v6, ip)
		} else {
			v4 = append(v4, ip)
		}
	}
	var ordered []netip.Addr
	if preferIPv6RestrictedOutbound() {
		ordered = append(ordered, v6...)
		ordered = append(ordered, v4...)
	} else {
		ordered = append(ordered, v4...)
		ordered = append(ordered, v6...)
	}
	if len(ordered) == 0 {
		return nil, errors.New("latency target requires a public address")
	}
	return ordered, nil
}

func dialLatency(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := latencyAddresses(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := probeDialer()
	var lastErr error
	for _, ip := range ips {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}

func probeLatencyTCP(ctx context.Context, target string) (float64, bool) {
	addr := strings.TrimSpace(target)
	if addr == "" {
		return -1, true
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(strings.Trim(addr, "[]"), "80")
	}
	start := time.Now()
	conn, err := dialLatency(ctx, "tcp", addr)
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
			DialContext:       dialLatency,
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
	ips, err := latencyAddresses(ctx, host)
	if err != nil {
		return -1, true
	}
	for _, ip := range ips {
		if ctx.Err() != nil {
			return -1, true
		}
		cmdName, args := icmpPingCommand(ip)
		start := time.Now()
		out, runErr := run(ctx, cmdName, args...)
		if runErr != nil && ip.Is6() && cmdName == "ping" {
			// BusyBox/Alpine setups often ship ping6 separately when ping lacks -6.
			start = time.Now()
			out, runErr = run(ctx, "ping6", "-c", "1", "-W", "3", ip.String())
		}
		if runErr != nil {
			continue
		}
		if ms, ok := parsePingTimeMs(out); ok {
			return ms, false
		}
		return float64(time.Since(start).Microseconds()) / 1000.0, false
	}
	return -1, true
}

func icmpPingCommand(ip netip.Addr) (string, []string) {
	addr := ip.String()
	if runtime.GOOS == "darwin" {
		if ip.Is6() {
			return "ping6", []string{"-c", "1", addr}
		}
		return "ping", []string{"-c", "1", "-t", "3", addr}
	}
	if ip.Is6() {
		return "ping", []string{"-6", "-c", "1", "-W", "3", addr}
	}
	return "ping", []string{"-4", "-c", "1", "-W", "3", addr}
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
