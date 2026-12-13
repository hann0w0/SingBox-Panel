package panel

import (
	"context"
	"log"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

// Reconciler watches derived user access state. Expiry is not persisted into
// Enabled: extending an expired account should make it active again without an
// administrator also having to flip a second switch. When the derived state
// changes, managed multi-user nodes are regenerated so the user's independent
// credential is added or removed.
type Reconciler struct {
	db             *gorm.DB
	interval       time.Duration
	active         map[uint]bool
	onAccessChange func([]uint)
	location       func() *time.Location
	flushTraffic   func()
	lastPrune      time.Time
	lastQuotaDay   string
}

// NewReconciler builds a Reconciler.
func NewReconciler(db *gorm.DB, onAccessChange func([]uint)) *Reconciler {
	return &Reconciler{db: db, interval: 30 * time.Second, active: map[uint]bool{}, onAccessChange: onAccessChange}
}

// Run ticks until ctx is cancelled.
func (r *Reconciler) Run(ctx context.Context) {
	t := time.NewTicker(r.interval)
	defer t.Stop()
	r.tick()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.tick()
		}
	}
}

func (r *Reconciler) tick() {
	now := time.Now()
	// Durable resets survive exhausted short retries and panel restarts. A
	// successful Agent acknowledgement settles the captured revision.
	var pending []uint
	if err := r.db.Model(&model.Server{}).
		Where("proxy_sync_revision > proxy_sync_applied_revision").Pluck("id", &pending).Error; err != nil {
		log.Printf("reconciler: load pending credential synchronization: %v", err)
	} else if len(pending) > 0 && r.onAccessChange != nil {
		r.onAccessChange(pending)
	}
	if now.Sub(r.lastPrune) >= 10*time.Minute {
		r.lastPrune = now
		if err := pruneTrafficRecords(r.db, now); err != nil {
			log.Printf("reconciler: prune traffic records: %v", err)
		}
		if err := pruneSubscriptionFetches(r.db, now); err != nil {
			log.Printf("reconciler: prune subscription fetches: %v", err)
		}
		if err := prunePanelEvents(r.db, now); err != nil {
			log.Printf("reconciler: prune panel events: %v", err)
		}
	}
	if r.flushTraffic != nil {
		r.flushTraffic()
	}
	var users []model.User
	if err := r.db.Select(
		"id", "email", "enabled", "expire_at", "server_ids",
		"traffic_limit", "traffic_reset_day", "traffic_calc_mode",
		"traffic_reset_at", "traffic_offset_upload", "traffic_offset_download",
	).Find(&users).Error; err != nil {
		return
	}
	loc := time.UTC
	if r.location != nil {
		if l := r.location(); l != nil {
			loc = l
		}
	}
	exceeded, err := exceededQuotaUsers(r.db, users, now, loc)
	if err != nil {
		log.Printf("reconciler: load user traffic quotas: %v", err)
		return
	}

	// Only recover missed boundaries. A normal restart must keep staged
	// node changes unpublished when no quota transition is due.
	const key = "last_quota_day"
	if r.lastQuotaDay == "" {
		var saved model.Setting
		if err := r.db.Where(&model.Setting{Key: key}).Limit(1).Find(&saved).Error; err != nil {
			log.Printf("reconciler: read quota day: %v", err)
			return
		}
		r.lastQuotaDay = saved.Value
	}
	today := now.In(loc).Format(time.DateOnly)
	complete := true
	seen := make(map[uint]bool, len(users))
	for i := range users {
		u := &users[i]
		// Keep the last confirmed state on queue failure so the next tick retries.
		seen[u.ID] = true
		active := u.Enabled && !u.Expired(now) && !exceeded[u.ID]
		previous, known := r.active[u.ID]
		// A monthly reset can occur while the panel is down. Reconcile once
		// without announcing a state transition we have not observed.
		if !known && active && u.TrafficLimit > 0 && u.TrafficResetDay > 0 && len(u.ServerIDs) > 0 && r.lastQuotaDay != "" {
			start, _ := userTrafficCycleBounds(now, u.TrafficResetDay, loc)
			if start.Format(time.DateOnly) > r.lastQuotaDay {
				if err := queueProxyAccessSync(r.db, u.ServerIDs); err != nil {
					log.Printf("reconciler: queue monthly sync for user %d: %v", u.ID, err)
					complete = false
					continue
				}
				if r.onAccessChange != nil {
					r.onAccessChange(u.ServerIDs)
				}
			}
		}
		if (known && previous != active) || (!known && u.Enabled && !active && len(u.ServerIDs) > 0) {
			if err := queueProxyAccessSync(r.db, u.ServerIDs); err != nil {
				log.Printf("reconciler: queue proxy access sync for user %d (%s): %v", u.ID, u.Email, err)
				complete = false
				continue
			}
			if r.onAccessChange != nil {
				r.onAccessChange(u.ServerIDs)
			}
			uid := u.ID
			level := panelEventLevelInfo
			msg := "用户访问权限已恢复"
			if !active {
				level = panelEventLevelWarn
				if exceeded[u.ID] {
					msg = "用户流量超额，已暂停节点凭证"
				} else if u.Expired(now) {
					msg = "用户已到期，已暂停节点凭证"
				} else {
					msg = "用户已停用，已暂停节点凭证"
				}
			}
			recordPanelEvent(r.db, model.PanelEvent{
				Level:    level,
				Category: panelEventCatUser,
				Action:   "用户凭证变更",
				Target:   u.Email,
				UserID:   &uid,
				Actor:    "系统",
				Message:  msg,
			})
			log.Printf("reconciler: user %d (%s) proxy access changed to active=%t", u.ID, u.Email, active)
		}
		r.active[u.ID] = active
	}
	if complete && r.lastQuotaDay != today {
		row := model.Setting{Key: key, Value: today}
		if err := r.db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"value"})}).Create(&row).Error; err != nil {
			log.Printf("reconciler: save quota day: %v", err)
		} else {
			r.lastQuotaDay = today
		}
	}
	for id := range r.active {
		if !seen[id] {
			delete(r.active, id)
		}
	}
}

// ResetServersOffline clears stale online flags at panel startup (agents will
// re-register and flip themselves back online).
func ResetServersOffline(db *gorm.DB) {
	db.Model(&model.Server{}).Where("online = ?", true).Update("online", false)
}
