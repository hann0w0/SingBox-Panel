package panel

import (
	"encoding/json"
	"fmt"
	"log"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

// migrateSingleUserInbounds converts inbounds stored back when the panel could
// provision a per-user list into single-credential ones, and fills in any
// credential those rows never had (it used to come from the panel's users).
// Persisting it here — instead of patching at generation time — keeps a node's
// credentials stable across pushes.
func migrateSingleUserInbounds(db *gorm.DB) error {
	var rows []model.Inbound
	if err := db.Find(&rows).Error; err != nil {
		return fmt.Errorf("list inbounds for credential-mode migration: %w", err)
	}
	migrated := 0
	for i := range rows {
		ib := &rows[i]
		var st singbox.InboundSettings
		if len(ib.Settings) > 0 {
			if err := json.Unmarshal(ib.Settings, &st); err != nil {
				return fmt.Errorf("decode inbound %d settings: %w", ib.ID, err)
			}
		}
		if st.SingleUser && !credentialMissing(string(ib.Type), st) {
			continue
		}
		st.SingleUser = true
		st.MultiUser = false
		if err := fillInboundSecrets(string(ib.Type), &st); err != nil {
			return fmt.Errorf("generate inbound %d credentials: %w", ib.ID, err)
		}
		blob, err := json.Marshal(st)
		if err != nil {
			return fmt.Errorf("encode inbound %d settings: %w", ib.ID, err)
		}
		if err := db.Model(&model.Inbound{}).Where("id = ?", ib.ID).
			Update("settings", model.JSONText(blob)).Error; err != nil {
			return fmt.Errorf("save inbound %d settings: %w", ib.ID, err)
		}
		migrated++
	}
	if migrated > 0 {
		log.Printf("migrated %d inbound(s) to single-credential mode", migrated)
	}
	return nil
}

// credentialMissing reports whether a single-credential inbound still lacks the
// secret its protocol needs.
func credentialMissing(typ string, s singbox.InboundSettings) bool {
	switch typ {
	case "vless", "vmess":
		return s.UUID == ""
	case "tuic":
		return s.UUID == "" || s.Password == ""
	case "trojan", "hysteria2", "hysteria", "naive", "anytls":
		return s.Password == ""
	case "shadowsocks":
		return s.SSServerPSK == ""
	case "snell":
		return s.SnellPSK == ""
	case "shadowtls":
		if s.ShadowTLSVersion == 2 {
			return s.ShadowTLSPassword == ""
		}
		return s.Password == ""
	}
	return false
}

// migrateSharedRuleSets turns per-server rule-set rows into shared definitions
// plus per-server assignments. Rows with identical connection details and tag
// collapse into one definition; rows sharing a tag with different definitions
// receive deterministic unique tags with matching route_rules references
// updated before the unique index on rule_sets.tag is created. download_detour
// stays on the assignment because outbound tags are local to each node.
func migrateSharedRuleSets(tx *gorm.DB) error {
	if tx.Dialector.Name() != "mysql" {
		if err := tx.AutoMigrate(&model.ServerRuleSet{}); err != nil {
			return err
		}
	}
	if !tx.Migrator().HasTable(&model.RuleSet{}) || !tx.Migrator().HasColumn("rule_sets", "server_id") {
		if tx.Dialector.Name() == "mysql" {
			return nil
		}
		if tx.Migrator().HasTable(&model.RuleSet{}) && tx.Migrator().HasColumn("rule_sets", "download_detour") {
			if err := dropLegacyRuleSetColumn(tx, "download_detour"); err != nil {
				return err
			}
		}
		return tx.AutoMigrate(&model.RuleSet{}, &model.ServerRuleSet{})
	}
	type legacyRuleSet struct {
		ID             uint
		ServerID       uint
		Tag            string
		Type           string
		Format         string
		URL            string
		Path           string
		DownloadDetour string
		UpdateInterval string
	}
	hasDownloadDetour := tx.Migrator().HasColumn("rule_sets", "download_detour")
	query := tx.Table("rule_sets").Order("id")
	if !hasDownloadDetour {
		query = query.Select("id, server_id, tag, type, format, url, path, update_interval")
	}
	var rows []legacyRuleSet
	if err := query.Find(&rows).Error; err != nil {
		return err
	}

	allOriginalTags := make(map[string]bool, len(rows))
	for _, row := range rows {
		allOriginalTags[row.Tag] = true
	}

	type definitionKey struct {
		Tag, Type, Format, URL, Path, UpdateInterval string
	}
	type canonicalDef struct {
		id  uint
		tag string
	}
	definitions := make(map[definitionKey]canonicalDef, len(rows))
	usedTags := make(map[string]bool, len(rows))
	deleteIDs := make([]uint, 0)
	hasRouteRules := tx.Migrator().HasTable(&model.RouteRule{})

	for _, row := range rows {
		key := definitionKey{row.Tag, row.Type, row.Format, row.URL, row.Path, row.UpdateInterval}
		def, exists := definitions[key]
		if !exists {
			def = canonicalDef{id: row.ID, tag: row.Tag}
			if usedTags[row.Tag] {
				def.tag = uniqueMigratedRuleSetTag(row.Tag, row.ServerID, allOriginalTags, usedTags)
				if err := tx.Table("rule_sets").Where("id = ?", row.ID).Update("tag", def.tag).Error; err != nil {
					return err
				}
			}
			usedTags[def.tag] = true
			definitions[key] = def
		} else {
			deleteIDs = append(deleteIDs, row.ID)
		}

		if def.tag != row.Tag && row.ServerID != 0 && hasRouteRules {
			if err := renameServerRouteRuleSetRefs(tx, row.ServerID, row.Tag, def.tag); err != nil {
				return err
			}
		}

		if row.ServerID != 0 {
			assignment := model.ServerRuleSet{
				ServerID:       row.ServerID,
				RuleSetID:      def.id,
				DownloadDetour: row.DownloadDetour,
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&assignment).Error; err != nil {
				return err
			}
		}
	}

	if len(deleteIDs) > 0 {
		if err := tx.Table("rule_sets").Where("id IN ?", deleteIDs).Delete(&model.RuleSet{}).Error; err != nil {
			return err
		}
	}

	if tx.Dialector.Name() == "mysql" {
		return nil
	}
	return finalizeSharedRuleSetsDDL(tx)
}

func finalizeSharedRuleSetsMySQLDDL(db *gorm.DB) error {
	return finalizeSharedRuleSetsDDL(db)
}

func finalizeSharedRuleSetsDDL(tx *gorm.DB) error {
	if err := tx.AutoMigrate(&model.RuleSet{}, &model.ServerRuleSet{}); err != nil {
		return err
	}
	if tx.Migrator().HasColumn("rule_sets", "server_id") {
		if err := dropLegacyRuleSetColumn(tx, "server_id"); err != nil {
			return err
		}
	}
	if tx.Migrator().HasColumn("rule_sets", "download_detour") {
		if err := dropLegacyRuleSetColumn(tx, "download_detour"); err != nil {
			return err
		}
	}
	return nil
}

func dropLegacyRuleSetColumn(tx *gorm.DB, column string) error {
	if tx.Dialector.Name() == "sqlite" {
		if column == "server_id" {
			if err := tx.Exec(`DROP INDEX IF EXISTS "idx_rule_sets_server_id"`).Error; err != nil {
				return fmt.Errorf("drop index idx_rule_sets_server_id: %w", err)
			}
		}
		return tx.Exec(`ALTER TABLE "rule_sets" DROP COLUMN "` + column + `"`).Error
	}
	return tx.Migrator().DropColumn("rule_sets", column)
}

func uniqueMigratedRuleSetTag(baseTag string, serverID uint, reserved, used map[string]bool) string {
	const maxLen = 64
	suffixBase := fmt.Sprintf("-s%d", serverID)
	if serverID == 0 {
		suffixBase = "-dup"
	}
	fit := func(base, suffix string) string {
		limit := maxLen - len(suffix)
		if limit < 0 {
			limit = 0
		}
		if len(base) <= limit {
			return base + suffix
		}
		runes := []rune(base)
		var out []rune
		bytes := 0
		for _, r := range runes {
			n := len(string(r))
			if bytes+n > limit {
				break
			}
			out = append(out, r)
			bytes += n
		}
		return string(out) + suffix
	}
	candidate := fit(baseTag, suffixBase)
	if !used[candidate] && !reserved[candidate] {
		return candidate
	}
	for n := 2; ; n++ {
		candidate = fit(baseTag, fmt.Sprintf("%s-%d", suffixBase, n))
		if !used[candidate] && !reserved[candidate] {
			return candidate
		}
	}
}

func renameServerRouteRuleSetRefs(tx *gorm.DB, serverID uint, oldTag, newTag string) error {
	var rules []model.RouteRule
	if err := tx.Where("server_id = ?", serverID).Order("id").Find(&rules).Error; err != nil {
		return err
	}
	for i := range rules {
		var rule singbox.RuleInput
		if len(rules[i].Match) == 0 || json.Unmarshal(rules[i].Match, &rule) != nil {
			continue
		}
		var changed bool
		rule.RuleSet, changed = replaceString(rule.RuleSet, oldTag, newTag)
		if !changed {
			continue
		}
		raw, err := json.Marshal(rule)
		if err != nil {
			return err
		}
		if err := tx.Model(&model.RouteRule{}).Where("id = ?", rules[i].ID).Update("match", model.JSONText(raw)).Error; err != nil {
			return err
		}
	}
	return nil
}

// pruneUnreferencedRuleSetAssignments repairs data written while assignments
// were treated as independent editor state. Rule sets are included in a node's
// config only while a saved route rule names them, so removing leftover rows
// makes the database invariant true immediately after upgrade.
func pruneUnreferencedRuleSetAssignments(tx *gorm.DB) error {
	var serverIDs []uint
	if err := tx.Model(&model.Server{}).Order("id").Pluck("id", &serverIDs).Error; err != nil {
		return err
	}
	for _, serverID := range serverIDs {
		if err := syncServerRuleSets(tx, serverID); err != nil {
			return fmt.Errorf("prune rule-set assignments for server %d: %w", serverID, err)
		}
	}
	return nil
}
