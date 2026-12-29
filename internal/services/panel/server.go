package panel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	urlpath "path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/assets"
	"github.com/hann0w0/singbox-panel/internal/config"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

// App is the panel HTTP server and its dependencies.
type App struct {
	callbackMu sync.Mutex
	callbackWG sync.WaitGroup
	closing bool

	cfg                 config.PanelConfig
	db                  *gorm.DB
	hub                 *Hub
	auth                *Auth
	orch                *Orchestrator
	host                *hostStats
	engine              *gin.Engine
	startedAt           time.Time
	login               *loginGuard
	loginSoftSleep      func(ctx context.Context, delay time.Duration) bool
	customSubscriptions *customNodeSubscriptionManager
	wsLimiter           *wsHandshakeLimiter
	wsLimiterMu         sync.Mutex
	subLimiter          *subscriptionRateLimiter
	subLimiterMu        sync.Mutex
	version             string
	commit              string
	cfgPath             string
	trustedProxies      []netip.Prefix

	// selfUpdating serializes panel self-update requests so two admins cannot
	// launch competing binary swaps at once.
	selfUpdating sync.Mutex

	// OneDrive device-code sessions are short-lived and never persisted. The
	// refresh token is stored encrypted in the existing settings table.
	oneDriveMu      sync.Mutex
	oneDrivePending map[string]oneDriveDeviceSession
	oneDriveSyncMu  sync.Mutex
	// Settings updates are stored as one JSON value. Serialize read-modify-write
	// operations so token rotation cannot overwrite sync metadata (or vice versa).
	oneDriveSettingsMu     sync.Mutex
	oneDriveTokenMu        sync.Mutex
	oneDriveAccessToken    string
	oneDriveAccessExpiry   time.Time
	oneDriveAccessKeyHash  string
	notificationSettingsMu sync.Mutex
	notifyHTTPClient       *http.Client
	notifier               *notificationEngine
	ddnsHTTPClient         *http.Client
	ddnsRecordLocksInitMu  sync.Mutex
	ddnsRecordLocks        *keyedMutex[uint]

	agentInstallMu       sync.Mutex
	agentInstallCodes    map[string]agentInstallCode
	agentRegisterLimiter *loginGuard
	agentArtifactMu      sync.Mutex
	agentArtifacts       map[string]agentArtifactChecksum
	singboxInstallJobsMu sync.Mutex
	singboxInstallJobs   map[string]*singboxInstallJob
	agentUpdateJobsMu    sync.Mutex
	agentUpdateJobs      map[string]*agentUpdateJob
	logSessionsMu     sync.Mutex
	logSessions       map[uint]map[string]logSessionLease
	logStreamActive   map[uint]bool
	logSessionLocks   keyedMutex[uint]
	userImportLimiterMu  sync.Mutex
	userImportLimiter    *userOutboundImportLimiter
	serverOperations     *keyedMutex[uint]
	agentAuthInitMu      sync.Mutex
	agentAuthLocks       *keyedMutex[uint]
	userAccessMu      sync.Mutex
	ruleSetMu         sync.Mutex
	serverOrderMu     sync.Mutex
	ipLocationsOnce   sync.Once
	ipLocations       *ipLocationService
	embeddedWebFS     fs.FS
	embeddedAgentsFS  fs.FS
}

// SetVersion records the running panel version (set from main via ldflags) so
// the maintenance API can report it and compare against the latest release.
func (a *App) SetVersion(v string) { a.version = v }

// SetCommit records the source revision embedded at build time. Older or
// locally modified builds without an exact SHA remain explicitly unknown.
func (a *App) SetCommit(v string) { a.commit = normalizeCommitSHA(v) }

// SetConfigPath records the panel.yaml path (from the --config flag) so the
// restore flow can rewrite jwt_secret when importing a backup from another host.
func (a *App) SetConfigPath(p string) { a.cfgPath = p }

// NewApp wires the panel components and builds the router.
func NewApp(cfg config.PanelConfig, db *gorm.DB) *App {
	// Validate has already rejected malformed entries before NewApp runs.
	var trustedPrefixes []netip.Prefix
	if prefixes, err := cfg.TrustedProxyPrefixes(); err == nil {
		trustedPrefixes = prefixes
		setConfiguredTrustedProxies(prefixes)
	}
	hub := NewHub(db)
	hub.traffic.location = cfg.Location()
	orch := NewOrchestrator(db, hub)
	a := &App{
		cfg:                 cfg,
		trustedProxies:      trustedPrefixes,
		db:                  db,
		hub:                 hub,
		auth:                NewAuth(cfg.JWTSecret, db),
		orch:                orch,
		host:                &hostStats{},
		startedAt:           time.Now(),
		login:               newLoginGuard(),
		customSubscriptions: newCustomNodeSubscriptionManager(db),
		wsLimiter:           newWSHandshakeLimiter(),
		oneDrivePending:      make(map[string]oneDriveDeviceSession),
		agentInstallCodes:    make(map[string]agentInstallCode),
		agentRegisterLimiter: newLoginGuard(),
		agentArtifacts:       make(map[string]agentArtifactChecksum),
		singboxInstallJobs:   make(map[string]*singboxInstallJob),
		agentUpdateJobs:      make(map[string]*agentUpdateJob),
		logSessions:          make(map[uint]map[string]logSessionLease),
		logStreamActive:      make(map[uint]bool),
		serverOperations:     newKeyedMutex[uint](),
		agentAuthLocks:       newKeyedMutex[uint](),
		ddnsRecordLocks:      newKeyedMutex[uint](),
	}
	// The orchestrator resolves node-imported outbounds against the live panel
	// state (source inbound, external node, or their removal).
	orch.app = a
	a.notifier = newNotificationEngine(a)
	a.customSubscriptions.onNodesChanged = a.pushCustomNodeConsumers
	a.customSubscriptions.onServersChanged = a.pushManagedServers
	hub.AfterDisconnect = func(serverID uint) {
		a.clearLogStreamActive(serverID)
		if a.notifier != nil {
			a.notifier.OnServerOffline(serverID)
		}
	}
	hub.LatestAgentVersion = a.latestAgentVersion
	hub.AfterRegister = func(serverID uint) {
		// onRegister runs in the Agent read pump. Every command that waits for a
		// result must run asynchronously so that pump can receive the response.
		a.runCallback(orch.PushConfigOnReconnect, serverID)
		a.runCallback(a.resumeLogStream, serverID)
		a.runCallback(a.syncLatencyTasksForServer, serverID)
		a.runCallback(a.syncDDNSForServer, serverID)
		if a.notifier != nil {
			a.runCallback(a.notifier.OnServerOnline, serverID)
		}
	}
	hub.AfterLatencyReport = func(serverID uint, samples []protocol.LatencySample, now time.Time) {
		if a.notifier != nil {
			recovered := a.notifier.recordLatencySamplesState(serverID, samples, now)
			if len(recovered) > 0 {
				a.runBackgroundJob(func() {
					a.notifier.notifyLatencyRecovered(serverID, recovered, now)
				})
			}
		}
	}
	hub.AfterStatsCapabilityChange = func(serverID uint) {
		a.runCallback(orch.PushConfigOnReconnect, serverID)
	}
	hub.AfterAddressChange = func(serverID uint) {
		a.runCallback(a.reconcileNodeAddresses, serverID)
		a.runCallback(a.syncDDNSForServer, serverID)
	}
	a.engine = a.routes()
	return a
}

func (a *App) shutdownCtx() context.Context {
	if a != nil && a.orch != nil {
		return a.orch.shutdownCtx()
	}
	return context.Background()
}

// Closing the gate before Wait prevents late registrations from racing shutdown.
func (a *App) runCallback(fn func(uint), id uint) {
	a.callbackMu.Lock()
	defer a.callbackMu.Unlock()
	if !a.closing {
		a.callbackWG.Go(func() { fn(id) })
	}
}

func (a *App) lockServerOperation(serverID uint) func() {
	if a.serverOperations == nil {
		return func() {}
	}
	return a.serverOperations.lock(serverID)
}

// lockAgentAuth serializes short, in-memory/DB credential and WebSocket
// registration state transitions for one server (WS register, install-code
// exchange, token rotation, server deletion). It must never be held across
// long Agent RPCs so a reconnecting Agent cannot deadlock behind a running
// install or update command.
//
// Global lock order: ruleSetMu -> serverOperations -> orch.serverLocks -> agentAuthLocks -> userAccessMu.
func (a *App) lockAgentAuth(serverID uint) func() {
	a.agentAuthInitMu.Lock()
	if a.agentAuthLocks == nil {
		a.agentAuthLocks = newKeyedMutex[uint]()
	}
	locks := a.agentAuthLocks
	a.agentAuthInitMu.Unlock()
	return locks.lock(serverID)
}

// lockServerOperations acquires per-server operation locks in ascending server
// ID order to avoid lock-order inversion across multi-server updates.
func (a *App) lockServerOperations(serverIDs []uint) func() {
	if a.serverOperations == nil || len(serverIDs) == 0 {
		return func() {}
	}
	ids := append([]uint(nil), serverIDs...)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	unlocks := make([]func(), 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		unlocks = append(unlocks, a.serverOperations.lock(id))
	}
	return func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}
}

func (a *App) routes() *gin.Engine {
	if os.Getenv("GIN_MODE") == "" {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	_ = r.SetTrustedProxies(nil)
	r.Use(gin.Recovery(), trustedProxiesMiddleware(a.trustedProxies), requestIDMiddleware(), panelRequestLogger(a.cfg.Subscription.PathPrefix), securityHeadersMiddleware(a.cfg.BaseURL), corsMiddleware(a.cfg.BaseURL, a.cfg.Environment))

	// Public endpoints.
	r.GET("/api/agent/install.sh", a.handleAgentInstallScript)
	r.POST("/api/agent/register", a.exchangeAgentInstallCode)
	r.GET("/api/agent/download", a.handleAgentDownload)
	r.GET("/api/agent/checksum", a.handleAgentChecksum)
	r.GET("/api/agent/ws", a.handleAgentWS)
	r.POST("/api/auth/login", apiNoStoreMiddleware(), a.handleLogin)
	r.GET(a.cfg.Subscription.PathPrefix+"/:token", a.handleSubscription)
	r.GET("/api/health", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	r.GET("/api/ready", a.handleReady)

	// Authenticated user endpoints.
	user := r.Group("/api")
	user.Use(apiNoStoreMiddleware(), a.auth.Middleware())
	{
		user.POST("/auth/logout", a.handleLogout)
		user.GET("/user/me", a.handleMe)
		user.GET("/user/nodes", a.handleUserNodes)
		user.PUT("/user/nodes/rename", a.renameUserNode)
		user.GET("/user/outbounds", a.listUserOutbounds)
		user.POST("/user/outbounds", a.createUserOutbound)
		user.POST("/user/outbounds/preview", a.previewUserOutbound)
		user.GET("/user/inbounds", a.listUserInbounds)
		user.GET("/user/traffic", a.handleUserTraffic)
		user.GET("/user/forwards", a.listUserForwards)
		user.POST("/user/forwards", a.createUserForward)
		user.DELETE("/user/forwards/:forwardID", a.deleteUserForward)
		user.POST("/user/outbounds/import", a.importUserOutbound)
		user.PUT("/user/outbounds/:id/subscription", a.updateUserLandingNodeSubscription)
		user.DELETE("/user/outbounds/:outboundID", a.deleteUserOutbound)
		user.GET("/user/subscription-sync", a.handleSubscriptionSync)
		user.POST("/user/reset-sub", a.handleResetSub)
		user.POST("/user/change-password", a.handleChangePassword)
	}

	// Admin endpoints.
	admin := r.Group("/api/admin")
	admin.Use(apiNoStoreMiddleware(), a.auth.Middleware(), AdminOnly())
	{
		admin.GET("/overview", a.adminOverview)
		admin.GET("/schemas", a.getSchemas)
		admin.GET("/singbox/releases", a.listSingboxReleases)

		admin.GET("/servers", a.listServers)
		admin.GET("/servers/live", a.handleServersLiveSSE)
		admin.POST("/servers", a.createServer)
		admin.PUT("/servers/order", a.updateServerOrder)
		admin.GET("/servers/:id", a.getServer)
		admin.PUT("/servers/:id", a.updateServer)
		admin.POST("/servers/:id/rotate-agent-token", a.rotateAgentToken)
		admin.DELETE("/servers/:id", a.deleteServer)
		admin.POST("/servers/:id/install-singbox", a.installSingbox)
		admin.POST("/servers/install-singbox-jobs", a.startSingboxInstallJob)
		admin.GET("/servers/install-singbox-jobs/:jobID", a.getSingboxInstallJob)
		admin.POST("/servers/:id/uninstall-singbox", a.uninstallSingbox)
		admin.POST("/servers/:id/uninstall-agent", a.uninstallAgent)
		admin.POST("/servers/:id/service", a.serviceAction)
		admin.POST("/servers/:id/update-agent", a.updateAgent)
		admin.POST("/servers/update-all-agents", a.updateAllAgents)
		admin.POST("/servers/update-agent-jobs", a.startAgentUpdateJob)
		admin.GET("/servers/update-agent-jobs/:jobID", a.getAgentUpdateJob)
		admin.GET("/servers/:id/status", a.serverStatus)
		admin.GET("/servers/:id/traffic", a.serverTraffic)
		admin.GET("/servers/:id/traffic/live", a.handleTrafficSSE)
		admin.GET("/servers/:id/host-traffic", a.serverHostTraffic)
		admin.PUT("/servers/:id/host-traffic/config", a.updateServerHostTrafficConfig)
		admin.GET("/servers/:id/latency", a.serverLatency)
		admin.GET("/monitor/settings", a.getMonitorSettings)
		admin.PUT("/monitor/settings", a.updateMonitorSettings)
		admin.GET("/notifications/settings", a.getNotificationSettings)
		admin.PUT("/notifications/settings", a.updateNotificationSettings)
		admin.POST("/notifications/test", a.testNotification)
		admin.GET("/latency-tasks", a.listLatencyTasks)
		admin.POST("/latency-tasks", a.createLatencyTask)
		admin.PUT("/latency-tasks/:id", a.updateLatencyTask)
		admin.DELETE("/latency-tasks/:id", a.deleteLatencyTask)
		admin.GET("/servers/:id/logs", a.serverLogs)
		admin.PUT("/servers/:id/log-level", a.setLogLevel)
		admin.POST("/servers/:id/stream-logs", a.streamLogs)
		admin.GET("/servers/:id/remote-config", a.remoteConfig)
		admin.POST("/servers/:id/apply-config", a.applyServerConfig)
		admin.POST("/servers/:id/apply-raw", a.applyRawConfig)
		admin.POST("/servers/:id/import-config", a.importRemoteConfig)
		admin.POST("/servers/:id/config-mode", a.setConfigMode)
		admin.POST("/servers/:id/config-overlay/reset", a.resetConfigOverlay)
		admin.GET("/servers/:id/node-formats", a.serverNodeFormats)

		admin.GET("/servers/:id/inbounds", a.listInbounds)
		admin.PUT("/servers/:id/inbounds/reorder", a.reorderInbounds)
		admin.POST("/servers/:id/inbounds", a.createInbound)
		admin.PUT("/servers/:id/inbounds/:inboundID", a.updateInbound)
		admin.DELETE("/servers/:id/inbounds/:inboundID", a.deleteInbound)

		admin.GET("/servers/:id/outbound-sources", a.listOutboundSources)
		admin.POST("/servers/:id/outbound-preview", a.previewOutboundImport)
		admin.GET("/servers/:id/outbounds", a.listOutbounds)
		admin.PUT("/servers/:id/outbounds/reorder", a.reorderOutbounds)
		admin.POST("/servers/:id/outbounds", a.createOutbound)
		admin.PUT("/servers/:id/outbounds/:outboundID", a.updateOutbound)
		admin.DELETE("/servers/:id/outbounds/:outboundID", a.deleteOutbound)
		admin.POST("/servers/:id/outbounds/:outboundID/test", a.testOutbound)

		admin.GET("/servers/:id/rules", a.listRules)
		admin.GET("/servers/:id/route-users", a.listServerAuthUsers)
		admin.PUT("/servers/:id/rules/reorder", a.reorderRules)
		admin.POST("/servers/:id/rules", a.createRule)
		admin.PUT("/servers/:id/rules/:ruleID", a.updateRule)
		admin.DELETE("/servers/:id/rules/:ruleID", a.deleteRule)

		admin.GET("/rulesets", a.listSharedRuleSets)
		admin.POST("/rulesets", a.createSharedRuleSet)
		admin.PUT("/rulesets/:rulesetID", a.updateSharedRuleSet)
		admin.DELETE("/rulesets/:rulesetID", a.deleteSharedRuleSet)

		admin.PUT("/servers/:id/final-outbound", a.setFinalOutbound)

		admin.GET("/users", a.listUsers)
		admin.POST("/users", a.createUser)
		admin.GET("/users/:id", a.getUser)
		admin.PUT("/users/:id", a.updateUser)
		admin.GET("/users/:id/access", a.getUserAccess)
		admin.GET("/users/:id/sub-fetches", a.listUserSubscriptionFetches)
		admin.GET("/users/:id/sub-fetch-location", a.userSubscriptionIPLocation)
		admin.GET("/users/:id/traffic", a.userTraffic)
		admin.POST("/users/:id/reset-traffic", a.resetUserTraffic)
		admin.GET("/users/:id/subscription-sync", a.handleAdminUserSubscriptionSync)
		admin.GET("/users/:id/outbounds", a.listAdminUserOutbounds)
		admin.POST("/users/:id/outbounds", a.createAdminUserOutbound)
		admin.DELETE("/users/:id/outbounds/:outboundID", a.deleteAdminUserOutbound)
		admin.GET("/users/:id/forwards", a.listAdminUserForwards)
		admin.DELETE("/users/:id/forwards/:forwardID", a.deleteAdminUserForward)
		admin.PUT("/users/:id/access", a.updateUserAccess)
		admin.DELETE("/users/:id", a.deleteUser)

		// Hand-added external nodes merged into subscriptions (not managed here).
		admin.GET("/custom-nodes", a.listCustomNodes)
		admin.POST("/custom-nodes", a.createCustomNode)
		admin.PUT("/custom-nodes/:id", a.updateCustomNode)
		admin.DELETE("/custom-nodes/:id", a.deleteCustomNode)
		admin.POST("/custom-nodes/batch-delete", a.batchDeleteCustomNodes)
		admin.POST("/custom-nodes/batch-group", a.batchSetCustomNodeGroup)
		admin.GET("/custom-node-subscriptions", a.listCustomNodeSubscriptions)
		admin.POST("/custom-node-subscriptions", a.createCustomNodeSubscription)
		admin.PUT("/custom-node-subscriptions/:id", a.updateCustomNodeSubscription)
		admin.DELETE("/custom-node-subscriptions/:id", a.deleteCustomNodeSubscription)
		admin.POST("/custom-node-subscriptions/:id/sync", a.syncCustomNodeSubscription)

		admin.GET("/ddns/providers", a.listDDNSProviders)
		admin.POST("/ddns/providers", a.createDDNSProvider)
		admin.PUT("/ddns/providers/:id", a.updateDDNSProvider)
		admin.DELETE("/ddns/providers/:id", a.deleteDDNSProvider)
		admin.POST("/ddns/providers/test", a.testDDNSProviderPayload)
		admin.POST("/ddns/providers/:id/test", a.testDDNSProviderByID)
		admin.GET("/ddns/records", a.listDDNSRecords)
		admin.POST("/ddns/records", a.createDDNSRecord)
		admin.POST("/ddns/records/batch", a.batchCreateDDNSRecords)
		admin.PUT("/ddns/records/:id", a.updateDDNSRecord)
		admin.DELETE("/ddns/records/:id", a.deleteDDNSRecord)
		admin.POST("/ddns/records/:id/sync", a.syncDDNSRecordNow)

		admin.GET("/events", a.listPanelEvents)
		admin.DELETE("/events", a.clearPanelEvents)

		// Panel maintenance: report/update the panel's own version and export
		// a full data backup (SQLite DB + jwt_secret) for migration.
		admin.GET("/maintenance/info", a.maintenanceInfo)
		admin.POST("/maintenance/update", a.selfUpdate)
		admin.GET("/maintenance/releases", a.maintenanceReleases)
		admin.GET("/maintenance/backup", a.downloadBackup)
		admin.POST("/maintenance/restore", a.restoreBackup)
		admin.GET("/maintenance/onedrive", a.oneDriveStatus)
		admin.POST("/maintenance/onedrive/auth/start", a.startOneDriveAuth)
		admin.POST("/maintenance/onedrive/auth/:sessionID/poll", a.pollOneDriveAuth)
		admin.POST("/maintenance/onedrive/sync", a.syncOneDriveBackup)
		admin.GET("/maintenance/onedrive/backups/:id/download", a.downloadOneDriveBackup)
		admin.POST("/maintenance/onedrive/backups/:id/restore", a.restoreOneDriveBackup)
		admin.DELETE("/maintenance/onedrive/backups/:id", a.deleteOneDriveBackup)
	}

	a.mountFrontend(r)
	return r
}

// handleReady reports whether the process can serve database-backed requests.
// Liveness intentionally remains a static /api/health response so an external
// supervisor does not restart the process solely because its database has a
// transient outage.
func (a *App) handleReady(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()

	if a.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"ok": false, "error": "database unavailable"})
		return
	}
	sqlDB, err := a.db.DB()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"ok": false, "error": "database unavailable"})
		return
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"ok": false, "error": "database unavailable"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// webDir resolves the fallback disk frontend directory from config (used only
// when the binary does not carry embedded frontend assets, e.g. local dev/tests).
func (a *App) webDir() string {
	return a.cfg.WebDir
}

// frontendFS returns the embedded frontend filesystem when present, ensuring
// single-binary builds always serve their own matching UI regardless of stale
// web_dir values left in older panel.yaml files.
func (a *App) frontendFS() fs.FS {
	if a.embeddedWebFS != nil {
		return a.embeddedWebFS
	}
	if fsys, ok := assets.WebFS(); ok {
		return fsys
	}
	return nil
}

// agentsFS returns the embedded agent filesystem when present, along with
// whether checksums may be cached globally.
func (a *App) agentsFS() (fs.FS, bool) {
	if a.embeddedAgentsFS != nil {
		return a.embeddedAgentsFS, false
	}
	if fsys, ok := assets.AgentsFS(); ok {
		return fsys, true
	}
	return nil, false
}

func serveFSFile(c *gin.Context, fsys fs.FS, name string) {
	f, err := fsys.Open(name)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		c.Status(http.StatusNotFound)
		return
	}
	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(c.Writer, c.Request, name, info.ModTime(), rs)
		return
	}
	data, err := io.ReadAll(f)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	http.ServeContent(c.Writer, c.Request, name, info.ModTime(), bytes.NewReader(data))
}

func (a *App) mountFrontend(r *gin.Engine) {
	fsys := a.frontendFS()
	dir := a.webDir()

	// Go's built-in MIME table has no entry for .webmanifest, so without this
	// http.ServeContent falls back to content sniffing and serves the manifest
	// as text/plain. Browsers then reject it and the app never becomes
	// installable. AddExtensionType is safe to call unconditionally.
	if err := mime.AddExtensionType(".webmanifest", "application/manifest+json"); err != nil {
		log.Printf("cannot register webmanifest MIME type: %v", err)
	}

	if fsys != nil {
		for _, staticDir := range []string{"assets", "logos"} {
			if info, err := fs.Stat(fsys, staticDir); err == nil && info.IsDir() {
				if sub, err := fs.Sub(fsys, staticDir); err == nil {
					r.StaticFS("/"+staticDir, noDirListingFS{fs: http.FS(sub)})
				}
			}
		}
	} else {
		for _, staticDir := range []string{"assets", "logos"} {
			path := filepath.Join(dir, staticDir)
			if dirExists(path) {
				r.StaticFS("/"+staticDir, noDirListingFS{fs: http.Dir(path)})
			}
		}
	}
	// Root-level files live next to index.html in the built dist and must be
	// served verbatim — the NoRoute fallback would otherwise answer with
	// index.html and the browser would never see the icon, manifest or worker.
	rootFiles := []struct {
		name string
		// cacheControl is empty for files that keep the previous behaviour
		// (no explicit header, so the browser applies heuristic freshness).
		cacheControl string
	}{
		{name: "favicon.svg"},
		{name: "favicon-32x32.png"},
		{name: "apple-touch-icon.png"},
		// PWA entry points, revalidated on every load. None of them is
		// content-hashed, so a long max-age would strand an installed app on an
		// outdated worker (delaying an in-place upgrade by up to 24h) or on a
		// manifest still pointing at icons the new build replaced.
		{name: "manifest.webmanifest", cacheControl: "no-cache"},
		{name: "sw.js", cacheControl: "no-cache"},
		{name: "icon-192.png", cacheControl: "no-cache"},
		{name: "icon-512.png", cacheControl: "no-cache"},
		{name: "icon-maskable-192.png", cacheControl: "no-cache"},
		{name: "icon-maskable-512.png", cacheControl: "no-cache"},
	}
	for _, file := range rootFiles {
		file := file
		if fsys != nil {
			info, err := fs.Stat(fsys, file.name)
			if err != nil || info.IsDir() {
				continue
			}
			serve := func(c *gin.Context) {
				if file.cacheControl != "" {
					c.Header("Cache-Control", file.cacheControl)
				}
				serveFSFile(c, fsys, file.name)
			}
			r.GET("/"+file.name, serve)
			r.HEAD("/"+file.name, serve)
			continue
		}
		path := filepath.Join(dir, file.name)
		if !fileExists(path) {
			continue
		}
		// sw.js in particular must never fall through to the SPA catch-all: a
		// worker script is parsed as JavaScript, so an HTML response makes
		// registration fail and silently disables installation for the origin.
		serve := func(c *gin.Context) {
			if file.cacheControl != "" {
				c.Header("Cache-Control", file.cacheControl)
			}
			c.File(path)
		}
		r.GET("/"+file.name, serve)
		// gin does not infer HEAD from GET, and net/http drops the body of a
		// HEAD response for us.
		r.HEAD("/"+file.name, serve)
	}
	r.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api") {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		if fsys != nil {
			if info, err := fs.Stat(fsys, "index.html"); err == nil && !info.IsDir() {
				c.Header("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
				c.Header("Pragma", "no-cache")
				c.Header("Expires", "0")
				serveFSFile(c, fsys, "index.html")
				return
			}
		}
		index := filepath.Join(dir, "index.html")
		if fileExists(index) {
			// The SPA entry selects content-hashed JavaScript bundles. Never cache
			// index.html itself, otherwise a long-lived admin tab can keep loading an
			// obsolete Users chunk after an in-place deployment.
			c.Header("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
			c.Header("Pragma", "no-cache")
			c.Header("Expires", "0")
			c.File(index)
			return
		}
		c.String(http.StatusOK,
			"SingBox Panel backend is running.\nBuild the frontend: cd web && npm ci && npm run build")
	})
}

const (
	panelHTTPShutdownTimeout = 10 * time.Second
	panelHubDrainTimeout     = 2 * time.Second
	panelWorkerDrainTimeout  = 6 * time.Second
)

// Run starts the reconciler and HTTP server, shutting down when ctx is cancelled.
func (a *App) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", a.cfg.Listen)
	if err != nil {
		return err
	}
	return a.runWithListener(ctx, ln)
}

func (a *App) runWithListener(ctx context.Context, ln net.Listener) error {
	ResetServersOffline(a.db)

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	if a.orch != nil {
		a.orch.SetShutdownContext(runCtx)
	}

	var bgWG sync.WaitGroup
	startBG := func(fn func()) {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			fn()
		}()
	}
	if a.host != nil {
		startBG(func() { a.host.run(runCtx) })
	}
	if a.hub != nil && a.hub.traffic != nil {
		startBG(func() { a.hub.traffic.run(runCtx) })
	}
	rec := NewReconciler(a.db, func(serverIDs []uint) { a.refreshUserProxyAccess(serverIDs) })
	rec.location = a.location
	rec.flushTraffic = a.flushTraffic
	if a.hub != nil {
		rec.isOnline = a.hub.IsOnline
	}
	startBG(func() { rec.Run(runCtx) })
	if a.customSubscriptions != nil {
		startBG(func() { a.customSubscriptions.run(runCtx) })
	}
	startBG(func() { a.runOneDriveBackupScheduler(runCtx) })
	if a.notifier != nil {
		startBG(func() { a.notifier.run(runCtx) })
	}

	srv := newPanelHTTPServer(ln.Addr().String(), a.engine)
	srv.BaseContext = func(net.Listener) context.Context { return runCtx }

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-runCtx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), panelHTTPShutdownTimeout)
		defer cancel()
		if shutErr := srv.Shutdown(shutCtx); shutErr != nil && !errors.Is(shutErr, context.Canceled) {
			log.Printf("panel: http shutdown: %v", shutErr)
		}
	}()

	log.Printf("panel listening on %s (base URL %s)", ln.Addr().String(), a.cfg.BaseURL)
	err := srv.Serve(ln)
	// Always cancel runCtx so Serve failures also trigger shutdown of
	// background workers instead of leaking goroutines.
	a.callbackMu.Lock()
	a.closing = true
	a.callbackMu.Unlock()
	cancelRun()

	// 1. Wait for HTTP/SSE handlers to finish draining before closing Hub/DB.
	<-shutdownDone

	// 2. Stop log sessions and close active Agent WebSocket connections.
	a.stopLogSessions()
	if a.hub != nil {
		hubCtx, cancelHub := context.WithTimeout(context.Background(), panelHubDrainTimeout)
		a.hub.CloseAndWait(hubCtx)
		cancelHub()
	}

	// 3. Wait for all background workers to exit within the remaining budget.
	bgDone := make(chan struct{})
	go func() {
		a.callbackWG.Wait()
		bgWG.Wait()
		close(bgDone)
	}()
	drainTimer := time.NewTimer(panelWorkerDrainTimeout)
	select {
	case <-bgDone:
		drainTimer.Stop()
	case <-drainTimer.C:
		log.Printf("panel: timed out waiting for background workers to exit")
	}

	// 4. Persist buffered traffic history before closing the database.
	a.flushTraffic()

	// 5. Close SQL DB last after all request handlers and workers have stopped.
	if a.db != nil {
		if sqlDB, dbErr := a.db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// flushTraffic writes buffered traffic history so reads include it.
func (a *App) flushTraffic() {
	if a.hub == nil || a.hub.traffic == nil {
		return
	}
	if err := a.hub.traffic.flush(); err != nil {
		log.Printf("traffic: flush history: %v", err)
	}
}

const (
	panelReadHeaderTimeout = 10 * time.Second
	panelReadTimeout       = 30 * time.Second
	panelIdleTimeout       = 60 * time.Second
)

func newPanelHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: panelReadHeaderTimeout,
		ReadTimeout:       panelReadTimeout,
		IdleTimeout:       panelIdleTimeout,
		MaxHeaderBytes:    1 << 20,
	}
}

func (a *App) allowWSHandshake(key string, now time.Time) time.Duration {
	a.wsLimiterMu.Lock()
	if a.wsLimiter == nil {
		a.wsLimiter = newWSHandshakeLimiter()
	}
	limiter := a.wsLimiter
	a.wsLimiterMu.Unlock()
	return limiter.allow(key, now)
}

func (a *App) allowUserOutboundImport(userID uint, now time.Time) time.Duration {
	a.userImportLimiterMu.Lock()
	if a.userImportLimiter == nil {
		a.userImportLimiter = newUserOutboundImportLimiter()
	}
	limiter := a.userImportLimiter
	a.userImportLimiterMu.Unlock()
	return limiter.allow(userID, now)
}

type noDirListingFS struct {
	fs http.FileSystem
}

func (n noDirListingFS) Open(name string) (http.File, error) {
	f, err := n.fs.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, os.ErrNotExist
	}
	return f, nil
}

func panelRequestLogger(subscriptionPrefix string) gin.HandlerFunc {
	prefix := strings.TrimRight(urlpath.Clean("/"+subscriptionPrefix), "/") + "/"
	return gin.LoggerWithConfig(gin.LoggerConfig{
		SkipQueryString: true,
		Skip: func(c *gin.Context) bool {
			return subscriptionRequestPath(c.Request.URL.Path, prefix)
		},
		Formatter: func(param gin.LogFormatterParams) string {
			ip := param.ClientIP
			if v, ok := param.Keys["client_ip"].(string); ok && v != "" {
				ip = v
			}
			reqID, _ := param.Keys["request_id"].(string)
			return fmt.Sprintf("[PANEL] %s | %3d | %13v | %15s | %-7s %q | req_id=%s %s\n",
				param.TimeStamp.Format("2006/01/02 - 15:04:05"),
				param.StatusCode,
				param.Latency,
				ip,
				param.Method,
				param.Path,
				reqID,
				param.ErrorMessage,
			)
		},
	})
}

func subscriptionRequestPath(rawPath, prefix string) bool {
	if rawPath == "" {
		return false
	}
	cleanPrefix := strings.TrimRight(urlpath.Clean("/"+prefix), "/") + "/"
	cleanPath := urlpath.Clean("/" + rawPath)
	return strings.HasPrefix(cleanPath, cleanPrefix)
}

func corsMiddleware(baseURL, environment string) gin.HandlerFunc {
	allowedOrigin := originFromBaseURL(baseURL)
	return func(c *gin.Context) {
		requestOrigin := strings.TrimSpace(c.GetHeader("Origin"))
		if requestOrigin != "" {
			c.Header("Vary", "Origin")
			normalizedOrigin := normalizeOriginHeader(requestOrigin)
			if (normalizedOrigin != "" && normalizedOrigin == allowedOrigin) || (strings.EqualFold(environment, "development") && isLoopbackOrigin(requestOrigin)) {
				c.Header("Access-Control-Allow-Origin", requestOrigin)
				c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Panel-Session")
			} else {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

func isLoopbackOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
		return false
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(strings.Trim(u.Hostname(), "[]"))
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func normalizeOriginURL(u *url.URL) string {
	if u == nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ""
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		return scheme + "://" + host + ":" + port
	}
	return scheme + "://" + host
}

func normalizeOriginHeader(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	return normalizeOriginURL(u)
}

func originFromBaseURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return normalizeOriginURL(u)
}

func apiNoStoreMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.Next()
	}
}

func securityHeadersMiddleware(baseURL string) gin.HandlerFunc {
	secureOrigin := strings.HasPrefix(originFromBaseURL(baseURL), "https://")
	return func(c *gin.Context) {
		c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; font-src 'self' data:; object-src 'none'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		if secureOrigin {
			c.Header("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "strict-origin-when-cross-origin")
		c.Next()
	}
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}
