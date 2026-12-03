package panel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/config"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

func TestInitDBRecordsSchemaVersion(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "panel.db")
	cfg := config.Default()
	cfg.Database.DSN = databaseFile
	cfg.Admin.Email = "admin"
	cfg.Admin.Password = "test-password"

	db, err := InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var rows []model.SchemaMigration
	if err := db.Order("version").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(applicationMigrations) || rows[len(rows)-1].Version != applicationMigrations[len(applicationMigrations)-1].version {
		t.Fatalf("unexpected schema versions: %+v", rows)
	}
	if db.Migrator().HasTable("audit_events") {
		t.Fatal("fresh database still contains the removed administrator event table")
	}
	for _, column := range []string{"agent_token_pending", "agent_token_revoked"} {
		if db.Migrator().HasColumn("servers", column) {
			t.Fatalf("fresh database contains removed column %s", column)
		}
	}
	if _, err := os.Stat(databaseFile + ".backups"); !os.IsNotExist(err) {
		t.Fatalf("fresh database should not create an upgrade backup: %v", err)
	}
}

func TestPublicAddressMigrationPreservesExistingServers(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "addresses.db")
	db, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(model.AllModels()...); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	server := model.Server{Name: "existing", Address: "existing.example.com", AgentToken: "existing-token", PublicIP: "203.0.113.7"}
	if err := db.Create(&server).Error; err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"public_ipv6", "public_ipv4_updated_at", "public_ipv6_updated_at"} {
		if err := db.Migrator().DropColumn(&model.Server{}, column); err != nil {
			t.Fatal(err)
		}
	}
	for _, migration := range applicationMigrations {
		if migration.version >= 40 {
			break
		}
		if err := db.Create(&model.SchemaMigration{Version: migration.version, Name: migration.name, AppliedAt: time.Now()}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := runSchemaMigrations(db, config.DatabaseConfig{Driver: "sqlite", DSN: databaseFile}); err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"public_ipv6", "public_ipv4_updated_at", "public_ipv6_updated_at"} {
		if !db.Migrator().HasColumn(&model.Server{}, column) {
			t.Fatalf("missing column %s", column)
		}
	}
	var upgraded model.Server
	if err := db.First(&upgraded, server.ID).Error; err != nil {
		t.Fatal(err)
	}
	if upgraded.Name != server.Name || upgraded.Address != server.Address || upgraded.PublicIP != server.PublicIP || upgraded.AgentToken != server.AgentToken {
		t.Fatalf("existing data changed: %+v", upgraded)
	}
}

func TestRemoveAdministratorEventRecordsMigrationDropsLegacyTable(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "remove-events.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE audit_events (id INTEGER PRIMARY KEY, route TEXT NOT NULL)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.SchemaMigration{Version: 17, Name: "legacy combined schema", AppliedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}

	var migration schemaMigration
	for _, candidate := range applicationMigrations {
		if candidate.version == 18 {
			migration = candidate
			break
		}
	}
	if migration.version != 18 {
		t.Fatal("v18 migration not found")
	}
	if err := migration.up(db); err != nil {
		t.Fatal(err)
	}
	if db.Migrator().HasTable("audit_events") {
		t.Fatal("legacy administrator event table was not dropped")
	}
	var v17 model.SchemaMigration
	if err := db.First(&v17, "version = ?", 17).Error; err != nil {
		t.Fatal(err)
	}
	if v17.Name != "legacy server credential schema" {
		t.Fatalf("v17 migration name = %q", v17.Name)
	}
}

func TestInitDBUpgradesVersion17DatabaseWithoutAdministratorEventTable(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "version17.db")
	db, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(model.AllModels()...); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE audit_events (id INTEGER PRIMARY KEY, route TEXT NOT NULL)`).Error; err != nil {
		t.Fatal(err)
	}
	for _, migration := range applicationMigrations {
		if migration.version >= 18 {
			break
		}
		name := migration.name
		if migration.version == 17 {
			name = "legacy combined schema"
		}
		if err := db.Create(&model.SchemaMigration{Version: migration.version, Name: name, AppliedAt: time.Now()}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if sqlDB, err := db.DB(); err == nil {
		_ = sqlDB.Close()
	}

	cfg := config.Default()
	cfg.Database.DSN = databaseFile
	cfg.Admin.Email = "admin"
	cfg.Admin.Password = "test-password"
	upgraded, err := InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if upgraded.Migrator().HasTable("audit_events") {
		t.Fatal("version 17 database retained the removed administrator event table")
	}
	var latest model.SchemaMigration
	if err := upgraded.Order("version DESC").First(&latest).Error; err != nil {
		t.Fatal(err)
	}
	if latest.Version != applicationMigrations[len(applicationMigrations)-1].version || latest.Dirty {
		t.Fatalf("latest migration = %+v", latest)
	}
}

func TestStableAgentCredentialMigrationPreservesExistingToken(t *testing.T) {
	db := testDB(t)
	server := model.Server{Name: "existing", AgentToken: "old-agent-token"}
	if err := db.Create(&server).Error; err != nil {
		t.Fatal(err)
	}
	var migration schemaMigration
	for _, candidate := range applicationMigrations {
		if candidate.version == 19 {
			migration = candidate
			break
		}
	}
	if migration.version != 19 {
		t.Fatal("v19 migration not found")
	}
	if err := migration.up(db); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&server, server.ID).Error; err != nil {
		t.Fatal(err)
	}
	if server.AgentToken != "old-agent-token" {
		t.Fatalf("stable token was not preserved: %+v", server)
	}
}

func TestStableAgentCredentialMigrationInitializesMissingToken(t *testing.T) {
	db := testDB(t)
	server := model.Server{Name: "missing"}
	if err := db.Create(&server).Error; err != nil {
		t.Fatal(err)
	}
	var migration schemaMigration
	for _, candidate := range applicationMigrations {
		if candidate.version == 19 {
			migration = candidate
			break
		}
	}
	if migration.version != 19 {
		t.Fatal("v19 migration not found")
	}
	if err := migration.up(db); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&server, server.ID).Error; err != nil {
		t.Fatal(err)
	}
	if len(server.AgentToken) != 48 {
		t.Fatalf("missing stable token was not initialized: %+v", server)
	}
}

func TestRemoveLegacyAgentCredentialStateMigrationDropsColumns(t *testing.T) {
	db := testDB(t)
	server := model.Server{Name: "legacy", AgentToken: "stable-agent-token"}
	if err := db.Create(&server).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`ALTER TABLE servers ADD COLUMN agent_token_pending text`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`ALTER TABLE servers ADD COLUMN agent_token_revoked numeric NOT NULL DEFAULT 0`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE INDEX idx_servers_agent_token_pending ON servers(agent_token_pending)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE INDEX idx_servers_agent_token_revoked ON servers(agent_token_revoked)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE servers SET agent_token_pending = 'obsolete', agent_token_revoked = 1 WHERE id = ?`, server.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.SchemaMigration{Version: 17, Name: "legacy combined schema", AppliedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}

	var migration schemaMigration
	for _, candidate := range applicationMigrations {
		if candidate.version == 20 {
			migration = candidate
			break
		}
	}
	if migration.version != 20 {
		t.Fatal("v20 migration not found")
	}
	if err := migration.up(db); err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"agent_token_pending", "agent_token_revoked"} {
		if db.Migrator().HasColumn("servers", column) {
			t.Fatalf("legacy column %s was not dropped", column)
		}
	}
	if !db.Migrator().HasIndex(&model.Server{}, "idx_servers_agent_token") {
		t.Fatal("stable Agent token index was lost while dropping legacy columns")
	}
	if err := db.First(&server, server.ID).Error; err != nil {
		t.Fatal(err)
	}
	if server.AgentToken != "stable-agent-token" {
		t.Fatalf("stable token changed to %q", server.AgentToken)
	}
	var v17 model.SchemaMigration
	if err := db.First(&v17, "version = ?", 17).Error; err != nil {
		t.Fatal(err)
	}
	if v17.Name != "legacy server credential schema" {
		t.Fatalf("v17 migration name = %q", v17.Name)
	}
}

func TestLegacySQLiteIsBackedUpBeforeMigration(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.AutoMigrate(model.AllModels()...); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Create(&model.Setting{Key: "legacy", Value: "kept"}).Error; err != nil {
		t.Fatal(err)
	}
	if sqlDB, err := legacy.DB(); err == nil {
		_ = sqlDB.Close()
	}

	cfg := config.Default()
	cfg.Database.DSN = databaseFile
	cfg.Admin.Email = "admin"
	cfg.Admin.Password = "test-password"
	if _, err := InitDB(cfg); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(databaseFile + ".backups")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected one backup, got %d", len(entries))
	}
	backup, err := gorm.Open(sqlite.Open(filepath.Join(databaseFile+".backups", entries[0].Name())), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var setting model.Setting
	if err := backup.First(&setting, "key = ?", "legacy").Error; err != nil || setting.Value != "kept" {
		t.Fatalf("backup is not restorable: setting=%+v err=%v", setting, err)
	}
}

func TestValidateMigrationsRejectsDuplicateVersion(t *testing.T) {
	noop := func(*gorm.DB) error { return nil }
	_, err := validateMigrations([]schemaMigration{
		{version: 1, name: "one", up: noop},
		{version: 1, name: "duplicate", up: noop},
	})
	if err == nil {
		t.Fatal("expected duplicate migration version error")
	}
}

func TestDirtySchemaStopsStartup(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "dirty.db")
	db, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.SchemaMigration{Version: 1, Name: "failed", Dirty: true}).Error; err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Database.DSN = databaseFile
	cfg.Admin.Password = "test-password"
	if _, err := InitDB(cfg); err == nil {
		t.Fatal("dirty schema must stop panel startup")
	}
}

func TestUnknownNewerSchemaStopsStartup(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "newer.db")
	db, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	unknown := applicationMigrations[len(applicationMigrations)-1].version + 1
	if err := db.Create(&model.SchemaMigration{Version: unknown, Name: "future", AppliedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Database.DSN = databaseFile
	cfg.Admin.Password = "test-password"
	if _, err := InitDB(cfg); err == nil {
		t.Fatal("a database newer than the binary must stop panel startup")
	}
}

func TestNonPrefixSchemaHistoryStopsStartup(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "gap.db")
	db, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	for _, version := range []uint{1, 3} {
		if err := db.Create(&model.SchemaMigration{Version: version, Name: "gap", AppliedAt: time.Now()}).Error; err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	cfg.Database.DSN = databaseFile
	cfg.Admin.Password = "test-password"
	if _, err := InitDB(cfg); err == nil {
		t.Fatal("a non-prefix schema history must stop panel startup")
	}
}

func TestExplicitCustomNodeAudienceMigrationPreservesLegacyMeaning(t *testing.T) {
	db := testDB(t)
	all := model.CustomNode{Name: "legacy-all", Link: "socks5://127.0.0.1:1080", UserIDs: []uint{}}
	scoped := model.CustomNode{Name: "legacy-scoped", Link: "socks5://127.0.0.1:1081", UserIDs: []uint{3, 7}}
	if err := db.Create(&all).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&scoped).Error; err != nil {
		t.Fatal(err)
	}
	var migration schemaMigration
	for _, m := range applicationMigrations {
		if m.version == 9 {
			migration = m
			break
		}
	}
	if migration.version != 9 {
		t.Fatalf("v9 migration not found")
	}
	if err := migration.up(db); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&all, all.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&scoped, scoped.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !all.AllUsers || len(all.ExcludedUserIDs) != 0 {
		t.Fatalf("legacy global node migrated incorrectly: %+v", all)
	}
	if scoped.AllUsers || len(scoped.UserIDs) != 2 || len(scoped.ExcludedUserIDs) != 0 {
		t.Fatalf("legacy scoped node migrated incorrectly: %+v", scoped)
	}
}

// The per-node switch columns no longer exist, so replaying the historical v29
// backfill against a current schema must be a no-op instead of failing.
func TestManagedNodeSwitchMigrationSkipsRemovedColumns(t *testing.T) {
	db := testDB(t)
	source := model.CustomNodeSubscription{Name: "active", URL: "https://example.com/active"}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	node := model.CustomNode{Name: "managed", SubscriptionID: &source.ID, SubscriptionKey: "active"}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	var migration schemaMigration
	for _, candidate := range applicationMigrations {
		if candidate.version == 29 {
			migration = candidate
			break
		}
	}
	if migration.version != 29 {
		t.Fatal("v29 migration not found")
	}
	if err := migration.up(db); err != nil {
		t.Fatal(err)
	}
	var saved model.CustomNode
	if err := db.First(&saved, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Name != "managed" || saved.SubscriptionKey != "active" {
		t.Fatalf("migration changed the node: %+v", saved)
	}
}

// An upgraded database still carries the retired switch columns, while a fresh
// one never creates them. Both must end up without them.
func TestDropRetiredCustomNodeSwitches(t *testing.T) {
	db := testDB(t)
	if err := db.Exec(`ALTER TABLE "custom_nodes" ADD COLUMN "enabled" numeric`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`ALTER TABLE "custom_nodes" ADD COLUMN "user_enabled" numeric DEFAULT true`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`ALTER TABLE "custom_node_subscriptions" ADD COLUMN "enabled" numeric DEFAULT true`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE INDEX "idx_custom_nodes_enabled" ON "custom_nodes"("enabled")`).Error; err != nil {
		t.Fatal(err)
	}
	var migration schemaMigration
	for _, candidate := range applicationMigrations {
		if candidate.version == 39 {
			migration = candidate
			break
		}
	}
	if migration.version != 39 {
		t.Fatal("v39 migration not found")
	}
	if err := migration.up(db); err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"enabled", "user_enabled"} {
		if db.Migrator().HasColumn("custom_nodes", column) {
			t.Fatalf("custom_nodes.%s survived the migration", column)
		}
	}
	if db.Migrator().HasColumn("custom_node_subscriptions", "enabled") {
		t.Fatal("custom_node_subscriptions.enabled survived the migration")
	}
	// Replaying the idempotent migration must also succeed.
	if err := migration.up(db); err != nil {
		t.Fatal(err)
	}
}

func TestNameRewriteMigrationBackfillsManagedSourceNames(t *testing.T) {
	db := testDB(t)
	source := model.CustomNodeSubscription{Name: "订阅", URL: "https://example.com/sub"}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	node := model.CustomNode{Name: "旧名称", SubscriptionID: &source.ID, SubscriptionKey: "key"}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	var migration schemaMigration
	for _, candidate := range applicationMigrations {
		if candidate.version == 12 {
			migration = candidate
			break
		}
	}
	if migration.version != 12 {
		t.Fatal("v12 migration not found")
	}
	if err := migration.up(db); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&node, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	if node.SourceName != node.Name {
		t.Fatalf("source name = %q; want %q", node.SourceName, node.Name)
	}
}

func TestProtocolFilterMigrationAddsHiddenNodeState(t *testing.T) {
	db := testDB(t)
	var migration schemaMigration
	for _, candidate := range applicationMigrations {
		if candidate.version == 13 {
			migration = candidate
			break
		}
	}
	if migration.version != 13 {
		t.Fatal("v13 migration not found")
	}
	if err := migration.up(db); err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasColumn(&model.CustomNode{}, "HiddenBySubscriptionRule") {
		t.Fatal("hidden subscription rule column was not added")
	}
}

func TestUserNodeOrderMigrationAddsOrderTable(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "order-migration.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.User{}); err != nil {
		t.Fatal(err)
	}
	if db.Migrator().HasTable(&model.UserNodeOrder{}) {
		t.Fatal("user node order table unexpectedly exists before migration")
	}
	var migration schemaMigration
	for _, candidate := range applicationMigrations {
		if candidate.version == 14 {
			migration = candidate
			break
		}
	}
	if migration.version != 14 {
		t.Fatal("v14 migration not found")
	}
	if err := migration.up(db); err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasTable(&model.UserNodeOrder{}) {
		t.Fatal("user node order table was not added")
	}
}

func TestV8MigrationWithoutLegacyUserIDColumn(t *testing.T) {
	db := testDB(t)
	if db.Migrator().HasColumn(&model.CustomNode{}, "user_id") {
		t.Fatal("current custom_nodes unexpectedly has legacy user_id")
	}
	if err := db.Create(&model.CustomNode{Name: "current", Link: "socks5://127.0.0.1:1080"}).Error; err != nil {
		t.Fatal(err)
	}
	var migration schemaMigration
	for _, candidate := range applicationMigrations {
		if candidate.version == 8 {
			migration = candidate
			break
		}
	}
	if err := migration.up(db); err != nil {
		t.Fatalf("v8 migration without user_id failed: %v", err)
	}
}

func TestMigrationReplaySafetyIsExplicit(t *testing.T) {
	known := make(map[uint]bool, len(applicationMigrations))
	for _, migration := range applicationMigrations {
		known[migration.version] = true
		if _, ok := migrationReplaySafe[migration.version]; !ok {
			t.Fatalf("migration %d (%s) records no replay-safety decision", migration.version, migration.name)
		}
	}
	for version := range migrationReplaySafe {
		if !known[version] {
			t.Fatalf("replay-safety table lists unknown migration %d", version)
		}
	}
}

// A dirty ledger on a database that commits DDL implicitly must not be a dead
// end: the interrupted migration is cleared and replayed. The driver name picks
// the policy while the connection stays SQLite, so no MySQL/Postgres server is
// needed to exercise the decision.
func TestImplicitCommitDatabaseReplaysInterruptedMigration(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "replay.db")
	db, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.SchemaMigration{Version: 1, Name: "interrupted", Dirty: true}).Error; err != nil {
		t.Fatal(err)
	}
	cfg := config.DatabaseConfig{Driver: "mysql", DSN: databaseFile}
	if err := runSchemaMigrations(db, cfg); err != nil {
		t.Fatalf("interrupted migration was not replayed: %v", err)
	}
	var rows []model.SchemaMigration
	if err := db.Order("version").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(applicationMigrations) {
		t.Fatalf("expected %d applied migrations, got %d", len(applicationMigrations), len(rows))
	}
	if latest := applicationMigrations[len(applicationMigrations)-1].version; rows[len(rows)-1].Version != latest {
		t.Fatalf("latest applied version = %d, want %d", rows[len(rows)-1].Version, latest)
	}
	for _, row := range rows {
		if row.Dirty {
			t.Fatalf("migration %d is still dirty after replay", row.Version)
		}
	}
}

func TestImplicitCommitDatabaseKeepsUnsafeInterruptedMigrationFatal(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "unsafe.db")
	db, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	// Version 9 rewrites every node's audience, so a retry would discard later
	// administrator edits and must stay fatal.
	if err := db.Create(&model.SchemaMigration{Version: 9, Name: "audience", Dirty: true}).Error; err != nil {
		t.Fatal(err)
	}
	cfg := config.DatabaseConfig{Driver: "postgres", DSN: databaseFile}
	if err := runSchemaMigrations(db, cfg); err == nil {
		t.Fatal("a migration whose replay discards data must not be retried automatically")
	}
}

// SQLite keeps its strict contract: the pre-migration snapshot is the recovery
// point, so an interrupted migration stops startup instead of being replayed.
func TestFileDatabaseDoesNotReplayInterruptedMigration(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "strict.db")
	db, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.SchemaMigration{Version: 1, Name: "interrupted", Dirty: true}).Error; err != nil {
		t.Fatal(err)
	}
	cfg := config.DatabaseConfig{Driver: "sqlite", DSN: databaseFile}
	if err := runSchemaMigrations(db, cfg); err == nil {
		t.Fatal("a file database must not silently replay an interrupted migration")
	}
}

func TestInterruptedMigrationFollowedByAppliedMigrationIsRejected(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "inconsistent.db")
	db, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	rows := []model.SchemaMigration{
		{Version: 1, Name: "interrupted", Dirty: true},
		{Version: 2, Name: "applied", AppliedAt: time.Now()},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	cfg := config.DatabaseConfig{Driver: "mysql", DSN: databaseFile}
	if err := runSchemaMigrations(db, cfg); err == nil {
		t.Fatal("an interrupted migration followed by an applied one is inconsistent and must stop startup")
	}
}

func TestMultipleInterruptedMigrationsAreRejected(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "two-dirty.db")
	db, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	rows := []model.SchemaMigration{
		{Version: 1, Name: "one", Dirty: true},
		{Version: 2, Name: "two", Dirty: true},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	cfg := config.DatabaseConfig{Driver: "mysql", DSN: databaseFile}
	if err := runSchemaMigrations(db, cfg); err == nil {
		t.Fatal("two interrupted migrations must stop startup")
	}
}

func TestSchemaMigrationsNeverInsertZeroAppliedAt(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "strict-dates.db")
	db, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Create().Before("gorm:create").Register("strict_mysql_no_zero_date", func(tx *gorm.DB) {
		if sm, ok := tx.Statement.Dest.(*model.SchemaMigration); ok && sm.AppliedAt.IsZero() {
			tx.AddError(os.ErrInvalid)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := runSchemaMigrations(db, config.DatabaseConfig{Driver: "mysql", DSN: databaseFile, SkipMigrationBackup: true}); err != nil {
		t.Fatalf("runSchemaMigrations inserted zero AppliedAt (MySQL NO_ZERO_DATE failure): %v", err)
	}
}

func TestMigrateSharedRuleSetsDeduplicatesAndRenamesMultiServerTags(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "legacy-rulesets.db")
	db, err := gorm.Open(sqlite.Open(databaseFile), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.Server{}, &model.RouteRule{}); err != nil {
		t.Fatal(err)
	}
	// Recreate the pre-v33 per-server rule_sets table (no unique index on tag).
	if err := db.Exec(`CREATE TABLE rule_sets (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		server_id INTEGER NOT NULL,
		tag VARCHAR(64) NOT NULL,
		type VARCHAR(16) NOT NULL DEFAULT 'remote',
		format VARCHAR(16) NOT NULL DEFAULT 'binary',
		url VARCHAR(512) DEFAULT '',
		path VARCHAR(512) DEFAULT '',
		download_detour VARCHAR(64) DEFAULT '',
		update_interval VARCHAR(32) DEFAULT '',
		created_at DATETIME,
		updated_at DATETIME
	)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE INDEX idx_rule_sets_server_id ON rule_sets(server_id)`).Error; err != nil {
		t.Fatal(err)
	}

	// Servers 1 & 2 share identical geo-cn definition with different download_detour.
	// Servers 3 & 4 share a conflicting geo-cn definition (different URL).
	// Server 5 already owns a rule_set named geo-cn-s3 to test collision avoidance.
	if err := db.Exec(`INSERT INTO rule_sets (id, server_id, tag, type, format, url, path, download_detour, update_interval) VALUES
		(1, 1, 'geo-cn',    'remote', 'binary', 'https://a.example/cn.srs', '', 'detour-1', '1d'),
		(2, 2, 'geo-cn',    'remote', 'binary', 'https://a.example/cn.srs', '', 'detour-2', '1d'),
		(3, 3, 'geo-cn',    'remote', 'binary', 'https://b.example/cn.srs', '', 'detour-3', '1d'),
		(4, 4, 'geo-cn',    'remote', 'binary', 'https://b.example/cn.srs', '', 'detour-4', '1d'),
		(5, 5, 'geo-cn-s3', 'remote', 'binary', 'https://c.example/x.srs',  '', '',         '1d')
	`).Error; err != nil {
		t.Fatal(err)
	}
	for _, srvID := range []uint{1, 2, 3, 4} {
		if err := db.Create(&model.RouteRule{
			ServerID: srvID,
			Outbound: "direct",
			Match:    model.JSONText(`{"rule_set":["geo-cn"],"domain_suffix":["example.com"]}`),
			Enabled:  true,
		}).Error; err != nil {
			t.Fatal(err)
		}
	}

	if err := db.Transaction(migrateSharedRuleSets); err != nil {
		t.Fatalf("migrateSharedRuleSets failed: %v", err)
	}

	if db.Migrator().HasColumn(&model.RuleSet{}, "server_id") {
		t.Fatal("legacy server_id column was not dropped")
	}
	if db.Migrator().HasColumn(&model.RuleSet{}, "download_detour") {
		t.Fatal("legacy download_detour column was not dropped")
	}

	var sets []model.RuleSet
	if err := db.Order("id").Find(&sets).Error; err != nil {
		t.Fatal(err)
	}
	if len(sets) != 3 {
		t.Fatalf("expected 3 deduplicated rule_sets, got %d: %+v", len(sets), sets)
	}
	byID := make(map[uint]model.RuleSet, len(sets))
	for _, rs := range sets {
		byID[rs.ID] = rs
	}
	if byID[1].Tag != "geo-cn" {
		t.Fatalf("canonical row 1 tag = %q, want geo-cn", byID[1].Tag)
	}
	if byID[3].Tag != "geo-cn-s3-2" {
		t.Fatalf("conflicting row 3 tag = %q, want geo-cn-s3-2 (avoiding existing geo-cn-s3)", byID[3].Tag)
	}
	if byID[5].Tag != "geo-cn-s3" {
		t.Fatalf("existing row 5 tag = %q, want geo-cn-s3", byID[5].Tag)
	}

	var assignments []model.ServerRuleSet
	if err := db.Order("server_id").Find(&assignments).Error; err != nil {
		t.Fatal(err)
	}
	if len(assignments) != 5 {
		t.Fatalf("expected 5 server_rule_sets assignments, got %d: %+v", len(assignments), assignments)
	}
	wantAssignments := map[uint]struct {
		ruleSetID uint
		detour    string
	}{
		1: {1, "detour-1"},
		2: {1, "detour-2"},
		3: {3, "detour-3"},
		4: {3, "detour-4"},
		5: {5, ""},
	}
	for _, a := range assignments {
		want := wantAssignments[a.ServerID]
		if a.RuleSetID != want.ruleSetID || a.DownloadDetour != want.detour {
			t.Fatalf("server %d assignment = (ruleSetID=%d, detour=%q), want (%d, %q)", a.ServerID, a.RuleSetID, a.DownloadDetour, want.ruleSetID, want.detour)
		}
	}

	// Verify route_rules references were updated only on servers 3 & 4.
	var rules []model.RouteRule
	if err := db.Order("server_id").Find(&rules).Error; err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		var match singbox.RuleInput
		if err := json.Unmarshal(r.Match, &match); err != nil {
			t.Fatal(err)
		}
		wantTag := "geo-cn"
		if r.ServerID == 3 || r.ServerID == 4 {
			wantTag = "geo-cn-s3-2"
		}
		if len(match.RuleSet) != 1 || match.RuleSet[0] != wantTag {
			t.Fatalf("server %d route_rule rule_set = %v, want [%s]", r.ServerID, match.RuleSet, wantTag)
		}
	}

	// Unique index on rule_sets.tag must be enforced.
	if err := db.Create(&model.RuleSet{Tag: "geo-cn", Type: "remote", Format: "binary", URL: "https://dup.example/x.srs"}).Error; err == nil {
		t.Fatal("expected unique index violation on duplicate rule_sets.tag")
	}

	// Idempotent no-op once server_id has been dropped.
	if err := db.Transaction(migrateSharedRuleSets); err != nil {
		t.Fatalf("idempotent re-run of migrateSharedRuleSets failed: %v", err)
	}
	if migrationReplaySafe[33] {
		t.Fatal("expected migrationReplaySafe[33] to be false")
	}
}
