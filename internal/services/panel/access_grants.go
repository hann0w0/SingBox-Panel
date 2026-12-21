package panel

import (
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/services/panel/grants"
)

func migrateUserAccessGrants(tx *gorm.DB) error {
	return grants.Migrate(tx)
}

func syncUserAccessGrants(tx *gorm.DB, user *model.User) error {
	return grants.SyncUser(tx, user)
}

func syncCustomNodeGrants(tx *gorm.DB, node *model.CustomNode) error {
	return grants.SyncCustomNode(tx, node)
}

func deleteUserAccessGrants(tx *gorm.DB, userID uint) error {
	return grants.DeleteUser(tx, userID)
}

func serverGrantUserIDs(db *gorm.DB, serverID uint) ([]uint, error) {
	return grants.ServerUserIDs(db, serverID)
}
