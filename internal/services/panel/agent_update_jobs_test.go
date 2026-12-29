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

func TestAgentUpdateJobRunsAsynchronouslyAndSupportsTargetedRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	a := &App{
		db:               db,
		hub:              NewHub(db),
		serverOperations: newKeyedMutex[uint](),
		agentUpdateJobs:  make(map[string]*agentUpdateJob),
	}

	srvOK := model.Server{Name: "agent-ok", AgentToken: "tok-agent-ok"}
	srvOffline := model.Server{Name: "agent-offline", AgentToken: "tok-agent-off"}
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
			if env.Type == protocol.CmdUpdateAgent {
				res, _ := protocol.NewEnvelope(protocol.EvtCommandResult, env.ID, protocol.CommandResultEvt{
					ID:     env.ID,
					OK:     true,
					Output: "Agent updating",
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
	ac := a.hub.registerWithEvent(srvOK.ID, "", wsConn, &protocol.RegisterEvt{AgentVersion: "1.0.27"})
	go ac.serve()
	defer func() {
		ac.close()
		<-ac.stopped
	}()

	router := gin.New()
	router.POST("/api/admin/servers/update-agent-jobs", a.startAgentUpdateJob)
	router.GET("/api/admin/servers/update-agent-jobs/:jobID", a.getAgentUpdateJob)

	body, _ := json.Marshal(agentUpdateJobRequest{ServerIDs: []uint{srvOK.ID, srvOffline.ID}})
	req := httptest.NewRequest(http.MethodPost, "/api/admin/servers/update-agent-jobs", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusAccepted {
		t.Fatalf("startAgentUpdateJob status = %d, want 202, body=%s", w.Code, w.Body.String())
	}
	var started agentUpdateJob
	if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode start response: %v", err)
	}
	if started.ID == "" || started.Requested != 2 {
		t.Fatalf("unexpected started job: %+v", started)
	}

	var finished agentUpdateJob
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		pollReq := httptest.NewRequest(http.MethodGet, "/api/admin/servers/update-agent-jobs/"+started.ID, nil)
		pollW := httptest.NewRecorder()
		router.ServeHTTP(pollW, pollReq)
		if pollW.Code != http.StatusOK {
			t.Fatalf("getAgentUpdateJob status = %d, body=%s", pollW.Code, pollW.Body.String())
		}
		if err := json.Unmarshal(pollW.Body.Bytes(), &finished); err != nil {
			t.Fatalf("decode poll response: %v", err)
		}
		if finished.Status == "completed" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if finished.Status != "completed" || finished.Succeeded != 1 || finished.Failed != 1 || finished.Completed != 2 {
		t.Fatalf("unexpected finished job: %+v", finished)
	}
	if !finished.Results[0].Success || finished.Results[0].Output != "Agent updating" {
		t.Fatalf("unexpected online result: %+v", finished.Results[0])
	}
	if finished.Results[1].Success || finished.Results[1].Status != "failed" || finished.Results[1].Error == "" {
		t.Fatalf("unexpected offline result: %+v", finished.Results[1])
	}

	missingReq := httptest.NewRequest(http.MethodGet, "/api/admin/servers/update-agent-jobs/missing", nil)
	missingW := httptest.NewRecorder()
	router.ServeHTTP(missingW, missingReq)
	if missingW.Code != http.StatusNotFound {
		t.Fatalf("missing job status = %d, want 404", missingW.Code)
	}
}

func TestAgentUpdateJobLimitsConcurrentAndBatchSize(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	srv := model.Server{Name: "limit-node", AgentToken: "tok-limit"}
	if err := db.Create(&srv).Error; err != nil {
		t.Fatal(err)
	}
	a := &App{
		db:               db,
		hub:              NewHub(db),
		serverOperations: newKeyedMutex[uint](),
		agentUpdateJobs:  make(map[string]*agentUpdateJob),
	}
	router := gin.New()
	router.POST("/api/admin/servers/update-agent-jobs", a.startAgentUpdateJob)

	tooMany := make([]uint, maxBatchIDs+1)
	for i := range tooMany {
		tooMany[i] = uint(i + 1)
	}
	body, _ := json.Marshal(agentUpdateJobRequest{ServerIDs: tooMany})
	req := httptest.NewRequest(http.MethodPost, "/api/admin/servers/update-agent-jobs", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("too many IDs status = %d, want 400", w.Code)
	}

	for i := range maxConcurrentAgentUpdateJob {
		id := "running-" + string(rune('a'+i))
		a.agentUpdateJobs[id] = &agentUpdateJob{ID: id, Status: "running"}
	}
	body2, _ := json.Marshal(agentUpdateJobRequest{ServerIDs: []uint{srv.ID}})
	req2 := httptest.NewRequest(http.MethodPost, "/api/admin/servers/update-agent-jobs", bytes.NewReader(body2))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, req2)
	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("concurrent job limit status = %d, want 429", w2.Code)
	}
}
