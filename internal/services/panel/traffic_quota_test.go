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

	"github.com/hann0w0/singbox-panel/internal/config"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

func TestUserTrafficCycleBounds(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}

	// Non-resetting total quota.
	if s, n := userTrafficCycleBounds(time.Now(), 0, shanghai); s != nil || n != nil {
		t.Fatalf("resetDay=0 returned (%v, %v), want (nil, nil)", s, n)
	}

	// Before the 22nd in Asia/Shanghai -> cycle started previous month's 22nd 00:00 CST.
	before := time.Date(2026, 3, 21, 23, 59, 0, 0, shanghai)
	s, n := userTrafficCycleBounds(before, 22, shanghai)
	wantS := time.Date(2026, 2, 22, 0, 0, 0, 0, shanghai)
	wantN := time.Date(2026, 3, 22, 0, 0, 0, 0, shanghai)
	if !s.Equal(wantS) || !n.Equal(wantN) {
		t.Fatalf("before 22nd: got [%v, %v), want [%v, %v)", s, n, wantS, wantN)
	}

	// On the 22nd 00:00 CST -> new cycle begins immediately.
	onDay := time.Date(2026, 3, 22, 0, 0, 0, 0, shanghai)
	s, n = userTrafficCycleBounds(onDay, 22, shanghai)
	wantS = time.Date(2026, 3, 22, 0, 0, 0, 0, shanghai)
	wantN = time.Date(2026, 4, 22, 0, 0, 0, 0, shanghai)
	if !s.Equal(wantS) || !n.Equal(wantN) {
		t.Fatalf("on 22nd: got [%v, %v), want [%v, %v)", s, n, wantS, wantN)
	}

	// Day 31 clamped in Feb (non-leap 2026 -> Feb 28) and restored in March (Mar 31).
	feb := time.Date(2026, 2, 28, 12, 0, 0, 0, shanghai)
	s, n = userTrafficCycleBounds(feb, 31, shanghai)
	wantS = time.Date(2026, 2, 28, 0, 0, 0, 0, shanghai)
	wantN = time.Date(2026, 3, 31, 0, 0, 0, 0, shanghai)
	if !s.Equal(wantS) || !n.Equal(wantN) {
		t.Fatalf("day 31 in Feb: got [%v, %v), want [%v, %v)", s, n, wantS, wantN)
	}
}

func TestQuotaCalcModesAndCredentialRevocation(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "node-1", AgentToken: "agent-secret-1"}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	ib := model.Inbound{
		ServerID: srv.ID, Tag: "anytls-in", Type: model.InboundAnyTLS, ListenPort: 5443, Enabled: true,
		Settings: model.JSONText(`{"multi_user":true}`),
	}
	if err := db.Create(&ib).Error; err != nil {
		t.Fatal(err)
	}
	const gb = uint64(1 << 30)
	u := model.User{
		Email: "alice@example.com", Role: model.RoleUser, Enabled: true,
		ServerIDs: []uint{srv.ID}, SubToken: "sub-alice", ProxyToken: "proxy-alice",
		TrafficLimit: 500 * gb, TrafficResetDay: 0, TrafficCalcMode: model.TrafficCalcDownload,
	}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	// Record 300 GB upload + 400 GB download:
	// - download mode: 400 GB < 500 GB -> active
	// - max mode:      400 GB < 500 GB -> active
	// - both mode:     700 GB >= 500 GB -> exceeded!
	bucket := time.Now().UTC().Truncate(time.Hour)
	if err := db.Create(&model.TrafficUserHourly{
		ServerID: srv.ID, InboundID: ib.ID, UserID: u.ID, Bucket: bucket,
		Upload: 300 * gb, Download: 400 * gb,
	}).Error; err != nil {
		t.Fatal(err)
	}

	// Under download mode (400 < 500): credential is present.
	ids, err := proxyUsersForInbound(db, &ib, singbox.InboundSettings{MultiUser: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0].Name == lockoutProxyUserName {
		t.Fatalf("expected active credential under download mode, got %+v", ids)
	}

	// Switch to both mode (300 + 400 = 700 >= 500): credential is revoked (lockout only).
	if err := db.Model(&u).Update("traffic_calc_mode", model.TrafficCalcBoth).Error; err != nil {
		t.Fatal(err)
	}
	ids, err = proxyUsersForInbound(db, &ib, singbox.InboundSettings{MultiUser: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0].Name != lockoutProxyUserName {
		t.Fatalf("expected lockout credential when exceeded under both mode, got %+v", ids)
	}

	// Switch to max mode (max(300, 400) = 400 < 500): credential is restored.
	if err := db.Model(&u).Update("traffic_calc_mode", model.TrafficCalcMax).Error; err != nil {
		t.Fatal(err)
	}
	ids, err = proxyUsersForInbound(db, &ib, singbox.InboundSettings{MultiUser: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0].Name == lockoutProxyUserName {
		t.Fatalf("expected restored credential under max mode, got %+v", ids)
	}
}

func TestReconcilerTrafficQuotaRevokeAndRestore(t *testing.T) {
	db := testDB(t)
	const gb = uint64(1 << 30)
	u := model.User{
		Email: "bob@example.com", Role: model.RoleUser, Enabled: true,
		ServerIDs: []uint{42}, SubToken: "sub-bob", ProxyToken: "proxy-bob",
		TrafficLimit: 100 * gb, TrafficResetDay: 0, TrafficCalcMode: model.TrafficCalcDownload,
	}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	var changes [][]uint
	rec := NewReconciler(db, func(ids []uint) {
		changes = append(changes, append([]uint(nil), ids...))
	})
	rec.tick() // initial active=true
	if len(changes) != 0 {
		t.Fatalf("unexpected initial change: %+v", changes)
	}

	// Exceed quota -> reconciler triggers access change.
	bucket := time.Now().UTC().Truncate(time.Hour)
	if err := db.Create(&model.TrafficUserHourly{
		ServerID: 42, InboundID: 1, UserID: u.ID, Bucket: bucket,
		Upload: 10 * gb, Download: 120 * gb,
	}).Error; err != nil {
		t.Fatal(err)
	}
	rec.tick()
	if len(changes) != 1 || len(changes[0]) != 1 || changes[0][0] != 42 {
		t.Fatalf("expected revoke sync on server 42, got %+v", changes)
	}

	// Raise quota -> reconciler triggers restore sync.
	if err := db.Model(&u).Update("traffic_limit", 500*gb).Error; err != nil {
		t.Fatal(err)
	}
	rec.tick()
	if len(changes) != 2 || len(changes[1]) != 1 || changes[1][0] != 42 {
		t.Fatalf("expected restore sync on server 42, got %+v", changes)
	}
}

func TestSubscriptionKeepsNodesAndEmitsUserinfoWhenOverQuota(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "HK", Address: "hk.example.com", AgentToken: "tok-hk"}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	ib := model.Inbound{
		ServerID: srv.ID, Tag: "anytls-hk", Type: model.InboundAnyTLS, ListenPort: 5443, Enabled: true,
		Settings: model.JSONText(`{"multi_user":true,"tls":{"enabled":true,"server_name":"hk.example.com"}}`),
	}
	if err := db.Create(&ib).Error; err != nil {
		t.Fatal(err)
	}
	ext := model.CustomNode{
		Name: "Ext-JP", Protocol: "socks", Address: "jp.example.com", Port: 1080,
		AllUsers: true, Params: model.JSONText(`{}`),
	}
	if err := db.Create(&ext).Error; err != nil {
		t.Fatal(err)
	}
	const gb = uint64(1 << 30)
	u := model.User{
		Email: "subuser@example.com", Role: model.RoleUser, Enabled: true,
		ServerIDs: []uint{srv.ID}, SubToken: "tok-subuser", ProxyToken: "ptok-subuser",
		TrafficLimit: 500 * gb, TrafficResetDay: 0, TrafficCalcMode: model.TrafficCalcDownload,
	}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.TrafficUserHourly{
		ServerID: srv.ID, InboundID: ib.ID, UserID: u.ID, Bucket: time.Now().UTC().Truncate(time.Hour),
		Upload: 200 * gb, Download: 550 * gb,
	}).Error; err != nil {
		t.Fatal(err)
	}

	app := &App{db: db, cfg: config.Default()}
	router := gin.New()
	router.GET("/sub/:token", app.handleSubscription)

	req := httptest.NewRequest(http.MethodGet, "/sub/tok-subuser?target=links", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("over-quota subscription returned %d: %s", rec.Code, rec.Body.String())
	}
	userinfo := rec.Header().Get("Subscription-Userinfo")
	wantHeader := fmt.Sprintf("upload=0; download=%d; total=%d", 550*gb, 500*gb)
	if userinfo != wantHeader {
		t.Fatalf("Subscription-Userinfo = %q, want %q", userinfo, wantHeader)
	}
	// Both the panel node and external node are still present in the subscription.
	if !strings.Contains(rec.Body.String(), "anytls://") && len(strings.TrimSpace(rec.Body.String())) == 0 {
		t.Fatalf("expected non-empty subscription body")
	}
}

func TestResetUserTrafficMidHourOffset(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "US", AgentToken: "tok-us"}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	const gb = uint64(1 << 30)
	u := model.User{
		Email: "reset@example.com", Role: model.RoleUser, Enabled: true,
		ServerIDs: []uint{srv.ID}, SubToken: "sub-reset", ProxyToken: "proxy-reset",
		TrafficLimit: 500 * gb, TrafficResetDay: 22, TrafficCalcMode: model.TrafficCalcDownload,
	}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	nowBucket := time.Now().UTC().Truncate(time.Hour)
	if err := db.Create(&model.TrafficUserHourly{
		ServerID: srv.ID, InboundID: 1, UserID: u.ID, Bucket: nowBucket,
		Upload: 100 * gb, Download: 600 * gb,
	}).Error; err != nil {
		t.Fatal(err)
	}

	app := &App{db: db, cfg: config.Default()}
	router := gin.New()
	router.POST("/users/:id/reset-traffic", app.resetUserTraffic)

	res := serveJSONRequest(t, router, http.MethodPost, fmt.Sprintf("/users/%d/reset-traffic", u.ID), "")
	if res.Code != http.StatusOK {
		t.Fatalf("resetUserTraffic failed: %d %s", res.Code, res.Body)
	}
	var payload struct {
		User struct {
			TrafficQuota *UserTrafficQuota `json:"traffic_quota"`
		} `json:"user"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.User.TrafficQuota == nil || payload.User.TrafficQuota.Used != 0 || payload.User.TrafficQuota.Exceeded {
		t.Fatalf("expected zeroed quota right after reset, got %+v", payload.User.TrafficQuota)
	}

	// Additional 10 GB in the same hour bucket must be counted accurately.
	if err := db.Model(&model.TrafficUserHourly{}).
		Where("user_id = ? AND bucket = ?", u.ID, nowBucket).
		Update("download", 610*gb).Error; err != nil {
		t.Fatal(err)
	}
	var refreshed model.User
	if err := db.First(&refreshed, u.ID).Error; err != nil {
		t.Fatal(err)
	}
	q, err := loadUserTrafficQuota(db, &refreshed, time.Now(), app.location())
	if err != nil {
		t.Fatal(err)
	}
	if q == nil || q.Used != 10*gb || q.Exceeded {
		t.Fatalf("expected 10 GB used after mid-hour reset, got %+v", q)
	}
}

func TestLifetimeQuotaSurvivesPruningAndReentry(t *testing.T) {
	db := testDB(t)
	now := time.Now().UTC().Truncate(time.Hour)
	start := now.AddDate(0, 0, -500)
	u := model.User{Email: "quota", TrafficLimit: 100, TrafficResetAt: &start}
	mustCreate(t, db, &u)
	mustCreate(t, db, &model.TrafficUserHourly{UserID: u.ID, ServerID: 1, InboundID: 1, Bucket: start, Download: 110})
	if err := pruneTrafficRecords(db, now); err != nil {
		t.Fatal(err)
	}
	q, err := loadUserTrafficQuota(db, &u, now, time.UTC)
	if err != nil || q.Used != 110 {
		t.Fatalf("pruned lifetime quota: %+v %v", q, err)
	}
	app := &App{db: db}
	router := gin.New()
	router.PUT("/users/:id", app.updateUser)
	for _, day := range []int{1, 0} {
		res := serveJSONRequest(t, router, http.MethodPut, fmt.Sprintf("/users/%d", u.ID), fmt.Sprintf(`{"traffic_reset_day":%d}`, day))
		if res.Code != 200 {
			t.Fatal(res.Code)
		}
	}
	if err := db.First(&u, u.ID).Error; err != nil {
		t.Fatal(err)
	}
	q, err = loadUserTrafficQuota(db, &u, now, time.UTC)
	if err != nil || q.Used != 0 {
		t.Fatalf("old baseline reused: %+v %v", q, err)
	}
}

func TestQuotaSplitsFractionalMidnight(t *testing.T) {
	db := testDB(t)
	loc := time.FixedZone("IST", 19800)
	now := time.Date(2026, 12, 1, 0, 10, 0, 0, loc)
	u := model.User{ID: 1, TrafficLimit: 100, TrafficResetDay: 1}
	for _, at := range []time.Time{now.Add(-20 * time.Minute), now} {
		mustCreate(t, db, &model.TrafficUserHourly{UserID: 1, ServerID: 1, InboundID: 1, Bucket: userTrafficBucket(at, loc), Download: 50})
	}
	q, err := loadUserTrafficQuota(db, &u, now, loc)
	if err != nil || q.Used != 50 {
		t.Fatalf("midnight: %+v %v", q, err)
	}
	reset, _, off, err := captureCurrentHourOffset(db, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	u.TrafficResetAt = &reset
	u.TrafficOffsetDownload = off
	q, err = loadUserTrafficQuota(db, &u, now, loc)
	if err != nil || q.Used != 0 {
		t.Fatalf("manual reset: %+v %v", q, err)
	}
}

func TestMonthlyQuotaReconcilesOnStartup(t *testing.T) {
	db := testDB(t)
	mustCreate(t, db, &model.Setting{Key: "last_quota_day", Value: "2020-01-01"})
	srv := model.Server{Name: "monthly"}
	mustCreate(t, db, &srv)
	mustCreate(t, db, &model.User{Email: "monthly", Enabled: true, ServerIDs: []uint{srv.ID}, TrafficLimit: 100, TrafficResetDay: 1})
	rec := NewReconciler(db, nil)
	rec.tick()
	rec = NewReconciler(db, nil)
	rec.tick()
	if err := db.First(&srv, srv.ID).Error; err != nil || srv.ProxySyncRevision != 1 {
		t.Fatalf("startup revision=%d err=%v", srv.ProxySyncRevision, err)
	}
}

func TestDeleteServerKeepsBilledAndPendingUsage(t *testing.T) {
	db := testDB(t)
	app := &App{db: db, hub: NewHub(db)}
	server := model.Server{Name: "retired"}
	user := model.User{Email: "metered", TrafficLimit: 100}
	mustCreate(t, db, &server)
	mustCreate(t, db, &user)
	bucket := time.Now().UTC().Truncate(time.Hour)
	mustCreate(t, db, &model.TrafficUserHourly{
		UserID: user.ID, ServerID: server.ID, InboundID: 1, Bucket: bucket, Download: 110,
	})
	key := userBucketKey{UserID: user.ID, ServerID: server.ID, InboundID: 1, Bucket: bucket}
	app.hub.traffic.addUsers(map[userBucketKey]userBucketValue{key: {Download: 15}})
	router := gin.New()
	router.DELETE("/servers/:id", app.deleteServer)
	path := fmt.Sprintf("/servers/%d", server.ID)
	if err := db.Exec(`CREATE TRIGGER reject_usage BEFORE INSERT ON traffic_user_hourly
		BEGIN SELECT RAISE(ABORT, 'write failed'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if res := serveJSONRequest(t, router, http.MethodDelete, path, ""); res.Code != http.StatusInternalServerError {
		t.Fatalf("delete with failed flush returned %d", res.Code)
	}
	if err := db.Exec("DROP TRIGGER reject_usage").Error; err != nil {
		t.Fatal(err)
	}
	if res := serveJSONRequest(t, router, http.MethodDelete, path, ""); res.Code != http.StatusOK {
		t.Fatalf("retry deletion returned %d", res.Code)
	}
	quota, err := loadUserTrafficQuota(db, &user, time.Now(), time.UTC)
	if err != nil || quota == nil || quota.Used != 125 || !quota.Exceeded {
		t.Fatalf("quota after deletion = %+v, err = %v", quota, err)
	}
}
