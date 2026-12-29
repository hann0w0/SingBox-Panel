package panel

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

type customNodeSubscriptionReq struct {
	Name                  string                  `json:"name"`
	URL                   string                  `json:"url"`
	Group                 string                  `json:"group"`
	AutoUpdate            *bool                   `json:"auto_update"`
	UpdateIntervalMinutes int                     `json:"update_interval_minutes"`
	BaseSortOrder         int                     `json:"base_sort_order"`
	NameRewriteRules      []model.NameRewriteRule `json:"name_rewrite_rules"`
}

func (a *App) listCustomNodeSubscriptions(c *gin.Context) {
	var rows []model.CustomNodeSubscription
	if err := a.db.Order("id").Find(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	for i := range rows {
		rows[i].NameRewriteRules = nonNilNameRewriteRules(rows[i].NameRewriteRules)
	}
	c.JSON(http.StatusOK, gin.H{"subscriptions": rows})
}

func (a *App) createCustomNodeSubscription(c *gin.Context) {
	var req customNodeSubscriptionReq
	if !bindJSON(c, &req) {
		return
	}
	if _, err := compileNameRewriteRules(req.NameRewriteRules); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	url, err := validateCustomNodeSubscriptionURL(req.URL)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	name := trimRunes(strings.TrimSpace(req.Name), 128)
	if name == "" {
		name = "订阅"
	}
	autoUpdate := true
	if req.AutoUpdate != nil {
		autoUpdate = *req.AutoUpdate
	}
	normalizedRules := nonNilNameRewriteRules(req.NameRewriteRules)
	row := model.CustomNodeSubscription{
		Name: name, URL: url, Group: trimRunes(strings.TrimSpace(req.Group), 64),
		AutoUpdate: autoUpdate, UpdateIntervalMinutes: normalizeCustomNodeSubscriptionInterval(req.UpdateIntervalMinutes),
		BaseSortOrder: req.BaseSortOrder, NameRewriteRules: normalizedRules,
	}
	if err := a.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		// GORM applies default:true to a zero-value bool during Create. Restore
		// an explicit false before the row becomes visible to the scheduler.
		row.AutoUpdate = autoUpdate
		if !autoUpdate {
			return tx.Model(&row).UpdateColumn("auto_update", false).Error
		}
		return nil
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	result, err := a.subscriptionManager().sync(c.Request.Context(), row.ID)
	if err != nil {
		a.db.First(&row, row.ID)
		row.NameRewriteRules = nonNilNameRewriteRules(row.NameRewriteRules)
		c.JSON(http.StatusOK, gin.H{"subscription": row, "sync": result, "sync_error": err.Error()})
		return
	}
	a.db.First(&row, row.ID)
	row.NameRewriteRules = nonNilNameRewriteRules(row.NameRewriteRules)
	c.JSON(http.StatusOK, gin.H{"subscription": row, "sync": result})
}

func (a *App) updateCustomNodeSubscription(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var req customNodeSubscriptionReq
	if !bindJSON(c, &req) {
		return
	}
	var compiledRules []compiledNameRewriteRule
	if req.NameRewriteRules != nil {
		var err error
		compiledRules, err = compileNameRewriteRules(req.NameRewriteRules)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	url, err := validateCustomNodeSubscriptionURL(req.URL)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	unlock := a.lockCustomNodeSubscription(&id)
	defer unlock()
	unlockAudience := a.subscriptionManager().lockAudience()
	defer unlockAudience()
	var row model.CustomNodeSubscription
	var affectedNodeIDs []uint
	err = a.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&row, id).Error; err != nil {
			return err
		}
		oldBaseSortOrder := row.BaseSortOrder
		autoUpdate := row.AutoUpdate
		if req.AutoUpdate != nil {
			autoUpdate = *req.AutoUpdate
		}
		name := trimRunes(strings.TrimSpace(req.Name), 128)
		if name == "" {
			name = "订阅"
		}
		group := trimRunes(strings.TrimSpace(req.Group), 64)
		baseSortOrder := req.BaseSortOrder
		updates := map[string]any{
			"name": name, "url": url, "group": group, "auto_update": autoUpdate,
			"update_interval_minutes": normalizeCustomNodeSubscriptionInterval(req.UpdateIntervalMinutes),
			"base_sort_order":         baseSortOrder,
		}
		if req.NameRewriteRules != nil {
			rulesJSON, err := json.Marshal(nonNilNameRewriteRules(req.NameRewriteRules))
			if err != nil {
				return err
			}
			updates["name_rewrite_rules"] = string(rulesJSON)
		}
		if err := tx.Model(&row).Updates(updates).Error; err != nil {
			return err
		}
		if req.NameRewriteRules != nil {
			visible, err := applyManagedCustomNodeRules(tx, id, compiledRules)
			if err != nil {
				return err
			}
			if err := tx.Model(&model.CustomNodeSubscription{}).Where("id = ?", id).Update("node_count", visible).Error; err != nil {
				return err
			}
			if err := tx.Model(&model.CustomNode{}).Where("subscription_id = ?", id).Pluck("id", &affectedNodeIDs).Error; err != nil {
				return err
			}
		}
		// Apply source-level presentation changes immediately, including a base
		// sort offset, without waiting for a remote fetch.
		if err := tx.Model(&model.CustomNode{}).Where("subscription_id = ?", id).Update("group", group).Error; err != nil {
			return err
		}
		delta := baseSortOrder - oldBaseSortOrder
		if delta != 0 {
			if err := tx.Model(&model.CustomNode{}).Where("subscription_id = ?", id).
				UpdateColumn("sort_order", gorm.Expr("sort_order + ?", delta)).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "subscription not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if len(affectedNodeIDs) > 0 {
		a.pushCustomNodeConsumers(affectedNodeIDs)
	}
	a.db.First(&row, id)
	row.NameRewriteRules = nonNilNameRewriteRules(row.NameRewriteRules)
	c.JSON(http.StatusOK, gin.H{"subscription": row})
}

func (a *App) deleteCustomNodeSubscription(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	unlock := a.lockCustomNodeSubscription(&id)
	defer unlock()
	unlockAudience := a.subscriptionManager().lockAudience()
	defer unlockAudience()
	var referenced int64
	err := a.db.Transaction(func(tx *gorm.DB) error {
		var row model.CustomNodeSubscription
		if err := tx.First(&row, id).Error; err != nil {
			return err
		}
		var nodeIDs []uint
		if err := tx.Model(&model.CustomNode{}).Where("subscription_id = ?", id).Pluck("id", &nodeIDs).Error; err != nil {
			return err
		}
		if len(nodeIDs) > 0 {
			if err := tx.Model(&model.Outbound{}).Where("source_kind = ? AND source_id IN ?", model.OutboundSourceCustomNode, nodeIDs).Count(&referenced).Error; err != nil {
				return err
			}
			if referenced > 0 {
				return nil
			}
		}
		if err := tx.Where("subscription_id = ?", id).Delete(&model.CustomNode{}).Error; err != nil {
			return err
		}
		if len(nodeIDs) > 0 {
			if err := tx.Where("custom_node_id IN ?", nodeIDs).Delete(&model.UserCustomNodeGrant{}).Error; err != nil {
				return err
			}
		}
		if err := deleteUserNodeOrderRefs(tx, userNodeTypeCustom, nodeIDs); err != nil {
			return err
		}
		return tx.Delete(&row).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "subscription not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if referenced > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "该订阅下的节点仍被出站引用，请先修改或删除那些出站"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (a *App) syncCustomNodeSubscription(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	result, err := a.subscriptionManager().sync(c.Request.Context(), id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "subscription not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	var row model.CustomNodeSubscription
	a.db.First(&row, id)
	row.NameRewriteRules = nonNilNameRewriteRules(row.NameRewriteRules)
	c.JSON(http.StatusOK, gin.H{"subscription": row, "sync": result})
}
