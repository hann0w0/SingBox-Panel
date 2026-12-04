package panel

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func TestReorderInbounds(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "srv-a", AgentToken: "tok-a", ConfigRevision: 3, ConfigAppliedRevision: 3}
	other := model.Server{Name: "srv-b", AgentToken: "tok-b"}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	ib1 := model.Inbound{ServerID: srv.ID, Tag: "ib-1", Type: model.InboundAnyTLS, ListenPort: 5443, Enabled: true}
	ib2 := model.Inbound{ServerID: srv.ID, Tag: "ib-2", Type: model.InboundAnyTLS, ListenPort: 6443, Enabled: true}
	ib3 := model.Inbound{ServerID: srv.ID, Tag: "ib-3", Type: model.InboundAnyTLS, ListenPort: 7443, Enabled: true}
	otherIB := model.Inbound{ServerID: other.ID, Tag: "other-ib", Type: model.InboundAnyTLS, ListenPort: 8443, Enabled: true}
	for _, ib := range []*model.Inbound{&ib1, &ib2, &ib3, &otherIB} {
		if err := db.Create(ib).Error; err != nil {
			t.Fatal(err)
		}
	}

	hub := NewHub(db)
	app := &App{db: db, hub: hub, orch: NewOrchestrator(db, hub)}
	router := gin.New()
	router.GET("/servers/:id", app.getServer)
	router.GET("/servers/:id/inbounds", app.listInbounds)
	router.POST("/servers/:id/inbounds", app.createInbound)
	router.PUT("/servers/:id/inbounds/reorder", app.reorderInbounds)

	reorderPath := fmt.Sprintf("/servers/%d/inbounds/reorder", srv.ID)

	// Incomplete, duplicate, or cross-server IDs must be rejected.
	for _, body := range []string{
		fmt.Sprintf(`{"order":[%d,%d]}`, ib1.ID, ib2.ID),
		fmt.Sprintf(`{"order":[%d,%d,%d]}`, ib1.ID, ib1.ID, ib2.ID),
		fmt.Sprintf(`{"order":[%d,%d,%d]}`, ib1.ID, ib2.ID, otherIB.ID),
	} {
		res := serveJSONRequest(t, router, http.MethodPut, reorderPath, body)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d: %s", body, res.Code, res.Body)
		}
	}

	// Reorder to [ib3, ib1, ib2].
	wantOrder := []uint{ib3.ID, ib1.ID, ib2.ID}
	body, _ := json.Marshal(map[string]any{"order": wantOrder})
	res := serveJSONRequest(t, router, http.MethodPut, reorderPath, string(body))
	if res.Code != http.StatusOK {
		t.Fatalf("reorderInbounds failed: %d %s", res.Code, res.Body)
	}

	// Reordering inbounds should not dirty the server's staged config revision.
	var reloadedSrv model.Server
	if err := db.First(&reloadedSrv, srv.ID).Error; err != nil {
		t.Fatal(err)
	}
	if reloadedSrv.ConfigRevision != 3 {
		t.Fatalf("ConfigRevision changed on inbound reorder: got %d, want 3", reloadedSrv.ConfigRevision)
	}

	// GET /servers/:id/inbounds returns the new order.
	listRes := serveJSONRequest(t, router, http.MethodGet, fmt.Sprintf("/servers/%d/inbounds", srv.ID), "")
	if listRes.Code != http.StatusOK {
		t.Fatalf("listInbounds: %d %s", listRes.Code, listRes.Body)
	}
	var listPayload struct {
		Inbounds []model.Inbound `json:"inbounds"`
	}
	if err := json.Unmarshal(listRes.Body.Bytes(), &listPayload); err != nil {
		t.Fatal(err)
	}
	gotOrder := []uint{listPayload.Inbounds[0].ID, listPayload.Inbounds[1].ID, listPayload.Inbounds[2].ID}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("listInbounds order = %v, want %v", gotOrder, wantOrder)
	}

	// GET /servers/:id preloads inbounds in the new order.
	srvRes := serveJSONRequest(t, router, http.MethodGet, fmt.Sprintf("/servers/%d", srv.ID), "")
	if srvRes.Code != http.StatusOK {
		t.Fatalf("getServer: %d %s", srvRes.Code, srvRes.Body)
	}
	var srvPayload struct {
		Server model.Server `json:"server"`
	}
	if err := json.Unmarshal(srvRes.Body.Bytes(), &srvPayload); err != nil {
		t.Fatal(err)
	}
	gotPreload := []uint{srvPayload.Server.Inbounds[0].ID, srvPayload.Server.Inbounds[1].ID, srvPayload.Server.Inbounds[2].ID}
	if !reflect.DeepEqual(gotPreload, wantOrder) {
		t.Fatalf("getServer preloaded inbounds order = %v, want %v", gotPreload, wantOrder)
	}

	// Creating a new inbound appends it to the end.
	createRes := serveJSONRequest(t, router, http.MethodPost, fmt.Sprintf("/servers/%d/inbounds", srv.ID),
		`{"type":"socks","tag":"ib-4","listen_port":1080,"settings":{"single_user":true}}`)
	if createRes.Code != http.StatusOK {
		t.Fatalf("createInbound: %d %s", createRes.Code, createRes.Body)
	}
	var created struct {
		Inbound model.Inbound `json:"inbound"`
	}
	if err := json.Unmarshal(createRes.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Inbound.Sort != 30 {
		t.Fatalf("new inbound sort = %d, want 30", created.Inbound.Sort)
	}
}

func TestReorderOutbounds(t *testing.T) {
	db := testDB(t)
	srv := model.Server{Name: "srv-ob", AgentToken: "tok-ob", ConfigRevision: 2, ConfigAppliedRevision: 2}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	ob1 := model.Outbound{ServerID: srv.ID, Tag: "ob-1", Type: "socks", Settings: model.JSONText(`{"server":"1.1.1.1","server_port":1080}`)}
	ob2 := model.Outbound{ServerID: srv.ID, Tag: "ob-2", Type: "socks", Settings: model.JSONText(`{"server":"1.1.1.2","server_port":1080}`)}
	ob3 := model.Outbound{ServerID: srv.ID, Tag: "ob-3", Type: "socks", Settings: model.JSONText(`{"server":"1.1.1.3","server_port":1080}`)}
	// Private user outbound must not interfere with shared server outbound reordering.
	priv := model.Outbound{ServerID: 0, OwnerUserID: 99, Tag: "priv-ob", Type: "socks", Settings: model.JSONText(`{"server":"1.1.1.4","server_port":1080}`)}
	for _, ob := range []*model.Outbound{&ob1, &ob2, &ob3, &priv} {
		if err := db.Create(ob).Error; err != nil {
			t.Fatal(err)
		}
	}

	hub := NewHub(db)
	app := &App{db: db, hub: hub, orch: NewOrchestrator(db, hub)}
	router := gin.New()
	router.GET("/servers/:id/outbounds", app.listOutbounds)
	router.POST("/servers/:id/outbounds", app.createOutbound)
	router.PUT("/servers/:id/outbounds/reorder", app.reorderOutbounds)

	reorderPath := fmt.Sprintf("/servers/%d/outbounds/reorder", srv.ID)

	for _, body := range []string{
		fmt.Sprintf(`{"order":[%d,%d]}`, ob1.ID, ob2.ID),
		fmt.Sprintf(`{"order":[%d,%d,%d]}`, ob1.ID, ob1.ID, ob2.ID),
		fmt.Sprintf(`{"order":[%d,%d,%d]}`, ob1.ID, ob2.ID, priv.ID),
	} {
		res := serveJSONRequest(t, router, http.MethodPut, reorderPath, body)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d: %s", body, res.Code, res.Body)
		}
	}

	wantOrder := []uint{ob2.ID, ob3.ID, ob1.ID}
	body, _ := json.Marshal(map[string]any{"order": wantOrder})
	res := serveJSONRequest(t, router, http.MethodPut, reorderPath, string(body))
	if res.Code != http.StatusOK {
		t.Fatalf("reorderOutbounds failed: %d %s", res.Code, res.Body)
	}

	var reloadedSrv model.Server
	if err := db.First(&reloadedSrv, srv.ID).Error; err != nil {
		t.Fatal(err)
	}
	if reloadedSrv.ConfigRevision != 2 {
		t.Fatalf("ConfigRevision changed on outbound reorder: got %d, want 2", reloadedSrv.ConfigRevision)
	}

	listRes := serveJSONRequest(t, router, http.MethodGet, fmt.Sprintf("/servers/%d/outbounds", srv.ID), "")
	if listRes.Code != http.StatusOK {
		t.Fatalf("listOutbounds: %d %s", listRes.Code, listRes.Body)
	}
	var listPayload struct {
		Outbounds []model.Outbound `json:"outbounds"`
	}
	if err := json.Unmarshal(listRes.Body.Bytes(), &listPayload); err != nil {
		t.Fatal(err)
	}
	gotOrder := []uint{listPayload.Outbounds[0].ID, listPayload.Outbounds[1].ID, listPayload.Outbounds[2].ID}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("listOutbounds order = %v, want %v", gotOrder, wantOrder)
	}

	// Creating a new outbound without explicit sort appends it to the end.
	createRes := serveJSONRequest(t, router, http.MethodPost, fmt.Sprintf("/servers/%d/outbounds", srv.ID),
		`{"tag":"ob-4","type":"socks","settings":{"server":"1.1.1.5","server_port":1080}}`)
	if createRes.Code != http.StatusOK {
		t.Fatalf("createOutbound: %d %s", createRes.Code, createRes.Body)
	}
	var created struct {
		Outbound model.Outbound `json:"outbound"`
	}
	if err := json.Unmarshal(createRes.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Outbound.Sort != 30 {
		t.Fatalf("new outbound sort = %d, want 30", created.Outbound.Sort)
	}
}
