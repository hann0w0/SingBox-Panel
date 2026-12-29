package panel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/config"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func TestOneDriveRefreshTokenIsEncryptedInSettings(t *testing.T) {
	a := &App{
		cfg: config.PanelConfig{JWTSecret: "panel-jwt-secret"},
		db:  testDB(t),
	}
	want := "refresh-token-with-sensitive-data"
	if err := a.saveOneDriveSettings(oneDriveSettings{
		RefreshToken: want,
		AutoSync:     true,
	}); err != nil {
		t.Fatal(err)
	}

	var row model.Setting
	if err := a.db.First(&row, "key = ?", oneDriveSettingKey).Error; err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row.Value, want) {
		t.Fatalf("refresh token stored in plaintext: %s", row.Value)
	}

	got, err := a.loadOneDriveSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got.RefreshToken != want || got.ClientID != oneDriveOAuthClientID || !got.AutoSync {
		t.Fatalf("loaded OneDrive settings = %#v", got)
	}
}

func TestOneDriveSecretRejectsEmptyJWTSecret(t *testing.T) {
	a := &App{}
	if _, err := a.encryptOneDriveSecret("refresh-token"); err == nil {
		t.Fatal("empty JWT secret produced a deterministic OneDrive encryption key")
	}
}

func TestOneDriveSecretCannotBeOpenedWithAnotherJWTSecret(t *testing.T) {
	a := &App{cfg: config.PanelConfig{JWTSecret: "first-secret"}}
	sealed, err := a.encryptOneDriveSecret("refresh-token")
	if err != nil {
		t.Fatal(err)
	}

	b := &App{cfg: config.PanelConfig{JWTSecret: "different-secret"}}
	if _, err := b.decryptOneDriveSecret(sealed); err == nil {
		t.Fatal("different JWT secret decrypted the OneDrive token")
	}
}

func TestOneDriveDeviceCodeConnectStoresRefreshToken(t *testing.T) {
	oldOAuthURL := oneDriveOAuthBaseURL
	defer func() { oneDriveOAuthBaseURL = oldOAuthURL }()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/devicecode":
			_ = r.ParseForm()
			if r.Form.Get("client_id") != oneDriveOAuthClientID || r.Form.Get("scope") != "offline_access Files.ReadWrite" {
				t.Fatalf("device code form = %v", r.Form)
			}
			_ = json.NewEncoder(w).Encode(oneDriveDeviceCodeResponse{
				DeviceCode:      "device-code",
				UserCode:        "ABCD-EFGH",
				VerificationURI: "https://microsoft.com/devicelogin",
				ExpiresIn:       900,
				Interval:        1,
			})
		case "/token":
			_ = r.ParseForm()
			if r.Form.Get("device_code") != "device-code" {
				t.Fatalf("token form = %v", r.Form)
			}
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{
				AccessToken:  "access-token",
				RefreshToken: "refresh-from-microsoft",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL

	a := &App{
		cfg:             config.PanelConfig{JWTSecret: "panel-secret"},
		db:              testDB(t),
		oneDrivePending: make(map[string]oneDriveDeviceSession),
	}
	router := testMaintenanceRouter(a)
	start := httptest.NewRequest(http.MethodPost, "/onedrive/auth/start", nil)
	startRecorder := httptest.NewRecorder()
	router.ServeHTTP(startRecorder, start)
	if startRecorder.Code != http.StatusOK {
		t.Fatalf("start status = %d body = %s", startRecorder.Code, startRecorder.Body.String())
	}
	var started struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(startRecorder.Body.Bytes(), &started); err != nil || started.SessionID == "" {
		t.Fatalf("start response = %s, err = %v", startRecorder.Body.String(), err)
	}

	poll := httptest.NewRequest(http.MethodPost, "/onedrive/auth/"+url.PathEscape(started.SessionID)+"/poll", nil)
	pollRecorder := httptest.NewRecorder()
	router.ServeHTTP(pollRecorder, poll)
	if pollRecorder.Code != http.StatusOK {
		t.Fatalf("poll status = %d body = %s", pollRecorder.Code, pollRecorder.Body.String())
	}
	settings, err := a.loadOneDriveSettings()
	if err != nil || settings.RefreshToken != "refresh-from-microsoft" || !settings.AutoSync || settings.ClientID != oneDriveOAuthClientID {
		t.Fatalf("settings = %#v, err = %v", settings, err)
	}
}

func TestOneDriveUploadSessionReceivesBackupBytes(t *testing.T) {
	oldOAuthURL, oldGraphURL := oneDriveOAuthBaseURL, oneDriveGraphBaseURL
	defer func() {
		oneDriveOAuthBaseURL = oldOAuthURL
		oneDriveGraphBaseURL = oldGraphURL
	}()

	want := []byte("data-only-backup-archive")
	var uploaded []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{AccessToken: "access-token", RefreshToken: "refresh-token"})
		case r.URL.Path == "/me/drive/root:/singbox-panel-backups:":
			_ = json.NewEncoder(w).Encode(oneDriveFile{ID: "folder-id", Name: oneDriveBackupFolder, Folder: &struct{}{}})
		case r.URL.Path == "/me/drive/items/folder-id:/singbox-panel-backup.tar.gz:/createUploadSession":
			var payload struct {
				Item map[string]string `json:"item"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload.Item["@microsoft.graph.conflictBehavior"] != "replace" || payload.Item["name"] != oneDriveBackupName {
				t.Fatalf("upload session payload = %#v", payload)
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"uploadUrl": serverURL(r) + "/upload"})
		case r.URL.Path == "/upload":
			if got := r.Header.Get("Content-Range"); got != "bytes 0-23/24" {
				t.Fatalf("Content-Range = %q", got)
			}
			uploaded, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"backup-id"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL
	oneDriveGraphBaseURL = server.URL

	a := &App{cfg: config.PanelConfig{JWTSecret: "panel-secret"}, db: testDB(t)}
	if err := a.saveOneDriveSettings(oneDriveSettings{
		RefreshToken: "refresh-token",
	}); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(t.TempDir(), "singbox-panel-backup-test.tar.gz")
	if err := os.WriteFile(archivePath, want, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.uploadOneDriveBackup(archivePath); err != nil {
		t.Fatal(err)
	}
	if string(uploaded) != string(want) {
		t.Fatalf("uploaded = %q, want %q", uploaded, want)
	}
}

func TestOneDriveUploadRejectsIncompleteFinalChunk(t *testing.T) {
	oldOAuthURL, oldGraphURL := oneDriveOAuthBaseURL, oneDriveGraphBaseURL
	defer func() {
		oneDriveOAuthBaseURL = oldOAuthURL
		oneDriveGraphBaseURL = oldGraphURL
	}()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{AccessToken: "access-token", RefreshToken: "refresh-token"})
		case r.URL.Path == "/me/drive/root:/singbox-panel-backups:":
			_ = json.NewEncoder(w).Encode(oneDriveFile{ID: "folder-id", Name: oneDriveBackupFolder, Folder: &struct{}{}})
		case r.URL.Path == "/me/drive/items/folder-id:/singbox-panel-backup.tar.gz:/createUploadSession":
			_ = json.NewEncoder(w).Encode(map[string]string{"uploadUrl": serverURL(r) + "/upload"})
		case r.URL.Path == "/upload":
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"nextExpectedRanges":["24-"]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL
	oneDriveGraphBaseURL = server.URL

	a := &App{cfg: config.PanelConfig{JWTSecret: "panel-secret"}, db: testDB(t)}
	if err := a.saveOneDriveSettings(oneDriveSettings{RefreshToken: "refresh-token"}); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(t.TempDir(), "singbox-panel-backup-test.tar.gz")
	if err := os.WriteFile(archivePath, []byte("data-only-backup-archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.uploadOneDriveBackup(archivePath); err == nil || !strings.Contains(err.Error(), "意外状态") {
		t.Fatalf("upload error = %v, want incomplete final chunk rejection", err)
	}
}

func TestOneDriveSyncPreservesRotatedRefreshToken(t *testing.T) {
	oldOAuthURL, oldGraphURL := oneDriveOAuthBaseURL, oneDriveGraphBaseURL
	defer func() {
		oneDriveOAuthBaseURL = oldOAuthURL
		oneDriveGraphBaseURL = oldGraphURL
	}()

	rotatedTokens := []string{"refresh-token-2", "refresh-token-3"}
	tokenRequests := 0
	var uploaded []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			refresh := rotatedTokens[len(rotatedTokens)-1]
			if tokenRequests < len(rotatedTokens) {
				refresh = rotatedTokens[tokenRequests]
			}
			tokenRequests++
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{AccessToken: "access-token", RefreshToken: refresh})
		case r.URL.Path == "/me/drive/root:/singbox-panel-backups:":
			_ = json.NewEncoder(w).Encode(oneDriveFile{ID: "folder-id", Name: oneDriveBackupFolder, Folder: &struct{}{}})
		case r.URL.Path == "/me/drive/items/folder-id:/singbox-panel-backup.tar.gz:/createUploadSession":
			_ = json.NewEncoder(w).Encode(map[string]string{"uploadUrl": serverURL(r) + "/upload"})
		case r.URL.Path == "/upload":
			uploaded, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"backup-id"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL
	oneDriveGraphBaseURL = server.URL

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "singbox-panel.db")
	a := &App{
		cfg: config.PanelConfig{
			JWTSecret: testLiveJWTSecret,
			Database:  config.DatabaseConfig{Driver: "sqlite", DSN: dbPath},
		},
		db: testDBAt(t, dbPath),
	}
	if err := a.saveOneDriveSettings(oneDriveSettings{RefreshToken: "refresh-token-1", AutoSync: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.syncOneDriveBackupLocked(); err != nil {
		t.Fatal(err)
	}
	if dbFile, _, err := extractBackup(bytes.NewReader(uploaded), t.TempDir()); err != nil || dbFile == "" {
		t.Fatalf("uploaded backup is not a backup archive: db = %q, err = %v", dbFile, err)
	}
	settings, err := a.loadOneDriveSettings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.RefreshToken != "refresh-token-3" {
		t.Fatalf("refresh token = %q, want latest rotated token", settings.RefreshToken)
	}
	if settings.LastSyncAt == nil || settings.LastAttemptAt == nil || settings.FailedAttempts != 0 {
		t.Fatalf("sync metadata = %#v", settings)
	}
}

func TestOneDriveBackupListOnlyReturnsFixedBackup(t *testing.T) {
	oldOAuthURL, oldGraphURL := oneDriveOAuthBaseURL, oneDriveGraphBaseURL
	defer func() {
		oneDriveOAuthBaseURL = oldOAuthURL
		oneDriveGraphBaseURL = oldGraphURL
	}()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{AccessToken: "access-token", RefreshToken: "refresh-token"})
		case "/me/drive/root:/singbox-panel-backups:":
			_ = json.NewEncoder(w).Encode(oneDriveFile{ID: "folder-id", Name: oneDriveBackupFolder, Folder: &struct{}{}})
		case "/me/drive/items/folder-id/children":
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []map[string]any{
				{"id": "backup-id", "name": oneDriveBackupName, "file": map[string]any{}},
				{"id": "other-id", "name": "personal-file.txt", "file": map[string]any{}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL
	oneDriveGraphBaseURL = server.URL

	a := &App{cfg: config.PanelConfig{JWTSecret: "panel-secret"}, db: testDB(t)}
	if err := a.saveOneDriveSettings(oneDriveSettings{RefreshToken: "refresh-token"}); err != nil {
		t.Fatal(err)
	}
	files, err := a.listOneDriveBackups()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].ID != "backup-id" {
		t.Fatalf("files = %#v", files)
	}
	if _, err := a.oneDriveBackupByID("other-id"); !errors.Is(err, errOneDriveBackupNotFound) {
		t.Fatalf("unexpected lookup error: %v", err)
	}
}

func TestOneDriveBackupListRejectsCrossOriginPagination(t *testing.T) {
	oldOAuthURL, oldGraphURL := oneDriveOAuthBaseURL, oneDriveGraphBaseURL
	defer func() {
		oneDriveOAuthBaseURL = oldOAuthURL
		oneDriveGraphBaseURL = oldGraphURL
	}()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{AccessToken: "access-token", RefreshToken: "refresh-token"})
		case "/me/drive/root:/singbox-panel-backups:":
			_ = json.NewEncoder(w).Encode(oneDriveFile{ID: "folder-id", Name: oneDriveBackupFolder, Folder: &struct{}{}})
		case "/me/drive/items/folder-id/children":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"value":           []oneDriveFile{},
				"@odata.nextLink": "https://attacker.invalid/steal-access-token",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL
	oneDriveGraphBaseURL = server.URL

	a := &App{cfg: config.PanelConfig{JWTSecret: "panel-secret"}, db: testDB(t)}
	if err := a.saveOneDriveSettings(oneDriveSettings{RefreshToken: "refresh-token"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.listOneDriveBackups(); err == nil || !strings.Contains(err.Error(), "不受信任") {
		t.Fatalf("unexpected pagination validation error: %v", err)
	}
}

func TestOneDriveStatusReturnsEmptyArrayWhenFolderHasNoBackup(t *testing.T) {
	oldOAuthURL, oldGraphURL := oneDriveOAuthBaseURL, oneDriveGraphBaseURL
	defer func() {
		oneDriveOAuthBaseURL = oldOAuthURL
		oneDriveGraphBaseURL = oldGraphURL
	}()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{AccessToken: "access-token", RefreshToken: "refresh-token"})
		case "/me/drive/root:/singbox-panel-backups:":
			_ = json.NewEncoder(w).Encode(oneDriveFile{ID: "folder-id", Name: oneDriveBackupFolder, Folder: &struct{}{}})
		case "/me/drive/items/folder-id/children":
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []oneDriveFile{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL
	oneDriveGraphBaseURL = server.URL

	a := &App{cfg: config.PanelConfig{JWTSecret: "panel-secret"}, db: testDB(t)}
	if err := a.saveOneDriveSettings(oneDriveSettings{RefreshToken: "refresh-token", AutoSync: true}); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.GET("/onedrive", a.oneDriveStatus)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/onedrive", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Files         json.RawMessage `json:"files"`
		IntervalHours int             `json:"interval_hours"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if string(payload.Files) != "[]" {
		t.Fatalf("files JSON = %s", payload.Files)
	}
	if payload.IntervalHours != 1 {
		t.Fatalf("interval_hours = %d, want 1", payload.IntervalHours)
	}
}

func TestOneDriveDownloadStreamsExpectedLength(t *testing.T) {
	oldOAuthURL, oldGraphURL := oneDriveOAuthBaseURL, oneDriveGraphBaseURL
	defer func() {
		oneDriveOAuthBaseURL = oldOAuthURL
		oneDriveGraphBaseURL = oldGraphURL
	}()

	want := []byte("complete-backup-archive")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{AccessToken: "access-token", RefreshToken: "refresh-token"})
		case "/me/drive/root:/singbox-panel-backups:":
			_ = json.NewEncoder(w).Encode(oneDriveFile{ID: "folder-id", Name: oneDriveBackupFolder, Folder: &struct{}{}})
		case "/me/drive/items/folder-id/children":
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []map[string]any{{
				"id": "backup-id", "name": oneDriveBackupName, "size": len(want), "file": map[string]any{},
			}}})
		case "/me/drive/items/backup-id/content":
			w.Header().Set("Content-Length", strconv.Itoa(len(want)))
			_, _ = w.Write(want)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL
	oneDriveGraphBaseURL = server.URL

	a := &App{cfg: config.PanelConfig{JWTSecret: "panel-secret"}, db: testDB(t)}
	if err := a.saveOneDriveSettings(oneDriveSettings{RefreshToken: "refresh-token"}); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.GET("/onedrive/backups/:id", a.downloadOneDriveBackup)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/onedrive/backups/backup-id", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("Content-Length") != strconv.Itoa(len(want)) {
		t.Fatalf("Content-Length = %q", recorder.Header().Get("Content-Length"))
	}
	if !bytes.Equal(recorder.Body.Bytes(), want) {
		t.Fatalf("download = %q, want %q", recorder.Body.Bytes(), want)
	}
}

func TestOneDriveRestoreDownloadsDirectlyAndPreservesAuthorization(t *testing.T) {
	oldOAuthURL, oldGraphURL := oneDriveOAuthBaseURL, oneDriveGraphBaseURL
	defer func() {
		oneDriveOAuthBaseURL = oldOAuthURL
		oneDriveGraphBaseURL = oldGraphURL
	}()

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "singbox-panel.db")
	live := testDBAt(t, dbPath)
	if err := live.Create(&model.Server{Name: "before-restore", AgentToken: "old-agent"}).Error; err != nil {
		t.Fatal(err)
	}
	archive := makeBackupArchive(t, testRestoredJWTSecret, func(db *gorm.DB) {
		if err := db.Create(&model.Server{Name: "after-restore", AgentToken: "new-agent"}).Error; err != nil {
			t.Fatal(err)
		}
	})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{AccessToken: "access-token", RefreshToken: "rotated-refresh"})
		case "/me/drive/root:/singbox-panel-backups:":
			_ = json.NewEncoder(w).Encode(oneDriveFile{ID: "folder-id", Name: oneDriveBackupFolder, Folder: &struct{}{}})
		case "/me/drive/items/folder-id/children":
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []map[string]any{{
				"id": "backup-id", "name": oneDriveBackupName, "size": len(archive), "file": map[string]any{},
			}}})
		case "/me/drive/items/backup-id/content":
			w.Header().Set("Content-Length", strconv.Itoa(len(archive)))
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL
	oneDriveGraphBaseURL = server.URL

	a := &App{
		cfg: config.PanelConfig{JWTSecret: testLiveJWTSecret, Database: config.DatabaseConfig{Driver: "sqlite", DSN: dbPath}},
		db:  live,
	}
	if err := a.saveOneDriveSettings(oneDriveSettings{RefreshToken: "current-refresh", AutoSync: true}); err != nil {
		t.Fatal(err)
	}

	origRestart := scheduleRestartFn
	scheduleRestartFn = func() {}
	t.Cleanup(func() { scheduleRestartFn = origRestart })
	router := gin.New()
	router.POST("/onedrive/backups/:id/restore", a.restoreOneDriveBackup)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/onedrive/backups/backup-id/restore", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}

	restored := testDBAt(t, dbPath)
	var servers []model.Server
	if err := restored.Order("id").Find(&servers).Error; err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 {
		t.Fatalf("restored servers = %#v, want only the archived server", servers)
	}
	restoredServer := servers[0]
	if restoredServer.Name != "after-restore" {
		t.Fatalf("restored server name = %q", restoredServer.Name)
	}
	if restoredServer.AgentToken != "new-agent" {
		t.Fatalf("restored server token = %q", restoredServer.AgentToken)
	}

	restoredApp := &App{cfg: config.PanelConfig{JWTSecret: testRestoredJWTSecret}, db: restored}
	settings, err := restoredApp.loadOneDriveSettings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.RefreshToken != "rotated-refresh" || !settings.AutoSync {
		t.Fatalf("restored OneDrive settings = %#v", settings)
	}
}

func TestOneDriveExpiredDeviceSessionIsRemoved(t *testing.T) {
	a := &App{oneDrivePending: map[string]oneDriveDeviceSession{
		"expired": {ExpiresAt: time.Now().Add(-time.Minute)},
	}}
	router := gin.New()
	router.POST("/onedrive/auth/:sessionID/poll", a.pollOneDriveAuth)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/onedrive/auth/expired/poll", nil))
	if recorder.Code != http.StatusGone {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if len(a.oneDrivePending) != 0 {
		t.Fatalf("expired sessions were not removed: %#v", a.oneDrivePending)
	}
}

func TestOneDriveSyncDueHandlesFutureTimestamp(t *testing.T) {
	now := time.Now()
	future := now.Add(time.Hour)
	recent := now.Add(-oneDriveSyncInterval / 2)
	old := now.Add(-oneDriveSyncInterval)
	if !oneDriveSyncDue(now, nil) || !oneDriveSyncDue(now, &future) || !oneDriveSyncDue(now, &old) {
		t.Fatal("nil, future, and expired timestamps must be due")
	}
	if oneDriveSyncDue(now, &recent) {
		t.Fatal("recent successful sync was incorrectly due")
	}
}

func TestOneDriveRetryDelayUsesBoundedBackoff(t *testing.T) {
	tests := []struct {
		failures int
		want     time.Duration
	}{
		{failures: 0, want: 0},
		{failures: 1, want: 15 * time.Minute},
		{failures: 2, want: 30 * time.Minute},
		{failures: 3, want: time.Hour},
		{failures: 10, want: 6 * time.Hour},
	}
	for _, tc := range tests {
		if got := oneDriveRetryDelay(tc.failures); got != tc.want {
			t.Fatalf("oneDriveRetryDelay(%d) = %s, want %s", tc.failures, got, tc.want)
		}
	}
}

func testMaintenanceRouter(a *App) http.Handler {
	router := gin.New()
	router.POST("/onedrive/auth/start", a.startOneDriveAuth)
	router.POST("/onedrive/auth/:sessionID/poll", a.pollOneDriveAuth)
	return router
}

func serverURL(r *http.Request) string {
	return "http://" + r.Host
}

func TestOneDriveSecretRejectsPlaintextAndUsesSaltedV2(t *testing.T) {
	a := &App{cfg: config.PanelConfig{JWTSecret: "panel-secret-12345678901234567890"}}
	if _, err := a.decryptOneDriveSecret("legacy-plaintext-token"); err == nil {
		t.Fatal("plaintext secret must be rejected")
	}
	c1, err := a.encryptOneDriveSecret("secret-token")
	if err != nil || !strings.HasPrefix(c1, "v2:") {
		t.Fatalf("encryptOneDriveSecret = %q, err=%v", c1, err)
	}
	c2, err := a.encryptOneDriveSecret("secret-token")
	if err != nil || c1 == c2 {
		t.Fatalf("salted encryption produced identical ciphertexts: %q", c1)
	}
	got, err := a.decryptOneDriveSecret(c1)
	if err != nil || got != "secret-token" {
		t.Fatalf("decrypt v2 = %q, err=%v", got, err)
	}
}

func TestOneDriveStatusIsReadOnlyAndDoesNotRequireMaintenanceLock(t *testing.T) {
	oldOAuthURL, oldGraphURL := oneDriveOAuthBaseURL, oneDriveGraphBaseURL
	defer func() {
		oneDriveOAuthBaseURL = oldOAuthURL
		oneDriveGraphBaseURL = oldGraphURL
	}()

	createdFolder := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{AccessToken: "access-token", RefreshToken: "refresh-token"})
		case r.Method == http.MethodGet && r.URL.Path == "/me/drive/root:/singbox-panel-backups:":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/me/drive/root/children":
			createdFolder = true
			http.Error(w, "must not create folder on read-only status", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL
	oneDriveGraphBaseURL = server.URL

	a := &App{cfg: config.PanelConfig{JWTSecret: "panel-secret"}, db: testDB(t)}
	if err := a.saveOneDriveSettings(oneDriveSettings{RefreshToken: "refresh-token", AutoSync: true}); err != nil {
		t.Fatal(err)
	}
	// Hold global maintenance lock to prove oneDriveStatus is not blocked with 409.
	a.selfUpdating.Lock()
	defer a.selfUpdating.Unlock()

	router := gin.New()
	router.GET("/onedrive", a.oneDriveStatus)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/onedrive", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if createdFolder {
		t.Fatal("read-only status query created remote backup folder")
	}
}

func TestValidateOneDriveUploadURLAcceptsPersonalAndSovereignDomains(t *testing.T) {
	accepted := []string{
		"https://my.microsoftpersonalcontent.com/_api/v2.0/drives/b!abc/items/01ABC/uploadSession?guid=%271234%27&overwrite=True&tempauth=v1.token",
		"https://sn3302.up.1drv.com/up/fe6987415ace7X4e1eF866337",
		"https://public.dm.files.1drv.com/session",
		"https://contoso-my.sharepoint.com/_api/v2.0/drives/123/items/456/uploadSession",
		"https://contoso-my.sharepoint.cn/_api/v2.0/drives/123/items/456/uploadSession",
		"https://contoso-my.sharepoint.us/_api/v2.0/drives/123/items/456/uploadSession",
		"https://onedrive.cloud.microsoft/_api/v2.0/drives/123/items/456/uploadSession",
		"https://eastasia1-mediap.svc.ms/uploadSession",
		"https://storage.live.com/uploadSession",
		"https://account.blob.core.windows.net/container/blob?sig=abc",
	}
	for _, raw := range accepted {
		got, err := validateOneDriveUploadURL(raw)
		if err != nil {
			t.Fatalf("validateOneDriveUploadURL(%q) returned unexpected error: %v", raw, err)
		}
		if got != raw {
			t.Fatalf("validateOneDriveUploadURL(%q) altered URL to %q", raw, got)
		}
	}

	rejected := []struct {
		raw        string
		wantSubstr string
		forbid     string
	}{
		{raw: "http://my.microsoftpersonalcontent.com/upload", wantSubstr: "HTTPS"},
		{raw: "https://user:pass@my.microsoftpersonalcontent.com/upload", wantSubstr: "用户信息"},
		{raw: "https://my.microsoftpersonalcontent.com/upload#frag", wantSubstr: "片段"},
		{raw: "https://169.254.169.254/upload", wantSubstr: "IP"},
		{raw: "https://evil-microsoftpersonalcontent.com/upload?tempauth=secret-token", wantSubstr: "evil-microsoftpersonalcontent.com", forbid: "secret-token"},
		{raw: "https://my.microsoftpersonalcontent.com.evil.com/upload?tempauth=secret-token", wantSubstr: "my.microsoftpersonalcontent.com.evil.com", forbid: "secret-token"},
	}
	for _, tc := range rejected {
		_, err := validateOneDriveUploadURL(tc.raw)
		if err == nil {
			t.Fatalf("validateOneDriveUploadURL(%q) unexpectedly succeeded", tc.raw)
		}
		if !strings.Contains(err.Error(), tc.wantSubstr) {
			t.Fatalf("validateOneDriveUploadURL(%q) error = %q, want substring %q", tc.raw, err.Error(), tc.wantSubstr)
		}
		if tc.forbid != "" && strings.Contains(err.Error(), tc.forbid) {
			t.Fatalf("validateOneDriveUploadURL(%q) leaked %q in error %q", tc.raw, tc.forbid, err.Error())
		}
	}
}

func TestOneDriveRestoreFollowsRedirectAndMigratesV43BackupWithCursors(t *testing.T) {
	oldOAuthURL, oldGraphURL := oneDriveOAuthBaseURL, oneDriveGraphBaseURL
	defer func() {
		oneDriveOAuthBaseURL = oldOAuthURL
		oneDriveGraphBaseURL = oldGraphURL
	}()

	// Build a schema-v43 (v1.0.17) backup archive with pre-v45 traffic_report_cursors
	// (no updated_at column) and real backup.json metadata.
	srcDir := t.TempDir()
	srcDBPath := filepath.Join(srcDir, "singbox-panel.db")
	srcDB := testDBAt(t, srcDBPath)
	if err := srcDB.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	for _, m := range applicationMigrations {
		if m.version > 43 {
			continue
		}
		if err := srcDB.Create(&model.SchemaMigration{Version: m.version, Name: m.name, AppliedAt: time.Now()}).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Recreate traffic_report_cursors in its v1.0.17 shape (without updated_at).
	if err := srcDB.Exec(`DROP TABLE IF EXISTS traffic_report_cursors`).Error; err != nil {
		t.Fatal(err)
	}
	if err := srcDB.Exec(`CREATE TABLE traffic_report_cursors (server_id integer, session text, sequence integer NOT NULL, PRIMARY KEY (server_id, session))`).Error; err != nil {
		t.Fatal(err)
	}
	if err := srcDB.Exec(`INSERT INTO traffic_report_cursors (server_id, session, sequence) VALUES (1, 'sess-v1017', 42)`).Error; err != nil {
		t.Fatal(err)
	}
	srv := model.Server{Name: "from-v1017", AgentToken: "agent-v1017"}
	if err := srcDB.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	adminHash, err := hashPassword("v1017-admin-pass")
	if err != nil {
		t.Fatal(err)
	}
	admin := model.User{
		Email: "admin", Password: adminHash, Role: model.RoleAdmin,
		Enabled: true, SubToken: "sub-v1017", ProxyToken: "proxy-v1017",
		ServerIDs: []uint{srv.ID},
	}
	if err := srcDB.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	srcApp := &App{
		cfg:     config.PanelConfig{JWTSecret: testRestoredJWTSecret, Database: config.DatabaseConfig{Driver: "sqlite", DSN: srcDBPath}},
		db:      srcDB,
		version: "v1.0.17",
	}
	archivePath, _, cleanup, err := srcApp.createBackupArchive()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	archiveBytes, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if sqlDB, err := srcDB.DB(); err == nil {
		_ = sqlDB.Close()
	}

	downloadServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("redirected download request leaked Authorization header")
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(archiveBytes)))
		_, _ = w.Write(archiveBytes)
	}))
	defer downloadServer.Close()
	redirectBase := strings.Replace(downloadServer.URL, "http://127.0.0.1:", "http://localhost:", 1)
	originalTrust := trustedOneDriveDownload
	trustedOneDriveDownload = func(u *url.URL) bool { return u.Scheme+"://"+u.Host == redirectBase }
	t.Cleanup(func() { trustedOneDriveDownload = originalTrust })

	graphServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{AccessToken: "access-token", RefreshToken: "refresh-token"})
		case "/me/drive/root:/singbox-panel-backups:":
			_ = json.NewEncoder(w).Encode(oneDriveFile{ID: "folder-id", Name: oneDriveBackupFolder, Folder: &struct{}{}})
		case "/me/drive/items/folder-id/children":
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []map[string]any{{
				"id": "backup-id", "name": oneDriveBackupName, "size": len(archiveBytes), "file": map[string]any{},
			}}})
		case "/me/drive/items/backup-id/content":
			http.Redirect(w, r, redirectBase+"/download?tempauth=1", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer graphServer.Close()
	oneDriveOAuthBaseURL = graphServer.URL
	oneDriveGraphBaseURL = graphServer.URL

	liveDir := t.TempDir()
	liveDBPath := filepath.Join(liveDir, "singbox-panel.db")
	liveDB := testDBAt(t, liveDBPath)
	a := &App{
		cfg: config.PanelConfig{JWTSecret: testLiveJWTSecret, Database: config.DatabaseConfig{Driver: "sqlite", DSN: liveDBPath}},
		db:  liveDB,
	}
	if err := a.saveOneDriveSettings(oneDriveSettings{RefreshToken: "refresh-token", AutoSync: true}); err != nil {
		t.Fatal(err)
	}

	origRestart := scheduleRestartFn
	scheduleRestartFn = func() {}
	t.Cleanup(func() { scheduleRestartFn = origRestart })

	router := gin.New()
	router.POST("/onedrive/backups/:id/restore", a.restoreOneDriveBackup)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/onedrive/backups/backup-id/restore", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("restoreOneDriveBackup status = %d body = %s", rec.Code, rec.Body.String())
	}

	restored := testDBAt(t, liveDBPath)
	var cursor model.TrafficReportCursor
	if err := restored.Where("server_id = ? AND session = ?", 1, "sess-v1017").First(&cursor).Error; err != nil {
		t.Fatalf("restored cursor query failed: %v", err)
	}
	if cursor.Sequence != 42 || cursor.UpdatedAt.IsZero() {
		t.Fatalf("restored cursor = %+v, want sequence=42 with backfilled updated_at", cursor)
	}
}

func TestOneDriveInitialAutoSyncSkipsOverwriteWhenRemoteBackupExists(t *testing.T) {
	oldOAuthURL, oldGraphURL := oneDriveOAuthBaseURL, oneDriveGraphBaseURL
	defer func() {
		oneDriveOAuthBaseURL = oldOAuthURL
		oneDriveGraphBaseURL = oldGraphURL
	}()

	uploadAttempted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{AccessToken: "access-token", RefreshToken: "refresh-token"})
		case r.URL.Path == "/me/drive/root:/singbox-panel-backups:":
			_ = json.NewEncoder(w).Encode(oneDriveFile{ID: "folder-id", Name: oneDriveBackupFolder, Folder: &struct{}{}})
		case r.URL.Path == "/me/drive/items/folder-id/children":
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []map[string]any{{
				"id": "existing-backup", "name": oneDriveBackupName, "size": 1024, "file": map[string]any{},
			}}})
		case strings.Contains(r.URL.Path, "createUploadSession") || r.URL.Path == "/upload":
			uploadAttempted = true
			http.Error(w, "must not overwrite existing backup on initial auto-sync", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL
	oneDriveGraphBaseURL = server.URL

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "singbox-panel.db")
	a := &App{
		cfg: config.PanelConfig{
			JWTSecret: testLiveJWTSecret,
			Database:  config.DatabaseConfig{Driver: "sqlite", DSN: dbPath},
		},
		db: testDBAt(t, dbPath),
	}
	if err := a.saveOneDriveSettings(oneDriveSettings{RefreshToken: "refresh-token", AutoSync: true}); err != nil {
		t.Fatal(err)
	}

	a.runOneDriveSchedulerTick(context.Background(), time.Now())
	if uploadAttempted {
		t.Fatal("initial auto-sync attempted to overwrite existing remote backup")
	}
	settings, err := a.loadOneDriveSettings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.AutoSync {
		t.Fatalf("AutoSync = %v, want false when remote backup already exists on fresh host", settings.AutoSync)
	}
	if settings.LastSyncAt != nil {
		t.Fatalf("LastSyncAt = %v, want nil", settings.LastSyncAt)
	}
}

func TestOneDriveInitialAutoSyncUploadsWhenRemoteFolderEmpty(t *testing.T) {
	oldOAuthURL, oldGraphURL := oneDriveOAuthBaseURL, oneDriveGraphBaseURL
	defer func() {
		oneDriveOAuthBaseURL = oldOAuthURL
		oneDriveGraphBaseURL = oldGraphURL
	}()

	uploaded := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{AccessToken: "access-token", RefreshToken: "refresh-token"})
		case r.Method == http.MethodGet && r.URL.Path == "/me/drive/root:/singbox-panel-backups:":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/me/drive/root/children":
			_ = json.NewEncoder(w).Encode(oneDriveFile{ID: "folder-id", Name: oneDriveBackupFolder, Folder: &struct{}{}})
		case r.URL.Path == "/me/drive/items/folder-id:/singbox-panel-backup.tar.gz:/createUploadSession":
			_ = json.NewEncoder(w).Encode(map[string]string{"uploadUrl": serverURL(r) + "/upload"})
		case r.URL.Path == "/upload":
			_, _ = io.Copy(io.Discard, r.Body)
			uploaded = true
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"backup-id"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL
	oneDriveGraphBaseURL = server.URL

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "singbox-panel.db")
	a := &App{
		cfg: config.PanelConfig{
			JWTSecret: testLiveJWTSecret,
			Database:  config.DatabaseConfig{Driver: "sqlite", DSN: dbPath},
		},
		db: testDBAt(t, dbPath),
	}
	if err := a.saveOneDriveSettings(oneDriveSettings{RefreshToken: "refresh-token", AutoSync: true}); err != nil {
		t.Fatal(err)
	}

	a.runOneDriveSchedulerTick(context.Background(), time.Now())
	if !uploaded {
		t.Fatal("initial auto-sync did not upload when remote backup folder was empty")
	}
	settings, err := a.loadOneDriveSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !settings.AutoSync || settings.LastSyncAt == nil {
		t.Fatalf("settings after initial upload = %#v", settings)
	}
}

func TestOneDriveStreamingHTTPClientReusesSharedTransport(t *testing.T) {
	c1 := oneDriveStreamingHTTPClient()
	c2 := oneDriveStreamingHTTPClient()
	if c1 == nil || c2 == nil {
		t.Fatal("oneDriveStreamingHTTPClient returned nil")
	}
	if c1.Timeout != oneDriveStreamTimeout || c2.Timeout != oneDriveStreamTimeout {
		t.Fatalf("Timeout = %v / %v, want %v", c1.Timeout, c2.Timeout, oneDriveStreamTimeout)
	}
	t1, ok1 := c1.Transport.(*http.Transport)
	t2, ok2 := c2.Transport.(*http.Transport)
	if !ok1 || !ok2 || t1 == nil || t2 == nil {
		t.Fatalf("expected *http.Transport, got %T and %T", c1.Transport, c2.Transport)
	}
	if t1 != t2 {
		t.Fatal("oneDriveStreamingHTTPClient allocated a new *http.Transport per call instead of reusing shared pool")
	}
	if t1 == http.DefaultTransport {
		t.Fatal("shared OneDrive streaming transport must not mutate http.DefaultTransport")
	}
	if t1.ResponseHeaderTimeout != 30*time.Second {
		t.Fatalf("ResponseHeaderTimeout = %v, want 30s", t1.ResponseHeaderTimeout)
	}
	if t1.MaxIdleConns <= 0 || t1.MaxIdleConnsPerHost <= 0 || t1.IdleConnTimeout <= 0 {
		t.Fatalf("idle pool limits must be bounded: MaxIdleConns=%d MaxIdleConnsPerHost=%d IdleConnTimeout=%v",
			t1.MaxIdleConns, t1.MaxIdleConnsPerHost, t1.IdleConnTimeout)
	}
}

func TestOneDriveAccessTokenCachingAndTransientPollPreservesSession(t *testing.T) {
	oldOAuthURL := oneDriveOAuthBaseURL
	defer func() { oneDriveOAuthBaseURL = oldOAuthURL }()

	tokenCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseForm()
		if r.Form.Get("grant_type") == "urn:ietf:params:oauth:grant-type:device_code" {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("temporary outage"))
			return
		}
		tokenCalls++
		_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{
			AccessToken:  "cached-access-token",
			RefreshToken: "ref-1",
			ExpiresIn:    3600,
		})
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL

	db := testDB(t)
	a := &App{
		cfg:             config.PanelConfig{JWTSecret: "panel-secret-0123456789abcdef0123"},
		db:              db,
		oneDrivePending: map[string]oneDriveDeviceSession{"sess-1": {ClientID: oneDriveOAuthClientID, DeviceCode: "dc", IntervalSeconds: 5, ExpiresAt: time.Now().Add(5 * time.Minute)}},
	}
	if err := a.saveOneDriveSettings(oneDriveSettings{ClientID: oneDriveOAuthClientID, RefreshToken: "ref-1", AutoSync: true}); err != nil {
		t.Fatal(err)
	}

	tok1, err := a.accessTokenOneDriveContext(context.Background())
	if err != nil || tok1 != "cached-access-token" {
		t.Fatalf("first access token = %q, err=%v", tok1, err)
	}
	tok2, err := a.accessTokenOneDriveContext(context.Background())
	if err != nil || tok2 != "cached-access-token" {
		t.Fatalf("second access token = %q, err=%v", tok2, err)
	}
	if tokenCalls != 1 {
		t.Fatalf("expected cached token reuse (1 OAuth call), got %d", tokenCalls)
	}

	// Transient 503 during device-code poll must NOT delete the pending session.
	router := testMaintenanceRouter(a)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/onedrive/auth/sess-1/poll", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("transient poll status = %d, want 502", rec.Code)
	}
	a.oneDriveMu.Lock()
	_, stillPresent := a.oneDrivePending["sess-1"]
	a.oneDriveMu.Unlock()
	if !stillPresent {
		t.Fatal("transient 503 poll deleted pending device-code session")
	}

	// allowAutomaticInitialOneDriveSync failure must record backoff state.
	oldGraphURL := oneDriveGraphBaseURL
	oneDriveGraphBaseURL = server.URL // /me/drive/root returns 500 or 404? Wait: server returns 404 -> let's use failing server!
	failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer failServer.Close()
	oneDriveGraphBaseURL = failServer.URL
	defer func() { oneDriveGraphBaseURL = oldGraphURL }()

	if a.allowAutomaticInitialOneDriveSync(context.Background()) {
		t.Fatal("expected false on OneDrive API failure")
	}
	settings, err := a.loadOneDriveSettings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.FailedAttempts == 0 || settings.LastAttemptAt == nil {
		t.Fatalf("expected initial sync failure to record backoff, got %+v", settings)
	}
}
