package panel

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

type forwardFixture struct {
	app      *App
	db       *gorm.DB
	router   *gin.Engine
	server   model.Server
	user     model.User
	inbound  model.Inbound
	outbound model.Outbound
}

func newForwardFixture(t *testing.T) *forwardFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	fixture := &forwardFixture{db: db}
	fixture.server = model.Server{Name: "entry", Address: "entry.example", AgentToken: "entry", ConfigMode: model.ConfigModeManaged}
	mustCreate(t, db, &fixture.server)
	fixture.user = model.User{Email: "alice", Role: model.RoleUser, Enabled: true, ForwardingEnabled: true, ServerIDs: []uint{fixture.server.ID}, SubToken: "alice-sub", ProxyToken: "alice-seed"}
	mustCreate(t, db, &fixture.user)
	fixture.inbound = model.Inbound{ServerID: fixture.server.ID, Tag: "entry-in", Type: model.InboundVLESS, ListenPort: 443, Enabled: true, Settings: model.JSONText(`{"multi_user":true}`)}
	mustCreate(t, db, &fixture.inbound)
	fixture.outbound = model.Outbound{OwnerUserID: fixture.user.ID, Tag: "alice-home", Type: "vless", Settings: model.JSONText(`{"server":"home.example","server_port":443,"uuid":"11111111-2222-4333-8444-555555555555"}`)}
	mustCreate(t, db, &fixture.outbound)
	fixture.app = &App{db: db, orch: NewOrchestrator(db, NewHub(db)), serverOperations: newKeyedMutex[uint]()}
	t.Cleanup(func() { waitForSubscriptionResetPush(t, fixture.app.orch) })
	fixture.router = gin.New()
	fixture.router.Use(func(context *gin.Context) { context.Set("uid", fixture.user.ID) })
	fixture.router.POST("/forwards", fixture.app.createUserForward)
	fixture.router.DELETE("/forwards/:forwardID", fixture.app.deleteUserForward)
	fixture.router.POST("/reset", fixture.app.handleResetSub)
	fixture.router.DELETE("/servers/:id", fixture.app.deleteServer)
	return fixture
}

func (fixture *forwardFixture) create(t *testing.T) model.UserForward {
	t.Helper()
	body := fmt.Sprintf(`{"inbound_server_id":%d,"inbound_tag":%q,"outbound_id":%d}`, fixture.server.ID, fixture.inbound.Tag, fixture.outbound.ID)
	response := serveJSONRequest(t, fixture.router, http.MethodPost, "/forwards", body)
	if response.Code != http.StatusOK {
		t.Fatalf("create forward: %d %s", response.Code, response.Body)
	}
	var forward model.UserForward
	if err := fixture.db.Where("user_id = ?", fixture.user.ID).First(&forward).Error; err != nil {
		t.Fatal(err)
	}
	return forward
}

func TestSubscriptionResetRotatesForwardAndAccountRoutes(t *testing.T) {
	fixture := newForwardFixture(t)
	forward := fixture.create(t)
	oldName := forwardTrafficName(&fixture.user, forward.ID)
	other := model.User{Email: "bob", SubToken: "bob", ProxyToken: "bob-seed"}
	mustCreate(t, fixture.db, &other)
	manual := model.RouteRule{ServerID: fixture.server.ID, Outbound: "direct", Enabled: true, Match: model.JSONText(`{"auth_user":["` + proxyTrafficName(&fixture.user) + `","` + proxyTrafficName(&other) + `"],"domain_suffix":["example.org"]}`)}
	mustCreate(t, fixture.db, &manual)
	response := serveJSONRequest(t, fixture.router, http.MethodPost, "/reset", "")
	if response.Code != http.StatusOK {
		t.Fatalf("reset: %d %s", response.Code, response.Body)
	}
	if err := fixture.db.First(&fixture.user, fixture.user.ID).Error; err != nil {
		t.Fatal(err)
	}
	var rules []model.RouteRule
	fixture.db.Where("server_id = ?", fixture.server.ID).Order("id").Find(&rules)
	var derivedMatch, manualMatch singbox.RuleInput
	if len(rules) != 2 || json.Unmarshal(rules[0].Match, &derivedMatch) != nil || json.Unmarshal(rules[1].Match, &manualMatch) != nil {
		t.Fatalf("rules = %+v", rules)
	}
	if derivedMatch.AuthUser[0] == oldName || derivedMatch.AuthUser[0] != forwardTrafficName(&fixture.user, forward.ID) {
		t.Fatalf("stale forward identity: %+v", derivedMatch)
	}
	if manualMatch.AuthUser[0] != proxyTrafficName(&fixture.user) || manualMatch.AuthUser[1] != proxyTrafficName(&other) || len(manualMatch.DomainSuffix) != 1 {
		t.Fatalf("account route rotation changed other matches: %+v", manualMatch)
	}
	response = serveJSONRequest(t, fixture.router, http.MethodDelete, fmt.Sprintf("/forwards/%d", forward.ID), "")
	if response.Code != http.StatusOK {
		t.Fatalf("delete after reset: %d %s", response.Code, response.Body)
	}
	var remaining int64
	fixture.db.Model(&model.RouteRule{}).Where("outbound = ?", fixture.outbound.Tag).Count(&remaining)
	if remaining != 0 {
		t.Fatalf("forward route survived deletion: %d", remaining)
	}
}

func TestForwardCreationRollsBackWhenRouteWriteFails(t *testing.T) {
	fixture := newForwardFixture(t)
	if err := fixture.db.Callback().Create().Before("gorm:create").Register("reject_forward_rule", func(tx *gorm.DB) {
		if tx.Statement.Table == "route_rules" {
			tx.AddError(errors.New("route write failed"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"inbound_tag":%q,"outbound_id":%d}`, fixture.inbound.Tag, fixture.outbound.ID)
	response := serveJSONRequest(t, fixture.router, http.MethodPost, "/forwards", body)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var count int64
	fixture.db.Model(&model.UserForward{}).Count(&count)
	if count != 0 {
		t.Fatalf("partially created forwards: %d", count)
	}
}

func TestForwardDeletionRollsBackAndCleansStaleIdentity(t *testing.T) {
	fixture := newForwardFixture(t)
	forward := fixture.create(t)
	old := fixture.user
	old.ProxyToken = "stale-seed"
	staleMatch, _ := json.Marshal(singbox.RuleInput{AuthUser: []string{forwardTrafficName(&old, forward.ID)}, Inbound: []string{fixture.inbound.Tag}})
	fixture.db.Model(&model.RouteRule{}).Where("server_id = ?", fixture.server.ID).Update("match", model.JSONText(staleMatch))
	mustCreate(t, fixture.db, &model.UserNodeOrder{UserID: fixture.user.ID, NodeType: userNodeTypeForward, NodeID: forward.ID})
	if err := fixture.db.Callback().Delete().Before("gorm:delete").Register("reject_forward_rule_delete", func(tx *gorm.DB) {
		if tx.Statement.Table == "route_rules" {
			tx.AddError(errors.New("rule delete failed"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/forwards/%d", forward.ID)
	response := serveJSONRequest(t, fixture.router, http.MethodDelete, path, "")
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("delete status=%d body=%s", response.Code, response.Body)
	}
	for _, row := range []any{&model.UserForward{}, &model.RouteRule{}, &model.UserNodeOrder{}} {
		var count int64
		fixture.db.Model(row).Count(&count)
		if count != 1 {
			t.Fatalf("failed deletion changed %T: %d", row, count)
		}
	}
	fixture.db.Callback().Delete().Remove("reject_forward_rule_delete")
	response = serveJSONRequest(t, fixture.router, http.MethodDelete, path, "")
	if response.Code != http.StatusOK {
		t.Fatalf("retry delete status=%d body=%s", response.Code, response.Body)
	}
	for _, row := range []any{&model.UserForward{}, &model.RouteRule{}, &model.UserNodeOrder{}} {
		var count int64
		fixture.db.Model(row).Count(&count)
		if count != 0 {
			t.Fatalf("deletion left %T: %d", row, count)
		}
	}
}

func TestServerDeletionCleansDerivedForwards(t *testing.T) {
	fixture := newForwardFixture(t)
	forward := fixture.create(t)
	mustCreate(t, fixture.db, &model.UserNodeOrder{UserID: fixture.user.ID, NodeType: userNodeTypeForward, NodeID: forward.ID})
	response := serveJSONRequest(t, fixture.router, http.MethodDelete, fmt.Sprintf("/servers/%d", fixture.server.ID), "")
	if response.Code != http.StatusOK {
		t.Fatalf("delete server: %d %s", response.Code, response.Body)
	}
	for _, row := range []any{&model.UserForward{}, &model.RouteRule{}, &model.UserNodeOrder{}} {
		var count int64
		fixture.db.Model(row).Count(&count)
		if count != 0 {
			t.Fatalf("server deletion left %T: %d", row, count)
		}
	}
}

func TestRawServersDoNotRestoreRemovedInboundForForwards(t *testing.T) {
	fixture := newForwardFixture(t)
	fixture.db.Model(&fixture.server).Updates(map[string]any{"config_mode": model.ConfigModeRaw, "raw_config": model.JSONText(`{"inbounds":[]}`)})
	fixture.router.GET("/inbounds", fixture.app.listUserInbounds)
	response := serveJSONRequest(t, fixture.router, http.MethodGet, "/inbounds", "")
	var listed struct {
		Inbounds []UserInboundOption `json:"inbounds"`
	}
	if json.Unmarshal(response.Body.Bytes(), &listed) != nil || len(listed.Inbounds) != 0 {
		t.Fatalf("raw inbound offered: %s", response.Body)
	}
	body := fmt.Sprintf(`{"inbound_tag":%q,"outbound_id":%d}`, fixture.inbound.Tag, fixture.outbound.ID)
	response = serveJSONRequest(t, fixture.router, http.MethodPost, "/forwards", body)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("raw forward accepted: %d %s", response.Code, response.Body)
	}
}

func TestForwardRoutesRecoverStaleNamesAndPrecedeGeneralRules(t *testing.T) {
	fixture := newForwardFixture(t)
	forward := fixture.create(t)
	fixture.db.Where("server_id = ?", fixture.server.ID).Delete(&model.RouteRule{})
	old := fixture.user
	old.ProxyToken = "previous-seed"
	match, _ := json.Marshal(singbox.RuleInput{AuthUser: []string{forwardTrafficName(&old, forward.ID)}, Inbound: []string{fixture.inbound.Tag}})
	mustCreate(t, fixture.db, &model.RouteRule{ServerID: fixture.server.ID, Outbound: fixture.outbound.Tag, Match: model.JSONText(match), Enabled: true})
	mustCreate(t, fixture.db, &model.RouteRule{ServerID: fixture.server.ID, Outbound: "direct", Match: model.JSONText(`{"inbound":["entry-in"]}`), Sort: -100, Enabled: true})
	raw, err := fixture.app.orch.BuildServerConfig(&fixture.server)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Route struct {
			Rules []struct {
				AuthUser []string `json:"auth_user"`
				Outbound string   `json:"outbound"`
			} `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	matched := false
	directSeen := false
	wantTag := privateOutboundRuntimeTag(fixture.user.ID, fixture.outbound.ID)
	for _, rule := range config.Route.Rules {
		if rule.Outbound == "direct" {
			directSeen = true
		}
		if rule.Outbound == wantTag {
			if !directSeen {
				t.Fatal("default derived forward preceded server business route")
			}
			if matched || len(rule.AuthUser) != 1 || rule.AuthUser[0] != forwardTrafficName(&fixture.user, forward.ID) {
				t.Fatalf("duplicate or stale forward: %+v", rule)
			}
			matched = true
		}
	}
	if !matched {
		t.Fatal("derived forward not rebuilt")
	}
}

func TestForwardRevocationPersistsSynchronizationRevision(t *testing.T) {
	fixture := newForwardFixture(t)
	forward := fixture.create(t)
	fixture.db.First(&fixture.server, fixture.server.ID)
	if fixture.server.ProxySyncRevision != 1 || fixture.server.ProxySyncAppliedRevision != 0 {
		t.Fatalf("offline forward create not durable: %+v", fixture.server)
	}
	response := serveJSONRequest(t, fixture.router, http.MethodDelete, fmt.Sprintf("/forwards/%d", forward.ID), "")
	if response.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", response.Code, response.Body)
	}
	fixture.db.First(&fixture.server, fixture.server.ID)
	if fixture.server.ProxySyncRevision != 2 || fixture.server.ProxySyncAppliedRevision != 0 {
		t.Fatalf("offline revocation not durable: %+v", fixture.server)
	}
	var scheduled []uint
	reconciler := NewReconciler(fixture.db, func(ids []uint) { scheduled = append(scheduled, ids...) })
	reconciler.tick()
	if len(scheduled) != 1 || scheduled[0] != fixture.server.ID {
		t.Fatalf("revocation not retried after restart: %v", scheduled)
	}
}

func TestDerivedRulesAreManagedThroughForwardEndpoints(t *testing.T) {
	fixture := newForwardFixture(t)
	fixture.create(t)
	var derived model.RouteRule
	fixture.db.Where("outbound = ?", fixture.outbound.Tag).First(&derived)
	fixture.router.GET("/servers/:id/rules", fixture.app.listRules)
	fixture.router.PUT("/servers/:id/rules/:ruleID", fixture.app.updateRule)
	fixture.router.DELETE("/servers/:id/rules/:ruleID", fixture.app.deleteRule)
	fixture.router.PUT("/servers/:id/order", fixture.app.reorderRules)
	base := fmt.Sprintf("/servers/%d/rules", fixture.server.ID)
	response := serveJSONRequest(t, fixture.router, http.MethodGet, base, "")
	var listed struct {
		Rules []model.RouteRule `json:"rules"`
	}
	if json.Unmarshal(response.Body.Bytes(), &listed) != nil || len(listed.Rules) != 0 {
		t.Fatalf("derived rules offered for editing: %s", response.Body)
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		response = serveJSONRequest(t, fixture.router, method, fmt.Sprintf("%s/%d", base, derived.ID), `{"enabled":false}`)
		if response.Code != http.StatusConflict {
			t.Fatalf("generic mutation accepted: %d %s", response.Code, response.Body)
		}
	}
	response = serveJSONRequest(t, fixture.router, http.MethodPut, fmt.Sprintf("/servers/%d/order", fixture.server.ID), `{"order":[]}`)
	if response.Code != http.StatusOK {
		t.Fatalf("derived rows prevented ordinary reorder: %d %s", response.Code, response.Body)
	}
}

func TestAdminBlockAndSniffRulesPrecedeDerivedForwards(t *testing.T) {
	fixture := newForwardFixture(t)
	fixture.create(t)
	mustCreate(t, fixture.db, &model.RouteRule{
		ServerID: fixture.server.ID, Outbound: "sniff", Match: model.JSONText(`{"action":"sniff","inbound":["entry-in"]}`), Sort: 10, Enabled: true,
	})
	mustCreate(t, fixture.db, &model.RouteRule{
		ServerID: fixture.server.ID, Outbound: "block", Match: model.JSONText(`{"action":"reject","ip_is_private":true}`), Sort: 20, Enabled: true,
	})
	mustCreate(t, fixture.db, &model.RouteRule{
		ServerID: fixture.server.ID, Outbound: "direct", Match: model.JSONText(`{"inbound":["entry-in"]}`), Sort: 30, Enabled: true,
	})
	raw, err := fixture.app.orch.BuildServerConfig(&fixture.server)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Route struct {
			Rules []struct {
				Action   string `json:"action"`
				Outbound string `json:"outbound"`
			} `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	sniffIdx, rejectIdx, forwardIdx, directIdx := -1, -1, -1, -1
	wantTag := privateOutboundRuntimeTag(fixture.user.ID, fixture.outbound.ID)
	for i, rule := range parsed.Route.Rules {
		switch {
		case rule.Action == "sniff" && sniffIdx < 0:
			sniffIdx = i
		case rule.Action == "reject" && rejectIdx < 0:
			rejectIdx = i
		case rule.Outbound == wantTag && forwardIdx < 0:
			forwardIdx = i
		case rule.Outbound == "direct" && directIdx < 0:
			directIdx = i
		}
	}
	if sniffIdx < 0 || rejectIdx < 0 || forwardIdx < 0 || directIdx < 0 {
		t.Fatalf("missing expected route rules: %+v", parsed.Route.Rules)
	}
	// Default forward inherits server business routes (runs after sniff, reject, and direct).
	if !(sniffIdx < directIdx && rejectIdx < directIdx && directIdx < forwardIdx) {
		t.Fatalf("unexpected default rule order: sniff=%d reject=%d direct=%d forward=%d", sniffIdx, rejectIdx, directIdx, forwardIdx)
	}

	// Opt-in BypassServerRoutes=true places forward after sniff/reject and before business routes.
	if err := fixture.db.Model(&model.UserForward{}).Where("user_id = ?", fixture.user.ID).Update("bypass_server_routes", true).Error; err != nil {
		t.Fatal(err)
	}
	bypassRaw, err := fixture.app.orch.BuildServerConfig(&fixture.server)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(bypassRaw, &parsed); err != nil {
		t.Fatal(err)
	}
	sniffIdx, rejectIdx, forwardIdx, directIdx = -1, -1, -1, -1
	for i, rule := range parsed.Route.Rules {
		switch {
		case rule.Action == "sniff" && sniffIdx < 0:
			sniffIdx = i
		case rule.Action == "reject" && rejectIdx < 0:
			rejectIdx = i
		case rule.Outbound == wantTag && forwardIdx < 0:
			forwardIdx = i
		case rule.Outbound == "direct" && directIdx < 0:
			directIdx = i
		}
	}
	if !(sniffIdx < forwardIdx && rejectIdx < forwardIdx && forwardIdx < directIdx) {
		t.Fatalf("unexpected bypass rule order: sniff=%d reject=%d forward=%d direct=%d", sniffIdx, rejectIdx, forwardIdx, directIdx)
	}
}

func TestAccessRevocationCleansForwardsAndUserDeleteCleansRouteIdentities(t *testing.T) {
	fixture := newForwardFixture(t)
	fixture.create(t)
	fixture.router.PUT("/users/:id/access", fixture.app.updateUserAccess)
	fixture.router.DELETE("/users/:id/outbounds/:outboundID", fixture.app.deleteAdminUserOutbound)
	fixture.router.DELETE("/users/:id", fixture.app.deleteUser)

	response := serveJSONRequest(t, fixture.router, http.MethodPut, fmt.Sprintf("/users/%d/access", fixture.user.ID), `{"server_ids":[],"inbound_ids":[],"custom_node_ids":[]}`)
	if response.Code != http.StatusOK {
		t.Fatalf("updateUserAccess: %d %s", response.Code, response.Body)
	}
	var forwardCount int64
	fixture.db.Model(&model.UserForward{}).Where("user_id = ?", fixture.user.ID).Count(&forwardCount)
	if forwardCount != 0 {
		t.Fatalf("expected forward to be cleaned on access revocation, got %d", forwardCount)
	}
	response = serveJSONRequest(t, fixture.router, http.MethodDelete, fmt.Sprintf("/users/%d/outbounds/%d", fixture.user.ID, fixture.outbound.ID), "")
	if response.Code != http.StatusOK {
		t.Fatalf("deleteAdminUserOutbound after access revocation: %d %s", response.Code, response.Body)
	}

	other := model.User{Email: "bob", Role: model.RoleUser, Enabled: true, SubToken: "bob-sub", ProxyToken: "bob-seed"}
	mustCreate(t, fixture.db, &other)
	exclusiveRule := model.RouteRule{
		ServerID: fixture.server.ID, Outbound: "direct", Enabled: true,
		Match: model.JSONText(`{"auth_user":["` + proxyTrafficName(&fixture.user) + `"],"domain_suffix":["only-alice.example"]}`),
	}
	sharedRule := model.RouteRule{
		ServerID: fixture.server.ID, Outbound: "direct", Enabled: true,
		Match: model.JSONText(`{"auth_user":["` + proxyTrafficName(&fixture.user) + `","` + proxyTrafficName(&other) + `"],"domain_suffix":["shared.example"]}`),
	}
	mustCreate(t, fixture.db, &exclusiveRule)
	mustCreate(t, fixture.db, &sharedRule)

	response = serveJSONRequest(t, fixture.router, http.MethodDelete, fmt.Sprintf("/users/%d", fixture.user.ID), "")
	if response.Code != http.StatusOK {
		t.Fatalf("deleteUser: %d %s", response.Code, response.Body)
	}
	var count int64
	fixture.db.Model(&model.RouteRule{}).Where("id = ?", exclusiveRule.ID).Count(&count)
	if count != 0 {
		t.Fatalf("exclusive user route survived account deletion")
	}
	var shared model.RouteRule
	if err := fixture.db.First(&shared, sharedRule.ID).Error; err != nil {
		t.Fatalf("shared rule disappeared: %v", err)
	}
	var match singbox.RuleInput
	if json.Unmarshal(shared.Match, &match) != nil || len(match.AuthUser) != 1 || match.AuthUser[0] != proxyTrafficName(&other) {
		t.Fatalf("shared rule not cleaned: %s", shared.Match)
	}
}
