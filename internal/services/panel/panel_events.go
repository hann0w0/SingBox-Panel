package panel

import (
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

const (
	panelEventLevelInfo  = "info"
	panelEventLevelWarn  = "warn"
	panelEventLevelError = "error"

	panelEventCatConfig       = "config"
	panelEventCatAgent        = "agent"
	panelEventCatSubscription = "subscription"
	panelEventCatUser         = "user"
	panelEventCatBackup       = "backup"
	panelEventCatSystem       = "system"

	panelEventRetention = 30 * 24 * time.Hour
	panelEventMaxRows   = 2000
)

func recordPanelEvent(db *gorm.DB, ev model.PanelEvent) {
	if db == nil {
		return
	}
	if ev.Level == "" {
		ev.Level = panelEventLevelInfo
	}
	if ev.Category == "" {
		ev.Category = panelEventCatSystem
	}
	if ev.Actor == "" {
		ev.Actor = "系统"
	}
	ev.Action = trimRunes(strings.TrimSpace(ev.Action), 64)
	ev.Target = trimRunes(strings.TrimSpace(ev.Target), 128)
	ev.Actor = trimRunes(strings.TrimSpace(ev.Actor), 128)
	ev.Message = trimRunes(strings.TrimSpace(ev.Message), 255)
	ev.Error = trimRunes(strings.TrimSpace(ev.Error), 4000)
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now()
	}
	if err := db.Create(&ev).Error; err != nil {
		log.Printf("panel_events: record %q: %v", ev.Action, err)
	}
}

func (a *App) actorLabel(c *gin.Context) string {
	if c == nil {
		return "系统"
	}
	if name := strings.TrimSpace(c.GetString("username")); name != "" {
		return name
	}
	if a == nil || a.db == nil {
		return "系统"
	}
	uid := currentUID(c)
	if uid == 0 {
		return "系统"
	}
	var u model.User
	if err := a.db.Select("email").First(&u, uid).Error; err == nil && u.Email != "" {
		return u.Email
	}
	return "管理员"
}

func serverLabel(db *gorm.DB, serverID uint) string {
	if db == nil || serverID == 0 {
		return ""
	}
	var srv model.Server
	if err := db.Select("name").First(&srv, serverID).Error; err == nil && srv.Name != "" {
		return srv.Name
	}
	return "节点 #" + strconv.FormatUint(uint64(serverID), 10)
}

func prunePanelEvents(db *gorm.DB, now time.Time) error {
	if db == nil {
		return nil
	}
	cutoff := now.Add(-panelEventRetention)
	if err := db.Where("created_at < ?", cutoff).Delete(&model.PanelEvent{}).Error; err != nil {
		return err
	}
	var count int64
	if err := db.Model(&model.PanelEvent{}).Count(&count).Error; err != nil {
		return err
	}
	if count > panelEventMaxRows {
		var threshold model.PanelEvent
		if err := db.Select("id").Order("id DESC").Offset(panelEventMaxRows - 1).Limit(1).First(&threshold).Error; err == nil && threshold.ID > 0 {
			return db.Where("id < ?", threshold.ID).Delete(&model.PanelEvent{}).Error
		}
	}
	return nil
}

func (a *App) listPanelEvents(c *gin.Context) {
	limit := 50
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			if n > 200 {
				n = 200
			}
			limit = n
		}
	}
	query := a.db.Model(&model.PanelEvent{})
	if level := strings.TrimSpace(c.Query("level")); level != "" && level != "all" {
		if level == "abnormal" {
			query = query.Where("level IN ?", []string{panelEventLevelWarn, panelEventLevelError})
		} else {
			query = query.Where("level = ?", level)
		}
	}
	if category := strings.TrimSpace(c.Query("category")); category != "" && category != "all" {
		query = query.Where("category = ?", category)
	}
	if q := strings.TrimSpace(c.Query("q")); q != "" {
		pattern := "%" + escapeLikePattern(strings.ToLower(q)) + "%"
		query = query.Where(
			`LOWER(action) LIKE ? ESCAPE '\' OR LOWER(target) LIKE ? ESCAPE '\' OR LOWER(message) LIKE ? ESCAPE '\' OR LOWER(error) LIKE ? ESCAPE '\' OR LOWER(actor) LIKE ? ESCAPE '\'`,
			pattern, pattern, pattern, pattern, pattern,
		)
	}
	offset := 0
	if raw := strings.TrimSpace(c.Query("offset")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			offset = n
		}
	}
	if before := strings.TrimSpace(c.Query("before_id")); before != "" {
		if id, err := strconv.ParseUint(before, 10, 64); err == nil && id > 0 {
			query = query.Where("id < ?", id)
		}
	}

	var events []model.PanelEvent
	if err := query.Order("id DESC").Offset(offset).Limit(limit + 1).Find(&events).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	hasMore := false
	if len(events) > limit {
		hasMore = true
		events = events[:limit]
	}
	c.JSON(http.StatusOK, gin.H{
		"events":   events,
		"has_more": hasMore,
	})
}

func escapeLikePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func (a *App) clearPanelEvents(c *gin.Context) {
	if err := a.db.Where("1 = 1").Delete(&model.PanelEvent{}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
