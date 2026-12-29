package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

var supportedOutboundTypes = map[string]bool{
	"direct": true, "shadowsocks": true, "snell": true, "socks": true, "http": true,
	"tuic": true, "trojan": true, "anytls": true, "vless": true, "vmess": true,
	"hysteria2": true,
}

// ---------- outbounds ----------

func (a *App) listOutbounds(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var rows []model.Outbound
	if err := a.db.Where("server_id = ? AND owner_user_id = ?", id, 0).Order("sort, id").Find(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"outbounds": rows})
}

type outboundReq struct {
	Tag         string          `json:"tag"`
	Type        string          `json:"type"`
	OwnerUserID uint            `json:"owner_user_id,omitempty"`
	Settings    json.RawMessage `json:"settings"`
	Remark      *string         `json:"remark"`
	Sort        *int            `json:"sort"`
	// Set only when imported from a panel node; the config build then renders
	// this outbound from that node instead of the stored snapshot.
	SourceKind string `json:"source_kind,omitempty"`
	SourceID   uint   `json:"source_id,omitempty"`
}

func (a *App) createOutbound(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var req outboundReq
	if !bindJSON(c, &req) {
		return
	}
	unlockOperation := a.lockServerOperation(id)
	defer unlockOperation()
	if !a.requireManagedMode(c, id) {
		return
	}
	if req.OwnerUserID != 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "专属出站请通过用户出站接口创建"})
		return
	}
	a.userAccessMu.Lock()
	req.Tag = strings.TrimSpace(req.Tag)
	if req.Tag == "" {
		a.userAccessMu.Unlock()
		c.JSON(http.StatusBadRequest, gin.H{"error": "标签必填"})
		return
	}
	if req.Tag == "direct" {
		a.userAccessMu.Unlock()
		c.JSON(http.StatusBadRequest, gin.H{"error": "direct 为内置出站，无需添加"})
		return
	}
	if !supportedOutboundTypes[req.Type] {
		a.userAccessMu.Unlock()
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported outbound type: " + req.Type})
		return
	}
	sourceKind, sourceID, err := a.outboundSourceLink(id, req.SourceKind, req.SourceID)
	if err != nil {
		a.userAccessMu.Unlock()
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	req.Settings = normalizeOutboundSettingsJSON(req.Settings)
	if err := a.validateOutbound(a.db, id, 0, req.Tag, req.Type, req.OwnerUserID, req.Settings); err != nil {
		a.userAccessMu.Unlock()
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	remark := ""
	if req.Remark != nil {
		remark = *req.Remark
	}
	sortOrder := 0
	if req.Sort != nil {
		sortOrder = *req.Sort
	} else {
		var sortStat struct {
			Count int64
			Max   int
		}
		if err := a.db.Model(&model.Outbound{}).
			Where("server_id = ? AND owner_user_id = ?", id, 0).
			Select("COUNT(*) as count, COALESCE(MAX(sort), 0) as max").
			Scan(&sortStat).Error; err != nil {
			a.userAccessMu.Unlock()
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if sortStat.Count > 0 {
			sortOrder = sortStat.Max + 10
		}
	}
	ob := &model.Outbound{
		ServerID: id, OwnerUserID: req.OwnerUserID, Tag: req.Tag, Type: req.Type,
		Settings: model.JSONText(req.Settings), Remark: remark, Sort: sortOrder,
		SourceKind: sourceKind, SourceID: sourceID,
	}
	if err := a.db.Create(ob).Error; err != nil {
		a.userAccessMu.Unlock()
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.userAccessMu.Unlock()
	if ob.SourceKind == model.OutboundSourceInbound && ob.SourceID != 0 {
		a.recordStagedRoutingSourceAdd(id, ob.SourceID)
	}
	a.stageConfigAndRespond(c, id, gin.H{"outbound": ob})
}

func (a *App) updateOutbound(c *gin.Context) {
	sid, ok := uintParam(c, "id")
	if !ok {
		return
	}
	oid, ok := uintParam(c, "outboundID")
	if !ok {
		return
	}
	var req outboundReq
	if !bindJSON(c, &req) {
		return
	}
	unlockOperation := a.lockServerOperation(sid)
	defer unlockOperation()
	if !a.requireManagedMode(c, sid) {
		return
	}
	var ob model.Outbound
	if err := a.db.Where("id = ? AND server_id = ? AND owner_user_id = ?", oid, sid, 0).First(&ob).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "outbound not found"})
		return
	}
	if req.OwnerUserID != 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "公共出站不能更改所属用户"})
		return
	}
	a.userAccessMu.Lock()
	accessLocked := true
	defer func() {
		if accessLocked {
			a.userAccessMu.Unlock()
		}
	}()
	nextTag := ob.Tag
	if req.Tag != "" {
		nextTag = strings.TrimSpace(req.Tag)
	}
	nextType := ob.Type
	if req.Type != "" {
		nextType = req.Type
	}
	nextSettings := json.RawMessage(ob.Settings)
	if len(req.Settings) > 0 {
		nextSettings = req.Settings
	}
	nextSettings = normalizeOutboundSettingsJSON(nextSettings)
	// Editing a node-imported outbound through the manual form freezes it: the
	// edited parameters are the administrator's, so it stops following the node.
	previous := ob
	if req.SourceKind == "" && req.SourceID == 0 {
		ob.SourceKind, ob.SourceID = "", 0
	} else {
		sourceKind, sourceID, err := a.outboundSourceLink(sid, req.SourceKind, req.SourceID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		ob.SourceKind, ob.SourceID = sourceKind, sourceID
	}
	if err := a.validateOutbound(a.db, sid, ob.ID, nextTag, nextType, ob.OwnerUserID, nextSettings); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	oldTag := ob.Tag
	if oldTag != nextTag {
		for _, key := range []string{"outbound", "detour", "download_detour"} {
			refs, err := preservedConfigReferences(a.db, sid, key)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
			if refs[oldTag] {
				c.JSON(http.StatusConflict, gin.H{"error": "该出站仍被自定义配置引用，请先在配置文件中修改引用"})
				return
			}
		}
	}
	ob.Tag = nextTag
	ob.Type = nextType
	ob.Settings = model.JSONText(nextSettings)
	if req.Remark != nil {
		ob.Remark = *req.Remark
	}
	if req.Sort != nil {
		ob.Sort = *req.Sort
	}
	tx := a.db.Begin()
	if tx.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": tx.Error.Error()})
		return
	}
	if oldTag != ob.Tag {
		if err := tx.Model(&model.RouteRule{}).Where("server_id = ? AND outbound = ?", sid, oldTag).Update("outbound", ob.Tag).Error; err != nil {
			tx.Rollback()
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if err := tx.Model(&model.Server{}).Where("id = ? AND final_outbound = ?", sid, oldTag).Update("final_outbound", ob.Tag).Error; err != nil {
			tx.Rollback()
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if err := tx.Model(&model.ServerRuleSet{}).Where("server_id = ? AND download_detour = ?", sid, oldTag).Update("download_detour", ob.Tag).Error; err != nil {
			tx.Rollback()
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if err := renameManagedDetourRefs(tx, sid, oldTag, ob.Tag, ob.ID); err != nil {
			tx.Rollback()
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}
	if err := tx.Save(&ob).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.userAccessMu.Unlock()
	accessLocked = false
	if previous.SourceKind == model.OutboundSourceInbound && previous.SourceID != 0 &&
		(previous.SourceKind != ob.SourceKind || previous.SourceID != ob.SourceID) {
		a.recordStagedRoutingSourceRemove(sid, previous.SourceID)
	}
	if ob.SourceKind == model.OutboundSourceInbound && ob.SourceID != 0 &&
		(previous.SourceKind != ob.SourceKind || previous.SourceID != ob.SourceID) {
		a.recordStagedRoutingSourceAdd(sid, ob.SourceID)
	}
	a.stageConfigAndRespond(c, sid, gin.H{"outbound": ob})
}

func (a *App) deleteOutbound(c *gin.Context) {
	sid, ok := uintParam(c, "id")
	if !ok {
		return
	}
	unlockOperation := a.lockServerOperation(sid)
	defer unlockOperation()
	oid, ok := uintParam(c, "outboundID")
	if !ok {
		return
	}
	if !a.requireManagedMode(c, sid) {
		return
	}
	var ob model.Outbound
	if err := a.db.Where("id = ? AND server_id = ? AND owner_user_id = ?", oid, sid, 0).First(&ob).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "outbound not found"})
		return
	}
	var ruleCount int64
	if err := a.db.Model(&model.RouteRule{}).Where("server_id = ? AND outbound = ?", sid, ob.Tag).Count(&ruleCount).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var finalCount int64
	if err := a.db.Model(&model.Server{}).Where("id = ? AND final_outbound = ?", sid, ob.Tag).Count(&finalCount).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var ruleSetCount int64
	if err := a.db.Model(&model.ServerRuleSet{}).Where("server_id = ? AND download_detour = ?", sid, ob.Tag).Count(&ruleSetCount).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if ruleCount > 0 || finalCount > 0 || ruleSetCount > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "该出站仍被分流规则、final 或规则集下载引用，请先修改引用"})
		return
	}
	if detourReferenced, err := serverManagedDetourReferenced(a.db, sid, ob.Tag, ob.ID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	} else if detourReferenced {
		c.JSON(http.StatusConflict, gin.H{"error": "该出站仍被其它入站或出站的 detour 引用，请先修改引用"})
		return
	}
	for _, key := range []string{"outbound", "detour", "download_detour"} {
		refs, err := preservedConfigReferences(a.db, sid, key)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if refs[ob.Tag] {
			c.JSON(http.StatusConflict, gin.H{"error": "该出站仍被自定义配置引用，请先修改引用"})
			return
		}
	}
	if err := a.db.Delete(&ob).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if ob.SourceKind == model.OutboundSourceInbound && ob.SourceID != 0 {
		a.recordStagedRoutingSourceRemove(sid, ob.SourceID)
	}
	a.stageConfigAndRespond(c, sid, gin.H{"ok": true})
}

func (a *App) reorderOutbounds(c *gin.Context) {
	sid, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var req reorderRulesReq
	if !bindJSON(c, &req) {
		return
	}
	unlockOperation := a.lockServerOperation(sid)
	defer unlockOperation()
	if rejectTooManyIDs(c, req.Order) {
		return
	}
	var existing []uint
	if err := a.db.Model(&model.Outbound{}).Where("server_id = ? AND owner_user_id = ?", sid, 0).Pluck("id", &existing).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if len(req.Order) != len(existing) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "排序列表必须包含该节点的全部出站"})
		return
	}
	allowed := make(map[uint]bool, len(existing))
	for _, id := range existing {
		allowed[id] = true
	}
	seen := make(map[uint]bool, len(req.Order))
	for _, id := range req.Order {
		if !allowed[id] || seen[id] {
			c.JSON(http.StatusBadRequest, gin.H{"error": "排序列表包含无效或重复的出站"})
			return
		}
		seen[id] = true
	}
	if err := a.db.Transaction(func(tx *gorm.DB) error {
		for i, outboundID := range req.Order {
			if err := tx.Model(&model.Outbound{}).
				Where("id = ? AND server_id = ? AND owner_user_id = ?", outboundID, sid, 0).
				Update("sort", i*10).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// testOutbound asks the node itself to open a TCP connection to this landing
// target, so the admin can tell "the landing is down" apart from "the panel
// can't reach it" — the check runs from the node, not from the panel.
func (a *App) testOutbound(c *gin.Context) {
	sid, ok := uintParam(c, "id")
	if !ok {
		return
	}
	oid, ok := uintParam(c, "outboundID")
	if !ok {
		return
	}
	var ob model.Outbound
	if err := a.db.Where("id = ? AND server_id = ? AND owner_user_id = ?", oid, sid, 0).First(&ob).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "outbound not found"})
		return
	}
	var st outboundStoredSettings
	if len(ob.Settings) > 0 {
		_ = json.Unmarshal(ob.Settings, &st)
	}
	if ob.Referenced() {
		if client, err := a.outboundSourceClient(&ob, sid); err == nil {
			ob.Type = client.Type
			st = outboundStoredSettings{
				Server: client.Server, ServerPort: client.ServerPort,
				Settings: client.Settings,
			}
		} else if errors.Is(err, errNodeAddress) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	if st.Server == "" || st.ServerPort == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该出站没有落地地址或端口"})
		return
	}
	if isLoopbackOrUnspecifiedHost(st.Server) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "落地服务器不能指向本机回环或未指定地址"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	res, err := a.hub.SendCommand(ctx, sid, protocol.CmdTestOutbound, outboundTestCommand(ob.Type, st))
	if err != nil {
		if strings.Contains(err.Error(), "unknown command") {
			c.JSON(http.StatusBadRequest, gin.H{"error": "该节点的 Agent 版本过旧，请先点「升级 Agent」"})
			return
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	var data protocol.TestOutboundData
	if err := json.Unmarshal(res.Data, &data); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "解析测试结果失败"})
		return
	}
	targetHost := strings.Trim(strings.TrimSpace(st.Server), "[]")
	c.JSON(http.StatusOK, gin.H{
		"ok": data.OK, "latency_ms": data.LatencyMS, "error": data.Error,
		"inconclusive": data.Inconclusive, "note": data.Note,
		"target": net.JoinHostPort(targetHost, strconv.Itoa(st.ServerPort)),
	})
}

// outboundTestCommand picks the probe that matches the landing's transport.
// hysteria2 and tuic run over QUIC and never listen on TCP, so a TCP connect
// would report every healthy QUIC landing as down.
func outboundTestCommand(typ string, st outboundStoredSettings) protocol.TestOutboundCmd {
	cmd := protocol.TestOutboundCmd{Host: strings.Trim(strings.TrimSpace(st.Server), "[]"), Port: st.ServerPort}
	switch typ {
	case "hysteria2", "hysteria", "tuic":
		cmd.Network = "quic"
		// salamander/gecko wrap every datagram; without the key the server
		// stays silent. ObfsPassword alone has meant salamander historically.
		cmd.Obfuscated = typ != "tuic" && (st.Settings.ObfsType != "" || st.Settings.ObfsPassword != "")
	}
	return cmd
}

// ---------- route rules ----------

func (a *App) listRules(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var rows []model.RouteRule
	if err := a.db.Where("server_id = ?", id).Order("sort, id").Find(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	editable := make([]model.RouteRule, 0, len(rows))
	for _, row := range rows {
		if !derivedForwardMatch(row.Match) {
			editable = append(editable, row)
		}
	}
	c.JSON(http.StatusOK, gin.H{"rules": editable})
}

type ruleReq struct {
	// Sort/Remark are pointers so an update that omits them keeps the stored
	// value instead of resetting the rule's position in the match chain.
	Sort     *int            `json:"sort"`
	Match    json.RawMessage `json:"match"`
	Outbound string          `json:"outbound"`
	Remark   *string         `json:"remark"`
	Enabled  *bool           `json:"enabled"`
}

func ruleHasMatch(r singbox.RuleInput) bool {
	return singbox.HasRuleMatch(r)
}

func (a *App) createRule(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var req ruleReq
	if !bindJSON(c, &req) {
		return
	}
	unlockOperation := a.lockServerOperation(id)
	defer unlockOperation()
	if !a.requireManagedMode(c, id) {
		return
	}
	if strings.TrimSpace(req.Outbound) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "目标出站必填"})
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	r := &model.RouteRule{
		ServerID: id, Match: model.JSONText(req.Match),
		Outbound: strings.TrimSpace(req.Outbound), Enabled: enabled,
	}
	if req.Sort != nil {
		r.Sort = *req.Sort
	} else {
		var ri singbox.RuleInput
		_ = json.Unmarshal(req.Match, &ri)
		isTargeted := ruleHasMatch(ri)

		if isTargeted {
			// 精细规则/规则集默认置顶（最高优先级）
			var minSort struct{ Min int }
			a.db.Model(&model.RouteRule{}).Where("server_id = ?", id).Select("COALESCE(MIN(sort), 0) as min").Scan(&minSort)
			r.Sort = minSort.Min - 10
		} else {
			var maxSort struct{ Max int }
			a.db.Model(&model.RouteRule{}).Where("server_id = ?", id).Select("COALESCE(MAX(sort), 0) as max").Scan(&maxSort)
			r.Sort = maxSort.Max + 10
		}
	}
	if req.Remark != nil {
		r.Remark = *req.Remark
	}
	tx := a.db.Begin()
	if tx.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": tx.Error.Error()})
		return
	}
	if err := attachRuleSetsToServer(tx, id, req.Match); err != nil {
		tx.Rollback()
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := a.validateRule(tx, id, req.Match, strings.TrimSpace(req.Outbound)); err != nil {
		tx.Rollback()
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := tx.Create(r).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := syncServerRuleSets(tx, id); err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.stageConfigAndRespond(c, id, gin.H{"rule": r})
}

func (a *App) updateRule(c *gin.Context) {
	sid, ok := uintParam(c, "id")
	if !ok {
		return
	}
	rid, ok := uintParam(c, "ruleID")
	if !ok {
		return
	}
	var req ruleReq
	if !bindJSON(c, &req) {
		return
	}
	unlockOperation := a.lockServerOperation(sid)
	defer unlockOperation()
	if !a.requireManagedMode(c, sid) {
		return
	}
	var r model.RouteRule
	if err := a.db.Where("id = ? AND server_id = ?", rid, sid).First(&r).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "rule not found"})
		return
	}
	if derivedForwardMatch(r.Match) {
		c.JSON(http.StatusConflict, gin.H{"error": "派生路由由用户转发功能管理，请在用户控制台修改转发"})
		return
	}
	nextMatch := json.RawMessage(r.Match)
	if len(req.Match) > 0 {
		nextMatch = req.Match
	}
	nextOutbound := r.Outbound
	if strings.TrimSpace(req.Outbound) != "" {
		nextOutbound = strings.TrimSpace(req.Outbound)
	}
	if req.Sort != nil {
		r.Sort = *req.Sort
	}
	r.Match = model.JSONText(nextMatch)
	r.Outbound = nextOutbound
	if req.Remark != nil {
		r.Remark = *req.Remark
	}
	if req.Enabled != nil {
		r.Enabled = *req.Enabled
	}
	tx := a.db.Begin()
	if tx.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": tx.Error.Error()})
		return
	}
	if err := attachRuleSetsToServer(tx, sid, nextMatch); err != nil {
		tx.Rollback()
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := a.validateRule(tx, sid, nextMatch, nextOutbound); err != nil {
		tx.Rollback()
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := tx.Save(&r).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := syncServerRuleSets(tx, sid); err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.stageConfigAndRespond(c, sid, gin.H{"rule": r})
}

func (a *App) deleteRule(c *gin.Context) {
	sid, ok := uintParam(c, "id")
	if !ok {
		return
	}
	unlockOperation := a.lockServerOperation(sid)
	defer unlockOperation()
	rid, ok := uintParam(c, "ruleID")
	if !ok {
		return
	}
	if !a.requireManagedMode(c, sid) {
		return
	}
	var rule model.RouteRule
	if err := a.db.Where("id = ? AND server_id = ?", rid, sid).First(&rule).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "rule not found"})
		return
	}
	if derivedForwardMatch(rule.Match) {
		c.JSON(http.StatusConflict, gin.H{"error": "派生路由由用户转发功能管理，请在用户控制台删除转发"})
		return
	}
	if err := a.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Where("id = ? AND server_id = ?", rid, sid).Delete(&model.RouteRule{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return syncServerRuleSets(tx, sid)
	}); err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{"error": "rule not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.stageConfigAndRespond(c, sid, gin.H{"ok": true})
}

type reorderRulesReq struct {
	Order []uint `json:"order"`
}

func (a *App) reorderRules(c *gin.Context) {
	sid, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var req reorderRulesReq
	if !bindJSON(c, &req) {
		return
	}
	unlockOperation := a.lockServerOperation(sid)
	defer unlockOperation()
	if !a.requireManagedMode(c, sid) {
		return
	}
	if rejectTooManyIDs(c, req.Order) {
		return
	}
	var rows []model.RouteRule
	if err := a.db.Where("server_id = ?", sid).Find(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var existing []uint
	for _, row := range rows {
		if !derivedForwardMatch(row.Match) {
			existing = append(existing, row.ID)
		}
	}
	allowed := make(map[uint]bool, len(existing))
	for _, id := range existing {
		allowed[id] = true
	}
	seen := make(map[uint]bool, len(req.Order))
	if len(req.Order) != len(existing) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "排序列表必须包含该节点的全部规则"})
		return
	}
	for _, id := range req.Order {
		if !allowed[id] || seen[id] {
			c.JSON(http.StatusBadRequest, gin.H{"error": "排序列表包含无效或重复的规则"})
			return
		}
		seen[id] = true
	}
	tx := a.db.Begin()
	if tx.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": tx.Error.Error()})
		return
	}
	for i, ruleID := range req.Order {
		if err := tx.Model(&model.RouteRule{}).Where("id = ? AND server_id = ?", ruleID, sid).Update("sort", i*10).Error; err != nil {
			tx.Rollback()
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}
	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.stageConfigAndRespond(c, sid, gin.H{"ok": true})
}

// ---------- rule-sets ----------

// Rule sets are panel-level definitions. Servers are attached automatically
// when a route rule references one, so there is no per-server rule-set screen.

func (a *App) listSharedRuleSets(c *gin.Context) {
	var rows []model.RuleSet
	if err := a.db.Order("id").Find(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	references, err := ruleSetServerReferences(a.db)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	type row struct {
		model.RuleSet
		ServerIDs []uint `json:"server_ids"`
	}
	out := make([]row, 0, len(rows))
	for _, rs := range rows {
		out = append(out, row{RuleSet: rs, ServerIDs: references[rs.Tag]})
	}
	c.JSON(http.StatusOK, gin.H{"rulesets": out})
}

// ruleSetServerReferences derives which servers actually use each shared
// rule-set from their saved route rules. Assignments are not an independent
// editor state: a rule-set is shown on a server only while a rule references
// it. This also keeps the list truthful for data written before automatic
// assignment cleanup existed.
func ruleSetServerReferences(db *gorm.DB) (map[string][]uint, error) {
	var rows []model.RouteRule
	if err := db.Select("server_id", "match").Find(&rows).Error; err != nil {
		return nil, err
	}
	references := make(map[string]map[uint]struct{})
	for _, row := range rows {
		var rule singbox.RuleInput
		if len(row.Match) == 0 || json.Unmarshal(row.Match, &rule) != nil {
			continue
		}
		for _, tag := range rule.RuleSet {
			if references[tag] == nil {
				references[tag] = make(map[uint]struct{})
			}
			references[tag][row.ServerID] = struct{}{}
		}
	}
	out := make(map[string][]uint, len(references))
	for tag, ids := range references {
		list := make([]uint, 0, len(ids))
		for id := range ids {
			list = append(list, id)
		}
		sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
		out[tag] = list
	}
	return out, nil
}

type ruleSetReq struct {
	Tag            string `json:"tag"`
	Type           string `json:"type"`
	Format         string `json:"format"`
	URL            string `json:"url"`
	Path           string `json:"path"`
	UpdateInterval string `json:"update_interval"`
}

func normalizeRuleSetReq(req *ruleSetReq) error {
	req.Tag = strings.TrimSpace(req.Tag)
	req.Type = strings.TrimSpace(req.Type)
	req.Format = strings.TrimSpace(req.Format)
	req.URL = strings.TrimSpace(req.URL)
	req.Path = strings.TrimSpace(req.Path)
	req.UpdateInterval = strings.TrimSpace(req.UpdateInterval)
	if err := validateTag(req.Tag); err != nil {
		return err
	}
	if req.Type == "" {
		req.Type = "remote"
	}
	if req.Type != "remote" && req.Type != "local" {
		return fmt.Errorf("规则集类型只能是 remote 或 local")
	}
	if req.Format != "source" {
		req.Format = "binary"
	}
	if req.Type == "local" {
		if req.Path == "" {
			return fmt.Errorf("本地规则集路径必填")
		}
		req.URL = ""
		req.UpdateInterval = ""
		return nil
	}
	if req.URL == "" {
		return fmt.Errorf("远程规则集 URL 必填")
	}
	parsedURL, err := url.Parse(req.URL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		return fmt.Errorf("远程规则集 URL 必须是有效的 http(s):// 地址")
	}
	normalizedInterval, err := normalizeRuleSetUpdateInterval(req.UpdateInterval)
	if err != nil {
		return err
	}
	req.UpdateInterval = normalizedInterval
	req.Path = ""
	return nil
}

func normalizeRuleSetUpdateInterval(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	const (
		minInterval = time.Minute
		maxInterval = 30 * 24 * time.Hour
	)
	if mins, err := strconv.Atoi(raw); err == nil {
		if mins < 1 || time.Duration(mins)*time.Minute > maxInterval {
			return "", fmt.Errorf("更新间隔必须在 1 分钟至 43200 分钟之间")
		}
		return fmt.Sprintf("%dm", mins), nil
	}
	d, err := parseRuleSetDuration(raw)
	if err != nil || d < minInterval || d > maxInterval {
		return "", fmt.Errorf("更新间隔格式无效，请设置在 1 分钟至 43200 分钟之间（如 60m）")
	}
	return raw, nil
}

func parseRuleSetDuration(raw string) (time.Duration, error) {
	if raw == "" || raw[0] == '-' || raw[0] == '+' {
		return 0, fmt.Errorf("invalid duration")
	}
	if !strings.ContainsAny(raw, "dD") {
		return time.ParseDuration(raw)
	}
	var total time.Duration
	rest := strings.ToLower(raw)
	for len(rest) > 0 {
		idx := strings.IndexByte(rest, 'd')
		if idx < 0 {
			tail, err := time.ParseDuration(rest)
			if err != nil {
				return 0, err
			}
			return total + tail, nil
		}
		days, err := strconv.Atoi(rest[:idx])
		if err != nil || days < 0 {
			return 0, fmt.Errorf("invalid day duration")
		}
		total += time.Duration(days) * 24 * time.Hour
		rest = rest[idx+1:]
	}
	return total, nil
}

func (a *App) createSharedRuleSet(c *gin.Context) {
	var req ruleSetReq
	if !bindJSON(c, &req) {
		return
	}
	if err := normalizeRuleSetReq(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	a.ruleSetMu.Lock()
	defer a.ruleSetMu.Unlock()
	var duplicate int64
	if err := a.db.Model(&model.RuleSet{}).Where("tag = ?", req.Tag).Count(&duplicate).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if duplicate > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "规则集标签已存在"})
		return
	}
	rs := &model.RuleSet{Tag: req.Tag, Type: req.Type, Format: req.Format, URL: req.URL, Path: req.Path, UpdateInterval: req.UpdateInterval}
	if err := a.db.Create(rs).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ruleset": rs})
}

func (a *App) updateSharedRuleSet(c *gin.Context) {
	rsid, ok := uintParam(c, "rulesetID")
	if !ok {
		return
	}
	var req ruleSetReq
	if !bindJSON(c, &req) {
		return
	}
	if err := normalizeRuleSetReq(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	a.ruleSetMu.Lock()
	defer a.ruleSetMu.Unlock()
	var serverIDs []uint
	if err := a.db.Model(&model.Server{}).Order("id").Pluck("id", &serverIDs).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	unlockServers := a.lockServerOperations(serverIDs)
	defer unlockServers()

	var rs model.RuleSet
	if err := a.db.First(&rs, rsid).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "ruleset not found"})
		return
	}
	var duplicate int64
	if err := a.db.Model(&model.RuleSet{}).Where("tag = ? AND id <> ?", req.Tag, rs.ID).Count(&duplicate).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if duplicate > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "规则集标签已存在"})
		return
	}
	var assignments []model.ServerRuleSet
	if err := a.db.Where("rule_set_id = ?", rs.ID).Find(&assignments).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	oldTag := rs.Tag
	tx := a.db.Begin()
	if tx.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": tx.Error.Error()})
		return
	}
	if oldTag != req.Tag {
		if err := renameSharedRuleSetRefs(tx, oldTag, req.Tag); err != nil {
			tx.Rollback()
			status := http.StatusInternalServerError
			if errors.Is(err, errRuleSetReferencedInOverlay) {
				status = http.StatusConflict
			}
			c.JSON(status, gin.H{"error": err.Error()})
			return
		}
	}
	if err := tx.Model(&rs).Updates(map[string]any{
		"tag": req.Tag, "type": req.Type, "format": req.Format, "url": req.URL, "path": req.Path, "update_interval": req.UpdateInterval,
	}).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	affectedServerIDs := make([]uint, 0, len(assignments))
	for _, assignment := range assignments {
		affectedServerIDs = append(affectedServerIDs, assignment.ServerID)
	}
	if err := bumpManagedConfigRevision(tx, affectedServerIDs); err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	for _, sid := range normalizedIDs(affectedServerIDs) {
		a.hub.publishConfigDirty(sid, true)
	}
	if a.orch != nil {
		for _, assignment := range assignments {
			a.orch.PushConfigIfManaged(assignment.ServerID)
		}
	}
	c.JSON(http.StatusOK, gin.H{"ruleset": rs})
}

func (a *App) deleteSharedRuleSet(c *gin.Context) {
	rsid, ok := uintParam(c, "rulesetID")
	if !ok {
		return
	}
	a.ruleSetMu.Lock()
	defer a.ruleSetMu.Unlock()
	var serverIDs []uint
	if err := a.db.Model(&model.Server{}).Order("id").Pluck("id", &serverIDs).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	unlockServers := a.lockServerOperations(serverIDs)
	defer unlockServers()

	var (
		assignments       []model.ServerRuleSet
		errRuleSetMissing = errors.New("ruleset not found")
		errRuleSetInUse   = errors.New("该规则集仍被分流规则引用，请先修改相关规则")
	)
	if err := a.db.Transaction(func(tx *gorm.DB) error {
		var rs model.RuleSet
		if err := tx.First(&rs, rsid).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errRuleSetMissing
			}
			return err
		}
		referenced, err := sharedRuleSetReferencedAnywhere(tx, rs.Tag)
		if err != nil {
			return err
		}
		if referenced {
			return errRuleSetInUse
		}
		if err := tx.Where("rule_set_id = ?", rs.ID).Find(&assignments).Error; err != nil {
			return err
		}
		if err := tx.Where("rule_set_id = ?", rs.ID).Delete(&model.ServerRuleSet{}).Error; err != nil {
			return err
		}
		affectedServerIDs := make([]uint, 0, len(assignments))
		for _, assignment := range assignments {
			affectedServerIDs = append(affectedServerIDs, assignment.ServerID)
		}
		if err := bumpManagedConfigRevision(tx, affectedServerIDs); err != nil {
			return err
		}
		return tx.Delete(&rs).Error
	}); err != nil {
		switch {
		case errors.Is(err, errRuleSetMissing):
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		case errors.Is(err, errRuleSetInUse):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return
	}
	if a.orch != nil {
		for _, assignment := range assignments {
			a.hub.publishConfigDirty(assignment.ServerID, true)
			a.orch.PushConfigIfManaged(assignment.ServerID)
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ---------- final outbound ----------

type finalReq struct {
	Outbound string `json:"outbound"`
}

func (a *App) setFinalOutbound(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var req finalReq
	if !bindJSON(c, &req) {
		return
	}
	unlockOperation := a.lockServerOperation(id)
	defer unlockOperation()
	if !a.requireManagedMode(c, id) {
		return
	}
	final := strings.TrimSpace(req.Outbound)
	if final == "" {
		final = "direct"
	}
	exists, err := a.outboundExists(a.db, id, final)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if !exists || final == "block" || final == "reject" || final == "sniff" || final == "hijack-dns" || final == "resolve" || final == "route-options" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "final 出站不存在或不能作为默认出站"})
		return
	}
	if err := a.db.Model(&model.Server{}).Where("id = ?", id).Update("final_outbound", final).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.stageConfigAndRespond(c, id, gin.H{"ok": true, "final_outbound": final})
}

func (a *App) applyServerConfig(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	unlockOperation := a.lockServerOperation(id)
	defer unlockOperation()
	a.applyConfigAndRespond(c, id, gin.H{"ok": true})
}

type logLevelReq struct {
	Level string `json:"level"`
}

func (a *App) setLogLevel(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var req logLevelReq
	if !bindJSON(c, &req) {
		return
	}
	unlockOperation := a.lockServerOperation(id)
	defer unlockOperation()
	if !a.requireManagedMode(c, id) {
		return
	}
	level, valid := singbox.NormalizeLogLevel(req.Level)
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "日志级别无效，仅支持 trace / debug / info / warn / error / fatal / panic"})
		return
	}
	if err := a.db.Model(&model.Server{}).Where("id = ?", id).Updates(map[string]any{
		"log_level":          level,
		"config_initialized": true,
		"config_revision":    gorm.Expr("config_revision + 1"),
	}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if a.hub != nil {
		a.hub.publishConfigDirty(id, true)
	}
	a.applyConfigAndRespond(c, id, gin.H{"ok": true, "log_level": level})
}

func bumpManagedConfigRevision(tx *gorm.DB, serverIDs []uint) error {
	ids := normalizedIDs(serverIDs)
	if len(ids) == 0 {
		return nil
	}
	return tx.Model(&model.Server{}).
		Where("id IN ? AND (config_mode <> ? OR config_mode IS NULL OR raw_config IS NULL)", ids, model.ConfigModeRaw).
		Update("config_revision", gorm.Expr("config_revision + 1")).Error
}

func serverManagedDetourReferenced(db *gorm.DB, serverID uint, tag string, excludeOutboundID uint) (bool, error) {
	if tag == "" {
		return false, nil
	}
	var outbounds []model.Outbound
	if err := db.Select("id", "settings").Where("server_id = ? AND id <> ?", serverID, excludeOutboundID).Find(&outbounds).Error; err != nil {
		return false, err
	}
	for _, ob := range outbounds {
		if jsonHasKeyValue(ob.Settings, "detour", tag) {
			return true, nil
		}
	}
	var inbounds []model.Inbound
	if err := db.Select("id", "settings").Where("server_id = ?", serverID).Find(&inbounds).Error; err != nil {
		return false, err
	}
	for _, ib := range inbounds {
		if jsonHasKeyValue(ib.Settings, "detour", tag) {
			return true, nil
		}
	}
	return false, nil
}

func renameManagedDetourRefs(tx *gorm.DB, serverID uint, oldTag, newTag string, excludeOutboundID uint) error {
	if oldTag == "" || oldTag == newTag {
		return nil
	}
	var outbounds []model.Outbound
	if err := tx.Select("id", "settings").Where("server_id = ? AND id <> ?", serverID, excludeOutboundID).Find(&outbounds).Error; err != nil {
		return err
	}
	for _, ob := range outbounds {
		updated, changed, err := jsonReplaceKeyValue(ob.Settings, "detour", oldTag, newTag)
		if err != nil {
			return err
		}
		if changed {
			if err := tx.Model(&model.Outbound{}).Where("id = ?", ob.ID).Update("settings", model.JSONText(updated)).Error; err != nil {
				return err
			}
		}
	}
	var inbounds []model.Inbound
	if err := tx.Select("id", "settings").Where("server_id = ?", serverID).Find(&inbounds).Error; err != nil {
		return err
	}
	for _, ib := range inbounds {
		updated, changed, err := jsonReplaceKeyValue(ib.Settings, "detour", oldTag, newTag)
		if err != nil {
			return err
		}
		if changed {
			if err := tx.Model(&model.Inbound{}).Where("id = ?", ib.ID).Update("settings", model.JSONText(updated)).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func jsonHasKeyValue(raw []byte, key, value string) bool {
	if len(raw) == 0 {
		return false
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return false
	}
	var walk func(v any) bool
	walk = func(v any) bool {
		switch node := v.(type) {
		case map[string]any:
			if s, ok := node[key].(string); ok && s == value {
				return true
			}
			for _, child := range node {
				if walk(child) {
					return true
				}
			}
		case []any:
			for _, item := range node {
				if walk(item) {
					return true
				}
			}
		}
		return false
	}
	return walk(parsed)
}

func jsonReplaceKeyValue(raw []byte, key, oldVal, newVal string) ([]byte, bool, error) {
	if len(raw) == 0 {
		return raw, false, nil
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return raw, false, nil
	}
	changed := false
	var walk func(v any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			if s, ok := node[key].(string); ok && s == oldVal {
				node[key] = newVal
				changed = true
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, item := range node {
				walk(item)
			}
		}
	}
	walk(parsed)
	if !changed {
		return raw, false, nil
	}
	out, err := json.Marshal(parsed)
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}
