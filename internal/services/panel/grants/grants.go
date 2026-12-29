// Package grants manages relational user access grant tables (UserServerGrant,
// UserInboundGrant, UserCustomNodeGrant) and indexed server-user lookups.
package grants

import (
	"slices"

	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func normalizedIDs(ids []uint) []uint {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[uint]bool, len(ids))
	out := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id == 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// Migrate creates and idempotently backfills the relational user grant tables
// from existing User.ServerIDs/InboundIDs and CustomNode audience arrays.
func Migrate(tx *gorm.DB) error {
	if tx.Dialector.Name() != "mysql" {
		if err := tx.AutoMigrate(&model.UserServerGrant{}, &model.UserInboundGrant{}, &model.UserCustomNodeGrant{}); err != nil {
			return err
		}
	}
	var users []model.User
	if err := tx.Order("id").Find(&users).Error; err != nil {
		return err
	}
	for i := range users {
		if err := SyncUser(tx, &users[i]); err != nil {
			return err
		}
	}
	var nodes []model.CustomNode
	if err := tx.Order("id").Find(&nodes).Error; err != nil {
		return err
	}
	for i := range nodes {
		if err := SyncCustomNode(tx, &nodes[i]); err != nil {
			return err
		}
	}
	return nil
}

// SyncUser replaces relational server/inbound grant rows for one user so they
// mirror the user's ServerIDs and InboundIDs assignments.
func SyncUser(tx *gorm.DB, user *model.User) error {
	if tx == nil || user == nil || user.ID == 0 {
		return nil
	}
	if err := tx.Where("user_id = ?", user.ID).Delete(&model.UserServerGrant{}).Error; err != nil {
		return err
	}
	if err := tx.Where("user_id = ?", user.ID).Delete(&model.UserInboundGrant{}).Error; err != nil {
		return err
	}
	serverIDs := normalizedIDs(user.ServerIDs)
	inboundIDs := normalizedIDs(user.InboundIDs)
	if len(serverIDs) == 0 && len(inboundIDs) == 0 {
		return nil
	}
	inboundsByServer := make(map[uint][]uint)
	if len(inboundIDs) > 0 {
		var inbounds []model.Inbound
		if err := tx.Select("id", "server_id").Where("id IN ?", inboundIDs).Find(&inbounds).Error; err != nil {
			return err
		}
		for _, ib := range inbounds {
			inboundsByServer[ib.ServerID] = append(inboundsByServer[ib.ServerID], ib.ID)
		}
	}
	allInbounds := len(inboundIDs) == 0
	serverGrants := make([]model.UserServerGrant, 0, len(serverIDs))
	for _, sid := range serverIDs {
		serverGrants = append(serverGrants, model.UserServerGrant{
			UserID:      user.ID,
			ServerID:    sid,
			AllInbounds: allInbounds,
		})
	}
	if len(serverGrants) > 0 {
		if err := tx.Create(&serverGrants).Error; err != nil {
			return err
		}
	}
	if !allInbounds {
		inboundGrants := make([]model.UserInboundGrant, 0, len(inboundIDs))
		for _, sid := range serverIDs {
			for _, ibID := range inboundsByServer[sid] {
				inboundGrants = append(inboundGrants, model.UserInboundGrant{
					UserID:    user.ID,
					ServerID:  sid,
					InboundID: ibID,
				})
			}
		}
		if len(inboundGrants) > 0 {
			if err := tx.Create(&inboundGrants).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// SyncCustomNode replaces relational audience rows for one CustomNode.
func SyncCustomNode(tx *gorm.DB, node *model.CustomNode) error {
	if tx == nil || node == nil || node.ID == 0 {
		return nil
	}
	if err := tx.Where("custom_node_id = ?", node.ID).Delete(&model.UserCustomNodeGrant{}).Error; err != nil {
		return err
	}
	var ids []uint
	mode := model.CustomNodeGrantAllow
	if node.AllUsers {
		ids = normalizedIDs(node.ExcludedUserIDs)
		mode = model.CustomNodeGrantExclude
	} else {
		ids = normalizedIDs(node.UserIDs)
	}
	if len(ids) == 0 {
		return nil
	}
	rows := make([]model.UserCustomNodeGrant, 0, len(ids))
	for _, uid := range ids {
		rows = append(rows, model.UserCustomNodeGrant{
			UserID:       uid,
			CustomNodeID: node.ID,
			Mode:         mode,
		})
	}
	return tx.Create(&rows).Error
}

// DeleteUser removes every relational grant belonging to userID.
func DeleteUser(tx *gorm.DB, userID uint) error {
	if tx == nil || userID == 0 {
		return nil
	}
	if err := tx.Where("user_id = ?", userID).Delete(&model.UserServerGrant{}).Error; err != nil {
		return err
	}
	if err := tx.Where("user_id = ?", userID).Delete(&model.UserInboundGrant{}).Error; err != nil {
		return err
	}
	return tx.Where("user_id = ?", userID).Delete(&model.UserCustomNodeGrant{}).Error
}

// ServerUserIDs returns the indexed user IDs granted access to serverID.
func ServerUserIDs(db *gorm.DB, serverID uint) ([]uint, error) {
	var userIDs []uint
	if err := db.Model(&model.UserServerGrant{}).
		Where("server_id = ?", serverID).
		Order("user_id").
		Pluck("user_id", &userIDs).Error; err != nil {
		return nil, err
	}
	return normalizedIDs(userIDs), nil
}
