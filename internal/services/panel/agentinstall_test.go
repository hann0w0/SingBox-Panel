package panel

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hann0w0/singbox-panel/internal/config"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func TestAgentInstallScriptSyntaxAndTransactionalRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "install-agent.sh")
	if err := os.WriteFile(path, []byte(agentInstallScript), 0o700); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("sh", "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("install script syntax: %v\n%s", err, output)
	}
	for _, required := range []string{
		"restore_target \"$BIN\"",
		"restore_target \"$CONFIG\"",
		"restore_target \"$SERVICE_FILE\"",
		"TRANSACTION_STARTED=1",
		"COMMITTED=1",
		"READY_SHA=",
		"/etc/init.d/singbox-panel-agent",
		"rc-update add singbox-panel-agent default",
		"supervisor=\"supervise-daemon\"",
		"NoNewPrivileges=true",
		"ProtectHome=true",
		"PrivateTmp=true",
		"UMask=0077",
		"--connect-timeout 10",
		"--proto '=https' --proto-redir '=https' --tlsv1.2",
		"--retry 3",
		`for elevate in sudo doas; do`,
		`exec "$elevate" sh -c`,
		`wget -qO- "$0/api/agent/install.sh"`,
		`DEFAULT_URL=""`,
		`sync_time_utc`,
		`apk add --no-cache chrony tzdata`,
		`apt-get install -y -qq chrony tzdata`,
		`timedatectl set-timezone UTC`,
		`systemctl is-active --quiet "$chrony_unit"`,
		`chronyc -a burst 4/4`,
		`chronyc -a makestep`,
		`chronyc tracking`,
		`http_date_to_iso`,
		`verify_time_via_https`,
		`$URL/api/health`,
		`ui_bar`,
		`wait_any_key`,
		`按任意键退出...`,
	} {
		if !strings.Contains(agentInstallScript, required) {
			t.Fatalf("install script is missing transactional step %q", required)
		}
	}
}

func TestHandleAgentInstallScriptEmbedsDefaultURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := &App{cfg: config.PanelConfig{BaseURL: "https://panel.example.com/"}}
	router := gin.New()
	router.GET("/api/agent/install.sh", a.handleAgentInstallScript)

	req := httptest.NewRequest(http.MethodGet, "/api/agent/install.sh", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	script := w.Body.String()
	if !strings.Contains(script, "DEFAULT_URL='https://panel.example.com'") {
		t.Fatalf("rendered script did not embed DEFAULT_URL")
	}
	path := filepath.Join(t.TempDir(), "rendered-install.sh")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("sh", "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("rendered install script syntax: %v\n%s", err, output)
	}
}

func postAgentRegistrationCode(router http.Handler, code string) *httptest.ResponseRecorder {
	form := url.Values{"code": {code}}
	req := httptest.NewRequest(http.MethodPost, "/api/agent/register", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestAgentInstallCodeIsOneTimeAndExpires(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	server := model.Server{Name: "node", AgentToken: "0123456789abcdef0123456789abcdef"}
	if err := db.Create(&server).Error; err != nil {
		t.Fatal(err)
	}
	a := &App{db: db, agentInstallCodes: make(map[string]agentInstallCode)}
	router := gin.New()
	router.POST("/api/agent/register", a.exchangeAgentInstallCode)

	const validCode = "abcdef0123456789abcdef0123456789abcdef0123456789"
	a.agentInstallCodes[validCode] = agentInstallCode{ServerID: server.ID, TokenHash: hashAgentToken(server.AgentToken), Expires: time.Now().Add(time.Minute)}
	first := postAgentRegistrationCode(router, validCode)
	if first.Code != http.StatusOK || first.Body.String() != server.AgentToken {
		t.Fatalf("first exchange = %d %q", first.Code, first.Body.String())
	}
	second := postAgentRegistrationCode(router, validCode)
	if second.Code != http.StatusUnauthorized {
		t.Fatalf("reused code status = %d", second.Code)
	}

	const expiredCode = "111111111111111111111111111111111111111111111111"
	a.agentInstallCodes[expiredCode] = agentInstallCode{ServerID: server.ID, TokenHash: hashAgentToken(server.AgentToken), Expires: time.Now().Add(-time.Second)}
	expired := postAgentRegistrationCode(router, expiredCode)
	if expired.Code != http.StatusUnauthorized {
		t.Fatalf("expired code status = %d", expired.Code)
	}
	if _, exists := a.agentInstallCodes[expiredCode]; exists {
		t.Fatal("expired code was not consumed")
	}
}

func TestAgentInstallCommandNeverContainsLongLivedToken(t *testing.T) {
	db := testDB(t)
	server := model.Server{Name: "node", AgentToken: "0123456789abcdef0123456789abcdef"}
	if err := db.Create(&server).Error; err != nil {
		t.Fatal(err)
	}
	a := &App{db: db, cfg: config.PanelConfig{BaseURL: "https://panel.example.com"}, agentInstallCodes: make(map[string]agentInstallCode)}
	command := a.newAgentInstallCommand(server.ID)
	if strings.Contains(command, server.AgentToken) {
		t.Fatal("install command exposed the long-lived Agent token")
	}
	if !strings.Contains(command, "--code") || len(a.agentInstallCodes) != 1 {
		t.Fatalf("install command did not mint a one-time code: %s", command)
	}
}

func TestDeleteServerRevokesInstallCodesAndTokenHashBlocksIDReuse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	server := model.Server{Name: "old-node", AgentToken: "old-secret-token-1234567890abcdef"}
	if err := db.Create(&server).Error; err != nil {
		t.Fatal(err)
	}
	hub := NewHub(db)
	a := &App{
		db:                db,
		hub:               hub,
		orch:              NewOrchestrator(db, hub),
		cfg:               config.PanelConfig{BaseURL: "https://panel.example.com"},
		agentInstallCodes: make(map[string]agentInstallCode),
		serverOperations:  newKeyedMutex[uint](),
		agentAuthLocks:    newKeyedMutex[uint](),
		logSessions:       make(map[uint]map[string]logSessionLease),
		logStreamActive:   make(map[uint]bool),
	}
	if cmd := a.newAgentInstallCommand(server.ID); cmd == "" || len(a.agentInstallCodes) != 1 {
		t.Fatalf("expected one install code minted, cmd=%q count=%d", cmd, len(a.agentInstallCodes))
	}
	var mintedCode string
	var mintedEntry agentInstallCode
	for code, entry := range a.agentInstallCodes {
		mintedCode = code
		mintedEntry = entry
	}

	router := gin.New()
	router.DELETE("/api/admin/servers/:id", a.deleteServer)
	router.POST("/api/agent/register", a.exchangeAgentInstallCode)

	delResp := serveJSONRequest(t, router, http.MethodDelete, fmt.Sprintf("/api/admin/servers/%d", server.ID), "")
	if delResp.Code != http.StatusOK {
		t.Fatalf("deleteServer status=%d body=%s", delResp.Code, delResp.Body.String())
	}
	if len(a.agentInstallCodes) != 0 {
		t.Fatalf("deleteServer did not revoke install codes: %+v", a.agentInstallCodes)
	}

	// Simulate SQLite primary-key reuse with a brand-new server token and a
	// stale code carrying the old token hash: exchange must still reject it.
	reused := model.Server{ID: server.ID, Name: "new-node", AgentToken: "new-secret-token-fedcba0987654321"}
	if err := db.Create(&reused).Error; err != nil {
		t.Fatal(err)
	}
	a.agentInstallCodes[mintedCode] = mintedEntry
	exResp := postAgentRegistrationCode(router, mintedCode)
	if exResp.Code != http.StatusUnauthorized || strings.Contains(exResp.Body.String(), reused.AgentToken) {
		t.Fatalf("stale install code accepted after ID reuse: status=%d body=%q", exResp.Code, exResp.Body.String())
	}
}

func agentArtifactAuthStatus(a *App, remoteIP, token string) int {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/agent/download?arch=amd64", nil)
	req.RemoteAddr = net.JoinHostPort(remoteIP, "12345")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	ctx.Request = req
	if a.authenticateAgentArtifact(ctx) {
		return http.StatusNoContent
	}
	return recorder.Code
}

func TestAgentArtifactAuthenticationRequiresFixedToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	const (
		activeToken = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		agentIP     = "198.51.100.10"
	)
	otherToken := strings.Repeat("b", 64)
	server := model.Server{Name: "node", AgentToken: activeToken, PublicIP: agentIP}
	if err := db.Create(&server).Error; err != nil {
		t.Fatal(err)
	}
	a := &App{db: db}

	if status := agentArtifactAuthStatus(a, agentIP, activeToken); status != http.StatusNoContent {
		t.Fatalf("active token status = %d", status)
	}
	for name, token := range map[string]string{
		"different token": otherToken,
		"missing token":   "",
		"unknown token":   "not-a-real-agent-token",
	} {
		t.Run(name, func(t *testing.T) {
			if status := agentArtifactAuthStatus(a, agentIP, token); status != http.StatusUnauthorized {
				t.Fatalf("status = %d", status)
			}
		})
	}
}

func TestAgentInstallScriptHTTPDateParser(t *testing.T) {
	start := strings.Index(agentInstallScript, "http_date_to_iso() {")
	end := strings.Index(agentInstallScript, "\nverify_time_via_https() {")
	if start < 0 || end <= start {
		t.Fatal("could not locate http_date_to_iso helper in agentInstallScript")
	}
	helper := agentInstallScript[start:end]

	cases := []struct {
		input   string
		want    string
		wantErr bool
	}{
		{input: "Fri, 11 Dec 2026 00:42:53 GMT", want: "2026-12-11 00:42:53"},
		{input: "Sun, 5 Jan 2025 09:05:01 GMT\r", want: "2025-01-05 09:05:01"},
		{input: "not-a-date", wantErr: true},
	}
	for _, tc := range cases {
		script := helper + "\nhttp_date_to_iso \"$1\"\n"
		out, err := exec.Command("sh", "-c", script, "_", tc.input).CombinedOutput()
		if tc.wantErr {
			if err == nil {
				t.Fatalf("input %q succeeded with %q, want error", tc.input, strings.TrimSpace(string(out)))
			}
			continue
		}
		if err != nil {
			t.Fatalf("input %q failed: %v (%s)", tc.input, err, out)
		}
		if got := strings.TrimSpace(string(out)); got != tc.want {
			t.Fatalf("input %q = %q, want %q", tc.input, got, tc.want)
		}
	}
}
