// Package agent implements the VPS-side daemon: it installs and manages the
// official sing-box, applies panel-generated configs, and reverse-connects to
// the panel over WebSocket. It never runs arbitrary shell from the panel; only
// the fixed command set is handled.
package agent

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const maxCommandOutputBytes = 1 << 20

var (
	commandKillGracePeriod = 5 * time.Second
	commandWaitDelay       = 5 * time.Second
)

type cappedCommandOutput struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	truncated bool
}

func (b *cappedCommandOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	written := len(p)
	remaining := maxCommandOutputBytes - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
			b.truncated = true
		}
		_, _ = b.buf.Write(p)
	} else {
		b.truncated = true
	}
	return written, nil
}

func (b *cappedCommandOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.buf.String()
	if b.truncated {
		out += "\n[command output truncated]"
	}
	return out
}

// run executes a command and returns trimmed combined output. On context
// cancellation it first sends SIGTERM to the entire process group; if the
// process group has not exited within commandKillGracePeriod, it escalates to
// SIGKILL on -pgid before cmd.Wait() finishes reaping so descendants that
// ignore SIGTERM cannot survive or be missed after leader PID reuse.
// cmd.WaitDelay bounds pipe draining if a detached (setsid) descendant keeps
// stdout/stderr open after the process group exits.
func run(ctx context.Context, name string, args ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = commandWaitDelay
	var buf cappedCommandOutput
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		return strings.TrimSpace(buf.String()), err
	}
	pgid := cmd.Process.Pid
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	var err error
	select {
	case err = <-waitDone:
	case <-ctx.Done():
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		timer := time.NewTimer(commandKillGracePeriod)
		select {
		case err = <-waitDone:
			timer.Stop()
		case <-timer.C:
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			waitTimer := time.NewTimer(commandWaitDelay + time.Second)
			select {
			case err = <-waitDone:
				waitTimer.Stop()
			case <-waitTimer.C:
				err = ctx.Err()
			}
		}
		if err == nil {
			err = ctx.Err()
		}
	}
	return strings.TrimSpace(buf.String()), err
}

// runShell executes a /bin/sh -c script (used for the official install pipes).
func runShell(ctx context.Context, script string) (string, error) {
	return run(ctx, "sh", "-c", script)
}
