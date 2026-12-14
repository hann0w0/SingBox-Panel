package panel

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

func overlayHasClashAPI(raw []byte) bool {
	var root struct {
		Experimental struct {
			ClashAPI struct {
				ExternalController string `json:"external_controller"`
			} `json:"clash_api"`
		} `json:"experimental"`
	}
	if json.Unmarshal(raw, &root) != nil {
		return false
	}
	return strings.TrimSpace(root.Experimental.ClashAPI.ExternalController) != ""
}

func overlayHasStatsAPI(raw []byte) bool {
	var root struct {
		Services []struct {
			Type       string `json:"type"`
			Tag        string `json:"tag"`
			ListenPort int    `json:"listen_port"`
			Secret     string `json:"secret"`
		} `json:"services"`
	}
	if json.Unmarshal(raw, &root) != nil {
		return false
	}
	for _, svc := range root.Services {
		if svc.Tag == singbox.StatsServiceTag {
			return true
		}
		if svc.Type == "api" && svc.ListenPort > 0 && strings.TrimSpace(svc.Secret) != "" {
			return true
		}
	}
	return false
}

func overlayUsesPort(raw []byte, port int) bool {
	if port <= 0 {
		return false
	}
	var root struct {
		Inbounds []struct {
			ListenPort int `json:"listen_port"`
		} `json:"inbounds"`
		Services []struct {
			ListenPort int `json:"listen_port"`
		} `json:"services"`
	}
	if json.Unmarshal(raw, &root) != nil {
		return false
	}
	for _, in := range root.Inbounds {
		if in.ListenPort == port {
			return true
		}
	}
	for _, svc := range root.Services {
		if svc.ListenPort == port {
			return true
		}
	}
	return false
}

// initializeConfigOverlay runs inside the import transaction after structured
// rows have been synchronized. A failed snapshot rolls back the entire import.
func initializeConfigOverlay(tx *gorm.DB, serverID uint, parsed *singbox.ParsedConfig, raw []byte) error {
	var srv model.Server
	if err := tx.First(&srv, serverID).Error; err != nil {
		return err
	}
	seed := singbox.ConfigOverlay{Version: 1, Original: raw, Bindings: map[string][]string{}}
	var root struct {
		Outbounds []struct {
			Tag string `json:"tag"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(raw, &root); err != nil {
		return err
	}
	rawOutboundTags := make(map[string]bool, len(root.Outbounds))
	for _, ob := range root.Outbounds {
		if ob.Tag != "" {
			rawOutboundTags[ob.Tag] = true
		}
	}
	seed.Bindings["outbounds"] = make([]string, len(root.Outbounds))
	seed.Baseline.Input.StatsController, seed.Baseline.Input.StatsSecret, seed.Baseline.Input.StatsAPI = importedStatsSettings(raw)
	srv.ConfigOverlay, _ = json.Marshal(seed)
	srv.ConfigResidual = nil
	srv.ConfigMode = model.ConfigModeManaged
	var projection singbox.ConfigProjection
	orch := NewOrchestrator(tx, nil)
	if _, err := orch.buildServerConfigWithDB(tx, &srv, &projection, true); err != nil {
		return fmt.Errorf("capture panel baseline: %w", err)
	}
	var rules []model.RouteRule
	if err := tx.Where("server_id = ?", serverID).Order("sort, id").Find(&rules).Error; err != nil {
		return err
	}
	if len(rules) != len(parsed.Rules) {
		return fmt.Errorf("imported rule identities do not match parsed rules")
	}
	sources := make(map[int]string, len(rules))
	sourceIDs := make(map[string]bool, len(rules))
	for i, rule := range rules {
		id := configRuleIdentity(rule)
		sources[parsed.Rules[i].SourceIndex] = id
		sourceIDs[id] = true
	}
	// Active UserForward rules and any private outbounds pulled in solely for
	// them may be absent from the raw snapshot being imported. Exclude those
	// unbound derived entries from the overlay baseline so ApplyConfigOverlay
	// emits them as active panel state instead of suppressing them as untouched
	// renderer defaults.
	baseline := pruneUnboundForwardBaseline(projection, sourceIDs, rawOutboundTags)
	overlay, err := singbox.NewConfigOverlay(raw, baseline, sources)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(overlay)
	if err != nil {
		return err
	}
	// Validate bindings now, never defer a malformed snapshot to the next push.
	if _, err := singbox.ApplyConfigOverlay(encoded, projection); err != nil {
		return err
	}
	return tx.Model(&model.Server{}).Where("id = ?", serverID).Update("config_overlay", model.JSONText(encoded)).Error
}

func pruneUnboundForwardBaseline(projection singbox.ConfigProjection, sourceRuleIDs, rawOutboundTags map[string]bool) singbox.ConfigProjection {
	baseline := projection
	baseline.IDs = make(map[string][]string, len(projection.IDs))
	for k, v := range projection.IDs {
		baseline.IDs[k] = append([]string(nil), v...)
	}
	if len(projection.Input.Rules) > 0 {
		rules := make([]singbox.RuleInput, 0, len(projection.Input.Rules))
		ruleIDs := make([]string, 0, len(projection.IDs["rules"]))
		ruleTargets := make([]string, 0, len(projection.RuleTargets))
		for i, r := range projection.Input.Rules {
			id := ""
			if i < len(projection.IDs["rules"]) {
				id = projection.IDs["rules"][i]
			}
			if strings.HasPrefix(id, "forward:") && !sourceRuleIDs[id] {
				continue
			}
			rules = append(rules, r)
			if i < len(projection.IDs["rules"]) {
				ruleIDs = append(ruleIDs, id)
			}
			if i < len(projection.RuleTargets) {
				ruleTargets = append(ruleTargets, projection.RuleTargets[i])
			}
		}
		baseline.Input.Rules = rules
		baseline.IDs["rules"] = ruleIDs
		baseline.RuleTargets = ruleTargets
	}
	if len(projection.Input.Outbounds) > 0 {
		outbounds := make([]singbox.OutboundInput, 0, len(projection.Input.Outbounds))
		outboundIDs := make([]string, 0, len(projection.IDs["outbounds"]))
		for i, ob := range projection.Input.Outbounds {
			if !rawOutboundTags[ob.Tag] {
				continue
			}
			outbounds = append(outbounds, ob)
			if i < len(projection.IDs["outbounds"]) {
				outboundIDs = append(outboundIDs, projection.IDs["outbounds"][i])
			}
		}
		baseline.Input.Outbounds = outbounds
		baseline.IDs["outbounds"] = outboundIDs
	}
	return baseline
}

func configRuleIdentity(rule model.RouteRule) string {
	var match singbox.RuleInput
	if json.Unmarshal(rule.Match, &match) == nil && len(match.AuthUser) == 1 && strings.HasPrefix(match.AuthUser[0], forwardTrafficNamePrefix) {
		parts := strings.Split(strings.TrimPrefix(match.AuthUser[0], forwardTrafficNamePrefix), ":")
		if len(parts) == 3 {
			return "forward:" + parts[0] + ":" + parts[1]
		}
	}
	return fmt.Sprint(rule.ID)
}

// Existing raw nodes were never editable. Re-importing their persisted source
// at upgrade time can therefore establish the baseline without losing edits.
func migrateRawConfigOverlays(tx *gorm.DB) error {
	var servers []model.Server
	if err := tx.Where("config_mode = ? AND (config_overlay IS NULL OR config_overlay = '' OR config_overlay = 'null')", model.ConfigModeRaw).Find(&servers).Error; err != nil {
		return err
	}
	for _, srv := range servers {
		trimmed := strings.TrimSpace(string(srv.RawConfig))
		if trimmed == "" || trimmed == "null" {
			continue
		}
		parsed, err := singbox.ParseServerConfig(srv.RawConfig)
		if err != nil {
			return fmt.Errorf("server %d config: %w", srv.ID, err)
		}
		app := &App{db: tx, orch: NewOrchestrator(tx, nil)}
		if _, err := app.applyImportTx(tx, &srv, parsed, srv.RawConfig); err != nil {
			return fmt.Errorf("server %d config: %w", srv.ID, err)
		}
	}
	return nil
}

// Already-managed nodes may have edits newer than RawConfig. Capture their
// current desired configuration without re-importing the stale raw snapshot.
func migrateManagedConfigOverlays(tx *gorm.DB) error {
	var servers []model.Server
	if err := tx.Where("config_mode <> ? AND config_residual IS NOT NULL AND config_residual <> 'null' AND config_residual <> '' AND (config_overlay IS NULL OR config_overlay = 'null' OR config_overlay = '')", model.ConfigModeRaw).Find(&servers).Error; err != nil {
		return err
	}
	orch := NewOrchestrator(tx, nil)
	for _, srv := range servers {
		var projection singbox.ConfigProjection
		raw, err := orch.buildServerConfigWithDB(tx, &srv, &projection, true)
		if err != nil {
			return fmt.Errorf("server %d config: %w", srv.ID, err)
		}
		overlay, err := singbox.NewRenderedConfigOverlay(raw, projection)
		if err != nil {
			return err
		}
		encoded, err := json.Marshal(overlay)
		if err != nil {
			return err
		}
		if err := tx.Model(&model.Server{}).Where("id = ?", srv.ID).Updates(map[string]any{"config_overlay": model.JSONText(encoded), "config_residual": model.JSONText(nil)}).Error; err != nil {
			return err
		}
	}
	return nil
}

func preservedConfigReferences(db *gorm.DB, serverID uint, key string) (map[string]bool, error) {
	var srv model.Server
	if err := db.Select("id", "config_overlay").First(&srv, serverID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if !singbox.HasConfigOverlay(srv.ConfigOverlay) {
		return nil, nil
	}
	active := make(map[string][]string)
	var inbounds []model.Inbound
	if err := db.Select("id").Where("server_id = ? AND enabled = ?", serverID, true).Find(&inbounds).Error; err != nil {
		return nil, err
	}
	for _, inbound := range inbounds {
		active["inbounds"] = append(active["inbounds"], fmt.Sprint(inbound.ID))
	}
	var outbounds []model.Outbound
	if err := db.Select("id").Where("server_id = ? OR owner_user_id <> 0", serverID).Find(&outbounds).Error; err != nil {
		return nil, err
	}
	for _, outbound := range outbounds {
		active["outbounds"] = append(active["outbounds"], fmt.Sprint(outbound.ID))
	}
	var rules []model.RouteRule
	if err := db.Where("server_id = ? AND enabled = ?", serverID, true).Find(&rules).Error; err != nil {
		return nil, err
	}
	for _, rule := range rules {
		active["rules"] = append(active["rules"], configRuleIdentity(rule))
	}
	var ruleSets []model.ServerRuleSet
	if err := db.Where("server_id = ?", serverID).Find(&ruleSets).Error; err != nil {
		return nil, err
	}
	for _, ruleSet := range ruleSets {
		active["rule_set"] = append(active["rule_set"], fmt.Sprint(ruleSet.RuleSetID))
	}
	values, err := singbox.PreservedConfigReferences(srv.ConfigOverlay, key, active)
	return stringSet(values), err
}

func unmanagedConfigEntries(db *gorm.DB, serverID uint, section string) ([]json.RawMessage, error) {
	var srv model.Server
	if err := db.Select("id", "config_overlay").First(&srv, serverID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return singbox.UnmanagedConfigEntries(srv.ConfigOverlay, section)
}

func preservedReferencesAnywhere(db *gorm.DB, key, tag string) (bool, error) {
	var servers []model.Server
	if err := db.Select("id", "config_overlay").Find(&servers).Error; err != nil {
		return false, err
	}
	for _, srv := range servers {
		values, err := preservedConfigReferences(db, srv.ID, key)
		if err != nil {
			return false, err
		}
		for value := range values {
			if value == tag {
				return true, nil
			}
		}
	}
	return false, nil
}
