package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type serviceKind string

const (
	serviceKindSystemd serviceKind = "systemd"
	serviceKindOpenRC  serviceKind = "openrc"
)

type commandRunner func(context.Context, string, ...string) (string, error)

const openRCStartStopDaemon = "/sbin/start-stop-daemon"

const agentTaskStartupScript = `if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
  SERVICE_MANAGER=systemd
  if ! command -v systemd-notify >/dev/null 2>&1; then
    printf '%s\n' 'systemd-notify is required to confirm Agent helper startup' >&2
    exit 1
  fi
  systemd-notify --ready --pid="$$" || exit 1
else
  SERVICE_MANAGER=openrc
fi
`

// serviceManager isolates the init-system-specific parts of managing the
// official sing-box installation. ApplyConfig and the command handlers work
// against this interface so Alpine uses OpenRC without weakening the existing
// systemd checks.
type serviceManager interface {
	Kind() serviceKind
	Prepare(context.Context) (string, error)
	Action(context.Context, string) (string, error)
	SetEnabled(context.Context, bool) (string, error)
	Active(context.Context) bool
	Enabled(context.Context) bool
	Status(context.Context) string
	MainPID(context.Context) (int, error)
	StartedAt(context.Context, int) (time.Time, error)
	LogCommand(lines int, follow bool) (string, []string)
}

func currentServiceManager() (serviceManager, error) {
	kind, err := detectServiceKind(pathExists("/run/systemd/system"), pathExists("/sbin/openrc-run"), commandExists)
	if err != nil {
		return nil, err
	}
	switch kind {
	case serviceKindSystemd:
		return newSystemdServiceManager(run, "/proc", time.Now), nil
	case serviceKindOpenRC:
		clock, err := readProcessClockAt("/proc", time.Now)
		if err != nil {
			return nil, err
		}
		return openRCServiceManager{run: run, clock: clock}, nil
	default:
		return nil, fmt.Errorf("unsupported service manager %q", kind)
	}
}

func detectServiceKind(systemdRuntime, openrcRunner bool, exists func(string) bool) (serviceKind, error) {
	if systemdRuntime && exists("systemctl") {
		return serviceKindSystemd, nil
	}
	if openrcRunner && exists("rc-service") && exists("rc-update") {
		return serviceKindOpenRC, nil
	}
	return "", errors.New("unsupported init system: sing-box-panel-agent requires systemd or OpenRC")
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func commandExists(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func launchOpenRCDetachedShell(ctx context.Context, script, pidFile string) error {
	// Clean up verified-stale PID files left behind by a reboot or crashed
	// helper so start-stop-daemon does not refuse to launch the new task.
	if _, err := os.Stat(pidFile); err == nil {
		if !pidFileMatchesAt("/proc", pidFile, script, func(pid int) bool {
			return syscall.Kill(pid, 0) == nil
		}) {
			_ = os.Remove(pidFile)
		}
	}
	out, err := run(ctx, openRCStartStopDaemon,
		"--start", "--background", "--make-pidfile", "--pidfile", pidFile,
		"--exec", "/bin/sh", "--", script)
	if err != nil {
		return fmt.Errorf("start detached OpenRC task: %w: %s", err, out)
	}
	return nil
}

func startSystemdAgentTask(ctx context.Context, unit string, runner commandRunner) (string, error) {
	return runner(ctx, "systemctl", "start", unit)
}

type systemdClockAnchor struct {
	mu    sync.Mutex
	ready bool
	clock processStartClock
	err   error
}

type systemdServiceManager struct {
	run        commandRunner
	procRoot   string
	configPath string
	now        func() time.Time
	clock      processStartClock
	anchor     *systemdClockAnchor
}

func newSystemdServiceManager(runner commandRunner, procRoot string, nowFn func() time.Time) systemdServiceManager {
	mgr := systemdServiceManager{
		run:      runner,
		procRoot: procRoot,
		now:      nowFn,
		anchor:   &systemdClockAnchor{},
	}
	if clock, err := readProcessClockAt(mgr.procRootOrDefault(), mgr.nowOrDefault()); err == nil {
		mgr.clock = clock
	}
	return mgr
}

func (m systemdServiceManager) nowOrDefault() func() time.Time {
	if m.now != nil {
		return m.now
	}
	return time.Now
}

func (m systemdServiceManager) configPathOrDefault() string {
	if m.configPath != "" {
		return m.configPath
	}
	return ConfigFile
}

func (m systemdServiceManager) processClock() (processStartClock, error) {
	if !m.clock.bootLower.IsZero() {
		return m.clock, nil
	}
	if m.anchor != nil {
		m.anchor.mu.Lock()
		defer m.anchor.mu.Unlock()
		if !m.anchor.ready {
			m.anchor.clock, m.anchor.err = readProcessClockAt(m.procRootOrDefault(), m.nowOrDefault())
			m.anchor.ready = true
		}
		return m.anchor.clock, m.anchor.err
	}
	return readProcessClockAt(m.procRootOrDefault(), m.nowOrDefault())
}

func (m systemdServiceManager) waitForConfigStart(ctx context.Context) error {
	out, err := m.run(ctx, "busctl", "get-property", "org.freedesktop.systemd1", systemdUnitPath,
		"org.freedesktop.systemd1.Service", "ExecMainStartTimestamp")
	if err == nil {
		if _, parseErr := parseSystemdTimestamp(out); parseErr == nil {
			return nil
		}
	}
	configPath := m.configPathOrDefault()
	now := m.nowOrDefault()()
	target := nextWholeSecondTarget(configPath, now)
	// When D-Bus is unavailable, StartedAt may fall back to /proc/<pid>/stat
	// anchored against processStartClock. Anchor the clock once here and ensure
	// we wait past both whole-second truncation and /proc clock uncertainty so
	// startedAt is guaranteed strictly newer than config.json mtime.
	if clock, clockErr := m.processClock(); clockErr == nil && clock.uncertainty > 0 {
		clockBase := now
		if info, statErr := os.Stat(configPath); statErr == nil && info.ModTime().After(clockBase) {
			clockBase = info.ModTime()
		}
		if clockTarget := clockBase.Add(clock.uncertainty); clockTarget.After(target) {
			target = clockTarget
		}
	}
	return waitUntilTime(ctx, target, now)
}

func nextWholeSecondTarget(configPath string, now time.Time) time.Time {
	floor := now.Truncate(time.Second)
	if info, err := os.Stat(configPath); err == nil {
		if modFloor := info.ModTime().Truncate(time.Second); modFloor.After(floor) {
			floor = modFloor
		}
	}
	return floor.Add(time.Second + 15*time.Millisecond)
}

func waitUntilTime(ctx context.Context, target, now time.Time) error {
	wait := target.Sub(now)
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func waitUntilNextWholeSecond(ctx context.Context, configPath string, nowFn func() time.Time) error {
	now := nowFn()
	return waitUntilTime(ctx, nextWholeSecondTarget(configPath, now), now)
}

func (m systemdServiceManager) procRootOrDefault() string {
	if m.procRoot != "" {
		return m.procRoot
	}
	return "/proc"
}

func (m systemdServiceManager) Kind() serviceKind { return serviceKindSystemd }

func (m systemdServiceManager) Prepare(ctx context.Context) (string, error) {
	return m.run(ctx, "systemctl", "daemon-reload")
}

func (m systemdServiceManager) Action(ctx context.Context, action string) (string, error) {
	if action == "start" || action == "restart" {
		// Pick up a unit file rewritten by an install/upgrade, so a restart really
		// starts the current definition instead of a stale cached one.
		_, _ = m.Prepare(ctx)
	}
	return m.run(ctx, "systemctl", action, ServiceName)
}

func (m systemdServiceManager) SetEnabled(ctx context.Context, enabled bool) (string, error) {
	action := "disable"
	if enabled {
		action = "enable"
	}
	return m.run(ctx, "systemctl", action, ServiceName)
}

func (m systemdServiceManager) Active(ctx context.Context) bool {
	out, err := m.run(ctx, "systemctl", "is-active", ServiceName)
	return err == nil && strings.TrimSpace(out) == "active"
}

func (m systemdServiceManager) Enabled(ctx context.Context) bool {
	out, err := m.run(ctx, "systemctl", "is-enabled", ServiceName)
	if err != nil {
		return false
	}
	s := strings.TrimSpace(out)
	return s == "enabled" || s == "enabled-runtime" || s == "alias"
}

func (m systemdServiceManager) Status(ctx context.Context) string {
	out, _ := m.run(ctx, "systemctl", "status", ServiceName, "--no-pager", "-l")
	return out
}

func (m systemdServiceManager) MainPID(ctx context.Context) (int, error) {
	out, err := m.run(ctx, "systemctl", "show", ServiceName, "--property=MainPID", "--value")
	if err != nil {
		return 0, fmt.Errorf("systemctl show MainPID: %w: %s", err, out)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("invalid MainPID %q: %w", strings.TrimSpace(out), err)
	}
	return pid, nil
}

func (m systemdServiceManager) StartedAt(ctx context.Context, pid int) (time.Time, error) {
	out, err := m.run(ctx, "busctl", "get-property", "org.freedesktop.systemd1", systemdUnitPath,
		"org.freedesktop.systemd1.Service", "ExecMainStartTimestamp")
	if err == nil {
		if ts, parseErr := parseSystemdTimestamp(out); parseErr == nil {
			return ts, nil
		}
	}
	// Minimal systemd hosts/containers without system D-Bus can still query PID 1
	// over /run/systemd/private via systemctl or read /proc/<pid>/stat directly.
	if showOut, showErr := m.run(ctx, "systemctl", "show", ServiceName, "--property=ExecMainStartTimestamp", "--value", "--timestamp=utc"); showErr == nil {
		if ts, parseErr := parseSystemctlUTCTimestamp(showOut); parseErr == nil {
			return ts, nil
		}
	}
	if pid > 0 {
		if clock, clockErr := m.processClock(); clockErr == nil {
			if ts, statErr := readProcessStartTimeAt(m.procRootOrDefault(), pid, clock.bootLower); statErr == nil {
				return ts, nil
			}
		}
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("busctl get ExecMainStartTimestamp: %w: %s", err, out)
	}
	return parseSystemdTimestamp(out)
}

func parseSystemctlUTCTimestamp(out string) (time.Time, error) {
	s := strings.TrimSpace(out)
	if s == "" || s == "n/a" {
		return time.Time{}, errors.New("empty systemctl timestamp")
	}
	for _, layout := range []string{
		"Mon 2006-01-02 15:04:05.999999 UTC",
		"2006-01-02 15:04:05.999999 UTC",
		"Mon 2006-01-02 15:04:05 UTC",
		"2006-01-02 15:04:05 UTC",
	} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil && !t.IsZero() {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid systemctl ExecMainStartTimestamp %q", out)
}

func (m systemdServiceManager) LogCommand(lines int, follow bool) (string, []string) {
	args := []string{"-u", ServiceName, "-n", strconv.Itoa(lines)}
	if follow {
		args = append(args, "-f")
	}
	args = append(args, "--no-pager")
	return "journalctl", args
}

func parseSystemdTimestamp(out string) (time.Time, error) {
	fields := strings.Fields(out)
	if len(fields) != 2 || fields[0] != "t" {
		return time.Time{}, fmt.Errorf("invalid ExecMainStartTimestamp %q", out)
	}
	micros, err := strconv.ParseUint(fields[1], 10, 64)
	const maxInt64 = int64(^uint64(0) >> 1)
	if err != nil || micros == 0 || micros > uint64(maxInt64/int64(time.Microsecond)) {
		return time.Time{}, fmt.Errorf("invalid ExecMainStartTimestamp %q", out)
	}
	return time.Unix(0, int64(micros)*int64(time.Microsecond)), nil
}
