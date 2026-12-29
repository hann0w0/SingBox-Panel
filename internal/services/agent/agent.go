package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

// Config configures an Agent.
type Config struct {
	PanelURL     string
	Token        string
	Insecure     bool
	AgentVersion string
}

// opsGate serializes operations that mutate the sing-box installation or the
// Agent itself. Unlike a mutex, waiting for this gate observes the command
// context, so one stuck package manager cannot queue later operations forever.
var opsGate = make(chan struct{}, 1)

// Agent wires the command handlers and stats collector to the WS client.
type Agent struct {
	cfg       Config
	client    *Client
	traffic   *trafficSampler
	logStream *logStreamer
	latency   *latencyRunner
	// Only one delta-bearing report may be queued until its write completes.
	trafficReportInFlight atomic.Bool
	addressMu             sync.Mutex
	addressProbeAt        time.Time
	addressFailureAt      time.Time
	addressCached         publicAddresses
	addressInFlight       chan struct{}
}

var (
	defaultTrafficSpoolPath = "/var/lib/singbox-panel-agent/traffic-spool.json"
	getConfigPath           = ConfigFile
	getConfigSourcePath     = requestedConfigSourceFile
)

// New builds an Agent and wires the client callbacks.
func New(cfg Config) *Agent {
	sampler := newTrafficSampler()
	sampler.spoolPath = defaultTrafficSpoolPath
	a := &Agent{
		cfg:       cfg,
		traffic:   sampler,
		logStream: newLogStreamer(),
	}
	a.client = NewClient(cfg.PanelURL, cfg.Token, cfg.Insecure)
	a.latency = newLatencyRunner(func(samples []protocol.LatencySample) {
		a.client.sendEvent(protocol.EvtLatencyReport, protocol.LatencyReportEvt{Samples: samples}, nil)
	})
	a.client.Register = a.register
	a.client.Heartbeat = a.heartbeat
	a.client.OnCommand = a.onCommand
	a.client.IsMutatingCommand = commandMutates
	a.client.CommandTimeout = commandTimeout
	a.client.OnTrafficAck = a.traffic.acknowledgeReport
	a.client.OnConnected = func() {
		if err := markAgentReady(a.cfg.AgentVersion); err != nil {
			log.Printf("agent: write readiness marker: %v", err)
		}
	}
	a.client.OnDisconnected = a.logStream.stop
	return a
}

// Run blocks until ctx is cancelled and all background workers (including the
// traffic spool flush) have finished.
func (a *Agent) Run(ctx context.Context) {
	if err := a.traffic.loadSpool(); err != nil {
		log.Printf("traffic: restore pending reports: %v", err)
	}
	var bg sync.WaitGroup
	bg.Go(func() { a.traffic.run(ctx) })
	// sing-box 1.14+ API service: per-user attribution and exact final totals
	// for closing connections. Without it the Clash poll alone keeps per-port
	// accounting working.
	bg.Go(func() { newStatsStream(a.traffic).run(ctx) })
	// Push high-frequency traffic snapshots every 3s, independent of the 10s
	// heartbeat. This lets the panel capture short-lived rate spikes without
	// bloating the heartbeat payload.
	bg.Go(func() { a.traffic.runSpoolWorker(ctx) })
	bg.Go(func() { a.trafficReportLoop(ctx) })
	// Push lightweight 1s live metrics (rates + /proc load/memory) for smooth UI
	// updates. Handled purely in memory on the panel without database writes.
	bg.Go(func() { a.liveMetricsLoop(ctx) })
	bg.Go(func() { a.latency.start(ctx) })
	// Ensure log stream stops when the agent exits.
	bg.Go(func() {
		<-ctx.Done()
		a.logStream.stop()
	})
	a.client.Run(ctx)
	bg.Wait()
	if err := a.traffic.saveSpool(); err != nil {
		log.Printf("traffic: save final counters: %v", err)
	}
}

// trafficReportLoop sends a TrafficEvt every 3 seconds. The heartbeat still
// carries a snapshot too, so the panel always gets at least one per 10s even
// if this loop is starved.
func (a *Agent) trafficReportLoop(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.reportTraffic()
		}
	}
}

func (a *Agent) reportTraffic() {
	if !a.trafficReportInFlight.CompareAndSwap(false, true) {
		return
	}
	snap := a.traffic.accountingSnapshot()
	if snap == nil {
		a.trafficReportInFlight.Store(false)
		return
	}
	if !a.client.sendEvent(protocol.EvtTraffic, protocol.TrafficEvt{Traffic: snap}, func(_ bool) {
		// A socket receipt only releases the queue slot. The batch is retained
		// until a matching traffic_ack confirms database commit on the panel.
		a.trafficReportInFlight.Store(false)
	}) {
		a.trafficReportInFlight.Store(false)
	}
}

func (a *Agent) liveMetricsLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.reportLiveMetrics()
		}
	}
}

func (a *Agent) reportLiveMetrics() {
	memUsed, memTotal, swapUsed, swapTotal := memAndSwapInfo()
	diskUsed, diskTotal := diskUsageRoot()
	available, upRate, downRate := a.traffic.liveRates()
	hostAvail, hostUpRate, hostDownRate := a.traffic.liveHostRates()
	a.client.sendEvent(protocol.EvtMetrics, protocol.MetricsEvt{
		Load1:                loadAvg1(),
		CPUPercent:           sampleCPUPercent(),
		MemUsed:              memUsed,
		MemTotal:             memTotal,
		SwapUsed:             swapUsed,
		SwapTotal:            swapTotal,
		DiskUsed:             diskUsed,
		DiskTotal:            diskTotal,
		TrafficAvailable:     available,
		UploadRate:           upRate,
		DownloadRate:         downRate,
		HostTrafficAvailable: hostAvail,
		HostUploadRate:       hostUpRate,
		HostDownloadRate:     hostDownRate,
	}, nil)
}

func (a *Agent) register(parent context.Context) protocol.RegisterEvt {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	installed, ver := DetectVersion(ctx)
	si := CollectSysInfo(ctx)
	addresses := a.publicAddresses(ctx, true)
	return protocol.RegisterEvt{
		AgentVersion:                 a.cfg.AgentVersion,
		Hostname:                     si.Hostname,
		OS:                           si.OS,
		Arch:                         si.Arch,
		Kernel:                       si.Kernel,
		CPUModel:                     si.CPUModel,
		CPUCores:                     si.CPUCores,
		Virtualization:               si.Virtualization,
		PublicIPv4:                   addresses.IPv4,
		PublicIPv6:                   addresses.IPv6,
		PublicIP:                     addressValue(addresses.IPv4),
		SingboxInstalled:             installed,
		SingboxVersion:               ver,
		PanelURL:                     a.cfg.PanelURL,
		RestrictedOutboundValidation: true,
	}
}

func commandMutates(t protocol.MessageType) bool {
	switch t {
	case protocol.CmdInstallSingbox, protocol.CmdApplyConfig,
		protocol.CmdServiceAction, protocol.CmdUpdateAgent,
		protocol.CmdUninstallSingbox, protocol.CmdUninstallAgent:
		return true
	default:
		return false
	}
}

// commandTimeout is deliberately shorter than the matching Panel HTTP timeout,
// leaving enough time to send a failure result before the Panel gives up.
func commandTimeout(t protocol.MessageType) time.Duration {
	switch t {
	case protocol.CmdInstallSingbox:
		return 5*time.Minute + 30*time.Second
	case protocol.CmdApplyConfig:
		return 50 * time.Second
	case protocol.CmdServiceAction:
		return 25 * time.Second
	case protocol.CmdUpdateAgent:
		return 2*time.Minute + 30*time.Second
	case protocol.CmdUninstallSingbox:
		return 2 * time.Minute
	case protocol.CmdUninstallAgent:
		return 30 * time.Second
	case protocol.CmdGetLogs:
		return 25 * time.Second
	case protocol.CmdTestOutbound:
		return 15 * time.Second
	case protocol.CmdGetStatus, protocol.CmdGetConfig:
		return 12 * time.Second
	case protocol.CmdStreamLogs:
		return 10 * time.Second
	default:
		return 15 * time.Second
	}
}

func (a *Agent) heartbeat(parent context.Context) protocol.HeartbeatEvt {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	si := CollectSysInfo(ctx)
	_, ver := DetectVersion(ctx)
	addresses := a.publicAddresses(ctx, false)
	singboxActive := ServiceActive(ctx)
	var singboxUptime int64
	if singboxActive {
		singboxUptime = ServiceUptime(ctx)
	}
	event := protocol.HeartbeatEvt{
		PublicIPv4:     addresses.IPv4,
		PublicIPv6:     addresses.IPv6,
		TS:             time.Now().Unix(),
		Load1:          si.Load1,
		CPUPercent:     si.CPUPercent,
		MemUsed:        si.MemUsed,
		MemTotal:       si.MemTotal,
		SwapUsed:       si.SwapUsed,
		SwapTotal:      si.SwapTotal,
		DiskUsed:       si.DiskUsed,
		DiskTotal:      si.DiskTotal,
		Uptime:         si.Uptime,
		SingboxActive:  singboxActive,
		SingboxVersion: ver,
		SingboxUptime:  singboxUptime,
		Traffic:        a.traffic.summarySnapshot(),
	}
	return event
}

func (a *Agent) onCommand(ctx context.Context, env protocol.Envelope) protocol.CommandResultEvt {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout(env.Type))
	defer cancel()
	if commandMutates(env.Type) {
		select {
		case opsGate <- struct{}{}:
			defer func() { <-opsGate }()
		case <-ctx.Done():
			return cmdResult(env.ID, "", fmt.Errorf("wait for previous operation: %w", ctx.Err()))
		}
	}
	switch env.Type {
	case protocol.CmdInstallSingbox:
		var c protocol.InstallSingboxCmd
		if err := env.Decode(&c); err != nil {
			return decodeResult(env.ID, err)
		}
		a.client.SendEventForContext(ctx, protocol.EvtProgress, env.ID, protocol.ProgressEvt{ID: env.ID, Line: "开始安装 sing-box...", Stream: "stdout"})
		out, err := InstallSingbox(ctx, c.Channel, c.Version, c.Method)
		if err != nil {
			a.client.SendEventForContext(ctx, protocol.EvtProgress, env.ID, protocol.ProgressEvt{ID: env.ID, Line: err.Error(), Stream: "stderr"})
			return cmdResult(env.ID, out, err)
		}
		_, ver := DetectVersion(ctx)
		data, _ := json.Marshal(protocol.InstallSingboxData{SingboxVersion: ver})
		return protocol.CommandResultEvt{ID: env.ID, OK: true, Output: out, Data: data}

	case protocol.CmdApplyConfig:
		var c protocol.ApplyConfigCmd
		if err := env.Decode(&c); err != nil {
			return decodeResult(env.ID, err)
		}
		out, err := applyRequestedConfigWithPreference(ctx, c, resolveRestrictedOutbound, preferIPv6RestrictedOutbound(), ApplyConfig, requestedConfigSourceFile)
		return cmdResult(env.ID, out, err)

	case protocol.CmdServiceAction:
		var c protocol.ServiceActionCmd
		if err := env.Decode(&c); err != nil {
			return decodeResult(env.ID, err)
		}
		out, err := ServiceAction(ctx, c.Action)
		return cmdResult(env.ID, out, err)

	case protocol.CmdTestOutbound:
		var c protocol.TestOutboundCmd
		if err := env.Decode(&c); err != nil {
			return decodeResult(env.ID, err)
		}
		data, _ := json.Marshal(TestOutbound(ctx, c))
		return protocol.CommandResultEvt{ID: env.ID, OK: true, Data: data}

	case protocol.CmdGetLogs:
		var c protocol.GetLogsCmd
		if err := env.Decode(&c); err != nil {
			return decodeResult(env.ID, err)
		}
		text, err := ReadLogs(ctx, c.Lines)
		if err != nil {
			return cmdResult(env.ID, "", err)
		}
		data, _ := json.Marshal(protocol.LogsData{Text: text})
		return protocol.CommandResultEvt{ID: env.ID, OK: true, Data: data}

	case protocol.CmdStreamLogs:
		var c protocol.StreamLogsCmd
		if err := env.Decode(&c); err != nil {
			return decodeResult(env.ID, err)
		}
		if c.Enable {
			session, _ := ctx.Value(clientSessionContextKey{}).(uint64)
			err := a.logStream.start(c.Lines, func(line string) {
				a.client.SendEventForSession(session, protocol.EvtLog, env.ID, protocol.LogEvt{Level: "info", Msg: line})
			})
			if err != nil {
				return cmdResult(env.ID, "", err)
			}
			return protocol.CommandResultEvt{ID: env.ID, OK: true, Output: "log streaming started"}
		}
		a.logStream.stop()
		return protocol.CommandResultEvt{ID: env.ID, OK: true, Output: "log streaming stopped"}

	case protocol.CmdUpdateAgent:
		a.client.SendEventForContext(ctx, protocol.EvtProgress, env.ID, protocol.ProgressEvt{ID: env.ID, Line: "开始更新 Agent...", Stream: "stdout"})
		out, err := SelfUpdate(ctx, a.cfg.PanelURL, a.client.Token(), a.cfg.Insecure)
		if err != nil {
			a.client.SendEventForContext(ctx, protocol.EvtProgress, env.ID, protocol.ProgressEvt{ID: env.ID, Line: err.Error(), Stream: "stderr"})
		}
		return cmdResult(env.ID, out, err)

	case protocol.CmdUninstallSingbox:
		out, err := UninstallSingbox(ctx)
		return cmdResult(env.ID, out, err)

	case protocol.CmdUninstallAgent:
		out, err := ScheduleSelfUninstall(ctx)
		return cmdResult(env.ID, out, err)

	case protocol.CmdGetStatus:
		installed, ver := DetectVersion(ctx)
		si := CollectSysInfo(ctx)
		_, briefs, hasCfg := ReadConfig()
		addresses := a.publicAddresses(ctx, true)
		data, _ := json.Marshal(protocol.StatusData{
			AgentVersion:     a.cfg.AgentVersion,
			SingboxInstalled: installed,
			SingboxVersion:   ver,
			ServiceActive:    ServiceActive(ctx),
			ServiceEnabled:   ServiceEnabled(ctx),
			HasConfig:        hasCfg,
			Inbounds:         briefs,
			Hostname:         si.Hostname,
			OS:               si.OS,
			Arch:             si.Arch,
			Kernel:           si.Kernel,
			PublicIPv4:       addresses.IPv4,
			PublicIPv6:       addresses.IPv6,
			PublicIP:         addressValue(addresses.IPv4),
			Load1:            si.Load1,
			MemUsed:          si.MemUsed,
			MemTotal:         si.MemTotal,
			Uptime:           si.Uptime,
		})
		return protocol.CommandResultEvt{ID: env.ID, OK: true, Data: data}

	case protocol.CmdGetConfig:
		return buildGetConfigResult(env.ID, getConfigPath, getConfigSourcePath, protocol.MaxEnvelopePayloadSize, protocol.MaxEnvelopeMessageSize)

	case protocol.CmdSyncLatencyTasks:
		var c protocol.SyncLatencyTasksCmd
		if err := env.Decode(&c); err != nil {
			return decodeResult(env.ID, err)
		}
		if a.latency != nil {
			a.latency.sync(c.Tasks)
		}
		return protocol.CommandResultEvt{ID: env.ID, OK: true}

	default:
		return protocol.CommandResultEvt{ID: env.ID, OK: false, Error: "unknown command " + string(env.Type)}
	}
}

func buildGetConfigResult(id, configPath, sourcePath string, maxPayloadSize, maxMessageSize int) protocol.CommandResultEvt {
	raw, briefs, exists, err := readConfigAt(configPath)
	if err != nil {
		return cmdResult(id, "", err)
	}
	if exists {
		raw = readRequestedConfigAt(raw, sourcePath)
	}
	data, err := json.Marshal(protocol.ConfigData{
		Path:     configPath,
		Exists:   exists,
		Raw:      string(raw),
		Inbounds: briefs,
	})
	if err != nil {
		return cmdResult(id, "", fmt.Errorf("encode config response: %w", err))
	}
	res := protocol.CommandResultEvt{ID: id, OK: true, Data: data}
	env, err := protocol.NewEnvelope(protocol.EvtCommandResult, id, res)
	if err != nil {
		return cmdResult(id, "", fmt.Errorf("encode config envelope: %w", err))
	}
	if len(env.Payload) > maxPayloadSize {
		return protocol.CommandResultEvt{
			ID:    id,
			OK:    false,
			Error: fmt.Sprintf("config response payload (%d bytes) exceeds %d-byte limit", len(env.Payload), maxPayloadSize),
		}
	}
	encoded, err := json.Marshal(env)
	if err != nil {
		return cmdResult(id, "", fmt.Errorf("encode config frame: %w", err))
	}
	if len(encoded) > maxMessageSize {
		return protocol.CommandResultEvt{
			ID:    id,
			OK:    false,
			Error: fmt.Sprintf("config response message (%d bytes) exceeds %d-byte limit", len(encoded), maxMessageSize),
		}
	}
	return res
}

func (a *Agent) publicAddresses(ctx context.Context, force bool) publicAddresses {
	const (
		probeRefreshInterval = 30 * time.Second
		probeFailureCooldown = 5 * time.Second
		statusCacheTTL       = 15 * time.Second
	)
	for {
		a.addressMu.Lock()
		now := time.Now()
		if !force {
			if !a.addressProbeAt.IsZero() && now.Sub(a.addressProbeAt) < probeRefreshInterval {
				a.addressMu.Unlock()
				return publicAddresses{}
			}
			if !a.addressFailureAt.IsZero() && now.Sub(a.addressFailureAt) < probeFailureCooldown {
				a.addressMu.Unlock()
				return publicAddresses{}
			}
		} else if !a.addressProbeAt.IsZero() && now.Sub(a.addressProbeAt) < statusCacheTTL {
			cached := a.addressCached
			a.addressMu.Unlock()
			return cached
		}
		if wait := a.addressInFlight; wait != nil {
			a.addressMu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return publicAddresses{}
			}
		}
		done := make(chan struct{})
		a.addressInFlight = done
		a.addressMu.Unlock()

		addresses := detectPublicAddresses(ctx)

		a.addressMu.Lock()
		if ctx.Err() == nil && (addressValue(addresses.IPv4) != "" || addressValue(addresses.IPv6) != "") {
			a.addressCached = addresses
			a.addressProbeAt = time.Now()
			a.addressFailureAt = time.Time{}
		} else {
			a.addressFailureAt = time.Now()
		}
		a.addressInFlight = nil
		close(done)
		a.addressMu.Unlock()
		return addresses
	}
}

func addressValue(address *string) string {
	if address == nil {
		return ""
	}
	return *address
}

func decodeResult(id string, err error) protocol.CommandResultEvt {
	return cmdResult(id, "", fmt.Errorf("decode command payload: %w", err))
}

func cmdResult(id, out string, err error) protocol.CommandResultEvt {
	if err != nil {
		return protocol.CommandResultEvt{ID: id, OK: false, Error: err.Error(), Output: out}
	}
	return protocol.CommandResultEvt{ID: id, OK: true, Output: out}
}
