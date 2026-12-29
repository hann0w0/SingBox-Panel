package panel

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

func TestStopLogStreamFailureKeepsRetryableSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const (
		serverID = uint(7)
		session  = "0123456789abcdef"
	)
	hub := NewHub(testDB(t))
	conn := &agentConn{
		serverID: serverID,
		send:     make(chan protocol.Envelope, 1),
		done:     make(chan struct{}),
		pending:  make(map[string]chan protocol.CommandResultEvt),
	}
	hub.conns[serverID] = conn
	go func() {
		env := <-conn.send
		conn.mu.Lock()
		result := conn.pending[env.ID]
		conn.mu.Unlock()
		result <- protocol.CommandResultEvt{ID: env.ID, OK: false, Error: "stop failed"}
	}()

	a := &App{
		hub:         hub,
		logSessions: map[uint]map[string]logSessionLease{serverID: {session: {Lines: 200, ExpiresAt: time.Now().Add(time.Minute)}}},
	}
	router := gin.New()
	router.POST("/servers/:id/stream-logs", a.streamLogs)
	req := httptest.NewRequest(http.MethodPost, "/servers/7/stream-logs", strings.NewReader(`{"enable":false,"lines":200,"session_id":"0123456789abcdef"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	a.logSessionsMu.Lock()
	lease, exists := a.logSessions[serverID][session]
	a.logSessionsMu.Unlock()
	if !exists || lease.Lines != 200 {
		t.Fatalf("failed stop lost the retryable session: exists=%v lines=%d", exists, lease.Lines)
	}
	if lease.Timer != nil {
		lease.Timer.Stop()
	}
}

func TestStopUnknownLogSessionDoesNotAllocateState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := &App{}
	router := gin.New()
	router.POST("/servers/:id/stream-logs", a.streamLogs)
	req := httptest.NewRequest(http.MethodPost, "/servers/9/stream-logs", strings.NewReader(`{"enable":false,"session_id":"fedcba9876543210"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if len(a.logSessions) != 0 {
		t.Fatalf("unknown stop allocated log session state: %#v", a.logSessions)
	}
	if size := a.logSessionLocks.size(); size != 0 {
		t.Fatalf("per-server log lock leaked: size=%d", size)
	}
}

func TestExpiredLogSessionIsRemoved(t *testing.T) {
	const (
		serverID = uint(12)
		session  = "expired-session-001"
	)
	deadline := time.Now().Add(-time.Second)
	a := &App{
		hub: NewHub(testDB(t)),
		logSessions: map[uint]map[string]logSessionLease{
			serverID: {session: {Lines: 500, ExpiresAt: deadline}},
		},
	}
	a.expireLogSession(serverID, session, deadline)
	a.logSessionsMu.Lock()
	remaining := len(a.logSessions)
	a.logSessionsMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expired session was retained: %#v", a.logSessions)
	}
	if size := a.logSessionLocks.size(); size != 0 {
		t.Fatalf("per-server log lock leaked: size=%d", size)
	}
}

func TestAggregateTrafficRecordsGroupsInDatabase(t *testing.T) {
	db := testDB(t)
	server := model.Server{Name: "traffic", AgentToken: "traffic-aggregate-token"}
	if err := db.Create(&server).Error; err != nil {
		t.Fatal(err)
	}
	inbound := model.Inbound{ServerID: server.ID, Tag: "in", Type: model.InboundVLESS, ListenPort: 443}
	if err := db.Create(&inbound).Error; err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Hour)
	rows := []model.TrafficRecord{
		{ServerID: server.ID, Bucket: start.Add(time.Minute), Upload: 10, Download: 20, UploadRate: 3},
		{ServerID: server.ID, Bucket: start.Add(2 * time.Minute), Upload: 30, Download: 40, UploadRate: 9},
		{ServerID: server.ID, InboundID: inbound.ID, Bucket: start.Add(time.Minute), Upload: 5, Download: 7},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	aggregated, err := aggregateTrafficRecords(db, server.ID, start, start.Add(time.Hour), 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(aggregated) != 2 {
		t.Fatalf("aggregated rows = %d, want 2: %+v", len(aggregated), aggregated)
	}
	points, ports := buildAggregatedTrafficPoints(aggregated, start, start.Add(time.Hour), 30*time.Minute)
	if points[0].Upload != 40 || points[0].Download != 60 || points[0].UploadRate != 9 {
		t.Fatalf("total point = %+v", points[0])
	}
	if ports[inbound.ID][0].Upload != 5 || ports[inbound.ID][0].Download != 7 {
		t.Fatalf("inbound point = %+v", ports[inbound.ID][0])
	}
}

func TestHubPublishesServerStatusToGlobalAndPerServerSubscribers(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "edge-1", AgentToken: "live-status-token"}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	hub := NewHub(db)
	hub.live.globalFlushInterval = 15 * time.Millisecond
	ac := &agentConn{
		serverID: srv.ID,
		send:     make(chan protocol.Envelope, 4),
		done:     make(chan struct{}),
		pending:  make(map[string]chan protocol.CommandResultEvt),
	}
	hub.conns[srv.ID] = ac

	globalSub := hub.live.subscribeAll()
	defer hub.live.unsubscribeAll(globalSub)
	serverSub, _ := hub.live.subscribe(srv.ID)
	defer hub.live.unsubscribe(srv.ID, serverSub)
	otherSub, _ := hub.live.subscribe(srv.ID + 99)
	defer hub.live.unsubscribe(srv.ID+99, otherSub)

	// 1. Lightweight 1s EvtMetrics publishes directly in memory without writing to DB.
	metricsEnv, err := protocol.NewEnvelope(protocol.EvtMetrics, "", protocol.MetricsEvt{
		Load1:            0.88,
		MemUsed:          128 << 20,
		MemTotal:         1024 << 20,
		TrafficAvailable: true,
		UploadRate:       333,
		DownloadRate:     777,
	})
	if err != nil {
		t.Fatal(err)
	}
	hub.handleEvent(ac, metricsEnv)

	metricsServerEvt := <-serverSub.ch
	if metricsServerEvt.Kind != "server_status" {
		t.Fatalf("metrics serverSub kind = %q, want server_status", metricsServerEvt.Kind)
	}
	ms := metricsServerEvt.Data.(serverLiveStatus)
	if ms.Load1 == nil || *ms.Load1 != 0.88 || ms.TrafficDownloadRate == nil || *ms.TrafficDownloadRate != 777 {
		t.Fatalf("unexpected metrics status: %+v", ms)
	}
	var dbSrv model.Server
	if err := db.First(&dbSrv, srv.ID).Error; err != nil {
		t.Fatal(err)
	}
	if dbSrv.Load1 != 0 || dbSrv.TrafficDownloadRate != 0 {
		t.Fatalf("EvtMetrics must not write to database: load1=%v down=%v", dbSrv.Load1, dbSrv.TrafficDownloadRate)
	}

	gotBatch := <-globalSub.ch
	if gotBatch.Kind != "server_status_batch" {
		t.Fatalf("global kind = %q, want server_status_batch", gotBatch.Kind)
	}
	batch := gotBatch.Data.([]serverLiveStatus)
	if len(batch) != 1 || batch[0].ServerID != srv.ID || batch[0].TrafficDownloadRate == nil || *batch[0].TrafficDownloadRate != 777 {
		t.Fatalf("unexpected metrics batch: %+v", batch)
	}

	// 2. Traffic event publishes rates without overwriting load/memory.
	trafficEnv, err := protocol.NewEnvelope(protocol.EvtTraffic, "", protocol.TrafficEvt{
		Traffic: &protocol.TrafficSnapshot{
			AccountingVersion: 2,
			UploadRate:        1234,
			DownloadRate:      5678,
			SampledAt:         time.Now().Unix(),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	hub.handleEvent(ac, trafficEnv)

	gotGlobal := <-globalSub.ch
	if gotGlobal.Kind != "server_status_batch" {
		t.Fatalf("global kind = %q, want server_status_batch", gotGlobal.Kind)
	}
	trafficBatch := gotGlobal.Data.([]serverLiveStatus)
	if len(trafficBatch) != 1 {
		t.Fatalf("traffic batch len = %d, want 1", len(trafficBatch))
	}
	status := trafficBatch[0]
	if status.ServerID != srv.ID || status.TrafficUploadRate == nil || *status.TrafficUploadRate != 1234 || status.TrafficDownloadRate == nil || *status.TrafficDownloadRate != 5678 {
		t.Fatalf("unexpected traffic status: %+v", status)
	}
	if status.Load1 != nil || status.MemUsed != nil {
		t.Fatalf("traffic status must not carry load/memory fields: %+v", status)
	}

	// Per-server subscriber receives both traffic (for chart) and server_status.
	var sawTraffic, sawStatus bool
	for range 2 {
		evt := <-serverSub.ch
		switch evt.Kind {
		case "traffic":
			sawTraffic = true
		case "server_status":
			sawStatus = true
		}
	}
	if !sawTraffic || !sawStatus {
		t.Fatalf("serverSub sawTraffic=%v sawStatus=%v, want both true", sawTraffic, sawStatus)
	}

	// 3. Heartbeat publishes load, memory, and service state.
	hub.onHeartbeat(ac, protocol.HeartbeatEvt{
		Load1:         0.42,
		MemUsed:       256 << 20,
		MemTotal:      1024 << 20,
		Uptime:        3600,
		SingboxActive: true,
		Traffic: &protocol.TrafficSnapshot{
			AccountingVersion: 2,
			UploadRate:        100,
			DownloadRate:      200,
			SampledAt:         time.Now().Unix(),
		},
	})
	hbEvt := <-globalSub.ch
	hbBatch := hbEvt.Data.([]serverLiveStatus)
	if len(hbBatch) != 1 {
		t.Fatalf("heartbeat batch len = %d, want 1", len(hbBatch))
	}
	hbStatus := hbBatch[0]
	if hbStatus.Load1 == nil || *hbStatus.Load1 != 0.42 || hbStatus.MemUsed == nil || *hbStatus.MemUsed != 256<<20 || hbStatus.MemTotal == nil || *hbStatus.MemTotal != 1024<<20 {
		t.Fatalf("unexpected heartbeat status: %+v", hbStatus)
	}
	<-serverSub.ch // drain heartbeat server_status

	// 4. Unregister publishes offline and zero rates.
	hub.unregister(ac)
	offEvt := <-globalSub.ch
	offBatch := offEvt.Data.([]serverLiveStatus)
	if len(offBatch) != 1 {
		t.Fatalf("offline batch len = %d, want 1", len(offBatch))
	}
	offStatus := offBatch[0]
	if offStatus.Online == nil || *offStatus.Online || offStatus.TrafficDownloadRate == nil || *offStatus.TrafficDownloadRate != 0 {
		t.Fatalf("unexpected offline status: %+v", offStatus)
	}

	select {
	case leaked := <-otherSub.ch:
		t.Fatalf("other server subscriber received unrelated event: %+v", leaked)
	default:
	}
}

func TestHandleServersLiveSSEStreamsServerStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	u := model.User{Email: "servers-live-admin", Role: model.RoleAdmin, Enabled: true, SubToken: "servers-live-sub"}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	a := &App{db: db, auth: NewAuth("0123456789abcdef0123456789abcdef", db), hub: NewHub(db)}
	a.hub.live.globalFlushInterval = 15 * time.Millisecond
	router := gin.New()
	router.GET("/api/admin/servers/live", a.auth.Middleware(), AdminOnly(), a.handleServersLiveSSE)
	httpServer := httptest.NewServer(router)
	defer httpServer.Close()

	token, err := a.auth.Issue(&u, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, httpServer.URL+"/api/admin/servers/live", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	reader := bufio.NewReader(resp.Body)
	firstLine, err := reader.ReadString('\n')
	if err != nil || firstLine != ": connected\n" {
		t.Fatalf("initial comment = %q, err = %v", firstLine, err)
	}
	if _, err := reader.ReadString('\n'); err != nil {
		t.Fatalf("read blank separator: %v", err)
	}

	online := true
	down := uint64(4096)
	a.hub.live.publishServerStatus(serverLiveStatus{
		ServerID:            42,
		Online:              &online,
		TrafficDownloadRate: &down,
	})

	dataLine, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(dataLine, "data: ") {
		t.Fatalf("data line = %q, err = %v", dataLine, err)
	}
	var payload struct {
		Kind string             `json:"kind"`
		Data []serverLiveStatus `json:"data"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(dataLine, "data: ")), &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.Kind != "server_status_batch" || len(payload.Data) != 1 || payload.Data[0].ServerID != 42 || payload.Data[0].TrafficDownloadRate == nil || *payload.Data[0].TrafficDownloadRate != 4096 {
		t.Fatalf("unexpected payload: %+v", payload)
	}
}

func TestSetServerLogLevelPersistsAndRendersIntoConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	srv := model.Server{Name: "log-node", AgentToken: "log-level-token", ConfigMode: model.ConfigModeManaged}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	hub := NewHub(db)
	a := &App{db: db, hub: hub, orch: NewOrchestrator(db, hub)}
	router := gin.New()
	router.PUT("/servers/:id/log-level", a.setLogLevel)

	// Invalid level is rejected with 400.
	badReq := httptest.NewRequest(http.MethodPut, "/servers/1/log-level", strings.NewReader(`{"level":"verbose"}`))
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid level status = %d, want 400: %s", badRec.Code, badRec.Body.String())
	}

	// Valid level updates DB and flows into BuildServerConfig.
	req := httptest.NewRequest(http.MethodPut, "/servers/1/log-level", strings.NewReader(`{"level":"trace"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid level status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var updated model.Server
	if err := db.First(&updated, srv.ID).Error; err != nil {
		t.Fatal(err)
	}
	if updated.LogLevel != "trace" {
		t.Fatalf("saved log_level = %q, want trace", updated.LogLevel)
	}
	rendered, err := a.orch.BuildServerConfig(&updated)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Log struct {
			Level string `json:"level"`
		} `json:"log"`
	}
	if err := json.Unmarshal(rendered, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Log.Level != "trace" {
		t.Fatalf("rendered log.level = %q, want trace", cfg.Log.Level)
	}
}

func TestStagedConfigEditsApplyOnceOnDemand(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	srv := model.Server{Name: "stage-node", AgentToken: "stage-token", ConfigMode: model.ConfigModeManaged}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	hub := NewHub(db)
	conn := &agentConn{
		serverID: srv.ID,
		send:     make(chan protocol.Envelope, 4),
		done:     make(chan struct{}),
		pending:  make(map[string]chan protocol.CommandResultEvt),
	}
	hub.conns[srv.ID] = conn
	a := &App{db: db, hub: hub, orch: NewOrchestrator(db, hub)}
	router := gin.New()
	router.PUT("/servers/:id/final-outbound", a.setFinalOutbound)
	router.POST("/servers/:id/apply-config", a.applyServerConfig)

	// 1. Editing routing final outbound stages without pushing to the online Agent.
	req := httptest.NewRequest(http.MethodPut, "/servers/1/final-outbound", strings.NewReader(`{"outbound":"direct"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"apply_state":"staged"`) || !strings.Contains(rec.Body.String(), `"config_dirty":true`) {
		t.Fatalf("staged edit response = %d %s", rec.Code, rec.Body.String())
	}
	select {
	case env := <-conn.send:
		t.Fatalf("staged edit must not push to agent, got %q", env.Type)
	default:
	}

	// 2. Applying config pushes CmdApplyConfig once and clears config_dirty.
	go func() {
		env := <-conn.send
		conn.mu.Lock()
		ch := conn.pending[env.ID]
		conn.mu.Unlock()
		ch <- protocol.CommandResultEvt{ID: env.ID, OK: true}
	}()
	applyReq := httptest.NewRequest(http.MethodPost, "/servers/1/apply-config", nil)
	applyRec := httptest.NewRecorder()
	router.ServeHTTP(applyRec, applyReq)
	if applyRec.Code != http.StatusOK || !strings.Contains(applyRec.Body.String(), `"apply_state":"applied"`) || !strings.Contains(applyRec.Body.String(), `"config_dirty":false`) {
		t.Fatalf("apply-config response = %d %s", applyRec.Code, applyRec.Body.String())
	}
}

func TestLogStreamRecoversAfterFailedReconnectAndDropsOfflineStopLease(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const (
		serverID = uint(19)
		session  = "reconnect-session-01"
	)
	hub := NewHub(testDB(t))
	a := &App{
		hub:             hub,
		logSessions:     make(map[uint]map[string]logSessionLease),
		logStreamActive: make(map[uint]bool),
	}
	hub.AfterDisconnect = a.clearLogStreamActive
	router := gin.New()
	router.POST("/servers/:id/stream-logs", a.streamLogs)

	// Offline stop must not re-insert a zombie lease.
	a.logSessions[serverID] = map[string]logSessionLease{
		session: {Lines: 200, ExpiresAt: time.Now().Add(time.Minute)},
	}
	stopReq := httptest.NewRequest(http.MethodPost, "/servers/19/stream-logs", strings.NewReader(`{"enable":false,"session_id":"reconnect-session-01"}`))
	stopReq.Header.Set("Content-Type", "application/json")
	stopRec := httptest.NewRecorder()
	router.ServeHTTP(stopRec, stopReq)
	if stopRec.Code != http.StatusConflict {
		t.Fatalf("offline stop status = %d, want 409", stopRec.Code)
	}
	a.logSessionsMu.Lock()
	remainingAfterOfflineStop := len(a.logSessions[serverID])
	a.logSessionsMu.Unlock()
	if remainingAfterOfflineStop != 0 {
		t.Fatalf("offline stop resurrected log session lease: %#v", a.logSessions[serverID])
	}

	// Simulate an active browser lease after a reconnect whose resumeLogStream failed.
	conn := &agentConn{
		serverID: serverID,
		send:     make(chan protocol.Envelope, 2),
		done:     make(chan struct{}),
		pending:  make(map[string]chan protocol.CommandResultEvt),
	}
	hub.conns[serverID] = conn
	a.logSessionsMu.Lock()
	a.setLogSessionLocked(serverID, session, 200)
	a.setLogStreamActiveLocked(serverID, false)
	a.logSessionsMu.Unlock()
	defer a.stopLogSessions()

	startedOnAgent := make(chan struct{}, 1)
	go func() {
		env := <-conn.send
		conn.mu.Lock()
		ch := conn.pending[env.ID]
		conn.mu.Unlock()
		startedOnAgent <- struct{}{}
		ch <- protocol.CommandResultEvt{ID: env.ID, OK: true, Output: "restarted"}
	}()

	renewReq := httptest.NewRequest(http.MethodPost, "/servers/19/stream-logs", strings.NewReader(`{"enable":true,"lines":200,"session_id":"reconnect-session-01"}`))
	renewReq.Header.Set("Content-Type", "application/json")
	renewRec := httptest.NewRecorder()
	router.ServeHTTP(renewRec, renewReq)
	if renewRec.Code != http.StatusOK {
		t.Fatalf("renew status = %d, body = %s", renewRec.Code, renewRec.Body.String())
	}
	select {
	case <-startedOnAgent:
	default:
		t.Fatal("lease renewal did not re-send CmdStreamLogs after failed reconnect resume")
	}
}

func TestDisconnectUnregistersClosedConnectionAndAdminExpiryRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	srv := model.Server{Name: "hub-node", AgentToken: "hub-token", PublicIP: "198.51.100.1"}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	hub := NewHub(db)
	ac := hub.register(srv.ID, "203.0.113.9", nil)
	close(ac.stopped)
	if err := hub.DisconnectAndWait(context.Background(), srv.ID); err != nil {
		t.Fatal(err)
	}
	if hub.IsOnline(srv.ID) || hub.isCurrentConnection(srv.ID, ac) {
		t.Fatal("disconnected connection remained online or current")
	}
	// Late onRegister from revoked connection must be ignored.
	hub.onRegister(ac, protocol.RegisterEvt{Hostname: "spoofed", PublicIP: "203.0.113.99"})
	var checkSrv model.Server
	if err := db.First(&checkSrv, srv.ID).Error; err != nil {
		t.Fatal(err)
	}
	if checkSrv.Online || checkSrv.PublicIP != "198.51.100.1" {
		t.Fatalf("revoked connection mutated server state: %+v", checkSrv)
	}

	// Admin account cannot be assigned a non-zero expire_at.
	admin := model.User{Email: "root", Password: "x", Role: model.RoleAdmin, Enabled: true, SubToken: "s", ProxyToken: "p"}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	app := &App{db: db, hub: hub, orch: NewOrchestrator(db, hub)}
	r := gin.New()
	r.PUT("/users/:id", app.updateUser)
	expReq := httptest.NewRequest(http.MethodPut, "/users/1", strings.NewReader(`{"expire_at":4102444800}`))
	expReq.Header.Set("Content-Type", "application/json")
	expRec := httptest.NewRecorder()
	r.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusBadRequest {
		t.Fatalf("setting expire_at on admin returned %d (%s), want 400", expRec.Code, expRec.Body.String())
	}

	// CORS normalization accepts uppercase host and default :443 port in base_url.
	corsRouter := gin.New()
	corsRouter.Use(corsMiddleware("https://PANEL.EXAMPLE.COM:443", "production"))
	corsRouter.POST("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })
	corsReq := httptest.NewRequest(http.MethodPost, "/ping", nil)
	corsReq.Header.Set("Origin", "https://panel.example.com")
	corsRec := httptest.NewRecorder()
	corsRouter.ServeHTTP(corsRec, corsReq)
	if corsRec.Code != http.StatusOK {
		t.Fatalf("CORS rejected canonical browser Origin against uppercase/:443 base_url: %d", corsRec.Code)
	}
}

func TestDisconnectAndWaitRespectsContextWhileStateLocked(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "lock-node", AgentToken: "lock-token"}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	hub := NewHub(db)
	_ = hub.register(srv.ID, "203.0.113.10", nil)
	// Simulate an in-flight handleEvent holding the per-server state lock while
	// the read pump has not exited yet.
	unlock := hub.state.lock(srv.ID)
	defer unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	err := hub.DisconnectAndWait(ctx, srv.ID)
	if err == nil {
		t.Fatal("expected context deadline exceeded while read pump holds state lock")
	}
}

func TestV2RateOnlyEvtTrafficSkipsDBWrite(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "rate-node", AgentToken: "rate-token"}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	hub := NewHub(db)
	ac := hub.register(srv.ID, "203.0.113.11", nil)
	env, err := protocol.NewEnvelope(protocol.EvtTraffic, "", protocol.TrafficEvt{
		Traffic: &protocol.TrafficSnapshot{
			AccountingVersion: 2,
			UploadRate:        999,
			DownloadRate:      888,
			SampledAt:         time.Now().Unix(),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	hub.handleEvent(ac, env)

	var after model.Server
	if err := db.First(&after, srv.ID).Error; err != nil {
		t.Fatal(err)
	}
	if after.TrafficUploadRate != 0 || after.TrafficDownloadRate != 0 {
		t.Fatalf("v2 rate-only EvtTraffic unexpectedly wrote to DB: up=%d down=%d", after.TrafficUploadRate, after.TrafficDownloadRate)
	}
}
