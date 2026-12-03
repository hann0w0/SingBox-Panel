package main

import (
	"fmt"
	"os"
	"path/filepath"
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
