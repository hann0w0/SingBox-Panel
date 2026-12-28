package panel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hann0w0/singbox-panel/internal/domain/ddns"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func TestDDNSSyncDualAndSeparateV4V6AndAddressLink(t *testing.T) {
	app, _ := newNotificationTestApp(t)

	upserted := map[string]string{}
	cfMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/zones") && !strings.Contains(r.URL.Path, "/dns_records"):
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []map[string]any{{"id": "z1", "name": "example.com"}}})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/dns_records"):
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []any{}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/dns_records"):
			var body struct {
				Type    string `json:"type"`
				Name    string `json:"name"`
				Content string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			upserted[body.Type+":"+body.Name] = body.Content
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": "id-" + body.Type}})
		}
	}))
	defer cfMock.Close()

	sealed, err := app.encryptDDNSCredentials(ddns.Credentials{APIToken: "tok-1234", Endpoint: cfMock.URL})
	if err != nil {
		t.Fatal(err)
	}
	prov := model.DDNSProvider{Name: "CF-Main", Type: ddns.ProviderCloudflare, CredentialsEnc: sealed, DefaultZone: "example.com", IsDefault: true}
	if err := app.db.Create(&prov).Error; err != nil {
		t.Fatal(err)
	}
	srv := model.Server{Name: "JP-01", AgentToken: "tok-jp1", PublicIP: "198.51.100.24", PublicIPv6: "2001:db8::24"}
	if err := app.db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}

	syncTrue := true
	syncFalse := false
	// Separate v4 and v6 domains on the same server.
	recV4, err := app.createDDNSRecordInternal(ddnsRecordPayload{
		ServerID: srv.ID, ProviderID: prov.ID, Zone: "example.com", Domain: "v4.jp.example.com",
		RecordMode: ddns.RecordModeIPv4, SyncServerAddress: &syncTrue,
	})
	if err != nil {
		t.Fatal(err)
	}
	recV6, err := app.createDDNSRecordInternal(ddnsRecordPayload{
		ServerID: srv.ID, ProviderID: prov.ID, Zone: "example.com", Domain: "v6.jp.example.com",
		RecordMode: ddns.RecordModeIPv6, SyncServerAddress: &syncFalse,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := app.syncDDNSRecord(context.Background(), recV4.ID, true); err != nil {
		t.Fatalf("sync v4: %v", err)
	}
	if _, err := app.syncDDNSRecord(context.Background(), recV6.ID, true); err != nil {
		t.Fatalf("sync v6: %v", err)
	}

	if upserted["A:v4.jp.example.com"] != "198.51.100.24" {
		t.Fatalf("unexpected v4 upsert: %+v", upserted)
	}
	if upserted["AAAA:v6.jp.example.com"] != "2001:db8::24" {
		t.Fatalf("unexpected v6 upsert: %+v", upserted)
	}

	var updatedSrv model.Server
	if err := app.db.First(&updatedSrv, srv.ID).Error; err != nil {
		t.Fatal(err)
	}
	if updatedSrv.Address != "v4.jp.example.com" {
		t.Fatalf("server.Address = %q, want v4.jp.example.com", updatedSrv.Address)
	}

	// Re-encrypt under a new secret and verify decryption succeeds.
	newSecret := "rotated-jwt-secret-0123456789abcdef"
	if err := app.reencryptDDNSProviders(app.db, app.cfg.JWTSecret, newSecret); err != nil {
		t.Fatalf("reencrypt: %v", err)
	}
	app.cfg.JWTSecret = newSecret
	var reloaded model.DDNSProvider
	if err := app.db.First(&reloaded, prov.ID).Error; err != nil {
		t.Fatal(err)
	}
	creds, err := app.decryptDDNSCredentials(reloaded.CredentialsEnc)
	if err != nil || creds.APIToken != "tok-1234" {
		t.Fatalf("decrypt after rotate = %+v, err=%v", creds, err)
	}
}
