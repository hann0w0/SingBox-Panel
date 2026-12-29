package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strconv"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gin-gonic/gin"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

type importReq struct {
	// Config, when non-empty, is parsed instead of reading the agent's file.
	Config string `json:"config"`
	// DryRun only reports what would be imported, changing nothing.
	DryRun bool `json:"dry_run"`
}

// importSummary is what the UI shows before/after an import.
type importSummary struct {
	Inbounds  []importedInbound `json:"inbounds"`
	Outbounds []importedItem    `json:"outbounds"`
	Rules     []importedRule    `json:"rules"`
	RuleSets  []importedItem    `json:"rulesets"`
	Final     string            `json:"final"`
	Skipped   []string          `json:"skipped"`
}

type importedInbound struct {
	Tag        string `json:"tag"`
	Type       string `json:"type"`
	ListenPort int    `json:"listen_port"`
	SingleUser bool   `json:"single_user"`
	Users      int    `json:"users"`
}

type importedItem struct {
	Tag  string `json:"tag"`
	Type string `json:"type"`
	Info string `json:"info"`
}

type importedRule struct {
	Inbound  []string `json:"inbound"`
	Outbound string   `json:"outbound"`
	Info     string   `json:"info"`
}

// fetchRemoteConfigRaw asks the agent for the server's current config.json.
func (a *App) fetchRemoteConfigRaw(ctx context.Context, serverID uint) (string, error) {
	res, err := a.hub.SendCommand(ctx, serverID, protocol.CmdGetConfig, nil)
	if err != nil {
		return "", err
	}
	var data protocol.ConfigData
	if err := json.Unmarshal(res.Data, &data); err != nil {
		return "", fmt.Errorf("解析 Agent 返回失败: %w", err)
	}
	if !data.Exists {
		return "", fmt.Errorf("该服务器上没有 %s", data.Path)
	}
	return data.Raw, nil
}

// importRemoteConfig adopts an existing sing-box config into the panel: it
// parses the server's config.json (or a pasted one) and replaces this server's
// panel-side inbounds/outbounds/rules with what the file actually contains.
func (a *App) importRemoteConfig(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var req importReq
	if !bindJSONLimit(c, &req, maxPanelAgentMessageSize) {
		return
	}
	unlockOperation := a.lockServerOperation(id)
	defer unlockOperation()
	var srv model.Server
	if err := a.db.First(&srv, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "server not found"})
		return
	}

	raw := req.Config
	if raw == "" {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
		defer cancel()
		var err error
		if raw, err = a.fetchRemoteConfigRaw(ctx, id); err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
	}

	parsed, err := singbox.ParseServerConfig([]byte(raw))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if req.DryRun {
		resolved, err := a.resolveImportedView(a.db, srv.ID, parsed, []byte(raw))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"summary": buildImportSummary(parsed, &resolved), "dry_run": true})
		return
	}
	// Replace this server's panel-side routing model with the parsed one. The
	// server's own config file is untouched — importing only teaches the panel
	// what is already running there.
	resolved, err := a.applyImportWithSummary(&srv, parsed, []byte(raw))
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errInboundTrafficTagReserved) {
			status = http.StatusBadRequest
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	// If the panel needs to inject missing loopback stats hooks (or active
	// forward rules) compared to the raw file just imported, mark the server's
	// config dirty so the admin knows to click "Apply" to activate them.
	if a.orch != nil {
		var updated model.Server
		if err := a.db.First(&updated, srv.ID).Error; err == nil {
			if rendered, buildErr := a.orch.buildServerConfigReadOnly(&updated, nil); buildErr == nil && !equivalentJSON([]byte(raw), rendered) {
				if bumpErr := a.db.Model(&model.Server{}).Where("id = ?", srv.ID).
					Update("config_revision", gorm.Expr("config_revision + 1")).Error; bumpErr == nil && a.hub != nil {
					a.hub.publishConfigDirty(srv.ID, true)
				}
			}
		}
		a.reconcileNodeConsumers(srv.ID)
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "summary": buildImportSummary(parsed, &resolved)})
}

type resolvedImportView struct {
	Inbounds         []singbox.ParsedInbound
	Skipped          []string
	ManagedMultiTags map[string]bool
}

func buildImportSummary(p *singbox.ParsedConfig, resolved *resolvedImportView) importSummary {
	inbounds := p.Inbounds
	skipped := p.Skipped
	if resolved != nil {
		inbounds = resolved.Inbounds
		skipped = resolved.Skipped
	}
	sum := importSummary{Final: p.Final, Skipped: skipped}
	for _, in := range inbounds {
		sum.Inbounds = append(sum.Inbounds, importedInbound{
			Tag: in.Tag, Type: in.Type, ListenPort: in.ListenPort,
			SingleUser: in.Settings.SingleUser, Users: in.UserCount,
		})
	}
	for _, ob := range p.Outbounds {
		sum.Outbounds = append(sum.Outbounds, importedItem{
			Tag: ob.Tag, Type: ob.Type, Info: fmt.Sprintf("%s:%d", ob.Server, ob.ServerPort),
		})
	}
	for _, r := range p.Rules {
		info := ""
		if n := len(r.Match.DomainSuffix) + len(r.Match.Domain); n > 0 {
			info = fmt.Sprintf("域名×%d", n)
		}
		if n := len(r.Match.IPCIDR); n > 0 {
			info += fmt.Sprintf(" IP×%d", n)
		}
		sum.Rules = append(sum.Rules, importedRule{Inbound: r.Match.Inbound, Outbound: r.Outbound, Info: info})
	}
	for _, rs := range p.RuleSets {
		sum.RuleSets = append(sum.RuleSets, importedItem{Tag: rs.Tag, Type: rs.Format, Info: rs.URL})
	}
	return sum
}

// applyImport writes the parsed view of a raw config into the DB. Existing
// rows with the same tag keep their IDs so per-inbound user grants do not break
// whenever an administrator imports or edits config.json. The original JSON
// and a panel input baseline are saved together so only later form changes
// affect the file, including when the panel cannot model entire entries.
func (a *App) applyImport(srv *model.Server, p *singbox.ParsedConfig, raw []byte) error {
	_, err := a.applyImportWithSummary(srv, p, raw)
	return err
}

func (a *App) applyImportWithSummary(srv *model.Server, p *singbox.ParsedConfig, raw []byte) (resolvedImportView, error) {
	// Import changes both the structured rows and the raw source-of-truth mode.
	// Serialize it with reconnect pushes, raw edits and explicit mode switches so
	// no concurrent operation can observe or apply a half-transitioned state.
	unlock := a.orch.lockServer(srv.ID)
	defer unlock()
	return a.applyImportUnlockedWithSummary(srv, p, raw)
}

// applyImportUnlocked performs the database transaction while the caller owns
// the server configuration lock.
func (a *App) applyImportUnlocked(srv *model.Server, p *singbox.ParsedConfig, raw []byte) error {
	_, err := a.applyImportUnlockedWithSummary(srv, p, raw)
	return err
}

// resolveImportedView reconciles parsed multi-user inbounds against this
// server's current panel-managed inbounds so untouched panel-generated users
// stay managed without emitting bogus "manual credentials" skipped warnings.
func (a *App) resolveImportedView(db *gorm.DB, serverID uint, p *singbox.ParsedConfig, raw []byte) (resolvedImportView, error) {
	view := resolvedImportView{
		Inbounds:         append([]singbox.ParsedInbound(nil), p.Inbounds...),
		Skipped:          append([]string(nil), p.Skipped...),
		ManagedMultiTags: make(map[string]bool),
	}
	var current model.Server
	if err := db.First(&current, serverID).Error; err != nil {
		return view, err
	}
	preserveManagedUsers := false
	rawUsersByTag := inboundUsersByTag(raw)
	var generatedUsersByTag map[string]json.RawMessage
	// Build the pure panel-managed view (ignoring any previous overlay) first so
	// manual overlay credentials are never mistaken for panel-managed users. If a
	// route or final target depends on an overlay-only outbound, retry with the
	// existing overlay so multi-user inbound comparison still succeeds.
	pure := current
	pure.ConfigMode = model.ConfigModeManaged
	pure.ConfigOverlay = nil
	pure.ConfigResidual = nil
	orch := NewOrchestrator(db, nil)
	if generated, err := orch.buildServerConfigReadOnly(&pure, nil); err == nil {
		if equivalentJSON(raw, generated) {
			preserveManagedUsers = true
		} else {
			generatedUsersByTag = inboundUsersByTag(generated)
		}
	} else if len(current.ConfigOverlay) > 0 {
		withOverlay := current
		withOverlay.ConfigMode = model.ConfigModeManaged
		withOverlay.ConfigResidual = nil
		if generated, overlayErr := orch.buildServerConfigReadOnly(&withOverlay, nil); overlayErr == nil {
			if equivalentJSON(raw, generated) {
				preserveManagedUsers = true
			} else {
				generatedUsersByTag = inboundUsersByTag(generated)
			}
		}
	}
	var previous []model.Inbound
	if err := db.Where("server_id = ?", serverID).Find(&previous).Error; err != nil {
		return view, err
	}
	for index := range view.Inbounds {
		in := &view.Inbounds[index]
		for _, inbound := range previous {
			var settings singbox.InboundSettings
			if inbound.Tag != in.Tag || string(inbound.Type) != in.Type || json.Unmarshal(inbound.Settings, &settings) != nil || !settings.UseMultiUser(string(inbound.Type)) {
				continue
			}
			allReserved := inboundRawUsersAllReserved(rawUsersByTag[inbound.Tag])
			managedUsersMatch := preserveManagedUsers ||
				(generatedUsersByTag != nil && equivalentManagedInboundUsers(rawUsersByTag[inbound.Tag], generatedUsersByTag[inbound.Tag])) ||
				allReserved
			if managedUsersMatch || in.UserCount >= 2 {
				in.Settings.MultiUser = true
				in.Settings.SingleUser = false
			}
			if managedUsersMatch {
				view.ManagedMultiTags[in.Tag] = true
			}
		}
	}
	view.Skipped = filterManagedMultiUserSkipped(view.Skipped, view.Inbounds, view.ManagedMultiTags)
	return view, nil
}

func filterManagedMultiUserSkipped(skipped []string, inbounds []singbox.ParsedInbound, managedMultiTags map[string]bool) []string {
	if len(skipped) == 0 || len(managedMultiTags) == 0 {
		return skipped
	}
	drop := make(map[string]bool, len(managedMultiTags))
	for _, in := range inbounds {
		if managedMultiTags[in.Tag] && in.UserCount > 1 && in.Type != "snell" {
			drop[singbox.MultiUserImportWarning(in.Tag, in.UserCount)] = true
		}
	}
	if len(drop) == 0 {
		return skipped
	}
	filtered := make([]string, 0, len(skipped))
	for _, item := range skipped {
		if !drop[item] {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func (a *App) applyImportUnlockedWithSummary(srv *model.Server, p *singbox.ParsedConfig, raw []byte) (resolvedImportView, error) {
	a.userAccessMu.Lock()
	defer a.userAccessMu.Unlock()
	var resolved resolvedImportView
	err := a.db.Transaction(func(tx *gorm.DB) error {
		var txErr error
		resolved, txErr = a.applyImportTx(tx, srv, p, raw)
		return txErr
	})
	return resolved, err
}

func (a *App) applyImportTx(tx *gorm.DB, srv *model.Server, p *singbox.ParsedConfig, raw []byte) (resolvedImportView, error) {
	var resolved resolvedImportView
	if err := validateImportedPrivateRouting(tx, srv.ID, p, raw); err != nil {
		return resolved, err
	}
	if err := validateImportedInboundTrafficTags(tx, srv.ID, raw); err != nil {
		return resolved, err
	}
	var err error
	resolved, err = a.resolveImportedView(tx, srv.ID, p, raw)
	if err != nil {
		return resolved, err
	}
	if err := syncImportedInbounds(tx, srv.ID, resolved.Inbounds); err != nil {
		return resolved, err
	}
	editableOutbounds := make([]singbox.ParsedOutbound, 0, len(p.Outbounds))
	for _, outbound := range p.Outbounds {
		if supportedOutboundTypes[outbound.Type] {
			// A future option value can be unsupported even on a known type.
			// Keep that object whole until an editor can render it.
			if _, err := singbox.BuildServerConfig(singbox.ServerConfigInput{Outbounds: []singbox.OutboundInput{singbox.OutboundInput(outbound)}}); err != nil {
				continue
			}
			editableOutbounds = append(editableOutbounds, outbound)
		}
	}
	if err := syncImportedOutbounds(tx, srv.ID, editableOutbounds, raw); err != nil {
		return resolved, err
	}
	if err := replaceImportedRules(tx, srv.ID, p.Rules); err != nil {
		return resolved, err
	}
	if err := syncImportedRuleSets(tx, srv.ID, p.RuleSets); err != nil {
		return resolved, err
	}
	logLevel := p.LogLevel
	if logLevel == "" {
		logLevel = "info"
	}
	if err := tx.Model(&model.Server{}).Where("id = ?", srv.ID).Updates(map[string]any{
		"final_outbound":          p.Final,
		"log_level":               logLevel,
		"config_mode":             model.ConfigModeManaged,
		"raw_config":              model.JSONText(append([]byte(nil), raw...)),
		"config_residual":         model.JSONText(nil),
		"config_initialized":      true,
		"config_applied_revision": gorm.Expr("config_revision"),
	}).Error; err != nil {
		return resolved, err
	}
	return resolved, initializeConfigOverlay(tx, srv.ID, p, raw)
}

// rawConfigSecurityWarnings flags control endpoints without a secret. A
// proxy user can reach the node's loopback interface through the proxy, so an
// unauthenticated Clash API or API service exposes every user's connections
// and lets anyone close them.
func rawConfigSecurityWarnings(raw []byte) []string {
	var root struct {
		Experimental struct {
			ClashAPI struct {
				ExternalController string `json:"external_controller"`
				Secret             string `json:"secret"`
			} `json:"clash_api"`
		} `json:"experimental"`
		Services []struct {
			Type       string `json:"type"`
			Tag        string `json:"tag"`
			Listen     string `json:"listen"`
			ListenPort int    `json:"listen_port"`
			Secret     string `json:"secret"`
		} `json:"services"`
	}
	if json.Unmarshal(raw, &root) != nil {
		return nil
	}
	warnings := []string{}
	clash := root.Experimental.ClashAPI
	if clash.ExternalController != "" && clash.Secret == "" {
		warnings = append(warnings, fmt.Sprintf("Clash API（%s）未设置 secret：代理用户可经节点访问它，查看他人连接或断开所有连接", clash.ExternalController))
	}
	for _, service := range root.Services {
		if service.Type == "api" && service.Secret == "" {
			warnings = append(warnings, fmt.Sprintf("API 服务 %s（%s）未设置 secret：代理用户可经节点访问它并控制 sing-box",
				service.Tag, net.JoinHostPort(service.Listen, strconv.Itoa(service.ListenPort))))
		}
	}
	return warnings
}

// importedStatsSettings recovers the panel's own stats hooks from an imported
// config so a panel-generated config compares losslessly and stays managed.
// Only the exact shapes the panel emits are recognised.
func importedStatsSettings(raw []byte) (controller, secret, api string) {
	var root struct {
		Experimental struct {
			ClashAPI struct {
				ExternalController string `json:"external_controller"`
				Secret             string `json:"secret"`
			} `json:"clash_api"`
		} `json:"experimental"`
		Services []struct {
			Type       string `json:"type"`
			Tag        string `json:"tag"`
			Listen     string `json:"listen"`
			ListenPort int    `json:"listen_port"`
			Secret     string `json:"secret"`
		} `json:"services"`
	}
	if json.Unmarshal(raw, &root) != nil || root.Experimental.ClashAPI.ExternalController != protocol.LocalTrafficAddress {
		return "", "", ""
	}
	controller = protocol.LocalTrafficAddress
	secret = root.Experimental.ClashAPI.Secret
	if secret != "" && len(root.Services) == 1 {
		service := root.Services[0]
		address := net.JoinHostPort(service.Listen, strconv.Itoa(service.ListenPort))
		if service.Type == "api" && service.Tag == singbox.StatsServiceTag &&
			service.Secret == secret && address == protocol.LocalStatsAPIAddress {
			api = protocol.LocalStatsAPIAddress
		}
	}
	return controller, secret, api
}

func inboundUsersByTag(raw []byte) map[string]json.RawMessage {
	var doc struct {
		Inbounds []struct {
			Tag   string          `json:"tag"`
			Users json.RawMessage `json:"users"`
		} `json:"inbounds"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	out := make(map[string]json.RawMessage, len(doc.Inbounds))
	for _, in := range doc.Inbounds {
		if in.Tag != "" {
			out[in.Tag] = in.Users
		}
	}
	return out
}

func equivalentInboundUsers(left, right json.RawMessage) bool {
	if isEmptyJSONArrayOrNull(left) && isEmptyJSONArrayOrNull(right) {
		return true
	}
	return equivalentJSON(left, right)
}

// equivalentManagedInboundUsers checks whether raw users[] still represents the
// exact same panel-managed accounts as generated users[], tolerating ordering
// differences or inbound-level VLESS flow edits when all entries are panel
// traffic identities.
func inboundRawUsersAllReserved(rawUsers json.RawMessage) bool {
	var items []map[string]any
	if len(rawUsers) == 0 || json.Unmarshal(rawUsers, &items) != nil || len(items) == 0 {
		return false
	}
	for _, item := range items {
		name, _ := item["name"].(string)
		if !reservedTrafficUsername(name) {
			return false
		}
	}
	return true
}

func equivalentManagedInboundUsers(rawUsers, generatedUsers json.RawMessage) bool {
	if equivalentInboundUsers(rawUsers, generatedUsers) {
		return true
	}
	var rawList, genList []map[string]any
	if json.Unmarshal(rawUsers, &rawList) != nil || json.Unmarshal(generatedUsers, &genList) != nil {
		return false
	}
	if len(rawList) == 0 || len(rawList) != len(genList) {
		return false
	}
	normalize := func(items []map[string]any, requireReservedName bool) ([]string, bool) {
		out := make([]string, 0, len(items))
		for _, item := range items {
			name, _ := item["name"].(string)
			if requireReservedName && !reservedTrafficUsername(name) {
				return nil, false
			}
			clone := make(map[string]any, len(item))
			for k, v := range item {
				if k == "flow" {
					continue
				}
				clone[k] = v
			}
			blob, err := json.Marshal(clone)
			if err != nil {
				return nil, false
			}
			out = append(out, string(blob))
		}
		sort.Strings(out)
		return out, true
	}
	leftNorm, ok := normalize(rawList, true)
	if !ok {
		return false
	}
	rightNorm, ok := normalize(genList, false)
	if !ok {
		return false
	}
	for i := range leftNorm {
		if leftNorm[i] != rightNorm[i] {
			return false
		}
	}
	return true
}

func isEmptyJSONArrayOrNull(raw json.RawMessage) bool {
	var arr []any
	if len(raw) == 0 || string(raw) == "null" {
		return true
	}
	return json.Unmarshal(raw, &arr) == nil && len(arr) == 0
}

func equivalentJSON(left, right []byte) bool {
	var leftValue any
	var rightValue any
	if json.Unmarshal(left, &leftValue) != nil || json.Unmarshal(right, &rightValue) != nil {
		return false
	}
	leftCanonical, err := json.Marshal(leftValue)
	if err != nil {
		return false
	}
	rightCanonical, err := json.Marshal(rightValue)
	return err == nil && string(leftCanonical) == string(rightCanonical)
}

func deleteRowsExcept(tx *gorm.DB, serverID uint, keepIDs []uint, row any) error {
	query := tx.Where("server_id = ?", serverID)
	if len(keepIDs) > 0 {
		query = query.Where("id NOT IN ?", keepIDs)
	}
	return query.Delete(row).Error
}

func syncImportedInbounds(tx *gorm.DB, serverID uint, parsed []singbox.ParsedInbound) error {
	var existing []model.Inbound
	if err := tx.Where("server_id = ?", serverID).Find(&existing).Error; err != nil {
		return err
	}
	byTag := make(map[string]*model.Inbound, len(existing))
	for i := range existing {
		if err := rememberInboundTrafficTag(tx, &existing[i]); err != nil {
			return err
		}
		byTag[existing[i].Tag] = &existing[i]
	}
	keepIDs := make([]uint, 0, len(parsed))
	for i, in := range parsed {
		row := byTag[in.Tag]
		if row != nil && string(row.Type) == in.Type {
			var previous singbox.InboundSettings
			if json.Unmarshal(row.Settings, &previous) == nil {
				in.Settings.SubscriptionServer = previous.SubscriptionServer
			}
		}
		settings, err := json.Marshal(in.Settings)
		if err != nil {
			return err
		}
		if row == nil {
			row = &model.Inbound{ServerID: serverID, Tag: in.Tag}
			if err := tx.Create(row).Error; err != nil {
				return err
			}
			byTag[in.Tag] = row
		}
		if err := rememberInboundTrafficTag(tx, row); err != nil {
			return err
		}
		if err := tx.Model(row).Updates(map[string]any{
			"type":        model.InboundType(in.Type),
			"listen_port": in.ListenPort,
			"enabled":     true,
			"settings":    model.JSONText(settings),
			"sort":        i * 10,
			"remark":      "同步自服务器配置",
		}).Error; err != nil {
			return err
		}
		if !in.Settings.UseMultiUser(in.Type) {
			var forwards []model.UserForward
			if err := tx.Where("server_id = ? AND inbound_id = ?", serverID, row.ID).Find(&forwards).Error; err != nil {
				return err
			}
			if err := deleteForwardState(tx, forwards); err != nil {
				return err
			}
		}
		keepIDs = append(keepIDs, row.ID)
	}
	keep := make(map[uint]bool, len(keepIDs))
	for _, id := range keepIDs {
		keep[id] = true
	}
	removedIDs := make([]uint, 0, len(existing))
	for _, row := range existing {
		if !keep[row.ID] {
			removedIDs = append(removedIDs, row.ID)
		}
	}
	if len(removedIDs) > 0 {
		if err := releaseInboundTrafficTags(tx, serverID, removedIDs...); err != nil {
			return err
		}
		var consumerServerIDs []uint
		if err := tx.Model(&model.Outbound{}).
			Where("server_id <> ? AND source_kind = ? AND source_id IN ?", serverID, model.OutboundSourceInbound, removedIDs).
			Pluck("server_id", &consumerServerIDs).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Outbound{}).
			Where("source_kind = ? AND source_id IN ?", model.OutboundSourceInbound, removedIDs).
			Updates(map[string]any{"source_kind": "", "source_id": 0}).Error; err != nil {
			return err
		}
		if err := bumpManagedConfigRevision(tx, consumerServerIDs); err != nil {
			return err
		}
		if err := tx.Where("source_inbound_id IN ?", removedIDs).Delete(&model.StagedRoutingRetention{}).Error; err != nil {
			return err
		}
		var forwards []model.UserForward
		if err := tx.Where("server_id = ? AND inbound_id IN ?", serverID, removedIDs).Find(&forwards).Error; err != nil {
			return err
		}
		if err := deleteForwardState(tx, forwards); err != nil {
			return err
		}
	}
	if err := deleteUserNodeOrderRefs(tx, userNodeTypeManaged, removedIDs); err != nil {
		return err
	}
	if err := deleteRowsExcept(tx, serverID, keepIDs, &model.Inbound{}); err != nil {
		return err
	}
	for _, inboundID := range removedIDs {
		if err := removeInboundUserAssignments(tx, inboundID); err != nil {
			return err
		}
	}
	return nil
}

func syncImportedOutbounds(tx *gorm.DB, serverID uint, parsed []singbox.ParsedOutbound, raw []byte) error {
	privateByTag, err := validateImportedPrivateOutbounds(tx, parsed, raw)
	if err != nil {
		return err
	}
	var existing []model.Outbound
	if err := tx.Where("server_id = ?", serverID).Find(&existing).Error; err != nil {
		return err
	}
	byTag := make(map[string]*model.Outbound, len(existing))
	for i := range existing {
		byTag[existing[i].Tag] = &existing[i]
	}
	keepIDs := make([]uint, 0, len(parsed))
	for i, ob := range parsed {
		if _, exists := privateByTag[ob.Tag]; exists {
			continue
		}
		blob, err := json.Marshal(map[string]any{
			"server": ob.Server, "server_port": ob.ServerPort,
			"username": ob.Username, "uuid": ob.UUID, "password": ob.Password,
			"settings": ob.Settings,
		})
		if err != nil {
			return err
		}
		row := byTag[ob.Tag]
		if row == nil {
			row = &model.Outbound{ServerID: serverID, Tag: ob.Tag}
			if err := tx.Create(row).Error; err != nil {
				return err
			}
			byTag[ob.Tag] = row
		}
		if err := tx.Model(row).Updates(map[string]any{
			"type": ob.Type, "settings": model.JSONText(blob), "sort": i * 10,
			"remark":      "同步自服务器配置",
			"source_kind": "",
			"source_id":   0,
		}).Error; err != nil {
			return err
		}
		keepIDs = append(keepIDs, row.ID)
	}
	return deleteRowsExcept(tx, serverID, keepIDs, &model.Outbound{})
}

func validateImportedPrivateOutbounds(db *gorm.DB, parsed []singbox.ParsedOutbound, raw []byte) (map[string]model.Outbound, error) {
	var private []model.Outbound
	if err := db.Where("owner_user_id <> 0").Find(&private).Error; err != nil {
		return nil, err
	}
	privateByTag := make(map[string]model.Outbound, len(private)*2)
	for _, row := range private {
		privateByTag[row.Tag] = row
		privateByTag[privateOutboundRuntimeTag(row.OwnerUserID, row.ID)] = row
	}
	parsedByTag := make(map[string]int, len(parsed))
	for _, ob := range parsed {
		parsedByTag[ob.Tag]++
	}
	if len(raw) > 0 && len(privateByTag) > 0 {
		var root struct {
			Outbounds []struct {
				Tag string `json:"tag"`
			} `json:"outbounds"`
		}
		if err := json.Unmarshal(raw, &root); err != nil {
			return nil, err
		}
		rawCounts := make(map[string]int, len(root.Outbounds))
		for _, ob := range root.Outbounds {
			if ob.Tag == "" {
				continue
			}
			rawCounts[ob.Tag]++
			if _, exists := privateByTag[ob.Tag]; exists {
				if parsedByTag[ob.Tag] == 0 || rawCounts[ob.Tag] > 1 {
					return nil, fmt.Errorf("导入出站 %q 与专属出站标签冲突，请先重命名", ob.Tag)
				}
			}
		}
	}
	for _, ob := range parsed {
		if private, exists := privateByTag[ob.Tag]; exists {
			var settings outboundStoredSettings
			if err := json.Unmarshal(private.Settings, &settings); err != nil {
				return nil, err
			}
			expected, err := singbox.BuildClientOutbound(singbox.ClientNode{Name: ob.Tag, Type: private.Type, Server: settings.Server, ServerPort: settings.ServerPort, User: singbox.ProxyUser{UUID: settings.UUID, Username: settings.Username, Password: settings.Password}, Settings: settings.Settings})
			if err != nil {
				return nil, err
			}
			actual, err := singbox.BuildClientOutbound(singbox.ClientNode{Name: ob.Tag, Type: ob.Type, Server: ob.Server, ServerPort: ob.ServerPort, User: singbox.ProxyUser{UUID: ob.UUID, Username: ob.Username, Password: ob.Password}, Settings: ob.Settings})
			if err != nil {
				return nil, err
			}
			if !equivalentJSON(expected, actual) {
				return nil, fmt.Errorf("导入出站 %q 与专属出站标签冲突，请先重命名", ob.Tag)
			}
		}
	}
	return privateByTag, nil
}

func validatePrivateRouteScope(db *gorm.DB, serverID uint, outbound model.Outbound, match singbox.RuleInput) error {
	if outbound.OwnerUserID == 0 {
		return nil
	}
	if outbound.ServerID != 0 && outbound.ServerID != serverID {
		return fmt.Errorf("专属出站 %q 绑定在其它入口服务器", outbound.Tag)
	}
	if invert, exists := match.Extra["invert"]; exists && invert != false && invert != nil {
		return fmt.Errorf("专属出站 %q 的身份范围不能取反", outbound.Tag)
	}
	if len(match.AuthUser) != 1 {
		return fmt.Errorf("专属出站 %q 必须限定为所属用户或对应转发的唯一身份", outbound.Tag)
	}
	var owner model.User
	if err := db.Select("id", "email", "proxy_token", "sub_token").First(&owner, outbound.OwnerUserID).Error; err != nil {
		return fmt.Errorf("读取专属出站 %q 所属用户失败: %w", outbound.Tag, err)
	}
	if match.AuthUser[0] == proxyTrafficName(&owner) {
		return nil
	}
	var forwards []model.UserForward
	if err := db.Where("user_id = ? AND outbound_id = ? AND server_id = ?", owner.ID, outbound.ID, serverID).Find(&forwards).Error; err != nil {
		return err
	}
	for _, forward := range forwards {
		if match.AuthUser[0] != forwardTrafficName(&owner, forward.ID) || len(match.Inbound) != 1 {
			continue
		}
		var inbound model.Inbound
		if err := db.Where("id = ? AND server_id = ?", forward.InboundID, serverID).First(&inbound).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return err
		}
		if match.Inbound[0] == inbound.Tag {
			return nil
		}
	}
	return fmt.Errorf("专属出站 %q 只能由所属用户或对应转发的身份规则使用", outbound.Tag)
}

func validateImportedPrivateRouting(db *gorm.DB, serverID uint, p *singbox.ParsedConfig, raw []byte) error {
	var private []model.Outbound
	if err := db.Where("owner_user_id <> 0").Find(&private).Error; err != nil {
		return err
	}
	privateByTag := make(map[string]model.Outbound, len(private)*2)
	for _, outbound := range private {
		privateByTag[outbound.Tag] = outbound
		privateByTag[privateOutboundRuntimeTag(outbound.OwnerUserID, outbound.ID)] = outbound
	}
	unknownPrivateRuntime := func(tag string) error {
		if _, _, ok := parsePrivateOutboundRuntimeTag(tag); ok && privateByTag[tag].OwnerUserID == 0 {
			return fmt.Errorf("未知的专属出站运行时标签 %q", tag)
		}
		return nil
	}
	if err := unknownPrivateRuntime(p.Final); err != nil {
		return err
	}
	if _, exists := privateByTag[p.Final]; exists {
		return fmt.Errorf("专属出站 %q 不能作为默认出站", p.Final)
	}
	for _, rule := range p.Rules {
		if err := unknownPrivateRuntime(rule.Outbound); err != nil {
			return err
		}
		if outbound, exists := privateByTag[rule.Outbound]; exists {
			if err := validatePrivateRouteScope(db, serverID, outbound, rule.Match); err != nil {
				return err
			}
		}
	}
	for _, ruleSet := range p.RuleSets {
		if err := unknownPrivateRuntime(ruleSet.DownloadDetour); err != nil {
			return err
		}
		if _, exists := privateByTag[ruleSet.DownloadDetour]; exists {
			return fmt.Errorf("专属出站 %q 不能用于规则集下载", ruleSet.DownloadDetour)
		}
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return err
	}
	var inspect func(any, bool) error
	inspect = func(value any, inverted bool) error {
		switch item := value.(type) {
		case []any:
			for _, child := range item {
				if err := inspect(child, inverted); err != nil {
					return err
				}
			}
		case map[string]any:
			if invert, exists := item["invert"]; exists && invert != false {
				inverted = true
			}
			for _, key := range []string{"final", "default", "default_outbound", "detour", "download_detour"} {
				if tag, _ := item[key].(string); tag != "" {
					if err := unknownPrivateRuntime(tag); err != nil {
						return err
					}
					if privateByTag[tag].OwnerUserID != 0 {
						return fmt.Errorf("专属出站 %q 不能用于 %s", tag, key)
					}
				}
			}
			if members, ok := item["outbounds"].([]any); ok {
				for _, member := range members {
					if tag, _ := member.(string); tag != "" {
						if err := unknownPrivateRuntime(tag); err != nil {
							return err
						}
						if privateByTag[tag].OwnerUserID != 0 {
							return fmt.Errorf("专属出站 %q 不能作为出站组成员", tag)
						}
					}
				}
			}
			if tag, _ := item["outbound"].(string); tag != "" {
				if err := unknownPrivateRuntime(tag); err != nil {
					return err
				}
				if privateByTag[tag].OwnerUserID != 0 {
					if ruleType, exists := item["type"]; exists && ruleType != "default" {
						return fmt.Errorf("专属出站 %q 只能由 default 类型的身份规则使用", tag)
					}
					if inverted {
						return fmt.Errorf("专属出站 %q 的身份范围不能取反", tag)
					}
					var match singbox.RuleInput
					for key, field := range map[string]*[]string{"auth_user": &match.AuthUser, "inbound": &match.Inbound} {
						if text, ok := item[key].(string); ok {
							*field = []string{text}
						} else if values, exists := item[key]; exists {
							encoded, err := json.Marshal(values)
							if err != nil {
								return err
							}
							if err := json.Unmarshal(encoded, field); err != nil {
								return err
							}
						}
					}
					if err := validatePrivateRouteScope(db, serverID, privateByTag[tag], match); err != nil {
						return err
					}
				}
			}
			for _, child := range item {
				if err := inspect(child, inverted); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return inspect(root, false)
}

func replaceImportedRules(tx *gorm.DB, serverID uint, parsed []singbox.ParsedRule) error {
	if err := tx.Where("server_id = ?", serverID).Delete(&model.RouteRule{}).Error; err != nil {
		return err
	}
	for i, rule := range parsed {
		match, err := json.Marshal(rule.Match)
		if err != nil {
			return err
		}
		row := &model.RouteRule{
			ServerID: serverID, Sort: i, Match: model.JSONText(match),
			Outbound: rule.Outbound, Enabled: true, Remark: "同步自服务器配置",
		}
		if err := tx.Create(row).Error; err != nil {
			return err
		}
	}
	return nil
}

func syncImportedRuleSets(tx *gorm.DB, serverID uint, parsed []singbox.RuleSetInput) error {
	var assigned []model.ServerRuleSet
	if err := tx.Where("server_id = ?", serverID).Find(&assigned).Error; err != nil {
		return err
	}
	assignedByID := make(map[uint]model.ServerRuleSet, len(assigned))
	for _, assignment := range assigned {
		assignedByID[assignment.RuleSetID] = assignment
	}
	var existing []model.RuleSet
	if err := tx.Find(&existing).Error; err != nil {
		return err
	}
	byTag := make(map[string]model.RuleSet, len(existing))
	for _, row := range existing {
		byTag[row.Tag] = row
	}
	keepIDs := make([]uint, 0, len(parsed))
	for _, rs := range parsed {
		format := rs.Format
		if format != "source" {
			format = "binary"
		}
		typ := rs.Type
		if typ != "local" {
			typ = "remote"
		}
		row, ok := byTag[rs.Tag]
		if !ok {
			row = model.RuleSet{Tag: rs.Tag}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			byTag[rs.Tag] = row
		} else if row.Type != typ || row.Format != format || row.URL != rs.URL || row.Path != rs.Path || row.UpdateInterval != rs.UpdateInterval {
			var otherRefs int64
			if err := tx.Model(&model.ServerRuleSet{}).
				Where("rule_set_id = ? AND server_id <> ?", row.ID, serverID).
				Count(&otherRefs).Error; err != nil {
				return err
			}
			if otherRefs > 0 {
				return fmt.Errorf("规则集 %q 已被其它服务器引用且配置不一致，请先在共享规则集中统一修改或使用不同 tag", rs.Tag)
			}
		}
		if err := tx.Model(&model.RuleSet{}).Where("id = ?", row.ID).Updates(map[string]any{
			"type": typ, "format": format, "url": rs.URL, "path": rs.Path,
			"update_interval": rs.UpdateInterval,
		}).Error; err != nil {
			return err
		}
		keepIDs = append(keepIDs, row.ID)
		assignment := assignedByID[row.ID]
		if assignment.ID == 0 {
			assignment = model.ServerRuleSet{ServerID: serverID, RuleSetID: row.ID}
		}
		assignment.DownloadDetour = rs.DownloadDetour
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "server_id"}, {Name: "rule_set_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"download_detour", "updated_at"}),
		}).Create(&assignment).Error; err != nil {
			return err
		}
	}
	if len(keepIDs) == 0 {
		return tx.Where("server_id = ?", serverID).Delete(&model.ServerRuleSet{}).Error
	}
	return tx.Where("server_id = ? AND rule_set_id NOT IN ?", serverID, keepIDs).Delete(&model.ServerRuleSet{}).Error
}
