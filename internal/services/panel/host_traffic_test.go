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
	"github.com/google/uuid"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

func TestRecordTimestampedHostTrafficAndCycleQuota(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	srv := model.Server{
		Name:                "host-node",
		AgentToken:          "host-token",
		HostTrafficResetDay: 1,
		HostTrafficCalcMode: model.TrafficCalcBoth,
		HostTrafficLimit:    1000,
	}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatalf("create server: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Minute)
	session := uuid.NewString()
	snap := &protocol.TrafficSnapshot{
		AccountingVersion: 2,
		Unavailable:       true, // sing-box down, host NIC traffic still active
		HostAvailable:     true,
		HostUploadRate:    300,
		HostDownloadRate:  500,
		HostInterfaces:    []string{"eth0"},
		SampledAt:         now.Unix(),
		Report: &protocol.TrafficReport{
			Session:  session,
			Sequence: 1,
			Buckets: []protocol.TrafficTimeBucket{
				{
					Time:             now.Unix(),
					HostUpload:       400,
					HostDownload:     600,
					HostUploadRate:   300,
					HostDownloadRate: 500,
				},
			},
		},
	}
	if err := recordTimestampedTraffic(db, srv.ID, snap, now); err != nil {
		t.Fatalf("recordTimestampedTraffic: %v", err)
	}
	// Duplicate sequence must be idempotent.
	if err := recordTimestampedTraffic(db, srv.ID, snap, now); err != nil {
		t.Fatalf("duplicate recordTimestampedTraffic: %v", err)
	}

	var refreshed model.Server
	if err := db.First(&refreshed, srv.ID).Error; err != nil {
		t.Fatalf("reload server: %v", err)
	}
	if !refreshed.HostTrafficAvailable || refreshed.HostTrafficInterfaces != "eth0" {
		t.Fatalf("unexpected host server state: %+v", refreshed)
	}
	if refreshed.HostTrafficUpload != 400 || refreshed.HostTrafficDownload != 600 {
		t.Fatalf("unexpected host totals: up=%d down=%d", refreshed.HostTrafficUpload, refreshed.HostTrafficDownload)
	}

	app := &App{db: db}
	router := gin.New()
	router.GET("/servers/:id/host-traffic", app.serverHostTraffic)
	router.PUT("/servers/:id/host-traffic/config", app.updateServerHostTrafficConfig)

	// 1. Default both mode: 400 + 600 = 1000 (100%, exceeded=true)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/servers/%d/host-traffic?range=24h", srv.ID), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET host-traffic status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp hostTrafficResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.CycleUsed != 1000 || !resp.Exceeded || resp.CalcMode != model.TrafficCalcBoth {
		t.Fatalf("unexpected resp: %+v", resp)
	}
	var pointUp, pointDown uint64
	for _, p := range resp.Points {
		pointUp += p.Upload
		pointDown += p.Download
	}
	if pointUp != 400 || pointDown != 600 {
		t.Fatalf("expected trend points to include bucket traffic (400/600), got up=%d down=%d", pointUp, pointDown)
	}

	// 2. Switch to upload-only + per-direction cycle compensation (+1100 upload, +300 download) + limit 2000
	body := `{"limit":2000,"reset_day":15,"calc_mode":"upload","adjust_upload":1100,"adjust_download":300}`
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/servers/%d/host-traffic/config?range=6h", srv.ID), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("PUT host-traffic config status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var resp2 hostTrafficResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("unmarshal put resp: %v", err)
	}
	if resp2.Range != "6h" || resp2.CycleUpload != 1500 || resp2.CycleDownload != 900 || resp2.CycleUsed != 1500 || resp2.AdjustUpload != 1100 || resp2.AdjustDownload != 300 || resp2.ResetDay != 15 || resp2.CalcMode != model.TrafficCalcUpload || resp2.Exceeded {
		t.Fatalf("unexpected updated resp: %+v", resp2)
	}

	// 3. Cross-cycle reset automatically zeroes out the previous cycle's adjustments.
	var stored model.Server
	if err := db.First(&stored, srv.ID).Error; err != nil {
		t.Fatalf("reload server: %v", err)
	}
	nextMonth := resp2.NextReset.Add(2 * time.Hour)
	respNext, err := app.buildHostTrafficResponse(&stored, "24h", nextMonth)
	if err != nil {
		t.Fatalf("buildHostTrafficResponse next month: %v", err)
	}
	if respNext.AdjustUpload != 0 || respNext.AdjustDownload != 0 || respNext.CycleUsed != 0 {
		t.Fatalf("expected adjustments and usage to reset in next cycle, got upAdj=%d downAdj=%d used=%d", respNext.AdjustUpload, respNext.AdjustDownload, respNext.CycleUsed)
	}
}

func TestHostTrafficRangeIsHalfOpenAndValidatedBeforeSave(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "host", HostTrafficLimit: 100}
	mustCreate(t, db, &srv)
	app := &App{db: db}
	router := gin.New()
	router.PUT("/servers/:id", app.updateServerHostTrafficConfig)
	res := serveJSONRequest(t, router, http.MethodPut, fmt.Sprintf("/servers/%d?range=invalid", srv.ID), `{"limit":200}`)
	if res.Code != 400 || db.First(&srv, srv.ID).Error != nil || srv.HostTrafficLimit != 100 {
		t.Fatal("invalid range changed quota")
	}
	now := time.Now().UTC()
	for name, cfg := range trafficRanges {
		data, err := app.buildHostTrafficResponse(&srv, name, now)
		if err != nil || len(data.Points) != int(cfg.duration/cfg.step) || data.Points[len(data.Points)-1].Time.After(now) {
			t.Fatalf("bad window %s: %v", name, err)
		}
	}
}

func TestHostTrafficTimezoneValidationAndCycleBounds(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	srv := model.Server{
		Name:                "tz-node",
		AgentToken:          "tz-token",
		HostTrafficResetDay: 15,
	}
	mustCreate(t, db, &srv)

	app := &App{db: db}
	router := gin.New()
	router.PUT("/servers/:id/host-traffic/config", app.updateServerHostTrafficConfig)

	// Invalid timezone must be rejected with 400.
	bad := serveJSONRequest(t, router, http.MethodPut, fmt.Sprintf("/servers/%d/host-traffic/config", srv.ID), `{"timezone":"Invalid/Zone"}`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid timezone, got %d body=%s", bad.Code, bad.Body.String())
	}

	// Valid timezone persists and affects cycle boundaries.
	ok := serveJSONRequest(t, router, http.MethodPut, fmt.Sprintf("/servers/%d/host-traffic/config", srv.ID), `{"timezone":"Asia/Shanghai"}`)
	if ok.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid timezone, got %d body=%s", ok.Code, ok.Body.String())
	}
	var resp hostTrafficResponse
	if err := json.Unmarshal(ok.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Timezone != "Asia/Shanghai" {
		t.Fatalf("expected timezone Asia/Shanghai, got %q", resp.Timezone)
	}

	var stored model.Server
	if err := db.First(&stored, srv.ID).Error; err != nil {
		t.Fatalf("reload server: %v", err)
	}
	if stored.HostTrafficTimezone != "Asia/Shanghai" {
		t.Fatalf("expected stored timezone Asia/Shanghai, got %q", stored.HostTrafficTimezone)
	}

	// At 2026-05-14 17:00 UTC it is already 2026-05-15 01:00 in Asia/Shanghai,
	// so the May 15 reset has already started in Asia/Shanghai (2026-05-14 16:00 UTC).
	probe := time.Date(2026, 5, 14, 17, 0, 0, 0, time.UTC)
	tzResp, err := app.buildHostTrafficResponse(&stored, "24h", probe)
	if err != nil {
		t.Fatalf("buildHostTrafficResponse: %v", err)
	}
	wantStart := time.Date(2026, 5, 14, 16, 0, 0, 0, time.UTC)
	wantNext := time.Date(2026, 6, 14, 16, 0, 0, 0, time.UTC)
	if !tzResp.CycleStart.Equal(wantStart) || !tzResp.NextReset.Equal(wantNext) {
		t.Fatalf("unexpected Shanghai cycle bounds: start=%v next=%v (want %v .. %v)", tzResp.CycleStart, tzResp.NextReset, wantStart, wantNext)
	}

	// Reset hour validation and cycle boundaries.
	badHour := serveJSONRequest(t, router, http.MethodPut, fmt.Sprintf("/servers/%d/host-traffic/config", srv.ID), `{"reset_hour":24}`)
	if badHour.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid reset_hour, got %d body=%s", badHour.Code, badHour.Body.String())
	}
	okHour := serveJSONRequest(t, router, http.MethodPut, fmt.Sprintf("/servers/%d/host-traffic/config", srv.ID), `{"reset_hour":14}`)
	if okHour.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid reset_hour, got %d body=%s", okHour.Code, okHour.Body.String())
	}
	if err := db.First(&stored, srv.ID).Error; err != nil {
		t.Fatalf("reload server after reset_hour: %v", err)
	}
	if stored.HostTrafficResetHour != 14 {
		t.Fatalf("expected stored reset_hour 14, got %d", stored.HostTrafficResetHour)
	}
	// At 2026-05-15 05:30 UTC it is 13:30 in Asia/Shanghai (before 14:00),
	// so the active cycle still started April 15 14:00 +08:00 (06:00 UTC).
	beforeHour := time.Date(2026, 5, 15, 5, 30, 0, 0, time.UTC)
	hrResp, err := app.buildHostTrafficResponse(&stored, "24h", beforeHour)
	if err != nil {
		t.Fatalf("buildHostTrafficResponse with reset_hour: %v", err)
	}
	wantHrStart := time.Date(2026, 4, 15, 6, 0, 0, 0, time.UTC)
	wantHrNext := time.Date(2026, 5, 15, 6, 0, 0, 0, time.UTC)
	if hrResp.ResetHour != 14 || !hrResp.CycleStart.Equal(wantHrStart) || !hrResp.NextReset.Equal(wantHrNext) {
		t.Fatalf("unexpected reset_hour cycle bounds: hour=%d start=%v next=%v", hrResp.ResetHour, hrResp.CycleStart, hrResp.NextReset)
	}
}
