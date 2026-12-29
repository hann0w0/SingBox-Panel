package agent

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

func TestFollowLogFileHandlesInitialTailAppendCopytruncateAndRename(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "sing-box.log")
	if err := os.WriteFile(logPath, []byte("line1\nline2\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	got := make(chan string, 16)
	done := make(chan struct{})
	go func() {
		defer close(done)
		followLogFile(ctx, logPath, 2, func(line string) {
			got <- line
		})
	}()

	waitLine := func(want string) {
		t.Helper()
		select {
		case line := <-got:
			if line != want {
				t.Fatalf("got line %q, want %q", line, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for %q", want)
		}
	}

	// Initial tail of last 2 lines.
	waitLine("line2")
	waitLine("line3")

	// Live append.
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("appended\n")
	_ = f.Close()
	waitLine("appended")

	// copytruncate (file shrinks below current offset).
	if err := os.WriteFile(logPath, []byte("after-trunc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitLine("after-trunc")

	// Rename + recreate rotation (new inode).
	if err := os.Rename(logPath, logPath+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("after-rename\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitLine("after-rename")

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("followLogFile did not exit on cancel")
	}
}

func TestInstallDNFVerifiesGPGAndChecksStopError(t *testing.T) {
	script := installDNFScript(protocol.ChannelStable)
	for _, want := range []string{sagernetAPTGPGFingerprint, "rpm --import", "gpgcheck=1", "RPM-GPG-KEY-sagernet"} {
		if !strings.Contains(script, want) {
			t.Fatalf("installDNFScript missing %q:\n%s", want, script)
		}
	}
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("installDNFScript sh -n failed: %v: %s", err, out)
	}

	// Verify uninstallSingboxScript syntax too.
	uCmd := exec.Command("sh", "-n")
	uCmd.Stdin = strings.NewReader(uninstallSingboxScript)
	if out, err := uCmd.CombinedOutput(); err != nil {
		t.Fatalf("uninstallSingboxScript sh -n failed: %v: %s", err, out)
	}

	// Verify stopService error aborts before removing sample config.
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	stopErr := errors.New("stop failed")
	activeChecks := 0
	installer := singboxInstaller{
		run: func(_ context.Context, command string, args ...string) (string, error) {
			if command == "curl" {
				return "", os.WriteFile(args[2], []byte("#!/bin/sh\nexit 0\n"), 0o600)
			}
			// Simulate package dropping sample config during install.
			return "", os.WriteFile(cfgPath, []byte(`{"sample":true}`), 0o600)
		},
		detectVersion: func(context.Context) (bool, string) { return true, "1.14.0" },
		serviceActive: func(context.Context) bool {
			activeChecks++
			return activeChecks > 1 // inactive before install, active after package install
		},
		stopService: func(context.Context) error { return stopErr },
		configPath:  cfgPath,
	}
	_, err := installer.install(context.Background(), protocol.ChannelStable, "", protocol.MethodScript)
	if !errors.Is(err, stopErr) {
		t.Fatalf("expected stopService error, got %v", err)
	}
	if _, statErr := os.Stat(cfgPath); statErr != nil {
		t.Fatalf("sample config should remain untouched when stopService fails: %v", statErr)
	}
}

func TestHTTPBaseCaseInsensitiveScheme(t *testing.T) {
	if got := httpBase("WSS://panel.example.com/api/agent/ws"); got != "https://panel.example.com" {
		t.Fatalf("httpBase(WSS) = %q", got)
	}
	if got := httpBase("WS://127.0.0.1:8080/api/agent/ws"); got != "http://127.0.0.1:8080" {
		t.Fatalf("httpBase(WS) = %q", got)
	}
}

func TestStatsStreamClosedEventCountsFinalDeltasWithoutConnection(t *testing.T) {
	s := newTrafficSampler()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	s.startedAt = now.Add(-time.Minute)
	s.haveSample = true
	sess := newStreamSession(now)

	s.applyStreamEvents(sess, connectionEvents{
		Events: []connectionEvent{{
			Type: connectionEventNew,
			ID:   "c1",
			Connection: &streamConnection{
				ID: "c1", Inbound: "in1", User: "alice",
				CreatedAt: now.UnixMilli(), UplinkTotal: 100, DownlinkTotal: 200,
			},
		}},
	}, now)

	// Closed event with nil Connection carrying final deltas.
	s.applyStreamEvents(sess, connectionEvents{
		Events: []connectionEvent{{
			Type:          connectionEventClosed,
			ID:            "c1",
			UplinkDelta:   50,
			DownlinkDelta: 75,
		}},
	}, now.Add(time.Second))

	u := s.pendingUser("in1", "alice")
	if u.Upload != 150 || u.Download != 275 {
		t.Fatalf("closed event deltas dropped: got up=%d down=%d, want 150/275", u.Upload, u.Download)
	}
}

func TestTrafficLedgerUnassignedDisabledAndTombstoneCompaction(t *testing.T) {
	s := newTrafficSampler()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	s.haveSample = true
	s.setStatsStreamDisabled(true)

	s.mu.Lock()
	s.observeConnection("conn-1", "in1", "", [2]uint64{100, 200}, false, now)
	if len(s.ledger["conn-1"].unassigned) != 0 || s.unassignedCount != 0 {
		s.mu.Unlock()
		t.Fatalf("unassigned map populated despite disabled stats stream: %v", s.ledger["conn-1"].unassigned)
	}
	// Evict past 2*maxTrafficTombstones to verify slice compaction.
	for i := 0; i < 2*maxTrafficTombstones+100; i++ {
		id := "c-" + strconv.Itoa(i)
		s.ledger[id] = &ledgerEntry{firstSeen: now}
		s.closeConnection(id)
	}
	orderLen := len(s.tombstoneOrder)
	orderCap := cap(s.tombstoneOrder)
	s.mu.Unlock()

	if orderLen != maxTrafficTombstones {
		t.Fatalf("tombstoneOrder len = %d, want %d", orderLen, maxTrafficTombstones)
	}
	if orderCap > 2*maxTrafficTombstones {
		t.Fatalf("tombstoneOrder cap = %d exceeded compaction threshold", orderCap)
	}
}

func TestICMPPingCommandSelectsIPv6AndLatencyRunnerStartSyncRace(t *testing.T) {
	cmd, args := icmpPingCommand(netip.MustParseAddr("2001:4860:4860::8888"))
	if runtime.GOOS == "darwin" {
		if cmd != "ping6" {
			t.Fatalf("darwin IPv6 cmd = %q, want ping6", cmd)
		}
	} else {
		if cmd != "ping" || len(args) == 0 || args[0] != "-6" {
			t.Fatalf("linux IPv6 cmd = %q %v, want ping -6", cmd, args)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	r := newLatencyRunner(nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.start(ctx)
	}()
	for i := 0; i < 10; i++ {
		r.sync([]protocol.LatencyTaskSpec{{ID: uint(i + 1), Type: "tcp", Target: "127.0.0.1:1", IntervalSec: 60}})
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("latencyRunner did not stop cleanly")
	}
}
