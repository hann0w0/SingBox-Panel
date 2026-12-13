package panel

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

const maxJSONRequestBytes int64 = 1 << 20

const maxBatchIDs = 5000

func bindJSON(c *gin.Context, v any) bool {
	return bindJSONLimit(c, v, maxJSONRequestBytes)
}

func bindJSONLimit(c *gin.Context, v any, limit int64) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	if err := c.ShouldBindJSON(v); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
			return false
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return false
	}
	return true
}

func bindOptionalJSON(c *gin.Context, v any) bool {
	if c.Request.Body == nil || c.Request.ContentLength == 0 {
		return true
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxJSONRequestBytes)
	if err := c.ShouldBindJSON(v); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
			return false
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return false
	}
	return true
}

func rejectTooManyIDs(c *gin.Context, lists ...[]uint) bool {
	for _, ids := range lists {
		if len(ids) > maxBatchIDs {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("ID 数量不能超过 %d", maxBatchIDs)})
			return true
		}
	}
	return false
}

func uintParam(c *gin.Context, name string) (uint, bool) {
	v, err := strconv.ParseUint(c.Param(name), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid " + name})
		return 0, false
	}
	return uint(v), true
}

func (a *App) stageConfigAndRespond(c *gin.Context, serverID uint, payload gin.H) {
	if err := a.db.Model(&model.Server{}).
		Where("id = ?", serverID).
		Updates(map[string]any{
			"config_revision":    gorm.Expr("config_revision + 1"),
			"config_initialized": true,
		}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.hub.publishConfigDirty(serverID, true)
	if payload == nil {
		payload = gin.H{}
	}
	payload["apply_state"] = ConfigStaged
	payload["config_dirty"] = true
	c.JSON(http.StatusOK, payload)
}

func (a *App) applyConfigAndRespond(c *gin.Context, serverID uint, payload gin.H) {
	result := a.orch.ApplyDesiredConfig(c.Request.Context(), serverID)
	a.reconcileNodeConsumers(serverID)
	if payload == nil {
		payload = gin.H{}
	}
	payload["apply_state"] = result.ApplyState
	if role, _ := c.Get("role"); role == model.RoleAdmin && result.ApplyError != "" {
		payload["apply_error"] = result.ApplyError
	}
	var srv model.Server
	if err := a.db.Select("config_revision", "config_applied_revision").First(&srv, serverID).Error; err == nil {
		dirty := srv.ConfigRevision > srv.ConfigAppliedRevision
		payload["config_dirty"] = dirty
		a.hub.publishConfigDirty(serverID, dirty)
	}
	c.JSON(http.StatusOK, payload)
}

var supportedInboundTypes = map[string]bool{
	string(model.InboundVLESS):       true,
	string(model.InboundVMess):       true,
	string(model.InboundTrojan):      true,
	string(model.InboundShadowsocks): true,
	string(model.InboundHysteria2):   true,
	string(model.InboundTUIC):        true,
	string(model.InboundAnyTLS):      true,
	string(model.InboundSnell):       true,
	string(model.InboundSocks):       true,
	"mixed":                          true,
	"http":                           true,
	"tun":                            true,
	"direct":                         true,
	"redirect":                       true,
	"tproxy":                         true,
}

// unixToTime converts a unix-seconds pointer to a *time.Time (0/nil => nil).
func unixToTime(sec *int64) *time.Time {
	if sec == nil || *sec == 0 {
		return nil
	}
	t := time.Unix(*sec, 0)
	return &t
}
