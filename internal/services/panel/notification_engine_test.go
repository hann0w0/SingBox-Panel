package panel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/hann0w0/singbox-panel/internal/config"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

func setupEngineTest(t *testing.T, settings notificationSettings) (*App, *notificationEngine, *[]notificationMessage, *sync.Mutex) {
	t.Helper()
	db := testDB(t)
	var mu sync.Mutex
	var received []notificationMessage
	wh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m notificationMessage
		if json.Unmarshal(raw, &m) == nil {
			mu.Lock()
			received = append(received, m)
			mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(wh.Close)

	settings.Enabled = true
	settings.WebhookEnabled = true
	settings.WebhookURL = wh.URL

	app := &App{
		cfg:              config.PanelConfig{JWTSecret: "engine-test-secret-0123456789abcdef"},
		db:               db,
		notifyHTTPClient: wh.Client(),
	}
	if err := app.saveNotificationSettings(settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	engine := newNotificationEngine(app)
	return app, engine, &received, &mu
}

func TestNotificationEngineServerOfflineGraceAndRecovery(t *testing.T) {
	settings := defaultNotificationSettings()
	settings.OfflineGraceMinutes = 5
	settings.ServerOfflineEnabled = true
	settings.LatencyDownEnabled = false
	settings.TrafficAlertEnabled = false
	settings.NotifyRecovery = true

	app, engine, received, mu := setupEngineTest(t, settings)

	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	engine.startedAt = now
	engine.nowFn = func() time.Time { return now }

	lastSeen := now.Add(-1 * time.Minute)
	srv := model.Server{Name: "HK-01", Address: "1.2.3.4", AgentToken: "tok-1", Online: false, LastSeen: &lastSeen}
	neverSeen := model.Server{Name: "NEW-01", AgentToken: "tok-2", Online: false, LastSeen: nil}
	if err := app.db.Create(&srv).Error; err != nil {
		t.Fatalf("create srv: %v", err)
	}
	if err := app.db.Create(&neverSeen).Error; err != nil {
		t.Fatalf("create neverSeen: %v", err)
	}

	// Disconnect recorded at T+0
	engine.OnServerOffline(srv.ID)

	// At T+4m (still within 5m grace): no alert
	now = now.Add(4 * time.Minute)
	engine.tick(context.Background())
	mu.Lock()
	if len(*received) != 0 {
		t.Fatalf("expected 0 alerts during grace period, got %d", len(*received))
	}
	mu.Unlock()

	// At T+5m: server.offline fires once (and neverSeen is ignored)
	now = now.Add(1 * time.Minute)
	engine.tick(context.Background())
	// Another tick at T+6m: must NOT duplicate
	now = now.Add(1 * time.Minute)
	engine.tick(context.Background())

	mu.Lock()
	if len(*received) != 1 || (*received)[0].Event != "server.offline" {
		t.Fatalf("expected 1 server.offline alert, got %+v", *received)
	}
	mu.Unlock()

	// Server comes back online -> recovery notification fires
	app.db.Model(&srv).Update("online", true)
	engine.OnServerOnline(srv.ID)

	mu.Lock()
	if len(*received) != 2 || (*received)[1].Event != "server.online" {
		t.Fatalf("expected server.online recovery alert, got %+v", *received)
	}
	mu.Unlock()

	// Brief blip (< grace) cancels pending alert without notifying
	app.db.Model(&srv).Update("online", false)
	engine.OnServerOffline(srv.ID)
	now = now.Add(2 * time.Minute)
	engine.tick(context.Background())
	app.db.Model(&srv).Update("online", true)
	engine.OnServerOnline(srv.ID)
	now = now.Add(10 * time.Minute)
	engine.tick(context.Background())

	mu.Lock()
	if len(*received) != 2 {
		t.Fatalf("expected no alert for blip shorter than grace, got %+v", *received)
	}
	mu.Unlock()
}

func TestNotificationEngineLatencyUnreachableAndRecovery(t *testing.T) {
	settings := defaultNotificationSettings()
	settings.LatencyGraceMinutes = 3
	settings.ServerOfflineEnabled = false
	settings.LatencyDownEnabled = true
	settings.TrafficAlertEnabled = false
	settings.NotifyRecovery = true

	app, engine, received, mu := setupEngineTest(t, settings)

	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	engine.startedAt = now
	engine.nowFn = func() time.Time { return now }

	srv := model.Server{Name: "JP-01", AgentToken: "tok-jp", Online: true}
	if err := app.db.Create(&srv).Error; err != nil {
		t.Fatalf("create srv: %v", err)
	}
	task := model.LatencyTask{Name: "上海电信", Type: model.LatencyTypeTCP, Target: "202.96.209.133:53", IntervalSec: 60, AllServers: true, Enabled: true}
	if err := app.db.Create(&task).Error; err != nil {
		t.Fatalf("create task: %v", err)
	}

	// Probe fails at T+0
	engine.OnLatencySamples(srv.ID, []protocol.LatencySample{
		{TaskID: task.ID, LatencyMs: -1, Loss: true, SampledAt: now.Unix()},
	}, now)

	// At T+2m: still within 3m grace
	now = now.Add(2 * time.Minute)
	engine.tick(context.Background())
	mu.Lock()
	if len(*received) != 0 {
		t.Fatalf("expected 0 latency alerts during grace, got %d", len(*received))
	}
	mu.Unlock()

	// At T+3m: latency.unreachable fires
	now = now.Add(1 * time.Minute)
	engine.tick(context.Background())
	mu.Lock()
	if len(*received) != 1 || (*received)[0].Event != "latency.unreachable" {
		t.Fatalf("expected latency.unreachable, got %+v", *received)
	}
	mu.Unlock()

	// Probe succeeds -> latency.recovered fires
	now = now.Add(1 * time.Minute)
	engine.OnLatencySamples(srv.ID, []protocol.LatencySample{
		{TaskID: task.ID, LatencyMs: 28.4, Loss: false, SampledAt: now.Unix()},
	}, now)
	mu.Lock()
	if len(*received) != 2 || (*received)[1].Event != "latency.recovered" {
		t.Fatalf("expected latency.recovered, got %+v", *received)
	}
	mu.Unlock()
}

func TestNotificationEngineTrafficAlertsServerAndUser(t *testing.T) {
	settings := defaultNotificationSettings()
	settings.ServerOfflineEnabled = false
	settings.LatencyDownEnabled = false
	settings.TrafficAlertEnabled = true
	settings.TrafficThresholdPercent = 80

	app, engine, received, mu := setupEngineTest(t, settings)

	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	engine.startedAt = now
	engine.nowFn = func() time.Time { return now }

	// Server with 100 GB limit, 85 GB used
	const gb = uint64(1024 * 1024 * 1024)
	srv := model.Server{
		Name:                "SG-01",
		AgentToken:          "tok-sg",
		Online:              true,
		HostTrafficLimit:    100 * gb,
		HostTrafficResetDay: 1,
		HostTrafficCalcMode: model.TrafficCalcBoth,
	}
	if err := app.db.Create(&srv).Error; err != nil {
		t.Fatalf("create srv: %v", err)
	}
	if err := app.db.Create(&model.HostTrafficHourly{
		ServerID: srv.ID,
		Bucket:   now.Truncate(time.Hour),
		Upload:   35 * gb,
		Download: 50 * gb,
	}).Error; err != nil {
		t.Fatalf("create host traffic: %v", err)
	}

	// User with 10 GB limit, 9 GB used
	user := model.User{
		Email:           "alice@example.com",
		Role:            model.RoleUser,
		Enabled:         true,
		SubToken:        "sub-alice",
		TrafficLimit:    10 * gb,
		TrafficResetDay: 1,
		TrafficCalcMode: model.TrafficCalcBoth,
	}
	if err := app.db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := app.db.Create(&model.TrafficUserHourly{
		UserID:   user.ID,
		Bucket:   now.Truncate(time.Hour),
		Upload:   4 * gb,
		Download: 5 * gb,
	}).Error; err != nil {
		t.Fatalf("create user traffic: %v", err)
	}

	// First tick: both server and user alerts fire
	engine.tick(context.Background())
	mu.Lock()
	if len(*received) != 2 {
		t.Fatalf("expected 2 traffic alerts (server + user), got %+v", *received)
	}
	mu.Unlock()

	// Second tick & simulated restart (new engine sharing same DB): must NOT duplicate
	engine2 := newNotificationEngine(app)
	engine2.startedAt = now
	engine2.nowFn = func() time.Time { return now }
	engine2.tick(context.Background())
	mu.Lock()
	if len(*received) != 2 {
		t.Fatalf("expected persisted dedup to prevent duplicate alerts after restart, got %d", len(*received))
	}
	mu.Unlock()
}

func TestNotificationEngineRetriesAfterTransientDeliveryFailure(t *testing.T) {
	db := testDB(t)
	var mu sync.Mutex
	attempts := 0
	wh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		cur := attempts
		mu.Unlock()
		if cur == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer wh.Close()

	settings := defaultNotificationSettings()
	settings.Enabled = true
	settings.WebhookEnabled = true
	settings.WebhookURL = wh.URL
	settings.OfflineGraceMinutes = 0
	settings.LatencyDownEnabled = false
	settings.TrafficAlertEnabled = false

	app := &App{
		cfg:              config.PanelConfig{JWTSecret: "retry-test-secret-0123456789abcdef"},
		db:               db,
		notifyHTTPClient: wh.Client(),
	}
	if err := app.saveNotificationSettings(settings); err != nil {
		t.Fatal(err)
	}
	engine := newNotificationEngine(app)
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	engine.startedAt = now
	engine.nowFn = func() time.Time { return now }

	lastSeen := now.Add(-time.Minute)
	srv := model.Server{Name: "Retry-Node", AgentToken: "tok-retry", Online: false, LastSeen: &lastSeen}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	engine.OnServerOffline(srv.ID)

	// Tick 1 fails with 502 -> must NOT mark offlineAlerted.
	engine.tick(context.Background())
	// Tick 2 succeeds with 200 -> marks offlineAlerted.
	engine.tick(context.Background())
	// Tick 3 -> already alerted, must NOT send a third time.
	engine.tick(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if attempts != 2 {
		t.Fatalf("expected 2 delivery attempts (1 failed retry + 1 succeeded), got %d", attempts)
	}
}
