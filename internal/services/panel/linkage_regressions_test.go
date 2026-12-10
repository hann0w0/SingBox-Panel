package panel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func doTestJSON(t *testing.T, router *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestOutboundDetourRenameCascadesAndDeleteBlocks(t *testing.T) {
	db := testDB(t)
	app := &App{db: db, orch: NewOrchestrator(db, NewHub(db))}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.PUT("/servers/:id/outbounds/:outboundID", app.updateOutbound)
	router.DELETE("/servers/:id/outbounds/:outboundID", app.deleteOutbound)

	srv := model.Server{Name: "node-detour", Address: "1.2.3.4", AgentToken: "tok-detour", ConfigMode: model.ConfigModeManaged}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	base := model.Outbound{
		ServerID: srv.ID,
		Tag:      "hk-exit",
		Type:     "socks",
		Settings: model.JSONText(`{"server":"10.0.0.1","server_port":1080}`),
	}
	if err := db.Create(&base).Error; err != nil {
		t.Fatal(err)
	}
	chained := model.Outbound{
		ServerID: srv.ID,
		Tag:      "us-via-hk",
		Type:     "socks",
		Settings: model.JSONText(`{"server":"10.0.0.2","server_port":1080,"detour":"hk-exit"}`),
	}
	if err := db.Create(&chained).Error; err != nil {
		t.Fatal(err)
	}
	ib := model.Inbound{
		ServerID:   srv.ID,
		Tag:        "stls-in",
		Type:       model.InboundShadowTLS,
		ListenPort: 8443,
		Enabled:    true,
		Settings:   model.JSONText(`{"shadowtls_version":3,"shadowtls_handshake":"example.com","shadowtls_handshake_port":443,"raw":{"handshake":{"server":"example.com","server_port":443,"detour":"hk-exit"}}}`),
	}
	if err := db.Create(&ib).Error; err != nil {
		t.Fatal(err)
	}

	// Deleting base while referenced by detour must return 409 Conflict.
	rec := doTestJSON(t, router, http.MethodDelete, fmt.Sprintf("/servers/%d/outbounds/%d", srv.ID, base.ID), nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting outbound referenced by detour, got %d: %s", rec.Code, rec.Body.String())
	}

	// Renaming base must cascade into both chained outbound detour and inbound handshake.detour.
	rec = doTestJSON(t, router, http.MethodPut, fmt.Sprintf("/servers/%d/outbounds/%d", srv.ID, base.ID), map[string]any{
		"tag":      "hk-exit-v2",
		"type":     "socks",
		"settings": map[string]any{"server": "10.0.0.1", "server_port": 1080},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 renaming outbound, got %d: %s", rec.Code, rec.Body.String())
	}

	var updatedChained model.Outbound
	if err := db.First(&updatedChained, chained.ID).Error; err != nil {
		t.Fatal(err)
	}
	var chainedSettings map[string]any
	if err := json.Unmarshal(updatedChained.Settings, &chainedSettings); err != nil {
		t.Fatal(err)
	}
	if chainedSettings["detour"] != "hk-exit-v2" {
		t.Fatalf("expected chained outbound detour to cascade to hk-exit-v2, got %v", chainedSettings["detour"])
	}

	var updatedInbound model.Inbound
	if err := db.First(&updatedInbound, ib.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !jsonHasKeyValue(updatedInbound.Settings, "detour", "hk-exit-v2") {
		t.Fatalf("expected inbound handshake detour to cascade to hk-exit-v2, got %s", string(updatedInbound.Settings))
	}

	// After clearing both detours, deletion should succeed.
	if err := db.Model(&chained).Update("settings", model.JSONText(`{"server":"10.0.0.2","server_port":1080}`)).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&ib).Update("settings", model.JSONText(`{"shadowtls_version":3,"shadowtls_handshake":"example.com","shadowtls_handshake_port":443}`)).Error; err != nil {
		t.Fatal(err)
	}
	rec = doTestJSON(t, router, http.MethodDelete, fmt.Sprintf("/servers/%d/outbounds/%d", srv.ID, base.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting unreferenced outbound, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestSharedRuleSetEditAndDeleteTrackConfigRevision(t *testing.T) {
	db := testDB(t)
	app := &App{db: db, orch: NewOrchestrator(db, NewHub(db))}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.PUT("/rulesets/:rulesetID", app.updateSharedRuleSet)
	router.DELETE("/rulesets/:rulesetID", app.deleteSharedRuleSet)

	srv := model.Server{
		Name:                  "offline-node",
		Address:               "1.2.3.4",
		AgentToken:            "tok-rs",
		ConfigMode:            model.ConfigModeManaged,
		ConfigRevision:        2,
		ConfigAppliedRevision: 2,
	}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	rs := model.RuleSet{
		Tag:    "geoip-cn",
		Type:   "remote",
		Format: "binary",
		URL:    "https://example.com/geoip-cn.srs",
	}
	if err := db.Create(&rs).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ServerRuleSet{ServerID: srv.ID, RuleSetID: rs.ID}).Error; err != nil {
		t.Fatal(err)
	}

	rec := doTestJSON(t, router, http.MethodPut, fmt.Sprintf("/rulesets/%d", rs.ID), map[string]any{
		"tag":    "geoip-cn",
		"type":   "remote",
		"format": "binary",
		"url":    "https://example.com/geoip-cn-v2.srs",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 updating shared ruleset, got %d: %s", rec.Code, rec.Body.String())
	}
	var updated model.Server
	if err := db.First(&updated, srv.ID).Error; err != nil {
		t.Fatal(err)
	}
	if updated.ConfigRevision <= updated.ConfigAppliedRevision {
		t.Fatalf("expected config_revision (%d) > config_applied_revision (%d) after updating shared ruleset on offline server", updated.ConfigRevision, updated.ConfigAppliedRevision)
	}

	// Simulate applied, then delete shared ruleset and verify revision bumps again.
	if err := db.Model(&updated).Update("config_applied_revision", updated.ConfigRevision).Error; err != nil {
		t.Fatal(err)
	}
	rec = doTestJSON(t, router, http.MethodDelete, fmt.Sprintf("/rulesets/%d", rs.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting shared ruleset, got %d: %s", rec.Code, rec.Body.String())
	}
	if err := db.First(&updated, srv.ID).Error; err != nil {
		t.Fatal(err)
	}
	if updated.ConfigRevision <= updated.ConfigAppliedRevision {
		t.Fatalf("expected config_revision (%d) > config_applied_revision (%d) after deleting shared ruleset on offline server", updated.ConfigRevision, updated.ConfigAppliedRevision)
	}
}

func TestSubscriptionRemovalSnapshotsOutboundAndNotifiesConsumer(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "consumer", Address: "1.2.3.4", AgentToken: "tok-sub", ConfigMode: model.ConfigModeManaged}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	sub := model.CustomNodeSubscription{
		Name: "provider",
		URL:  "https://example.com/sub",
	}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatal(err)
	}
	// Node has been updated on a previous sync to port 4444, while outbound still holds old creation-time port 1080 + local detour.
	node := model.CustomNode{
		Name:            "HK-1",
		SourceName:      "HK-1",
		Link:            "socks5://user:pass@new.example.com:4444#HK-1",
		SubscriptionID:  &sub.ID,
		SubscriptionKey: "key-hk-1",
	}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	ob := model.Outbound{
		ServerID:   srv.ID,
		Tag:        "hk-out",
		Type:       "socks",
		SourceKind: model.OutboundSourceCustomNode,
		SourceID:   node.ID,
		Settings:   model.JSONText(`{"server":"old.example.com","server_port":1080,"detour":"front-proxy"}`),
	}
	if err := db.Create(&ob).Error; err != nil {
		t.Fatal(err)
	}

	mgr := newCustomNodeSubscriptionManager(db)
	// Upstream now only has a different node, removing HK-1.
	mgr.fetch = func(_ context.Context, _ *url.URL) ([]byte, error) {
		return []byte("socks5://user:pass@jp.example.com:5555#JP-1\n"), nil
	}
	var notifiedServers []uint
	mgr.onServersChanged = func(ids []uint) {
		notifiedServers = append(notifiedServers, ids...)
	}

	if _, err := mgr.sync(context.Background(), sub.ID); err != nil {
		t.Fatalf("sync failed: %v", err)
	}

	var updated model.Outbound
	if err := db.First(&updated, ob.ID).Error; err != nil {
		t.Fatal(err)
	}
	if updated.SourceKind != "" || updated.SourceID != 0 {
		t.Fatalf("expected outbound to be detached, got kind=%q id=%d", updated.SourceKind, updated.SourceID)
	}
	var settings map[string]any
	if err := json.Unmarshal(updated.Settings, &settings); err != nil {
		t.Fatal(err)
	}
	if settings["server"] != "new.example.com" || settings["server_port"] != float64(4444) {
		t.Fatalf("expected outbound to keep last known-good snapshot (new.example.com:4444), got %v", settings)
	}
	if settings["detour"] != "front-proxy" {
		t.Fatalf("expected local detour to be preserved, got %v", settings["detour"])
	}
	if len(notifiedServers) != 1 || notifiedServers[0] != srv.ID {
		t.Fatalf("expected consumer server %d to be notified, got %v", srv.ID, notifiedServers)
	}
}

func TestReconcilerPersistsProxySyncRevisionOnExpiry(t *testing.T) {
	db := testDB(t)
	srv := model.Server{
		Name:                     "managed-node",
		Address:                  "1.2.3.4",
		AgentToken:               "tok-rec",
		ConfigMode:               model.ConfigModeManaged,
		ProxySyncRevision:        1,
		ProxySyncAppliedRevision: 1,
	}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	u := model.User{
		Email:      "expiring@example.com",
		Role:       model.RoleUser,
		Enabled:    true,
		ServerIDs:  []uint{srv.ID},
		ExpireAt:   &future,
		SubToken:   "sub-rec",
		ProxyToken: "px-rec",
	}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	var synced []uint
	rec := NewReconciler(db, func(ids []uint) {
		synced = append(synced, ids...)
	})
	rec.tick()
	if len(synced) != 0 {
		t.Fatalf("expected no initial sync for active user, got %v", synced)
	}

	past := time.Now().Add(-time.Minute)
	if err := db.Model(&u).Update("expire_at", &past).Error; err != nil {
		t.Fatal(err)
	}
	rec.tick()

	var updated model.Server
	if err := db.First(&updated, srv.ID).Error; err != nil {
		t.Fatal(err)
	}
	if updated.ProxySyncRevision <= updated.ProxySyncAppliedRevision {
		t.Fatalf("expected reconciler to bump proxy_sync_revision (%d > %d) on expiry", updated.ProxySyncRevision, updated.ProxySyncAppliedRevision)
	}
}

func TestOverQuotaUserExcludedFromForwardRoutes(t *testing.T) {
	fixture := newForwardFixture(t)
	forward := fixture.create(t)

	// Set a small traffic limit and record hourly usage exceeding it.
	if err := fixture.db.Model(&fixture.user).Update("traffic_limit", uint64(1000)).Error; err != nil {
		t.Fatal(err)
	}
	nowBucket := time.Now().UTC().Truncate(time.Hour)
	if err := fixture.db.Create(&model.TrafficUserHourly{
		ServerID:  fixture.server.ID,
		InboundID: fixture.inbound.ID,
		UserID:    fixture.user.ID,
		Bucket:    nowBucket,
		Upload:    600,
		Download:  600,
	}).Error; err != nil {
		t.Fatal(err)
	}

	raw, err := fixture.app.orch.BuildServerConfig(&fixture.server)
	if err != nil {
		t.Fatalf("BuildServerConfig failed: %v", err)
	}
	var cfg struct {
		Outbounds []struct {
			Tag string `json:"tag"`
		} `json:"outbounds"`
		Route struct {
			Rules []struct {
				AuthUser []string `json:"auth_user"`
				Outbound string   `json:"outbound"`
			} `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	wantAuth := forwardTrafficName(&fixture.user, forward.ID)
	for _, r := range cfg.Route.Rules {
		for _, au := range r.AuthUser {
			if au == wantAuth {
				t.Fatalf("expected over-quota user's forward route %q to be omitted from rendered config", wantAuth)
			}
		}
	}
	for _, ob := range cfg.Outbounds {
		if ob.Tag == fixture.outbound.Tag {
			t.Fatalf("expected over-quota user's private outbound %q to be omitted when unreferenced", fixture.outbound.Tag)
		}
	}
}

func TestDisableInboundCleansUpUserForwards(t *testing.T) {
	fixture := newForwardFixture(t)
	_ = fixture.create(t)

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.PUT("/servers/:id/inbounds/:inboundID", fixture.app.updateInbound)

	disabled := false
	rec := doTestJSON(t, router, http.MethodPut, fmt.Sprintf("/servers/%d/inbounds/%d", fixture.server.ID, fixture.inbound.ID), map[string]any{
		"enabled": disabled,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 disabling inbound, got %d: %s", rec.Code, rec.Body.String())
	}

	var count int64
	if err := fixture.db.Model(&model.UserForward{}).Where("inbound_id = ?", fixture.inbound.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected UserForward rows to be cleaned up when inbound is disabled, got %d", count)
	}
}

func TestDeleteServerPrunesLatencyTasksAndMarksConsumersDirty(t *testing.T) {
	db := testDB(t)
	app := &App{db: db, orch: NewOrchestrator(db, NewHub(db))}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.DELETE("/servers/:id", app.deleteServer)

	src := model.Server{Name: "src", Address: "1.1.1.1", AgentToken: "tok-src", ConfigMode: model.ConfigModeManaged}
	dst := model.Server{Name: "dst", Address: "2.2.2.2", AgentToken: "tok-dst", ConfigMode: model.ConfigModeManaged, ConfigRevision: 1, ConfigAppliedRevision: 1}
	if err := db.Create(&src).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&dst).Error; err != nil {
		t.Fatal(err)
	}
	ib := model.Inbound{ServerID: src.ID, Tag: "in-1", Type: model.InboundVLESS, ListenPort: 443, Enabled: true}
	if err := db.Create(&ib).Error; err != nil {
		t.Fatal(err)
	}
	ob := model.Outbound{ServerID: dst.ID, Tag: "to-src", Type: "vless", SourceKind: model.OutboundSourceInbound, SourceID: ib.ID}
	if err := db.Create(&ob).Error; err != nil {
		t.Fatal(err)
	}
	task := model.LatencyTask{Name: "probe", Type: model.LatencyTypeTCP, Target: "1.1.1.1:443", IntervalSec: 60, AllServers: false, ServerIDs: []uint{src.ID, dst.ID}, Enabled: true}
	if err := db.Select("*").Create(&task).Error; err != nil {
		t.Fatal(err)
	}

	rec := doTestJSON(t, router, http.MethodDelete, fmt.Sprintf("/servers/%d", src.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting server, got %d: %s", rec.Code, rec.Body.String())
	}

	var updatedTask model.LatencyTask
	if err := db.First(&updatedTask, task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if len(updatedTask.ServerIDs) != 1 || updatedTask.ServerIDs[0] != dst.ID {
		t.Fatalf("expected deleted server %d pruned from latency task, got %v", src.ID, updatedTask.ServerIDs)
	}

	var updatedDst model.Server
	if err := db.First(&updatedDst, dst.ID).Error; err != nil {
		t.Fatal(err)
	}
	if updatedDst.ConfigRevision <= updatedDst.ConfigAppliedRevision {
		t.Fatalf("expected consumer server config_revision (%d) > config_applied_revision (%d)", updatedDst.ConfigRevision, updatedDst.ConfigAppliedRevision)
	}
}

func TestAdminCanInspectUserSyncAndForwards(t *testing.T) {
	fixture := newForwardFixture(t)
	forward := fixture.create(t)
	if err := fixture.db.Model(&fixture.server).Updates(map[string]any{
		"proxy_sync_revision":         3,
		"proxy_sync_applied_revision": 2,
	}).Error; err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/admin/users/:id/subscription-sync", fixture.app.handleAdminUserSubscriptionSync)
	router.GET("/admin/users/:id/forwards", fixture.app.listAdminUserForwards)
	router.DELETE("/admin/users/:id/forwards/:forwardID", fixture.app.deleteAdminUserForward)

	rec := doTestJSON(t, router, http.MethodGet, fmt.Sprintf("/admin/users/%d/subscription-sync", fixture.user.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 getting admin user sync status, got %d: %s", rec.Code, rec.Body.String())
	}
	var syncStatus subscriptionSyncStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &syncStatus); err != nil {
		t.Fatal(err)
	}
	if syncStatus.PendingServers != 1 || syncStatus.ApplyState != ConfigPending {
		t.Fatalf("expected pending sync status, got %+v", syncStatus)
	}

	rec = doTestJSON(t, router, http.MethodGet, fmt.Sprintf("/admin/users/%d/forwards", fixture.user.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 listing admin user forwards, got %d: %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Forwards []UserForward `json:"forwards"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Forwards) != 1 || listResp.Forwards[0].ID != forward.ID {
		t.Fatalf("expected 1 forward with ID %d, got %+v", forward.ID, listResp.Forwards)
	}

	rec = doTestJSON(t, router, http.MethodDelete, fmt.Sprintf("/admin/users/%d/forwards/%d", fixture.user.ID, forward.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting admin user forward, got %d: %s", rec.Code, rec.Body.String())
	}
	var remaining int64
	if err := fixture.db.Model(&model.UserForward{}).Where("id = ?", forward.ID).Count(&remaining).Error; err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("expected forward to be deleted, got %d", remaining)
	}
}

func TestLiveHubPublishesConfigDirtyAndVersions(t *testing.T) {
	db := testDB(t)
	hub := NewHub(db)
	hub.LatestAgentVersion = func() string { return "1.0.26" }

	sub, _ := hub.live.subscribe(7)
	defer hub.live.unsubscribe(7, sub)

	hub.publishConfigDirty(7, true)
	select {
	case evt := <-sub.ch:
		status, ok := evt.Data.(serverLiveStatus)
		if !ok || status.ConfigDirty == nil || !*status.ConfigDirty {
			t.Fatalf("expected config_dirty=true event, got %#v", evt.Data)
		}
	default:
		t.Fatal("expected config_dirty SSE event")
	}

	agentVer := "1.0.25"
	sbInstalled := true
	sbVer := "1.12.0"
	hub.publishServerVersions(7, &agentVer, &sbInstalled, &sbVer, nil)
	select {
	case evt := <-sub.ch:
		status, ok := evt.Data.(serverLiveStatus)
		if !ok {
			t.Fatalf("unexpected event data %T", evt.Data)
		}
		if status.AgentVersion == nil || *status.AgentVersion != "1.0.25" {
			t.Fatalf("expected agent_version=1.0.25, got %v", status.AgentVersion)
		}
		if status.AgentHasUpdate == nil || !*status.AgentHasUpdate {
			t.Fatalf("expected agent_has_update=true, got %v", status.AgentHasUpdate)
		}
		if status.SingboxInstalled == nil || !*status.SingboxInstalled {
			t.Fatalf("expected singbox_installed=true, got %v", status.SingboxInstalled)
		}
		if status.SingboxVersion == nil || *status.SingboxVersion != "1.12.0" {
			t.Fatalf("expected singbox_version=1.12.0, got %v", status.SingboxVersion)
		}
	default:
		t.Fatal("expected version SSE event")
	}
}
