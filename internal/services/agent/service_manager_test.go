package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSystemdServiceManagerUsesNativeCommands(t *testing.T) {
	ctx := context.Background()
	var calls [][]string
	manager := systemdServiceManager{run: func(_ context.Context, command string, args ...string) (string, error) {
		calls = append(calls, append([]string{command}, args...))
		switch command + " " + strings.Join(args, " ") {
		case "systemctl is-active sing-box":
			return "active", nil
		case "systemctl is-enabled sing-box":
			return "enabled", nil
		case "systemctl show sing-box --property=MainPID --value":
			return "4321", nil
		case "busctl get-property org.freedesktop.systemd1 /org/freedesktop/systemd1/unit/sing_2dbox_2eservice org.freedesktop.systemd1.Service ExecMainStartTimestamp":
			return "t 1787285641404504", nil
		default:
			return "ok", nil
		}
	}}

	if !manager.Active(ctx) || !manager.Enabled(ctx) {
		t.Fatal("systemd active/enabled state was not recognized")
	}
	pid, err := manager.MainPID(ctx)
	if err != nil || pid != 4321 {
		t.Fatalf("MainPID = %d, err=%v", pid, err)
	}
	started, err := manager.StartedAt(ctx, pid)
	if err != nil || started.UnixMicro() != 1787285641404504 {
		t.Fatalf("StartedAt = %s, err=%v", started, err)
	}
	if _, err := manager.Action(ctx, "restart"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.SetEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	command, args := manager.LogCommand(25, true)
	if command != "journalctl" || !reflect.DeepEqual(args, []string{"-u", "sing-box", "-n", "25", "-f", "--no-pager"}) {
		t.Fatalf("systemd log command = %s %q", command, args)
	}
	wantTail := []string{"systemctl", "disable", "sing-box"}
	if !containsCommandCall(calls, wantTail) {
		t.Fatalf("systemd calls missing %q: %q", wantTail, calls)
	}
}

func TestSystemdAgentTasksWaitForReadinessWithoutWaitingForCompletion(t *testing.T) {
	for _, task := range []struct {
		name string
		unit string
		body string
	}{
		{"upgrade", agentUpgradeUnitName, agentUpgradeUnitBody},
		{"uninstall", agentUninstallUnitName, selfUninstallUnit},
	} {
		t.Run(task.name, func(t *testing.T) {
			for _, setting := range []string{"Type=notify", "NotifyAccess=all", "TimeoutStartSec=10s"} {
				if !strings.Contains(task.body, "\n"+setting+"\n") {
					t.Fatalf("helper readiness configuration missing %q", setting)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			launchFailure := errors.New("systemd helper failed to execute")
			for _, resultErr := range []error{nil, launchFailure} {
				out, err := startSystemdAgentTask(ctx, task.unit, func(commandCtx context.Context, command string, args ...string) (string, error) {
					if commandCtx != ctx || command != "systemctl" || !reflect.DeepEqual(args, []string{"start", task.unit}) {
						t.Fatalf("helper startup = %s %q, context retained = %v", command, args, commandCtx == ctx)
					}
					return "helper launch result", resultErr
				})
				if out != "helper launch result" || !errors.Is(err, resultErr) {
					t.Fatalf("helper startup failure was swallowed: output=%q error=%v", out, err)
				}
			}
		})
	}
}

func TestAgentTaskScriptsConfirmStartupBeforeDelay(t *testing.T) {
	for _, task := range []struct {
		name   string
		script string
	}{
		{"upgrade", agentUpgradeScriptBody},
		{"uninstall", selfUninstallScript},
	} {
		for _, scenario := range []struct {
			name        string
			systemd     bool
			notifier    string
			wantFailure bool
		}{
			{"systemd ready", true, "exit 0", false},
			{"systemd notification failed", true, "exit 7", true},
			{"systemd notifier missing", true, "", true},
			{"OpenRC without notifier", false, "", false},
			{"OpenRC with notifier", false, "exit 7", false},
		} {
			t.Run(task.name+"/"+scenario.name, func(t *testing.T) {
				startup, _, found := strings.Cut(task.script, "\nsleep ")
				if !found || startup != "#!/bin/sh\n"+strings.TrimSuffix(agentTaskStartupScript, "\n") {
					t.Fatal("helper must confirm startup before its initial delay")
				}
				dir := t.TempDir()
				runtimeDir := filepath.Join(dir, "systemd")
				if scenario.systemd {
					if err := os.Mkdir(runtimeDir, 0o700); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
					t.Fatal(err)
				}
				if scenario.notifier != "" {
					fixture := "#!/bin/sh\nprintf '%s\\n' \"$*\"\n[ \"$1\" = --ready ] && [ \"$2\" = \"--pid=$PPID\" ] || exit 8\n" + scenario.notifier + "\n"
					if err := os.WriteFile(filepath.Join(dir, "systemd-notify"), []byte(fixture), 0o700); err != nil {
						t.Fatal(err)
					}
				}
				startup = strings.ReplaceAll(startup, "/run/systemd/system", runtimeDir)
				startup += "\nprintf 'body-started:%s\\n' \"$SERVICE_MANAGER\"\n"
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, "/bin/sh", "-c", startup)
				cmd.Env = append(os.Environ(), "PATH="+dir)
				out, err := cmd.CombinedOutput()
				if (err != nil) != scenario.wantFailure {
					t.Fatalf("helper startup error=%v, output=%q", err, out)
				}
				if scenario.wantFailure {
					if strings.Contains(string(out), "body-started:") {
						t.Fatal("helper ran its task after notification failure")
					}
					return
				}
				if scenario.systemd {
					if !strings.HasPrefix(string(out), "--ready --pid=") || !strings.HasSuffix(string(out), "body-started:systemd\n") {
						t.Fatalf("helper did not announce readiness before its task: %q", out)
					}
				} else if string(out) != "body-started:openrc\n" {
					t.Fatalf("OpenRC helper attempted systemd notification: %q", out)
				}
			})
		}
	}
}

func TestPathExistsAcceptsRuntimeDirectories(t *testing.T) {
	if !pathExists(t.TempDir()) {
		t.Fatal("runtime directory was treated as absent")
	}
}

func TestDetectServiceKind(t *testing.T) {
	allCommands := func(string) bool { return true }
	if kind, err := detectServiceKind(true, true, allCommands); err != nil || kind != serviceKindSystemd {
		t.Fatalf("systemd detection = %q, err=%v", kind, err)
	}
	openRCCommands := func(name string) bool { return name == "rc-service" || name == "rc-update" }
	if kind, err := detectServiceKind(false, true, openRCCommands); err != nil || kind != serviceKindOpenRC {
		t.Fatalf("OpenRC detection = %q, err=%v", kind, err)
	}
	if _, err := detectServiceKind(false, true, func(string) bool { return false }); err == nil {
		t.Fatal("missing init commands were accepted")
	}
}

func TestOpenRCServiceManagerUsesNativeCommandsAndLogFile(t *testing.T) {
	ctx := context.Background()
	var calls [][]string
	manager := openRCServiceManager{runlevelRoot: t.TempDir(), run: func(_ context.Context, command string, args ...string) (string, error) {
		calls = append(calls, append([]string{command}, args...))
		if command == "rc-service" && len(args) == 2 && args[1] == "status" {
			return " * status: started", nil
		}
		return "ok", nil
	}}

	if !manager.Active(ctx) {
		t.Fatal("OpenRC active service was not recognized")
	}
	if _, err := manager.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Action(ctx, "stop"); err != nil {
		t.Fatal(err)
	}
	if !containsCommandCall(calls, []string{"rc-update", "add", "sing-box", "default"}) {
		t.Fatalf("OpenRC enable call missing: %q", calls)
	}
	command, args := manager.LogCommand(40, true)
	if command != "tail" || !reflect.DeepEqual(args, []string{"-n", "40", "-F", openRCSingboxLog}) {
		t.Fatalf("OpenRC log command = %s %q", command, args)
	}
}

func TestAppendOpenRCLoggingPreservesCustomSettings(t *testing.T) {
	empty := appendOpenRCLogging(nil)
	if !strings.Contains(string(empty), "output_log="+openRCSingboxLog) ||
		!strings.Contains(string(empty), "error_log="+openRCSingboxLog) {
		t.Fatalf("empty OpenRC config was not populated:\n%s", empty)
	}

	custom := []byte("# output_log=/tmp/ignored\noutput_log=/tmp/custom.log\n")
	updated := appendOpenRCLogging(custom)
	if strings.Count(string(updated), "output_log=") != 2 { // one comment plus one setting
		t.Fatalf("custom output_log was overwritten:\n%s", updated)
	}
	if !strings.Contains(string(updated), "error_log="+openRCSingboxLog) {
		t.Fatalf("missing error_log was not added:\n%s", updated)
	}

	complete := []byte("output_log=/tmp/out.log\nerror_log=/tmp/err.log\n")
	if got := appendOpenRCLogging(complete); string(got) != string(complete) {
		t.Fatalf("complete OpenRC logging config changed:\n%s", got)
	}
	if got := openRCLogPathFromConfig(string(complete)); got != "/tmp/out.log" {
		t.Fatalf("custom OpenRC log path = %q", got)
	}
	if got := openRCLogPathFromConfig("output_logger=/usr/bin/logger\n"); got != openRCSingboxLog {
		t.Fatalf("logger-only config used wrong log path: %q", got)
	}
}

func TestOpenRCSingboxServiceScriptIsValidShell(t *testing.T) {
	script := openRCSingboxServiceScript("/usr/bin/sing-box")
	for _, required := range []string{
		openRCManagedMarker,
		"supervise-daemon",
		`command="/usr/bin/sing-box"`,
		`command_args="run --disable-color -D /var/lib/sing-box -C /etc/sing-box"`,
		`pidfile="/run/sing-box.pid"`,
		`check -D /var/lib/sing-box -C /etc/sing-box`,
		`checkconfig()`,
		`reload()`,
	} {
		if !strings.Contains(script, required) {
			t.Fatalf("OpenRC service missing %q:\n%s", required, script)
		}
	}
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("OpenRC service shell syntax: %v: %s", err, out)
	}
}

func TestEnsureOpenRCSingboxServiceUpgradesManagedScriptOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sing-box")

	// Missing file is created with the latest managed OpenRC script.
	if err := ensureOpenRCSingboxServiceAt(path, "/usr/bin/sing-box"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := openRCSingboxServiceScript("/usr/bin/sing-box")
	if string(got) != want {
		t.Fatalf("created OpenRC script mismatch:\n%s", got)
	}

	// Outdated panel-managed script is upgraded in place.
	stale := "#!/sbin/openrc-run\n# " + openRCManagedMarker + "\ncommand_args=\"run -C /etc/sing-box\"\n"
	if err := os.WriteFile(path, []byte(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensureOpenRCSingboxServiceAt(path, "/usr/bin/sing-box"); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("stale managed OpenRC script was not upgraded:\n%s", got)
	}

	// Operator-authored script without the managed marker is preserved verbatim.
	custom := "#!/sbin/openrc-run\n# custom service\n"
	if err := os.WriteFile(path, []byte(custom), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensureOpenRCSingboxServiceAt(path, "/usr/bin/sing-box"); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != custom {
		t.Fatalf("custom OpenRC script was overwritten:\n%s", got)
	}
}

func TestFindManagedSingboxPIDAt(t *testing.T) {
	procRoot := t.TempDir()
	writeProcessFixture(t, procRoot, 101, "/usr/bin/sing-box\x00run\x00-C\x00/etc/sing-box\x00", "S")
	writeProcessFixture(t, procRoot, 102, "/usr/bin/other\x00run\x00-C\x00/etc/sing-box\x00", "S")
	writeProcessFixture(t, procRoot, 103, "/usr/bin/sing-box\x00run\x00-c\x00/tmp/other.json\x00", "S")

	pid, err := findManagedSingboxPIDAt(procRoot)
	if err != nil || pid != 101 {
		t.Fatalf("managed PID = %d, err=%v", pid, err)
	}

	writeProcessFixture(t, procRoot, 104, "/usr/bin/sing-box\x00run\x00-C\x00/etc/sing-box\x00", "S")
	if _, err := findManagedSingboxPIDAt(procRoot); err == nil || !strings.Contains(err.Error(), "multiple") {
		t.Fatalf("multiple managed processes error = %v", err)
	}
}

func TestReadProcessStartTimeAt(t *testing.T) {
	procRoot := t.TempDir()
	fields := make([]string, 20)
	fields[0] = "S"
	for i := 1; i < len(fields)-1; i++ {
		fields[i] = "0"
	}
	fields[len(fields)-1] = "12345"
	writeTestFile(t, filepath.Join(procRoot, "321", "stat"), "321 (sing box) "+strings.Join(fields, " ")+"\n")
	bootLower := time.Unix(1700000000, 900000000)
	got, err := readProcessStartTimeAt(procRoot, 321, bootLower)
	if err != nil {
		t.Fatal(err)
	}
	want := bootLower.Add(12345 * 10 * time.Millisecond)
	if !got.Equal(want) {
		t.Fatalf("process start = %s; want %s", got, want)
	}
	if ticks, err := parseProcessStartTicks("321 (sing box) " + strings.Join(fields, " ")); err != nil || ticks != 12345 {
		t.Fatalf("parse start ticks = %d, err=%v", ticks, err)
	}
	if _, err := readProcessStartTimeAt(procRoot, 321, time.Time{}); err == nil {
		t.Fatal("missing boot-time lower bound was accepted")
	}
}

func writeProcessFixture(t *testing.T, procRoot string, pid int, cmdline, state string) {
	t.Helper()
	exe := singboxBinary()
	if args := splitNULTerminated([]byte(cmdline)); len(args) > 0 && filepath.Base(args[0]) != "sing-box" {
		exe = args[0]
	}
	writeProcessFixtureFull(t, procRoot, pid, cmdline, state, exe, 0)
}

func writeProcessFixtureFull(t *testing.T, procRoot string, pid int, cmdline, state, exe string, uid int) {
	t.Helper()
	dir := filepath.Join(procRoot, intString(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cmdline), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(intString(pid)+" (sing-box) "+state+" 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if exe != "" {
		exePath := filepath.Join(dir, "exe")
		_ = os.Remove(exePath)
		if err := os.Symlink(exe, exePath); err != nil {
			t.Fatal(err)
		}
	}
	status := "Name:\tsing-box\nUid:\t" + intString(uid) + "\t" + intString(uid) + "\t" + intString(uid) + "\t" + intString(uid) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0o644); err != nil {
		t.Fatal(err)
	}
}

func intString(value int) string {
	return strconv.Itoa(value)
}

func containsCommandCall(calls [][]string, want []string) bool {
	for _, call := range calls {
		if reflect.DeepEqual(call, want) {
			return true
		}
	}
	return false
}

func TestSystemdStartedAtFallsBackWithoutBusctl(t *testing.T) {
	ctx := context.Background()
	manager := systemdServiceManager{run: func(_ context.Context, command string, args ...string) (string, error) {
		if command == "busctl" {
			return "Failed to connect to system scope bus", errors.New("exit status 1")
		}
		if command == "systemctl" {
			return "Mon 2026-08-21 04:14:01.404504 UTC\n", nil
		}
		return "", errors.New("unexpected command")
	}}
	started, err := manager.StartedAt(ctx, 4321)
	if err != nil {
		t.Fatalf("StartedAt fallback failed: %v", err)
	}
	want := time.Date(2026, 8, 21, 4, 14, 1, 404504000, time.UTC)
	if !started.Equal(want) {
		t.Fatalf("StartedAt = %s; want %s", started, want)
	}
}

func TestSystemdStartedAtProcFallbackAnchorsSingleClock(t *testing.T) {
	ctx := context.Background()
	procRoot := t.TempDir()
	writeTestFile(t, filepath.Join(procRoot, "uptime"), "100.00 0.00\n")
	writeProcessStartFixture(t, procRoot, 4321, 9500)

	nowVal := time.Unix(1700000100, 123000000)
	nowCalls := 0
	manager := newSystemdServiceManager(
		func(context.Context, string, ...string) (string, error) {
			return "", errors.New("dbus and systemctl unavailable")
		},
		procRoot,
		func() time.Time {
			nowCalls++
			return nowVal
		},
	)
	first, err := manager.StartedAt(ctx, 4321)
	if err != nil {
		t.Fatalf("first StartedAt failed: %v", err)
	}

	// Simulate wall-clock and /proc/uptime drift across subsequent waitServiceStable polls.
	nowVal = nowVal.Add(255 * time.Millisecond)
	writeTestFile(t, filepath.Join(procRoot, "uptime"), "100.25 0.00\n")

	second, err := manager.StartedAt(ctx, 4321)
	if err != nil {
		t.Fatalf("second StartedAt failed: %v", err)
	}
	if !second.Equal(first) {
		t.Fatalf("StartedAt drifted across polls: first=%s second=%s", first, second)
	}
	if nowCalls != 2 {
		t.Fatalf("expected process clock to be anchored once (2 now calls), got %d", nowCalls)
	}
}

func TestSystemdWaitForConfigStartCoversProcClockUncertainty(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeTestFile(t, cfgPath, `{"inbounds":[]}`)

	// Set now to 995ms into the second so nextWholeSecondTarget is only 20ms away,
	// while the anchored /proc clock has 80ms uncertainty.
	now := time.Now().Truncate(time.Second).Add(995 * time.Millisecond)
	if err := os.Chtimes(cfgPath, now, now); err != nil {
		t.Fatal(err)
	}
	manager := systemdServiceManager{
		run: func(context.Context, string, ...string) (string, error) {
			return "", errors.New("busctl unavailable")
		},
		configPath: cfgPath,
		now:        func() time.Time { return now },
		clock: processStartClock{
			bootLower:   now.Add(-10 * time.Second),
			uncertainty: 80 * time.Millisecond,
		},
	}
	before := time.Now()
	if err := manager.waitForConfigStart(context.Background()); err != nil {
		t.Fatalf("waitForConfigStart failed: %v", err)
	}
	if elapsed := time.Since(before); elapsed < 75*time.Millisecond {
		t.Fatalf("waitForConfigStart waited only %s, expected >= 80ms clock uncertainty", elapsed)
	}
}

func TestOpenRCFindManagedPIDPrefersTrustedPIDFileAndValidatesExeAndUID(t *testing.T) {
	procRoot := t.TempDir()
	pidDir := t.TempDir()
	pidFile := filepath.Join(pidDir, "sing-box.pid")
	expectedBin := "/usr/bin/sing-box"

	// Valid root sing-box process (PID 201) + rogue non-root sing-box (PID 202)
	// + rogue fake binary with spoofed cmdline (PID 203).
	writeProcessFixtureFull(t, procRoot, 201, "/usr/bin/sing-box\x00run\x00-C\x00/etc/sing-box\x00", "S", expectedBin, 0)
	writeProcessFixtureFull(t, procRoot, 202, "/usr/bin/sing-box\x00run\x00-C\x00/etc/sing-box\x00", "S", expectedBin, 1000)
	writeProcessFixtureFull(t, procRoot, 203, "/usr/bin/sing-box\x00run\x00-C\x00/etc/sing-box\x00", "S", "/tmp/fake-sing-box", 0)

	// 1. Without pidfile (older Alpine node), restricted /proc fallback finds only PID 201.
	pid, err := findManagedSingboxPIDWithOptions(openRCPIDOptions{
		procRoot:       procRoot,
		pidFile:        pidFile,
		expectedBinary: expectedBin,
		allowedUIDs:    []int{0},
	})
	if err != nil || pid != 201 {
		t.Fatalf("fallback scan = %d, err=%v; want 201", pid, err)
	}

	// 2. With trusted pidfile pointing to PID 204 (even if 201 also exists), pidfile wins.
	writeProcessFixtureFull(t, procRoot, 204, "/usr/bin/sing-box\x00run\x00-C\x00/etc/sing-box\x00", "S", expectedBin+" (deleted)", 0)
	writeTestFile(t, pidFile, "204\n")
	pid, err = findManagedSingboxPIDWithOptions(openRCPIDOptions{
		procRoot:       procRoot,
		pidFile:        pidFile,
		expectedBinary: expectedBin,
		allowedUIDs:    []int{0},
	})
	if err != nil || pid != 204 {
		t.Fatalf("trusted pidfile = %d, err=%v; want 204", pid, err)
	}

	// 3. Pidfile pointing to untrusted UID or fake exe is ignored; fallback rejects ambiguity between 201 & 204.
	writeTestFile(t, pidFile, "202\n")
	if _, err := findManagedSingboxPIDWithOptions(openRCPIDOptions{
		procRoot:       procRoot,
		pidFile:        pidFile,
		expectedBinary: expectedBin,
		allowedUIDs:    []int{0},
	}); err == nil || !strings.Contains(err.Error(), "multiple") {
		t.Fatalf("expected invalid pidfile to be ignored and fallback to detect multiple valid PIDs, got err=%v", err)
	}

	// 4. Symlink pidfile is never trusted.
	_ = os.RemoveAll(filepath.Join(procRoot, "204"))
	linkPIDFile := filepath.Join(pidDir, "link.pid")
	if err := os.Symlink(pidFile, linkPIDFile); err != nil {
		t.Fatal(err)
	}
	if _, ok := readTrustedPIDFile(linkPIDFile); ok {
		t.Fatal("symlink pidfile was accepted")
	}

	// 5. Configured pidfile outside /run or /var/run falls back to default /run/sing-box.pid.
	confDir := t.TempDir()
	initPath := filepath.Join(confDir, "init")
	confPath := filepath.Join(confDir, "conf")
	writeTestFile(t, initPath, "pidfile=\"/tmp/evil.pid\"\ncommand_user=\"1000:1000\"\n")
	if got := openRCPidfilePath(initPath, confPath); got != openRCSingboxPIDFile {
		t.Fatalf("untrusted pidfile path accepted: %q", got)
	}
	writeTestFile(t, confPath, "pidfile=\"/run/sing-box-custom.pid\"\n")
	if got := openRCPidfilePath(initPath, confPath); got != "/run/sing-box-custom.pid" {
		t.Fatalf("trusted pidfile path = %q, want /run/sing-box-custom.pid", got)
	}
	uids := openRCAllowedUIDs(initPath, confPath)
	if len(uids) != 2 || uids[0] != 0 || uids[1] != 1000 {
		t.Fatalf("openRCAllowedUIDs = %v, want [0 1000]", uids)
	}
}
