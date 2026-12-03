package panel

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/hann0w0/singbox-panel/internal/config"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func newLoginTestApp(t *testing.T, clock *time.Time) (*App, *model.User) {
	t.Helper()
	db := testDB(t)
	cfg := config.PanelConfig{
		JWTSecret: "a7f3c9d1e4b8205691a2c3d4e5f60718293a4b5c6d7e8f90",
		BaseURL:   "https://panel.example.com",
		Subscription: config.SubConfig{
			PathPrefix: "/api/sub",
		},
	}
	app := NewApp(cfg, db)
	app.login.nowFn = func() time.Time { return *clock }
	pwHashBytes, err := bcrypt.GenerateFromPassword([]byte("CorrectPass!123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	pwHash := string(pwHashBytes)
	norm := "admin"
	u := &model.User{
		Email:           "admin",
		EmailNormalized: &norm,
		Password:        pwHash,
		Role:            model.RoleAdmin,
		Enabled:         true,
		SubToken:        "sub-admin-tok",
		ProxyToken:      "proxy-admin-tok",
	}
	if err := db.Create(u).Error; err != nil {
		t.Fatal(err)
	}
	return app, u
}

func postLogin(app *App, remoteAddr, username, password string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{
		"username": username,
		"password": password,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = remoteAddr
	rec := httptest.NewRecorder()
	app.engine.ServeHTTP(rec, req)
	return rec
}

func TestLoginPairBackoffEnforcedForFailures6To9(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	app, _ := newLoginTestApp(t, &now)
	app.loginSoftSleep = func(context.Context, time.Duration) bool { return true }

	remote := "198.51.100.10:40000"

	// Attempts 1..5 are free typos and return 401.
	for i := 1; i <= freeAttempts; i++ {
		rec := postLogin(app, remote, "admin", "WrongPass!123")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want 401 (body=%s)", i, rec.Code, rec.Body.String())
		}
	}

	// Failures 6..9 must enforce exponential backoff (5s, 10s, 20s, 40s) BEFORE checkPassword.
	expectedBackoffs := []time.Duration{
		5 * time.Second,
		10 * time.Second,
		20 * time.Second,
		40 * time.Second,
	}
	for idx, backoff := range expectedBackoffs {
		failNum := freeAttempts + 1 + idx
		rec := postLogin(app, remote, "admin", "WrongPass!123")
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("failure %d: status = %d, want 429 (body=%s)", failNum, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Retry-After") == "" {
			t.Fatalf("failure %d: missing Retry-After header", failNum)
		}

		// Immediate retry within the backoff window must be rejected with 429
		// before checkPassword, even if the password is correct.
		now = now.Add(backoff / 2)
		blocked := postLogin(app, remote, "admin", "CorrectPass!123")
		if blocked.Code != http.StatusTooManyRequests {
			t.Fatalf("retry during failure %d backoff (%s): status = %d, want 429", failNum, backoff, blocked.Code)
		}

		// Advancing past the backoff window allows the next attempt.
		now = now.Add(backoff/2 + time.Second)
	}

	// Once the 9th failure's backoff elapses, the legitimate password succeeds.
	ok := postLogin(app, remote, "admin", "CorrectPass!123")
	if ok.Code != http.StatusOK {
		t.Fatalf("post-backoff valid login status = %d, want 200 (body=%s)", ok.Code, ok.Body.String())
	}
	if cc := ok.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("login Cache-Control = %q, want %q", cc, "private, no-store")
	}
}

func TestLoginCrossIPSoftThrottleNeverHardBlocksValidAdmin(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	app, _ := newLoginTestApp(t, &now)

	var observedDelays []time.Duration
	app.loginSoftSleep = func(_ context.Context, d time.Duration) bool {
		observedDelays = append(observedDelays, d)
		return true
	}

	// Simulate distributed cross-IP failures targeting admin (12 distinct IPs).
	for i := 1; i <= 12; i++ {
		remote := "198.51.100." + string(rune('0'+(i/10))) + string(rune('0'+(i%10))) + ":50000"
		if i < 10 {
			remote = "198.51.100." + string(rune('0'+i)) + ":50000"
		}
		rec := postLogin(app, remote, "admin", "WrongPass!123")
		if i <= freeAttempts && rec.Code != http.StatusUnauthorized {
			t.Fatalf("distributed fail %d: status = %d, want 401", i, rec.Code)
		}
		if i > freeAttempts && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("distributed fail %d: status = %d, want 429", i, rec.Code)
		}
	}

	if len(observedDelays) == 0 {
		t.Fatal("expected cross-IP soft throttle delays after freeAttempts")
	}
	for _, d := range observedDelays {
		if d <= 0 || d > acctSoftMaxDelay {
			t.Fatalf("soft delay %v out of bounds (0, %v]", d, acctSoftMaxDelay)
		}
	}
	if last := observedDelays[len(observedDelays)-1]; last != acctSoftMaxDelay {
		t.Fatalf("expected soft delay to cap at %v after 12 distributed failures, got %v", acctSoftMaxDelay, last)
	}

	// Legitimate admin from a clean IP MUST still be able to log in (never hard-blocked on acctKey).
	beforeCount := len(observedDelays)
	rec := postLogin(app, "203.0.113.50:55555", "admin", "CorrectPass!123")
	if rec.Code != http.StatusOK {
		t.Fatalf("valid admin login from clean IP under cross-IP attack: status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if len(observedDelays) != beforeCount+1 {
		t.Fatalf("expected bounded soft delay before valid login, got %d delays", len(observedDelays)-beforeCount)
	}
	if d := observedDelays[len(observedDelays)-1]; d <= 0 || d > acctSoftMaxDelay {
		t.Fatalf("valid admin soft delay = %v, want in (0, %v]", d, acctSoftMaxDelay)
	}
}

func TestAuthenticatedAPICacheControlPrivateNoStoreAndExclusions(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	app, admin := newLoginTestApp(t, &now)

	// Prepare a fake disk webDir with /assets/app.js and a fake agent binary for /api/agent/download.
	webDir := t.TempDir()
	assetsDir := filepath.Join(webDir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "app.js"), []byte("console.log('ok');"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	agentDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentDir, "singbox-panel-agent-linux-amd64"), []byte("fake-agent-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	app.cfg.WebDir = webDir
	app.cfg.AgentsDir = agentDir
	app.engine = app.routes()

	tok, err := app.auth.Issue(admin, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	// Authenticated dynamic API GET endpoints must carry Cache-Control: private, no-store.
	for _, path := range []string{
		"/api/user/me",
		"/api/user/nodes",
		"/api/admin/overview",
		"/api/admin/rulesets",
		"/api/admin/users",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		app.engine.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 (body=%s)", path, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
			t.Fatalf("GET %s Cache-Control = %q, want %q", path, got, "private, no-store")
		}
	}

	// Unauthenticated rejection on /api/* must also include private, no-store.
	unauthRec := httptest.NewRecorder()
	app.engine.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/api/user/me", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/user/me status = %d, want 401", unauthRec.Code)
	}
	if got := unauthRec.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("unauth GET /api/user/me Cache-Control = %q, want %q", got, "private, no-store")
	}

	// /api/agent/download must NOT be forced to private, no-store.
	srv := model.Server{Name: "dl-node", AgentToken: "agent-dl-token-123"}
	if err := app.db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	dlReq := httptest.NewRequest(http.MethodGet, "/api/agent/download?os=linux&arch=amd64", nil)
	dlReq.Header.Set("Authorization", "Bearer "+srv.AgentToken)
	dlRec := httptest.NewRecorder()
	app.engine.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != http.StatusOK {
		t.Fatalf("GET /api/agent/download status = %d, want 200 (body=%s)", dlRec.Code, dlRec.Body.String())
	}
	if got := dlRec.Header().Get("Cache-Control"); got != "private, max-age=300, must-revalidate" {
		t.Fatalf("GET /api/agent/download Cache-Control = %q, want %q", got, "private, max-age=300, must-revalidate")
	}

	// Frontend /assets/* static assets must NOT be forced to private, no-store.
	assetRec := httptest.NewRecorder()
	app.engine.ServeHTTP(assetRec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if assetRec.Code != http.StatusOK {
		t.Fatalf("GET /assets/app.js status = %d, want 200", assetRec.Code)
	}
	if got := assetRec.Header().Get("Cache-Control"); strings.Contains(got, "no-store") {
		t.Fatalf("GET /assets/app.js Cache-Control = %q, must not be no-store", got)
	}
}
