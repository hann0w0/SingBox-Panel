package panel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/hann0w0/singbox-panel/internal/config"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

func attachMockApplyAgent(t *testing.T, hub *Hub, serverID uint) (applyCh <-chan struct{}, cleanup func()) {
	t.Helper()
	ch := make(chan struct{}, 8)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			var env protocol.Envelope
			if err := c.ReadJSON(&env); err != nil {
				return
			}
			if env.Type == protocol.CmdApplyConfig {
				select {
				case ch <- struct{}{}:
				default:
				}
				res, _ := protocol.NewEnvelope(protocol.EvtCommandResult, env.ID, protocol.CommandResultEvt{
					ID: env.ID, OK: true,
				})
				_ = c.WriteJSON(res)
			}
		}
	}))
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http")
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		ts.Close()
		t.Fatal(err)
	}
	ac := hub.registerWithEvent(serverID, "", wsConn, &protocol.RegisterEvt{
		AgentVersion:   "1.0.20",
		SingboxVersion: "1.12.0",
	})
	go ac.serve()
	return ch, func() {
		ac.close()
		<-ac.stopped
		ts.Close()
	}
}

func TestReconnectAndCapabilitySyncRespectStagedEdits(t *testing.T) {
	t.Run("AfterRegister skips dirty staged config without pending credential sync", func(t *testing.T) {
		db := testDB(t)
		app := NewApp(config.PanelConfig{JWTSecret: "a1b2c3d4e5f60718293a4b5c6d7e8f90"}, db)
		srv := model.Server{
			Name:                     "staged-node",
			AgentToken:               "tok-staged-1",
			ConfigMode:               model.ConfigModeManaged,
			ConfigInitialized:        true,
			ConfigRevision:           4,
			ConfigAppliedRevision:    3,
			ProxySyncRevision:        2,
			ProxySyncAppliedRevision: 2,
		}
		if err := db.Create(&srv).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&model.Inbound{
			ServerID: srv.ID, Tag: "socks-in", Type: model.InboundSocks, ListenPort: 1080, Enabled: true,
		}).Error; err != nil {
			t.Fatal(err)
		}

		applyCh, cleanup := attachMockApplyAgent(t, app.hub, srv.ID)
		defer cleanup()

		select {
		case <-applyCh:
			t.Fatal("AfterRegister pushed unapplied staged config when no credential sync was pending")
		case <-time.After(250 * time.Millisecond):
		}

		var got model.Server
		if err := db.First(&got, srv.ID).Error; err != nil {
			t.Fatal(err)
		}
		if got.ConfigAppliedRevision != 3 || got.ConfigRevision != 4 {
			t.Fatalf("staged revisions mutated unexpectedly: revision=%d applied=%d", got.ConfigRevision, got.ConfigAppliedRevision)
		}
	})

	t.Run("AfterStatsCapabilityChange skips dirty staged config without pending credential sync", func(t *testing.T) {
		db := testDB(t)
		app := NewApp(config.PanelConfig{JWTSecret: "a1b2c3d4e5f60718293a4b5c6d7e8f90"}, db)
		srv := model.Server{
			Name:                     "staged-cap-node",
			AgentToken:               "tok-staged-2",
			ConfigMode:               model.ConfigModeManaged,
			ConfigInitialized:        true,
			ConfigRevision:           2,
			ConfigAppliedRevision:    1,
			ProxySyncRevision:        0,
			ProxySyncAppliedRevision: 0,
		}
		if err := db.Create(&srv).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&model.Inbound{
			ServerID: srv.ID, Tag: "socks-in", Type: model.InboundSocks, ListenPort: 1080, Enabled: true,
		}).Error; err != nil {
			t.Fatal(err)
		}

		applyCh, cleanup := attachMockApplyAgent(t, app.hub, srv.ID)
		defer cleanup()

		// Trigger capability change callback explicitly.
		app.hub.AfterStatsCapabilityChange(srv.ID)
		select {
		case <-applyCh:
			t.Fatal("AfterStatsCapabilityChange pushed unapplied staged config when no credential sync was pending")
		case <-time.After(250 * time.Millisecond):
		}
	})

	t.Run("AfterRegister pushes when pending credential sync exists even with staged edits", func(t *testing.T) {
		db := testDB(t)
		app := NewApp(config.PanelConfig{JWTSecret: "a1b2c3d4e5f60718293a4b5c6d7e8f90"}, db)
		srv := model.Server{
			Name:                     "cred-sync-node",
			AgentToken:               "tok-cred-sync-3",
			ConfigMode:               model.ConfigModeManaged,
			ConfigInitialized:        true,
			ConfigRevision:           5,
			ConfigAppliedRevision:    4,
			ProxySyncRevision:        3,
			ProxySyncAppliedRevision: 2,
		}
		if err := db.Create(&srv).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&model.Inbound{
			ServerID: srv.ID, Tag: "socks-in", Type: model.InboundSocks, ListenPort: 1080, Enabled: true,
		}).Error; err != nil {
			t.Fatal(err)
		}

		applyCh, cleanup := attachMockApplyAgent(t, app.hub, srv.ID)
		defer cleanup()

		select {
		case <-applyCh:
		case <-time.After(3 * time.Second):
			t.Fatal("expected CmdApplyConfig on reconnect when credential sync is pending")
		}

		deadline := time.Now().Add(2 * time.Second)
		for {
			var got model.Server
			if err := db.First(&got, srv.ID).Error; err != nil {
				t.Fatal(err)
			}
			if got.ProxySyncAppliedRevision == 3 && got.ConfigAppliedRevision == 5 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected revisions settled (proxy=3, config=5), got proxy=%d config=%d",
					got.ProxySyncAppliedRevision, got.ConfigAppliedRevision)
			}
			time.Sleep(20 * time.Millisecond)
		}
	})

	t.Run("AfterRegister pushes clean managed config normally", func(t *testing.T) {
		db := testDB(t)
		app := NewApp(config.PanelConfig{JWTSecret: "a1b2c3d4e5f60718293a4b5c6d7e8f90"}, db)
		srv := model.Server{
			Name:                     "clean-node",
			AgentToken:               "tok-clean-4",
			ConfigMode:               model.ConfigModeManaged,
			ConfigInitialized:        true,
			ConfigRevision:           2,
			ConfigAppliedRevision:    2,
			ProxySyncRevision:        1,
			ProxySyncAppliedRevision: 1,
		}
		if err := db.Create(&srv).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&model.Inbound{
			ServerID: srv.ID, Tag: "socks-in", Type: model.InboundSocks, ListenPort: 1080, Enabled: true,
		}).Error; err != nil {
			t.Fatal(err)
		}

		applyCh, cleanup := attachMockApplyAgent(t, app.hub, srv.ID)
		defer cleanup()

		select {
		case <-applyCh:
		case <-time.After(3 * time.Second):
			t.Fatal("expected CmdApplyConfig on reconnect for clean managed server")
		}
	})

	t.Run("PushConfigOnReconnect settles unmanaged pending credential sync without pushing", func(t *testing.T) {
		db := testDB(t)
		hub := NewHub(db)
		orch := NewOrchestrator(db, hub)
		srv := model.Server{
			Name:                     "unmanaged-node",
			AgentToken:               "tok-unmanaged-5",
			ProxySyncRevision:        4,
			ProxySyncAppliedRevision: 1,
		}
		if err := db.Create(&srv).Error; err != nil {
			t.Fatal(err)
		}

		orch.PushConfigOnReconnect(srv.ID)

		var got model.Server
		if err := db.First(&got, srv.ID).Error; err != nil {
			t.Fatal(err)
		}
		if got.ProxySyncAppliedRevision != 4 || got.ProxySyncFailed {
			t.Fatalf("unmanaged ProxySyncAppliedRevision=%d failed=%v; want 4, false",
				got.ProxySyncAppliedRevision, got.ProxySyncFailed)
		}
	})

	t.Run("locked reconnect push re-checks staged edits before sending", func(t *testing.T) {
		db := testDB(t)
		hub := NewHub(db)
		orch := NewOrchestrator(db, hub)
		srv := model.Server{
			Name:                  "raced-staged-node",
			AgentToken:            "tok-raced-6",
			ConfigMode:            model.ConfigModeManaged,
			ConfigInitialized:     true,
			ConfigRevision:        2,
			ConfigAppliedRevision: 1,
		}
		if err := db.Create(&srv).Error; err != nil {
			t.Fatal(err)
		}
		applyCh, cleanup := attachMockApplyAgent(t, hub, srv.ID)
		defer cleanup()

		if err := orch.pushConfigWithPolicyWithTimeout(context.Background(), srv.ID, 5*time.Second, true); err != nil {
			t.Fatalf("pushConfigWithPolicyWithTimeout returned error: %v", err)
		}
		select {
		case <-applyCh:
			t.Fatal("locked reconnect push sent CmdApplyConfig despite unapplied staged edits")
		case <-time.After(150 * time.Millisecond):
		}
	})
}
