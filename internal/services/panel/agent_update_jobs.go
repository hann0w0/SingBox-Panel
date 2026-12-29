package panel

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

const (
	agentUpdateJobRetention     = 30 * time.Minute
	agentUpdateJobMaxEntries    = 64
	agentUpdateJobConcurrency   = 4
	maxConcurrentAgentUpdateJob = 8
)

type agentUpdateJobRequest struct {
	ServerIDs []uint `json:"server_ids"`
}

type agentUpdateJobServerResult struct {
	ServerID   uint   `json:"server_id"`
	ServerName string `json:"server_name"`
	Status     string `json:"status"` // pending | running | succeeded | failed
	Success    bool   `json:"success"`
	Output     string `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
}

type agentUpdateJob struct {
	ID         string                       `json:"id"`
	Status     string                       `json:"status"` // running | completed
	Requested  int                          `json:"requested"`
	Completed  int                          `json:"completed"`
	Succeeded  int                          `json:"succeeded"`
	Failed     int                          `json:"failed"`
	Results    []agentUpdateJobServerResult `json:"results"`
	CreatedAt  time.Time                    `json:"created_at"`
	UpdatedAt  time.Time                    `json:"updated_at"`
	FinishedAt *time.Time                   `json:"finished_at,omitempty"`
}

func cloneAgentUpdateJob(job *agentUpdateJob) agentUpdateJob {
	cp := *job
	cp.Results = append([]agentUpdateJobServerResult(nil), job.Results...)
	if job.FinishedAt != nil {
		t := *job.FinishedAt
		cp.FinishedAt = &t
	}
	return cp
}

func (a *App) pruneAgentUpdateJobsLocked(now time.Time) {
	if len(a.agentUpdateJobs) == 0 {
		return
	}
	for id, job := range a.agentUpdateJobs {
		if job.FinishedAt != nil && now.Sub(*job.FinishedAt) > agentUpdateJobRetention {
			delete(a.agentUpdateJobs, id)
		}
	}
	for len(a.agentUpdateJobs) > agentUpdateJobMaxEntries {
		var oldestID string
		var oldestTime time.Time
		for id, job := range a.agentUpdateJobs {
			if job.FinishedAt == nil {
				continue
			}
			if oldestID == "" || job.FinishedAt.Before(oldestTime) {
				oldestID = id
				oldestTime = *job.FinishedAt
			}
		}
		if oldestID == "" {
			return
		}
		delete(a.agentUpdateJobs, oldestID)
	}
}

// POST /api/admin/servers/update-agent-jobs
// Starts an asynchronous Agent sync job across the requested (or all online)
// servers so batch upgrades never hit reverse-proxy HTTP timeouts.
func (a *App) startAgentUpdateJob(c *gin.Context) {
	if a.hub == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "agent hub unavailable"})
		return
	}
	var req agentUpdateJobRequest
	if !bindOptionalJSON(c, &req) || rejectTooManyIDs(c, req.ServerIDs) {
		return
	}

	var serverIDs []uint
	if len(req.ServerIDs) > 0 {
		seen := make(map[uint]struct{}, len(req.ServerIDs))
		for _, id := range req.ServerIDs {
			if id == 0 {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			serverIDs = append(serverIDs, id)
		}
	} else {
		serverIDs = a.hub.OnlineServerIDs()
		sort.Slice(serverIDs, func(i, j int) bool { return serverIDs[i] < serverIDs[j] })
	}

	now := time.Now()
	if len(serverIDs) == 0 {
		finished := now
		c.JSON(http.StatusOK, agentUpdateJob{
			ID:         uuid.NewString(),
			Status:     "completed",
			Requested:  0,
			Completed:  0,
			Succeeded:  0,
			Failed:     0,
			Results:    []agentUpdateJobServerResult{},
			CreatedAt:  now,
			UpdatedAt:  now,
			FinishedAt: &finished,
		})
		return
	}

	var servers []model.Server
	if err := a.db.Select("id", "name").Where("id IN ?", serverIDs).Find(&servers).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	serversByID := make(map[uint]model.Server, len(servers))
	for i := range servers {
		serversByID[servers[i].ID] = servers[i]
	}

	results := make([]agentUpdateJobServerResult, len(serverIDs))
	for i, serverID := range serverIDs {
		results[i] = agentUpdateJobServerResult{
			ServerID:   serverID,
			ServerName: serversByID[serverID].Name,
			Status:     "pending",
		}
	}

	job := &agentUpdateJob{
		ID:        uuid.NewString(),
		Status:    "running",
		Requested: len(serverIDs),
		Results:   results,
		CreatedAt: now,
		UpdatedAt: now,
	}

	a.agentUpdateJobsMu.Lock()
	if a.agentUpdateJobs == nil {
		a.agentUpdateJobs = make(map[string]*agentUpdateJob)
	}
	a.pruneAgentUpdateJobsLocked(now)
	running := 0
	for _, existing := range a.agentUpdateJobs {
		if existing != nil && existing.FinishedAt == nil {
			running++
		}
	}
	if running >= maxConcurrentAgentUpdateJob {
		a.agentUpdateJobsMu.Unlock()
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "进行中的 Agent 更新任务过多，请稍后再试"})
		return
	}
	a.agentUpdateJobs[job.ID] = job
	snapshot := cloneAgentUpdateJob(job)
	a.agentUpdateJobsMu.Unlock()

	if !a.runBackgroundJob(func() {
		a.runAgentUpdateJob(job, serverIDs)
	}) {
		a.agentUpdateJobsMu.Lock()
		delete(a.agentUpdateJobs, job.ID)
		a.agentUpdateJobsMu.Unlock()
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "面板正在关闭，无法启动同步任务"})
		return
	}

	c.JSON(http.StatusAccepted, snapshot)
}

func (a *App) runAgentUpdateJob(job *agentUpdateJob, serverIDs []uint) {
	jobs := make(chan int, len(serverIDs))
	for i := range serverIDs {
		jobs <- i
	}
	close(jobs)

	workers := agentUpdateJobConcurrency
	if len(serverIDs) < workers {
		workers = len(serverIDs)
	}

	baseCtx := a.shutdownCtx()
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for index := range jobs {
				serverID := serverIDs[index]
				if baseCtx.Err() != nil {
					a.agentUpdateJobsMu.Lock()
					job.Results[index].Status = "failed"
					job.Results[index].Error = "面板正在关闭"
					job.Completed++
					job.Failed++
					job.UpdatedAt = time.Now()
					a.agentUpdateJobsMu.Unlock()
					continue
				}
				a.agentUpdateJobsMu.Lock()
				hasServer := job.Results[index].ServerName != ""
				if !hasServer {
					job.Results[index].Status = "failed"
					job.Results[index].Error = "服务器记录不存在"
					job.Completed++
					job.Failed++
					job.UpdatedAt = time.Now()
					a.agentUpdateJobsMu.Unlock()
					continue
				}
				job.Results[index].Status = "running"
				job.UpdatedAt = time.Now()
				a.agentUpdateJobsMu.Unlock()

				unlockOperation := a.lockServerOperation(serverID)
				ctx, cancel := context.WithTimeout(baseCtx, 3*time.Minute)
				res, err := a.sendAgentUpdateCommand(ctx, serverID)
				cancel()
				unlockOperation()

				a.agentUpdateJobsMu.Lock()
				entry := &job.Results[index]
				entry.Output = trimRunes(res.Output, 2000)
				if err != nil {
					entry.Status = "failed"
					entry.Success = false
					entry.Error = trimRunes(strings.TrimSpace(err.Error()), 500)
					if entry.Error == "" {
						entry.Error = "Agent 更新失败"
					}
					job.Failed++
				} else {
					entry.Status = "succeeded"
					entry.Success = true
					job.Succeeded++
				}
				job.Completed++
				job.UpdatedAt = time.Now()
				a.agentUpdateJobsMu.Unlock()
			}
		}()
	}
	wg.Wait()

	finished := time.Now()
	a.agentUpdateJobsMu.Lock()
	job.Status = "completed"
	job.UpdatedAt = finished
	job.FinishedAt = &finished
	a.agentUpdateJobsMu.Unlock()
}

// GET /api/admin/servers/update-agent-jobs/:jobID
func (a *App) getAgentUpdateJob(c *gin.Context) {
	jobID := strings.TrimSpace(c.Param("jobID"))
	if jobID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing job id"})
		return
	}
	a.agentUpdateJobsMu.Lock()
	job := a.agentUpdateJobs[jobID]
	if job == nil {
		a.agentUpdateJobsMu.Unlock()
		c.JSON(http.StatusNotFound, gin.H{"error": "同步任务不存在或已过期"})
		return
	}
	snapshot := cloneAgentUpdateJob(job)
	a.agentUpdateJobsMu.Unlock()
	c.JSON(http.StatusOK, snapshot)
}
