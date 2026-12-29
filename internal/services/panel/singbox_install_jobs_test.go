package panel

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

func TestSingboxInstallJobRunsAsynchronouslyAndReportsResults(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	a := &App{
		db:                 db,
		hub:                NewHub(db),
		serverOperations:   newKeyedMutex[uint](),
		singboxInstallJobs: make(map[string]*singboxInstallJob),
	}
	a.orch = NewOrchestrator(db, a.hub)

	srvOK := model.Server{Name: "node-ok", AgentToken: "tok-ok"}
	srvOffline := model.Server{Name: "node-offline", AgentToken: "tok-off"}
	if err := a.db.Create(&srvOK).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Create(&srvOffline).Error; err != nil {
		t.Fatal(err)
	}

	upgrader := websocket.Upgrader{}
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			var env protocol.Envelope
			if err := c.ReadJSON(&env); err != nil {
				return
			}
			if env.Type == protocol.CmdInstallSingbox {
				data, _ := json.Marshal(protocol.InstallSingboxData{SingboxVersion: "1.14.5"})
				res, _ := protocol.NewEnvelope(protocol.EvtCommandResult, env.ID, protocol.CommandResultEvt{
					ID:     env.ID,
					OK:     true,
					Output: "installed 1.14.5",
					Data:   data,
				})
				_ = c.WriteJSON(res)
			}
		}
	}))
	defer wsServer.Close()

	wsURL := "ws" + strings.TrimPrefix(wsServer.URL, "http")
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	ac := a.hub.registerWithEvent(srvOK.ID, "", wsConn, &protocol.RegisterEvt{AgentVersion: "1.0.28"})
	go ac.serve()
	defer func() {
		ac.close()
		<-ac.stopped
	}()

	router := gin.New()
	router.POST("/api/admin/servers/install-singbox-jobs", a.startSingboxInstallJob)
	router.GET("/api/admin/servers/install-singbox-jobs/:jobID", a.getSingboxInstallJob)

	body, _ := json.Marshal(singboxInstallJobRequest{
		ServerIDs: []uint{srvOK.ID, srvOffline.ID},
		Channel:   protocol.ChannelStable,
		Method:    protocol.MethodScript,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/admin/servers/install-singbox-jobs", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusAccepted {
		t.Fatalf("startSingboxInstallJob status = %d, want 202, body=%s", w.Code, w.Body.String())
	}
	var started singboxInstallJob
	if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode start response: %v", err)
	}
	if started.ID == "" || started.Requested != 2 {
		t.Fatalf("unexpected started job: %+v", started)
	}

	var finished singboxInstallJob
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		pollReq := httptest.NewRequest(http.MethodGet, "/api/admin/servers/install-singbox-jobs/"+started.ID, nil)
		pollW := httptest.NewRecorder()
		router.ServeHTTP(pollW, pollReq)
		if pollW.Code != http.StatusOK {
			t.Fatalf("getSingboxInstallJob status = %d, body=%s", pollW.Code, pollW.Body.String())
		}
		if err := json.Unmarshal(pollW.Body.Bytes(), &finished); err != nil {
			t.Fatalf("decode poll response: %v", err)
		}
		if finished.Status == "completed" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if finished.Status != "completed" {
		t.Fatalf("job did not complete in time: %+v", finished)
	}
	if finished.Succeeded != 1 || finished.Failed != 1 || finished.Completed != 2 {
		t.Fatalf("unexpected job summary: %+v", finished)
	}
	if !finished.Results[0].Success || finished.Results[0].SingboxVersion != "1.14.5" || finished.Results[0].Output != "installed 1.14.5" {
		t.Fatalf("unexpected online server result: %+v", finished.Results[0])
	}
	if finished.Results[1].Success || finished.Results[1].Status != "failed" || finished.Results[1].Error == "" {
		t.Fatalf("unexpected offline server result: %+v", finished.Results[1])
	}

	var updated model.Server
	if err := a.db.First(&updated, srvOK.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !updated.SingboxInstalled || updated.SingboxVersion != "1.14.5" {
		t.Fatalf("DB server version = (%v, %q), want (true, 1.14.5)", updated.SingboxInstalled, updated.SingboxVersion)
	}
}

func TestSingboxInstallJobValidationAndNotFound(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	a := &App{
		db:                 db,
		hub:                NewHub(db),
		serverOperations:   newKeyedMutex[uint](),
		singboxInstallJobs: make(map[string]*singboxInstallJob),
	}
	router := gin.New()
	router.POST("/api/admin/servers/install-singbox-jobs", a.startSingboxInstallJob)
	router.GET("/api/admin/servers/install-singbox-jobs/:jobID", a.getSingboxInstallJob)

	req := httptest.NewRequest(http.MethodPost, "/api/admin/servers/install-singbox-jobs", strings.NewReader(`{"method":"apt","version":"1.14.0"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid method/version status = %d, want 400", w.Code)
	}

	pollReq := httptest.NewRequest(http.MethodGet, "/api/admin/servers/install-singbox-jobs/does-not-exist", nil)
	pollW := httptest.NewRecorder()
	router.ServeHTTP(pollW, pollReq)
	if pollW.Code != http.StatusNotFound {
		t.Fatalf("missing job status = %d, want 404", pollW.Code)
	}

	srv := model.Server{Name: "limit-sb", AgentToken: "tok-limit-sb"}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	for i := range maxConcurrentSingboxInstallJobs {
		id := "running-" + string(rune('a'+i))
		a.singboxInstallJobs[id] = &singboxInstallJob{ID: id, Status: "running"}
	}
	limitBody, _ := json.Marshal(singboxInstallJobRequest{
		ServerIDs: []uint{srv.ID},
		Channel:   protocol.ChannelStable,
		Method:    protocol.MethodScript,
	})
	limitReq := httptest.NewRequest(http.MethodPost, "/api/admin/servers/install-singbox-jobs", bytes.NewReader(limitBody))
	limitReq.Header.Set("Content-Type", "application/json")
	limitW := httptest.NewRecorder()
	router.ServeHTTP(limitW, limitReq)
	if limitW.Code != http.StatusTooManyRequests {
		t.Fatalf("concurrent install job limit status = %d, want 429", limitW.Code)
	}
}
