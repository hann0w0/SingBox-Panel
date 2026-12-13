package panel

import (
	"testing"
	"time"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func TestReconcilerExpiryIsDerivedAndReversible(t *testing.T) {
	db := testDB(t)
	future := time.Now().Add(time.Hour)
	user := model.User{
		Email: "expiry", Password: "x", Role: model.RoleUser, Enabled: true,
		SubToken: "expiry-sub", ProxyToken: "expiry-proxy", ServerIDs: []uint{7}, ExpireAt: &future,
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	var changes [][]uint
	reconciler := NewReconciler(db, func(ids []uint) {
		changes = append(changes, append([]uint(nil), ids...))
	})
	reconciler.tick() // establish the initial active state

	past := time.Now().Add(-time.Hour)
	if err := db.Model(&user).Update("expire_at", past).Error; err != nil {
		t.Fatal(err)
	}
	reconciler.tick()
	if len(changes) != 1 || len(changes[0]) != 1 || changes[0][0] != 7 {
		t.Fatalf("expiry did not trigger node reconciliation: %+v", changes)
	}
	var stored model.User
	if err := db.First(&stored, user.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !stored.Enabled {
		t.Fatal("expiry must not permanently disable the account")
	}

	later := time.Now().Add(2 * time.Hour)
	if err := db.Model(&user).Update("expire_at", later).Error; err != nil {
		t.Fatal(err)
	}
	reconciler.tick()
	if len(changes) != 2 {
		t.Fatalf("extending expiry did not restore proxy access: %+v", changes)
	}

	// Simulate panel restart while user is already expired: first tick must reconcile.
	expiredAtBoot := time.Now().Add(-5 * time.Minute)
	if err := db.Model(&user).Update("expire_at", expiredAtBoot).Error; err != nil {
		t.Fatal(err)
	}
	var bootChanges [][]uint
	bootReconciler := NewReconciler(db, func(ids []uint) {
		bootChanges = append(bootChanges, append([]uint(nil), ids...))
	})
	bootReconciler.tick()
	if len(bootChanges) != 1 || len(bootChanges[0]) != 1 || bootChanges[0][0] != 7 {
		t.Fatalf("startup tick missed expired user reconciliation: %+v", bootChanges)
	}
	bootReconciler.tick()
	if len(bootChanges) != 1 {
		t.Fatalf("second tick repeated unchanged expired user reconciliation: %+v", bootChanges)
	}
}

func TestReconcilerRetriesFailedRecovery(t *testing.T) {
	db := testDB(t)
	server := model.Server{Name: "managed", ConfigMode: model.ConfigModeManaged}
	mustCreate(t, db, &server)
	user := model.User{Email: "recover", Enabled: true, ServerIDs: []uint{server.ID}}
	mustCreate(t, db, &user)
	rec := NewReconciler(db, nil)
	rec.active[user.ID] = false
	if err := db.Exec(`CREATE TRIGGER reject_sync BEFORE UPDATE OF proxy_sync_revision ON servers
		BEGIN SELECT RAISE(ABORT, 'write failed'); END`).Error; err != nil {
		t.Fatal(err)
	}
	rec.tick()
	if active, known := rec.active[user.ID]; !known || active {
		t.Fatal("failed queue write lost the previous state")
	}
	if err := db.Exec("DROP TRIGGER reject_sync").Error; err != nil {
		t.Fatal(err)
	}
	rec.tick()
	rec.tick()
	if err := db.First(&server, server.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !rec.active[user.ID] || server.ProxySyncRevision != 1 {
		t.Fatalf("expected one queued recovery, revision = %d", server.ProxySyncRevision)
	}
}

func TestHostStatsSampleValuesPreventsUint64Underflow(t *testing.T) {
	var h hostStats
	h.sampleValues(1000, 2000)
	// Non-monotonic idle retreat (idle < prevIdle) must clamp rather than wrap uint64.
	h.sampleValues(995, 2010)
	if got := h.CPUPercent(); got < 0 || got > 100 {
		t.Fatalf("CPU percent wrapped on idle retreat: %v", got)
	}
	// di > dt must clamp to 0 rather than wrapping dt-di.
	h.sampleValues(1020, 2020)
	if got := h.CPUPercent(); got != 0 {
		t.Fatalf("expected 0 CPU percent when di > dt, got %v", got)
	}
}
