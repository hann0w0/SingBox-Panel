package panel

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

const userNodeTypeLanding = "landing"

// migrateUserLandingNodes backfills legacy user-owned outbounds (server_id = 0,
// owner_user_id <> 0) into the dedicated user_nodes table and links existing
// UserForward rows to their corresponding UserNode IDs. The migration is
// idempotent and replay-safe.
func migrateUserLandingNodes(tx *gorm.DB) error {
	if err := tx.AutoMigrate(&model.UserNode{}, &model.UserForward{}); err != nil {
		return err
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
	return node{
		orderType: userNodeTypeLanding,
		orderID:   row.ID,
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
	var row model.UserNode
	err := a.db.Where("(id = ? OR legacy_outbound_id = ?) AND user_id = ?", id, id, uid).First(&row).Error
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
