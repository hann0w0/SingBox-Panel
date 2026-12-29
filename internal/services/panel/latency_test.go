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
	if _, err := recordLatencySamples(db, srv.ID, []protocol.LatencySample{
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
	if resp.BucketSec <= 0 || resp.WindowStart.IsZero() || !resp.WindowEnd.After(resp.WindowStart) {
		t.Fatalf("expected valid window metadata, got start=%v end=%v bucket=%d", resp.WindowStart, resp.WindowEnd, resp.BucketSec)
	}
	if !s.Points[1].Loss || s.Points[1].LossRate != 100 {
		t.Fatalf("expected raw loss point to carry loss_rate=100, got %+v", s.Points[1])
	}

	// Verify occasional 1s TCP retransmit spikes do not inflate headline avg_ms.
	spikeSamples := make([]protocol.LatencySample, 0, 10)
	for i := 0; i < 9; i++ {
		spikeSamples = append(spikeSamples, protocol.LatencySample{
			TaskID:    created.Task.ID,
			LatencyMs: 166,
			Loss:      false,
			SampledAt: now.Add(-time.Duration(10-i) * time.Minute).Unix(),
		})
	}
	spikeSamples = append(spikeSamples, protocol.LatencySample{
		TaskID:    created.Task.ID,
		LatencyMs: 1183,
		Loss:      false,
		SampledAt: now.Add(-1 * time.Minute).Unix(),
	})
	if _, err := recordLatencySamples(db, srv.ID, spikeSamples, now); err != nil {
		t.Fatalf("recordLatencySamples spikes: %v", err)
	}
	rec3 := httptest.NewRecorder()
	router.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/servers/%d/latency?range=1h", srv.ID), nil))
	var resp3 serverLatencyResponse
	if err := json.Unmarshal(rec3.Body.Bytes(), &resp3); err != nil {
		t.Fatalf("unmarshal resp3: %v", err)
	}
	if resp3.Series[0].AvgMs != 166 {
		t.Fatalf("expected median avg_ms=166 despite 1183ms spike, got %v", resp3.Series[0].AvgMs)
	}
}

func TestDownsampleLatencyPointsPreservesOutagesAndPartialLoss(t *testing.T) {
	until := time.Date(2026, 12, 29, 14, 25, 0, 0, time.UTC)
	since := until.Add(-24 * time.Hour)

	// 1440 1-minute samples across 24h (180 buckets = 8 min/bucket):
	// - minutes 600..601 (2 of 8 samples in bucket): partial loss (25%)
	// - last 8 minutes (1432..1439): full outage right at the trailing edge
	records := make([]model.LatencyRecord, 0, 1440)
	for i := 0; i < 1440; i++ {
		ts := since.Add(time.Duration(i)*time.Minute + 30*time.Second)
		loss := (i >= 600 && i <= 601) || i >= 1432
		ms := 146.0 + float64(i%8)*2 // jitter 146..160 ms within each 8-min bucket
		if loss {
			ms = -1
		}
		records = append(records, model.LatencyRecord{
			LatencyMs: ms,
			Loss:      loss,
			SampledAt: ts,
		})
	}

	pts := downsampleLatencyPoints(records, since, until, maxLatencyPoints)
	if len(pts) != maxLatencyPoints {
		t.Fatalf("expected %d buckets, got %d", maxLatencyPoints, len(pts))
	}

	// Verify smoke quantiles on a normal bucket.
	first := pts[0]
	if first.MinMs != 146 || first.MaxMs != 160 || first.P25Ms >= first.P75Ms || first.LatencyMs != 153 {
		t.Fatalf("unexpected smoke quantiles on first bucket: %+v", first)
	}

	var partialFound bool
	for _, p := range pts {
		if !p.Loss && p.LossRate > 0 {
			partialFound = true
			if p.LossRate != 25 {
				t.Fatalf("expected partial bucket loss_rate=25, got %+v", p)
			}
		}
	}
	if !partialFound {
		t.Fatalf("expected partial loss bucket to be preserved")
	}

	last := pts[len(pts)-1]
	if !last.Loss || last.LossRate != 100 || last.LatencyMs != -1 {
		t.Fatalf("expected trailing outage to produce full loss bucket, got %+v", last)
	}
	expectedLastTime := records[len(records)-1].SampledAt.UTC()
	if !last.Time.Equal(expectedLastTime) {
		t.Fatalf("expected trailing bucket timestamp %v, got %v", expectedLastTime, last.Time)
	}
}

func TestLiveHubPublishLatency(t *testing.T) {
	live := newLiveHub()
	sub, _ := live.subscribe(42)
	defer live.unsubscribe(42, sub)

	ts := time.Date(2026, 12, 29, 14, 21, 34, 0, time.UTC)
	live.publishLatency(42, []liveLatencySample{{
		TaskID:    7,
		Time:      ts,
		LatencyMs: 158.4,
		Loss:      false,
	}})

	select {
	case evt := <-sub.ch:
		if evt.Kind != "latency" {
			t.Fatalf("expected kind=latency, got %q", evt.Kind)
		}
		payload, ok := evt.Data.(liveLatencyEvent)
		if !ok || payload.ServerID != 42 || len(payload.Samples) != 1 || payload.Samples[0].TaskID != 7 {
			t.Fatalf("unexpected latency event payload: %+v", evt.Data)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for live latency event")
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
