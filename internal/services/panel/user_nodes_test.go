package panel

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

func TestMigrateUserLandingNodesAndSubscriptionEmission(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "entry", Address: "entry.example", AgentToken: "tok", ConfigMode: model.ConfigModeManaged}
	mustCreate(t, db, &srv)
	user := model.User{Email: "alice", Role: model.RoleUser, Enabled: true, ForwardingEnabled: true, ServerIDs: []uint{srv.ID}, SubToken: "alice-sub", ProxyToken: "alice-proxy"}
	mustCreate(t, db, &user)
	ib := model.Inbound{ServerID: srv.ID, Tag: "multi-in", Type: model.InboundVLESS, ListenPort: 443, Enabled: true, Settings: model.JSONText(`{"multi_user":true}`)}
	mustCreate(t, db, &ib)
	legacy := model.Outbound{
		ServerID: 0, OwnerUserID: user.ID, Tag: "Boil-HKT", Type: "vless",
		Settings: model.JSONText(`{"server":"hkt.example","server_port":40068,"uuid":"11111111-2222-4333-8444-555555555555"}`),
	}
	mustCreate(t, db, &legacy)
	fwd := model.UserForward{UserID: user.ID, ServerID: srv.ID, InboundID: ib.ID, OutboundID: legacy.ID}
	mustCreate(t, db, &fwd)

	// Run Migration v56 helper twice to verify idempotency.
	if err := migrateUserLandingNodes(db); err != nil {
		t.Fatalf("first migrateUserLandingNodes: %v", err)
	}
	if err := migrateUserLandingNodes(db); err != nil {
		t.Fatalf("replay migrateUserLandingNodes: %v", err)
	}

	var nodes []model.UserNode
	if err := db.Where("user_id = ?", user.ID).Find(&nodes).Error; err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].Name != "Boil-HKT" || nodes[0].LegacyOutboundID != legacy.ID {
		t.Fatalf("migrated user_nodes = %+v", nodes)
	}
	var refreshedFwd model.UserForward
	if err := db.First(&refreshedFwd, fwd.ID).Error; err != nil {
		t.Fatal(err)
	}
	if refreshedFwd.UserNodeID != nodes[0].ID {
		t.Fatalf("forward user_node_id = %d, want %d", refreshedFwd.UserNodeID, nodes[0].ID)
	}

	// By default IncludeInSubscription is false -> 2 nodes (managed + forward).
	app := &App{db: db, orch: NewOrchestrator(db, NewHub(db))}
	details, err := app.userNodeDetails(&user)
	if err != nil {
		t.Fatal(err)
	}
	if len(details) != 2 {
		t.Fatalf("nodes before opt-in = %d, want 2", len(details))
	}

	// Enabling IncludeInSubscription emits the landing node directly into the subscription.
	if err := db.Model(&nodes[0]).Update("include_in_subscription", true).Error; err != nil {
		t.Fatal(err)
	}
	details, err = app.userNodeDetails(&user)
	if err != nil {
		t.Fatal(err)
	}
	if len(details) != 3 {
		t.Fatalf("nodes after opt-in = %d, want 3", len(details))
	}
	foundLanding := false
	for _, d := range details {
		if d.Kind == userNodeTypeLanding && d.Name == "Boil-HKT" && d.Server == "hkt.example" && d.Port == 40068 {
			foundLanding = true
		}
	}
	if !foundLanding {
		t.Fatalf("landing node missing from subscription details: %+v", details)
	}

	// Renaming the entry managed node automatically updates derived forward display name.
	mustCreate(t, db, &model.UserNodeOrder{UserID: user.ID, NodeType: userNodeTypeManaged, NodeID: ib.ID, SortOrder: 0, CustomName: "🇭🇰 Po0"})
	details, err = app.userNodeDetails(&user)
	if err != nil {
		t.Fatal(err)
	}
	foundSyncedForward := false
	for _, d := range details {
		if d.Kind == userNodeTypeForward && d.Name == "🇭🇰 Po0→Boil-HKT" {
			foundSyncedForward = true
		}
	}
	if !foundSyncedForward {
		t.Fatalf("forward name did not sync with renamed entry node: %+v", details)
	}
}

func TestRenameUserLandingNodeIsolatedFromOutboundTagAndCanonicalID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	srv := model.Server{Name: "srv-1", Address: "srv1.example", AgentToken: "tok", ConfigMode: model.ConfigModeManaged}
	mustCreate(t, db, &srv)
	// Create a shared outbound first so Outbound.ID diverges from UserNode.ID.
	shared := model.Outbound{ServerID: srv.ID, OwnerUserID: 0, Tag: "hk-shared", Type: "vless", Settings: model.JSONText(`{"server":"1.1.1.1","server_port":443,"uuid":"11111111-1111-4111-8111-111111111111"}`)}
	mustCreate(t, db, &shared)
	adminRule := model.RouteRule{ServerID: srv.ID, Outbound: "direct", Match: model.JSONText(`{"domain_suffix":["example.com"]}`), Enabled: true}
	mustCreate(t, db, &adminRule)

	user := model.User{Email: "bob", Role: model.RoleUser, Enabled: true, ForwardingEnabled: true, ServerIDs: []uint{srv.ID}, SubToken: "bob-sub", ProxyToken: "bob-proxy"}
	mustCreate(t, db, &user)
	ib := model.Inbound{ServerID: srv.ID, Tag: "vless-in", Type: model.InboundVLESS, ListenPort: 443, Enabled: true, Settings: model.JSONText(`{"multi_user":true}`)}
	mustCreate(t, db, &ib)
	ob := model.Outbound{
		ServerID: 0, OwnerUserID: user.ID, Tag: "bob-exit", Type: "vless",
		Settings: model.JSONText(`{"server":"8.8.8.8","server_port":443,"uuid":"22222222-2222-4222-8222-222222222222"}`),
	}
	mustCreate(t, db, &ob)
	un := model.UserNode{UserID: user.ID, Name: "bob-exit", Type: "vless", Settings: ob.Settings, LegacyOutboundID: ob.ID, IncludeInSubscription: true}
	mustCreate(t, db, &un)
	if un.ID == ob.ID {
		t.Fatalf("expected diverging UserNode.ID (%d) and Outbound.ID (%d)", un.ID, ob.ID)
	}

	app := &App{db: db, hub: NewHub(db), orch: NewOrchestrator(db, NewHub(db))}
	app.orch.app = app

	// Verify GET /user/nodes emits landing:<outbound.ID> matching outbounds list.
	details, err := app.userNodeDetails(&user)
	if err != nil {
		t.Fatal(err)
	}
	var landingID string
	for _, d := range details {
		if d.Kind == userNodeTypeLanding {
			landingID = d.ID
		}
	}
	wantID := "landing:" + strconv.FormatUint(uint64(ob.ID), 10)
	if landingID != wantID {
		t.Fatalf("landing detail ID = %q, want %q", landingID, wantID)
	}

	// Renaming landing node to "direct" must NOT mutate Outbound.Tag or poison RestrictedOutboundTags.
	router := gin.New()
	router.PUT("/user/nodes/rename", func(c *gin.Context) { c.Set("uid", user.ID) }, app.renameUserNode)
	body, _ := json.Marshal(map[string]string{"id": landingID, "name": "direct"})
	req := httptest.NewRequest(http.MethodPut, "/user/nodes/rename", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("rename landing status = %d: %s", rec.Code, rec.Body.String())
	}

	var refreshedOb model.Outbound
	if err := db.First(&refreshedOb, ob.ID).Error; err != nil {
		t.Fatal(err)
	}
	if refreshedOb.Tag != "bob-exit" {
		t.Fatalf("Outbound.Tag mutated to %q, want immutable bob-exit", refreshedOb.Tag)
	}
	var refreshedUN model.UserNode
	if err := db.First(&refreshedUN, un.ID).Error; err != nil {
		t.Fatal(err)
	}
	if refreshedUN.Name != "direct" {
		t.Fatalf("UserNode.Name = %q, want direct", refreshedUN.Name)
	}

	rawCfg, err := app.orch.buildServerConfigReadOnly(&srv, nil)
	if err != nil {
		t.Fatalf("buildServerConfigReadOnly: %v", err)
	}
	cmd, err := app.orch.applyConfigCommand(rawCfg)
	if err != nil {
		t.Fatalf("applyConfigCommand: %v", err)
	}
	for _, rt := range cmd.RestrictedOutboundTags {
		if rt == "direct" {
			t.Fatalf("builtin tag 'direct' leaked into RestrictedOutboundTags: %v", cmd.RestrictedOutboundTags)
		}
	}

	// Control characters must be rejected.
	badBody, _ := json.Marshal(map[string]string{"id": landingID, "name": "bad\nname"})
	req = httptest.NewRequest(http.MethodPut, "/user/nodes/rename", bytes.NewReader(badBody))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for newline name, got %d", rec.Code)
	}
}

func TestPrivateOutboundRejectsRawAndChecksAuthBeforeDNS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	allowedUser := model.User{Email: "alice", Role: model.RoleUser, Enabled: true, ForwardingEnabled: true, SubToken: "a-sub", ProxyToken: "a-proxy"}
	lockedUser := model.User{Email: "locked", Role: model.RoleUser, Enabled: true, ForwardingEnabled: false, SubToken: "l-sub", ProxyToken: "l-proxy"}
	mustCreate(t, db, &allowedUser)
	mustCreate(t, db, &lockedUser)

	dnsCalls := 0
	origLookup := lookupPrivateOutboundIPAddrs
	lookupPrivateOutboundIPAddrs = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		dnsCalls++
		return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, nil
	}
	defer func() { lookupPrivateOutboundIPAddrs = origLookup }()

	app := &App{db: db, hub: NewHub(db), orch: NewOrchestrator(db, NewHub(db))}
	router := gin.New()
	router.POST("/user/outbounds", func(c *gin.Context) {
		if c.GetHeader("X-Test-User") == "locked" {
			c.Set("uid", lockedUser.ID)
		} else {
			c.Set("uid", allowedUser.ID)
		}
	}, app.createUserOutbound)

	// Non-forwarding user must be rejected with 403 BEFORE any DNS lookup runs.
	payload := `{"tag":"probe","type":"vless","settings":{"server":"probe.public.example","server_port":443,"uuid":"11111111-1111-4111-8111-111111111111"}}`
	req := httptest.NewRequest(http.MethodPost, "/user/outbounds", bytes.NewReader([]byte(payload)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-User", "locked")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("locked user status = %d, want 403", rec.Code)
	}
	if dnsCalls != 0 {
		t.Fatalf("DNS lookup ran %d times before ForwardingEnabled check", dnsCalls)
	}

	// settings.settings.raw injection must be rejected.
	rawInject := `{"tag":"evil","type":"vless","settings":{"server":"8.8.8.8","server_port":443,"uuid":"11111111-1111-4111-8111-111111111111","settings":{"raw":{"bind_interface":"lo","protect_path":"/var/run/evil.sock"}}}}`
	req = httptest.NewRequest(http.MethodPost, "/user/outbounds", bytes.NewReader([]byte(rawInject)))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for settings.raw injection, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestValidateImportedPrivateRoutingCoversRuntimeTags(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "srv", Address: "srv.example", AgentToken: "tok", ConfigMode: model.ConfigModeManaged}
	mustCreate(t, db, &srv)
	user := model.User{Email: "alice", Role: model.RoleUser, Enabled: true, ForwardingEnabled: true, ServerIDs: []uint{srv.ID}, SubToken: "s", ProxyToken: "p"}
	mustCreate(t, db, &user)
	ob := model.Outbound{ServerID: 0, OwnerUserID: user.ID, Tag: "alice-home", Type: "vless", Settings: model.JSONText(`{"server":"8.8.8.8","server_port":443,"uuid":"11111111-1111-4111-8111-111111111111"}`)}
	mustCreate(t, db, &ob)
	rtTag := privateOutboundRuntimeTag(user.ID, ob.ID)

	raw := []byte(`{"outbounds":[{"type":"direct","tag":"direct"},{"type":"vless","tag":"` + rtTag + `","server":"8.8.8.8","server_port":443,"uuid":"11111111-1111-4111-8111-111111111111"}],"route":{"final":"` + rtTag + `"}}`)
	parsed, err := singbox.ParseServerConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateImportedPrivateRouting(db, srv.ID, parsed, raw); err == nil {
		t.Fatalf("expected validateImportedPrivateRouting to reject runtime tag %q as route.final", rtTag)
	}
}

func TestRenameManagedNodePreservesOrderAndForwardCustomNames(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	srv := model.Server{Name: "srv", Address: "srv.example", AgentToken: "tok", ConfigMode: model.ConfigModeManaged}
	mustCreate(t, db, &srv)
	ib1 := model.Inbound{ServerID: srv.ID, Tag: "in-1", Type: model.InboundVLESS, ListenPort: 443, Enabled: true, Sort: 0, Settings: model.JSONText(`{"multi_user":true}`)}
	ib2 := model.Inbound{ServerID: srv.ID, Tag: "in-2", Type: model.InboundTrojan, ListenPort: 8443, Enabled: true, Sort: 1, Settings: model.JSONText(`{"multi_user":true}`)}
	mustCreate(t, db, &ib1)
	mustCreate(t, db, &ib2)
	user := model.User{Email: "alice", Role: model.RoleUser, Enabled: true, ForwardingEnabled: true, ServerIDs: []uint{srv.ID}, InboundIDs: []uint{ib1.ID, ib2.ID}, SubToken: "s", ProxyToken: "p"}
	mustCreate(t, db, &user)
	ob := model.Outbound{ServerID: 0, OwnerUserID: user.ID, Tag: "exit-1", Type: "vless", Settings: model.JSONText(`{"server":"8.8.8.8","server_port":443,"uuid":"11111111-1111-4111-8111-111111111111"}`)}
	mustCreate(t, db, &ob)
	fwd := model.UserForward{UserID: user.ID, ServerID: srv.ID, InboundID: ib1.ID, OutboundID: ob.ID}
	mustCreate(t, db, &fwd)

	app := &App{db: db, hub: NewHub(db), orch: NewOrchestrator(db, NewHub(db))}
	router := gin.New()
	router.PUT("/user/nodes/rename", func(c *gin.Context) { c.Set("uid", user.ID) }, app.renameUserNode)

	// Rename the second inbound: it must NOT jump ahead of the first inbound.
	reqBody, _ := json.Marshal(map[string]string{"id": "managed:" + strconv.FormatUint(uint64(ib2.ID), 10), "name": "Renamed Second"})
	req := httptest.NewRequest(http.MethodPut, "/user/nodes/rename", bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("rename managed status = %d: %s", rec.Code, rec.Body.String())
	}

	// Rename the forward node, then call saveUserNodeOrder (admin access update).
	fwdBody, _ := json.Marshal(map[string]string{"id": "forward:" + strconv.FormatUint(uint64(fwd.ID), 10), "name": "My Custom Forward"})
	req = httptest.NewRequest(http.MethodPut, "/user/nodes/rename", bytes.NewReader(fwdBody))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("rename forward status = %d: %s", rec.Code, rec.Body.String())
	}

	details, err := app.userNodeDetails(&user)
	if err != nil {
		t.Fatal(err)
	}
	if len(details) < 3 || details[0].InboundID != ib1.ID || details[1].InboundID != ib2.ID || details[1].Name != "Renamed Second" {
		t.Fatalf("renaming second node unexpectedly changed order: %+v", details)
	}

	// Admin saves managed/custom order: forward custom name must survive!
	if err := saveUserNodeOrder(db, user.ID, []userNodeOrderItem{
		{NodeType: userNodeTypeManaged, NodeID: ib1.ID},
		{NodeType: userNodeTypeManaged, NodeID: ib2.ID, CustomName: "Renamed Second"},
	}); err != nil {
		t.Fatal(err)
	}
	details, err = app.userNodeDetails(&user)
	if err != nil {
		t.Fatal(err)
	}
	foundFwd := false
	for _, d := range details {
		if d.Kind == userNodeTypeForward && d.Name == "My Custom Forward" {
			foundFwd = true
		}
	}
	if !foundFwd {
		t.Fatalf("forward custom name lost after saveUserNodeOrder: %+v", details)
	}
}
