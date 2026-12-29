package panel

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

var errNotificationSettingsCorrupt = errors.New("通知设置数据损坏或无法解密")

const (
	notificationSettingKey    = "notification_settings"
	notificationStateKey      = "notification_state"
	notificationSecretSaltLen = 16
	defaultTelegramAPIBase    = "https://api.telegram.org"
	defaultGraceMinutes       = 5
	maxGraceMinutes           = 1440
	defaultTrafficThreshold   = 80
	notificationHTTPTimeout   = 10 * time.Second
)

type notificationSettings struct {
	Enabled                 bool   `json:"enabled"`
	TelegramEnabled         bool   `json:"telegram_enabled"`
	TelegramBotToken        string `json:"-"`
	TelegramChatID          string `json:"telegram_chat_id"`
	TelegramAPIBase         string `json:"telegram_api_base"`
	WebhookEnabled          bool   `json:"webhook_enabled"`
	WebhookURL              string `json:"webhook_url"`
	WebhookSecret           string `json:"-"`
	ServerOfflineEnabled    bool   `json:"server_offline_enabled"`
	OfflineGraceMinutes     int    `json:"offline_grace_minutes"`
	LatencyDownEnabled      bool   `json:"latency_down_enabled"`
	LatencyGraceMinutes     int    `json:"latency_grace_minutes"`
	TrafficAlertEnabled     bool   `json:"traffic_alert_enabled"`
	TrafficThresholdPercent int    `json:"traffic_threshold_percent"`
	NotifyRecovery          bool   `json:"notify_recovery"`
	MessageTemplate         string `json:"message_template"`
}

type notificationStoredSettings struct {
	Enabled                   bool   `json:"enabled"`
	TelegramEnabled           bool   `json:"telegram_enabled"`
	EncryptedTelegramBotToken string `json:"encrypted_telegram_bot_token,omitempty"`
	TelegramChatID            string `json:"telegram_chat_id,omitempty"`
	TelegramAPIBase           string `json:"telegram_api_base,omitempty"`
	WebhookEnabled            bool   `json:"webhook_enabled"`
	WebhookURL                string `json:"webhook_url,omitempty"`
	EncryptedWebhookSecret    string `json:"encrypted_webhook_secret,omitempty"`
	ServerOfflineEnabled      bool   `json:"server_offline_enabled"`
	OfflineGraceMinutes       *int   `json:"offline_grace_minutes,omitempty"`
	LatencyDownEnabled        bool   `json:"latency_down_enabled"`
	LatencyGraceMinutes       *int   `json:"latency_grace_minutes,omitempty"`
	TrafficAlertEnabled       bool   `json:"traffic_alert_enabled"`
	TrafficThresholdPercent   int    `json:"traffic_threshold_percent"`
	GraceMinutes              *int   `json:"grace_minutes,omitempty"` // legacy fallback
	NotifyRecovery            bool   `json:"notify_recovery"`
	MessageTemplate           string `json:"message_template,omitempty"`
}

type notificationSettingsResponse struct {
	Enabled                 bool   `json:"enabled"`
	TelegramEnabled         bool   `json:"telegram_enabled"`
	TelegramBotTokenSet     bool   `json:"telegram_bot_token_set"`
	TelegramChatID          string `json:"telegram_chat_id"`
	TelegramAPIBase         string `json:"telegram_api_base"`
	WebhookEnabled          bool   `json:"webhook_enabled"`
	WebhookURL              string `json:"webhook_url"`
	WebhookSecretSet        bool   `json:"webhook_secret_set"`
	ServerOfflineEnabled    bool   `json:"server_offline_enabled"`
	OfflineGraceMinutes     int    `json:"offline_grace_minutes"`
	LatencyDownEnabled      bool   `json:"latency_down_enabled"`
	LatencyGraceMinutes     int    `json:"latency_grace_minutes"`
	TrafficAlertEnabled     bool   `json:"traffic_alert_enabled"`
	TrafficThresholdPercent int    `json:"traffic_threshold_percent"`
	NotifyRecovery          bool   `json:"notify_recovery"`
	MessageTemplate         string `json:"message_template"`
}

type updateNotificationSettingsReq struct {
	Enabled                 *bool   `json:"enabled"`
	TelegramEnabled         *bool   `json:"telegram_enabled"`
	TelegramBotToken        *string `json:"telegram_bot_token"`
	ClearTelegramBotToken   bool    `json:"clear_telegram_bot_token"`
	TelegramChatID          *string `json:"telegram_chat_id"`
	TelegramAPIBase         *string `json:"telegram_api_base"`
	WebhookEnabled          *bool   `json:"webhook_enabled"`
	WebhookURL              *string `json:"webhook_url"`
	WebhookSecret           *string `json:"webhook_secret"`
	ClearWebhookSecret      bool    `json:"clear_webhook_secret"`
	ServerOfflineEnabled    *bool   `json:"server_offline_enabled"`
	OfflineGraceMinutes     *int    `json:"offline_grace_minutes"`
	LatencyDownEnabled      *bool   `json:"latency_down_enabled"`
	LatencyGraceMinutes     *int    `json:"latency_grace_minutes"`
	TrafficAlertEnabled     *bool   `json:"traffic_alert_enabled"`
	TrafficThresholdPercent *int    `json:"traffic_threshold_percent"`
	NotifyRecovery          *bool   `json:"notify_recovery"`
	MessageTemplate         *string `json:"message_template"`
}

type notificationMessage struct {
	Event     string         `json:"event"`
	Severity  string         `json:"severity"`
	Title     string         `json:"title"`
	Message   string         `json:"message"`
	Target    string         `json:"target,omitempty"`
	Text      string         `json:"text,omitempty"`
	Timestamp time.Time      `json:"timestamp"`
	Details   map[string]any `json:"details,omitempty"`
}

func defaultNotificationSettings() notificationSettings {
	return notificationSettings{
		Enabled:                 true,
		ServerOfflineEnabled:    true,
		OfflineGraceMinutes:     defaultGraceMinutes,
		LatencyDownEnabled:      true,
		LatencyGraceMinutes:     defaultGraceMinutes,
		TrafficAlertEnabled:     true,
		TrafficThresholdPercent: defaultTrafficThreshold,
		NotifyRecovery:          true,
	}
}

func (s notificationSettings) toResponse() notificationSettingsResponse {
	return notificationSettingsResponse{
		Enabled:                 s.Enabled,
		TelegramEnabled:         s.TelegramEnabled,
		TelegramBotTokenSet:     strings.TrimSpace(s.TelegramBotToken) != "",
		TelegramChatID:          s.TelegramChatID,
		TelegramAPIBase:         s.TelegramAPIBase,
		WebhookEnabled:          s.WebhookEnabled,
		WebhookURL:              s.WebhookURL,
		WebhookSecretSet:        strings.TrimSpace(s.WebhookSecret) != "",
		ServerOfflineEnabled:    s.ServerOfflineEnabled,
		OfflineGraceMinutes:     s.OfflineGraceMinutes,
		LatencyDownEnabled:      s.LatencyDownEnabled,
		LatencyGraceMinutes:     s.LatencyGraceMinutes,
		TrafficAlertEnabled:     s.TrafficAlertEnabled,
		TrafficThresholdPercent: s.TrafficThresholdPercent,
		NotifyRecovery:          s.NotifyRecovery,
		MessageTemplate:         s.MessageTemplate,
	}
}

func (s notificationSettings) hasAnyChannel() bool {
	return s.TelegramEnabled || s.WebhookEnabled
}

func (a *App) notificationSecretKey(salt []byte) ([]byte, error) {
	if strings.TrimSpace(a.cfg.JWTSecret) == "" {
		return nil, errors.New("通知密钥加密需要已持久化的 jwt_secret")
	}
	extract := hmac.New(sha256.New, salt)
	extract.Write([]byte(a.cfg.JWTSecret))
	prk := extract.Sum(nil)
	expand := hmac.New(sha256.New, prk)
	expand.Write([]byte("singbox-panel/notifications/v1"))
	expand.Write([]byte{1})
	return expand.Sum(nil), nil
}

func (a *App) encryptNotificationSecret(value string) (string, error) {
	salt := make([]byte, notificationSecretSaltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return "", fmt.Errorf("生成通知密钥加密盐失败：%w", err)
	}
	key, err := a.notificationSecretKey(salt)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("创建通知加密器失败：%w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("创建通知加密器失败：%w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("生成通知加密随机数失败：%w", err)
	}
	sealed := gcm.Seal(append(salt, nonce...), nonce, []byte(value), nil)
	return "v1:" + base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (a *App) decryptNotificationSecret(value string) (string, error) {
	if !strings.HasPrefix(value, "v1:") {
		return "", errors.New("通知密钥数据格式无效")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(value, "v1:"))
	if err != nil || len(raw) < notificationSecretSaltLen {
		return "", errors.New("通知密钥数据损坏")
	}
	salt, sealed := raw[:notificationSecretSaltLen], raw[notificationSecretSaltLen:]
	key, err := a.notificationSecretKey(salt)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("创建通知解密器失败：%w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(sealed) < gcm.NonceSize() {
		return "", errors.New("通知密钥数据损坏")
	}
	nonce, ciphertext := sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", errors.New("无法解密通知密钥，请重新填写")
	}
	return string(plain), nil
}

func (a *App) loadNotificationSettings() (notificationSettings, error) {
	settings := defaultNotificationSettings()
	if a == nil || a.db == nil {
		return settings, nil
	}
	var row model.Setting
	res := a.db.Where("key = ?", notificationSettingKey).Limit(1).Find(&row)
	if res.Error != nil {
		return settings, res.Error
	}
	if res.RowsAffected == 0 || strings.TrimSpace(row.Value) == "" {
		return settings, nil
	}
	var stored notificationStoredSettings
	if err := json.Unmarshal([]byte(row.Value), &stored); err != nil {
		return settings, fmt.Errorf("%w：解析通知设置失败：%v", errNotificationSettingsCorrupt, err)
	}
	settings.Enabled = stored.Enabled
	settings.TelegramEnabled = stored.TelegramEnabled
	settings.TelegramChatID = stored.TelegramChatID
	settings.TelegramAPIBase = stored.TelegramAPIBase
	settings.WebhookEnabled = stored.WebhookEnabled
	settings.WebhookURL = stored.WebhookURL
	settings.ServerOfflineEnabled = stored.ServerOfflineEnabled
	settings.LatencyDownEnabled = stored.LatencyDownEnabled
	settings.TrafficAlertEnabled = stored.TrafficAlertEnabled
	if stored.TrafficThresholdPercent >= 1 && stored.TrafficThresholdPercent <= 100 {
		settings.TrafficThresholdPercent = stored.TrafficThresholdPercent
	}
	if stored.GraceMinutes != nil && *stored.GraceMinutes >= 0 && *stored.GraceMinutes <= maxGraceMinutes {
		settings.OfflineGraceMinutes = *stored.GraceMinutes
		settings.LatencyGraceMinutes = *stored.GraceMinutes
	}
	if stored.OfflineGraceMinutes != nil && *stored.OfflineGraceMinutes >= 0 && *stored.OfflineGraceMinutes <= maxGraceMinutes {
		settings.OfflineGraceMinutes = *stored.OfflineGraceMinutes
	}
	if stored.LatencyGraceMinutes != nil && *stored.LatencyGraceMinutes >= 0 && *stored.LatencyGraceMinutes <= maxGraceMinutes {
		settings.LatencyGraceMinutes = *stored.LatencyGraceMinutes
	}
	settings.NotifyRecovery = stored.NotifyRecovery
	settings.MessageTemplate = stored.MessageTemplate

	if stored.EncryptedTelegramBotToken != "" {
		token, err := a.decryptNotificationSecret(stored.EncryptedTelegramBotToken)
		if err != nil {
			return settings, fmt.Errorf("%w：%v", errNotificationSettingsCorrupt, err)
		}
		settings.TelegramBotToken = token
	}
	if stored.EncryptedWebhookSecret != "" {
		secret, err := a.decryptNotificationSecret(stored.EncryptedWebhookSecret)
		if err != nil {
			return settings, fmt.Errorf("%w：%v", errNotificationSettingsCorrupt, err)
		}
		settings.WebhookSecret = secret
	}
	return settings, nil
}

// reencryptNotificationSettings re-encrypts Telegram bot token and webhook
// secret when a backup is restored under a different jwt_secret.
func (a *App) reencryptNotificationSettings(staged *gorm.DB, fromSecret, toSecret string) (string, error) {
	if staged == nil || !staged.Migrator().HasTable(&model.Setting{}) {
		return "", nil
	}
	var row model.Setting
	res := staged.Where("key = ?", notificationSettingKey).Limit(1).Find(&row)
	if res.Error != nil {
		return "", res.Error
	}
	if res.RowsAffected == 0 || strings.TrimSpace(row.Value) == "" {
		return "", nil
	}
	var stored notificationStoredSettings
	if err := json.Unmarshal([]byte(row.Value), &stored); err != nil {
		return "备份中的通知设置格式异常，请重新配置通知渠道", nil
	}
	if stored.EncryptedTelegramBotToken == "" && stored.EncryptedWebhookSecret == "" {
		return "", nil
	}
	fromKey := strings.TrimSpace(fromSecret)
	toKey := strings.TrimSpace(toSecret)
	if fromKey == "" {
		fromKey = toKey
	}
	if toKey == "" || (fromKey == toKey && fromSecret != "") {
		return "", nil
	}
	fromApp := &App{cfg: a.cfg, db: staged}
	fromApp.cfg.JWTSecret = fromKey
	loaded, err := fromApp.loadNotificationSettings()
	if err != nil {
		log.Printf("restore: clear unreadable notification secrets: %v", err)
		stored.EncryptedTelegramBotToken = ""
		stored.EncryptedWebhookSecret = ""
		stored.TelegramEnabled = false
		if raw, marshalErr := json.Marshal(stored); marshalErr == nil {
			_ = staged.Model(&model.Setting{}).Where("key = ?", notificationSettingKey).Update("value", string(raw)).Error
		}
		return "备份中的通知密钥无法解密，已清除；请重新填写 Telegram Bot Token / Webhook 密钥", nil
	}
	if fromKey == toKey {
		return "", nil
	}
	toApp := &App{cfg: a.cfg, db: staged}
	toApp.cfg.JWTSecret = toKey
	if err := toApp.saveNotificationSettings(loaded); err != nil {
		return "", fmt.Errorf("重加密通知密钥失败：%w", err)
	}
	return "", nil
}

func (a *App) saveNotificationSettings(settings notificationSettings) error {
	offlineGrace := settings.OfflineGraceMinutes
	latencyGrace := settings.LatencyGraceMinutes
	stored := notificationStoredSettings{
		Enabled:                 settings.Enabled,
		TelegramEnabled:         settings.TelegramEnabled,
		TelegramChatID:          settings.TelegramChatID,
		TelegramAPIBase:         settings.TelegramAPIBase,
		WebhookEnabled:          settings.WebhookEnabled,
		WebhookURL:              settings.WebhookURL,
		ServerOfflineEnabled:    settings.ServerOfflineEnabled,
		OfflineGraceMinutes:     &offlineGrace,
		LatencyDownEnabled:      settings.LatencyDownEnabled,
		LatencyGraceMinutes:     &latencyGrace,
		TrafficAlertEnabled:     settings.TrafficAlertEnabled,
		TrafficThresholdPercent: settings.TrafficThresholdPercent,
		NotifyRecovery:          settings.NotifyRecovery,
		MessageTemplate:         settings.MessageTemplate,
	}
	if strings.TrimSpace(settings.TelegramBotToken) != "" {
		enc, err := a.encryptNotificationSecret(settings.TelegramBotToken)
		if err != nil {
			return err
		}
		stored.EncryptedTelegramBotToken = enc
	}
	if strings.TrimSpace(settings.WebhookSecret) != "" {
		enc, err := a.encryptNotificationSecret(settings.WebhookSecret)
		if err != nil {
			return err
		}
		stored.EncryptedWebhookSecret = enc
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	row := model.Setting{Key: notificationSettingKey, Value: string(raw)}
	return a.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value"}),
	}).Create(&row).Error
}

func validNotificationHTTPURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 || strings.ContainsAny(trimmed, " \t\r\n") {
		return false
	}
	u, err := url.ParseRequestURI(trimmed)
	if err != nil || u == nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func applyNotificationSettingsReq(base notificationSettings, req updateNotificationSettingsReq) (notificationSettings, string) {
	next := base
	if req.Enabled != nil {
		next.Enabled = *req.Enabled
	}
	if req.TelegramEnabled != nil {
		next.TelegramEnabled = *req.TelegramEnabled
	}
	telegramBaseChanged := false
	if req.TelegramAPIBase != nil {
		nextBase := strings.TrimRight(strings.TrimSpace(*req.TelegramAPIBase), "/")
		telegramBaseChanged = nextBase != strings.TrimRight(strings.TrimSpace(base.TelegramAPIBase), "/")
		next.TelegramAPIBase = nextBase
	}
	if req.ClearTelegramBotToken {
		next.TelegramBotToken = ""
	} else if req.TelegramBotToken != nil && strings.TrimSpace(*req.TelegramBotToken) != "" {
		next.TelegramBotToken = strings.TrimSpace(*req.TelegramBotToken)
	} else if telegramBaseChanged {
		// Changing Telegram API endpoint must never forward a previously stored bot
		// token to a new destination without explicitly re-entering the token.
		next.TelegramBotToken = ""
	}
	if req.TelegramChatID != nil {
		next.TelegramChatID = strings.TrimSpace(*req.TelegramChatID)
	}
	if req.WebhookEnabled != nil {
		next.WebhookEnabled = *req.WebhookEnabled
	}
	webhookURLChanged := false
	if req.WebhookURL != nil {
		nextURL := strings.TrimSpace(*req.WebhookURL)
		webhookURLChanged = nextURL != strings.TrimSpace(base.WebhookURL)
		next.WebhookURL = nextURL
	}
	if req.ClearWebhookSecret {
		next.WebhookSecret = ""
	} else if req.WebhookSecret != nil && strings.TrimSpace(*req.WebhookSecret) != "" {
		next.WebhookSecret = strings.TrimSpace(*req.WebhookSecret)
	} else if webhookURLChanged {
		// Changing Webhook URL must never sign requests to a new host with a
		// previously stored secret unless explicitly re-entered.
		next.WebhookSecret = ""
	}
	if req.ServerOfflineEnabled != nil {
		next.ServerOfflineEnabled = *req.ServerOfflineEnabled
	}
	if req.OfflineGraceMinutes != nil {
		next.OfflineGraceMinutes = *req.OfflineGraceMinutes
	}
	if req.LatencyDownEnabled != nil {
		next.LatencyDownEnabled = *req.LatencyDownEnabled
	}
	if req.LatencyGraceMinutes != nil {
		next.LatencyGraceMinutes = *req.LatencyGraceMinutes
	}
	if req.TrafficAlertEnabled != nil {
		next.TrafficAlertEnabled = *req.TrafficAlertEnabled
	}
	if req.TrafficThresholdPercent != nil {
		next.TrafficThresholdPercent = *req.TrafficThresholdPercent
	}
	if req.NotifyRecovery != nil {
		next.NotifyRecovery = *req.NotifyRecovery
	}
	if req.MessageTemplate != nil {
		next.MessageTemplate = strings.TrimSpace(*req.MessageTemplate)
	}

	if len([]rune(next.MessageTemplate)) > 2000 {
		return next, "信息模板不能超过 2000 字符"
	}

	if next.OfflineGraceMinutes < 0 || next.OfflineGraceMinutes > maxGraceMinutes {
		return next, fmt.Sprintf("离线宽限期需在 0 到 %d 分钟之间", maxGraceMinutes)
	}
	if next.LatencyGraceMinutes < 0 || next.LatencyGraceMinutes > maxGraceMinutes {
		return next, fmt.Sprintf("线路阻断宽限期需在 0 到 %d 分钟之间", maxGraceMinutes)
	}
	if next.TrafficThresholdPercent < 1 || next.TrafficThresholdPercent > 100 {
		return next, "流量告警阈值需在 1% 到 100% 之间"
	}
	if next.TelegramAPIBase != "" && !validNotificationHTTPURL(next.TelegramAPIBase) {
		return next, "Telegram API 地址无效，仅支持 http:// 或 https://"
	}
	if next.TelegramEnabled {
		if strings.TrimSpace(next.TelegramBotToken) == "" {
			return next, "启用 Telegram 通知时必须填写 Bot Token"
		}
		if strings.TrimSpace(next.TelegramChatID) == "" {
			return next, "启用 Telegram 通知时必须填写 Chat ID"
		}
	}
	if next.WebhookEnabled {
		if !validNotificationHTTPURL(next.WebhookURL) {
			return next, "Webhook 地址无效，仅支持 http:// 或 https://"
		}
	} else if next.WebhookURL != "" && !validNotificationHTTPURL(next.WebhookURL) {
		return next, "Webhook 地址无效，仅支持 http:// 或 https://"
	}
	return next, ""
}

func (a *App) getNotificationSettings(c *gin.Context) {
	a.notificationSettingsMu.Lock()
	settings, err := a.loadNotificationSettings()
	a.notificationSettingsMu.Unlock()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, settings.toResponse())
}

func (a *App) updateNotificationSettings(c *gin.Context) {
	var req updateNotificationSettingsReq
	if !bindJSON(c, &req) {
		return
	}
	a.notificationSettingsMu.Lock()
	defer a.notificationSettingsMu.Unlock()

	current, err := a.loadNotificationSettings()
	if err != nil {
		if !errors.Is(err, errNotificationSettingsCorrupt) {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		// Allow overwriting corrupted/undecryptable secret data cleanly if the admin is updating settings.
		current = defaultNotificationSettings()
	}
	next, errMsg := applyNotificationSettingsReq(current, req)
	if errMsg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": errMsg})
		return
	}
	if err := a.saveNotificationSettings(next); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, next.toResponse())
}

func (a *App) testNotification(c *gin.Context) {
	var req updateNotificationSettingsReq
	if !bindOptionalJSON(c, &req) {
		return
	}
	a.notificationSettingsMu.Lock()
	current, err := a.loadNotificationSettings()
	a.notificationSettingsMu.Unlock()
	if err != nil {
		if !errors.Is(err, errNotificationSettingsCorrupt) {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		current = defaultNotificationSettings()
	}
	candidate, errMsg := applyNotificationSettingsReq(current, req)
	if errMsg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": errMsg})
		return
	}
	if !candidate.hasAnyChannel() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先启用至少一个通知渠道（Telegram 或 Webhook）"})
		return
	}
	now := time.Now().In(a.location())
	msg := notificationMessage{
		Event:     "test",
		Severity:  "info",
		Title:     "测试通知",
		Message:   "📡 状态：通知渠道配置正常",
		Target:    "SingBox Panel",
		Timestamp: now,
		Details: map[string]any{
			"scope": "panel",
		},
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), notificationHTTPTimeout)
	defer cancel()
	if err := a.deliverNotification(ctx, candidate, msg); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (a *App) notificationHTTPClient() *http.Client {
	if a != nil && a.notifyHTTPClient != nil {
		return a.notifyHTTPClient
	}
	return safePublicHTTPClient(notificationHTTPTimeout, false)
}

func (a *App) deliverNotification(ctx context.Context, settings notificationSettings, msg notificationMessage) error {
	var errs []string
	if settings.TelegramEnabled {
		if err := a.sendTelegramNotification(ctx, settings, msg); err != nil {
			errs = append(errs, "Telegram: "+err.Error())
		}
	}
	if settings.WebhookEnabled {
		if err := a.sendWebhookNotification(ctx, settings, msg); err != nil {
			errs = append(errs, "Webhook: "+err.Error())
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "；"))
	}
	return nil
}

func notificationStatusBadge(msg notificationMessage) string {
	switch msg.Severity {
	case "critical":
		return "🔴"
	case "warn":
		return "🟡"
	default:
		return "🟢"
	}
}

func notificationTarget(msg notificationMessage) string {
	if msg.Target != "" {
		return msg.Target
	}
	if v, ok := msg.Details["server_name"].(string); ok && v != "" {
		return v
	}
	if v, ok := msg.Details["user_email"].(string); ok && v != "" {
		return v
	}
	return "SingBox Panel"
}

func notificationHeaderLine(msg notificationMessage) string {
	target := notificationTarget(msg)
	scope, _ := msg.Details["scope"].(string)
	switch {
	case scope == "user" || msg.Event == "traffic.user":
		return "👤 用户：" + target
	case scope == "panel" || msg.Event == "test":
		return "🖥️ 面板：" + target
	default:
		return "🖥️ 服务器：" + target
	}
}

func formatDefaultNotification(msg notificationMessage, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	ts := msg.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}
	var b strings.Builder
	b.WriteString(notificationHeaderLine(msg))
	b.WriteString("\n\n")
	b.WriteString(notificationStatusBadge(msg))
	b.WriteString(" ")
	b.WriteString(msg.Title)
	b.WriteString("\n\n")
	if body := strings.TrimSpace(msg.Message); body != "" {
		b.WriteString(body)
		b.WriteString("\n")
	}
	b.WriteString("🕒 时间：")
	b.WriteString(ts.In(loc).Format("2006-01-02 15:04:05"))
	return b.String()
}

func renderNotificationTemplate(tpl string, msg notificationMessage, loc *time.Location) string {
	if strings.TrimSpace(tpl) == "" {
		return formatDefaultNotification(msg, loc)
	}
	if loc == nil {
		loc = time.UTC
	}
	ts := msg.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}
	replacer := strings.NewReplacer(
		"{{title}}", msg.Title,
		"{{message}}", msg.Message,
		"{{event}}", msg.Event,
		"{{severity}}", msg.Severity,
		"{{status}}", notificationStatusBadge(msg),
		"{{target}}", notificationTarget(msg),
		"{{time}}", ts.In(loc).Format("2006-01-02 15:04:05"),
	)
	return replacer.Replace(tpl)
}

func formatTelegramHTML(msg notificationMessage, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	ts := msg.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}
	var b strings.Builder
	b.WriteString(html.EscapeString(notificationHeaderLine(msg)))
	b.WriteString("\n\n")
	b.WriteString(notificationStatusBadge(msg))
	b.WriteString(" <b>")
	b.WriteString(html.EscapeString(msg.Title))
	b.WriteString("</b>\n\n")
	if body := strings.TrimSpace(msg.Message); body != "" {
		b.WriteString(html.EscapeString(body))
		b.WriteString("\n")
	}
	b.WriteString("🕒 时间：")
	b.WriteString(ts.In(loc).Format("2006-01-02 15:04:05"))
	return b.String()
}

func (a *App) sendTelegramNotification(ctx context.Context, settings notificationSettings, msg notificationMessage) error {
	apiBase := strings.TrimRight(strings.TrimSpace(settings.TelegramAPIBase), "/")
	if apiBase == "" {
		apiBase = defaultTelegramAPIBase
	}
	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", apiBase, url.PathEscape(settings.TelegramBotToken))
	payload := map[string]any{
		"chat_id":                  settings.TelegramChatID,
		"disable_web_page_preview": true,
	}
	if strings.TrimSpace(settings.MessageTemplate) != "" {
		payload["text"] = renderNotificationTemplate(settings.MessageTemplate, msg, a.location())
	} else {
		payload["text"] = formatTelegramHTML(msg, a.location())
		payload["parse_mode"] = "HTML"
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return sanitizeHTTPError(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.notificationHTTPClient().Do(req)
	if err != nil {
		return sanitizeHTTPError(err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var tgResp struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(respBody, &tgResp)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !tgResp.OK {
		if tgResp.Description != "" {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, tgResp.Description)
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func signWebhookPayload(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func (a *App) sendWebhookNotification(ctx context.Context, settings notificationSettings, msg notificationMessage) error {
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now().UTC()
	}
	msg.Text = renderNotificationTemplate(settings.MessageTemplate, msg, a.location())
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, settings.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return sanitizeHTTPError(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "SingBox-Panel-Notifier")
	req.Header.Set("X-Panel-Event", msg.Event)
	if strings.TrimSpace(settings.WebhookSecret) != "" {
		req.Header.Set("X-Signature-256", signWebhookPayload(settings.WebhookSecret, body))
	}
	resp, err := a.notificationHTTPClient().Do(req)
	if err != nil {
		return sanitizeHTTPError(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
