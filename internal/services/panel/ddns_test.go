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
	app.ddnsHTTPClient = cfMock.Client()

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
	if warn, err := app.reencryptDDNSProviders(app.db, app.cfg.JWTSecret, newSecret); err != nil || warn != "" {
		t.Fatalf("reencrypt: warn=%q err=%v", warn, err)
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

func TestDDNSIPv6OnlyMissingIPv6ReturnsErrorAndBlocksSecretExfil(t *testing.T) {
	app, r := newNotificationTestApp(t)
	r.PUT("/ddns/providers/:id", app.updateDDNSProvider)
	r.POST("/ddns/providers/test", app.testDDNSProviderPayload)

	sealed, err := app.encryptDDNSCredentials(ddns.Credentials{APIToken: "secret-cf-token"})
	if err != nil {
		t.Fatal(err)
	}
	prov := model.DDNSProvider{Name: "CF", Type: ddns.ProviderCloudflare, CredentialsEnc: sealed, DefaultZone: "example.com"}
	if err := app.db.Create(&prov).Error; err != nil {
		t.Fatal(err)
	}
	// Server has only IPv4, no IPv6.
	srv := model.Server{Name: "V4Only", AgentToken: "tok-v4only", PublicIP: "198.51.100.10"}
	if err := app.db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	recV6, err := app.createDDNSRecordInternal(ddnsRecordPayload{
		ServerID: srv.ID, ProviderID: prov.ID, Zone: "example.com", Domain: "v6only.example.com",
		RecordMode: ddns.RecordModeIPv6,
	})
	if err != nil {
		t.Fatal(err)
	}
	gotRec, syncErr := app.syncDDNSRecord(context.Background(), recV6.ID, true)
	if syncErr == nil || !strings.Contains(syncErr.Error(), "IPv6") || gotRec.Status != ddns.StatusPending {
		t.Fatalf("expected IPv6 missing error + pending status, got rec=%+v err=%v", gotRec, syncErr)
	}

	// Updating provider endpoint without re-entering secret must be rejected (prevents secret exfiltration).
	updReq := httptest.NewRequest(http.MethodPut, "/ddns/providers/1", strings.NewReader(`{"name":"CF","type":"cloudflare","credentials":{"endpoint":"https://evil.example"}}`))
	updReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, updReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when changing endpoint without secret, got %d: %s", rec.Code, rec.Body.String())
	}

	// SSRF to loopback must be rejected when ddnsHTTPClient is nil (production mode).
	ssrfReq := httptest.NewRequest(http.MethodPost, "/ddns/providers/test", strings.NewReader(`{"type":"cloudflare","credentials":{"api_token":"tok","endpoint":"https://127.0.0.1:8080"}}`))
	ssrfReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, ssrfReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for loopback endpoint SSRF, got %d: %s", rec.Code, rec.Body.String())
	}
}
