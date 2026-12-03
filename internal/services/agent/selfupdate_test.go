package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAgentChecksum(t *testing.T) {
	sum := sha256.Sum256([]byte("agent"))
	want := hex.EncodeToString(sum[:])
	got, err := parseAgentChecksum("  " + strings.ToUpper(want) + "\n")
	if err != nil || got != want {
		t.Fatalf("checksum = %q, err=%v; want %q", got, err, want)
	}
	for _, bad := range []string{"", "abc", strings.Repeat("z", 64), strings.Repeat("0", 62)} {
		if _, err := parseAgentChecksum(bad); err == nil {
			t.Fatalf("invalid checksum %q accepted", bad)
		}
	}
}

func TestValidateAgentBinary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf 'singbox-panel-agent test-build\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	version, err := validateAgentBinary(context.Background(), path)
	if err != nil || version != "test-build" {
		t.Fatalf("version = %q, err=%v", version, err)
	}
}

func TestUpgradeWatchdogKeepsSingboxUntouched(t *testing.T) {
	for _, required := range []string{
		agentPreviousBinary,
		agentReadyFile,
		agentExpectedSHAFile,
		"systemctl restart singbox-panel-agent.service",
		"rc-service singbox-panel-agent restart",
	} {
		if !strings.Contains(agentUpgradeScriptBody, required) {
			t.Fatalf("upgrade watchdog missing %q", required)
		}
	}
	if strings.Contains(agentUpgradeScriptBody, "/etc/sing-box") ||
		strings.Contains(agentUpgradeScriptBody, "sing-box.service") {
		t.Fatal("Agent upgrade watchdog must not modify sing-box")
	}
	if strings.Contains(agentUpgradeScriptBody, `rm -f "$BIN"`) {
		t.Fatal("rollback deletes the live Agent before the previous binary is ready")
	}
	for _, required := range []string{"ready_sha", "expected_sha", "rollback-ok", "rollback-failed"} {
		if !strings.Contains(agentUpgradeScriptBody, required) {
			t.Fatalf("upgrade watchdog missing status %q", required)
		}
	}
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(agentUpgradeScriptBody)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("upgrade watchdog shell syntax: %v: %s", err, out)
	}
}

func TestReadyMarkerContainsVersionAndChecksum(t *testing.T) {
	got := readyMarker("v1.0.2", "abc123")
	if got != "v1.0.2\nabc123\n" {
		t.Fatalf("ready marker = %q", got)
	}
}

func TestSelfUpdateAuthenticatesDownload(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	seenAuthorization := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuthorization = r.Header.Get("Authorization")
		http.Error(w, "stop before filesystem staging", http.StatusUnauthorized)
	}))
	defer server.Close()
	if _, err := SelfUpdate(context.Background(), server.URL, token, false); err == nil {
		t.Fatal("SelfUpdate unexpectedly succeeded")
	}
	if seenAuthorization != "Bearer "+token {
		t.Fatalf("Authorization = %q", seenAuthorization)
	}
}

func TestRestoreFileFromPreviousReplacesAtomically(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "agent")
	previous := filepath.Join(dir, "agent.prev")
	if err := os.WriteFile(live, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(previous, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := restoreFileFromPrevious(previous, live); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(live)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "old" {
		t.Fatalf("live binary = %q, want old", raw)
	}
}

func TestRestoreFileFromPreviousKeepsLiveWhenBackupMissing(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "agent")
	if err := os.WriteFile(live, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := restoreFileFromPrevious(filepath.Join(dir, "missing.prev"), live); err == nil {
		t.Fatal("missing previous binary must fail")
	}
	raw, err := os.ReadFile(live)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "new" {
		t.Fatalf("live binary changed after failed rollback: %q", raw)
	}
}

func TestRenderAgentUpgradeScriptBindsExpectedSHAAndChecksOwnership(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	rendered := renderAgentUpgradeScript(sha)
	if !strings.Contains(rendered, `MY_EXPECTED_SHA="`+sha+`"`) || !strings.Contains(rendered, "owns_upgrade") {
		t.Fatalf("rendered upgrade script missing ownership check: %s", rendered)
	}
	if strings.Contains(rendered, "__EXPECTED_SHA__") {
		t.Fatal("placeholder was not replaced")
	}
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(rendered)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("rendered upgrade script shell syntax: %v: %s", err, out)
	}
}

func TestSelfUpdateRejectsRedirectsWithoutLeakingAuthorization(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	redirectTargetHit := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectTargetHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/downgraded", http.StatusFound)
	}))
	defer redirector.Close()

	_, err := SelfUpdate(context.Background(), redirector.URL, token, false)
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("expected HTTP 302 rejection, got err=%v", err)
	}
	if redirectTargetHit {
		t.Fatal("SelfUpdate followed HTTP redirect")
	}
}

func TestStageAgentBinaryAtomicallyHardLinkAndCopyFallback(t *testing.T) {
	t.Run("hard-link backup and atomic swap", func(t *testing.T) {
		dir := t.TempDir()
		live := filepath.Join(dir, "agent")
		prev := filepath.Join(dir, "agent.prev")
		staged := filepath.Join(dir, ".agent-new")
		if err := os.WriteFile(live, []byte("old-binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(staged, []byte("new-binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := stageAgentBinaryAtomically(live, prev, staged); err != nil {
			t.Fatalf("stageAgentBinaryAtomically: %v", err)
		}
		gotLive, err := os.ReadFile(live)
		if err != nil || string(gotLive) != "new-binary" {
			t.Fatalf("live = %q, err=%v; want new-binary", gotLive, err)
		}
		gotPrev, err := os.ReadFile(prev)
		if err != nil || string(gotPrev) != "old-binary" {
			t.Fatalf("prev = %q, err=%v; want old-binary", gotPrev, err)
		}
	})

	t.Run("copy fallback when hard link fails", func(t *testing.T) {
		dir := t.TempDir()
		live := filepath.Join(dir, "agent")
		prev := filepath.Join(dir, "agent.prev")
		staged := filepath.Join(dir, ".agent-new")
		if err := os.WriteFile(live, []byte("old-copy"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(staged, []byte("new-copy"), 0o755); err != nil {
			t.Fatal(err)
		}
		failLink := func(string, string) error { return os.ErrPermission }
		if err := stageAgentBinaryAtomicallyWithLink(live, prev, staged, failLink); err != nil {
			t.Fatalf("stageAgentBinaryAtomicallyWithLink fallback: %v", err)
		}
		gotLive, err := os.ReadFile(live)
		if err != nil || string(gotLive) != "new-copy" {
			t.Fatalf("live = %q, err=%v; want new-copy", gotLive, err)
		}
		gotPrev, err := os.ReadFile(prev)
		if err != nil || string(gotPrev) != "old-copy" {
			t.Fatalf("prev = %q, err=%v; want old-copy", gotPrev, err)
		}
	})

	t.Run("failed final rename keeps live intact", func(t *testing.T) {
		dir := t.TempDir()
		live := filepath.Join(dir, "agent")
		prev := filepath.Join(dir, "agent.prev")
		if err := os.WriteFile(live, []byte("still-alive"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := stageAgentBinaryAtomically(live, prev, filepath.Join(dir, "nonexistent")); err == nil {
			t.Fatal("expected error when newTmpPath is missing")
		}
		gotLive, err := os.ReadFile(live)
		if err != nil || string(gotLive) != "still-alive" {
			t.Fatalf("live changed on failed swap: %q, err=%v", gotLive, err)
		}
	})
}
