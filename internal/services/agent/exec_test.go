package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func processExited(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return true
	}
	if runtime.GOOS == "linux" {
		raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
		if errors.Is(err, os.ErrNotExist) {
			// Re-check signal probe in case init reaped the zombie between checks.
			return syscall.Kill(pid, 0) != nil
		}
		if err == nil {
			state, parseErr := parseProcessState(string(raw))
			return parseErr == nil && (state == "Z" || state == "X" || state == "x")
		}
	}
	return false
}

func waitProcessExited(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if processExited(pid) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRunCancellationKillsOrdinaryChildProcess(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := run(ctx, "sh", "-c", `sleep 60 & child=$!; printf '%s\n' "$child" > "$1"; wait "$child"`, "agent-test", pidFile)
		done <- err
	}()
	var pid int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
			if pid > 0 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("child process did not report its PID")
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("child was not alive before cancellation: %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled command reported success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run did not return after cancellation")
	}
	if !waitProcessExited(pid, 3*time.Second) {
		t.Fatalf("ordinary child process %d survived cancellation", pid)
	}
}

func TestRunCancellationForceKillsSigtermIgnoringDescendant(t *testing.T) {
	prevGrace := commandKillGracePeriod
	commandKillGracePeriod = 150 * time.Millisecond
	t.Cleanup(func() { commandKillGracePeriod = prevGrace })

	pidFile := filepath.Join(t.TempDir(), "stubborn.pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Both parent shell and background child trap and ignore SIGTERM; only
	// SIGKILL to the process group (-pgid) can clean up the descendant.
	done := make(chan error, 1)
	go func() {
		_, err := run(ctx, "sh", "-c",
			`trap '' TERM; sh -c 'trap "" TERM; printf "%s\n" "$$" > "$1"; while :; do sleep 1; done' _ "$1" & wait`,
			"agent-test", pidFile)
		done <- err
	}()

	var pid int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
			if pid > 0 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("SIGTERM-ignoring descendant did not report its PID")
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("descendant was not alive before cancellation: %v", err)
	}

	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled command reported success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run did not escalate to SIGKILL and return after grace period")
	}
	if !waitProcessExited(pid, 3*time.Second) {
		t.Fatalf("SIGTERM-ignoring descendant %d survived process-group SIGKILL", pid)
	}
}

func TestRunExecHelper(t *testing.T) {
	mode := os.Getenv("AGENT_EXEC_TEST_HELPER")
	if mode == "" {
		return
	}
	pidFile := os.Getenv("AGENT_EXEC_TEST_PIDFILE")
	switch mode {
	case "spawn-detached-pipe-holder":
		// Ignore SIGTERM in the leader so run() escalates to SIGKILL on -pgid,
		// while the setsid descendant remains alive holding stdout/stderr open.
		signal.Ignore(syscall.SIGTERM)
		child := exec.Command(os.Args[0], "-test.run=^TestRunExecHelper$")
		child.Env = append(os.Environ(), "AGENT_EXEC_TEST_HELPER=hold-pipes", "AGENT_EXEC_TEST_PIDFILE="+pidFile)
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		for {
			time.Sleep(time.Second)
		}
	case "hold-pipes":
		_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o600)
		for {
			time.Sleep(time.Second)
		}
	}
}

func TestRunCancellationDoesNotHangWhenDetachedOrphanHoldsPipes(t *testing.T) {
	prevGrace := commandKillGracePeriod
	prevWaitDelay := commandWaitDelay
	commandKillGracePeriod = 100 * time.Millisecond
	commandWaitDelay = 150 * time.Millisecond
	t.Cleanup(func() {
		commandKillGracePeriod = prevGrace
		commandWaitDelay = prevWaitDelay
	})

	pidFile := filepath.Join(t.TempDir(), "orphan.pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := run(ctx, "env",
			"AGENT_EXEC_TEST_HELPER=spawn-detached-pipe-holder",
			"AGENT_EXEC_TEST_PIDFILE="+pidFile,
			os.Args[0], "-test.run=^TestRunExecHelper$",
		)
		done <- err
	}()

	var orphanPID int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(pidFile); err == nil {
			orphanPID, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
			if orphanPID > 0 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if orphanPID == 0 {
		t.Fatal("detached pipe-holding orphan did not report its PID")
	}
	t.Cleanup(func() {
		_ = syscall.Kill(orphanPID, syscall.SIGKILL)
		waitProcessExited(orphanPID, 2*time.Second)
	})
	if err := syscall.Kill(orphanPID, 0); err != nil {
		t.Fatalf("orphan process %d was not alive before cancellation: %v", orphanPID, err)
	}

	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled command with detached pipe holder reported success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run hung waiting on stdout/stderr pipes held by detached setsid orphan")
	}
}
