package panel

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

func TestUserOutboundImportRejectsUnsafeTargets(t *testing.T) {
	fixture := newForwardFixture(t)
	fixture.router.POST("/import", fixture.app.importUserOutbound)
	for _, host := range []string{
		"127.0.0.1", "0.0.0.0", "localhost", "10.0.0.1", "169.254.169.254", "100.100.100.200",
		"[::1]", "[fd00:ec2::254]", "0x7f000001", "0177.0.0.1", "2130706433", "127.1",
	} {
		t.Run(host, func(t *testing.T) {
			body := fmt.Sprintf(`{"uri":"vless://11111111-2222-4333-8444-555555555555@%s:9090#unsafe"}`, host)
			response := serveJSONRequest(t, fixture.router, http.MethodPost, "/import", body)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("unsafe outbound accepted: %d %s", response.Code, response.Body)
			}
		})
	}
	var count int64
	fixture.db.Model(&model.Outbound{}).Count(&count)
	if count != 1 {
		t.Fatalf("unsafe imports persisted %d rows", count-1)
	}
}

func TestPrivateOutboundRejectsPrivateDNSAndRollsBackFailedForwardApply(t *testing.T) {
	prevLookup := lookupPrivateOutboundIPAddrs
	lookupPrivateOutboundIPAddrs = func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host == "rebind.example" {
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		}
		return prevLookup(context.Background(), host)
	}
	t.Cleanup(func() { lookupPrivateOutboundIPAddrs = prevLookup })

	fixture := newForwardFixture(t)
	fixture.router.POST("/import", fixture.app.importUserOutbound)
	fixture.router.POST("/outbounds", fixture.app.createUserOutbound)

	resp := serveJSONRequest(t, fixture.router, http.MethodPost, "/import", `{"uri":"vless://11111111-2222-4333-8444-555555555555@rebind.example:443#rebind"}`)
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("expected private-DNS domain to be rejected, got %d %s", resp.Code, resp.Body.String())
	}

	// Bracketed IPv6 in manual outbound is normalized to unbracketed host.
	v6Resp := serveJSONRequest(t, fixture.router, http.MethodPost, "/outbounds", `{"tag":"v6-exit","type":"vless","settings":{"server":"[2001:4860:4860::8888]","server_port":443,"uuid":"11111111-2222-4333-8444-555555555555"}}`)
	if v6Resp.Code != http.StatusOK {
		t.Fatalf("create IPv6 outbound: %d %s", v6Resp.Code, v6Resp.Body.String())
	}
	var v6Row model.Outbound
	if err := fixture.db.Where("tag = ?", "v6-exit").First(&v6Row).Error; err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(v6Row.Settings), "[2001:4860:4860::8888]") {
		t.Fatalf("IPv6 brackets were not stripped from stored settings: %s", v6Row.Settings)
	}

	// Connect an online Agent that rejects the apply command (e.g. restricted outbound validation failed on node).
	hub := NewHub(fixture.db)
	fixture.app.hub = hub
	fixture.app.orch = NewOrchestrator(fixture.db, hub)
	conn := &agentConn{
		serverID: fixture.server.ID,
		send:     make(chan protocol.Envelope, 4),
		done:     make(chan struct{}),
		pending:  make(map[string]chan protocol.CommandResultEvt),
	}
	hub.conns[fixture.server.ID] = conn
	t.Cleanup(func() { close(conn.done) })
	go func() {
		first := true
		for {
			select {
			case <-conn.done:
				return
			case env := <-conn.send:
				conn.mu.Lock()
				ch := conn.pending[env.ID]
				conn.mu.Unlock()
				if first {
					first = false
					ch <- protocol.CommandResultEvt{ID: env.ID, OK: false, Error: "restricted outbound rejected by agent"}
				} else {
					ch <- protocol.CommandResultEvt{ID: env.ID, OK: true}
				}
			}
		}
	}()

	forwardBody := fmt.Sprintf(`{"inbound_server_id":%d,"inbound_tag":%q,"outbound_id":%d}`, fixture.server.ID, fixture.inbound.Tag, fixture.outbound.ID)
	forwardResp := serveJSONRequest(t, fixture.router, http.MethodPost, "/forwards", forwardBody)
	if forwardResp.Code != http.StatusBadGateway {
		t.Fatalf("expected failed online apply to return 502 and roll back, got %d %s", forwardResp.Code, forwardResp.Body.String())
	}
	var forwardCount, ruleCount int64
	fixture.db.Model(&model.UserForward{}).Where("user_id = ?", fixture.user.ID).Count(&forwardCount)
	fixture.db.Model(&model.RouteRule{}).Where("server_id = ?", fixture.server.ID).Count(&ruleCount)
	if forwardCount != 0 || ruleCount != 0 {
		t.Fatalf("failed forward was not rolled back: forwards=%d rules=%d", forwardCount, ruleCount)
	}
}

func TestOverlayOutboundTagAvoidedAndIPv6Normalized(t *testing.T) {
	fixture := newForwardFixture(t)
	fixture.router.POST("/preview", fixture.app.previewUserOutbound)

	rawWithOverlay := []byte(`{
		"inbounds": [{"type":"vless","tag":"entry-in","listen":"::","listen_port":443,"users":[{"name":"u","uuid":"11111111-2222-4333-8444-555555555555"}]}],
		"outbounds": [
			{"type":"direct","tag":"direct"},
			{"type":"wireguard","tag":"wg-overlay","local_address":["10.0.0.2/32"],"private_key":"k","peers":[{"server":"1.1.1.1","server_port":51820,"public_key":"p"}]}
		]
	}`)
	parsedCfg, err := singbox.ParseServerConfig(rawWithOverlay)
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.app.applyImport(&fixture.server, parsedCfg, rawWithOverlay); err != nil {
		t.Fatal(err)
	}

	adminTag, err := fixture.app.availableOutboundTag(fixture.server.ID, "wg-overlay")
	if err != nil || adminTag != "wg-overlay-2" {
		t.Fatalf("availableOutboundTag = %q, err = %v; want wg-overlay-2", adminTag, err)
	}
	privTag, err := availablePrivateOutboundTag(fixture.db, "wg-overlay")
	if err != nil || privTag != "wg-overlay-2" {
		t.Fatalf("availablePrivateOutboundTag = %q, err = %v; want wg-overlay-2", privTag, err)
	}

	// Private exits are projected into an isolated runtime tag (ufwd_u<uid>_o<oid>),
	// so even a private exit whose display tag matches an overlay outbound tag compiles cleanly.
	if err := fixture.db.Model(&fixture.inbound).Update("settings", model.JSONText(`{"multi_user":true}`)).Error; err != nil {
		t.Fatal(err)
	}
	colliding := model.Outbound{
		OwnerUserID: fixture.user.ID,
		Tag:         "wg-overlay",
		Type:        "vless",
		Settings:    model.JSONText(`{"server":"home.example","server_port":443,"uuid":"11111111-2222-4333-8444-555555555555"}`),
	}
	mustCreate(t, fixture.db, &colliding)
	forwardBody := fmt.Sprintf(`{"inbound_server_id":%d,"inbound_tag":%q,"outbound_id":%d}`, fixture.server.ID, fixture.inbound.Tag, colliding.ID)
	forwardResp := serveJSONRequest(t, fixture.router, http.MethodPost, "/forwards", forwardBody)
	if forwardResp.Code != http.StatusOK {
		t.Fatalf("expected 200 with isolated runtime tag despite matching overlay tag, got %d %s", forwardResp.Code, forwardResp.Body.String())
	}

	reqNode := customNodeReq{Name: "v6-custom", Protocol: "trojan", Address: "[2001:4860:4860::8844]", Port: 443, Params: json.RawMessage(`{"password":"secret","sni":"example.com"}`)}
	if _, err := validateCustomNode(&reqNode); err != nil {
		t.Fatalf("validateCustomNode IPv6: %v", err)
	}
	if reqNode.Address != "2001:4860:4860::8844" {
		t.Fatalf("validateCustomNode did not strip IPv6 brackets: %q", reqNode.Address)
	}
	cmd := outboundTestCommand("vless", outboundStoredSettings{Server: "[2001:4860:4860::8888]", ServerPort: 443})
	if cmd.Host != "2001:4860:4860::8888" {
		t.Fatalf("outboundTestCommand Host = %q", cmd.Host)
	}
}

func TestUserOutboundConcurrentImportsAllocateDistinctTags(t *testing.T) {
	fixture := newForwardFixture(t)
	fixture.router.POST("/import", fixture.app.importUserOutbound)
	responses := make(chan int, 2)
	for range 2 {
		go func() {
			response := serveJSONRequest(t, fixture.router, http.MethodPost, "/import", `{"uri":"vless://11111111-2222-4333-8444-555555555555@exit.example:443#same"}`)
			responses <- response.Code
		}()
	}
	for range 2 {
		if status := <-responses; status != http.StatusOK {
			t.Fatalf("import status=%d", status)
		}
	}
	var rows []model.Outbound
	fixture.db.Where("tag LIKE ?", "same%").Order("tag").Find(&rows)
	if len(rows) != 2 || rows[0].Tag == rows[1].Tag {
		t.Fatalf("tags collide: %+v", rows)
	}
}

func TestValidatePrivateOutboundRunsOutsideGlobalAndServerLocks(t *testing.T) {
	fixture := newForwardFixture(t)
	fixture.router.POST("/admin/users/:id/outbounds", fixture.app.createAdminUserOutbound)

	var checked int32
	prevLookup := lookupPrivateOutboundIPAddrs
	lookupPrivateOutboundIPAddrs = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		atomic.AddInt32(&checked, 1)
		if !fixture.app.userAccessMu.TryLock() {
			t.Errorf("userAccessMu was held during DNS validation for %s", host)
		} else {
			fixture.app.userAccessMu.Unlock()
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Errorf("expected DNS validation context to carry a deadline for %s", host)
		}
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}
	t.Cleanup(func() { lookupPrivateOutboundIPAddrs = prevLookup })

	// 1. createAdminUserOutbound must validate outside userAccessMu.
	adminResp := serveJSONRequest(t, fixture.router, http.MethodPost, fmt.Sprintf("/admin/users/%d/outbounds", fixture.user.ID),
		`{"tag":"admin-priv","type":"vless","settings":{"server":"public.example.org","server_port":443,"uuid":"11111111-2222-4333-8444-555555555555"}}`)
	if adminResp.Code != http.StatusOK {
		t.Fatalf("createAdminUserOutbound: %d %s", adminResp.Code, adminResp.Body.String())
	}

	// 2. createUserForward must validate outside userAccessMu and server operation lock.
	// Hold the server lock briefly while verifying validation runs before acquiring it:
	// we check userAccessMu.TryLock inside the lookup callback, and also verify the server
	// lock is not held yet by acquiring it cleanly inside lookup.
	lookupPrivateOutboundIPAddrs = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		atomic.AddInt32(&checked, 1)
		if !fixture.app.userAccessMu.TryLock() {
			t.Errorf("userAccessMu was held during createUserForward DNS validation")
		} else {
			fixture.app.userAccessMu.Unlock()
		}
		unlock := fixture.app.lockServerOperation(fixture.server.ID)
		unlock()
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}
	forwardBody := fmt.Sprintf(`{"inbound_server_id":%d,"inbound_tag":%q,"outbound_id":%d}`, fixture.server.ID, fixture.inbound.Tag, fixture.outbound.ID)
	forwardResp := serveJSONRequest(t, fixture.router, http.MethodPost, "/forwards", forwardBody)
	if forwardResp.Code != http.StatusOK {
		t.Fatalf("createUserForward: %d %s", forwardResp.Code, forwardResp.Body.String())
	}
	if atomic.LoadInt32(&checked) < 2 {
		t.Fatalf("expected DNS lookup callback to run for both handlers, ran %d times", checked)
	}
}

func TestUserOutboundImportDeduplicatesDNSAndRateLimits(t *testing.T) {
	fixture := newForwardFixture(t)
	fixture.router.POST("/import", fixture.app.importUserOutbound)

	var lookups int32
	prevLookup := lookupPrivateOutboundIPAddrs
	lookupPrivateOutboundIPAddrs = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		atomic.AddInt32(&lookups, 1)
		if host == "private.example" {
			return []net.IPAddr{{IP: net.ParseIP("10.0.0.1")}}, nil
		}
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}
	t.Cleanup(func() { lookupPrivateOutboundIPAddrs = prevLookup })

	validator := newPrivateOutboundHostValidator()
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if validator.forbidden(ctx, "shared-host.example") {
			t.Fatalf("public host unexpectedly rejected on iteration %d", i)
		}
	}
	if got := atomic.LoadInt32(&lookups); got != 1 {
		t.Fatalf("expected 1 deduplicated DNS lookup for 5 repeated public hosts, got %d", got)
	}
	for i := 0; i < 3; i++ {
		if !validator.forbidden(ctx, "private.example") {
			t.Fatalf("private host unexpectedly accepted on iteration %d", i)
		}
	}
	if got := atomic.LoadInt32(&lookups); got != 2 {
		t.Fatalf("expected 2 total DNS lookups after deduplicating private host, got %d", got)
	}

	// Expired context must not block or invoke DNS lookup.
	expiredCtx, cancel := context.WithCancel(context.Background())
	cancel()
	before := atomic.LoadInt32(&lookups)
	if !validator.forbidden(expiredCtx, "never-looked-up.example") {
		t.Fatal("expired context accepted unresolved host")
	}
	if atomic.LoadInt32(&lookups) != before {
		t.Fatal("expired context should not invoke DNS lookup")
	}

	// HTTP endpoint rate limit: burst attempts allowed, burst+1 returns 429 with Retry-After.
	for i := 0; i < userOutboundImportBurst; i++ {
		resp := serveJSONRequest(t, fixture.router, http.MethodPost, "/import",
			fmt.Sprintf(`{"uri":"vless://11111111-2222-4333-8444-555555555555@127.0.0.1:443#rl-%d"}`, i))
		if resp.Code != http.StatusBadRequest {
			t.Fatalf("attempt %d: expected 400 before rate limit, got %d %s", i+1, resp.Code, resp.Body.String())
		}
	}
	throttled := serveJSONRequest(t, fixture.router, http.MethodPost, "/import",
		`{"uri":"vless://11111111-2222-4333-8444-555555555555@127.0.0.1:443#rl-over"}`)
	if throttled.Code != http.StatusTooManyRequests || throttled.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After after burst, got %d headers=%v body=%s", throttled.Code, throttled.Header(), throttled.Body.String())
	}

	lookupPrivateOutboundIPAddrs = resolvePrivateOutboundHost
	if !forbiddenPrivateOutboundHostContext(context.Background(), "landing.example.com") {
		t.Fatal("unresolved destination accepted")
	}
}

func TestCreateUserForwardChecksPermissionBeforeManagedModeAndRedactsApplyError(t *testing.T) {
	fixture := newForwardFixture(t)

	// Switch the entry server to raw mode. A user without forwarding permission
	// or without access to the inbound must receive 403 BEFORE requireManagedMode
	// (which would return 409) and before acquiring the server operation lock.
	if err := fixture.db.Model(&model.Server{}).Where("id = ?", fixture.server.ID).Update("config_mode", model.ConfigModeRaw).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Model(&model.User{}).Where("id = ?", fixture.user.ID).Update("forwarding_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"inbound_server_id":%d,"inbound_tag":%q,"outbound_id":%d}`, fixture.server.ID, fixture.inbound.Tag, fixture.outbound.ID)

	resp := serveJSONRequest(t, fixture.router, http.MethodPost, "/forwards", body)
	if resp.Code != http.StatusForbidden {
		t.Fatalf("expected 403 before requireManagedMode when forwarding disabled, got %d %s", resp.Code, resp.Body.String())
	}

	// Enable forwarding, but restrict InboundIDs to an unrelated inbound ID so HasInbound is false.
	if err := fixture.db.Model(&model.User{}).Where("id = ?", fixture.user.ID).Updates(map[string]any{
		"forwarding_enabled": true,
		"inbound_ids":        fmt.Sprintf("[%d]", fixture.inbound.ID+999),
	}).Error; err != nil {
		t.Fatal(err)
	}
	resp = serveJSONRequest(t, fixture.router, http.MethodPost, "/forwards", body)
	if resp.Code != http.StatusForbidden {
		t.Fatalf("expected 403 before requireManagedMode when inbound not permitted, got %d %s", resp.Code, resp.Body.String())
	}

	// Restore managed mode and full inbound access, then simulate an agent error
	// with sensitive internal text and confirm normal users do not receive raw apply_error.
	if err := fixture.db.Model(&model.Server{}).Where("id = ?", fixture.server.ID).Update("config_mode", model.ConfigModeManaged).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Model(&model.User{}).Where("id = ?", fixture.user.ID).Update("inbound_ids", "[]").Error; err != nil {
		t.Fatal(err)
	}
	hub := NewHub(fixture.db)
	fixture.app.hub = hub
	fixture.app.orch = NewOrchestrator(fixture.db, hub)
	conn := &agentConn{
		serverID: fixture.server.ID,
		send:     make(chan protocol.Envelope, 4),
		done:     make(chan struct{}),
		pending:  make(map[string]chan protocol.CommandResultEvt),
	}
	hub.conns[fixture.server.ID] = conn
	t.Cleanup(func() { close(conn.done) })
	go func() {
		first := true
		for {
			select {
			case <-conn.done:
				return
			case env := <-conn.send:
				conn.mu.Lock()
				ch := conn.pending[env.ID]
				conn.mu.Unlock()
				if first {
					first = false
					ch <- protocol.CommandResultEvt{ID: env.ID, OK: false, Error: "internal-secret-path:/etc/sing-box/config.json"}
				} else {
					ch <- protocol.CommandResultEvt{ID: env.ID, OK: true}
				}
			}
		}
	}()

	failResp := serveJSONRequest(t, fixture.router, http.MethodPost, "/forwards", body)
	if failResp.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on failed forward apply, got %d %s", failResp.Code, failResp.Body.String())
	}
	if strings.Contains(failResp.Body.String(), "internal-secret-path") || strings.Contains(failResp.Body.String(), `"apply_error"`) {
		t.Fatalf("raw apply_error leaked to normal user: %s", failResp.Body.String())
	}
}

// Documentation names in the test suite stand for public upstreams. Keep
// fixtures independent of DNS while exercising real address validation.
func init() {
	lookupPrivateOutboundIPAddrs = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		if isDocumentationDomain(host) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		}
		return resolvePrivateOutboundHost(ctx, host)
	}
}
