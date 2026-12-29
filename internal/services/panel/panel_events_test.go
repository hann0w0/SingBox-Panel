package panel

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func TestPanelEventsListFilterClearAndPrune(t *testing.T) {
	db := testDB(t)
	app := &App{db: db}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/events", app.listPanelEvents)
	router.DELETE("/events", app.clearPanelEvents)

	sid := uint(3)
	oldTime := time.Now().Add(-35 * 24 * time.Hour)
	recordPanelEvent(db, model.PanelEvent{
		Level:     panelEventLevelInfo,
		Category:  panelEventCatConfig,
		Action:    "配置下发",
		Target:    "hk-1",
		ServerID:  &sid,
		Message:   "旧记录",
		CreatedAt: oldTime,
	})
	recordPanelEvent(db, model.PanelEvent{
		Level:    panelEventLevelError,
		Category: panelEventCatConfig,
		Action:   "配置下发失败",
		Target:   "hk-1",
		ServerID: &sid,
		Message:  "下发配置到节点失败",
		Error:    "sing-box check failed: missing outbound",
	})
	recordPanelEvent(db, model.PanelEvent{
		Level:    panelEventLevelWarn,
		Category: panelEventCatSubscription,
		Action:   "订阅部分同步",
		Target:   "airport-a",
		Message:  "共 10 个节点",
		Error:    "有 1 个节点解析失败",
	})

	// Prune should remove the 35-day-old row.
	if err := prunePanelEvents(db, time.Now()); err != nil {
		t.Fatal(err)
	}

	rec := doTestJSON(t, router, http.MethodGet, "/events?level=abnormal", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Events  []model.PanelEvent `json:"events"`
		HasMore bool               `json:"has_more"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Events) != 2 {
		t.Fatalf("expected 2 abnormal events after prune, got %d", len(resp.Events))
	}

	// Search by error keyword (case-insensitive) and escape SQL LIKE wildcards.
	rec = doTestJSON(t, router, http.MethodGet, "/events?q=MISSING+OUTBOUND", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	resp.Events = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Events) != 1 || resp.Events[0].Action != "配置下发失败" {
		t.Fatalf("expected 1 matching error event, got %+v", resp.Events)
	}

	rec = doTestJSON(t, router, http.MethodGet, "/events?q=%25", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for wildcard query, got %d", rec.Code)
	}
	resp.Events = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Events) != 0 {
		t.Fatalf("unescaped %% wildcard matched unrelated rows: %+v", resp.Events)
	}

	// Clear events.
	rec = doTestJSON(t, router, http.MethodDelete, "/events", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 clearing events, got %d", rec.Code)
	}
	var count int64
	if err := db.Model(&model.PanelEvent{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected 0 events after clear, got %d", count)
	}
}
