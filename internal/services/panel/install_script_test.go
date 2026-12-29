package panel

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBinaryInstallerRunsPanelAsRoot(t *testing.T) {
	raw, err := os.ReadFile("../../../install.sh")
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	script := string(raw)
	for _, required := range []string{
		"User=root",
		"Group=root",
		"ProtectSystem=strict",
		"RestrictNamespaces=true",
		`chown -R root:root "$INSTALL_REAL/data" "$INSTALL_REAL/.update"`,
		`chmod 600 "$PANEL_CONFIG"`,
	} {
		if !strings.Contains(script, required) {
			t.Errorf("install.sh is missing root deployment contract %q", required)
		}
	}
	for _, forbidden := range []string{"PANEL_USER=", "PANEL_GROUP=", "ensure_panel_user"} {
		if strings.Contains(script, forbidden) {
			t.Errorf("install.sh still contains low-privilege account logic %q", forbidden)
		}
	}
}

func TestBinaryInstallerGuardsDestructiveOperationsAndNetworkDownloads(t *testing.T) {
	raw, err := os.ReadFile("../../../install.sh")
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	script := string(raw)
	for _, required := range []string{
		`panel_process_running`,
		`refusing to uninstall while singbox-panel is still running`,
		`find "$INSTALL_DIR" -depth -delete || die`,
		`--connect-timeout 10`,
		`--max-time 300`,
		`--retry 3`,
		`service_enabled_by_install`,
		`systemctl disable "$SERVICE_NAME"`,
	} {
		if !strings.Contains(script, required) {
			t.Errorf("install.sh is missing safety contract %q", required)
		}
	}
	if strings.Contains(script, `for temp_file in ${TEMP_FILES+`) || strings.Contains(script, `for temp_dir in ${TEMP_DIRS+`) {
		t.Fatal("temporary-file cleanup still expands arrays without safe quoting")
	}
}

func TestBinaryInstallerHelpAndEarlyExitCleanup(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is required to execute install.sh")
	}

	scriptPath := filepath.Join("..", "..", "..", "install.sh")
	run := func(args ...string) (int, string, string) {
		t.Helper()
		cmd := exec.Command("bash", append([]string{scriptPath}, args...)...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		code := 0
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				t.Fatalf("run install.sh %v: %v", args, err)
			}
		}
		return code, stdout.String(), stderr.String()
	}

	for _, flag := range []string{"--help", "-h"} {
		code, stdout, stderr := run(flag)
		if code != 0 {
			t.Fatalf("install.sh %s exited %d: stderr=%s", flag, code, stderr)
		}
		if !strings.Contains(stdout, "SingBox Panel installer") {
			t.Fatalf("install.sh %s missing usage banner: %s", flag, stdout)
		}
		if strings.Contains(stderr, "unbound variable") {
			t.Fatalf("install.sh %s hit unbound variable in trap: %s", flag, stderr)
		}
	}

	for _, tc := range []struct {
		args []string
		want string
	}{
		{args: []string{"--unknown-flag"}, want: "unknown option: --unknown-flag"},
		{args: []string{"--port"}, want: "--port requires a value"},
		{args: []string{"--purge"}, want: "--purge requires --uninstall"},
	} {
		// Pass --purge alone only works past root check; skip root-gated case if non-root.
		if tc.args[0] == "--purge" && os.Geteuid() != 0 {
			continue
		}
		code, _, stderr := run(tc.args...)
		if code == 0 {
			t.Fatalf("install.sh %v unexpectedly succeeded", tc.args)
		}
		if !strings.Contains(stderr, tc.want) || strings.Contains(stderr, "unbound variable") {
			t.Fatalf("install.sh %v stderr = %q, want %q without unbound variable", tc.args, stderr, tc.want)
		}
	}

	if os.Geteuid() != 0 {
		code, _, stderr := run()
		if code == 0 {
			t.Fatal("non-root install.sh unexpectedly succeeded")
		}
		if !strings.Contains(stderr, "run this installer as root") || strings.Contains(stderr, "unbound variable") {
			t.Fatalf("non-root early exit stderr = %q", stderr)
		}
	}
}

func TestBinaryInstallerUninstallAndInstallSuccessPaths(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is required to execute install.sh")
	}

	root := t.TempDir()
	rawScript, err := os.ReadFile(filepath.Join("..", "..", "..", "install.sh"))
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}

	installDir := filepath.Join(root, "opt", "singbox-panel")
	panelBin := filepath.Join(root, "usr-local-bin-singbox-panel")
	serviceFile := filepath.Join(root, "etc-systemd-singbox-panel.service")
	binDir := filepath.Join(root, "bin")
	tmpDir := filepath.Join(root, "tmp")
	// flock releases the lock on exit but leaves the lock file in the runtime directory.
	runDir := filepath.Join(root, "run")
	fixtureDir := filepath.Join(root, "fixtures")
	for _, dir := range []string{binDir, tmpDir, runDir, fixtureDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Redirect privileged filesystem targets and root guard into the test sandbox
	// while exercising the real script logic and EXIT cleanup trap unchanged.
	sandboxed := strings.ReplaceAll(string(rawScript), `for candidate in /run /var/run /var/lib`, `for candidate in "`+runDir+`"`)
	sandboxed = strings.ReplaceAll(sandboxed, `PANEL_BIN="/usr/local/bin/singbox-panel"`, `PANEL_BIN="`+panelBin+`"`)
	sandboxed = strings.ReplaceAll(sandboxed, `SERVICE_FILE="/etc/systemd/system/singbox-panel.service"`, `SERVICE_FILE="`+serviceFile+`"`)
	sandboxed = strings.ReplaceAll(sandboxed, `[[ ${EUID:-$(id -u)} -eq 0 ]] || die "run this installer as root (for example: sudo ./install.sh)"`, `true`)
	sandboxed = strings.ReplaceAll(sandboxed, `install -d -m 700 -o root -g root`, `install -d -m 700`)

	sandboxScript := filepath.Join(root, "install.sh")
	if err := os.WriteFile(sandboxScript, []byte(sandboxed), 0o755); err != nil {
		t.Fatal(err)
	}

	// Build verifiable single-binary release fixtures.
	version := "v1.0.17"
	binaryBytes := []byte("#!/bin/sh\nexit 0\n")
	binaryPath := filepath.Join(fixtureDir, "singbox-panel-linux-amd64")
	if err := os.WriteFile(binaryPath, binaryBytes, 0o755); err != nil {
		t.Fatal(err)
	}

	checksums := fmt.Sprintf("%x  %s\n", sha256.Sum256(binaryBytes), "singbox-panel-linux-amd64")
	if err := os.WriteFile(filepath.Join(fixtureDir, "checksums.txt"), []byte(checksums), 0o644); err != nil {
		t.Fatal(err)
	}

	writeStub := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeStub("uname", "#!/bin/sh\nif [ \"$1\" = \"-m\" ]; then echo x86_64; else echo Linux; fi\n")
	writeStub("chown", "#!/bin/sh\nexit 0\n")
	writeStub("systemctl", "#!/bin/sh\nif [ \"$1\" = \"is-active\" ]; then exit 3; fi\nexit 0\n")
	writeStub("curl", fmt.Sprintf(`#!/bin/sh
out=""
url=""
for arg in "$@"; do :; done
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    http://*|https://*) url="$1"; shift ;;
    *) shift ;;
  esac
done
case "$url" in
  *"/api/health"|*"/api/ready") printf 'ok'; exit 0 ;;
  *)
    name="${url##*/}"
    if [ -n "$out" ] && [ -f "%s/$name" ]; then
      cp "%s/$name" "$out"
      exit 0
    fi
    exit 22
    ;;
esac
`, fixtureDir, fixtureDir))

	runSandboxed := func(args ...string) (string, string) {
		t.Helper()
		cmd := exec.Command("bash", append([]string{sandboxScript}, args...)...)
		cmd.Env = []string{
			"PATH=" + binDir + ":/usr/bin:/bin:/usr/sbin:/sbin",
			"TMPDIR=" + tmpDir,
			"HOME=" + root,
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("sandboxed install.sh %v failed: %v\nstdout=%s\nstderr=%s", args, err, stdout.String(), stderr.String())
		}
		if strings.Contains(stderr.String(), "unbound variable") {
			t.Fatalf("sandboxed install.sh %v hit unbound variable: %s", args, stderr.String())
		}
		return stdout.String(), stderr.String()
	}

	// 1. Successful install path.
	stdout, _ := runSandboxed(
		"--install-dir", installDir,
		"--base-url", "https://panel.example.com",
		"--version", version,
		"--non-interactive",
	)
	if !strings.Contains(stdout, "Installation complete.") {
		t.Fatalf("install output missing completion summary: %s", stdout)
	}
	if _, err := os.Stat(panelBin); err != nil {
		t.Fatalf("expected installed binary at %s: %v", panelBin, err)
	}
	if _, err := os.Stat(serviceFile); err != nil {
		t.Fatalf("expected systemd unit at %s: %v", serviceFile, err)
	}
	if _, err := os.Stat(filepath.Join(installDir, "web")); !os.IsNotExist(err) {
		t.Fatalf("single-binary install must not create legacy web directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(installDir, "dist")); !os.IsNotExist(err) {
		t.Fatalf("single-binary install must not create legacy dist directory: %v", err)
	}
	cfgBytes, err := os.ReadFile(filepath.Join(installDir, "panel.yaml"))
	if err != nil {
		t.Fatalf("read panel.yaml: %v", err)
	}
	if strings.Contains(string(cfgBytes), "web_dir:") || strings.Contains(string(cfgBytes), "agents_dir:") {
		t.Fatalf("fresh single-binary config must not include web_dir/agents_dir: %s", cfgBytes)
	}
	if leftover, err := filepath.Glob(filepath.Join(tmpDir, "singbox-panel*")); err != nil || len(leftover) > 0 {
		t.Fatalf("expected temp files cleaned up, found %v (err=%v)", leftover, err)
	}
	if leftover, err := filepath.Glob(filepath.Join(installDir, ".rollback.*")); err != nil || len(leftover) > 0 {
		t.Fatalf("expected rollback dirs cleaned up, found %v (err=%v)", leftover, err)
	}

	// 1b. Legacy upgrade removes leftover web/ and dist/ directories and prunes
	// default web_dir/agents_dir lines while preserving database and custom keys.
	if err := os.MkdirAll(filepath.Join(installDir, "web", "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installDir, "web", "dist", "index.html"), []byte("old-web"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(installDir, "dist", "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installDir, "dist", "agents", "singbox-panel-agent-linux-amd64"), []byte("old-agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installDir, "data", "keep.db"), []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	realInstallDir, err := filepath.EvalSymlinks(installDir)
	if err != nil {
		t.Fatal(err)
	}
	legacyCfg := string(cfgBytes) +
		fmt.Sprintf("agents_dir: %q\nweb_dir: %q\n", filepath.Join(realInstallDir, "dist", "agents"), filepath.Join(realInstallDir, "web", "dist"))
	if err := os.WriteFile(filepath.Join(installDir, "panel.yaml"), []byte(legacyCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, _ = runSandboxed(
		"--install-dir", installDir,
		"--version", version,
		"--non-interactive",
	)
	if !strings.Contains(stdout, "Installation complete.") {
		t.Fatalf("upgrade output missing completion summary: %s", stdout)
	}
	if _, err := os.Stat(filepath.Join(installDir, "web")); !os.IsNotExist(err) {
		t.Fatalf("legacy web directory survived upgrade: %v", err)
	}
	if _, err := os.Stat(filepath.Join(installDir, "dist")); !os.IsNotExist(err) {
		t.Fatalf("legacy dist/agents directory survived upgrade: %v", err)
	}
	upgradedCfg, err := os.ReadFile(filepath.Join(installDir, "panel.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(upgradedCfg), "web_dir:") || strings.Contains(string(upgradedCfg), "agents_dir:") {
		t.Fatalf("legacy default web_dir/agents_dir lines survived upgrade: %s", upgradedCfg)
	}
	if _, err := os.Stat(filepath.Join(installDir, "data", "keep.db")); err != nil {
		t.Fatalf("upgrade must preserve database: %v", err)
	}

	// 2. Non-purge uninstall path (keeps data/ and panel.yaml, TEMP_FILES/TEMP_DIRS empty).
	stdout, _ = runSandboxed("--install-dir", installDir, "--uninstall", "--yes")
	if !strings.Contains(stdout, "SingBox Panel uninstalled.") {
		t.Fatalf("uninstall output missing summary: %s", stdout)
	}
	if _, err := os.Stat(panelBin); !os.IsNotExist(err) {
		t.Fatalf("expected binary removed after uninstall")
	}
	if _, err := os.Stat(filepath.Join(installDir, "data", "keep.db")); err != nil {
		t.Fatalf("non-purge uninstall must preserve data: %v", err)
	}

	// 3. Purge uninstall path (removes entire real installDir).
	stdout, _ = runSandboxed("--install-dir", realInstallDir, "--uninstall", "--purge", "--yes")
	if !strings.Contains(stdout, "SingBox Panel completely uninstalled.") {
		t.Fatalf("purge uninstall output missing summary: %s", stdout)
	}
	if _, err := os.Stat(realInstallDir); !os.IsNotExist(err) {
		t.Fatalf("purge uninstall must remove %s", realInstallDir)
	}
}

func TestBinaryInstallerHardenedPurgeAndBootstrapScrub(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is required to execute install.sh")
	}
	rawScript, err := os.ReadFile(filepath.Join("..", "..", "..", "install.sh"))
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	scriptText := string(rawScript)

	// 1. clear_binary_bootstrap_password scrubs password even when comments appear
	// on admin: or at column 0 inside the admin section.
	scrubFn := installerFunction(t, scriptText, "clear_binary_bootstrap_password")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "panel.yaml")
	sampleCfg := `listen: "127.0.0.1:32334"
admin: # initial bootstrap admin
# column-zero comment inside admin block must not end section
  email: "admin"
  password: "bootstrap-secret-value"
database:
  driver: sqlite
`
	if err := os.WriteFile(cfgPath, []byte(sampleCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", "set -eu\nINSTALL_REAL="+shellQuote(dir)+"\nPANEL_CONFIG="+shellQuote(cfgPath)+"\nchown() { :; }\n"+scrubFn+"\nclear_binary_bootstrap_password\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clear_binary_bootstrap_password failed: %v: %s", err, out)
	}
	scrubbed, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(scrubbed), "bootstrap-secret-value") || !strings.Contains(string(scrubbed), `  password: ""`) {
		t.Fatalf("bootstrap password was not scrubbed across comment boundary:\n%s", scrubbed)
	}

	// 2. validate_install_dir rejects symlink with trailing slash, symlink ancestor on purge,
	// and critical system directories, while allowing /opt/<subdir>.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realTarget := filepath.Join(root, "real-panel")
	if err := os.MkdirAll(realTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkDir := filepath.Join(root, "link-panel")
	if err := os.Symlink(realTarget, symlinkDir); err != nil {
		t.Fatal(err)
	}
	parentLink := filepath.Join(root, "parent-link")
	if err := os.Symlink(realTarget, parentLink); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(realTarget, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	validateFn := installerFunction(t, scriptText, "validate_install_dir")
	runValidate := func(action string, purge int, dirArg string) error {
		snippet := fmt.Sprintf("set -eu\ndie() { echo \"$*\" >&2; exit 1; }\nACTION=%q\nPURGE_DATA=%d\nINSTALL_DIR=%q\n%s\nvalidate_install_dir\n", action, purge, dirArg, validateFn)
		return exec.Command("bash", "-c", snippet).Run()
	}
	for _, bad := range []string{
		symlinkDir + "/",
		"/etc",
		"/etc/singbox-panel",
		"/usr/local",
		"/var/lib",
		"/boot",
		"/tmp",
		"/sbin",
	} {
		if err := runValidate("uninstall", 1, bad); err == nil {
			t.Fatalf("unsafe/symlink install dir %q was accepted", bad)
		}
	}
	if err := runValidate("uninstall", 1, filepath.Join(parentLink, "sub")); err == nil {
		t.Fatal("symlinked ancestor directory was accepted for --uninstall --purge")
	}
	if err := runValidate("install", 0, "/opt/singbox-panel"); err != nil {
		t.Fatalf("legal /opt/singbox-panel directory was rejected: %v", err)
	}

	// 3. --uninstall --purge refuses a directory lacking SingBox Panel characteristic files.
	nonPanelDir := filepath.Join(root, "unrelated-app")
	if err := os.MkdirAll(nonPanelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonPanelDir, "important.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	isPanelFn := installerFunction(t, scriptText, "is_panel_install_dir")
	checkNonPanel := exec.Command("bash", "-c", "set -eu\n"+isPanelFn+"\nis_panel_install_dir "+shellQuote(nonPanelDir)+"\n")
	if err := checkNonPanel.Run(); err == nil {
		t.Fatal("unrelated directory was mistakenly recognized as a SingBox Panel install dir")
	}
	if err := os.WriteFile(filepath.Join(nonPanelDir, "panel.yaml"), []byte("listen: 127.0.0.1:32334\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	checkPanel := exec.Command("bash", "-c", "set -eu\n"+isPanelFn+"\nis_panel_install_dir "+shellQuote(nonPanelDir)+"\n")
	if err := checkPanel.Run(); err != nil {
		t.Fatalf("valid panel directory with panel.yaml was rejected: %v", err)
	}

	// 4. Reinstall branch includes ADMIN_PROVIDED and PASSWORD_PROVIDED when EXISTING_DATABASE=0.
	if !strings.Contains(scriptText, `"$ADMIN_PROVIDED" -eq 1 || "$PASSWORD_PROVIDED" -eq 1`) {
		t.Fatal("reinstall branch is missing ADMIN_PROVIDED/PASSWORD_PROVIDED handling")
	}
}

func TestBinaryInstallerRollbackDisablesUnitBeforeDeletingFileAndSkipsUpgradeSecondRestart(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is required to execute install.sh")
	}
	rawScript, err := os.ReadFile(filepath.Join("..", "..", "..", "install.sh"))
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	scriptText := string(rawScript)

	// 1. Execute restore_previous_install with had_unit=0, enabled_by_install=1 and
	// verify systemctl disable sees the unit file STILL PRESENT on disk before deletion.
	root := t.TempDir()
	installDir := filepath.Join(root, "panel")
	dataDir := filepath.Join(installDir, "data")
	rollbackDir := filepath.Join(installDir, ".rollback.test")
	panelBin := filepath.Join(root, "singbox-panel")
	serviceFile := filepath.Join(root, "singbox-panel.service")
	logFile := filepath.Join(root, "systemctl.log")
	for _, dir := range []string{dataDir, filepath.Join(rollbackDir, "data")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(panelBin, []byte("new-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(serviceFile, []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	restoreFn := installerFunction(t, scriptText, "restore_previous_install")
	snippet := fmt.Sprintf(`set -eu
SERVICE_NAME=singbox-panel
SERVICE_FILE=%s
PANEL_BIN=%s
INSTALL_REAL=%s
PANEL_CONFIG=%s
CONFIG_WRITTEN=0
PRESERVED_ROLLBACK_DIR=""
prepare_binary_permissions() { :; }
systemctl() {
  if [ "$1" = "disable" ]; then
    if [ ! -f "$SERVICE_FILE" ]; then
      echo "MISSING_SERVICE_FILE_ON_DISABLE" >> %s
      return 1
    fi
    echo "DISABLE_OK" >> %s
  elif [ "$1" = "daemon-reload" ]; then
    if [ -f "$SERVICE_FILE" ]; then
      echo "SERVICE_FILE_STILL_EXISTS_ON_RELOAD" >> %s
      return 1
    fi
    echo "RELOAD_OK" >> %s
  fi
  return 0
}
%s
restore_previous_install %s 0 0 0 0 0 1 1
`, shellQuote(serviceFile), shellQuote(panelBin), shellQuote(installDir), shellQuote(filepath.Join(installDir, "panel.yaml")),
		shellQuote(logFile), shellQuote(logFile), shellQuote(logFile), shellQuote(logFile), restoreFn, shellQuote(rollbackDir))
	if out, err := exec.Command("bash", "-c", snippet).CombinedOutput(); err != nil {
		t.Fatalf("restore_previous_install failed: %v: %s", err, out)
	}
	logBytes, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logBytes), "DISABLE_OK") || !strings.Contains(string(logBytes), "RELOAD_OK") {
		t.Fatalf("unexpected rollback order log:\n%s", logBytes)
	}
	if _, err := os.Stat(serviceFile); !os.IsNotExist(err) {
		t.Fatalf("service file should be removed after disable: %v", err)
	}

	// 2. Verify agentInstallScript creates /usr/local/bin before mktemp and passes sh -n.
	if !strings.Contains(agentInstallScript, "mkdir -p /usr/local/bin\nTMP=\"$(mktemp /usr/local/bin/.singbox-panel-agent.XXXXXX)\"") {
		t.Fatal("agentInstallScript must ensure /usr/local/bin exists before mktemp")
	}
	shCheck := exec.Command("sh", "-n")
	shCheck.Stdin = strings.NewReader(agentInstallScript)
	if out, err := shCheck.CombinedOutput(); err != nil {
		t.Fatalf("agentInstallScript sh -n failed: %v: %s", err, out)
	}

	// 3. Verify install.sh passes bash -n and guards bootstrap scrub/second restart.
	bashCheck := exec.Command("bash", "-n", filepath.Join("..", "..", "..", "install.sh"))
	if out, err := bashCheck.CombinedOutput(); err != nil {
		t.Fatalf("install.sh bash -n failed: %v: %s", err, out)
	}
	if !strings.Contains(scriptText, `if [[ "$BOOTSTRAP_PASSWORD_WRITTEN" -eq 1 ]]; then`) {
		t.Fatal("install.sh must guard bootstrap password scrub and second restart with BOOTSTRAP_PASSWORD_WRITTEN")
	}
}
