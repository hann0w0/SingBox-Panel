package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/config"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func TestRestoreReencryptsOneDriveSettingsForRuntimeKey(t *testing.T) {
	for _, tc := range []struct {
		name        string
		archived    oneDriveSettings
		current     oneDriveSettings
		badArchive  bool
		missingKey  bool
		wantWarning bool
	}{
		{name: "archive authorization", archived: oneDriveSettings{RefreshToken: "archive-token", LegacyPassphrase: "archive-backup-passphrase", AutoSync: true}},
		{name: "archive passphrase only", archived: oneDriveSettings{LegacyPassphrase: "archive-backup-passphrase"}},
		{name: "current authorization wins", archived: oneDriveSettings{RefreshToken: "archive-token"}, current: oneDriveSettings{RefreshToken: "current-token", AutoSync: true}},
		{name: "missing archived key", archived: oneDriveSettings{RefreshToken: "archive-token"}, missingKey: true, wantWarning: true},
		{name: "corrupt cloud settings", badArchive: true, wantWarning: true},
		{name: "current authorization replaces corrupt archive", badArchive: true, current: oneDriveSettings{RefreshToken: "current-token", AutoSync: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("JWT_SECRET", testLiveJWTSecret)
			t.Setenv("SINGBOX_PANEL_JWT_SECRET", "")
			dbPath := filepath.Join(t.TempDir(), "singbox-panel.db")
			cfg := config.PanelConfig{JWTSecret: testLiveJWTSecret, Database: config.DatabaseConfig{Driver: "sqlite", DSN: dbPath}}
			a := &App{cfg: cfg, db: testDBAt(t, dbPath), version: "v1.0.8"}
			if err := a.saveOneDriveSettings(tc.current); err != nil {
				t.Fatal(err)
			}
			importedKey := testRestoredJWTSecret
			if tc.missingKey {
				importedKey = ""
			}
			archive := makeBackupArchive(t, importedKey, func(db *gorm.DB) {
				source := &App{cfg: config.PanelConfig{JWTSecret: testRestoredJWTSecret}, db: db}
				if err := source.saveOneDriveSettings(tc.archived); err != nil {
					t.Fatal(err)
				}
				if tc.badArchive {
					if err := db.Save(&model.Setting{Key: oneDriveSettingKey, Value: "{invalid"}).Error; err != nil {
						t.Fatal(err)
					}
				}
			})
			response := uploadRestore(t, a, archive)
			if response.Code != http.StatusOK {
				t.Fatalf("restore status %d: %s", response.Code, response.Body.String())
			}
			restored := &App{cfg: cfg, db: testDBAt(t, dbPath)}
			got, err := restored.loadOneDriveSettings()
			if err != nil {
				t.Fatalf("restored cloud settings are unreadable: %v", err)
			}
			want := tc.archived
			if tc.current.RefreshToken != "" {
				want = tc.current
			} else if tc.wantWarning {
				want = defaultOneDriveSettings()
			}
			if got.RefreshToken != want.RefreshToken || got.LegacyPassphrase != want.LegacyPassphrase || got.AutoSync != want.AutoSync {
				t.Fatal("restored cloud settings do not match the selected authorization")
			}
			if hasWarning := strings.Contains(response.Header().Get("X-Restore-Warning"), "OneDrive"); hasWarning != tc.wantWarning {
				t.Fatalf("cloud recovery warning=%t, want %t", hasWarning, tc.wantWarning)
			}
			var row model.Setting
			if err := restored.db.First(&row, "key = ?", oneDriveSettingKey).Error; err != nil {
				t.Fatal(err)
			}
			var stored oneDriveStoredSettings
			if err := json.Unmarshal([]byte(row.Value), &stored); err != nil {
				t.Fatal(err)
			}
			for _, value := range []string{stored.EncryptedRefresh, stored.EncryptedPassphrase} {
				if value != "" && !strings.HasPrefix(value, "v2:") {
					t.Fatal("restored cloud secret was not encrypted with v2")
				}
			}
			if err := restored.mutateOneDriveSettings(func(settings *oneDriveSettings) error {
				settings.RefreshToken = "new-device-code-token"
				return nil
			}); err != nil {
				t.Fatalf("subsequent authorization cannot be saved: %v", err)
			}
		})
	}
}

func TestOneDriveRestoreLeavesLiveAutoSyncUntouchedOnFailureAndRearmsOnSuccess(t *testing.T) {
	oldOAuthURL, oldGraphURL := oneDriveOAuthBaseURL, oneDriveGraphBaseURL
	t.Cleanup(func() {
		oneDriveOAuthBaseURL = oldOAuthURL
		oneDriveGraphBaseURL = oldGraphURL
	})

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "singbox-panel.db")
	live := testDBAt(t, dbPath)
	validArchive := makeBackupArchive(t, testRestoredJWTSecret, func(db *gorm.DB) {
		if err := db.Create(&model.Server{Name: "restored-node", AgentToken: "restored-agent"}).Error; err != nil {
			t.Fatal(err)
		}
	})
	corruptArchive := []byte("not-a-valid-tar-gz-archive")
	servedPayload := corruptArchive

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(oneDriveTokenResponse{AccessToken: "access-token", RefreshToken: "recovery-refresh"})
		case "/me/drive/root:/singbox-panel-backups:":
			_ = json.NewEncoder(w).Encode(oneDriveFile{ID: "folder-id", Name: oneDriveBackupFolder, Folder: &struct{}{}})
		case "/me/drive/items/folder-id/children":
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []map[string]any{{
				"id": "backup-id", "name": oneDriveBackupName, "size": len(servedPayload), "file": map[string]any{},
			}}})
		case "/me/drive/items/backup-id/content":
			w.Header().Set("Content-Length", strconv.Itoa(len(servedPayload)))
			_, _ = w.Write(servedPayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oneDriveOAuthBaseURL = server.URL
	oneDriveGraphBaseURL = server.URL

	t.Setenv("JWT_SECRET", testLiveJWTSecret)
	t.Setenv("SINGBOX_PANEL_JWT_SECRET", "")
	a := &App{
		cfg: config.PanelConfig{JWTSecret: testLiveJWTSecret, Database: config.DatabaseConfig{Driver: "sqlite", DSN: dbPath}},
		db:  live,
	}
	if err := a.saveOneDriveSettings(oneDriveSettings{RefreshToken: "initial-refresh", AutoSync: false, LastSyncAt: nil}); err != nil {
		t.Fatal(err)
	}

	origRestart := scheduleRestartFn
	scheduleRestartFn = func() {}
	t.Cleanup(func() { scheduleRestartFn = origRestart })

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/onedrive/backups/:id/restore", a.restoreOneDriveBackup)

	// 1. Corrupt archive fails validation: live DB AutoSync & LastSyncAt MUST stay untouched.
	badResp := httptest.NewRecorder()
	router.ServeHTTP(badResp, httptest.NewRequest(http.MethodPost, "/onedrive/backups/backup-id/restore", nil))
	if badResp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on corrupt OneDrive backup, got %d %s", badResp.Code, badResp.Body.String())
	}
	liveAfterFailure, err := a.loadOneDriveSettings()
	if err != nil {
		t.Fatal(err)
	}
	if liveAfterFailure.AutoSync || liveAfterFailure.LastSyncAt != nil || liveAfterFailure.LastBackupName != "" {
		t.Fatalf("failed restore mutated live AutoSync settings: %+v", liveAfterFailure)
	}

	// 2. Valid archive passes validation: staged DB gets AutoSync=true, LastSyncAt!=nil,
	// and preserves the recovery host's OneDrive refresh token.
	servedPayload = validArchive
	okResp := httptest.NewRecorder()
	router.ServeHTTP(okResp, httptest.NewRequest(http.MethodPost, "/onedrive/backups/backup-id/restore", nil))
	if okResp.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid OneDrive backup, got %d %s", okResp.Code, okResp.Body.String())
	}
	restoredApp := &App{
		cfg: config.PanelConfig{JWTSecret: testLiveJWTSecret, Database: config.DatabaseConfig{Driver: "sqlite", DSN: dbPath}},
		db:  testDBAt(t, dbPath),
	}
	restoredSettings, err := restoredApp.loadOneDriveSettings()
	if err != nil {
		t.Fatalf("load restored OneDrive settings: %v", err)
	}
	if !restoredSettings.AutoSync || restoredSettings.LastSyncAt == nil || restoredSettings.LastBackupName != oneDriveBackupName {
		t.Fatalf("restored DB did not re-arm AutoSync/LastSyncAt/LastBackupName: %+v", restoredSettings)
	}
	if restoredSettings.RefreshToken != "recovery-refresh" {
		t.Fatalf("restored DB lost recovery host refresh token: %q", restoredSettings.RefreshToken)
	}
}
