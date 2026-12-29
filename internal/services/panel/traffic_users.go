package panel

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

// Per-user traffic: the Agent reports (inbound tag, proxy user name) byte
// deltas read from the sing-box API service. Only multi-user inbounds issue
// one identity per panel user, so only those are attributed; single-user
// inbounds stay in their per-port totals.

func queryServerPortUserTotals(db *gorm.DB, serverID uint, start, end time.Time, loc *time.Location) (map[uint][]trafficPortUser, error) {
	if loc == nil {
		loc = time.UTC
	}
	type aggRow struct {
		InboundID uint
		UserID    uint
		Upload    uint64
		Download  uint64
	}
	var rows []aggRow
	if err := db.Model(&model.TrafficUserHourly{}).
		Select("inbound_id, user_id, COALESCE(SUM(upload), 0) AS upload, COALESCE(SUM(download), 0) AS download").
		Where("server_id = ? AND bucket >= ? AND bucket < ?", serverID, userTrafficBucket(start, loc), end.UTC()).
		Group("inbound_id, user_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	userIDSet := make(map[uint]struct{}, len(rows))
	userIDs := make([]uint, 0, len(rows))
	for _, r := range rows {
		if _, ok := userIDSet[r.UserID]; !ok {
			userIDSet[r.UserID] = struct{}{}
			userIDs = append(userIDs, r.UserID)
		}
	}
	var users []model.User
	if err := db.Select("id", "email").Where("id IN ?", userIDs).Find(&users).Error; err != nil {
		return nil, err
	}
	emailByID := make(map[uint]string, len(users))
	for _, u := range users {
		emailByID[u.ID] = u.Email
	}
	out := make(map[uint][]trafficPortUser)
	for _, r := range rows {
		if r.Upload == 0 && r.Download == 0 {
			continue
		}
		email := emailByID[r.UserID]
		if email == "" {
			email = fmt.Sprintf("用户 #%d", r.UserID)
		}
		out[r.InboundID] = append(out[r.InboundID], trafficPortUser{
			UserID:   r.UserID,
			Email:    email,
			Upload:   r.Upload,
			Download: r.Download,
		})
	}
	for inboundID := range out {
		sort.Slice(out[inboundID], func(i, j int) bool {
			ti := out[inboundID][i].Upload + out[inboundID][i].Download
			tj := out[inboundID][j].Upload + out[inboundID][j].Download
			if ti != tj {
				return ti > tj
			}
			return out[inboundID][i].Email < out[inboundID][j].Email
		})
	}
	return out, nil
}

// lockoutProxyUserName is the placeholder identity of a multi-user inbound
// without any authorized user (see proxyUsersForInbound).
const lockoutProxyUserName = "__singbox_panel_disabled__"

type userTrafficDelta struct {
	ServerID  uint
	InboundID uint
	Name      string
	Bucket    time.Time
	Upload    uint64
	Download  uint64
}

type userBucketKey struct {
	ServerID  uint
	InboundID uint
	UserID    uint
	Bucket    time.Time
}

type userBucketValue struct {
	Upload, Download uint64
}

// Build the eligible tag index once per report, even when it spans many minutes.
func multiUserInboundIDs(inbounds []model.Inbound) map[string]uint {
	multiUser := make(map[string]uint, len(inbounds))
	for _, inbound := range inbounds {
		var settings singbox.InboundSettings
		if len(inbound.Settings) > 0 && json.Unmarshal(inbound.Settings, &settings) != nil {
			continue
		}
		if settings.UseMultiUser(string(inbound.Type)) {
			multiUser[inbound.Tag] = inbound.ID
		}
	}
	return multiUser
}

func appendUserTrafficDeltas(out []userTrafficDelta, serverID uint, multiUser map[string]uint, users []protocol.UserTrafficSnapshot, bucket time.Time) []userTrafficDelta {
	for _, user := range users {
		inboundID := multiUser[user.Inbound]
		if inboundID == 0 || user.User == "" || user.User == lockoutProxyUserName {
			continue
		}
		if user.Upload == 0 && user.Download == 0 {
			continue
		}
		out = append(out, userTrafficDelta{
			ServerID: serverID, InboundID: inboundID, Name: user.User, Bucket: bucket,
			Upload: user.Upload, Download: user.Download,
		})
	}
	return out
}

// resolveUserDeltas accepts only identities previously bound to this inbound.
// Login names and internal names remain bound to their original account across
// credential rotations. Unknown or deleted identities are never reassigned.
func (w *trafficWriter) resolveUserDeltas(deltas []userTrafficDelta, _ time.Time) (map[userBucketKey]userBucketValue, error) {
	type identityKey struct {
		serverID, inboundID uint
		name                string
	}
	names := make([]string, 0, len(deltas))
	var serverIDs, inboundIDs []uint
	seen := map[string]bool{}
	for _, delta := range deltas {
		name := normalizeUsername(delta.Name)
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
		serverIDs = append(serverIDs, delta.ServerID)
		inboundIDs = append(inboundIDs, delta.InboundID)
	}
	ids := make(map[identityKey]uint, len(deltas))
	if len(names) > 0 {
		var bindings []struct {
			ServerID, InboundID, UserID uint
			Name, UserKey               string
			ProxyToken, SubToken        string
		}
		// One statement gives the binding and its account seed the same snapshot,
		// even when a reset commits while these rows are being processed.
		if err := w.db.Table("user_traffic_identities AS identities").
			Select("identities.server_id, identities.inbound_id, identities.name, identities.user_id, identities.user_key, users.proxy_token, users.sub_token").
			Joins("JOIN users ON users.id = identities.user_id").
			Where("identities.name IN ? AND identities.server_id IN ? AND identities.inbound_id IN ?", names, normalizedIDs(serverIDs), normalizedIDs(inboundIDs)).
			Find(&bindings).Error; err != nil {
			return nil, fmt.Errorf("resolve traffic identities: %w", err)
		}
		for _, binding := range bindings {
			user := model.User{ID: binding.UserID, ProxyToken: binding.ProxyToken, SubToken: binding.SubToken}
			if proxyTrafficName(&user) == binding.UserKey {
				ids[identityKey{binding.ServerID, binding.InboundID, binding.Name}] = binding.UserID
			}
		}
	}
	out := make(map[userBucketKey]userBucketValue, len(deltas))
	for _, delta := range deltas {
		userID := ids[identityKey{delta.ServerID, delta.InboundID, normalizeUsername(delta.Name)}]
		if userID == 0 {
			continue
		}
		key := userBucketKey{ServerID: delta.ServerID, InboundID: delta.InboundID, UserID: userID, Bucket: delta.Bucket.UTC()}
		value := out[key]
		value.Upload += delta.Upload
		value.Download += delta.Download
		out[key] = value
	}
	return out, nil
}

func (w *trafficWriter) addUsers(values map[userBucketKey]userBucketValue) {
	if len(values) == 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for key, value := range values {
		if w.dropped[key.ServerID] {
			continue
		}
		current := w.pendingUsers[key]
		current.Upload += value.Upload
		current.Download += value.Download
		w.pendingUsers[key] = current
	}
}

// restoreUsers puts back a batch whose write failed.
func (w *trafficWriter) restoreUsers(values map[userBucketKey]userBucketValue) {
	w.addUsers(values)
}

// dropUser discards buffered rows for a deleted user. Rows resolved before the
// delete but flushed after it are filtered out by writeUserTrafficBuckets.
func (w *trafficWriter) dropUser(userID uint) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for key := range w.pendingUsers {
		if key.UserID == userID {
			delete(w.pendingUsers, key)
		}
	}
}

func userTrafficUpsertSet(db *gorm.DB) clause.Set {
	mysql := db.Dialector.Name() == "mysql"
	add := func(column string) clause.Assignment {
		expr := fmt.Sprintf("traffic_user_hourly.%s + excluded.%s", column, column)
		if mysql {
			expr = fmt.Sprintf("%s + VALUES(%s)", column, column)
		}
		return clause.Assignment{Column: clause.Column{Name: column}, Value: gorm.Expr(expr)}
	}
	latest := clause.Assignment{Column: clause.Column{Name: "updated_at"}, Value: gorm.Expr("excluded.updated_at")}
	if mysql {
		latest.Value = gorm.Expr("VALUES(updated_at)")
	}
	return clause.Set{add("upload"), add("download"), latest}
}

var userTrafficConflictColumns = []clause.Column{{Name: "server_id"}, {Name: "inbound_id"}, {Name: "user_id"}, {Name: "bucket"}}

// writeUserTrafficBuckets upserts per-user hourly rows, skipping users that no
// longer exist so a delete racing a flush cannot leave orphan history.
func writeUserTrafficBuckets(db *gorm.DB, values map[userBucketKey]userBucketValue) error {
	if len(values) == 0 {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		return upsertUserTrafficBucketsWithDB(tx, values)
	})
}

func upsertUserTrafficBucketsWithDB(tx *gorm.DB, values map[userBucketKey]userBucketValue) error {
	if len(values) == 0 {
		return nil
	}
	userIDs := make([]uint, 0, len(values))
	seen := map[uint]bool{}
	for key := range values {
		if !seen[key.UserID] {
			seen[key.UserID] = true
			userIDs = append(userIDs, key.UserID)
		}
	}
	var existing []uint
	if err := tx.Model(&model.User{}).Where("id IN ?", userIDs).Pluck("id", &existing).Error; err != nil {
		return err
	}
	alive := make(map[uint]bool, len(existing))
	for _, id := range existing {
		alive[id] = true
	}
	rows := make([]model.TrafficUserHourly, 0, len(values))
	for key, value := range values {
		if !alive[key.UserID] || (value.Upload == 0 && value.Download == 0) {
			continue
		}
		rows = append(rows, model.TrafficUserHourly{
			ServerID: key.ServerID, InboundID: key.InboundID, UserID: key.UserID, Bucket: key.Bucket,
			Upload: value.Upload, Download: value.Download,
		})
	}
	if len(rows) == 0 {
		return nil
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.ServerID != b.ServerID {
			return a.ServerID < b.ServerID
		}
		if a.InboundID != b.InboundID {
			return a.InboundID < b.InboundID
		}
		if a.UserID != b.UserID {
			return a.UserID < b.UserID
		}
		return a.Bucket.Before(b.Bucket)
	})
	return tx.Clauses(clause.OnConflict{Columns: userTrafficConflictColumns, DoUpdates: userTrafficUpsertSet(tx)}).
		CreateInBatches(&rows, 200).Error
}

// ---------- admin read path ----------

type userTrafficInbound struct {
	ServerID   uint   `json:"server_id"`
	ServerName string `json:"server_name"`
	InboundID  uint   `json:"inbound_id"`
	Tag        string `json:"tag"`
	Port       int    `json:"port"`
	Type       string `json:"type"`
	// Deleted marks history of an inbound or server removed since.
	Deleted  bool   `json:"deleted"`
	Upload   uint64 `json:"upload"`
	Download uint64 `json:"download"`
}

type userTrafficSeries struct {
	Range       string               `json:"range"`
	StepSeconds int64                `json:"step_seconds"`
	Timezone    string               `json:"timezone"`
	Upload      uint64               `json:"upload"`
	Download    uint64               `json:"download"`
	Points      []trafficPoint       `json:"points"`
	Inbounds    []userTrafficInbound `json:"inbounds"`
}

type userTrafficRow struct {
	ServerID    uint  `gorm:"column:server_id"`
	InboundID   uint  `gorm:"column:inbound_id"`
	BucketIndex int64 `gorm:"column:bucket_index"`
	Upload      uint64
	Download    uint64
}

// userTraffic returns one user's attributed traffic (admin only). Per-user
// history is hourly, so only the 24h/7d/30d ranges are offered.
func (a *App) userTraffic(c *gin.Context) {
	userID, ok := uintParam(c, "id")
	if !ok {
		return
	}
	series, err := a.userTrafficSeries(userID, c)
	if err != nil {
		var statusErr *httpStatusError
		if errors.As(err, &statusErr) {
			c.JSON(statusErr.status, gin.H{"error": statusErr.message})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, series)
}

type httpStatusError struct {
	status  int
	message string
}

func (e *httpStatusError) Error() string { return e.message }

func (a *App) userTrafficSeries(userID uint, c *gin.Context) (userTrafficSeries, error) {
	var user model.User
	if err := a.db.Select("id").First(&user, userID).Error; err != nil {
		return userTrafficSeries{}, &httpStatusError{http.StatusNotFound, "user not found"}
	}
	rangeName := c.DefaultQuery("range", "24h")
	rangeConfig, exists := trafficRanges[rangeName]
	if !exists || !rangeConfig.hourly {
		return userTrafficSeries{}, &httpStatusError{http.StatusBadRequest, fmt.Sprintf("unsupported range %q", rangeName)}
	}
	a.flushTraffic()
	loc := a.location()
	start, end := trafficWindow(time.Now(), rangeConfig, loc)
	step := rangeConfig.step
	queryStep := step
	if step >= 24*time.Hour && loc != nil && loc != time.UTC {
		// Preserve split hours at local midnight until Go groups them by calendar day.
		queryStep = time.Minute
	}
	queryStepSeconds := int64(queryStep / time.Second)
	offset := stepOffsetSeconds(queryStep, start)
	bucketExpression, err := trafficBucketExpression(a.db, queryStepSeconds, offset)
	if err != nil {
		return userTrafficSeries{}, err
	}
	var rows []userTrafficRow
	if err := a.db.Model(&model.TrafficUserHourly{}).
		Select("server_id, inbound_id, "+bucketExpression+" AS bucket_index, SUM(upload) AS upload, SUM(download) AS download").
		Where("user_id = ? AND bucket >= ? AND bucket < ?", userID, start, end).
		Group("server_id, inbound_id, " + bucketExpression).
		Order("bucket_index, server_id, inbound_id").
		Limit(maxTrafficQueryRows + 1).
		Scan(&rows).Error; err != nil {
		return userTrafficSeries{}, err
	}
	if len(rows) > maxTrafficQueryRows {
		return userTrafficSeries{}, &httpStatusError{http.StatusInternalServerError, "traffic query produced too many aggregated rows"}
	}
	points := emptyTrafficPointsInLocation(start, end, step, loc)
	type inboundKey struct{ serverID, inboundID uint }
	totals := map[inboundKey]*userTrafficInbound{}
	for _, row := range rows {
		bucket := row.BucketIndex*queryStepSeconds - offset
		if index := trafficPointIndexInLocation(bucket, start, end, step, points, loc); index >= 0 {
			points[index].Upload += row.Upload
			points[index].Download += row.Download
		}
		key := inboundKey{row.ServerID, row.InboundID}
		entry := totals[key]
		if entry == nil {
			entry = &userTrafficInbound{ServerID: row.ServerID, InboundID: row.InboundID}
			totals[key] = entry
		}
		entry.Upload += row.Upload
		entry.Download += row.Download
	}
	inbounds := make([]userTrafficInbound, 0, len(totals))
	if len(totals) > 0 {
		inboundIDs := make([]uint, 0, len(totals))
		serverIDs := make([]uint, 0, len(totals))
		for key := range totals {
			inboundIDs = append(inboundIDs, key.inboundID)
			serverIDs = append(serverIDs, key.serverID)
		}
		var inboundRows []model.Inbound
		if err := a.db.Select("id", "server_id", "tag", "type", "listen_port").Where("id IN ?", inboundIDs).Find(&inboundRows).Error; err != nil {
			return userTrafficSeries{}, err
		}
		var serverRows []model.Server
		if err := a.db.Select("id", "name").Where("id IN ?", serverIDs).Find(&serverRows).Error; err != nil {
			return userTrafficSeries{}, err
		}
		inboundByID := make(map[uint]model.Inbound, len(inboundRows))
		for _, inbound := range inboundRows {
			inboundByID[inbound.ID] = inbound
		}
		serverNames := make(map[uint]string, len(serverRows))
		for _, server := range serverRows {
			serverNames[server.ID] = server.Name
		}
		for _, entry := range totals {
			inbound, found := inboundByID[entry.InboundID]
			serverName, serverFound := serverNames[entry.ServerID]
			entry.ServerName = serverName
			entry.Deleted = !found || !serverFound || inbound.ServerID != entry.ServerID
			if found {
				entry.Tag, entry.Type, entry.Port = inbound.Tag, string(inbound.Type), inbound.ListenPort
			}
			inbounds = append(inbounds, *entry)
		}
	}
	sort.Slice(inbounds, func(i, j int) bool {
		return inbounds[i].Upload+inbounds[i].Download > inbounds[j].Upload+inbounds[j].Download
	})
	upload, download := sumTraffic(points)
	return userTrafficSeries{
		Range: rangeName, StepSeconds: int64(step / time.Second), Timezone: loc.String(),
		Upload: upload, Download: download, Points: points, Inbounds: inbounds,
	}, nil
}

// userTrafficTotalsSince sums attributed traffic per user since a moment.
func userTrafficTotalsSince(db *gorm.DB, since time.Time, loc *time.Location) (map[uint]userBucketValue, error) {
	if loc == nil {
		loc = time.UTC
	}
	var rows []struct {
		UserID   uint `gorm:"column:user_id"`
		Upload   uint64
		Download uint64
	}
	if err := db.Model(&model.TrafficUserHourly{}).
		Select("user_id, SUM(upload) AS upload, SUM(download) AS download").
		Where("bucket >= ?", userTrafficBucket(since, loc)).
		Group("user_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[uint]userBucketValue, len(rows))
	for _, row := range rows {
		out[row.UserID] = userBucketValue{Upload: row.Upload, Download: row.Download}
	}
	return out, nil
}
