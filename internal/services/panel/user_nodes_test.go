package panel

import (
	"testing"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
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
		if d.Kind == userNodeTypeForward && d.Name == "🇭🇰 Po0 → Boil-HKT" {
			foundSyncedForward = true
		}
	}
	if !foundSyncedForward {
		t.Fatalf("forward name did not sync with renamed entry node: %+v", details)
	}
}
