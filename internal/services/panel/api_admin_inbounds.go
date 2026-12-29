package panel

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

// ---------- inbounds ----------

type inboundReq struct {
	Type       string          `json:"type"`
	Tag        string          `json:"tag"`
	ListenPort int             `json:"listen_port"`
	Settings   json.RawMessage `json:"settings"`
	Remark     *string         `json:"remark"`
	Enabled    *bool           `json:"enabled"`
}

func orderInbounds(tx *gorm.DB) *gorm.DB {
	return tx.Order("sort, id")
}

func (a *App) listInbounds(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var inbounds []model.Inbound
	if err := a.db.Where("server_id = ?", id).Order("sort, id").Find(&inbounds).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"inbounds": inbounds})
}

func inboundTag(typ, tag string) string {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return typ + "-" + randHex(3)
	}
	return tag
}

func inboundSubscriptionServer(raw string) (string, error) {
	host, err := normalizeNodeAddress(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("订阅节点地址无效：%w", err)
	}
	return host, nil
}

func (a *App) createInbound(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var req inboundReq
	if !bindJSON(c, &req) {
		return
	}
	unlockOperation := a.lockServerOperation(id)
	defer unlockOperation()
	if !a.requireManagedMode(c, id) {
		return
	}
	if !supportedInboundTypes[req.Type] {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported inbound type: " + req.Type})
		return
	}
	if req.Type != "tun" && (req.ListenPort <= 0 || req.ListenPort > 65535) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid listen_port"})
		return
	}
	if req.Type == "tun" && (req.ListenPort < 0 || req.ListenPort > 65535) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid listen_port"})
		return
	}

	var st singbox.InboundSettings
	if len(req.Settings) > 0 {
		if err := json.Unmarshal(req.Settings, &st); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid settings: " + err.Error()})
			return
		}
	}
	host, err := inboundSubscriptionServer(st.SubscriptionServer)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	st.SubscriptionServer = host
	st.SyncFromRaw(req.Type)
	if err := st.ValidateMultiUser(req.Type); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := fillInboundSecrets(req.Type, &st); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	syncSecretsToRaw(req.Type, &st)
	// Reject bad settings here: an unusable inbound row would otherwise make
	// EVERY later config push for this server fail, silently.
	if err := st.Validate(req.Type); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	raw, _ := json.Marshal(st)

	tag := inboundTag(req.Type, req.Tag)
	if err := a.validateInboundConfiguration(a.db, id, 0, tag, req.Type, req.ListenPort, st); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	remark := ""
	if req.Remark != nil {
		remark = *req.Remark
	}
	var sortStat struct {
		Count int64
		Max   int
	}
	if err := a.db.Model(&model.Inbound{}).
		Where("server_id = ?", id).
		Select("COUNT(*) as count, COALESCE(MAX(sort), 0) as max").
		Scan(&sortStat).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	nextSort := 0
	if sortStat.Count > 0 {
		nextSort = sortStat.Max + 10
	}
	ib := &model.Inbound{
		ServerID:   id,
		Type:       model.InboundType(req.Type),
		Tag:        tag,
		ListenPort: req.ListenPort,
		Settings:   model.JSONText(raw),
		Remark:     remark,
		Enabled:    enabled,
		Sort:       nextSort,
	}
	if err := a.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(ib).Error; err != nil {
			return err
		}
		return rememberInboundTrafficTag(tx, ib)
	}); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errInboundTrafficTagReserved) {
			status = http.StatusBadRequest
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	a.stageConfigAndRespond(c, id, gin.H{"inbound": ib})
}

func (a *App) updateInbound(c *gin.Context) {
	sid, ok := uintParam(c, "id")
	if !ok {
		return
	}
	iid, ok := uintParam(c, "inboundID")
	if !ok {
		return
	}
	var req inboundReq
	if !bindJSON(c, &req) {
		return
	}
	unlockOperation := a.lockServerOperation(sid)
	defer unlockOperation()
	if !a.requireManagedMode(c, sid) {
		return
	}
	var ib model.Inbound
	if err := a.db.Where("id = ? AND server_id = ?", iid, sid).First(&ib).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "inbound not found"})
		return
	}
	if len(req.Settings) > 0 && req.Tag == "" && req.ListenPort == 0 && req.Remark == nil && req.Enabled == nil {
		var fields map[string]json.RawMessage
		if json.Unmarshal(req.Settings, &fields) == nil && len(fields) == 1 && fields["server"] != nil {
			a.updateInboundSubscriptionServer(c, &ib, fields["server"])
			return
		}
	}
	nextTag := ib.Tag
	if req.Tag != "" {
		nextTag = strings.TrimSpace(req.Tag)
	}
	nextPort := ib.ListenPort
	if req.ListenPort != 0 {
		nextPort = req.ListenPort
	}
	if err := a.validateInboundIdentityForType(a.db, sid, ib.ID, nextTag, string(ib.Type), nextPort); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	oldTag := ib.Tag
	if oldTag != nextTag {
		refs, err := preservedConfigReferences(a.db, sid, "inbound")
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if refs[oldTag] {
			c.JSON(http.StatusConflict, gin.H{"error": "该入站仍被自定义配置引用，请先在配置文件中修改引用"})
			return
		}
	}
	ib.Tag = nextTag
	ib.ListenPort = nextPort
	if req.Remark != nil {
		ib.Remark = *req.Remark
	}
	if req.Enabled != nil {
		if !*req.Enabled && ib.Enabled {
			// Disabling would revoke a credential another server routes through,
			// silently breaking that route. Refuse until the outbound is re-pointed.
			if n, err := a.outboundSourceReferenceCount(a.db, model.OutboundSourceInbound, ib.ID); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			} else if n > 0 {
				c.JSON(http.StatusConflict, gin.H{"error": "该节点仍被其它服务器的出站引用，请先修改或删除那些出站"})
				return
			}
		}
		ib.Enabled = *req.Enabled
	}
	if len(req.Settings) > 0 {
		var oldSettings singbox.InboundSettings
		if len(ib.Settings) > 0 {
			_ = json.Unmarshal(ib.Settings, &oldSettings)
		}
		st := singbox.InboundSettings{SubscriptionServer: oldSettings.SubscriptionServer}
		if err := json.Unmarshal(req.Settings, &st); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid settings: " + err.Error()})
			return
		}
		host, err := inboundSubscriptionServer(st.SubscriptionServer)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		st.SubscriptionServer = host
		st.SyncFromRaw(string(ib.Type))
		preserveInboundSecrets(&oldSettings, &st)
		if ib.Type == model.InboundSocks || ib.Type == model.InboundHTTP || ib.Type == model.InboundMixed {
			// Omitted credentials mean keep; explicitly clearing both fields means
			// the administrator selected an unauthenticated listener.
			var credentials struct {
				Username *string `json:"username"`
				Password *string `json:"password"`
			}
			_ = json.Unmarshal(req.Settings, &credentials)
			if credentials.Username == nil {
				st.Username = oldSettings.Username
			}
			if credentials.Password != nil {
				st.Password = *credentials.Password
			}
		}
		// Preserve previously-generated secrets when the new payload omits them.
		if err := st.ValidateMultiUser(string(ib.Type)); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if err := fillInboundSecrets(string(ib.Type), &st); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		syncSecretsToRaw(string(ib.Type), &st)
		if err := st.Validate(string(ib.Type)); err != nil {
			// An imported unknown TLS provider or protocol option may satisfy a
			// requirement this validator cannot see. Keep an existing limitation
			// editable; the complete merged file is validated on the Agent.
			previousErr := oldSettings.Validate(string(ib.Type))
			var server model.Server
			loadErr := a.db.Select("id", "config_overlay").First(&server, sid).Error
			if loadErr != nil || !singbox.HasConfigOverlay(server.ConfigOverlay) || previousErr == nil || previousErr.Error() != err.Error() {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
		}
		raw, _ := json.Marshal(st)
		ib.Settings = model.JSONText(raw)
	}
	var nextSettings singbox.InboundSettings
	if len(ib.Settings) > 0 {
		if err := json.Unmarshal(ib.Settings, &nextSettings); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid settings: " + err.Error()})
			return
		}
	}
	if err := nextSettings.ValidateMultiUser(string(ib.Type)); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := a.validateInboundConfiguration(a.db, sid, ib.ID, ib.Tag, string(ib.Type), ib.ListenPort, nextSettings); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	tx := a.db.Begin()
	if tx.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": tx.Error.Error()})
		return
	}
	for _, tag := range []string{oldTag, ib.Tag} {
		if err := rememberInboundTrafficTag(tx, &model.Inbound{ID: ib.ID, ServerID: sid, Tag: tag}); err != nil {
			tx.Rollback()
			status := http.StatusInternalServerError
			if errors.Is(err, errInboundTrafficTagReserved) {
				status = http.StatusBadRequest
			}
			c.JSON(status, gin.H{"error": err.Error()})
			return
		}
	}
	if oldTag != ib.Tag {
		if err := renameInboundRuleRefs(tx, sid, oldTag, ib.Tag); err != nil {
			tx.Rollback()
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}
	if !ib.Enabled || !nextSettings.UseMultiUser(string(ib.Type)) {
		var forwards []model.UserForward
		if err := tx.Where("inbound_id = ?", ib.ID).Find(&forwards).Error; err != nil {
			tx.Rollback()
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if err := deleteForwardState(tx, forwards); err != nil {
			tx.Rollback()
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}
	if err := tx.Save(&ib).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.stageConfigAndRespond(c, sid, gin.H{"inbound": ib})
}

// Save a subscription-only edit without decoding or rewriting the listener settings.
func (a *App) updateInboundSubscriptionServer(c *gin.Context, ib *model.Inbound, address json.RawMessage) {
	var value string
	if err := json.Unmarshal(address, &value); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "订阅节点地址必须是字符串"})
		return
	}
	host, err := inboundSubscriptionServer(value)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var settings map[string]json.RawMessage
	if len(ib.Settings) > 0 {
		if err := json.Unmarshal(ib.Settings, &settings); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid settings: " + err.Error()})
			return
		}
	}
	if settings == nil {
		settings = make(map[string]json.RawMessage)
	}
	if host == "" {
		delete(settings, "server")
	} else {
		settings["server"], _ = json.Marshal(host)
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	ib.Settings = model.JSONText(raw)
	if err := a.db.Model(ib).Update("settings", ib.Settings).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.reconcileNodeConsumers(ib.ServerID)
	c.JSON(http.StatusOK, gin.H{"inbound": ib})
}

func (a *App) deleteInbound(c *gin.Context) {
	sid, ok := uintParam(c, "id")
	if !ok {
		return
	}
	unlockOperation := a.lockServerOperation(sid)
	defer unlockOperation()
	iid, ok := uintParam(c, "inboundID")
	if !ok {
		return
	}
	if !a.requireManagedMode(c, sid) {
		return
	}
	var ib model.Inbound
	if err := a.db.Where("id = ? AND server_id = ?", iid, sid).First(&ib).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "inbound not found"})
		return
	}
	referenced, err := a.inboundReferenced(a.db, sid, ib.Tag)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if referenced {
		c.JSON(http.StatusConflict, gin.H{"error": "该入站仍被分流规则引用，请先修改或删除相关规则"})
		return
	}
	if n, err := a.outboundSourceReferenceCount(a.db, model.OutboundSourceInbound, ib.ID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	} else if n > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "该节点仍被其它服务器的出站引用，请先修改或删除那些出站"})
		return
	}
	a.userAccessMu.Lock()
	err = a.db.Transaction(func(tx *gorm.DB) error {
		if err := rememberInboundTrafficTag(tx, &ib); err != nil {
			return err
		}
		var forwards []model.UserForward
		if err := tx.Where("server_id = ? AND inbound_id = ?", sid, ib.ID).Find(&forwards).Error; err != nil {
			return err
		}
		if err := deleteForwardState(tx, forwards); err != nil {
			return err
		}
		if err := tx.Delete(&ib).Error; err != nil {
			return err
		}
		if err := releaseInboundTrafficTags(tx, sid, ib.ID); err != nil {
			return err
		}
		if err := deleteUserNodeOrderRefs(tx, userNodeTypeManaged, []uint{ib.ID}); err != nil {
			return err
		}
		if err := tx.Where("source_inbound_id = ?", ib.ID).Delete(&model.StagedRoutingRetention{}).Error; err != nil {
			return err
		}
		return removeInboundUserAssignments(tx, ib.ID)
	})
	a.userAccessMu.Unlock()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.stageConfigAndRespond(c, sid, gin.H{"ok": true})
}

func (a *App) reorderInbounds(c *gin.Context) {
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
	if err := a.db.Model(&model.Inbound{}).Where("server_id = ?", sid).Pluck("id", &existing).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if len(req.Order) != len(existing) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "排序列表必须包含该节点的全部入站"})
		return
	}
	allowed := make(map[uint]bool, len(existing))
	for _, id := range existing {
		allowed[id] = true
	}
	seen := make(map[uint]bool, len(req.Order))
	for _, id := range req.Order {
		if !allowed[id] || seen[id] {
			c.JSON(http.StatusBadRequest, gin.H{"error": "排序列表包含无效或重复的入站"})
			return
		}
		seen[id] = true
	}
	if err := a.db.Transaction(func(tx *gorm.DB) error {
		for i, inboundID := range req.Order {
			if err := tx.Model(&model.Inbound{}).
				Where("id = ? AND server_id = ?", inboundID, sid).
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

// removeInboundUserAssignments removes an explicitly assigned inbound without
// turning an empty explicit list into an accidental whole-server grant.
func removeInboundUserAssignments(tx *gorm.DB, inboundID uint) error {
	var users []model.User
	if err := tx.Find(&users).Error; err != nil {
		return err
	}
	for i := range users {
		if !containsID(users[i].InboundIDs, inboundID) {
			continue
		}
		remaining := removeID(users[i].InboundIDs, inboundID)
		var inbounds []model.Inbound
		if len(remaining) > 0 {
			if err := tx.Where("id IN ?", remaining).Find(&inbounds).Error; err != nil {
				return err
			}
		}
		validInboundIDs := make([]uint, 0, len(inbounds))
		serverIDs := make([]uint, 0, len(inbounds))
		for _, inbound := range inbounds {
			validInboundIDs = append(validInboundIDs, inbound.ID)
			serverIDs = append(serverIDs, inbound.ServerID)
		}
		users[i].InboundIDs = normalizedIDs(validInboundIDs)
		users[i].ServerIDs = normalizedIDs(serverIDs)
		if err := tx.Model(&users[i]).Select("ServerIDs", "InboundIDs", "UpdatedAt").Updates(&users[i]).Error; err != nil {
			return err
		}
		if err := syncUserAccessGrants(tx, &users[i]); err != nil {
			return err
		}
	}
	return tx.Where("inbound_id = ?", inboundID).Delete(&model.UserInboundGrant{}).Error
}

func containsID(ids []uint, id uint) bool {
	for _, candidate := range ids {
		if candidate == id {
			return true
		}
	}
	return false
}

// syncSecretsToRaw keeps s.Raw aligned with auto-generated/preserved credentials
// when the inbound carries a schema-edited raw JSON object.
func syncSecretsToRaw(typ string, s *singbox.InboundSettings) {
	if len(s.Raw) == 0 {
		return
	}
	if typ == "shadowsocks" && s.SSServerPSK != "" {
		s.Raw["password"] = s.SSServerPSK
	}
	if typ == "snell" && s.SnellPSK != "" {
		s.Raw["psk"] = s.SnellPSK
	}
	if s.TLS.Reality.Enabled {
		if tlsMap, ok := s.Raw["tls"].(map[string]any); ok {
			if realityMap, ok := tlsMap["reality"].(map[string]any); ok {
				if s.TLS.Reality.PrivateKey != "" {
					realityMap["private_key"] = s.TLS.Reality.PrivateKey
				}
				if len(s.TLS.Reality.ShortID) > 0 {
					shortIDs := make([]any, len(s.TLS.Reality.ShortID))
					for i, id := range s.TLS.Reality.ShortID {
						shortIDs[i] = id
					}
					realityMap["short_id"] = shortIDs
				}
			}
		}
	}
}
