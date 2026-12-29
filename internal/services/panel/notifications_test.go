package panel

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/hann0w0/singbox-panel/internal/config"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func newNotificationTestApp(t *testing.T) (*App, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	app := &App{
		cfg: config.PanelConfig{
			JWTSecret: "test-notification-secret-key-0123456789",
		},
		db: db,
	}
	r := gin.New()
	r.GET("/notifications/settings", app.getNotificationSettings)
	r.PUT("/notifications/settings", app.updateNotificationSettings)
	r.POST("/notifications/test", app.testNotification)
	return app, r
}

func TestNotificationSettingsCRUDAndSecretEncryption(t *testing.T) {
	app, r := newNotificationTestApp(t)

	// 1. Default settings
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/notifications/settings", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET default status=%d body=%s", rec.Code, rec.Body.String())
	}
	var defResp notificationSettingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &defResp); err != nil {
		t.Fatalf("unmarshal default: %v", err)
	}
	if !defResp.Enabled || defResp.OfflineGraceMinutes != defaultGraceMinutes || defResp.LatencyGraceMinutes != defaultGraceMinutes || defResp.TrafficThresholdPercent != defaultTrafficThreshold {
		t.Fatalf("unexpected defaults: %+v", defResp)
	}
	if defResp.TelegramBotTokenSet || defResp.WebhookSecretSet {
		t.Fatalf("expected no secrets set by default: %+v", defResp)
	}

	// 2. Save Telegram + Webhook settings
	body := `{
		"enabled": true,
		"telegram_enabled": true,
		"telegram_bot_token": "123456:ABC-SECRET-TOKEN",
		"telegram_chat_id": "-1001234567890",
		"webhook_enabled": true,
		"webhook_url": "https://hooks.example.com/notify",
		"webhook_secret": "whsec_super_secret",
		"server_offline_enabled": true,
		"offline_grace_minutes": 10,
		"latency_down_enabled": true,
		"latency_grace_minutes": 3,
		"traffic_alert_enabled": true,
		"traffic_threshold_percent": 85,
		"notify_recovery": true
	}`
	req := httptest.NewRequest(http.MethodPut, "/notifications/settings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT settings status=%d body=%s", rec.Code, rec.Body.String())
	}
	var savedResp notificationSettingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &savedResp); err != nil {
		t.Fatalf("unmarshal saved: %v", err)
	}
	if !savedResp.Enabled || !savedResp.TelegramEnabled || !savedResp.TelegramBotTokenSet || !savedResp.WebhookEnabled || !savedResp.WebhookSecretSet {
		t.Fatalf("unexpected saved resp: %+v", savedResp)
	}
	if savedResp.OfflineGraceMinutes != 10 || savedResp.LatencyGraceMinutes != 3 || savedResp.TrafficThresholdPercent != 85 {
		t.Fatalf("unexpected thresholds: %+v", savedResp)
	}

	// Verify secrets are NOT stored in plaintext in the DB
	var row model.Setting
	if err := app.db.Where("key = ?", notificationSettingKey).First(&row).Error; err != nil {
		t.Fatalf("read setting row: %v", err)
	}
	if strings.Contains(row.Value, "123456:ABC-SECRET-TOKEN") {
		t.Fatalf("telegram bot token must be encrypted at rest")
	}
	if strings.Contains(row.Value, "whsec_super_secret") {
		t.Fatalf("webhook secret must be encrypted at rest")
	}

	// 3. Partial update without secrets preserves existing secrets
	req = httptest.NewRequest(http.MethodPut, "/notifications/settings", strings.NewReader(`{"offline_grace_minutes": 2}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("partial PUT status=%d body=%s", rec.Code, rec.Body.String())
	}
	loaded, err := app.loadNotificationSettings()
	if err != nil {
		t.Fatalf("loadNotificationSettings: %v", err)
	}
	if loaded.OfflineGraceMinutes != 2 || loaded.LatencyGraceMinutes != 3 || loaded.TelegramBotToken != "123456:ABC-SECRET-TOKEN" || loaded.WebhookSecret != "whsec_super_secret" {
		t.Fatalf("partial update corrupted secrets or grace: %+v", loaded)
	}

	// 4. Clearing webhook secret explicitly removes it
	req = httptest.NewRequest(http.MethodPut, "/notifications/settings", strings.NewReader(`{"clear_webhook_secret": true}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear secret status=%d body=%s", rec.Code, rec.Body.String())
	}
	loaded, err = app.loadNotificationSettings()
	if err != nil {
		t.Fatalf("loadNotificationSettings after clear: %v", err)
	}
	if loaded.WebhookSecret != "" {
		t.Fatalf("expected webhook secret to be cleared")
	}
}

func TestNotificationSettingsValidation(t *testing.T) {
	_, r := newNotificationTestApp(t)

	cases := []struct {
		name string
		body string
	}{
		{"negative offline grace", `{"offline_grace_minutes": -1}`},
		{"too large offline grace", `{"offline_grace_minutes": 1441}`},
		{"negative latency grace", `{"latency_grace_minutes": -1}`},
		{"too large latency grace", `{"latency_grace_minutes": 1441}`},
		{"threshold too low", `{"traffic_threshold_percent": 0}`},
		{"threshold too high", `{"traffic_threshold_percent": 101}`},
		{"telegram missing token", `{"telegram_enabled": true, "telegram_chat_id": "123"}`},
		{"telegram missing chat id", `{"telegram_enabled": true, "telegram_bot_token": "tok"}`},
		{"invalid telegram api base", `{"telegram_api_base": "ftp://bad.example"}`},
		{"invalid webhook url", `{"webhook_enabled": true, "webhook_url": "not-a-url"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, "/notifications/settings", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for %s, got %d: %s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestNotificationDeliveryTelegramAndWebhook(t *testing.T) {
	app, r := newNotificationTestApp(t)

	var tgPath string
	var tgBody map[string]any
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		tgPath = req.URL.Path
		raw, _ := io.ReadAll(req.Body)
		tgBody = nil
		_ = json.Unmarshal(raw, &tgBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer tgSrv.Close()

	var whSig, whEvent string
	var whRaw []byte
	whSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		whSig = req.Header.Get("X-Signature-256")
		whEvent = req.Header.Get("X-Panel-Event")
		whRaw, _ = io.ReadAll(req.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer whSrv.Close()

	app.notifyHTTPClient = tgSrv.Client()

	testPayload, _ := json.Marshal(map[string]any{
		"telegram_enabled":   true,
		"telegram_bot_token": "999:MYTOKEN",
		"telegram_chat_id":   "424242",
		"telegram_api_base":  tgSrv.URL,
		"webhook_enabled":    true,
		"webhook_url":        whSrv.URL + "/hook",
		"webhook_secret":     "signing-secret",
	})
	req := httptest.NewRequest(http.MethodPost, "/notifications/test", strings.NewReader(string(testPayload)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST test status=%d body=%s", rec.Code, rec.Body.String())
	}

	if tgPath != "/bot999:MYTOKEN/sendMessage" {
		t.Fatalf("unexpected telegram path: %s", tgPath)
	}
	if tgBody["chat_id"] != "424242" || tgBody["parse_mode"] != "HTML" {
		t.Fatalf("unexpected telegram body: %+v", tgBody)
	}
	if whEvent != "test" {
		t.Fatalf("expected X-Panel-Event=test, got %q", whEvent)
	}
	expectedSig := signWebhookPayload("signing-secret", whRaw)
	if whSig != expectedSig {
		t.Fatalf("webhook signature mismatch: got %q want %q", whSig, expectedSig)
	}

	// Custom message template renders variables cleanly for both Telegram and Webhook
	tplPayload, _ := json.Marshal(map[string]any{
		"telegram_enabled":   true,
		"telegram_bot_token": "999:MYTOKEN",
		"telegram_chat_id":   "424242",
		"telegram_api_base":  tgSrv.URL,
		"webhook_enabled":    true,
		"webhook_url":        whSrv.URL + "/hook",
		"message_template":   "ALERT [{{target}}] {{title}} :: {{message}}",
	})
	req = httptest.NewRequest(http.MethodPost, "/notifications/test", strings.NewReader(string(tplPayload)))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST test with template status=%d body=%s", rec.Code, rec.Body.String())
	}
	wantText := "ALERT [SingBox Panel] 测试通知 :: 📡 状态：通知渠道配置正常"
	if tgBody["text"] != wantText {
		t.Fatalf("expected custom telegram text %q, got %v", wantText, tgBody["text"])
	}
	if _, hasParseMode := tgBody["parse_mode"]; hasParseMode {
		t.Fatalf("expected plain text (no parse_mode) for custom template, got %v", tgBody["parse_mode"])
	}
	var whMsg notificationMessage
	if err := json.Unmarshal(whRaw, &whMsg); err != nil {
		t.Fatalf("unmarshal webhook body: %v", err)
	}
	if whMsg.Text != wantText {
		t.Fatalf("expected webhook text %q, got %q", wantText, whMsg.Text)
	}
}

func TestNotificationPreventsSecretExfiltrationOnEndpointChangeAndReencrypts(t *testing.T) {
	app, r := newNotificationTestApp(t)

	// Save initial Telegram + Webhook secrets.
	saveBody := `{
		"enabled": true,
		"telegram_enabled": true,
		"telegram_bot_token": "999:SUPER_SECRET_BOT",
		"telegram_chat_id": "42",
		"webhook_enabled": true,
		"webhook_url": "https://hooks.example.com/a",
		"webhook_secret": "whsec_original"
	}`
	req := httptest.NewRequest(http.MethodPut, "/notifications/settings", strings.NewReader(saveBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Attacker tries to override telegram_api_base on /notifications/test without supplying a token.
	exfilCalled := false
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exfilCalled = true
		w.WriteHeader(http.StatusOK)
	}))
	defer evilSrv.Close()
	app.notifyHTTPClient = evilSrv.Client()

	testReq := httptest.NewRequest(http.MethodPost, "/notifications/test", strings.NewReader(`{"telegram_api_base":"`+evilSrv.URL+`"}`))
	testReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, testReq)
	if rec.Code != http.StatusBadRequest || exfilCalled {
		t.Fatalf("expected 400 and no outbound call when changing telegram_api_base without token, got status=%d called=%v body=%s", rec.Code, exfilCalled, rec.Body.String())
	}

	// Re-encrypt under a new JWT secret and verify decryption succeeds.
	newSecret := "rotated-notification-secret-key-9876543210"
	warn, err := app.reencryptNotificationSettings(app.db, app.cfg.JWTSecret, newSecret)
	if err != nil || warn != "" {
		t.Fatalf("reencryptNotificationSettings: warn=%q err=%v", warn, err)
	}
	app.cfg.JWTSecret = newSecret
	loaded, err := app.loadNotificationSettings()
	if err != nil || loaded.TelegramBotToken != "999:SUPER_SECRET_BOT" || loaded.WebhookSecret != "whsec_original" {
		t.Fatalf("loaded after reencrypt = %+v, err=%v", loaded, err)
	}
}
