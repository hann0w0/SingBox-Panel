package panel

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/config"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

// schemaMigration is one ordered, atomic application-schema change. Migration
// functions may use GORM's cross-database Migrator for DDL, but unlike the old
// unconditional AutoMigrate call they only run once and their version is
// persisted.
type schemaMigration struct {
	version uint
	name    string
	ddl     func(*gorm.DB) error
	up      func(*gorm.DB) error
	postDDL func(*gorm.DB) error
}

var applicationMigrations = []schemaMigration{
	{
		version: 1,
		name:    "baseline schema",
		up: func(tx *gorm.DB) error {
			return tx.AutoMigrate(model.AllModels()...)
		},
	},
	{
		version: 2,
		name:    "node traffic accounting",
		up: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&model.Server{})
		},
	},
	{
		version: 3,
		name:    "multi-user credential seeds",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.User{}) },
		up: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "mysql" {
				if err := tx.AutoMigrate(&model.User{}); err != nil {
					return err
				}
			}
			var users []model.User
			if err := tx.Where("proxy_token = '' OR proxy_token IS NULL").Find(&users).Error; err != nil {
				return err
			}
			for i := range users {
				if err := tx.Model(&model.User{}).Where("id = ?", users[i].ID).
					Update("proxy_token", randHex(32)).Error; err != nil {
					return err
				}
			}
			// Preserve every pre-feature inbound as single-credential. Multi-user
			// is opt-in after upgrade and never silently changes live credentials.
			return migrateSingleUserInbounds(tx)
		},
	},
	{
		version: 4,
		name:    "traffic records",
		up: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&model.Server{}, &model.TrafficRecord{})
		},
	},
	{
		version: 5,
		name:    "traffic connection counters",
		up: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&model.Server{}, &model.TrafficRecord{})
		},
	},
	{
		version: 6,
		name:    "traffic rate samples",
		up: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&model.TrafficRecord{})
		},
	},
	{
		version: 7,
		name:    "custom subscription nodes",
		up: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&model.CustomNode{})
		},
	},
	{
		version: 8,
		name:    "custom node multi-user + structured nodes",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.CustomNode{}) },
		up: func(tx *gorm.DB) error {
			legacyUserID := tx.Migrator().HasColumn(&model.CustomNode{}, "user_id")
			if tx.Dialector.Name() != "mysql" {
				if err := tx.AutoMigrate(&model.CustomNode{}); err != nil {
					return err
				}
			}
			if !legacyUserID {
				return nil
			}
			// v7 stored a single user_id; carry it over to the new user_ids array.
			var nodes []model.CustomNode
			if err := tx.Find(&nodes).Error; err != nil {
				return err
			}
			for i := range nodes {
				old := struct{ UserID *uint }{}
				if err := tx.Table("custom_nodes").Where("id = ?", nodes[i].ID).Select("user_id").Scan(&old).Error; err != nil {
					return err
				}
				if old.UserID != nil {
					nodes[i].UserIDs = []uint{*old.UserID}
					if err := tx.Model(&nodes[i]).Select("UserIDs").Updates(&nodes[i]).Error; err != nil {
						return err
					}
				}
			}
			return nil
		},
	},
	{
		version: 9,
		name:    "explicit custom node audience",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.CustomNode{}) },
		up: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "mysql" {
				if err := tx.AutoMigrate(&model.CustomNode{}); err != nil {
					return err
				}
			}
			var nodes []model.CustomNode
			if err := tx.Find(&nodes).Error; err != nil {
				return err
			}
			for i := range nodes {
				nodes[i].AllUsers = len(nodes[i].UserIDs) == 0
				nodes[i].ExcludedUserIDs = []uint{}
				if err := tx.Model(&nodes[i]).Select("AllUsers", "ExcludedUserIDs").Updates(&nodes[i]).Error; err != nil {
					return err
				}
			}
			return nil
		},
	},
	{
		version: 10,
		name:    "custom node groups",
		up: func(tx *gorm.DB) error {
			// AutoMigrate adds the new group column (and its index) to the
			// existing custom_nodes table; existing rows keep an empty group.
			return tx.AutoMigrate(&model.CustomNode{})
		},
	},
	{
		version: 11,
		name:    "saved custom node subscriptions",
		up: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&model.CustomNodeSubscription{}, &model.CustomNode{})
		},
	},
	{
		version: 12,
		name:    "subscription node name rewrite rules",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.CustomNodeSubscription{}, &model.CustomNode{}) },
		up: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "mysql" {
				if err := tx.AutoMigrate(&model.CustomNodeSubscription{}, &model.CustomNode{}); err != nil {
					return err
				}
			}
			// Existing managed nodes predate SourceName. Their current display
			// name is the only trustworthy source value available at migration
			// time; seed it once so later rule edits are deterministic.
			return tx.Model(&model.CustomNode{}).
				Where("subscription_id IS NOT NULL AND (source_name = '' OR source_name IS NULL)").
				UpdateColumn("source_name", gorm.Expr("name")).Error
		},
	},
	{
		version: 13,
		name:    "subscription protocol filtering",
		up: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&model.CustomNode{})
		},
	},
	{
		version: 14,
		name:    "per-user node subscription order",
		up: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&model.UserNodeOrder{})
		},
	},
	{
		version: 15,
		name:    "per-user node order compatibility",
		up: func(tx *gorm.DB) error {
			// Version 15 was briefly used by the removed per-user alias feature.
			// Keep the migration number recognized so databases that already
			// applied it remain compatible. The obsolete column is harmless and
			// intentionally left in place instead of performing destructive DDL.
			return nil
		},
	},
	{
		version: 16,
		name:    "normalized account identifiers",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.User{}) },
		up: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "mysql" {
				if err := tx.AutoMigrate(&model.User{}); err != nil {
					return err
				}
			}
			var users []model.User
			if err := tx.Order("id").Find(&users).Error; err != nil {
				return err
			}
			seen := make(map[string]uint, len(users))
			for i := range users {
				display, normalized, err := validateUsername(users[i].Email)
				if err != nil {
					return fmt.Errorf("user %d has an invalid username: %w", users[i].ID, err)
				}
				if prior := seen[normalized]; prior != 0 {
					return fmt.Errorf("users %d and %d have the same case-insensitive username %q", prior, users[i].ID, display)
				}
				seen[normalized] = users[i].ID
				if err := tx.Model(&model.User{}).Where("id = ?", users[i].ID).
					Updates(map[string]any{"email": display, "email_normalized": normalized}).Error; err != nil {
					return err
				}
			}
			return nil
		},
	},
	{
		version: 17,
		name:    "legacy server credential schema",
		up: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&model.Server{})
		},
	},
	{
		version: 18,
		name:    "remove obsolete administrator event records",
		up: func(tx *gorm.DB) error {
			if tx.Migrator().HasTable("audit_events") {
				if err := tx.Migrator().DropTable("audit_events"); err != nil {
					return err
				}
			}
			// Normalize the historical v17 ledger description while retaining its
			// version so databases that already applied it remain compatible.
			return tx.Model(&model.SchemaMigration{}).Where("version = ?", 17).
				Update("name", "legacy server credential schema").Error
		},
	},
	{
		version: 19,
		name:    "stable agent credential normalization",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.Server{}) },
		up: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "mysql" {
				if err := tx.AutoMigrate(&model.Server{}); err != nil {
					return err
				}
			}
			var servers []model.Server
			if err := tx.Select("id", "agent_token").Find(&servers).Error; err != nil {
				return err
			}
			for i := range servers {
				if strings.TrimSpace(servers[i].AgentToken) == "" {
					if err := tx.Model(&model.Server{}).Where("id = ?", servers[i].ID).
						Update("agent_token", randHex(24)).Error; err != nil {
						return err
					}
				}
			}
			return nil
		},
	},
	{
		version: 20,
		name:    "remove legacy agent credential state",
		up: func(tx *gorm.DB) error {
			if tx.Dialector.Name() == "sqlite" {
				if tx.Migrator().HasColumn("servers", "agent_token_pending") {
					if err := tx.Exec(`DROP INDEX IF EXISTS "idx_servers_agent_token_pending"`).Error; err != nil {
						return err
					}
					if err := tx.Exec(`ALTER TABLE "servers" DROP COLUMN "agent_token_pending"`).Error; err != nil {
						return fmt.Errorf("drop servers.agent_token_pending: %w", err)
					}
				}
				if tx.Migrator().HasColumn("servers", "agent_token_revoked") {
					if err := tx.Exec(`DROP INDEX IF EXISTS "idx_servers_agent_token_revoked"`).Error; err != nil {
						return err
					}
					if err := tx.Exec(`ALTER TABLE "servers" DROP COLUMN "agent_token_revoked"`).Error; err != nil {
						return fmt.Errorf("drop servers.agent_token_revoked: %w", err)
					}
				}
			} else {
				for _, column := range []string{"agent_token_pending", "agent_token_revoked"} {
					if tx.Migrator().HasColumn("servers", column) {
						if err := tx.Migrator().DropColumn("servers", column); err != nil {
							return fmt.Errorf("drop servers.%s: %w", column, err)
						}
					}
				}
			}
			return tx.Model(&model.SchemaMigration{}).Where("version = ?", 17).
				Update("name", "legacy server credential schema").Error
		},
	},
	{
		version: 21,
		name:    "single-user SOCKS inbounds",
		up:      migrateSOCKSSingleUserInbounds,
	},
	{
		version: 22,
		name:    "traffic hourly rollups, server quotas and usage tracking",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.TrafficHourly{}, &model.SubscriptionFetch{}, &model.User{}, &model.Server{}) },
		up: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "mysql" {
				if err := tx.AutoMigrate(&model.TrafficHourly{}, &model.SubscriptionFetch{}, &model.User{}, &model.Server{}); err != nil {
					return err
				}
			}
			if err := tx.Model(&model.Server{}).Where("traffic_reset_day IS NULL OR traffic_reset_day < 1 OR traffic_reset_day > 31").
				Update("traffic_reset_day", 1).Error; err != nil {
				return err
			}
			return backfillTrafficHourly(tx)
		},
	},
	{
		version: 23,
		name:    "per-user traffic hourly table",
		up: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&model.TrafficUserHourly{})
		},
	},
	{
		version: 24,
		name:    "per-user custom node display names",
		up: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&model.UserNodeOrder{})
		},
	},
	{
		version: 25,
		name:    "persistent proxy traffic identities",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.UserTrafficIdentity{}) },
		up:      migrateUserTrafficIdentities,
	},
	{
		version: 26,
		name:    "acknowledged timestamped traffic reports",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.TrafficReportCursor{}) },
	},
	{
		version: 27,
		name:    "subscription fetch IP history index",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.SubscriptionFetch{}) },
	},
	{
		version: 28,
		name:    "persistent inbound traffic tag identities",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.InboundTrafficIdentity{}) },
		up:      migrateInboundTrafficIdentities,
	},
	{
		version: 29,
		name:    "managed subscription node enabled preference",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.CustomNode{}) },
		up: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "mysql" {
				if err := tx.AutoMigrate(&model.CustomNode{}); err != nil {
					return err
				}
			}
			// Later versions removed the per-node switch entirely, so a fresh
			// database never creates these columns. Only backfill a database
			// that still carries them.
			if !tx.Migrator().HasColumn("custom_nodes", "user_enabled") ||
				!tx.Migrator().HasColumn("custom_nodes", "enabled") ||
				!tx.Migrator().HasColumn("custom_node_subscriptions", "enabled") {
				return nil
			}
			// An enabled source's disabled nodes were switched off individually.
			// Disabled sources erased that distinction, so retain the old behavior
			// of enabling those nodes when the source is turned on again.
			return tx.Exec(`UPDATE custom_nodes SET user_enabled = false
				WHERE enabled = false AND subscription_id IN
				(SELECT id FROM custom_node_subscriptions WHERE enabled = true)`).Error
		},
	},
	{
		version: 30,
		name:    "durable subscription credential synchronization",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.Server{}) },
	},
	{
		version: 31,
		name:    "explicit external subscription sync status",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.CustomNodeSubscription{}) },
	},
	{
		version: 32,
		name:    "outbounds imported from panel nodes",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.Outbound{}) },
	},
	{
		version: 33,
		name:    "shared rule sets with per-server assignment",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.ServerRuleSet{}) },
		up:      migrateSharedRuleSets,
		postDDL: finalizeSharedRuleSetsMySQLDDL,
	},
	{
		version: 34,
		name:    "prune unreferenced rule-set assignments",
		up:      pruneUnreferencedRuleSetAssignments,
	},
	{
		version: 35,
		name:    "user private outbounds",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.Outbound{}) },
	},
	{
		version: 36,
		name:    "detach user private outbounds from entry servers",
		up:      detachUserPrivateOutbounds,
	},
	{
		version: 37,
		name:    "user forward derived nodes",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.UserForward{}) },
		up:      migrateUserForwards,
	},
	{
		version: 38,
		name:    "user forwarding permission",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.User{}) },
	},
	{
		version: 39,
		name:    "drop retired custom node switches",
		up:      dropRetiredCustomNodeSwitches,
	},
	{
		version: 40,
		name:    "agent dual stack public addresses",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.Server{}) },
	},
	{
		version: 41,
		name:    "config residual for hand-written fields",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.Server{}) },
	},
	{
		version: 42,
		name:    "editable imported configurations with stable overlays",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.Server{}) },
		up: func(tx *gorm.DB) error {
			if !tx.Migrator().HasColumn(&model.Server{}, "config_overlay") {
				if err := tx.AutoMigrate(&model.Server{}); err != nil {
					return err
				}
			}
			if err := migrateRawConfigOverlays(tx); err != nil {
				return err
			}
			return migrateManagedConfigOverlays(tx)
		},
	},
	{
		version: 43,
		name:    "server log level and staged configuration revisions",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.Server{}) },
	},
	{
		version: 44,
		name:    "expand mysql json text columns to longtext",
		up: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "mysql" {
				return nil
			}
			for _, stmt := range []string{
				"ALTER TABLE `servers` MODIFY COLUMN `raw_config` LONGTEXT",
				"ALTER TABLE `servers` MODIFY COLUMN `config_residual` LONGTEXT",
				"ALTER TABLE `servers` MODIFY COLUMN `config_overlay` LONGTEXT",
				"ALTER TABLE `inbounds` MODIFY COLUMN `settings` LONGTEXT",
				"ALTER TABLE `outbounds` MODIFY COLUMN `settings` LONGTEXT",
				"ALTER TABLE `route_rules` MODIFY COLUMN `match` LONGTEXT",
				"ALTER TABLE `custom_nodes` MODIFY COLUMN `params` LONGTEXT",
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	},
	{
		version: 45,
		name:    "traffic report cursor retention timestamp",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.TrafficReportCursor{}) },
		up: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "mysql" {
				if err := tx.AutoMigrate(&model.TrafficReportCursor{}); err != nil {
					return err
				}
			}
			now := time.Now().UTC()
			return tx.Model(&model.TrafficReportCursor{}).
				Where("updated_at IS NULL OR updated_at <= ?", time.Date(1970, 1, 2, 0, 0, 0, 0, time.UTC)).
				UpdateColumn("updated_at", now).Error
		},
	},
	{
		version: 46,
		name:    "widen custom node link column to text",
		up: func(tx *gorm.DB) error {
			switch tx.Dialector.Name() {
			case "mysql":
				return tx.Exec("ALTER TABLE `custom_nodes` MODIFY COLUMN `link` TEXT").Error
			case "postgres":
				return tx.Exec(`ALTER TABLE "custom_nodes" ALTER COLUMN "link" TYPE TEXT`).Error
			default:
				return nil
			}
		},
	},
	{
		version: 47,
		name:    "persist staged cross-server routing retentions",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.StagedRoutingRetention{}) },
	},
	{
		version: 48,
		name:    "add inbound sort order",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.Inbound{}) },
	},
	{
		version: 49,
		name:    "add user traffic quota settings",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.User{}) },
	},
	{
		version: 50,
		name:    "host hardware metrics and host traffic tables",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.Server{}, &model.HostTrafficRecord{}, &model.HostTrafficHourly{}) },
		up: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "mysql" {
				if err := tx.AutoMigrate(&model.Server{}, &model.HostTrafficRecord{}, &model.HostTrafficHourly{}); err != nil {
					return err
				}
			}
			if err := tx.Model(&model.Server{}).Where("host_traffic_reset_day IS NULL OR host_traffic_reset_day < 1 OR host_traffic_reset_day > 31").
				Update("host_traffic_reset_day", 1).Error; err != nil {
				return err
			}
			return tx.Model(&model.Server{}).Where("host_traffic_calc_mode IS NULL OR host_traffic_calc_mode = ''").
				Update("host_traffic_calc_mode", model.TrafficCalcBoth).Error
		},
	},
	{
		version: 51,
		name:    "per-direction host traffic cycle adjustments",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.Server{}) },
	},
	{
		version: 52,
		name:    "global latency monitor tasks and records",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.LatencyTask{}, &model.LatencyRecord{}) },
	},
	{
		version: 53,
		name:    "panel operation and error event logs",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.PanelEvent{}) },
	},
	{
		version: 54,
		name:    "server sing-box process uptime",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.Server{}) },
	},
	{
		version: 55,
		name:    "user forward bypass_server_routes option",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.UserForward{}) },
	},
	{
		version: 56,
		name:    "decoupled user landing nodes",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.UserNode{}, &model.UserForward{}) },
		up:      migrateUserLandingNodes,
	},
	{
		version: 57,
		name:    "relational user access grant tables",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.UserServerGrant{}, &model.UserInboundGrant{}, &model.UserCustomNodeGrant{}) },
		up:      migrateUserAccessGrants,
	},
	{
		version: 58,
		name:    "ddns providers and records",
		up:      func(tx *gorm.DB) error { return tx.AutoMigrate(&model.DDNSProvider{}, &model.DDNSRecord{}) },
	},
	{
		version: 59,
		name:    "host traffic reset timezone and hour",
		ddl:     func(db *gorm.DB) error { return db.AutoMigrate(&model.Server{}) },
		up: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "mysql" {
				if err := tx.AutoMigrate(&model.Server{}); err != nil {
					return err
				}
			}
			if err := tx.Model(&model.Server{}).Where("host_traffic_timezone IS NULL OR host_traffic_timezone = ''").
				Update("host_traffic_timezone", "UTC").Error; err != nil {
				return err
			}
			return tx.Model(&model.Server{}).Where("host_traffic_reset_hour IS NULL OR host_traffic_reset_hour < 0 OR host_traffic_reset_hour > 23").
				Update("host_traffic_reset_hour", 0).Error
		},
	},
}

// migrationReplaySafe records whether an interrupted attempt of each migration
// may be retried automatically.
//
// SQLite never needs a retry: runSchemaMigrations writes a consistent snapshot
// to "<db>.backups" before the first schema write, so a dirty ledger stays fatal
// and the operator restores that snapshot.
//
// MySQL and Postgres are different: their DDL commits implicitly, so a failed
// migration leaves a partially applied schema that no transaction can roll back
// and there is no snapshot to fall back to. Refusing to start forever would
// leave the deployment with no supported way forward, so a migration whose `up`
// is genuinely idempotent is replayed instead.
//
// Every version must be listed explicitly — TestMigrationReplaySafetyIsExplicit
// fails when a new migration records no decision — so a future migration cannot
// silently inherit either policy.
var migrationReplaySafe = map[uint]bool{
	1:  true,  // AutoMigrate of every model: idempotent DDL
	2:  true,  // AutoMigrate
	3:  true,  // skips inbounds that already carry single-user credentials
	4:  true,  // AutoMigrate
	5:  true,  // AutoMigrate
	6:  true,  // AutoMigrate
	7:  true,  // AutoMigrate
	8:  true,  // HasColumn guard: a retry only runs AutoMigrate
	9:  false, // rewrites every node's audience, discarding later administrator edits
	10: true,  // AutoMigrate
	11: true,  // AutoMigrate
	12: true,  // only fills source_name where it is still empty
	13: true,  // AutoMigrate
	14: true,  // AutoMigrate
	15: true,  // no-op compatibility migration
	16: true,  // recomputes the same normalized identifiers
	17: true,  // AutoMigrate
	18: true,  // guarded DROP TABLE plus a ledger description update
	19: true,  // only fills empty agent tokens
	20: true,  // HasColumn-guarded DROP COLUMN plus a ledger description update
	21: true,  // skips inbounds that are no longer multi-user
	22: true,  // AutoMigrate plus a rollup rebuilt from scratch
	23: true,  // AutoMigrate
	24: true,  // AutoMigrate
	25: true,  // AutoMigrate plus insert-only legacy traffic identity bindings
	26: true,  // AutoMigrate of report receipts
	27: true,  // AutoMigrate of subscription history index
	28: true,  // AutoMigrate plus insert-only inbound traffic tag bindings
	29: false, // backfill could overwrite a later change to an individual node switch
	30: true,  // AutoMigrate of durable credential synchronization revisions
	31: true,  // AutoMigrate of external subscription sync status
	32: true,  // AutoMigrate adds nullable outbound source columns
	33: false, // deduplicates/renames legacy per-server rule sets and drops server_id before unique index; partial rename before route_rules update is not replay-safe after DDL commit
	34: true,  // only removes assignments no saved route rule references
	35: true,  // AutoMigrate adds the user-private outbound owner column
	36: true,  // moves private exits to server_id=0 and suffixes duplicate tags
	37: true,  // AutoMigrate of user-owned forward definitions
	38: true,  // AutoMigrate adds the opt-in forwarding permission
	39: true,  // HasColumn-guarded DROP COLUMN of the retired node switches
	40: true,  // AutoMigrate of agent dual stack address columns
	41: true,  // AutoMigrate adds the config residual column
	42: true,  // only initializes raw servers without an overlay, in a transaction
	43: true,  // AutoMigrate adds server log_level and staged config revision columns
	44: true,  // MySQL LONGTEXT widening is idempotent and a no-op on SQLite/Postgres
	45: true,  // AutoMigrate adds nullable updated_at and backfills unset cursor timestamps
	46: true,  // widening custom_nodes.link to TEXT is idempotent across MySQL/Postgres and a no-op on SQLite
	47: true,  // AutoMigrate of staged_routing_retentions is idempotent across SQLite/MySQL/Postgres
	48: true,  // AutoMigrate adds inbound sort column with default zero
	49: true,  // AutoMigrate adds user traffic quota columns with zero/default values
	50: true,  // AutoMigrate adds host hardware/traffic columns and host traffic tables
	51: true,  // AutoMigrate adds upload/download cycle adjustment columns
	52: true,  // AutoMigrate creates latency_tasks and latency_records tables
	53: true,  // AutoMigrate creates panel_events table
	54: true,  // AutoMigrate adds server singbox_uptime column with default zero
	55: true,  // AutoMigrate adds user_forwards.bypass_server_routes column with default false
	56: true,  // idempotent backfill of private outbounds into decoupled user_nodes table
	57: true,  // idempotent backfill of user/custom-node JSON grant arrays into relational grant tables
	58: true,  // AutoMigrate creates ddns_providers and ddns_records tables
	59: true,  // AutoMigrate adds host_traffic_timezone and host_traffic_reset_hour with defaults
}

// dropRetiredCustomNodeSwitches removes the per-node and per-subscription
// enabled flags. Assignment and visibility are now decided only by the audience
// list and subscription rules, so keeping a switch column would let an upgraded
// database filter out rows that the current code assumes are always live.
func dropRetiredCustomNodeSwitches(tx *gorm.DB) error {
	// SQLite refuses to drop an indexed column, and both flags were indexed.
	if tx.Dialector.Name() == "sqlite" {
		for _, index := range []string{"idx_custom_nodes_enabled", "idx_custom_node_subscriptions_enabled"} {
			if err := tx.Exec(`DROP INDEX IF EXISTS "` + index + `"`).Error; err != nil {
				return fmt.Errorf("drop index %s: %w", index, err)
			}
		}
	}
	for _, column := range []string{"enabled", "user_enabled"} {
		if !tx.Migrator().HasColumn("custom_nodes", column) {
			continue
		}
		if tx.Dialector.Name() == "sqlite" {
			if err := tx.Exec(`ALTER TABLE "custom_nodes" DROP COLUMN "` + column + `"`).Error; err != nil {
				return fmt.Errorf("drop custom_nodes.%s: %w", column, err)
			}
			continue
		}
		if err := tx.Migrator().DropColumn("custom_nodes", column); err != nil {
			return fmt.Errorf("drop custom_nodes.%s: %w", column, err)
		}
	}
	if tx.Migrator().HasColumn("custom_node_subscriptions", "enabled") {
		if tx.Dialector.Name() == "sqlite" {
			if err := tx.Exec(`ALTER TABLE "custom_node_subscriptions" DROP COLUMN "enabled"`).Error; err != nil {
				return fmt.Errorf("drop custom_node_subscriptions.enabled: %w", err)
			}
		} else if err := tx.Migrator().DropColumn("custom_node_subscriptions", "enabled"); err != nil {
			return fmt.Errorf("drop custom_node_subscriptions.enabled: %w", err)
		}
	}
	return nil
}

// detachUserPrivateOutbounds upgrades the first private-exit shape, where an
// exit belonged to one entry server, to credential-only storage. Existing
// forwarding rules keep working because they reference the outbound by tag.
// Duplicate tags are suffixed deterministically and their rules follow the
// renamed exit, so configs never contain two outbounds with the same tag.
func detachUserPrivateOutbounds(tx *gorm.DB) error {
	var rows []model.Outbound
	if err := tx.Where("owner_user_id <> 0").Order("id").Find(&rows).Error; err != nil {
		return err
	}
	used := make(map[string]bool)
	var sharedTags []string
	if err := tx.Model(&model.Outbound{}).Where("owner_user_id = 0").Pluck("tag", &sharedTags).Error; err != nil {
		return err
	}
	for _, tag := range sharedTags {
		used[tag] = true
	}
	for _, row := range rows {
		serverIDs := []uint{}
		if row.ServerID != 0 {
			serverIDs = append(serverIDs, row.ServerID)
		}
		var rules []model.RouteRule
		if err := tx.Where("outbound = ? AND server_id IN ?", row.Tag, normalizedIDs(serverIDs)).Find(&rules).Error; err != nil {
			return err
		}
		nextTag := row.Tag
		for suffix := 2; used[nextTag] || builtinOutboundTags[nextTag]; suffix++ {
			nextTag = fitTagWithSuffix(row.Tag, fmt.Sprintf("-%d", suffix), 64)
		}
		used[nextTag] = true
		if nextTag != row.Tag {
			for _, rule := range rules {
				if err := tx.Model(&model.RouteRule{}).Where("id = ?", rule.ID).Update("outbound", nextTag).Error; err != nil {
					return err
				}
			}
		}
		if row.ServerID != 0 || nextTag != row.Tag {
			if err := tx.Model(&model.Outbound{}).Where("id = ?", row.ID).
				Updates(map[string]any{"server_id": 0, "tag": nextTag}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// migrateUserForwards converts pre-v37 auth_user route rules that were created
// by the member console into explicit forward records. Runtime config no longer
// derives forwarded nodes from ad-hoc rules, so without this step an existing
// subscription would silently lose its derived node after upgrading.
func migrateUserForwards(tx *gorm.DB) error {
	if tx.Dialector.Name() != "mysql" {
		if err := tx.AutoMigrate(&model.UserForward{}); err != nil {
			return err
		}
	}
	var rules []model.RouteRule
	if err := tx.Where("outbound NOT IN ?", []string{"direct", "block", "reject", "sniff", "hijack-dns"}).Order("id").Find(&rules).Error; err != nil {
		return err
	}
	for _, rule := range rules {
		var match singbox.RuleInput
		if len(rule.Match) == 0 || json.Unmarshal(rule.Match, &match) != nil ||
			len(match.AuthUser) != 1 || len(match.Inbound) != 1 ||
			!strings.HasPrefix(match.AuthUser[0], proxyTrafficNamePrefix) {
			continue
		}
		var identity model.UserTrafficIdentity
		if err := tx.Where("server_id = ? AND name = ?", rule.ServerID, match.AuthUser[0]).First(&identity).Error; err != nil {
			continue
		}
		var outbound model.Outbound
		if err := tx.Where("server_id = 0 AND owner_user_id = ? AND tag = ?", identity.UserID, rule.Outbound).First(&outbound).Error; err != nil {
			continue
		}
		var inbound model.Inbound
		if err := tx.Where("server_id = ? AND tag = ?", rule.ServerID, match.Inbound[0]).First(&inbound).Error; err != nil {
			continue
		}
		var count int64
		if err := tx.Model(&model.UserForward{}).
			Where("user_id = ? AND server_id = ? AND inbound_id = ? AND outbound_id = ?", identity.UserID, rule.ServerID, inbound.ID, outbound.ID).
			Count(&count).Error; err != nil {
			return err
		}
		var forward model.UserForward
		if count > 0 {
			if err := tx.Where("user_id = ? AND server_id = ? AND inbound_id = ? AND outbound_id = ?",
				identity.UserID, rule.ServerID, inbound.ID, outbound.ID).Order("id").First(&forward).Error; err != nil {
				return err
			}
		} else {
			forward = model.UserForward{
				UserID: identity.UserID, ServerID: rule.ServerID, InboundID: inbound.ID, OutboundID: outbound.ID,
				Remark: rule.Remark,
			}
			if err := tx.Create(&forward).Error; err != nil {
				return err
			}
		}
		// The old rule used the account's original identity, which must keep
		// routing exactly as before. Move that rule onto a materialized forward
		// first, then replace its target with the newly-derived credential.
		var user model.User
		if err := tx.Select("id", "proxy_token", "sub_token").First(&user, identity.UserID).Error; err != nil {
			return err
		}
		match.AuthUser = []string{forwardTrafficName(&user, forward.ID)}
		raw, err := json.Marshal(match)
		if err != nil {
			return err
		}
		if err := tx.Model(&model.RouteRule{}).Where("id = ?", rule.ID).Update("match", model.JSONText(raw)).Error; err != nil {
			return err
		}
	}
	return nil
}

// runSchemaMigrations applies every pending migration in order. If any
// migration fails the transaction is rolled back and InitDB returns the error,
// so the panel never starts on a partially-upgraded schema.
//
// On a database that commits DDL implicitly a known idempotent migration is
// retried instead of failing forever; see migrationReplaySafe.
func fitTagWithSuffix(base, suffix string, maxBytes int) string {
	limit := maxBytes - len(suffix)
	if limit < 0 {
		limit = 0
	}
	if len(base) <= limit {
		return base + suffix
	}
	var out []rune
	bytes := 0
	for _, r := range base {
		n := len(string(r))
		if bytes+n > limit {
			break
		}
		out = append(out, r)
		bytes += n
	}
	return string(out) + suffix
}

func runSchemaMigrations(db *gorm.DB, cfg config.DatabaseConfig) error {
	fileDatabase := strings.EqualFold(cfg.Driver, "sqlite") || cfg.Driver == ""
	if !fileDatabase {
		return db.Connection(func(connDB *gorm.DB) error {
			// db.Connection returns a session with clone=0; wrap with NewDB so
			// queries never leak Statement.Table/Model into subsequent calls.
			pinned := connDB.Session(&gorm.Session{NewDB: true})
			release, err := acquireMigrationAdvisoryLock(pinned)
			if err != nil {
				return err
			}
			defer release()
			return runSchemaMigrationsLocked(pinned, cfg, false)
		})
	}
	return runSchemaMigrationsLocked(db, cfg, true)
}

func acquireMigrationAdvisoryLock(connDB *gorm.DB) (func(), error) {
	switch connDB.Dialector.Name() {
	case "mysql":
		const lockName = "singbox_panel_schema_migrations"
		var got *int
		if err := connDB.Raw("SELECT GET_LOCK(?, 60)", lockName).Scan(&got).Error; err != nil {
			return nil, fmt.Errorf("acquire mysql migration lock: %w", err)
		}
		if got == nil || *got != 1 {
			return nil, fmt.Errorf("timed out waiting for mysql schema migration lock")
		}
		return func() {
			var released *int
			_ = connDB.Raw("SELECT RELEASE_LOCK(?)", lockName).Scan(&released).Error
		}, nil
	case "postgres":
		const lockKey int64 = 648921735401
		if err := connDB.Exec("SELECT pg_advisory_lock(?)", lockKey).Error; err != nil {
			return nil, fmt.Errorf("acquire postgres migration lock: %w", err)
		}
		return func() {
			_ = connDB.Exec("SELECT pg_advisory_unlock(?)", lockKey).Error
		}, nil
	default:
		return func() {}, nil
	}
}

func runSchemaMigrationsLocked(db *gorm.DB, cfg config.DatabaseConfig, fileDatabase bool) error {
	migrations, err := validateMigrations(applicationMigrations)
	if err != nil {
		return err
	}

	applied, hasVersionTable, replay, err := validateSchemaMigrationHistory(db, migrations, !fileDatabase)
	if err != nil {
		return err
	}
	if replay != nil {
		log.Printf("retrying interrupted schema migration %d (%s): %s commits DDL implicitly and this migration is idempotent", replay.version, replay.name, cfg.Driver)
		if err := db.Where("version = ?", replay.version).Delete(&model.SchemaMigration{}).Error; err != nil {
			return fmt.Errorf("clear interrupted schema migration %d: %w", replay.version, err)
		}
	}

	pending := make([]schemaMigration, 0, len(migrations))
	for _, migration := range migrations {
		if !applied[migration.version] {
			pending = append(pending, migration)
		}
	}
	if len(pending) == 0 {
		return nil
	}

	// Unless the operator explicitly opts out, take a consistent SQLite snapshot
	// before the first schema write and abort if that promised backup fails.
	if fileDatabase && !cfg.SkipMigrationBackup {
		backup, err := backupSQLiteBeforeMigration(db, cfg.DSN, pending[len(pending)-1].version)
		if err != nil {
			return fmt.Errorf("backup sqlite before migration: %w", err)
		}
		if backup != "" {
			log.Printf("database backup created: %s", backup)
		}
	} else if fileDatabase {
		log.Printf("SQLite migration backup skipped by explicit configuration")
	}

	if !hasVersionTable {
		if err := db.Migrator().CreateTable(&model.SchemaMigration{}); err != nil {
			return fmt.Errorf("create schema_migrations: %w", err)
		}
	}

	for _, migration := range pending {
		dirty := model.SchemaMigration{
			Version:   migration.version,
			Name:      migration.name,
			Dirty:     true,
			AppliedAt: time.Now().UTC(),
		}
		if err := db.Create(&dirty).Error; err != nil {
			return fmt.Errorf("mark schema migration %d dirty: %w", migration.version, err)
		}
		if migration.ddl != nil && db.Dialector.Name() == "mysql" {
			if err := migration.ddl(db); err != nil {
				return fmt.Errorf("schema migration %d (%s): %w", migration.version, migration.name, err)
			}
		}
		if migration.postDDL != nil && db.Dialector.Name() == "mysql" {
			if err := db.Transaction(func(tx *gorm.DB) error {
				return migration.up(tx)
			}); err != nil {
				return fmt.Errorf("schema migration %d (%s): %w", migration.version, migration.name, err)
			}
			if err := migration.postDDL(db); err != nil {
				return fmt.Errorf("schema migration %d (%s): %w", migration.version, migration.name, err)
			}
			if err := db.Model(&model.SchemaMigration{}).Where("version = ?", migration.version).Updates(map[string]any{
				"dirty":      false,
				"applied_at": time.Now().UTC(),
			}).Error; err != nil {
				return fmt.Errorf("schema migration %d (%s): %w", migration.version, migration.name, err)
			}
		} else {
			err := db.Transaction(func(tx *gorm.DB) error {
				if err := migration.up(tx); err != nil {
					return err
				}
				return tx.Model(&model.SchemaMigration{}).Where("version = ?", migration.version).Updates(map[string]any{
					"dirty":      false,
					"applied_at": time.Now().UTC(),
				}).Error
			})
			if err != nil {
				return fmt.Errorf("schema migration %d (%s): %w", migration.version, migration.name, err)
			}
		}
		log.Printf("database schema migrated to version %d (%s)", migration.version, migration.name)
	}
	return nil
}

// validateSchemaMigrationHistory reads and validates the migration ledger
// without applying anything. Keeping this check separate lets the restore path
// reject a dirty, future, or internally inconsistent database before it can
// replace the live SQLite file.
//
// allowReplay returns an interrupted (dirty) migration so the caller can retry
// it. Callers that must never mutate an unverified database — the restore
// preflight — pass false.
func validateSchemaMigrationHistory(db *gorm.DB, migrations []schemaMigration, allowReplay bool) (map[uint]bool, bool, *schemaMigration, error) {
	hasVersionTable := db.Migrator().HasTable(&model.SchemaMigration{})
	applied := map[uint]bool{}
	var interrupted *model.SchemaMigration
	if hasVersionTable {
		var rows []model.SchemaMigration
		if err := db.Order("version").Find(&rows).Error; err != nil {
			return nil, true, nil, fmt.Errorf("read schema version: %w", err)
		}
		for _, row := range rows {
			if row.Dirty {
				if interrupted != nil {
					return nil, true, nil, fmt.Errorf("database schema has interrupted migrations %d and %d; restore the pre-migration backup before starting", interrupted.Version, row.Version)
				}
				candidate := row
				interrupted = &candidate
				// A retry re-runs this version, so it must not count as applied.
				continue
			}
			applied[row.Version] = true
		}
	}

	known := make(map[uint]schemaMigration, len(migrations))
	for _, migration := range migrations {
		known[migration.version] = migration
	}
	for version := range applied {
		if _, ok := known[version]; !ok {
			return nil, hasVersionTable, nil, fmt.Errorf("database schema version %d is newer than or unknown to this panel binary", version)
		}
	}

	var replay *schemaMigration
	if interrupted != nil {
		migration, ok := known[interrupted.Version]
		if !ok {
			return nil, hasVersionTable, nil, fmt.Errorf("interrupted schema migration %d (%s) is newer than or unknown to this panel binary", interrupted.Version, interrupted.Name)
		}
		for version := range applied {
			if version > migration.version {
				return nil, hasVersionTable, nil, fmt.Errorf("interrupted schema migration %d (%s) is followed by applied migration %d; the schema history is inconsistent", migration.version, migration.name, version)
			}
		}
		if !allowReplay || !migrationReplaySafe[migration.version] {
			return nil, hasVersionTable, nil, fmt.Errorf("database schema migration %d (%s) is marked dirty; restore the pre-migration backup before starting", migration.version, migration.name)
		}
		replay = &migration
	}

	missingEarlier := false
	for _, migration := range migrations {
		if !applied[migration.version] {
			missingEarlier = true
			continue
		}
		if missingEarlier {
			return nil, hasVersionTable, nil, fmt.Errorf("database schema history is not an ordered prefix: version %d is applied after a missing migration", migration.version)
		}
	}
	return applied, hasVersionTable, replay, nil
}

func validateMigrations(source []schemaMigration) ([]schemaMigration, error) {
	migrations := append([]schemaMigration(nil), source...)
	sort.Slice(migrations, func(i, j int) bool { return migrations[i].version < migrations[j].version })
	for i, migration := range migrations {
		if migration.version == 0 || strings.TrimSpace(migration.name) == "" || migration.up == nil {
			return nil, fmt.Errorf("invalid schema migration at index %d", i)
		}
		if i > 0 && migrations[i-1].version == migration.version {
			return nil, fmt.Errorf("duplicate schema migration version %d", migration.version)
		}
	}
	return migrations, nil
}

func sqliteFilePath(dsn string) string {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" || dsn == ":memory:" || strings.Contains(dsn, "mode=memory") {
		return ""
	}
	dsn = strings.TrimPrefix(dsn, "file:")
	if idx := strings.IndexByte(dsn, '?'); idx >= 0 {
		dsn = dsn[:idx]
	}
	return dsn
}

func backupSQLiteBeforeMigration(db *gorm.DB, dsn string, targetVersion uint) (string, error) {
	databaseFile := sqliteFilePath(dsn)
	if databaseFile == "" {
		return "", nil
	}
	// Opening a brand-new database in WAL mode creates a small, non-empty file
	// before migrations run. Back up only databases that already contain user or
	// application tables; otherwise every first boot would produce a meaningless
	// "upgrade" backup.
	var tableCount int64
	if err := db.Raw(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`).Scan(&tableCount).Error; err != nil {
		return "", err
	}
	if tableCount == 0 {
		return "", nil
	}
	info, err := os.Stat(databaseFile)
	if os.IsNotExist(err) || (err == nil && info.Size() == 0) {
		return "", nil
	}
	if err != nil {
		return "", err
	}

	backupDir := databaseFile + ".backups"
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return "", err
	}
	name := fmt.Sprintf("schema-v%d-%s.db", targetVersion, time.Now().UTC().Format("20060102T150405.000000000Z"))
	backupFile := filepath.Join(backupDir, name)
	// VACUUM INTO uses SQLite's own snapshot mechanism, so the backup is valid
	// even when the database uses WAL mode. SQLite does not accept a bind
	// parameter for the filename; quote single quotes according to SQL rules.
	quoted := strings.ReplaceAll(backupFile, "'", "''")
	if err := db.Exec("VACUUM INTO '" + quoted + "'").Error; err != nil {
		_ = os.Remove(backupFile)
		return "", err
	}
	if err := os.Chmod(backupFile, 0o600); err != nil {
		_ = os.Remove(backupFile)
		return "", err
	}
	if err := pruneSQLiteBackups(backupDir, 5); err != nil {
		log.Printf("warning: prune old SQLite migration backups: %v", err)
	}
	return backupFile, nil
}

func pruneSQLiteBackups(dir string, keep int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	type backupEntry struct {
		name string
		info os.FileInfo
	}
	backups := make([]backupEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".db") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		backups = append(backups, backupEntry{name: entry.Name(), info: info})
	}
	sort.Slice(backups, func(i, j int) bool {
		return backups[i].info.ModTime().After(backups[j].info.ModTime())
	})
	if keep < 0 {
		keep = 0
	}
	if len(backups) <= keep {
		return nil
	}
	for _, backup := range backups[keep:] {
		if err := os.Remove(filepath.Join(dir, backup.name)); err != nil {
			return err
		}
	}
	return nil
}
