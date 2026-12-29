package panel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

func TestCustomNodeSubscriptionSyncSkipsUnchangedCallback(t *testing.T) {
	db := testDB(t)
	sub := model.CustomNodeSubscription{
		Name: "unchanged-test",
		URL:  "https://sub.example.com/list",
	}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatal(err)
	}
	payload := []byte("trojan://secretpass@edge.example.com:443?sni=edge.example.com#Node-A\n")
	var callbackCalls int
	mgr := newCustomNodeSubscriptionManager(db)
	mgr.fetch = func(context.Context, *url.URL) ([]byte, error) { return payload, nil }
	mgr.onNodesChanged = func(nodeIDs []uint) {
		if len(nodeIDs) > 0 {
			callbackCalls++
		}
	}

	if _, err := mgr.sync(context.Background(), sub.ID); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	if callbackCalls != 0 {
		t.Fatalf("first sync created node; expected 0 changed-node pushes, got %d", callbackCalls)
	}
	// Second sync with identical payload must not trigger onNodesChanged.
	if _, err := mgr.sync(context.Background(), sub.ID); err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if callbackCalls != 0 {
		t.Fatalf("unchanged second sync triggered %d callbacks, want 0", callbackCalls)
	}
	// Third sync with modified host must trigger onNodesChanged once.
	payload = []byte("trojan://secretpass@edge2.example.com:443?sni=edge2.example.com#Node-A\n")
	if _, err := mgr.sync(context.Background(), sub.ID); err != nil {
		t.Fatalf("third sync: %v", err)
	}
	if callbackCalls != 1 {
		t.Fatalf("modified third sync triggered %d callbacks, want 1", callbackCalls)
	}
}

func TestUserGrantSyncAndPartialServerIDsPruning(t *testing.T) {
	db := testDB(t)
	s1 := model.Server{Name: "s1", AgentToken: "tok-s1", ConfigMode: model.ConfigModeManaged}
	s2 := model.Server{Name: "s2", AgentToken: "tok-s2", ConfigMode: model.ConfigModeManaged}
	mustCreate(t, db, &s1)
	mustCreate(t, db, &s2)
	ib1 := model.Inbound{ServerID: s1.ID, Tag: "in1", Type: "vless", ListenPort: 443, Enabled: true}
	ib2 := model.Inbound{ServerID: s2.ID, Tag: "in2", Type: "vless", ListenPort: 443, Enabled: true}
	mustCreate(t, db, &ib1)
	mustCreate(t, db, &ib2)

	app := &App{db: db, orch: NewOrchestrator(db, NewHub(db))}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/users", app.createUser)
	r.PUT("/users/:id", app.updateUser)
	r.DELETE("/users/:id", app.deleteUser)

	res := serveJSONRequest(t, r, http.MethodPost, "/users", fmt.Sprintf(
		`{"email":"grant@example.com","password":"password123","server_ids":[%d,%d],"inbound_ids":[%d,%d]}`,
		s1.ID, s2.ID, ib1.ID, ib2.ID,
	))
	if res.Code != http.StatusOK {
		t.Fatalf("createUser = %d: %s", res.Code, res.Body.String())
	}
	var created struct {
		User struct {
			ID uint `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	uid := created.User.ID
	var srvGrants int64
	db.Model(&model.UserServerGrant{}).Where("user_id = ?", uid).Count(&srvGrants)
	if srvGrants != 2 {
		t.Fatalf("expected 2 server grants after create, got %d", srvGrants)
	}

	// Partial update removing s2 must prune ib2 and update relational grants.
	res = serveJSONRequest(t, r, http.MethodPut, fmt.Sprintf("/users/%d", uid), fmt.Sprintf(
		`{"server_ids":[%d]}`, s1.ID,
	))
	if res.Code != http.StatusOK {
		t.Fatalf("updateUser = %d: %s", res.Code, res.Body.String())
	}
	var stored model.User
	if err := db.First(&stored, uid).Error; err != nil {
		t.Fatal(err)
	}
	if len(stored.InboundIDs) != 1 || stored.InboundIDs[0] != ib1.ID {
		t.Fatalf("expected ib2 to be pruned, got inbound_ids=%v", stored.InboundIDs)
	}
	var ibGrants int64
	db.Model(&model.UserInboundGrant{}).Where("user_id = ?", uid).Count(&ibGrants)
	if ibGrants != 1 {
		t.Fatalf("expected 1 inbound grant after partial update, got %d", ibGrants)
	}

	// Deleting user must remove relational grants.
	res = serveJSONRequest(t, r, http.MethodDelete, fmt.Sprintf("/users/%d", uid), "")
	if res.Code != http.StatusOK {
		t.Fatalf("deleteUser = %d: %s", res.Code, res.Body.String())
	}
	db.Model(&model.UserServerGrant{}).Where("user_id = ?", uid).Count(&srvGrants)
	db.Model(&model.UserInboundGrant{}).Where("user_id = ?", uid).Count(&ibGrants)
	if srvGrants != 0 || ibGrants != 0 {
		t.Fatalf("grants left behind after delete: server=%d inbound=%d", srvGrants, ibGrants)
	}
}

func TestUpdateInboundPreservesAndClearsHTTPMixedCredentials(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "srv", AgentToken: "tok-http", ConfigMode: model.ConfigModeManaged}
	mustCreate(t, db, &srv)
	ib := model.Inbound{
		ServerID:   srv.ID,
		Tag:        "http-in",
		Type:       "http",
		ListenPort: 8080,
		Enabled:    true,
		Settings:   model.JSONText(`{"username":"alice","password":"secret"}`),
	}
	mustCreate(t, db, &ib)

	app := &App{db: db, orch: NewOrchestrator(db, NewHub(db))}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.PUT("/servers/:id/inbounds/:inboundID", app.updateInbound)

	// Updating remark without password must preserve existing password.
	res := serveJSONRequest(t, r, http.MethodPut, fmt.Sprintf("/servers/%d/inbounds/%d", srv.ID, ib.ID),
		`{"settings":{"username":"alice"}}`,
	)
	if res.Code != http.StatusOK {
		t.Fatalf("update preserve = %d: %s", res.Code, res.Body.String())
	}
	var stored model.Inbound
	if err := db.First(&stored, ib.ID).Error; err != nil {
		t.Fatal(err)
	}
	var st singbox.InboundSettings
	if err := json.Unmarshal(stored.Settings, &st); err != nil {
		t.Fatal(err)
	}
	if st.Password != "secret" {
		t.Fatalf("expected preserved http password, got %q", st.Password)
	}

	// Explicitly sending empty password must clear it.
	res = serveJSONRequest(t, r, http.MethodPut, fmt.Sprintf("/servers/%d/inbounds/%d", srv.ID, ib.ID),
		`{"settings":{"username":"","password":""}}`,
	)
	if res.Code != http.StatusOK {
		t.Fatalf("update clear = %d: %s", res.Code, res.Body.String())
	}
	if err := db.First(&stored, ib.ID).Error; err != nil {
		t.Fatal(err)
	}
	st = singbox.InboundSettings{}
	if err := json.Unmarshal(stored.Settings, &st); err != nil {
		t.Fatal(err)
	}
	if st.Username != "" || st.Password != "" {
		t.Fatalf("expected cleared http credentials, got %q / %q", st.Username, st.Password)
	}
}

func TestSetLogLevelBumpsConfigRevision(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "srv-log", AgentToken: "tok-log", ConfigMode: model.ConfigModeManaged}
	mustCreate(t, db, &srv)

	app := &App{db: db, hub: NewHub(db), orch: NewOrchestrator(db, NewHub(db))}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.PUT("/servers/:id/log-level", app.setLogLevel)

	res := serveJSONRequest(t, r, http.MethodPut, fmt.Sprintf("/servers/%d/log-level", srv.ID), `{"level":"debug"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("setLogLevel = %d: %s", res.Code, res.Body.String())
	}
	var updated model.Server
	if err := db.First(&updated, srv.ID).Error; err != nil {
		t.Fatal(err)
	}
	if updated.LogLevel != "debug" || updated.ConfigRevision != 1 || !updated.ConfigInitialized {
		t.Fatalf("unexpected server state after setLogLevel: level=%q rev=%d init=%v",
			updated.LogLevel, updated.ConfigRevision, updated.ConfigInitialized)
	}
}

func TestSurgeProxySanitizationMixedAndGeckoSkip(t *testing.T) {
	// Mixed inbound renders as socks5.
	mixedLine := surgeProxy(node{
		name:     "MixedNode",
		server:   "198.51.100.1",
		port:     1080,
		typ:      "mixed",
		settings: singbox.InboundSettings{Username: "u", Password: "p"},
	}, "MixedNode")
	if !strings.HasPrefix(mixedLine, "MixedNode = socks5, 198.51.100.1, 1080") {
		t.Fatalf("unexpected mixed Surge line: %q", mixedLine)
	}

	// Hysteria2 with Gecko obfs is unsupported by Surge and must be skipped.
	geckoLine := surgeProxy(node{
		name:     "Hy2Gecko",
		server:   "198.51.100.2",
		port:     443,
		typ:      "hysteria2",
		user:     singbox.ProxyUser{Password: "pw"},
		settings: singbox.InboundSettings{ObfsType: "gecko", ObfsPassword: "opw"},
	}, "Hy2Gecko")
	if geckoLine != "" {
		t.Fatalf("expected Hysteria2 Gecko node to be skipped for Surge, got %q", geckoLine)
	}

	// Comma in server address must be rejected to prevent Surge parameter injection.
	injectedServer := surgeProxy(node{
		name:   "Inject",
		server: "1.2.3.4, skip-cert-verify=true",
		port:   443,
		typ:    "trojan",
		user:   singbox.ProxyUser{Password: "pw"},
	}, "Inject")
	if injectedServer != "" {
		t.Fatalf("expected injected server to be rejected, got %q", injectedServer)
	}

	// Pipe in WS header value must be rejected to prevent ws-headers splitting.
	injectedHeader := surgeProxy(node{
		name:   "InjectWS",
		server: "198.51.100.3",
		port:   443,
		typ:    "trojan",
		user:   singbox.ProxyUser{Password: "pw"},
		settings: singbox.InboundSettings{
			Transport: singbox.TransportSettings{
				Type:    "ws",
				Path:    "/ws",
				Headers: map[string]string{"Host": "a.com|X-Evil:1"},
			},
		},
	}, "InjectWS")
	if injectedHeader != "" {
		t.Fatalf("expected pipe-injected WS header to be rejected, got %q", injectedHeader)
	}
}

func TestReconcilerPersistsRevokedUsersAcrossRestarts(t *testing.T) {
	db := testDB(t)
	past := time.Now().Add(-time.Hour)
	user := model.User{
		Email: "expired-persisted", Password: "x", Role: model.RoleUser, Enabled: true,
		SubToken: "exp-p-sub", ProxyToken: "exp-p-proxy", ServerIDs: []uint{9}, ExpireAt: &past,
	}
	mustCreate(t, db, &user)

	var firstBoot int
	r1 := NewReconciler(db, func(ids []uint) { firstBoot += len(ids) })
	r1.tick()
	if firstBoot != 1 {
		t.Fatalf("first boot must reconcile newly expired user, got %d", firstBoot)
	}

	// After restart, an already-revoked user must NOT re-trigger synchronization.
	var secondBoot int
	r2 := NewReconciler(db, func(ids []uint) { secondBoot += len(ids) })
	r2.tick()
	if secondBoot != 0 {
		t.Fatalf("second boot re-triggered already-revoked user: got %d", secondBoot)
	}
}

func TestHostTrafficNonWholeHourTimezoneCycleTotal(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "ist-srv", AgentToken: "tok-ist"}
	mustCreate(t, db, &srv)

	loc, err := time.LoadLocation("Asia/Kolkata") // UTC+5:30
	if err != nil {
		t.Skip("Asia/Kolkata tzdata unavailable")
	}
	// Cycle starts at 2026-06-01 00:00:00 +05:30 == 2026-05-31 18:30:00 UTC.
	cycleStart := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	now := time.Date(2026, 6, 1, 2, 0, 0, 0, loc) // 2026-05-31 20:30:00 UTC

	// Minute bucket BEFORE cycle start (18:20 UTC) must be excluded.
	mustCreate(t, db, &model.HostTrafficRecord{
		ServerID: srv.ID,
		Bucket:   time.Date(2026, 5, 31, 18, 20, 0, 0, time.UTC),
		Upload:   999,
		Download: 999,
	})
	// Minute bucket INSIDE partial first hour (18:45 UTC) must be included.
	mustCreate(t, db, &model.HostTrafficRecord{
		ServerID: srv.ID,
		Bucket:   time.Date(2026, 5, 31, 18, 45, 0, 0, time.UTC),
		Upload:   100,
		Download: 200,
	})
	// Hourly bucket for 18:00 UTC contains both pre-cycle and post-cycle traffic;
	// must NOT be double-counted for the partial hour!
	mustCreate(t, db, &model.HostTrafficHourly{
		ServerID: srv.ID,
		Bucket:   time.Date(2026, 5, 31, 18, 0, 0, 0, time.UTC),
		Upload:   1099,
		Download: 1199,
	})
	// Full hourly bucket at 19:00 UTC must be included.
	mustCreate(t, db, &model.HostTrafficHourly{
		ServerID: srv.ID,
		Bucket:   time.Date(2026, 5, 31, 19, 0, 0, 0, time.UTC),
		Upload:   300,
		Download: 400,
	})

	up, down, err := queryHostTrafficCycleTotals(db, srv.ID, cycleStart, now)
	if err != nil {
		t.Fatalf("queryHostTrafficCycleTotals: %v", err)
	}
	if up != 400 || down != 600 {
		t.Fatalf("got up=%d down=%d, want up=400 down=600", up, down)
	}
}
