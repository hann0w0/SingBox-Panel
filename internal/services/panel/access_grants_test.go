package panel

import (
	"testing"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func TestMigrateUserAccessGrantsAndIndexedLookup(t *testing.T) {
	db := testDB(t)
	srvA := model.Server{Name: "srv-a", AgentToken: "a", ConfigMode: model.ConfigModeManaged}
	srvB := model.Server{Name: "srv-b", AgentToken: "b", ConfigMode: model.ConfigModeManaged}
	mustCreate(t, db, &srvA)
	mustCreate(t, db, &srvB)
	ibA1 := model.Inbound{ServerID: srvA.ID, Tag: "a1", Type: model.InboundVLESS, ListenPort: 443, Enabled: true}
	ibA2 := model.Inbound{ServerID: srvA.ID, Tag: "a2", Type: model.InboundVLESS, ListenPort: 8443, Enabled: true}
	mustCreate(t, db, &ibA1)
	mustCreate(t, db, &ibA2)

	alice := model.User{Email: "alice", Role: model.RoleUser, Enabled: true, SubToken: "a", ProxyToken: "ap", ServerIDs: []uint{srvA.ID, srvB.ID}}
	bob := model.User{Email: "bob", Role: model.RoleUser, Enabled: true, SubToken: "b", ProxyToken: "bp", ServerIDs: []uint{srvA.ID}, InboundIDs: []uint{ibA1.ID}}
	mustCreate(t, db, &alice)
	mustCreate(t, db, &bob)

	customAllow := model.CustomNode{Name: "c-allow", AllUsers: false, UserIDs: []uint{alice.ID}}
	customExclude := model.CustomNode{Name: "c-exclude", AllUsers: true, ExcludedUserIDs: []uint{bob.ID}}
	mustCreate(t, db, &customAllow)
	mustCreate(t, db, &customExclude)

	// Idempotent migration replay.
	if err := migrateUserAccessGrants(db); err != nil {
		t.Fatalf("first migrateUserAccessGrants: %v", err)
	}
	if err := migrateUserAccessGrants(db); err != nil {
		t.Fatalf("replay migrateUserAccessGrants: %v", err)
	}

	// Verify server grants and explicit AllInbounds flag.
	var aliceGrants []model.UserServerGrant
	if err := db.Where("user_id = ?", alice.ID).Order("server_id").Find(&aliceGrants).Error; err != nil {
		t.Fatal(err)
	}
	if len(aliceGrants) != 2 || !aliceGrants[0].AllInbounds || !aliceGrants[1].AllInbounds {
		t.Fatalf("alice server grants = %+v, want 2 with AllInbounds=true", aliceGrants)
	}
	var bobServerGrant model.UserServerGrant
	if err := db.Where("user_id = ? AND server_id = ?", bob.ID, srvA.ID).First(&bobServerGrant).Error; err != nil {
		t.Fatal(err)
	}
	if bobServerGrant.AllInbounds {
		t.Fatalf("bob server grant AllInbounds = true, want false")
	}
	var bobInboundGrants []model.UserInboundGrant
	if err := db.Where("user_id = ?", bob.ID).Find(&bobInboundGrants).Error; err != nil {
		t.Fatal(err)
	}
	if len(bobInboundGrants) != 1 || bobInboundGrants[0].InboundID != ibA1.ID {
		t.Fatalf("bob inbound grants = %+v, want [%d]", bobInboundGrants, ibA1.ID)
	}

	// Verify indexed server user lookup.
	srvAUsers, err := serverGrantUserIDs(db, srvA.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(srvAUsers) != 2 {
		t.Fatalf("srvA users = %v, want 2", srvAUsers)
	}
	srvBUsers, err := serverGrantUserIDs(db, srvB.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(srvBUsers) != 1 || srvBUsers[0] != alice.ID {
		t.Fatalf("srvB users = %v, want [%d]", srvBUsers, alice.ID)
	}

	// Verify custom node relational grants.
	var customGrants []model.UserCustomNodeGrant
	if err := db.Order("custom_node_id, user_id").Find(&customGrants).Error; err != nil {
		t.Fatal(err)
	}
	if len(customGrants) != 2 || customGrants[0].Mode != model.CustomNodeGrantAllow || customGrants[1].Mode != model.CustomNodeGrantExclude {
		t.Fatalf("custom node grants = %+v", customGrants)
	}
}
