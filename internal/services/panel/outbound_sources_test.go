package panel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

// fixture builds two managed servers, each with one inbound, plus one external
// node, and a router for the import endpoints.
type nodeImportFixture struct {
	db       *gorm.DB
	app      *App
	source   model.Server
	target   model.Server
	sourceIB model.Inbound
	targetIB model.Inbound
	router   *gin.Engine
}

func newNodeImportFixture(t *testing.T) *nodeImportFixture {
	t.Helper()
	db := testDB(t)
	f := &nodeImportFixture{
		db:     db,
		app:    &App{db: db, orch: NewOrchestrator(db, NewHub(db))},
		source: model.Server{Name: "香港", Address: "hk.example.com", AgentToken: "{{SECRET_hktoken0000000000000000000000000000000000000000000000000000}}", ConfigMode: model.ConfigModeManaged},
		target: model.Server{Name: "日本", Address: "jp.example.com", AgentToken: "{{SECRET_jptoken0000000000000000000000000000000000000000000000000000}}", ConfigMode: model.ConfigModeManaged},
	}
	for _, srv := range []*model.Server{&f.source, &f.target} {
		if err := db.Create(srv).Error; err != nil {
			t.Fatal(err)
		}
	}
	settings, err := json.Marshal(singbox.InboundSettings{
		MultiUser: true,
		TLS: singbox.TLSSettings{Enabled: true, ServerName: "cdn.example.com", Reality: singbox.RealitySettings{
			Enabled: true, HandshakeServer: "www.microsoft.com", PublicKey: "{{SECRET_pubkey0000}}", PrivateKey: "{{SECRET_privkey000}}",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.sourceIB = model.Inbound{ServerID: f.source.ID, Tag: "vless-in", Type: model.InboundVLESS, ListenPort: 443, Enabled: true, Settings: settings}
	if err := db.Create(&f.sourceIB).Error; err != nil {
		t.Fatal(err)
	}
	targetSettings, err := json.Marshal(singbox.InboundSettings{
		SingleUser: true, UUID: "11111111-2222-4333-8444-555555555555",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.targetIB = model.Inbound{ServerID: f.target.ID, Tag: "vless-in", Type: model.InboundVLESS, ListenPort: 443, Enabled: true, Settings: targetSettings}
	if err := db.Create(&f.targetIB).Error; err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	f.router = gin.New()
	f.router.GET("/servers/:id/sources", f.app.listOutboundSources)
	f.router.POST("/servers/:id/preview", f.app.previewOutboundImport)
	f.router.POST("/servers/:id/outbounds", f.app.createOutbound)
	return f
}

func (f *nodeImportFixture) call(t *testing.T, method, serverID, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, fmt.Sprintf("/servers/%s/%s", serverID, path), bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	return w
}

func TestOutboundSourceListingMarksOwnNodesAndUnavailableSources(t *testing.T) {
	f := newNodeImportFixture(t)
	recorder := f.call(t, http.MethodGet, fmt.Sprint(f.target.ID), "sources", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("list: %d %s", recorder.Code, recorder.Body.String())
	}
	var body struct {
		Sources []outboundSource `json:"sources"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Sources) != 2 {
		t.Fatalf("want the other server's inbound plus nothing else, got %+v", body.Sources)
	}
	foreign := body.Sources[0]
	if foreign.Kind != model.OutboundSourceInbound || foreign.ID != f.sourceIB.ID {
		t.Fatalf("unexpected first source: %+v", foreign)
	}
	if foreign.Disabled || foreign.Server != "hk.example.com" || foreign.Port != 443 {
		t.Fatalf("foreign source not usable: %+v", foreign)
	}
}

func TestOutboundSourceListingExcludesTargetServerNodes(t *testing.T) {
	f := newNodeImportFixture(t)
	recorder := f.call(t, http.MethodGet, fmt.Sprint(f.source.ID), "sources", nil)
	var body struct {
		Sources []outboundSource `json:"sources"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range body.Sources {
		if row.ID == f.sourceIB.ID && row.Kind == model.OutboundSourceInbound {
			if !row.Disabled || row.Reason == "" {
				t.Fatalf("a server's own inbound must be offered but disabled: %+v", row)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("the server's own inbound is missing from the list")
	}
}

func TestInboundOutboundImportFollowsLiveSourceAndIssuesCredential(t *testing.T) {
	f := newNodeImportFixture(t)
	preview := f.call(t, http.MethodPost, fmt.Sprint(f.target.ID), "preview", gin.H{
		"source_kind": model.OutboundSourceInbound, "source_id": f.sourceIB.ID,
	})
	if preview.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", preview.Code, preview.Body.String())
	}
	var result struct {
		Outbound outboundReq `json:"outbound"`
	}
	if err := json.Unmarshal(preview.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Outbound.Tag == "" || result.Outbound.Type != "vless" {
		t.Fatalf("preview did not produce an outbound: %+v", result.Outbound)
	}
	if result.Outbound.Tag != "香港 - vless-in" {
		t.Fatalf("tag = %q", result.Outbound.Tag)
	}

	saved := f.call(t, http.MethodPost, fmt.Sprint(f.target.ID), "outbounds", gin.H{
		"tag": result.Outbound.Tag, "type": result.Outbound.Type, "settings": result.Outbound.Settings,
		"source_kind": model.OutboundSourceInbound, "source_id": f.sourceIB.ID,
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	var stored model.Outbound
	if err := f.db.Where("server_id = ?", f.target.ID).First(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if !stored.Referenced() || stored.SourceID != f.sourceIB.ID {
		t.Fatalf("source link not persisted: %+v", stored)
	}

	// The source server must provision the consumer's dedicated credential.
	orch := &Orchestrator{db: f.db, app: f.app}
	raw, err := orch.BuildServerConfig(&f.source)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), routingOutboundUsername(f.target.ID)) {
		t.Fatalf("source config lacks the consumer-scoped routing credential: %s", raw)
	}

	// Changing the source's TLS server name must reach the target's outbound
	// without re-importing it.
	if err := f.db.Model(&model.Inbound{}).Where("id = ?", f.sourceIB.ID).
		Update("settings", mustJSON(t, singbox.InboundSettings{
			MultiUser: true,
			TLS: singbox.TLSSettings{Enabled: true, ServerName: "new-cdn.example.com", Reality: singbox.RealitySettings{
				Enabled: true, HandshakeServer: "www.microsoft.com", PublicKey: "{{SECRET_pubkey0000}}", PrivateKey: "{{SECRET_privkey000}}",
			}},
		})).Error; err != nil {
		t.Fatal(err)
	}
	targetRaw, err := orch.BuildServerConfig(&f.target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(targetRaw), "new-cdn.example.com") {
		t.Fatalf("target outbound did not follow the edited source: %s", targetRaw)
	}
	if strings.Contains(string(targetRaw), "cdn.example.com\"") && !strings.Contains(string(targetRaw), "new-cdn.example.com") {
		t.Fatalf("target outbound kept the stale source snapshot: %s", targetRaw)
	}
}

func mustJSON(t *testing.T, value any) model.JSONText {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return model.JSONText(raw)
}

func TestInboundReferencedByOutboundCannotBeDeletedOrDisabled(t *testing.T) {
	f := newNodeImportFixture(t)
	if err := f.db.Create(&model.Outbound{
		ServerID: f.target.ID, Tag: "via-hk", Type: "vless",
		SourceKind: model.OutboundSourceInbound, SourceID: f.sourceIB.ID,
	}).Error; err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	app := f.app
	router.DELETE("/servers/:id/inbounds/:inboundID", app.deleteInbound)
	router.PUT("/servers/:id/inbounds/:inboundID", app.updateInbound)
	call := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, fmt.Sprintf("/servers/%d/inbounds/%d", f.source.ID, f.sourceIB.ID), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	if w := call(http.MethodDelete, ""); w.Code != http.StatusConflict {
		t.Fatalf("delete referenced inbound = %d %s", w.Code, w.Body.String())
	}
	if w := call(http.MethodPut, `{"enabled":false}`); w.Code != http.StatusConflict {
		t.Fatalf("disable referenced inbound = %d %s", w.Code, w.Body.String())
	}
	// Disabling an unreferenced inbound still works.
	if err := f.db.Delete(&model.Outbound{}, "server_id = ?", f.target.ID).Error; err != nil {
		t.Fatal(err)
	}
	if w := call(http.MethodPut, `{"enabled":false}`); w.Code != http.StatusOK {
		t.Fatalf("disable unreferenced inbound = %d %s", w.Code, w.Body.String())
	}
}

func TestCustomNodeImportUsesTheNodeCredential(t *testing.T) {
	f := newNodeImportFixture(t)
	node := model.CustomNode{
		Name: "机场节点 A", Link: "trojan://airport-secret@a.example.net:443?sni=a.example.net#airport",
	}
	if err := f.db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	preview := f.call(t, http.MethodPost, fmt.Sprint(f.target.ID), "preview", gin.H{
		"source_kind": model.OutboundSourceCustomNode, "source_id": node.ID,
	})
	if preview.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", preview.Code, preview.Body.String())
	}
	if err := f.db.Model(&model.CustomNode{}).Where("id = ?", node.ID).Update("hidden_by_subscription_rule", true).Error; err != nil {
		t.Fatal(err)
	}
	if w := f.call(t, http.MethodPost, fmt.Sprint(f.target.ID), "preview", gin.H{
		"source_kind": model.OutboundSourceCustomNode, "source_id": node.ID,
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("hidden custom node accepted: %d %s", w.Code, w.Body.String())
	}
}

func TestCustomNodeReferencedByOutboundCannotBeBatchDeletedOrSubscriptionDeleted(t *testing.T) {
	f := newNodeImportFixture(t)
	standalone := model.CustomNode{
		Name: "独立外部节点", Link: "trojan://secret@a.example.net:443?sni=a.example.net#standalone",
	}
	if err := f.db.Create(&standalone).Error; err != nil {
		t.Fatal(err)
	}
	sub := model.CustomNodeSubscription{Name: "机场订阅", URL: "https://example.com/sub"}
	if err := f.db.Create(&sub).Error; err != nil {
		t.Fatal(err)
	}
	subNode := model.CustomNode{
		Name: "订阅外部节点", Link: "trojan://secret@b.example.net:443?sni=b.example.net#subnode",
		SubscriptionID: &sub.ID, SubscriptionKey: "sub-key-1",
	}
	if err := f.db.Create(&subNode).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&model.Outbound{
		ServerID: f.target.ID, Tag: "via-standalone", Type: "trojan",
		SourceKind: model.OutboundSourceCustomNode, SourceID: standalone.ID,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&model.Outbound{
		ServerID: f.target.ID, Tag: "via-subnode", Type: "trojan",
		SourceKind: model.OutboundSourceCustomNode, SourceID: subNode.ID,
	}).Error; err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	router.POST("/custom-nodes/batch-delete", f.app.batchDeleteCustomNodes)
	router.DELETE("/custom-node-subscriptions/:id", f.app.deleteCustomNodeSubscription)

	batchReq := httptest.NewRequest(http.MethodPost, "/custom-nodes/batch-delete", strings.NewReader(fmt.Sprintf(`{"ids":[%d]}`, standalone.ID)))
	batchReq.Header.Set("Content-Type", "application/json")
	batchRec := httptest.NewRecorder()
	router.ServeHTTP(batchRec, batchReq)
	if batchRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when batch-deleting referenced custom node, got %d: %s", batchRec.Code, batchRec.Body.String())
	}

	subReq := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/custom-node-subscriptions/%d", sub.ID), nil)
	subRec := httptest.NewRecorder()
	router.ServeHTTP(subRec, subReq)
	if subRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when deleting subscription with referenced custom node, got %d: %s", subRec.Code, subRec.Body.String())
	}
}

func TestOutboundImportRejectsSameServerSelfReference(t *testing.T) {
	f := newNodeImportFixture(t)
	if w := f.call(t, http.MethodPost, fmt.Sprint(f.source.ID), "preview", gin.H{
		"source_kind": model.OutboundSourceInbound, "source_id": f.sourceIB.ID,
	}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "不能把节点自身作为出站") {
		t.Fatalf("same-server preview should fail with 400, got %d: %s", w.Code, w.Body.String())
	}
	if w := f.call(t, http.MethodPost, fmt.Sprint(f.source.ID), "outbounds", gin.H{
		"tag": "self-loop", "type": "vless",
		"settings":    gin.H{"server": "hk.example.com", "server_port": 443, "uuid": "11111111-2222-4333-8444-555555555555"},
		"source_kind": model.OutboundSourceInbound, "source_id": f.sourceIB.ID,
	}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "不能把节点自身作为出站") {
		t.Fatalf("same-server create should fail with 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestStagedOutboundDeleteRetainsSourceCredentialUntilConsumerApplies(t *testing.T) {
	f := newNodeImportFixture(t)
	f.router.DELETE("/servers/:id/outbounds/:outboundID", f.app.deleteOutbound)
	f.router.DELETE("/servers/:id/inbounds/:inboundID", f.app.deleteInbound)
	f.router.POST("/servers/:id/routes/apply", func(c *gin.Context) {
		sid, ok := uintParam(c, "id")
		if !ok {
			return
		}
		f.app.applyConfigAndRespond(c, sid, gin.H{"ok": true})
	})

	// Create and apply target's outbound routing through sourceIB.
	saved := f.call(t, http.MethodPost, fmt.Sprint(f.target.ID), "outbounds", gin.H{
		"tag": "via-hk", "type": "vless",
		"settings":    gin.H{"server": "hk.example.com", "server_port": 443, "uuid": "11111111-2222-4333-8444-555555555555"},
		"source_kind": model.OutboundSourceInbound, "source_id": f.sourceIB.ID,
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("create outbound: %d %s", saved.Code, saved.Body.String())
	}
	var ob model.Outbound
	if err := f.db.Where("server_id = ?", f.target.ID).First(&ob).Error; err != nil {
		t.Fatal(err)
	}
	// Mark target as having applied this revision.
	if err := f.db.Model(&model.Server{}).Where("id = ?", f.target.ID).Updates(map[string]any{
		"config_initialized":      true,
		"config_applied_revision": gorm.Expr("config_revision"),
	}).Error; err != nil {
		t.Fatal(err)
	}
	f.app.orch.routingTracker().popApplied(f.db, f.target.ID)

	// Stage deletion on target (without applying target yet).
	del := f.call(t, http.MethodDelete, fmt.Sprint(f.target.ID), fmt.Sprintf("outbounds/%d", ob.ID), nil)
	if del.Code != http.StatusOK {
		t.Fatalf("delete outbound: %d %s", del.Code, del.Body.String())
	}

	// While target has unapplied staged deletion, source config MUST still retain target's routing credential,
	// and deleting sourceIB MUST still return 409 Conflict!
	if err := f.db.First(&f.source, f.source.ID).Error; err != nil {
		t.Fatal(err)
	}
	rawWhileStaged, err := f.app.orch.BuildServerConfig(&f.source)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawWhileStaged), routingOutboundUsername(f.target.ID)) {
		t.Fatalf("source dropped consumer routing credential while consumer removal was only staged: %s", rawWhileStaged)
	}
	if w := f.call(t, http.MethodDelete, fmt.Sprint(f.source.ID), fmt.Sprintf("inbounds/%d", f.sourceIB.ID), nil); w.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting source inbound while consumer removal is staged, got %d %s", w.Code, w.Body.String())
	}

	// Once target applies its config (mark applied), source drops the routing credential and sourceIB can be deleted.
	if err := f.db.Model(&model.Server{}).Where("id = ?", f.target.ID).Updates(map[string]any{
		"config_applied_revision": gorm.Expr("config_revision"),
	}).Error; err != nil {
		t.Fatal(err)
	}
	f.app.orch.finishConsumerRoutingSync(f.target.ID)

	rawAfterApply, err := f.app.orch.BuildServerConfig(&f.source)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawAfterApply), routingOutboundUsername(f.target.ID)) {
		t.Fatalf("source still retained routing credential after consumer applied removal: %s", rawAfterApply)
	}
	if w := f.call(t, http.MethodDelete, fmt.Sprint(f.source.ID), fmt.Sprintf("inbounds/%d", f.sourceIB.ID), nil); w.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting source inbound after consumer applied removal, got %d %s", w.Code, w.Body.String())
	}
}

func TestStagedOutboundDeletePersistsAcrossPanelRestart(t *testing.T) {
	f := newNodeImportFixture(t)
	f.router.DELETE("/servers/:id/outbounds/:outboundID", f.app.deleteOutbound)
	f.router.DELETE("/servers/:id/inbounds/:inboundID", f.app.deleteInbound)

	// 1. Create outbound on consumer (target) referencing sourceIB, then mark applied.
	saved := f.call(t, http.MethodPost, fmt.Sprint(f.target.ID), "outbounds", gin.H{
		"tag": "via-hk", "type": "vless",
		"settings":    gin.H{"server": "hk.example.com", "server_port": 443, "uuid": "11111111-2222-4333-8444-555555555555"},
		"source_kind": model.OutboundSourceInbound, "source_id": f.sourceIB.ID,
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("create outbound: %d %s", saved.Code, saved.Body.String())
	}
	var ob model.Outbound
	if err := f.db.Where("server_id = ?", f.target.ID).First(&ob).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&model.Server{}).Where("id = ?", f.target.ID).Updates(map[string]any{
		"config_initialized":      true,
		"config_applied_revision": gorm.Expr("config_revision"),
	}).Error; err != nil {
		t.Fatal(err)
	}
	f.app.orch.routingTracker().popApplied(f.db, f.target.ID)

	// 2. Stage deletion on consumer without applying.
	del := f.call(t, http.MethodDelete, fmt.Sprint(f.target.ID), fmt.Sprintf("outbounds/%d", ob.ID), nil)
	if del.Code != http.StatusOK {
		t.Fatalf("delete outbound: %d %s", del.Code, del.Body.String())
	}

	var persistedCount int64
	if err := f.db.Model(&model.StagedRoutingRetention{}).
		Where("consumer_server_id = ? AND source_inbound_id = ?", f.target.ID, f.sourceIB.ID).
		Count(&persistedCount).Error; err != nil {
		t.Fatal(err)
	}
	if persistedCount != 1 {
		t.Fatalf("expected 1 persisted StagedRoutingRetention row, got %d", persistedCount)
	}

	// 3. Simulate a panel restart with a brand-new Orchestrator and App (empty in-memory state).
	restartedHub := NewHub(f.db)
	restartedOrch := NewOrchestrator(f.db, restartedHub)
	restartedApp := &App{db: f.db, hub: restartedHub, orch: restartedOrch, serverOperations: newKeyedMutex[uint]()}
	restartedOrch.app = restartedApp
	restartedRouter := gin.New()
	restartedRouter.POST("/servers/:id/outbounds", restartedApp.createOutbound)
	restartedRouter.DELETE("/servers/:id/outbounds/:outboundID", restartedApp.deleteOutbound)
	restartedRouter.DELETE("/servers/:id/inbounds/:inboundID", restartedApp.deleteInbound)

	// Calling finishConsumerRoutingSync while consumer still has unapplied staged edits must NOT drop the retention.
	restartedOrch.finishConsumerRoutingSync(f.target.ID)
	waitForSubscriptionResetPush(t, restartedOrch)
	if err := f.db.Model(&model.StagedRoutingRetention{}).
		Where("consumer_server_id = ? AND source_inbound_id = ?", f.target.ID, f.sourceIB.ID).
		Count(&persistedCount).Error; err != nil {
		t.Fatal(err)
	}
	if persistedCount != 1 {
		t.Fatalf("retention row dropped before consumer config_applied_revision caught up: count=%d", persistedCount)
	}

	// After restart, source config must still keep consumer's routing credential, and sourceIB delete must still 409.
	if err := f.db.First(&f.source, f.source.ID).Error; err != nil {
		t.Fatal(err)
	}
	rawAfterRestart, err := restartedOrch.BuildServerConfig(&f.source)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawAfterRestart), routingOutboundUsername(f.target.ID)) {
		t.Fatalf("restarted panel prematurely dropped routing credential: %s", rawAfterRestart)
	}
	req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/servers/%d/inbounds/%d", f.source.ID, f.sourceIB.ID), nil)
	rec := httptest.NewRecorder()
	restartedRouter.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting source inbound after restart while consumer removal is staged, got %d %s", rec.Code, rec.Body.String())
	}

	// 4. Re-adding the same outbound after restart clears the DB retention row (and does not treat it as never-applied).
	body, _ := json.Marshal(gin.H{
		"tag": "via-hk-2", "type": "vless",
		"settings":    gin.H{"server": "hk.example.com", "server_port": 443, "uuid": "11111111-2222-4333-8444-555555555555"},
		"source_kind": model.OutboundSourceInbound, "source_id": f.sourceIB.ID,
	})
	rec = httptest.NewRecorder()
	restartedRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/servers/%d/outbounds", f.target.ID), bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("re-create outbound after restart: %d %s", rec.Code, rec.Body.String())
	}
	if err := f.db.Model(&model.StagedRoutingRetention{}).
		Where("consumer_server_id = ? AND source_inbound_id = ?", f.target.ID, f.sourceIB.ID).
		Count(&persistedCount).Error; err != nil {
		t.Fatal(err)
	}
	if persistedCount != 0 {
		t.Fatalf("re-adding outbound did not clear persisted retention row: count=%d", persistedCount)
	}

	// Deleting it again must re-persist the retention row because consumer's applied config still uses it.
	var ob2 model.Outbound
	if err := f.db.Where("server_id = ?", f.target.ID).First(&ob2).Error; err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	restartedRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/servers/%d/outbounds/%d", f.target.ID, ob2.ID), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("re-delete outbound after restart: %d %s", rec.Code, rec.Body.String())
	}
	if err := f.db.Model(&model.StagedRoutingRetention{}).
		Where("consumer_server_id = ? AND source_inbound_id = ?", f.target.ID, f.sourceIB.ID).
		Count(&persistedCount).Error; err != nil {
		t.Fatal(err)
	}
	if persistedCount != 1 {
		t.Fatalf("re-deleting previously applied outbound after restart lost retention row: count=%d", persistedCount)
	}

	// 5. Once consumer config_applied_revision catches up, finishConsumerRoutingSync cleans up the DB row.
	if err := f.db.Model(&model.Server{}).Where("id = ?", f.target.ID).Updates(map[string]any{
		"config_applied_revision": gorm.Expr("config_revision"),
	}).Error; err != nil {
		t.Fatal(err)
	}
	restartedOrch.finishConsumerRoutingSync(f.target.ID)
	waitForSubscriptionResetPush(t, restartedOrch)
	if err := f.db.Model(&model.StagedRoutingRetention{}).
		Where("consumer_server_id = ? AND source_inbound_id = ?", f.target.ID, f.sourceIB.ID).
		Count(&persistedCount).Error; err != nil {
		t.Fatal(err)
	}
	if persistedCount != 0 {
		t.Fatalf("retention row not cleaned up after consumer caught up: count=%d", persistedCount)
	}
	rawAfterApply, err := restartedOrch.BuildServerConfig(&f.source)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawAfterApply), routingOutboundUsername(f.target.ID)) {
		t.Fatalf("source still retained routing credential after consumer applied: %s", rawAfterApply)
	}
}
