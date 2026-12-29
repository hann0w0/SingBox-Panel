package panel

import (
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

const (
	singboxInstallJobRetention      = 30 * time.Minute
	singboxInstallJobMaxEntries     = 64
	singboxInstallJobConcurrency    = 4
	maxConcurrentSingboxInstallJobs = 8
	singboxInstallOutputLimit       = 16000
	singboxInstallErrorLimit        = 1000
)

type singboxInstallJobRequest struct {
	ServerIDs []uint `json:"server_ids"`
	Channel   string `json:"channel"`
	Version   string `json:"version"`
	Method    string `json:"method"`
}

type singboxInstallServerResult struct {
	ServerID       uint   `json:"server_id"`
	ServerName     string `json:"server_name"`
	Status         string `json:"status"` // pending | running | succeeded | failed
	Success        bool   `json:"success"`
	SingboxVersion string `json:"singbox_version,omitempty"`
	Output         string `json:"output,omitempty"`
	Error          string `json:"error,omitempty"`
}

type singboxInstallJob struct {
	ID         string                       `json:"id"`
	Channel    string                       `json:"channel"`
	Version    string                       `json:"version,omitempty"`
	Method     string                       `json:"method"`
	Status     string                       `json:"status"` // running | completed
	Requested  int                          `json:"requested"`
	Completed  int                          `json:"completed"`
	Succeeded  int                          `json:"succeeded"`
	Failed     int                          `json:"failed"`
	Results    []singboxInstallServerResult `json:"results"`
	CreatedAt  time.Time                    `json:"created_at"`
	UpdatedAt  time.Time                    `json:"updated_at"`
	FinishedAt *time.Time                   `json:"finished_at,omitempty"`
}

func cloneSingboxInstallJob(job *singboxInstallJob) singboxInstallJob {
	cp := *job
	cp.Results = append([]singboxInstallServerResult(nil), job.Results...)
	if job.FinishedAt != nil {
		t := *job.FinishedAt
		cp.FinishedAt = &t
	}
	return cp
}

func (a *App) pruneSingboxInstallJobsLocked(now time.Time) {
	if len(a.singboxInstallJobs) == 0 {
		return
	}
	for id, job := range a.singboxInstallJobs {
		if job.FinishedAt != nil && now.Sub(*job.FinishedAt) > singboxInstallJobRetention {
			delete(a.singboxInstallJobs, id)
		}
	}
	for len(a.singboxInstallJobs) > singboxInstallJobMaxEntries {
		var oldestID string
		var oldestTime time.Time
		for id, job := range a.singboxInstallJobs {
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
		delete(a.singboxInstallJobs, oldestID)
	}
}

// POST /api/admin/servers/install-singbox-jobs
// Starts an asynchronous sing-box install/upgrade job across one or more
// servers so long-running installs never hit reverse-proxy HTTP timeouts.
func (a *App) startSingboxInstallJob(c *gin.Context) {
	if a.hub == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "agent hub unavailable"})
		return
	}
	var req singboxInstallJobRequest
	if !bindOptionalJSON(c, &req) || rejectTooManyIDs(c, req.ServerIDs) {
		return
	}
	cmd := protocol.InstallSingboxCmd{
		Channel: req.Channel,
		Version: req.Version,
		Method:  req.Method,
	}
	if err := validateInstallSingboxReq(&cmd); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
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
		c.JSON(http.StatusOK, singboxInstallJob{
			ID:         uuid.NewString(),
			Channel:    cmd.Channel,
			Version:    cmd.Version,
			Method:     cmd.Method,
			Status:     "completed",
			Requested:  0,
			Completed:  0,
			Succeeded:  0,
			Failed:     0,
			Results:    []singboxInstallServerResult{},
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

	results := make([]singboxInstallServerResult, len(serverIDs))
	for i, serverID := range serverIDs {
		results[i] = singboxInstallServerResult{
			ServerID:   serverID,
			ServerName: serversByID[serverID].Name,
			Status:     "pending",
		}
	}

	job := &singboxInstallJob{
		ID:        uuid.NewString(),
		Channel:   cmd.Channel,
		Version:   cmd.Version,
		Method:    cmd.Method,
		Status:    "running",
		Requested: len(serverIDs),
		Results:   results,
		CreatedAt: now,
		UpdatedAt: now,
	}

	a.singboxInstallJobsMu.Lock()
	if a.singboxInstallJobs == nil {
		a.singboxInstallJobs = make(map[string]*singboxInstallJob)
	}
	a.pruneSingboxInstallJobsLocked(now)
	running := 0
	for _, existing := range a.singboxInstallJobs {
		if existing != nil && existing.FinishedAt == nil {
			running++
		}
	}
	if running >= maxConcurrentSingboxInstallJobs {
		a.singboxInstallJobsMu.Unlock()
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "进行中的 sing-box 安装任务过多，请稍后再试"})
		return
	}
	a.singboxInstallJobs[job.ID] = job
	snapshot := cloneSingboxInstallJob(job)
	a.singboxInstallJobsMu.Unlock()

	actor := a.actorLabel(c)
	if !a.runBackgroundJob(func() {
		a.runSingboxInstallJob(job, serverIDs, cmd, actor)
	}) {
		a.singboxInstallJobsMu.Lock()
		delete(a.singboxInstallJobs, job.ID)
		a.singboxInstallJobsMu.Unlock()
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "面板正在关闭，无法启动安装任务"})
		return
	}

	c.JSON(http.StatusAccepted, snapshot)
}

func (a *App) runBackgroundJob(fn func()) bool {
	a.callbackMu.Lock()
	defer a.callbackMu.Unlock()
	if a.closing {
		return false
	}
	a.callbackWG.Go(fn)
	return true
}

func (a *App) runSingboxInstallJob(job *singboxInstallJob, serverIDs []uint, cmd protocol.InstallSingboxCmd, actor string) {
	jobs := make(chan int, len(serverIDs))
	for i := range serverIDs {
		jobs <- i
	}
	close(jobs)

	workers := singboxInstallJobConcurrency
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
					a.singboxInstallJobsMu.Lock()
					job.Results[index].Status = "failed"
					job.Results[index].Error = "面板正在关闭"
					job.Completed++
					job.Failed++
					job.UpdatedAt = time.Now()
					a.singboxInstallJobsMu.Unlock()
					continue
				}
				a.singboxInstallJobsMu.Lock()
				hasServer := job.Results[index].ServerName != ""
				if !hasServer {
					job.Results[index].Status = "failed"
					job.Results[index].Error = "服务器记录不存在"
					job.Completed++
					job.Failed++
					job.UpdatedAt = time.Now()
					a.singboxInstallJobsMu.Unlock()
					continue
				}
				job.Results[index].Status = "running"
				job.UpdatedAt = time.Now()
				a.singboxInstallJobsMu.Unlock()

				output, version, _, err := a.executeSingboxInstall(baseCtx, serverID, cmd, actor)

				a.singboxInstallJobsMu.Lock()
				res := &job.Results[index]
				res.Output = trimRunes(output, singboxInstallOutputLimit)
				res.SingboxVersion = version
				if err != nil {
					res.Status = "failed"
					res.Success = false
					res.Error = trimRunes(strings.TrimSpace(err.Error()), singboxInstallErrorLimit)
					if res.Error == "" {
						res.Error = "sing-box 更新失败"
					}
					job.Failed++
				} else {
					res.Status = "succeeded"
					res.Success = true
					job.Succeeded++
				}
				job.Completed++
				job.UpdatedAt = time.Now()
				a.singboxInstallJobsMu.Unlock()
			}
		}()
	}
	wg.Wait()

	finished := time.Now()
	a.singboxInstallJobsMu.Lock()
	job.Status = "completed"
	job.UpdatedAt = finished
	job.FinishedAt = &finished
	a.singboxInstallJobsMu.Unlock()
}

// GET /api/admin/servers/install-singbox-jobs/:jobID
func (a *App) getSingboxInstallJob(c *gin.Context) {
	jobID := strings.TrimSpace(c.Param("jobID"))
	if jobID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing job id"})
		return
	}
	a.singboxInstallJobsMu.Lock()
	job := a.singboxInstallJobs[jobID]
	if job == nil {
		a.singboxInstallJobsMu.Unlock()
		c.JSON(http.StatusNotFound, gin.H{"error": "安装任务不存在或已过期"})
		return
	}
	snapshot := cloneSingboxInstallJob(job)
	a.singboxInstallJobsMu.Unlock()
	c.JSON(http.StatusOK, snapshot)
}
