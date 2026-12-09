package panel

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

func TestLatencyTasksAndServerLatencyQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	srv := model.Server{Name: "jp-node", AgentToken: "lat-token"}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatalf("create server: %v", err)
	}

	app := &App{db: db}
	router := gin.New()
	router.GET("/latency-tasks", app.listLatencyTasks)
	router.POST("/latency-tasks", app.createLatencyTask)
	router.PUT("/latency-tasks/:id", app.updateLatencyTask)
	router.DELETE("/latency-tasks/:id", app.deleteLatencyTask)
	router.GET("/servers/:id/latency", app.serverLatency)

	// Create a global TCP task
	req := httptest.NewRequest(http.MethodPost, "/latency-tasks", strings.NewReader(`{"name":"上海电信","type":"tcp","target":"202.96.209.133:53","interval_sec":60,"all_servers":true}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create task status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Task model.LatencyTask `json:"task"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	now := time.Now().UTC()
	if err := recordLatencySamples(db, srv.ID, []protocol.LatencySample{
		{TaskID: created.Task.ID, LatencyMs: 32.5, Loss: false, SampledAt: now.Add(-2 * time.Minute).Unix()},
		{TaskID: created.Task.ID, LatencyMs: -1, Loss: true, SampledAt: now.Add(-1 * time.Minute).Unix()},
		{TaskID: created.Task.ID, LatencyMs: 38.5, Loss: false, SampledAt: now.Unix()},
	}, now); err != nil {
		t.Fatalf("recordLatencySamples: %v", err)
	}

	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/servers/%d/latency?range=1h", srv.ID), nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("GET latency status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var resp serverLatencyResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal resp: %v", err)
	}
	if len(resp.Series) != 1 {
		t.Fatalf("expected 1 series, got %d", len(resp.Series))
	}
	s := resp.Series[0]
	if s.LatestMs != 38.5 || s.AvgMs != 35.5 || s.MinMs != 32.5 || s.MaxMs != 38.5 || s.SampleCount != 3 || len(s.Points) != 3 {
		t.Fatalf("unexpected series stats: %+v", s)
	}
}

func TestMonitorSettingsToggleAndLatencySpecs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	srv := model.Server{Name: "node-m"}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	task := model.LatencyTask{Name: "CF", Type: model.LatencyTypeTCP, Target: "1.1.1.1:443", IntervalSec: 60, AllServers: true, Enabled: true}
	if err := db.Create(&task).Error; err != nil {
		t.Fatal(err)
	}

	app := &App{db: db}
	router := gin.New()
	router.GET("/monitor/settings", app.getMonitorSettings)
	router.PUT("/monitor/settings", app.updateMonitorSettings)

	// Defaults to enabled.
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/monitor/settings", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"host_monitor_enabled":true`) {
		t.Fatalf("default monitor settings = %d %s", rec.Code, rec.Body.String())
	}
	specs, err := app.latencySpecsForServer(srv.ID)
	if err != nil || len(specs) != 1 {
		t.Fatalf("expected 1 spec when enabled, got %d err=%v", len(specs), err)
	}

	// Disable host monitor -> latencySpecsForServer returns empty.
	putReq := httptest.NewRequest(http.MethodPut, "/monitor/settings", strings.NewReader(`{"host_monitor_enabled":false}`))
	putReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, putReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"host_monitor_enabled":false`) {
		t.Fatalf("disable monitor settings = %d %s", rec.Code, rec.Body.String())
	}
	specs, err = app.latencySpecsForServer(srv.ID)
	if err != nil || len(specs) != 0 {
		t.Fatalf("expected 0 specs when disabled, got %d err=%v", len(specs), err)
	}
}
