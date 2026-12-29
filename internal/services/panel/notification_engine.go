package panel

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm/clause"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

const notificationTickInterval = 15 * time.Second

type latencyAlertKey struct {
	ServerID uint
	TaskID   uint
}

type persistedNotificationState struct {
	TrafficAlerted map[string]bool `json:"traffic_alerted,omitempty"`
}

type notificationEngine struct {
	app      *App
	interval time.Duration
	nowFn    func() time.Time

	mu               sync.Mutex
	startedAt        time.Time
	offlineSince     map[uint]time.Time
	offlineAlerted   map[uint]bool
	latencyFailSince map[latencyAlertKey]time.Time
	latencyAlerted   map[latencyAlertKey]bool
	trafficAlerted   map[string]bool
	stateLoaded      bool
}

func newNotificationEngine(app *App) *notificationEngine {
	now := time.Now()
	return &notificationEngine{
		app:              app,
		interval:         notificationTickInterval,
		nowFn:            time.Now,
		startedAt:        now,
		offlineSince:     make(map[uint]time.Time),
		offlineAlerted:   make(map[uint]bool),
		latencyFailSince: make(map[latencyAlertKey]time.Time),
		latencyAlerted:   make(map[latencyAlertKey]bool),
		trafficAlerted:   make(map[string]bool),
	}
}

func (e *notificationEngine) now() time.Time {
	if e != nil && e.nowFn != nil {
		return e.nowFn()
	}
	return time.Now()
}

func (e *notificationEngine) run(ctx context.Context) {
	t := time.NewTicker(e.interval)
	defer t.Stop()
	e.tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.tick(ctx)
		}
	}
}

func (e *notificationEngine) OnServerOffline(serverID uint) {
	if e == nil || serverID == 0 {
		return
	}
	now := e.now()
	e.mu.Lock()
	if _, exists := e.offlineSince[serverID]; !exists {
		e.offlineSince[serverID] = now
	}
	e.mu.Unlock()
}

func (e *notificationEngine) OnServerOnline(serverID uint) {
	if e == nil || serverID == 0 {
		return
	}
	e.mu.Lock()
	delete(e.offlineSince, serverID)
	wasAlerted := e.offlineAlerted[serverID]
	delete(e.offlineAlerted, serverID)
	e.mu.Unlock()

	if !wasAlerted || e.app == nil {
		return
	}
	settings, err := e.loadSettings()
	if err != nil || !settings.Enabled || !settings.hasAnyChannel() || !settings.ServerOfflineEnabled || !settings.NotifyRecovery {
		return
	}
	name := serverLabel(e.app.db, serverID)
	var srv model.Server
	_ = e.app.db.Select("address").First(&srv, serverID).Error
	lines := []string{"📡 状态：节点已重新连接"}
	if srv.Address != "" {
		lines = append([]string{"🌐 地址：" + srv.Address}, lines...)
	}
	msg := notificationMessage{
		Event:     "server.online",
		Severity:  "info",
		Title:     "离线恢复",
		Message:   strings.Join(lines, "\n"),
		Target:    name,
		Timestamp: e.now(),
		Details: map[string]any{
			"scope":       "server",
			"server_id":   serverID,
			"server_name": name,
			"address":     srv.Address,
		},
	}
	ctx, cancel := context.WithTimeout(e.app.shutdownCtx(), notificationHTTPTimeout)
	defer cancel()
	e.dispatch(ctx, settings, msg)
}

func (e *notificationEngine) OnLatencySamples(serverID uint, samples []protocol.LatencySample, now time.Time) {
	recoveredTasks := e.recordLatencySamplesState(serverID, samples, now)
	if len(recoveredTasks) == 0 {
		return
	}
	e.notifyLatencyRecovered(serverID, recoveredTasks, now)
}

func (e *notificationEngine) recordLatencySamplesState(serverID uint, samples []protocol.LatencySample, now time.Time) []uint {
	if e == nil || serverID == 0 || len(samples) == 0 {
		return nil
	}
	var recoveredTasks []uint
	e.mu.Lock()
	for _, s := range samples {
		key := latencyAlertKey{ServerID: serverID, TaskID: s.TaskID}
		failed := s.Loss || s.LatencyMs < 0 || math.IsNaN(s.LatencyMs) || math.IsInf(s.LatencyMs, 0)
		if failed {
			if _, exists := e.latencyFailSince[key]; !exists {
				ts := now
				if s.SampledAt > 0 {
					cand := time.Unix(s.SampledAt, 0)
					if !cand.Before(now.Add(-10*time.Minute)) && !cand.After(now.Add(2*time.Minute)) {
						ts = cand
					}
				}
				e.latencyFailSince[key] = ts
			}
		} else {
			delete(e.latencyFailSince, key)
			if e.latencyAlerted[key] {
				delete(e.latencyAlerted, key)
				recoveredTasks = append(recoveredTasks, s.TaskID)
			}
		}
	}
	e.mu.Unlock()
	return recoveredTasks
}

func (e *notificationEngine) notifyLatencyRecovered(serverID uint, recoveredTasks []uint, now time.Time) {
	if e == nil || len(recoveredTasks) == 0 || e.app == nil {
		return
	}
	settings, err := e.loadSettings()
	if err != nil || !settings.Enabled || !settings.hasAnyChannel() || !settings.LatencyDownEnabled || !settings.NotifyRecovery {
		return
	}
	var tasks []model.LatencyTask
	if err := e.app.db.Where("id IN ?", recoveredTasks).Find(&tasks).Error; err != nil {
		return
	}
	srvName := serverLabel(e.app.db, serverID)
	baseCtx := e.app.shutdownCtx()
	for _, task := range tasks {
		if baseCtx.Err() != nil {
			return
		}
		msg := notificationMessage{
			Event:     "latency.recovered",
			Severity:  "info",
			Title:     "线路恢复",
			Message:   fmt.Sprintf("🎯 任务：%s\n🌐 目标：%s · %s", task.Name, strings.ToUpper(task.Type), task.Target),
			Target:    srvName,
			Timestamp: now,
			Details: map[string]any{
				"scope":       "server",
				"server_id":   serverID,
				"server_name": srvName,
				"task_id":     task.ID,
				"task_name":   task.Name,
				"task_type":   task.Type,
				"target":      task.Target,
			},
		}
		ctx, cancel := context.WithTimeout(baseCtx, notificationHTTPTimeout)
		e.dispatch(ctx, settings, msg)
		cancel()
	}
}

func (e *notificationEngine) loadSettings() (notificationSettings, error) {
	if e == nil || e.app == nil {
		return defaultNotificationSettings(), nil
	}
	e.app.notificationSettingsMu.Lock()
	defer e.app.notificationSettingsMu.Unlock()
	return e.app.loadNotificationSettings()
}

func (e *notificationEngine) loadPersistedStateLocked() {
	if e.stateLoaded || e.app == nil || e.app.db == nil {
		return
	}
	e.stateLoaded = true
	var row model.Setting
	res := e.app.db.Where("key = ?", notificationStateKey).Limit(1).Find(&row)
	if res.Error != nil || res.RowsAffected == 0 || strings.TrimSpace(row.Value) == "" {
		return
	}
	var st persistedNotificationState
	if err := json.Unmarshal([]byte(row.Value), &st); err == nil && st.TrafficAlerted != nil {
		e.trafficAlerted = st.TrafficAlerted
	}
}

func (e *notificationEngine) savePersistedState(snapshot map[string]bool) {
	if e.app == nil || e.app.db == nil {
		return
	}
	raw, err := json.Marshal(persistedNotificationState{TrafficAlerted: snapshot})
	if err != nil {
		return
	}
	row := model.Setting{Key: notificationStateKey, Value: string(raw)}
	_ = e.app.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value"}),
	}).Create(&row).Error
}

type pendingNotification struct {
	msg    notificationMessage
	commit func()
}

func (e *notificationEngine) dispatch(ctx context.Context, settings notificationSettings, msg notificationMessage) bool {
	if e == nil || e.app == nil {
		return false
	}
	if err := e.app.deliverNotification(ctx, settings, msg); err != nil {
		log.Printf("notifications: deliver %s (%s): %v", msg.Event, msg.Title, err)
		recordPanelEvent(e.app.db, model.PanelEvent{
			Level:    panelEventLevelWarn,
			Category: panelEventCatSystem,
			Action:   "notification.send",
			Target:   msg.Title,
			Message:  "通知发送失败",
			Error:    err.Error(),
		})
		return false
	}
	return true
}

func (e *notificationEngine) tick(ctx context.Context) {
	if e == nil || e.app == nil || e.app.db == nil {
		return
	}
	settings, err := e.loadSettings()
	if err != nil {
		log.Printf("notifications: load settings: %v", err)
		return
	}
	if !settings.Enabled || !settings.hasAnyChannel() {
		e.clearLatencyTracking()
		return
	}
	now := e.now()
	offlineGrace := time.Duration(settings.OfflineGraceMinutes) * time.Minute
	latencyGrace := time.Duration(settings.LatencyGraceMinutes) * time.Minute

	var items []pendingNotification
	if settings.ServerOfflineEnabled {
		items = append(items, e.checkOfflineServers(now, offlineGrace, settings.NotifyRecovery)...)
	}
	if settings.LatencyDownEnabled && e.app.hostMonitorEnabled() {
		items = append(items, e.checkLatencyFailures(now, latencyGrace)...)
	} else {
		e.clearLatencyTracking()
	}
	if settings.TrafficAlertEnabled {
		items = append(items, e.checkTrafficAlerts(now, settings.TrafficThresholdPercent)...)
	}

	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		sendCtx, cancel := context.WithTimeout(ctx, notificationHTTPTimeout)
		ok := e.dispatch(sendCtx, settings, item.msg)
		cancel()
		if ok && item.commit != nil {
			item.commit()
		}
	}
}

func (e *notificationEngine) clearLatencyTracking() {
	e.mu.Lock()
	clear(e.latencyFailSince)
	clear(e.latencyAlerted)
	e.mu.Unlock()
}

func (e *notificationEngine) checkOfflineServers(now time.Time, grace time.Duration, notifyRecovery bool) []pendingNotification {
	var servers []model.Server
	if err := e.app.db.Select("id", "name", "address", "online", "last_seen").Find(&servers).Error; err != nil {
		log.Printf("notifications: list servers: %v", err)
		return nil
	}
	existing := make(map[uint]bool, len(servers))
	var out []pendingNotification

	e.mu.Lock()
	defer e.mu.Unlock()

	for _, srv := range servers {
		existing[srv.ID] = true
		online := srv.Online
		if e.app.hub != nil && e.app.hub.IsOnline(srv.ID) {
			online = true
		}
		if online {
			delete(e.offlineSince, srv.ID)
			if e.offlineAlerted[srv.ID] {
				delete(e.offlineAlerted, srv.ID)
				if notifyRecovery {
					lines := []string{"📡 状态：节点已重新连接"}
					if srv.Address != "" {
						lines = append([]string{"🌐 地址：" + srv.Address}, lines...)
					}
					out = append(out, pendingNotification{msg: notificationMessage{
						Event:     "server.online",
						Severity:  "info",
						Title:     "离线恢复",
						Message:   strings.Join(lines, "\n"),
						Target:    srv.Name,
						Timestamp: now,
						Details: map[string]any{
							"scope":       "server",
							"server_id":   srv.ID,
							"server_name": srv.Name,
							"address":     srv.Address,
						},
					}})
				}
			}
			continue
		}

		// Never alert on a newly-added server whose agent has never connected.
		since, tracked := e.offlineSince[srv.ID]
		if !tracked {
			if srv.LastSeen == nil {
				continue
			}
			since = *srv.LastSeen
			if since.Before(e.startedAt) {
				since = e.startedAt
			}
			e.offlineSince[srv.ID] = since
		}
		if e.offlineAlerted[srv.ID] {
			continue
		}
		elapsed := now.Sub(since)
		if elapsed < grace {
			continue
		}
		srvID := srv.ID
		mins := int(elapsed.Minutes())
		var lines []string
		if srv.Address != "" {
			lines = append(lines, "🌐 地址："+srv.Address)
		}
		if mins > 0 {
			lines = append(lines, fmt.Sprintf("⏱️ 持续：%d 分钟", mins))
		} else {
			lines = append(lines, "⏱️ 持续：刚刚断开")
		}
		out = append(out, pendingNotification{
			msg: notificationMessage{
				Event:     "server.offline",
				Severity:  "critical",
				Title:     "离线告警",
				Message:   strings.Join(lines, "\n"),
				Target:    srv.Name,
				Timestamp: now,
				Details: map[string]any{
					"scope":         "server",
					"server_id":     srv.ID,
					"server_name":   srv.Name,
					"address":       srv.Address,
					"offline_since": since.UTC(),
					"grace_minutes": int(grace.Minutes()),
				},
			},
			commit: func() {
				e.mu.Lock()
				if _, stillOffline := e.offlineSince[srvID]; stillOffline {
					e.offlineAlerted[srvID] = true
				}
				e.mu.Unlock()
			},
		})
	}

	for id := range e.offlineSince {
		if !existing[id] {
			delete(e.offlineSince, id)
			delete(e.offlineAlerted, id)
		}
	}
	for id := range e.offlineAlerted {
		if !existing[id] {
			delete(e.offlineAlerted, id)
		}
	}
	return out
}

func (e *notificationEngine) checkLatencyFailures(now time.Time, grace time.Duration) []pendingNotification {
	e.mu.Lock()
	hasPending := len(e.latencyFailSince) > 0 || len(e.latencyAlerted) > 0
	e.mu.Unlock()
	if !hasPending {
		return nil
	}

	var servers []model.Server
	if err := e.app.db.Select("id", "name", "online").Find(&servers).Error; err != nil {
		return nil
	}
	onlineServers := make(map[uint]model.Server, len(servers))
	for _, s := range servers {
		if s.Online || (e.app.hub != nil && e.app.hub.IsOnline(s.ID)) {
			onlineServers[s.ID] = s
		}
	}
	var tasks []model.LatencyTask
	if err := e.app.db.Where("enabled = ?", true).Find(&tasks).Error; err != nil {
		return nil
	}
	taskByID := make(map[uint]model.LatencyTask, len(tasks))
	for _, t := range tasks {
		taskByID[t.ID] = t
	}

	var out []pendingNotification
	e.mu.Lock()
	defer e.mu.Unlock()

	for key, failSince := range e.latencyFailSince {
		srv, srvOK := onlineServers[key.ServerID]
		task, taskOK := taskByID[key.TaskID]
		if !srvOK || !taskOK || !task.AppliesToServer(key.ServerID) {
			delete(e.latencyFailSince, key)
			delete(e.latencyAlerted, key)
			continue
		}
		if e.latencyAlerted[key] {
			continue
		}
		elapsed := now.Sub(failSince)
		if elapsed < grace {
			continue
		}
		alertKey := key
		mins := int(elapsed.Minutes())
		lines := []string{
			fmt.Sprintf("🎯 任务：%s", task.Name),
			fmt.Sprintf("🌐 目标：%s · %s", strings.ToUpper(task.Type), task.Target),
		}
		if mins > 0 {
			lines = append(lines, fmt.Sprintf("⏱️ 持续：%d 分钟", mins))
		}
		out = append(out, pendingNotification{
			msg: notificationMessage{
				Event:     "latency.unreachable",
				Severity:  "critical",
				Title:     "线路告警",
				Message:   strings.Join(lines, "\n"),
				Target:    srv.Name,
				Timestamp: now,
				Details: map[string]any{
					"scope":         "server",
					"server_id":     srv.ID,
					"server_name":   srv.Name,
					"task_id":       task.ID,
					"task_name":     task.Name,
					"task_type":     task.Type,
					"target":        task.Target,
					"failing_since": failSince.UTC(),
					"grace_minutes": int(grace.Minutes()),
				},
			},
			commit: func() {
				e.mu.Lock()
				if _, stillFailing := e.latencyFailSince[alertKey]; stillFailing {
					e.latencyAlerted[alertKey] = true
				}
				e.mu.Unlock()
			},
		})
	}
	for key := range e.latencyAlerted {
		if _, ok := e.latencyFailSince[key]; !ok {
			delete(e.latencyAlerted, key)
		}
	}
	return out
}

func formatBytesHuman(b uint64) string {
	const (
		kb = 1024.0
		mb = kb * 1024
		gb = mb * 1024
		tb = gb * 1024
	)
	v := float64(b)
	switch {
	case v >= tb:
		return fmt.Sprintf("%.2f TB", v/tb)
	case v >= gb:
		return fmt.Sprintf("%.2f GB", v/gb)
	case v >= mb:
		return fmt.Sprintf("%.1f MB", v/mb)
	case v >= kb:
		return fmt.Sprintf("%.1f KB", v/kb)
	default:
		return strconv.FormatUint(b, 10) + " B"
	}
}

func (e *notificationEngine) checkTrafficAlerts(now time.Time, thresholdPercent int) []pendingNotification {
	if thresholdPercent < 1 || thresholdPercent > 100 {
		thresholdPercent = defaultTrafficThreshold
	}
	threshold := float64(thresholdPercent)
	loc := e.app.location()
	if loc == nil {
		loc = time.UTC
	}

	var servers []model.Server
	if err := e.app.db.Select(
		"id", "name", "host_traffic_limit", "host_traffic_reset_day",
		"host_traffic_reset_hour", "host_traffic_timezone", "host_traffic_calc_mode",
		"host_traffic_adjust_upload", "host_traffic_adjust_download", "host_traffic_adjust_cycle",
	).Where("host_traffic_limit > 0").Find(&servers).Error; err != nil {
		log.Printf("notifications: query servers for traffic alert: %v", err)
		return nil
	}
	var users []model.User
	if err := e.app.db.Select(
		"id", "email", "enabled", "traffic_limit", "traffic_reset_day",
		"traffic_calc_mode", "traffic_reset_at", "traffic_offset_upload", "traffic_offset_download",
	).Where("traffic_limit > 0 AND enabled = ?", true).Find(&users).Error; err != nil {
		log.Printf("notifications: query users for traffic alert: %v", err)
		return nil
	}
	userQuotas, err := loadUserTrafficQuotas(e.app.db, users, now, loc)
	if err != nil {
		log.Printf("notifications: load user quotas: %v", err)
		return nil
	}

	// Execute all per-server traffic queries OUTSIDE e.mu.Lock().
	type serverTrafficSample struct {
		srv        model.Server
		cycleStart time.Time
		used       uint64
		pct        float64
		key        string
	}
	serverSamples := make([]serverTrafficSample, 0, len(servers))
	allQueriesOK := true
	for i := range servers {
		srv := servers[i]
		resetDay := srv.HostTrafficResetDay
		if !validTrafficResetDay(resetDay) {
			resetDay = 1
		}
		resetHour := srv.HostTrafficResetHour
		if !validTrafficResetHour(resetHour) {
			resetHour = 0
		}
		srvLoc, _ := hostTrafficLocation(srv.HostTrafficTimezone)
		cycleStart, _ := trafficCycleBoundsAtHour(now, resetDay, resetHour, srvLoc)
		cycleUp, cycleDown, qErr := queryHostTrafficCycleTotals(e.app.db, srv.ID, cycleStart, now)
		if qErr != nil {
			allQueriesOK = false
			continue
		}
		adjUp, adjDown := effectiveHostTrafficAdjustPair(&srv, cycleStart)
		effUp := applyHostTrafficAdjust(cycleUp, adjUp)
		effDown := applyHostTrafficAdjust(cycleDown, adjDown)
		used := rawHostTrafficUsage(effUp, effDown, normalizeHostTrafficCalcMode(srv.HostTrafficCalcMode))
		pct := float64(used) * 100 / float64(srv.HostTrafficLimit)
		key := fmt.Sprintf("server:%d:%s:%d", srv.ID, hostTrafficCycleKey(cycleStart), thresholdPercent)
		serverSamples = append(serverSamples, serverTrafficSample{
			srv: srv, cycleStart: cycleStart, used: used, pct: pct, key: key,
		})
	}

	e.mu.Lock()
	e.loadPersistedStateLocked()
	activeKeys := make(map[string]bool)
	dirty := false
	var out []pendingNotification

	commitTrafficKey := func(k string) func() {
		return func() {
			e.mu.Lock()
			e.trafficAlerted[k] = true
			snap := make(map[string]bool, len(e.trafficAlerted))
			for key, val := range e.trafficAlerted {
				snap[key] = val
			}
			e.mu.Unlock()
			e.savePersistedState(snap)
		}
	}

	// 1. Server host traffic limits
	for _, sample := range serverSamples {
		activeKeys[sample.key] = true
		if sample.pct >= threshold {
			if !e.trafficAlerted[sample.key] {
				severity := "warn"
				if sample.pct >= 100 {
					severity = "critical"
				}
				out = append(out, pendingNotification{
					msg: notificationMessage{
						Event:     "traffic.server",
						Severity:  severity,
						Title:     fmt.Sprintf("流量告警 (%.1f%%)", sample.pct),
						Message:   fmt.Sprintf("📊 已用：%s / %s\n⚠️ 阈值：%d%%", formatBytesHuman(sample.used), formatBytesHuman(sample.srv.HostTrafficLimit), thresholdPercent),
						Target:    sample.srv.Name,
						Timestamp: now,
						Details: map[string]any{
							"scope":             "server",
							"server_id":         sample.srv.ID,
							"server_name":       sample.srv.Name,
							"used_bytes":        sample.used,
							"limit_bytes":       sample.srv.HostTrafficLimit,
							"usage_percent":     math.Round(sample.pct*10) / 10,
							"threshold_percent": thresholdPercent,
						},
					},
					commit: commitTrafficKey(sample.key),
				})
			}
		} else if e.trafficAlerted[sample.key] {
			delete(e.trafficAlerted, sample.key)
			dirty = true
		}
	}

	// 2. User traffic limits
	for i := range users {
		u := &users[i]
		q, ok := userQuotas[u.ID]
		if !ok || q.Limit == 0 {
			continue
		}
		pct := float64(q.Used) * 100 / float64(q.Limit)
		cycleKey := "total"
		if q.CycleStart != nil {
			cycleKey = q.CycleStart.In(loc).Format("2006-01-02")
		}
		if u.TrafficResetAt != nil {
			cycleKey += ":" + strconv.FormatInt(u.TrafficResetAt.UTC().Unix(), 10)
		}
		key := fmt.Sprintf("user:%d:%s:%d", u.ID, cycleKey, thresholdPercent)
		activeKeys[key] = true
		if pct >= threshold {
			if !e.trafficAlerted[key] {
				severity := "warn"
				if pct >= 100 {
					severity = "critical"
				}
				out = append(out, pendingNotification{
					msg: notificationMessage{
						Event:     "traffic.user",
						Severity:  severity,
						Title:     fmt.Sprintf("流量告警 (%.1f%%)", pct),
						Message:   fmt.Sprintf("📊 已用：%s / %s\n⚠️ 阈值：%d%%", formatBytesHuman(q.Used), formatBytesHuman(q.Limit), thresholdPercent),
						Target:    u.Email,
						Timestamp: now,
						Details: map[string]any{
							"scope":             "user",
							"user_id":           u.ID,
							"user_email":        u.Email,
							"used_bytes":        q.Used,
							"limit_bytes":       q.Limit,
							"usage_percent":     math.Round(pct*10) / 10,
							"threshold_percent": thresholdPercent,
						},
					},
					commit: commitTrafficKey(key),
				})
			}
		} else if e.trafficAlerted[key] {
			delete(e.trafficAlerted, key)
			dirty = true
		}
	}

	// Prune obsolete cycle keys only when all server queries succeeded so a
	// transient DB error never drops persisted dedup keys and causes duplicate alerts.
	if allQueriesOK {
		for k := range e.trafficAlerted {
			if !activeKeys[k] {
				delete(e.trafficAlerted, k)
				dirty = true
			}
		}
	}
	var snapshot map[string]bool
	if dirty {
		snapshot = make(map[string]bool, len(e.trafficAlerted))
		for k, v := range e.trafficAlerted {
			snapshot[k] = v
		}
	}
	e.mu.Unlock()

	if dirty {
		e.savePersistedState(snapshot)
	}
	return out
}
