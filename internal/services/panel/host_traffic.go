package panel

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

type hostTrafficBucketKey struct {
	ServerID uint
	Bucket   time.Time
}

type hostTrafficBucketValue struct {
	Upload, Download         uint64
	UploadRate, DownloadRate uint64
}

func (v hostTrafficBucketValue) empty() bool {
	return v.Upload == 0 && v.Download == 0 && v.UploadRate == 0 && v.DownloadRate == 0
}

type hostTrafficBucketDelta struct {
	Key   hostTrafficBucketKey
	Value hostTrafficBucketValue
}

var hostTrafficConflictColumns = []clause.Column{{Name: "server_id"}, {Name: "bucket"}}

func hostTrafficUpsertSet(tx *gorm.DB, table string) clause.Set {
	excluded := "excluded."
	switch tx.Dialector.Name() {
	case "mysql":
		excluded = "VALUES("
	}
	ref := func(col string) string {
		if excluded == "VALUES(" {
			return "VALUES(" + col + ")"
		}
		return excluded + col
	}
	maxExpr := func(col string) string {
		if tx.Dialector.Name() == "sqlite" {
			return fmt.Sprintf("MAX(%s.%s, %s)", table, col, ref(col))
		}
		return fmt.Sprintf("GREATEST(%s.%s, %s)", table, col, ref(col))
	}
	return clause.Assignments(map[string]any{
		"upload":        gorm.Expr(fmt.Sprintf("%s.upload + %s", table, ref("upload"))),
		"download":      gorm.Expr(fmt.Sprintf("%s.download + %s", table, ref("download"))),
		"upload_rate":   gorm.Expr(maxExpr("upload_rate")),
		"download_rate": gorm.Expr(maxExpr("download_rate")),
		"updated_at":    gorm.Expr(ref("updated_at")),
	})
}

func upsertHostTrafficBucketsWithDB(tx *gorm.DB, deltas []hostTrafficBucketDelta) error {
	if len(deltas) == 0 {
		return nil
	}
	minuteByKey := make(map[hostTrafficBucketKey]hostTrafficBucketValue, len(deltas))
	hourlyByKey := make(map[hostTrafficBucketKey]hostTrafficBucketValue, len(deltas))
	for _, d := range deltas {
		if d.Value.empty() {
			continue
		}
		mKey := hostTrafficBucketKey{ServerID: d.Key.ServerID, Bucket: d.Key.Bucket.UTC().Truncate(trafficStorageBucket)}
		mv := minuteByKey[mKey]
		mv.Upload += d.Value.Upload
		mv.Download += d.Value.Download
		mv.UploadRate = maxUint64(mv.UploadRate, d.Value.UploadRate)
		mv.DownloadRate = maxUint64(mv.DownloadRate, d.Value.DownloadRate)
		minuteByKey[mKey] = mv

		hKey := hostTrafficBucketKey{ServerID: d.Key.ServerID, Bucket: d.Key.Bucket.UTC().Truncate(trafficHourlyBucket)}
		hv := hourlyByKey[hKey]
		hv.Upload += d.Value.Upload
		hv.Download += d.Value.Download
		hv.UploadRate = maxUint64(hv.UploadRate, d.Value.UploadRate)
		hv.DownloadRate = maxUint64(hv.DownloadRate, d.Value.DownloadRate)
		hourlyByKey[hKey] = hv
	}
	if len(minuteByKey) == 0 {
		return nil
	}
	now := time.Now().UTC()
	minute := make([]model.HostTrafficRecord, 0, len(minuteByKey))
	for key, v := range minuteByKey {
		minute = append(minute, model.HostTrafficRecord{
			ServerID: key.ServerID, Bucket: key.Bucket,
			Upload: v.Upload, Download: v.Download, UploadRate: v.UploadRate, DownloadRate: v.DownloadRate,
			CreatedAt: now, UpdatedAt: now,
		})
	}
	hourly := make([]model.HostTrafficHourly, 0, len(hourlyByKey))
	for key, v := range hourlyByKey {
		hourly = append(hourly, model.HostTrafficHourly{
			ServerID: key.ServerID, Bucket: key.Bucket,
			Upload: v.Upload, Download: v.Download, UploadRate: v.UploadRate, DownloadRate: v.DownloadRate,
			CreatedAt: now, UpdatedAt: now,
		})
	}
	sort.Slice(minute, func(i, j int) bool {
		if minute[i].ServerID != minute[j].ServerID {
			return minute[i].ServerID < minute[j].ServerID
		}
		return minute[i].Bucket.Before(minute[j].Bucket)
	})
	sort.Slice(hourly, func(i, j int) bool {
		if hourly[i].ServerID != hourly[j].ServerID {
			return hourly[i].ServerID < hourly[j].ServerID
		}
		return hourly[i].Bucket.Before(hourly[j].Bucket)
	})
	if err := tx.Clauses(clause.OnConflict{Columns: hostTrafficConflictColumns, DoUpdates: hostTrafficUpsertSet(tx, "host_traffic_records")}).
		CreateInBatches(&minute, 200).Error; err != nil {
		return fmt.Errorf("upsert host minute buckets: %w", err)
	}
	if err := tx.Clauses(clause.OnConflict{Columns: hostTrafficConflictColumns, DoUpdates: hostTrafficUpsertSet(tx, "host_traffic_hourly")}).
		CreateInBatches(&hourly, 200).Error; err != nil {
		return fmt.Errorf("upsert host hourly buckets: %w", err)
	}
	return nil
}

func validHostTrafficCalcMode(mode string) bool {
	switch mode {
	case model.TrafficCalcBoth, model.TrafficCalcUpload, model.TrafficCalcDownload, model.TrafficCalcMax:
		return true
	default:
		return false
	}
}

func normalizeHostTrafficCalcMode(mode string) string {
	if validHostTrafficCalcMode(mode) {
		return mode
	}
	return model.TrafficCalcBoth
}

func rawHostTrafficUsage(upload, download uint64, mode string) uint64 {
	switch normalizeHostTrafficCalcMode(mode) {
	case model.TrafficCalcUpload:
		return upload
	case model.TrafficCalcDownload:
		return download
	case model.TrafficCalcMax:
		return maxUint64(upload, download)
	default:
		return upload + download
	}
}

func applyHostTrafficAdjust(raw uint64, adjust int64) uint64 {
	if adjust >= 0 {
		return raw + uint64(adjust)
	}
	sub := uint64(-adjust)
	if sub >= raw {
		return 0
	}
	return raw - sub
}

func hostTrafficLocation(tz string) (*time.Location, string) {
	trimmed := strings.TrimSpace(tz)
	if trimmed == "" {
		return time.UTC, "UTC"
	}
	loc, err := time.LoadLocation(trimmed)
	if err != nil {
		return time.UTC, "UTC"
	}
	return loc, trimmed
}

func hostTrafficCycleKey(cycleStart time.Time) string {
	if cycleStart.Hour() != 0 {
		return cycleStart.Format("2006-01-02T15")
	}
	return cycleStart.Format("2006-01-02")
}

func effectiveHostTrafficAdjustPair(server *model.Server, cycleStart time.Time) (upAdj, downAdj int64) {
	if server == nil {
		return 0, 0
	}
	if server.HostTrafficAdjustCycle != hostTrafficCycleKey(cycleStart) {
		return 0, 0
	}
	return server.HostTrafficAdjustUpload, server.HostTrafficAdjustDownload
}

func splitHostInterfaces(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

type hostTrafficResponse struct {
	Available        bool           `json:"available"`
	Range            string         `json:"range"`
	StepSeconds      int64          `json:"step_seconds"`
	Timezone         string         `json:"timezone"`
	UpdatedAt        *time.Time     `json:"updated_at"`
	Interfaces       []string       `json:"interfaces"`
	UploadRate       uint64         `json:"upload_rate"`
	DownloadRate     uint64         `json:"download_rate"`
	PeakUploadRate   uint64         `json:"peak_upload_rate"`
	PeakDownloadRate uint64         `json:"peak_download_rate"`
	TotalUpload      uint64         `json:"total_upload"`
	TotalDownload    uint64         `json:"total_download"`
	CycleStart       time.Time      `json:"cycle_start"`
	NextReset        time.Time      `json:"next_reset"`
	CycleUpload      uint64         `json:"cycle_upload"`
	CycleDownload    uint64         `json:"cycle_download"`
	CycleUsed        uint64         `json:"cycle_used"`
	Limit            uint64         `json:"limit"`
	ResetDay         int            `json:"reset_day"`
	ResetHour        int            `json:"reset_hour"`
	CalcMode         string         `json:"calc_mode"`
	AdjustUpload     int64          `json:"adjust_upload"`
	AdjustDownload   int64          `json:"adjust_download"`
	UsagePercent     float64        `json:"usage_percent"`
	Exceeded         bool           `json:"exceeded"`
	Points           []trafficPoint `json:"points"`
}

func queryHostTrafficCycleTotals(db *gorm.DB, serverID uint, cycleStart, now time.Time) (upload, download uint64, err error) {
	startUTC := cycleStart.UTC()
	nowUTC := now.UTC()
	hourlyStart := startUTC
	// For non-whole-hour timezone offsets (e.g. UTC+5:30 / UTC+5:45), the first
	// partial UTC hour of the billing cycle is not aligned with hourly buckets;
	// supplement it from minute records before summing whole hourly buckets.
	if truncated := startUTC.Truncate(time.Hour); !truncated.Equal(startUTC) {
		nextHour := truncated.Add(time.Hour)
		partialEnd := nextHour
		if nowUTC.Before(partialEnd) {
			partialEnd = nowUTC.Add(time.Minute)
		}
		var partial struct {
			Upload   uint64
			Download uint64
		}
		if err := db.Model(&model.HostTrafficRecord{}).
			Select("COALESCE(SUM(upload), 0) AS upload, COALESCE(SUM(download), 0) AS download").
			Where("server_id = ? AND bucket >= ? AND bucket < ?", serverID, startUTC, partialEnd).
			Scan(&partial).Error; err != nil {
			return 0, 0, err
		}
		upload += partial.Upload
		download += partial.Download
		hourlyStart = nextHour
		if hourlyStart.After(nowUTC) {
			return upload, download, nil
		}
	}
	var row struct {
		Upload   uint64
		Download uint64
	}
	err = db.Model(&model.HostTrafficHourly{}).
		Select("COALESCE(SUM(upload), 0) AS upload, COALESCE(SUM(download), 0) AS download").
		Where("server_id = ? AND bucket >= ? AND bucket <= ?", serverID, hourlyStart, nowUTC).
		Scan(&row).Error
	return upload + row.Upload, download + row.Download, err
}

func queryHostTrafficPoints(db *gorm.DB, serverID uint, start, end time.Time, cfg trafficRangeConfig, loc *time.Location) ([]trafficPoint, uint64, uint64, uint64, uint64, error) {
	if loc == nil {
		loc = time.UTC
	}
	queryStep := cfg.step
	if cfg.step >= 24*time.Hour && loc != time.UTC {
		// Keep hourly granularity so Go can group hours into local calendar days
		// according to the server's configured HostTrafficTimezone.
		queryStep = time.Hour
	}
	stepSeconds := int64(queryStep / time.Second)
	bucketExpr, err := trafficBucketExpression(db, stepSeconds, 0)
	if err != nil {
		return nil, 0, 0, 0, 0, err
	}
	var src any = &model.HostTrafficRecord{}
	if cfg.hourly {
		src = &model.HostTrafficHourly{}
	}
	type aggRow struct {
		BucketIndex  int64 `gorm:"column:bucket_index"`
		Upload       uint64
		Download     uint64
		UploadRate   uint64
		DownloadRate uint64
	}
	var rows []aggRow
	if err := db.Model(src).
		Select(bucketExpr+" AS bucket_index, SUM(upload) AS upload, SUM(download) AS download, MAX(upload_rate) AS upload_rate, MAX(download_rate) AS download_rate").
		Where("server_id = ? AND bucket >= ? AND bucket < ?", serverID, start.UTC(), end.UTC()).
		Group(bucketExpr).
		Order("bucket_index ASC").
		Limit(maxTrafficQueryRows).
		Scan(&rows).Error; err != nil {
		return nil, 0, 0, 0, 0, err
	}
	points := emptyTrafficPointsInLocation(start, end, cfg.step, loc)
	var totalUp, totalDown, peakUp, peakDown uint64
	for _, r := range rows {
		bucketUnix := r.BucketIndex * stepSeconds
		idx := trafficPointIndexInLocation(bucketUnix, start, end, cfg.step, points, loc)
		if idx < 0 {
			continue
		}
		points[idx].Upload += r.Upload
		points[idx].Download += r.Download
		points[idx].UploadRate = maxUint64(points[idx].UploadRate, r.UploadRate)
		points[idx].DownloadRate = maxUint64(points[idx].DownloadRate, r.DownloadRate)
		totalUp += r.Upload
		totalDown += r.Download
		peakUp = maxUint64(peakUp, r.UploadRate)
		peakDown = maxUint64(peakDown, r.DownloadRate)
	}
	return points, totalUp, totalDown, peakUp, peakDown, nil
}

func (a *App) buildHostTrafficResponse(server *model.Server, rangeName string, now time.Time) (*hostTrafficResponse, error) {
	if rangeName == "" {
		rangeName = "24h"
	}
	cfg, ok := trafficRanges[rangeName]
	if !ok {
		return nil, fmt.Errorf("invalid range")
	}
	resetDay := server.HostTrafficResetDay
	if !validTrafficResetDay(resetDay) {
		resetDay = 1
	}
	resetHour := server.HostTrafficResetHour
	if !validTrafficResetHour(resetHour) {
		resetHour = 0
	}
	calcMode := normalizeHostTrafficCalcMode(server.HostTrafficCalcMode)
	loc, tzName := hostTrafficLocation(server.HostTrafficTimezone)
	cycleStart, nextReset := trafficCycleBoundsAtHour(now, resetDay, resetHour, loc)
	cycleUp, cycleDown, err := queryHostTrafficCycleTotals(a.db, server.ID, cycleStart, now)
	if err != nil {
		return nil, err
	}
	adjustUp, adjustDown := effectiveHostTrafficAdjustPair(server, cycleStart)
	effectiveUp := applyHostTrafficAdjust(cycleUp, adjustUp)
	effectiveDown := applyHostTrafficAdjust(cycleDown, adjustDown)
	cycleUsed := rawHostTrafficUsage(effectiveUp, effectiveDown, calcMode)

	var usagePercent float64
	var exceeded bool
	if server.HostTrafficLimit > 0 {
		usagePercent = float64(cycleUsed) * 100 / float64(server.HostTrafficLimit)
		exceeded = cycleUsed >= server.HostTrafficLimit
	}

	start, end := trafficWindow(now, cfg, loc)
	points, totalUp, totalDown, peakUp, peakDown, err := queryHostTrafficPoints(a.db, server.ID, start, end, cfg, loc)
	if err != nil {
		return nil, err
	}
	return &hostTrafficResponse{
		Available:        server.HostTrafficAvailable,
		Range:            rangeName,
		StepSeconds:      int64(cfg.step / time.Second),
		Timezone:         tzName,
		UpdatedAt:        server.HostTrafficUpdatedAt,
		Interfaces:       splitHostInterfaces(server.HostTrafficInterfaces),
		UploadRate:       server.HostTrafficUploadRate,
		DownloadRate:     server.HostTrafficDownloadRate,
		PeakUploadRate:   peakUp,
		PeakDownloadRate: peakDown,
		TotalUpload:      totalUp,
		TotalDownload:    totalDown,
		CycleStart:       cycleStart,
		NextReset:        nextReset,
		CycleUpload:      effectiveUp,
		CycleDownload:    effectiveDown,
		CycleUsed:        cycleUsed,
		Limit:            server.HostTrafficLimit,
		ResetDay:         resetDay,
		ResetHour:        resetHour,
		CalcMode:         calcMode,
		AdjustUpload:     adjustUp,
		AdjustDownload:   adjustDown,
		UsagePercent:     usagePercent,
		Exceeded:         exceeded,
		Points:           points,
	}, nil
}

func (a *App) serverHostTraffic(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var server model.Server
	if err := a.db.First(&server, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "server not found"})
		return
	}
	rangeName := c.DefaultQuery("range", "24h")
	if _, exists := trafficRanges[rangeName]; !exists {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid range"})
		return
	}
	resp, err := a.buildHostTrafficResponse(&server, rangeName, time.Now())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

type updateHostTrafficConfigReq struct {
	Limit          *uint64 `json:"limit"`
	ResetDay       *int    `json:"reset_day"`
	ResetHour      *int    `json:"reset_hour"`
	Timezone       *string `json:"timezone"`
	CalcMode       *string `json:"calc_mode"`
	AdjustUpload   *int64  `json:"adjust_upload"`
	AdjustDownload *int64  `json:"adjust_download"`
}

func (a *App) updateServerHostTrafficConfig(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	rangeName := c.DefaultQuery("range", "24h")
	if _, ok := trafficRanges[rangeName]; !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid range"})
		return
	}
	var req updateHostTrafficConfigReq
	if !bindJSON(c, &req) {
		return
	}
	var server model.Server
	if err := a.db.First(&server, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "server not found"})
		return
	}

	updates := map[string]any{}
	if req.Limit != nil {
		server.HostTrafficLimit = *req.Limit
		updates["host_traffic_limit"] = server.HostTrafficLimit
	}
	if req.ResetDay != nil {
		if !validTrafficResetDay(*req.ResetDay) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "reset_day must be between 1 and 31"})
			return
		}
		server.HostTrafficResetDay = *req.ResetDay
		server.TrafficResetDay = *req.ResetDay
		updates["host_traffic_reset_day"] = server.HostTrafficResetDay
		updates["traffic_reset_day"] = server.TrafficResetDay
	}
	if req.ResetHour != nil {
		if !validTrafficResetHour(*req.ResetHour) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "reset_hour must be between 0 and 23"})
			return
		}
		server.HostTrafficResetHour = *req.ResetHour
		updates["host_traffic_reset_hour"] = server.HostTrafficResetHour
	}
	if req.CalcMode != nil {
		mode := strings.TrimSpace(*req.CalcMode)
		if !validHostTrafficCalcMode(mode) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid calc_mode"})
			return
		}
		server.HostTrafficCalcMode = mode
		updates["host_traffic_calc_mode"] = server.HostTrafficCalcMode
	}
	if req.Timezone != nil {
		tz := strings.TrimSpace(*req.Timezone)
		if tz == "" {
			tz = "UTC"
		}
		if _, err := time.LoadLocation(tz); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid timezone"})
			return
		}
		server.HostTrafficTimezone = tz
		updates["host_traffic_timezone"] = server.HostTrafficTimezone
	}

	now := time.Now()
	resetDay := server.HostTrafficResetDay
	if !validTrafficResetDay(resetDay) {
		resetDay = 1
	}
	resetHour := server.HostTrafficResetHour
	if !validTrafficResetHour(resetHour) {
		resetHour = 0
	}
	loc, _ := hostTrafficLocation(server.HostTrafficTimezone)
	cycleStart, _ := trafficCycleBoundsAtHour(now, resetDay, resetHour, loc)
	cycleKey := hostTrafficCycleKey(cycleStart)

	if req.AdjustUpload != nil || req.AdjustDownload != nil {
		curUp, curDown := effectiveHostTrafficAdjustPair(&server, cycleStart)
		if req.AdjustUpload != nil {
			curUp = *req.AdjustUpload
		}
		if req.AdjustDownload != nil {
			curDown = *req.AdjustDownload
		}
		server.HostTrafficAdjustUpload = curUp
		server.HostTrafficAdjustDownload = curDown
		if curUp == 0 && curDown == 0 {
			server.HostTrafficAdjustCycle = ""
		} else {
			server.HostTrafficAdjustCycle = cycleKey
		}
		updates["host_traffic_adjust_upload"] = server.HostTrafficAdjustUpload
		updates["host_traffic_adjust_download"] = server.HostTrafficAdjustDownload
		updates["host_traffic_adjust_cycle"] = server.HostTrafficAdjustCycle
	}

	if len(updates) > 0 {
		if err := a.db.Model(&model.Server{}).Where("id = ?", server.ID).Updates(updates).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}

	resp, err := a.buildHostTrafficResponse(&server, rangeName, now)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}
