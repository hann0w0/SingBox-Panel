package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

func TestWarnDeprecatedTokenFlag(t *testing.T) {
	var warnings []string
	warnf := func(format string, args ...any) {
		warnings = append(warnings, fmt.Sprintf(format, args...))
	}
	warnDeprecatedTokenFlag("", warnf)
	if len(warnings) != 0 {
		t.Fatalf("unexpected warning for empty token flag: %v", warnings)
	}
	warnDeprecatedTokenFlag("secret-token", warnf)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "--token is deprecated") {
		t.Fatalf("expected deprecation warning, got %v", warnings)
	}
}

func TestReadConfFileWarnsOnPermissiveModeWithoutRejecting(t *testing.T) {
	dir := t.TempDir()
	loosePath := filepath.Join(dir, "loose.conf")
	if err := os.WriteFile(loosePath, []byte("URL=https://panel.example.com\nTOKEN=abcdef\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loosePath, 0o644); err != nil {
		t.Fatal(err)
	}

	var looseWarnings []string
	conf := readConfFileWithWarn(loosePath, func(format string, args ...any) {
		looseWarnings = append(looseWarnings, fmt.Sprintf(format, args...))
	})
	if conf["URL"] != "https://panel.example.com" || conf["TOKEN"] != "abcdef" {
		t.Fatalf("permissive config should still load: %+v", conf)
	}
	if len(looseWarnings) != 1 || !strings.Contains(looseWarnings[0], "overly permissive") {
		t.Fatalf("expected permissive mode warning, got %v", looseWarnings)
	}

	strictPath := filepath.Join(dir, "strict.conf")
	if err := os.WriteFile(strictPath, []byte("URL=https://panel.example.com\nTOKEN=abcdef\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var strictWarnings []string
	conf = readConfFileWithWarn(strictPath, func(format string, args ...any) {
		strictWarnings = append(strictWarnings, fmt.Sprintf(format, args...))
	})
	if conf["TOKEN"] != "abcdef" {
		t.Fatalf("strict config failed to load: %+v", conf)
	}
	if len(strictWarnings) != 0 {
		t.Fatalf("unexpected warning for 0600 config: %v", strictWarnings)
	}
}

func TestTuneAgentRuntimeMemory(t *testing.T) {
	origGC := debug.SetGCPercent(100)
	origLimit := debug.SetMemoryLimit(-1)
	t.Cleanup(func() {
		debug.SetGCPercent(origGC)
		debug.SetMemoryLimit(origLimit)
	})

	t.Setenv("GOGC", "")
	t.Setenv("GOMEMLIMIT", "")
	tuneAgentRuntimeMemory()
	if got := debug.SetGCPercent(-1); got != 40 {
		t.Fatalf("default agent GOGC = %d, want 40", got)
	}
	if got := debug.SetMemoryLimit(-1); got != 32<<20 {
		t.Fatalf("default agent GOMEMLIMIT = %d, want %d", got, 32<<20)
	}

	debug.SetGCPercent(100)
	debug.SetMemoryLimit(64 << 20)
	t.Setenv("GOGC", "100")
	t.Setenv("GOMEMLIMIT", "64MiB")
	tuneAgentRuntimeMemory()
	if got := debug.SetGCPercent(-1); got != 100 {
		t.Fatalf("env override GOGC was overwritten: got %d", got)
	}
	if got := debug.SetMemoryLimit(-1); got != 64<<20 {
		t.Fatalf("env override GOMEMLIMIT was overwritten: got %d", got)
	}
}
