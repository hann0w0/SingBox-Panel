package panel

import (
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

// UserTrafficQuota summarizes a user's quota configuration and current-cycle usage.
type UserTrafficQuota struct {
	Limit      uint64     `json:"limit"`
	Used       uint64     `json:"used"`
	Upload     uint64     `json:"upload"`
	Download   uint64     `json:"download"`
	ResetDay   int        `json:"reset_day"`
	CalcMode   string     `json:"calc_mode"`
	CycleStart *time.Time `json:"cycle_start,omitempty"`
	NextReset  *time.Time `json:"next_reset,omitempty"`
	Exceeded   bool       `json:"exceeded"`
}

func validUserTrafficResetDay(day int) bool { return day >= 0 && day <= 31 }

func normalizeTrafficCalcMode(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", model.TrafficCalcBoth:
		return model.TrafficCalcBoth, true
	case model.TrafficCalcDownload:
		return model.TrafficCalcDownload, true
	case model.TrafficCalcMax:
		return model.TrafficCalcMax, true
	default:
		return "", false
	}
}

func effectiveTrafficCalcMode(raw string) string {
	if mode, ok := normalizeTrafficCalcMode(raw); ok {
		return mode
	}
	return model.TrafficCalcBoth
}

func computeQuotaUsed(upload, download uint64, calcMode string) uint64 {
	switch effectiveTrafficCalcMode(calcMode) {
	case model.TrafficCalcDownload:
		return download
	case model.TrafficCalcMax:
		if upload > download {
			return upload
		}
		return download
	default:
		if ^uint64(0)-upload < download {
			return ^uint64(0)
		}
		return upload + download
	}
}

// subscriptionUserinfoTraffic maps quota accounting onto the upload/download
// fields expected by proxy clients (which compute remaining = total - upload - download).
func subscriptionUserinfoTraffic(q UserTrafficQuota) (upload, download uint64) {
	switch effectiveTrafficCalcMode(q.CalcMode) {
	case model.TrafficCalcDownload:
		return 0, q.Download
	case model.TrafficCalcMax:
		return 0, q.Used
	default:
		return q.Upload, q.Download
	}
}

// userTrafficCycleBounds returns the active monthly [start, nextReset) cycle in
// loc at 00:00 on resetDay (clamped to the last day of shorter months).
// resetDay == 0 indicates a non-resetting total quota and returns (nil, nil).
func userTrafficCycleBounds(now time.Time, resetDay int, loc *time.Location) (start, nextReset *time.Time) {
	if resetDay <= 0 {
		return nil, nil
	}
	if resetDay > 31 {
		resetDay = 31
	}
	if loc == nil {
		loc = time.UTC
	}
	localNow := now.In(loc)
	month := time.Date(localNow.Year(), localNow.Month(), 1, 0, 0, 0, 0, loc)
	boundary := func(m time.Time) time.Time {
		lastDay := m.AddDate(0, 1, -1).Day()
		return time.Date(m.Year(), m.Month(), min(resetDay, lastDay), 0, 0, 0, 0, loc)
	}
	s := boundary(month)
	if localNow.Before(s) {
		prev := boundary(month.AddDate(0, -1, 0))
		return &prev, &s
	}
	next := boundary(month.AddDate(0, 1, 0))
	return &s, &next
}

func subClampUint64(value, offset uint64) uint64 {
	if value <= offset {
		return 0
	}
	return value - offset
}

type quotaWindowSpec struct {
	cycleStart  *time.Time
	nextReset   *time.Time
	windowStart *time.Time // UTC lower bound for traffic_user_hourly.bucket
	applyOffset bool
}

// Split only the UTC hour that straddles panel midnight. Existing UTC
// buckets stay readable and all other hours keep their normal resolution.
func userTrafficBucket(at time.Time, loc *time.Location) time.Time {
	hour := at.UTC().Truncate(time.Hour)
	local := at.In(loc)
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).UTC()
	if midnight.After(hour) && !midnight.After(at) {
		return midnight
	}
	return hour
}

func resolveQuotaWindow(u *model.User, now time.Time, loc *time.Location) quotaWindowSpec {
	cycleStart, nextReset := userTrafficCycleBounds(now, u.TrafficResetDay, loc)
	spec := quotaWindowSpec{cycleStart: cycleStart, nextReset: nextReset}
	if cycleStart != nil {
		csUTC := cycleStart.UTC()
		spec.windowStart = &csUTC
		if u.TrafficResetAt != nil {
			ra := u.TrafficResetAt.UTC()
			if !ra.Before(csUTC) {
				spec.windowStart = &ra
				spec.applyOffset = true
			}
		}
		return spec
	}
	if u.TrafficResetAt != nil {
		ra := u.TrafficResetAt.UTC()
		spec.windowStart = &ra
		spec.applyOffset = true
	}
	return spec
}

// loadUserTrafficQuotas computes quota status for all users in the slice that
// have TrafficLimit > 0. Users without a limit are omitted from the result map.
func loadUserTrafficQuotas(db *gorm.DB, users []model.User, now time.Time, loc *time.Location) (map[uint]UserTrafficQuota, error) {
	if db == nil || len(users) == 0 {
		return nil, nil
	}
	type groupKey struct {
		hasStart bool
		startSec int64
	}
	type userEntry struct {
		user model.User
		spec quotaWindowSpec
	}
	grouped := make(map[groupKey][]userEntry)
	for i := range users {
		u := users[i]
		if u.TrafficLimit == 0 {
			continue
		}
		spec := resolveQuotaWindow(&u, now, loc)
		var key groupKey
		if spec.windowStart != nil {
			key = groupKey{hasStart: true, startSec: spec.windowStart.Unix()}
		}
		grouped[key] = append(grouped[key], userEntry{user: u, spec: spec})
	}
	if len(grouped) == 0 {
		return nil, nil
	}
	out := make(map[uint]UserTrafficQuota)
	for key, entries := range grouped {
		ids := make([]uint, 0, len(entries))
		for _, entry := range entries {
			ids = append(ids, entry.user.ID)
		}
		var rows []struct {
			UserID   uint `gorm:"column:user_id"`
			Upload   uint64
			Download uint64
		}
		query := db.Model(&model.TrafficUserHourly{}).
			Select("user_id, SUM(upload) AS upload, SUM(download) AS download").
			Where("user_id IN ?", ids)
		if key.hasStart {
			query = query.Where("bucket >= ?", time.Unix(key.startSec, 0).UTC())
		}
		if err := query.Group("user_id").Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("load user traffic quotas: %w", err)
		}
		totals := make(map[uint]userBucketValue, len(rows))
		for _, row := range rows {
			totals[row.UserID] = userBucketValue{Upload: row.Upload, Download: row.Download}
		}
		for _, entry := range entries {
			u := entry.user
			raw := totals[u.ID]
			upload, download := raw.Upload, raw.Download
			if entry.spec.applyOffset {
				upload = subClampUint64(upload, u.TrafficOffsetUpload)
				download = subClampUint64(download, u.TrafficOffsetDownload)
			}
			calcMode := effectiveTrafficCalcMode(u.TrafficCalcMode)
			used := computeQuotaUsed(upload, download, calcMode)
			out[u.ID] = UserTrafficQuota{
				Limit:      u.TrafficLimit,
				Used:       used,
				Upload:     upload,
				Download:   download,
				ResetDay:   u.TrafficResetDay,
				CalcMode:   calcMode,
				CycleStart: entry.spec.cycleStart,
				NextReset:  entry.spec.nextReset,
				Exceeded:   u.TrafficLimit > 0 && used >= u.TrafficLimit,
			}
		}
	}
	return out, nil
}

func loadUserTrafficQuota(db *gorm.DB, u *model.User, now time.Time, loc *time.Location) (*UserTrafficQuota, error) {
	if u == nil || u.TrafficLimit == 0 {
		return nil, nil
	}
	quotas, err := loadUserTrafficQuotas(db, []model.User{*u}, now, loc)
	if err != nil {
		return nil, err
	}
	q, ok := quotas[u.ID]
	if !ok {
		return nil, nil
	}
	return &q, nil
}

func exceededQuotaUsers(db *gorm.DB, users []model.User, now time.Time, loc *time.Location) (map[uint]bool, error) {
	quotas, err := loadUserTrafficQuotas(db, users, now, loc)
	if err != nil {
		return nil, err
	}
	if len(quotas) == 0 {
		return nil, nil
	}
	exceeded := make(map[uint]bool)
	for id, q := range quotas {
		if q.Exceeded {
			exceeded[id] = true
		}
	}
	return exceeded, nil
}

// captureCurrentHourOffset returns the current user bucket and the user's
// already-recorded upload/download in that bucket so a mid-hour manual reset
// immediately zeroes quota usage without losing subsequent traffic in the hour.
func captureCurrentHourOffset(db *gorm.DB, userID uint, now time.Time) (resetAt time.Time, upload, download uint64, err error) {
	resetAt = userTrafficBucket(now, now.Location())
	var row struct {
		Upload   uint64
		Download uint64
	}
	err = db.Model(&model.TrafficUserHourly{}).
		Select("COALESCE(SUM(upload), 0) AS upload, COALESCE(SUM(download), 0) AS download").
		Where("user_id = ? AND bucket = ?", userID, resetAt).
		Scan(&row).Error
	if err != nil {
		return time.Time{}, 0, 0, err
	}
	return resetAt, row.Upload, row.Download, nil
}
