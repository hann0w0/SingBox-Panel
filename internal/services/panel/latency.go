package panel

import (
	"context"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

const (
	latencyRetention      = 31 * 24 * time.Hour
	maxLatencyQueryRows   = 300000
	maxLatencyPoints      = 180
	hostMonitorSettingKey = "host_monitor_enabled"
)

func (a *App) hostMonitorEnabled() bool {
	if a == nil || a.db == nil {
		return true
	}
	var row model.Setting
	if err := a.db.Where("key = ?", hostMonitorSettingKey).First(&row).Error; err != nil {
		return true
	}
	return !strings.EqualFold(strings.TrimSpace(row.Value), "false")
}

func (a *App) getMonitorSettings(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"host_monitor_enabled": a.hostMonitorEnabled(),
	})
}

type updateMonitorSettingsReq struct {
	HostMonitorEnabled *bool `json:"host_monitor_enabled"`
}

func (a *App) updateMonitorSettings(c *gin.Context) {
	var req updateMonitorSettingsReq
	if !bindJSON(c, &req) {
		return
	}
	if req.HostMonitorEnabled == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	val := "false"
	if *req.HostMonitorEnabled {
		val = "true"
	}
	row := model.Setting{Key: hostMonitorSettingKey, Value: val}
	if err := a.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value"}),
	}).Create(&row).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.syncLatencyTasksAllOnline()
	c.JSON(http.StatusOK, gin.H{
		"host_monitor_enabled": *req.HostMonitorEnabled,
	})
}

func validLatencyType(t string) bool {
	switch t {
	case model.LatencyTypeTCP, model.LatencyTypeICMP, model.LatencyTypeHTTP:
		return true
	default:
		return false
	}
}

func recordLatencySamples(db *gorm.DB, serverID uint, samples []protocol.LatencySample, now time.Time) ([]liveLatencySample, error) {
	if len(samples) == 0 || len(samples) > 256 {
		return nil, nil
	}
	var saved []liveLatencySample
	err := db.Transaction(func(tx *gorm.DB) error {
		ids := make([]uint, 0, len(samples))
		for _, sample := range samples {
			if sample.TaskID != 0 {
				ids = append(ids, sample.TaskID)
			}
		}
		if len(ids) == 0 {
			return nil
		}
		slices.Sort(ids)
		ids = slices.Compact(ids)
		var tasks []model.LatencyTask
		q := tx.Where("enabled = ? AND id IN ?", true, ids).Order("id ASC")
		if tx.Dialector.Name() != "sqlite" {
			q = q.Clauses(clause.Locking{Strength: "SHARE"})
		}
		if err := q.Find(&tasks).Error; err != nil {
			return err
		}
		allowed := make(map[uint]bool, len(tasks))
		for _, task := range tasks {
			allowed[task.ID] = task.AppliesToServer(serverID)
		}
		rows := make([]model.LatencyRecord, 0, len(samples))
		saved = make([]liveLatencySample, 0, len(samples))
		for _, s := range samples {
			if !allowed[s.TaskID] {
				continue
			}
			ts := now.UTC()
			if s.SampledAt > 0 {
				cand := time.Unix(s.SampledAt, 0).UTC()
				if !cand.Before(now.UTC().Add(-10*time.Minute)) && !cand.After(now.UTC().Add(2*time.Minute)) {
					ts = cand
				}
			}
			ms := s.LatencyMs
			if s.Loss || ms < 0 || math.IsNaN(ms) || math.IsInf(ms, 0) {
				ms = -1
			}
			isLoss := s.Loss || ms < 0
			rows = append(rows, model.LatencyRecord{
				ServerID:  serverID,
				TaskID:    s.TaskID,
				LatencyMs: ms,
				Loss:      isLoss,
				SampledAt: ts,
			})
			saved = append(saved, liveLatencySample{
				TaskID:    s.TaskID,
				Time:      ts,
				LatencyMs: ms,
				Loss:      isLoss,
			})
		}
		if len(rows) == 0 {
			return nil
		}
		return tx.CreateInBatches(&rows, 100).Error
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

func (a *App) latencySpecsForServer(serverID uint) ([]protocol.LatencyTaskSpec, error) {
	if !a.hostMonitorEnabled() {
		return []protocol.LatencyTaskSpec{}, nil
	}
	var tasks []model.LatencyTask
	if err := a.db.Where("enabled = ?", true).Order("id ASC").Find(&tasks).Error; err != nil {
		return nil, err
	}
	specs := make([]protocol.LatencyTaskSpec, 0, len(tasks))
	for i := range tasks {
		if !tasks[i].AppliesToServer(serverID) {
			continue
		}
		specs = append(specs, protocol.LatencyTaskSpec{
			ID:          tasks[i].ID,
			Type:        tasks[i].Type,
			Target:      tasks[i].Target,
			IntervalSec: tasks[i].IntervalSec,
		})
	}
	return specs, nil
}

func (a *App) syncLatencyTasksForServer(serverID uint) {
	if a.hub == nil || !a.hub.IsOnline(serverID) {
		return
	}
	specs, err := a.latencySpecsForServer(serverID)
	if err != nil {
		return
	}
	parent := context.Background()
	if a.orch != nil {
		parent = a.orch.shutdownCtx()
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	_, _ = a.hub.SendCommand(ctx, serverID, protocol.CmdSyncLatencyTasks, protocol.SyncLatencyTasksCmd{Tasks: specs})
}

func (a *App) syncLatencyTasksAllOnline() {
	if a.hub == nil {
		return
	}
	var ids []uint
	if err := a.db.Model(&model.Server{}).Where("online = ?", true).Pluck("id", &ids).Error; err != nil {
		return
	}
	for _, id := range ids {
		a.runCallback(a.syncLatencyTasksForServer, id)
	}
}

type latencyTaskReq struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Target      string `json:"target"`
	IntervalSec int    `json:"interval_sec"`
	AllServers  *bool  `json:"all_servers"`
	ServerIDs   []uint `json:"server_ids"`
	Enabled     *bool  `json:"enabled"`
}

func validateLatencyTaskReq(req latencyTaskReq) (name, typ, target string, interval int, errMsg string) {
	name = strings.TrimSpace(req.Name)
	if name == "" || len(name) > 64 {
		return "", "", "", 0, "任务名称不能为空且不超过 64 字符"
	}
	typ = strings.ToLower(strings.TrimSpace(req.Type))
	if typ == "" {
		typ = model.LatencyTypeTCP
	}
	if !validLatencyType(typ) {
		return "", "", "", 0, "协议类型仅支持 tcp、icmp 或 http"
	}
	target = strings.TrimSpace(req.Target)
	if target == "" || len(target) > 255 || strings.ContainsAny(target, " \t\r\n") {
		return "", "", "", 0, "监测目标不能为空且不能包含空白字符"
	}
	if typ == model.LatencyTypeICMP && strings.HasPrefix(target, "-") {
		return "", "", "", 0, "ICMP 监测目标格式无效"
	}
	interval = req.IntervalSec
	if interval == 0 {
		interval = 60
	}
	if interval < 10 || interval > 3600 {
		return "", "", "", 0, "探测间隔需在 10 到 3600 秒之间"
	}
	return name, typ, target, interval, ""
}

func (a *App) listLatencyTasks(c *gin.Context) {
	var tasks []model.LatencyTask
	if err := a.db.Order("id ASC").Find(&tasks).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"tasks": tasks})
}

func (a *App) createLatencyTask(c *gin.Context) {
	var req latencyTaskReq
	if !bindJSON(c, &req) || rejectTooManyIDs(c, req.ServerIDs) {
		return
	}
	name, typ, target, interval, msg := validateLatencyTaskReq(req)
	if msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}
	allServers := true
	if req.AllServers != nil {
		allServers = *req.AllServers
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	task := model.LatencyTask{
		Name:        name,
		Type:        typ,
		Target:      target,
		IntervalSec: interval,
		AllServers:  allServers,
		ServerIDs:   normalizedIDs(req.ServerIDs),
		Enabled:     enabled,
	}
	if err := a.db.Create(&task).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.syncLatencyTasksAllOnline()
	c.JSON(http.StatusCreated, gin.H{"task": task})
}

func (a *App) updateLatencyTask(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var task model.LatencyTask
	if err := a.db.First(&task, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "latency task not found"})
		return
	}
	var req latencyTaskReq
	if !bindJSON(c, &req) || rejectTooManyIDs(c, req.ServerIDs) {
		return
	}
	name, typ, target, interval, msg := validateLatencyTaskReq(req)
	if msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}
	task.Name = name
	task.Type = typ
	task.Target = target
	task.IntervalSec = interval
	if req.AllServers != nil {
		task.AllServers = *req.AllServers
	}
	if req.ServerIDs != nil {
		task.ServerIDs = normalizedIDs(req.ServerIDs)
	}
	if req.Enabled != nil {
		task.Enabled = *req.Enabled
	}
	if err := a.db.Save(&task).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.syncLatencyTasksAllOnline()
	c.JSON(http.StatusOK, gin.H{"task": task})
}

func (a *App) deleteLatencyTask(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	if err := a.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Delete(&model.LatencyTask{}, id).Error; err != nil {
			return err
		}
		return tx.Where("task_id = ?", id).Delete(&model.LatencyRecord{}).Error
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.syncLatencyTasksAllOnline()
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type latencyPoint struct {
	Time      time.Time `json:"time"`
	LatencyMs float64   `json:"latency_ms"`
	MinMs     float64   `json:"min_ms,omitempty"`
	MaxMs     float64   `json:"max_ms,omitempty"`
	P25Ms     float64   `json:"p25_ms,omitempty"`
	P75Ms     float64   `json:"p75_ms,omitempty"`
	Loss      bool      `json:"loss"`
	LossRate  float64   `json:"loss_rate,omitempty"`
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func sortedPercentile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return -1
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	pos := q * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo] + (sorted[hi]-sorted[lo])*frac
}

type latencySeries struct {
	TaskID      uint           `json:"task_id"`
	Name        string         `json:"name"`
	Type        string         `json:"type"`
	Target      string         `json:"target"`
	IntervalSec int            `json:"interval_sec"`
	LatestMs    float64        `json:"latest_ms"`
	AvgMs       float64        `json:"avg_ms"`
	MinMs       float64        `json:"min_ms"`
	MaxMs       float64        `json:"max_ms"`
	LossRate    float64        `json:"loss_rate"`
	SampleCount int            `json:"sample_count"`
	Points      []latencyPoint `json:"points"`
}

type serverLatencyResponse struct {
	Range       string          `json:"range"`
	WindowStart time.Time       `json:"window_start"`
	WindowEnd   time.Time       `json:"window_end"`
	BucketSec   int             `json:"bucket_sec"`
	Series      []latencySeries `json:"series"`
}

func downsampleLatencyPoints(records []model.LatencyRecord, since, until time.Time, maxPoints int) []latencyPoint {
	if len(records) == 0 {
		return []latencyPoint{}
	}
	if maxPoints <= 0 || len(records) <= maxPoints || !until.After(since) {
		out := make([]latencyPoint, len(records))
		for i, r := range records {
			isLoss := r.Loss || r.LatencyMs < 0
			ms := r.LatencyMs
			var lossRate float64
			if isLoss {
				ms = -1
				lossRate = 100
			}
			out[i] = latencyPoint{
				Time:      r.SampledAt.UTC(),
				LatencyMs: ms,
				Loss:      isLoss,
				LossRate:  lossRate,
			}
		}
		return out
	}

	windowDur := until.Sub(since)
	bucketDur := windowDur / time.Duration(maxPoints)
	if bucketDur <= 0 {
		bucketDur = time.Second
	}

	type bucket struct {
		okValues  []float64
		lossCount int
		lastTime  time.Time
	}
	buckets := make([]bucket, maxPoints)
	lastNonEmpty := -1
	for _, r := range records {
		ts := r.SampledAt.UTC()
		idx := int(ts.Sub(since) / bucketDur)
		if idx < 0 {
			idx = 0
		} else if idx >= maxPoints {
			idx = maxPoints - 1
		}
		b := &buckets[idx]
		if r.Loss || r.LatencyMs < 0 {
			b.lossCount++
		} else {
			b.okValues = append(b.okValues, r.LatencyMs)
		}
		if ts.After(b.lastTime) {
			b.lastTime = ts
		}
		if idx > lastNonEmpty {
			lastNonEmpty = idx
		}
	}

	out := make([]latencyPoint, 0, maxPoints)
	for i := range buckets {
		b := &buckets[i]
		total := len(b.okValues) + b.lossCount
		if total == 0 {
			continue
		}
		ts := since.Add(time.Duration(i)*bucketDur + bucketDur/2).UTC()
		if i == lastNonEmpty && !b.lastTime.IsZero() {
			ts = b.lastTime
		} else if ts.After(until) {
			ts = until
		}
		lossRate := math.Round(float64(b.lossCount)*1000/float64(total)) / 10
		if len(b.okValues) == 0 {
			out = append(out, latencyPoint{
				Time:      ts,
				LatencyMs: -1,
				Loss:      true,
				LossRate:  100,
			})
		} else {
			slices.Sort(b.okValues)
			out = append(out, latencyPoint{
				Time:      ts,
				LatencyMs: round1(sortedPercentile(b.okValues, 0.5)),
				MinMs:     round1(b.okValues[0]),
				MaxMs:     round1(b.okValues[len(b.okValues)-1]),
				P25Ms:     round1(sortedPercentile(b.okValues, 0.25)),
				P75Ms:     round1(sortedPercentile(b.okValues, 0.75)),
				Loss:      false,
				LossRate:  lossRate,
			})
		}
	}
	return out
}

func (a *App) serverLatency(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	rangeName := c.DefaultQuery("range", "24h")
	cfg, exists := trafficRanges[rangeName]
	if !exists {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid range"})
		return
	}
	now := time.Now().UTC()
	since := now.Add(-cfg.duration)
	bucketSec := max(1, int(math.Round(cfg.duration.Seconds()/float64(maxLatencyPoints))))

	var tasks []model.LatencyTask
	if err := a.db.Where("enabled = ?", true).Order("id ASC").Find(&tasks).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var applicable []model.LatencyTask
	for i := range tasks {
		if tasks[i].AppliesToServer(id) {
			applicable = append(applicable, tasks[i])
		}
	}
	if len(applicable) == 0 {
		c.JSON(http.StatusOK, serverLatencyResponse{
			Range:       rangeName,
			WindowStart: since,
			WindowEnd:   now,
			BucketSec:   bucketSec,
			Series:      []latencySeries{},
		})
		return
	}
	// Query per task using idx_latency_server_task_time so high-frequency tasks
	// cannot crowd out low-frequency tasks under a shared global row cap, and
	// peak memory stays bounded to one task's rows at a time.
	series := make([]latencySeries, 0, len(applicable))
	for _, task := range applicable {
		var recs []model.LatencyRecord
		if err := a.db.Select("task_id", "latency_ms", "loss", "sampled_at").
			Where("server_id = ? AND task_id = ? AND sampled_at >= ?", id, task.ID, since).
			Order("sampled_at DESC").
			Limit(maxLatencyQueryRows).
			Find(&recs).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		for i, j := 0, len(recs)-1; i < j; i, j = i+1, j-1 {
			recs[i], recs[j] = recs[j], recs[i]
		}
		s := latencySeries{
			TaskID:      task.ID,
			Name:        task.Name,
			Type:        task.Type,
			Target:      task.Target,
			IntervalSec: task.IntervalSec,
			LatestMs:    -1,
			SampleCount: len(recs),
			Points:      downsampleLatencyPoints(recs, since, now, maxLatencyPoints),
		}
		okVals := make([]float64, 0, len(recs))
		var lossCount int
		for _, r := range recs {
			if r.Loss || r.LatencyMs < 0 {
				lossCount++
				continue
			}
			okVals = append(okVals, r.LatencyMs)
		}
		if len(recs) > 0 {
			last := recs[len(recs)-1]
			if last.Loss || last.LatencyMs < 0 {
				s.LatestMs = -1
			} else {
				s.LatestMs = round1(last.LatencyMs)
			}
			s.LossRate = math.Round(float64(lossCount)*1000/float64(len(recs))) / 10
		}
		if len(okVals) > 0 {
			slices.Sort(okVals)
			// Use median (P50) so occasional 1s TCP SYN retransmit spikes do not
			// inflate the headline latency above the actual plotted curve.
			s.AvgMs = round1(sortedPercentile(okVals, 0.5))
			s.MinMs = round1(okVals[0])
			s.MaxMs = round1(okVals[len(okVals)-1])
		}
		series = append(series, s)
	}
	c.JSON(http.StatusOK, serverLatencyResponse{
		Range:       rangeName,
		WindowStart: since,
		WindowEnd:   now,
		BucketSec:   bucketSec,
		Series:      series,
	})
}
