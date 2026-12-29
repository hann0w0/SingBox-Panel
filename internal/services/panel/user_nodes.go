package panel

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

const userNodeTypeLanding = "landing"

// migrateUserLandingNodes backfills legacy user-owned outbounds (server_id = 0,
// owner_user_id <> 0) into the dedicated user_nodes table and links existing
// UserForward rows to their corresponding UserNode IDs. The migration is
// idempotent and replay-safe.
func migrateUserLandingNodes(tx *gorm.DB) error {
	if tx.Dialector.Name() != "mysql" {
		if err := tx.AutoMigrate(&model.UserNode{}, &model.UserForward{}); err != nil {
			return err
		}
	}
	var legacy []model.Outbound
	if err := tx.Where("server_id = 0 AND owner_user_id <> 0").Order("id").Find(&legacy).Error; err != nil {
		return err
	}
	if len(legacy) == 0 {
		return nil
	}
	legacyToNodeID := make(map[uint]uint, len(legacy))
	for _, ob := range legacy {
		var existing model.UserNode
		err := tx.Where("legacy_outbound_id = ?", ob.ID).First(&existing).Error
		if err == nil {
			legacyToNodeID[ob.ID] = existing.ID
			continue
		}
		if err != gorm.ErrRecordNotFound {
			return err
		}
		row := model.UserNode{
			UserID:           ob.OwnerUserID,
			Name:             ob.Tag,
			Type:             ob.Type,
			Settings:         ob.Settings,
			Remark:           ob.Remark,
			Sort:             ob.Sort,
			LegacyOutboundID: ob.ID,
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		legacyToNodeID[ob.ID] = row.ID
	}
	var forwards []model.UserForward
	if err := tx.Where("user_node_id = 0 AND outbound_id <> 0").Find(&forwards).Error; err != nil {
		return err
	}
	for _, fwd := range forwards {
		if nodeID := legacyToNodeID[fwd.OutboundID]; nodeID != 0 {
			if err := tx.Model(&model.UserForward{}).Where("id = ?", fwd.ID).Update("user_node_id", nodeID).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// syncUserNodeFromOutbound mirrors a user-owned outbound record into the
// decoupled user_nodes table so new writes stay consistent during the
// transition away from storing user landing nodes in server outbounds.
func syncUserNodeFromOutbound(db *gorm.DB, ob *model.Outbound) (uint, error) {
	if db == nil || ob == nil || ob.OwnerUserID == 0 || ob.ServerID != 0 {
		return 0, nil
	}
	var existing model.UserNode
	err := db.Where("legacy_outbound_id = ?", ob.ID).First(&existing).Error
	if err == nil {
		if err := db.Model(&existing).Updates(map[string]any{
			"name":     ob.Tag,
			"type":     ob.Type,
			"settings": ob.Settings,
			"remark":   ob.Remark,
			"sort":     ob.Sort,
		}).Error; err != nil {
			return 0, err
		}
		return existing.ID, nil
	}
	if err != gorm.ErrRecordNotFound {
		return 0, err
	}
	row := model.UserNode{
		UserID:           ob.OwnerUserID,
		Name:             ob.Tag,
		Type:             ob.Type,
		Settings:         ob.Settings,
		Remark:           ob.Remark,
		Sort:             ob.Sort,
		LegacyOutboundID: ob.ID,
	}
	if err := db.Create(&row).Error; err != nil {
		return 0, err
	}
	return row.ID, nil
}

func deleteUserNodeByLegacyOutbound(db *gorm.DB, outboundID uint) error {
	if db == nil || outboundID == 0 {
		return nil
	}
	return db.Where("legacy_outbound_id = ?", outboundID).Delete(&model.UserNode{}).Error
}

func userLandingNodeToSubNode(row *model.UserNode) (node, bool) {
	var stored outboundStoredSettings
	if len(row.Settings) > 0 {
		if err := json.Unmarshal(row.Settings, &stored); err != nil {
			return node{}, false
		}
	}
	if stored.Server == "" || stored.ServerPort <= 0 {
		return node{}, false
	}
	st := stored.Settings
	st.SingleUser = true
	st.MultiUser = false
	if stored.UUID != "" && st.UUID == "" {
		st.UUID = stored.UUID
	}
	if stored.Password != "" && st.Password == "" {
		st.Password = stored.Password
	}
	if stored.Username != "" && st.Username == "" {
		st.Username = stored.Username
	}
	orderID := row.ID
	if row.LegacyOutboundID != 0 {
		orderID = row.LegacyOutboundID
	}
	return node{
		orderType: userNodeTypeLanding,
		orderID:   orderID,
		name:      row.Name,
		server:    stored.Server,
		port:      stored.ServerPort,
		typ:       row.Type,
		settings:  st,
		user:      st.SingleUserIdentity(),
	}, true
}

// updateUserLandingNodeSubscription toggles whether a user's imported landing
// node is also emitted directly in their subscription feed.
func (a *App) updateUserLandingNodeSubscription(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		IncludeInSubscription bool `json:"include_in_subscription"`
	}
	if !bindJSON(c, &req) {
		return
	}
	uid := currentUID(c)
	var u model.User
	if err := a.db.First(&u, uid).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	if !userActive(&u) || !u.ForwardingEnabled {
		c.JSON(http.StatusForbidden, gin.H{"error": "账号不可用或尚未开启转发权限"})
		return
	}
	var row model.UserNode
	err := a.db.Where("legacy_outbound_id = ? AND user_id = ?", id, uid).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = a.db.Where("id = ? AND legacy_outbound_id = 0 AND user_id = ?", id, uid).First(&row).Error
	}
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "落地节点不存在"})
		return
	}
	if err := a.db.Model(&row).Update("include_in_subscription", req.IncludeInSubscription).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新落地节点失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"user_node": row})
}

// renameUserNode updates a user's personal display name for any node in their
// unified node list: landing nodes update only UserNode.Name (leaving
// Outbound.Tag immutable so server configs, routing references, and restricted
// outbound tags can never collide), while managed/forward/custom nodes persist
// UserNodeOrder.CustomName without altering saved sort positions.
func (a *App) renameUserNode(c *gin.Context) {
	var req struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if !bindJSON(c, &req) {
		return
	}
	nodeType, idText, ok := strings.Cut(strings.TrimSpace(req.ID), ":")
	parsedID, err := strconv.ParseUint(idText, 10, 64)
	if !ok || err != nil || parsedID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的节点标识"})
		return
	}
	nodeID := uint(parsedID)
	name := strings.TrimSpace(req.Name)
	if strings.ContainsAny(name, "\r\n\t") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "节点名称不能包含换行或制表符"})
		return
	}
	if utf8.RuneCountInString(name) > 128 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "节点名称不能超过 128 个字符"})
		return
	}

	uid := currentUID(c)
	var u model.User
	if err := a.db.First(&u, uid).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	if u.Role != model.RoleAdmin && !userActive(&u) {
		c.JSON(http.StatusForbidden, gin.H{"error": "账号已停用或已到期"})
		return
	}

	if nodeType == userNodeTypeLanding {
		if !u.ForwardingEnabled {
			c.JSON(http.StatusForbidden, gin.H{"error": "账号尚未开启转发权限"})
			return
		}
		if name == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "落地节点名称不能为空"})
			return
		}
		if utf8.RuneCountInString(name) > 64 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "落地节点名称不能超过 64 个字符"})
			return
		}
		a.userAccessMu.Lock()
		defer a.userAccessMu.Unlock()
		var ob model.Outbound
		obErr := a.db.Where("id = ? AND owner_user_id = ? AND server_id = 0", nodeID, u.ID).First(&ob).Error
		if obErr == nil {
			if err := a.db.Transaction(func(tx *gorm.DB) error {
				nodeRowID, err := syncUserNodeFromOutbound(tx, &ob)
				if err != nil {
					return err
				}
				return tx.Model(&model.UserNode{}).Where("id = ? AND user_id = ?", nodeRowID, u.ID).Update("name", name).Error
			}); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "更新落地节点名称失败"})
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true, "id": req.ID, "name": name})
			return
		}
		if !errors.Is(obErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "读取落地节点失败"})
			return
		}
		var standalone model.UserNode
		if err := a.db.Where("id = ? AND legacy_outbound_id = 0 AND user_id = ?", nodeID, u.ID).First(&standalone).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "落地节点不存在"})
			return
		}
		if err := a.db.Model(&standalone).Update("name", name).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "更新落地节点名称失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true, "id": req.ID, "name": name})
		return
	}

	switch nodeType {
	case userNodeTypeManaged:
		var ib model.Inbound
		if err := a.db.First(&ib, nodeID).Error; err != nil || !u.HasInbound(ib.ServerID, ib.ID) {
			c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在或无权限"})
			return
		}
	case userNodeTypeForward:
		var fwd model.UserForward
		if err := a.db.Where("id = ? AND user_id = ?", nodeID, u.ID).First(&fwd).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "转发节点不存在"})
			return
		}
	case userNodeTypeCustom:
		var cn model.CustomNode
		if err := a.db.First(&cn, nodeID).Error; err != nil || !cn.HasUser(u.ID) {
			c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在或无权限"})
			return
		}
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "不支持的节点类型"})
		return
	}

	// SortOrder = -1 records a display-name override without forcing an explicit
	// sort position ahead of canonical nodes; an existing row keeps its SortOrder.
	row := model.UserNodeOrder{
		UserID:     u.ID,
		NodeType:   nodeType,
		NodeID:     nodeID,
		SortOrder:  -1,
		CustomName: name,
	}
	if err := a.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "node_type"}, {Name: "node_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"custom_name", "updated_at"}),
	}).Create(&row).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新节点名称失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "id": req.ID, "name": name})
}
