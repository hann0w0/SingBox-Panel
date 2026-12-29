package panel

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Panel self-maintenance: report the running version, update the panel binary
// in place (binary/systemd installs only), and export a full data backup.
//
// The binary swap cannot happen inside this process: the systemd unit confines
// writes to the install dir (ProtectSystem=full makes /usr/local/bin read-only)
// and restarting the service would kill the very process doing the copy. Both
// problems are solved by handing the work to a transient `systemd-run` unit,
// which runs outside our sandbox and outlives our restart.

const (
	githubRepo      = "hann0w0/SingBox-Panel"
	serviceUnitName = "singbox-panel"
	serviceUnitPath = "/etc/systemd/system/singbox-panel.service"
	updateSubdir    = ".update" // under the install dir; holds one transactional release bundle
	maxUpdateAsset  = 256 << 20
)

// httpGetGitHub issues a GET with our User-Agent and returns the response on a
// 2xx; the caller closes Body. Centralizes the request boilerplate shared by
// the release lookup, binary download, and checksum fetch.
func httpGetGitHub(rawURL string, timeout time.Duration) (*http.Response, error) {
	return httpGetGitHubContext(context.Background(), rawURL, timeout)
}

func httpGetGitHubContext(ctx context.Context, rawURL string, timeout time.Duration) (*http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	client := &http.Client{Timeout: timeout}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "singbox-panel")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

// sqliteDBPath returns the configured SQLite file path and whether this is a
// file-backed SQLite deployment — the only kind backup/restore/self-update
// support. Callers phrase their own user-facing message on false.
func (a *App) sqliteDBPath() (string, bool) {
	if d := strings.TrimSpace(a.cfg.Database.Driver); d != "" && !strings.EqualFold(d, "sqlite") {
		return "", false
	}
	p := sqliteFilePath(a.cfg.Database.DSN)
	return p, p != ""
}

func (a *App) installDir() string {
	dbPath, ok := a.sqliteDBPath()
	if !ok {
		return ""
	}
	return installDirFromDSN(dbPath)
}

var (
	panelReleaseTag     string
	panelReleaseAt      time.Time
	panelReleaseMutex   sync.Mutex
	panelReleaseFetchMu sync.Mutex
	panelReleaseURL     = "https://api.github.com/repos/" + githubRepo + "/releases/latest"
)

const panelUpdateLockLifetime = 30 * time.Minute

// tryMaintenanceLock also covers the detached helper's verification window in
// a newly restarted panel, whose in-memory mutex starts out unlocked.
func (a *App) tryMaintenanceLock() bool {
	if !a.selfUpdating.TryLock() {
		return false
	}
	if installDir := a.installDir(); installDir != "" {
		info, err := os.Stat(filepath.Join(installDir, updateSubdir, ".active"))
		if (err == nil && time.Since(info.ModTime()) <= panelUpdateLockLifetime) ||
			(err != nil && !errors.Is(err, os.ErrNotExist)) {
			a.selfUpdating.Unlock()
			return false
		}
	}
	return true
}

func (a *App) tryMaintenanceRequest(c *gin.Context) (func(), bool) {
	if !a.tryMaintenanceLock() {
		c.JSON(http.StatusConflict, gin.H{"error": "已有维护任务正在进行"})
		return func() {}, false
	}
	return a.selfUpdating.Unlock, true
}

// A detached helper can fail before stopping its parent panel (for example,
// while copying the old executable). The helper owns .active until it has
// finished all rollback/status writes; only its removal releases this mutex.
func (a *App) releaseMaintenanceAfterDetachedUpdate(lockPath string) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		info, err := os.Stat(lockPath)
		if errors.Is(err, os.ErrNotExist) {
			a.selfUpdating.Unlock()
			return
		}
		if err == nil && time.Since(info.ModTime()) > panelUpdateLockLifetime {
			_ = os.Remove(lockPath)
			a.selfUpdating.Unlock()
			return
		}
		<-ticker.C
	}
}

// latestPanelRelease returns the newest release tag from GitHub. Automatic
// page loads reuse a short five-minute cache; an explicit refresh bypasses it
// so a release published after the panel started is visible without a restart.
func latestPanelRelease(refresh bool) (string, error) {
	return latestPanelReleaseContext(context.Background(), refresh)
}

func latestPanelReleaseContext(ctx context.Context, refresh bool) (string, error) {
	panelReleaseMutex.Lock()
	if !refresh && time.Since(panelReleaseAt) < 5*time.Minute && panelReleaseTag != "" {
		tag := panelReleaseTag
		panelReleaseMutex.Unlock()
		return tag, nil
	}
	panelReleaseMutex.Unlock()

	panelReleaseFetchMu.Lock()
	defer panelReleaseFetchMu.Unlock()

	panelReleaseMutex.Lock()
	if !refresh && time.Since(panelReleaseAt) < 5*time.Minute && panelReleaseTag != "" {
		tag := panelReleaseTag
		panelReleaseMutex.Unlock()
		return tag, nil
	}
	releaseURL := panelReleaseURL
	panelReleaseMutex.Unlock()

	resp, err := httpGetGitHubContext(ctx, releaseURL, 8*time.Second)
	if err != nil {
		return "", fmt.Errorf("访问 GitHub 失败：%w", err)
	}
	defer resp.Body.Close()
	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		return "", fmt.Errorf("解析 Release 失败：%w", err)
	}
	if rel.TagName == "" {
		return "", fmt.Errorf("release 无 tag_name")
	}
	panelReleaseMutex.Lock()
	panelReleaseTag = rel.TagName
	panelReleaseAt = time.Now()
	panelReleaseMutex.Unlock()
	return rel.TagName, nil
}

// selfUpdateSupported reports whether an in-place binary update is possible on
// this host. Non-systemd systems get a reason string the UI shows instead of
// the update button.
func selfUpdateSupported() (bool, string) {
	if panelDeployment() == "docker" {
		return false, "Docker 部署请更新镜像并重建容器；数据卷会保留，升级前请先下载备份"
	}
	if runtime.GOOS != "linux" {
		return false, "仅 Linux 二进制部署支持面板自更新"
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return false, "未检测到 systemd，无法执行面板自更新"
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return false, "未找到 systemctl"
	}
	if _, err := exec.LookPath("systemd-run"); err != nil {
		return false, "未找到 systemd-run"
	}
	if _, curlErr := exec.LookPath("curl"); curlErr != nil {
		if _, wgetErr := exec.LookPath("wget"); wgetErr != nil {
			return false, "未找到 curl 或 wget，无法验证更新后服务健康状态"
		}
	}
	if _, err := os.Stat(serviceUnitPath); err != nil {
		return false, "未检测到 singbox-panel systemd 服务单元，请用 install.sh 修复安装"
	}
	if os.Geteuid() != 0 {
		return false, "面板已使用低权限账户运行；请重新执行 install.sh 完成事务化更新"
	}
	return true, ""
}

// The official image declares its deployment mode explicitly. Do not infer it
// from cgroups: those formats vary across container runtimes and host versions.
func panelDeployment() string {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("SINGBOX_PANEL_DEPLOYMENT")), "docker") {
		return "docker"
	}
	return "binary"
}

// GET /api/admin/maintenance/info — running version, latest release, and
// whether in-place self-update is available on this host.
func (a *App) maintenanceInfo(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	supported, reason := selfUpdateSupported()
	driver := a.cfg.Database.Driver
	if driver == "" {
		driver = "sqlite"
	}
	refresh := c.Query("refresh") == "1" || strings.EqualFold(c.Query("refresh"), "true")
	resp := gin.H{
		"deployment":          panelDeployment(),
		"current_version":     a.version,
		"current_commit":      a.commit,
		"source_branch":       "main",
		"has_update":          false,
		"update_supported":    supported,
		"reinstall_supported": supported,
		"instance_id":         a.startedAt.UTC().Format(time.RFC3339Nano),
		"db_driver":           driver,
		"uptime_seconds":      int64(time.Since(a.startedAt).Seconds()),
	}
	if !supported {
		resp["update_reason"] = reason
	}
	if installDir := a.installDir(); installDir != "" {
		if operation, err := readPanelUpdateOperation(filepath.Join(installDir, updateSubdir, "result.json")); err == nil {
			resp["update_operation"] = operation
		}
	}
	// The latest-release lookup is best-effort: a rate-limited or offline API
	// must not blank out the version card.
	if latest, err := latestPanelReleaseContext(c.Request.Context(), refresh); err == nil {
		resp["latest_version"] = latest
		// A newer release is reported even where in-place update is unsupported;
		// update_supported decides whether the UI can act on it.
		resp["has_update"] = latest != "" && compareVersions(latest, a.version) > 0
	} else {
		resp["latest_error"] = err.Error()
	}
	if source, err := latestPanelSourceCommitContext(c.Request.Context(), refresh); err == nil {
		resp["latest_source_commit"] = source.Commit
		if source.Committed != "" {
			resp["latest_source_committed_at"] = source.Committed
		}
		if source.Message != "" {
			resp["latest_source_message"] = source.Message
		}
		if a.commit == source.Commit {
			resp["source_status"] = "current"
			resp["source_ahead"] = 0
			resp["source_behind"] = 0
			resp["source_has_update"] = false
		} else if status, ahead, behind, err := comparePanelSourceCached(c.Request.Context(), a.commit, source.Commit, refresh); err == nil {
			resp["source_status"] = status
			resp["source_ahead"] = ahead
			resp["source_behind"] = behind
			resp["source_has_update"] = status == "behind"
		} else {
			resp["source_status"] = "unknown"
			resp["source_error"] = err.Error()
		}
	} else {
		resp["source_status"] = "unknown"
		resp["source_error"] = err.Error()
	}
	c.JSON(http.StatusOK, resp)
}

// sameVersion compares tags tolerant of a leading v.
func sameVersion(a, b string) bool {
	return strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v")
}

// compareVersions orders vMAJOR.MINOR.PATCH tags numerically, ordering standard
// pre-release suffixes (alpha/beta/rc/pre) before their corresponding final
// release while treating build metadata, edge hashes, and post-release tags as
// equal within the same triplet. Unparseable versions compare equal.
func compareVersions(a, b string) int {
	pa, preA, okA := parseVersionTag(a)
	pb, preB, okB := parseVersionTag(b)
	if !okA || !okB {
		return 0
	}
	for i := range pa {
		if pa[i] != pb[i] {
			if pa[i] > pb[i] {
				return 1
			}
			return -1
		}
	}
	isPreA := isSemverPrerelease(preA)
	isPreB := isSemverPrerelease(preB)
	if !isPreA && !isPreB {
		return 0
	}
	if isPreA && !isPreB {
		if preB == "" {
			return -1
		}
		return 0
	}
	if !isPreA && isPreB {
		if preA == "" {
			return 1
		}
		return 0
	}
	return comparePrereleaseIdentifiers(preA, preB)
}

func parseVersionTag(v string) ([3]int, string, bool) {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	pre := ""
	if i := strings.IndexByte(v, '-'); i >= 0 {
		pre = v[i+1:]
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, "", false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return out, "", false
		}
		out[i] = n
	}
	return out, pre, true
}

func isSemverPrerelease(pre string) bool {
	lower := strings.ToLower(strings.TrimSpace(pre))
	for _, prefix := range []string{"alpha", "beta", "rc", "pre"} {
		if !strings.HasPrefix(lower, prefix) {
			continue
		}
		rest := lower[len(prefix):]
		if rest == "" || rest[0] == '.' || rest[0] == '-' || (rest[0] >= '0' && rest[0] <= '9') {
			return true
		}
	}
	return false
}

func comparePrereleaseIdentifiers(a, b string) int {
	split := func(s string) []string {
		return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return r == '.' || r == '-'
		})
	}
	ta, tb := split(a), split(b)
	for i := 0; i < len(ta) && i < len(tb); i++ {
		if ta[i] == tb[i] {
			continue
		}
		na, errA := strconv.Atoi(ta[i])
		nb, errB := strconv.Atoi(tb[i])
		if errA == nil && errB == nil {
			if na > nb {
				return 1
			}
			return -1
		}
		if ta[i] > tb[i] {
			return 1
		}
		return -1
	}
	switch {
	case len(ta) > len(tb):
		return 1
	case len(ta) < len(tb):
		return -1
	default:
		return 0
	}
}

type panelUpdateOperation struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func readPanelUpdateOperation(path string) (panelUpdateOperation, error) {
	var operation panelUpdateOperation
	f, err := os.Open(path)
	if err != nil {
		return operation, err
	}
	defer f.Close()
	if err := json.NewDecoder(io.LimitReader(f, 4096)).Decode(&operation); err != nil {
		return operation, err
	}
	if operation.ID == "" {
		return operation, errors.New("update operation has no ID")
	}
	switch operation.Status {
	case "running", "succeeded", "rolled_back", "failed":
		return operation, nil
	default:
		return operation, errors.New("invalid update operation status")
	}
}

func writePanelUpdateOperation(path string, operation panelUpdateOperation) error {
	raw, err := json.Marshal(operation)
	if err != nil {
		return err
	}
	temp := path + ".new"
	defer os.Remove(temp)
	if err := os.WriteFile(temp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

// GET /api/admin/maintenance/backup — stream a .tar.gz containing a consistent
// SQLite snapshot plus the resolved jwt_secret. Restoring this on another host
// and pointing the same domain at it lets every agent reconnect automatically:
// agents authenticate with per-server tokens stored in the database, and user
// sessions survive because the jwt_secret is preserved.
func (a *App) downloadBackup(c *gin.Context) {
	if _, ok := a.sqliteDBPath(); !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "仅 SQLite 部署支持一键备份"})
		return
	}
	if !a.tryMaintenanceLock() {
		c.JSON(http.StatusConflict, gin.H{"error": "已有维护任务正在进行"})
		return
	}
	maintenanceUnlocked := false
	defer func() {
		if !maintenanceUnlocked {
			a.selfUpdating.Unlock()
		}
	}()
	archivePath, archiveName, cleanup, err := a.createBackupArchive()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// The archive is now an immutable private snapshot. Release the maintenance
	// gate before streaming it to a slow client; a later restore/update cannot
	// alter this already-created file.
	a.selfUpdating.Unlock()
	maintenanceUnlocked = true
	defer cleanup()

	c.Header("Cache-Control", "no-store")
	c.Header("Content-Type", "application/gzip")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, archiveName))
	f, err := os.Open(archivePath)
	if err != nil {
		c.Error(err)
		return
	}
	defer f.Close()
	_, _ = io.Copy(c.Writer, f)
}

// createBackupArchive creates the same data-only archive exposed by the
// download endpoint. Keeping archive creation separate lets the OneDrive
// integration upload exactly this file without including binaries or runtime
// directories.
func (a *App) createBackupArchive() (archivePath, archiveName string, cleanup func(), err error) {
	cleanup = func() {}
	dbPath, ok := a.sqliteDBPath()
	if !ok {
		return "", "", cleanup, fmt.Errorf("仅 SQLite 部署支持一键备份")
	}

	// Keep the snapshot beside the database instead of /tmp. Hardened services
	// may cap /tmp, while the data directory is the storage whose free
	// space actually determines whether a database backup can succeed.
	snapDir, err := os.MkdirTemp(filepath.Dir(dbPath), ".sbpanel-backup-")
	if err != nil {
		return "", "", cleanup, fmt.Errorf("创建临时目录失败：%w", err)
	}
	cleanup = func() { _ = os.RemoveAll(snapDir) }
	snapPath := filepath.Join(snapDir, "singbox-panel.db")
	quoted := strings.ReplaceAll(snapPath, "'", "''")
	if err := a.db.Exec("VACUUM INTO '" + quoted + "'").Error; err != nil {
		cleanup()
		return "", "", func() {}, fmt.Errorf("生成数据库快照失败：%w", err)
	}
	if err := os.Chmod(snapPath, 0o600); err != nil {
		cleanup()
		return "", "", func() {}, fmt.Errorf("保护数据库快照失败：%w", err)
	}

	archiveName = fmt.Sprintf("singbox-panel-backup-%s.tar.gz", time.Now().Format("20060102-150405"))
	archivePath = filepath.Join(snapDir, archiveName)
	f, err := os.Create(archivePath)
	if err != nil {
		cleanup()
		return "", "", func() {}, fmt.Errorf("创建备份归档失败：%w", err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		cleanup()
		return "", "", func() {}, fmt.Errorf("保护备份归档失败：%w", err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	closeArchive := func() error {
		if err := tw.Close(); err != nil {
			_ = f.Close()
			return err
		}
		if err := gz.Close(); err != nil {
			_ = f.Close()
			return err
		}
		return f.Close()
	}

	if err := addFileToTar(tw, snapPath, "singbox-panel.db"); err != nil {
		_ = closeArchive()
		cleanup()
		return "", "", func() {}, fmt.Errorf("写入数据库快照失败：%w", err)
	}

	secret, err := ResolveJWTSecret(a.cfg)
	if err != nil || isWeakSecret(secret) {
		_ = closeArchive()
		cleanup()
		if err != nil {
			return "", "", func() {}, fmt.Errorf("读取会话密钥失败：%w", err)
		}
		return "", "", func() {}, fmt.Errorf("会话密钥不符合安全要求，拒绝生成不完整备份")
	}
	content := secret + "\n"
	hdr := &tar.Header{Name: "jwt_secret", Mode: 0o600, Size: int64(len(content))}
	if err := tw.WriteHeader(hdr); err != nil {
		_ = closeArchive()
		cleanup()
		return "", "", func() {}, fmt.Errorf("写入会话密钥失败：%w", err)
	}
	if _, err := io.WriteString(tw, content); err != nil {
		_ = closeArchive()
		cleanup()
		return "", "", func() {}, fmt.Errorf("写入会话密钥失败：%w", err)
	}

	databaseSHA256, err := hashFile(snapPath)
	if err != nil {
		_ = closeArchive()
		cleanup()
		return "", "", func() {}, fmt.Errorf("计算数据库校验值失败：%w", err)
	}
	snapshotDB, err := openSQLiteReadOnly(snapPath)
	if err != nil {
		_ = closeArchive()
		cleanup()
		return "", "", func() {}, fmt.Errorf("读取数据库快照失败：%w", err)
	}
	credentials, credentialErr := calculateCredentialFingerprint(snapshotDB)
	schemaVersion, schemaErr := schemaVersionInDB(snapshotDB)
	if sqlDB, closeErr := snapshotDB.DB(); closeErr == nil {
		_ = sqlDB.Close()
	}
	if credentialErr != nil {
		_ = closeArchive()
		cleanup()
		return "", "", func() {}, fmt.Errorf("计算节点凭据校验值失败：%w", credentialErr)
	}
	if !credentials.Available {
		_ = closeArchive()
		cleanup()
		return "", "", func() {}, fmt.Errorf("数据库中存在缺少稳定种子的用户，无法生成安全备份")
	}
	if schemaErr != nil {
		_ = closeArchive()
		cleanup()
		return "", "", func() {}, fmt.Errorf("读取数据库版本失败：%w", schemaErr)
	}
	if schemaVersion == 0 {
		// A normally-started panel always has the migration ledger. This fallback
		// only covers manually-created compatible databases and test fixtures.
		schemaVersion = currentSchemaVersion()
	}
	metadataRaw, err := json.MarshalIndent(backupMetadata{
		FormatVersion: backupFormatVersion, PanelVersion: a.version,
		SchemaVersion: schemaVersion, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		DatabaseDriver: "sqlite", DatabaseSHA256: databaseSHA256, BaseURL: a.cfg.BaseURL,
		CredentialVersion: backupCredentialVersion, CredentialCount: credentials.Count,
		CredentialSHA256: credentials.SHA256,
	}, "", "  ")
	if err != nil {
		_ = closeArchive()
		cleanup()
		return "", "", func() {}, fmt.Errorf("生成备份元数据失败：%w", err)
	}
	metadataRaw = append(metadataRaw, '\n')
	metadataHeader := &tar.Header{Name: "backup.json", Mode: 0o600, Size: int64(len(metadataRaw))}
	if err := tw.WriteHeader(metadataHeader); err != nil {
		_ = closeArchive()
		cleanup()
		return "", "", func() {}, fmt.Errorf("写入备份元数据失败：%w", err)
	}
	if _, err := tw.Write(metadataRaw); err != nil {
		_ = closeArchive()
		cleanup()
		return "", "", func() {}, fmt.Errorf("写入备份元数据失败：%w", err)
	}

	manifest := backupManifest(a.version, a.cfg.BaseURL)
	mh := &tar.Header{Name: "MANIFEST.txt", Mode: 0o644, Size: int64(len(manifest))}
	if err := tw.WriteHeader(mh); err != nil {
		_ = closeArchive()
		cleanup()
		return "", "", func() {}, fmt.Errorf("写入备份清单失败：%w", err)
	}
	if _, err := io.WriteString(tw, manifest); err != nil {
		_ = closeArchive()
		cleanup()
		return "", "", func() {}, fmt.Errorf("写入备份清单失败：%w", err)
	}
	if err := closeArchive(); err != nil {
		cleanup()
		return "", "", func() {}, fmt.Errorf("关闭备份归档失败：%w", err)
	}
	return archivePath, archiveName, cleanup, nil
}

func addFileToTar(tw *tar.Writer, path, nameInTar string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	hdr := &tar.Header{Name: nameInTar, Mode: 0o600, Size: info.Size()}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

func backupManifest(version, baseURL string) string {
	return strings.Join([]string{
		"SingBox Panel 数据备份",
		"导出时间: " + time.Now().Format(time.RFC3339),
		"面板版本: " + version,
		"面板域名: " + baseURL,
		"",
		"内容:",
		"  singbox-panel.db  — 全部数据（节点、用户、订阅 token、被控 Agent 密钥）",
		"  jwt_secret        — 会话签名密钥（保留则迁移后登录不失效）",
		"  backup.json       — 数据库版本、完整性和多用户节点凭据校验信息",
		"",
		"迁移到新服务器:",
		"  1. 用 Docker Compose 或 install.sh 安装同版本或更新版本的面板",
		"  2. 登录新面板，在设置的恢复页面上传本备份；面板会校验并导入数据库及密钥",
		"  3. Docker 需使用 restart: unless-stopped 或 always，让恢复后的进程自动重启",
		"  4. 把原域名解析/反代指到新机，核对登录、节点连接及订阅",
		"  Docker 数据目录为 /app/data；请保留整个数据卷，不要执行 docker compose down -v。",
		"  只要域名不变，被控 Agent 会用库里保存的 token 自动重连，无需重装。",
		"",
	}, "\n")
}

// POST /api/admin/maintenance/update — download the target release binary,
// verify its checksum, then hand a swap+restart script to a transient
// systemd-run unit so it survives our own restart and escapes the sandbox.
func (a *App) selfUpdate(c *gin.Context) {
	if ok := a.tryMaintenanceLock(); !ok {
		c.JSON(http.StatusConflict, gin.H{"error": "已有更新任务正在进行"})
		return
	}
	releaseMaintenanceLock := true
	defer func() {
		if releaseMaintenanceLock {
			a.selfUpdating.Unlock()
		}
	}()

	supported, reason := selfUpdateSupported()
	if !supported {
		c.JSON(http.StatusBadRequest, gin.H{"error": reason})
		return
	}
	if _, ok := a.sqliteDBPath(); !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "仅文件型 SQLite 部署支持面板内更新"})
		return
	}

	var body struct {
		Version string `json:"version"`
		Force   bool   `json:"force"`
	}
	if !bindOptionalJSON(c, &body) {
		return
	}
	target := strings.TrimSpace(body.Version)
	if target == "" {
		latest, err := latestPanelReleaseContext(c.Request.Context(), true)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
		target = latest
	}
	// Reject anything that is not a plain release tag: the value is interpolated
	// into a download URL and a shell script.
	if !validReleaseTag(target) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的版本号：" + target})
		return
	}
	if sameVersion(target, a.version) && !body.Force {
		c.JSON(http.StatusOK, gin.H{"ok": true, "message": "已是目标版本 " + target + "，无需更新", "updated": false})
		return
	}
	// An older release cannot open a database migrated by this one, so never
	// downgrade implicitly (e.g. when the latest public release lags behind).
	if compareVersions(target, a.version) < 0 && !body.Force {
		c.JSON(http.StatusOK, gin.H{"ok": true, "message": "当前版本 " + a.version + " 比目标版本 " + target + " 更新，已跳过降级", "updated": false})
		return
	}

	arch := runtime.GOARCH
	if arch != "amd64" && arch != "arm64" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不支持的架构：" + arch})
		return
	}
	assetName := "singbox-panel-linux-" + arch
	base := "https://github.com/" + githubRepo + "/releases/download/" + target

	// Stage and validate the complete release before touching any live file.
	installDir := a.installDir()
	if installDir == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "数据库必须位于 <安装目录>/data/ 下才能使用面板内更新"})
		return
	}
	updateRoot := filepath.Join(installDir, updateSubdir)
	if err := os.MkdirAll(updateRoot, 0o700); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建暂存目录失败：" + err.Error()})
		return
	}
	updateLockPath := filepath.Join(updateRoot, ".active")
	if info, statErr := os.Stat(updateLockPath); statErr == nil {
		if time.Since(info.ModTime()) <= panelUpdateLockLifetime {
			c.JSON(http.StatusConflict, gin.H{"error": "已有更新任务仍在运行或等待验证"})
			return
		}
		_ = os.Remove(updateLockPath)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "检查更新锁失败：" + statErr.Error()})
		return
	}
	lockFile, err := os.OpenFile(updateLockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			c.JSON(http.StatusConflict, gin.H{"error": "已有更新任务仍在运行或等待验证"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建更新锁失败：" + err.Error()})
		return
	}
	_, _ = fmt.Fprintf(lockFile, "%d\n", time.Now().Unix())
	_ = lockFile.Sync()
	_ = lockFile.Close()
	cleanupUpdateLock := true
	defer func() {
		if cleanupUpdateLock {
			_ = os.Remove(updateLockPath)
		}
	}()
	// A forced install of a different release is a rollback (or an equal-numbered
	// pre-release). The swap discards its own DB snapshot once the target starts,
	// so keep a full backup archive the administrator can restore later.
	rollbackBackup := ""
	if body.Force && !sameVersion(target, a.version) {
		archivePath, archiveName, cleanupArchive, err := a.createBackupArchive()
		if err != nil {
			cleanupArchive()
			c.JSON(http.StatusInternalServerError, gin.H{"error": "回退前备份失败：" + err.Error()})
			return
		}
		keepDir := filepath.Join(installDir, "backups")
		if err := os.MkdirAll(keepDir, 0o700); err == nil {
			rollbackBackup = filepath.Join(keepDir, "pre-"+target+"-"+archiveName)
			if err := copyFile(archivePath, rollbackBackup); err != nil {
				rollbackBackup = ""
			}
		}
		cleanupArchive()
		if rollbackBackup == "" {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "回退前备份失败：无法写入 " + keepDir})
			return
		}
	}
	stageDir, err := os.MkdirTemp(updateRoot, target+"-")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建版本暂存目录失败：" + err.Error()})
		return
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()
	stagedBin := filepath.Join(stageDir, assetName)
	rollbackDB := filepath.Join(stageDir, "database.rollback")
	dbPath, _ := a.sqliteDBPath()
	if dbPath != "" {
		if absDB, absErr := filepath.Abs(dbPath); absErr == nil {
			dbPath = absDB
		}
	}

	checksumManifest, err := downloadReleaseChecksums(base + "/checksums.txt")
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	if err := downloadFileLimit(base+"/"+assetName, stagedBin, maxUpdateAsset); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "下载 " + assetName + " 失败：" + err.Error()})
		return
	}
	if err := verifyReleaseChecksumManifest(checksumManifest, stagedBin, assetName); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	if err := os.Chmod(stagedBin, 0o755); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "设置可执行权限失败：" + err.Error()})
		return
	}
	versionCtx, cancelVersionCheck := context.WithTimeout(c.Request.Context(), 10*time.Second)
	out, versionErr := exec.CommandContext(versionCtx, stagedBin, "--version").CombinedOutput()
	cancelVersionCheck()
	if versionErr != nil || !validPanelVersionOutput(string(out), target) {
		c.JSON(http.StatusBadGateway, gin.H{"error": "新版二进制版本校验失败"})
		return
	}
	// Refuse a version this database can no longer serve before anything is
	// stopped or replaced. An older release cannot open a schema migrated by a
	// newer one, and discovering that after the swap means a panel that will not
	// come back up.
	if probeErr := runDatabaseProbe(stagedBin, a.cfgPath, dbPath, stageDir); probeErr != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "目标版本 " + target + " 无法使用当前数据库，已取消安装（当前面板未受影响）：" + probeErr.Error()})
		return
	}
	if dbPath == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "仅文件型 SQLite 部署支持面板内更新"})
		return
	}
	readyURL, err := panelReadyURL(a.cfg.Listen)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "面板监听地址无法用于更新验证：" + err.Error()})
		return
	}

	// Detach one transactional binary swap. The helper retains the previous
	// binary and database snapshot and restores both if startup/readiness fails.
	operation := panelUpdateOperation{ID: filepath.Base(stageDir), Status: "running"}
	operationPath := filepath.Join(updateRoot, "result.json")
	if err := writePanelUpdateOperation(operationPath, operation); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存更新状态失败：" + err.Error()})
		return
	}
	if err := launchSwap(stagedBin, stageDir, readyURL, updateLockPath, dbPath, rollbackDB); err != nil {
		operation.Status = "failed"
		_ = writePanelUpdateOperation(operationPath, operation)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "启动更新任务失败：" + err.Error()})
		return
	}
	cleanupStage = false
	cleanupUpdateLock = false
	// The detached swap has ownership of the live installation now and will stop
	// this process. Keep the in-process maintenance gate locked until that happens;
	// otherwise a restore or second update can start in the hand-off window.
	releaseMaintenanceLock = false
	go a.releaseMaintenanceAfterDetachedUpdate(updateLockPath)

	msg := "已开始更新到 " + target + "，主程序将自动切换并验证。"
	if rollbackBackup != "" {
		msg = "已备份当前数据到 " + rollbackBackup + "，开始安装 " + target + "。"
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":           true,
		"updated":      true,
		"message":      msg,
		"version":      target,
		"operation_id": operation.ID,
	})
}

// validPanelVersionOutput accepts both the original "version" line and the
// newer "version commit" form used by release builds.
func validPanelVersionOutput(out, target string) bool {
	fields := strings.Fields(out)
	return len(fields) >= 2 && fields[0] == "singbox-panel" && fields[1] == target
}

// validReleaseTag allows only vX.Y.Z-style tags: digits, dots, dashes and a
// leading v. This value reaches both a URL and a shell command line.
var releaseTagPattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z][0-9A-Za-z.-]*)?$`)

func validReleaseTag(s string) bool { return len(s) <= 64 && releaseTagPattern.MatchString(s) }

// installDirFromDSN derives the install directory from the SQLite DSN. The DB
// lives at <install>/data/singbox-panel.db, so the install dir is two levels up.
func installDirFromDSN(dsn string) string {
	dbPath := sqliteFilePath(dsn)
	if dbPath == "" {
		return ""
	}
	if absPath, err := filepath.Abs(dbPath); err == nil {
		dbPath = absPath
	} else {
		dbPath = filepath.Clean(dbPath)
	}
	dataDir := filepath.Dir(dbPath)
	if filepath.Base(dataDir) != "data" {
		return ""
	}
	root := filepath.Dir(dataDir)
	if root == "." || root == string(filepath.Separator) {
		return ""
	}
	return root
}

func downloadFileLimit(url, dest string, maxBytes int64) error {
	resp, err := httpGetGitHub(url, 5*time.Minute)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return err
	}
	if n > maxBytes {
		return fmt.Errorf("文件超过 %d 字节限制", maxBytes)
	}
	return f.Sync()
}

func downloadReleaseChecksums(checksumsURL string) ([]byte, error) {
	resp, err := httpGetGitHub(checksumsURL, 30*time.Second)
	if err != nil {
		return nil, fmt.Errorf("下载 checksums.txt 失败：%w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil {
		return nil, fmt.Errorf("读取 checksums.txt 失败：%w", err)
	}
	if len(raw) > 1<<20 {
		return nil, fmt.Errorf("checksums.txt 超过大小限制")
	}
	return raw, nil
}

// verifyReleaseChecksumManifest confirms one asset against the single manifest
// snapshot fetched for this update. Reusing one snapshot prevents a mutable
// release tag from combining assets verified against different manifest
// generations.
func verifyReleaseChecksumManifest(raw []byte, filePath, assetName string) error {
	want := ""
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*") // BSD-style "*name"
		if name == assetName {
			want = strings.ToLower(fields[0])
			break
		}
	}
	if want == "" {
		return fmt.Errorf("checksums.txt 未包含 %s，拒绝安装未校验产物", assetName)
	}
	if len(want) != sha256.Size*2 {
		return fmt.Errorf("checksums.txt 中 %s 的 SHA256 格式无效", assetName)
	}
	if _, err := hex.DecodeString(want); err != nil {
		return fmt.Errorf("checksums.txt 中 %s 的 SHA256 格式无效", assetName)
	}
	got, err := sha256File(filePath)
	if err != nil {
		return fmt.Errorf("计算 SHA256 失败：%w", err)
	}
	if got != want {
		return fmt.Errorf("SHA256 校验失败：期望 %s 实际 %s", want, got)
	}
	return nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func panelReadyURL(listen string) (string, error) {
	host, port, err := net.SplitHostPort(strings.TrimSpace(listen))
	if err != nil {
		return "", err
	}
	host = strings.Trim(host, "[]")
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return (&url.URL{Scheme: "http", Host: net.JoinHostPort(host, port), Path: "/api/ready"}).String(), nil
}

// runDatabaseProbe executes the staged binary's --check-database mode against the
// live configuration. It only reads the migration ledger, so it is safe to run
// while the current panel still serves requests.
func runDatabaseProbe(binary, cfgPath, dbPath, stageDir string) error {
	args := []string{"--check-database"}
	if cfgPath != "" {
		if absCfg, err := filepath.Abs(cfgPath); err == nil {
			cfgPath = absCfg
		}
		args = append(args, "--config", cfgPath)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	// Keep any stray temp output inside the staging directory, which the swap
	// helper already cleans up. Always override SINGBOX_PANEL_DB_DSN with the
	// resolved absolute dbPath so a relative env value does not break under cmd.Dir.
	cmd.Dir = stageDir
	if dbPath != "" {
		env := make([]string, 0, len(os.Environ())+1)
		for _, entry := range os.Environ() {
			if strings.HasPrefix(entry, "SINGBOX_PANEL_DB_DSN=") {
				continue
			}
			env = append(env, entry)
		}
		cmd.Env = append(env, "SINGBOX_PANEL_DB_DSN="+dbPath)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}

// launchSwap runs a single-binary release swap in a transient root unit. It
// keeps the previous binary and SQLite snapshot and restores both unless the
// restarted panel passes /api/ready.
func launchSwap(stagedBin, stageDir, readyURL, lockPath, dbPath, rollbackDB string) error {
	script := buildSwapScript(panelBinaryPath(), stagedBin, stageDir, readyURL, lockPath, dbPath, rollbackDB)
	// Pass a file rather than shell source through systemd: ExecStart expands
	// dollar expressions before sh can assign the script's local variables.
	scriptPath := filepath.Join(stageDir, "swap.sh")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		return fmt.Errorf("write update helper: %w", err)
	}

	cmd := exec.Command("systemd-run",
		"--collect",
		"--unit", fmt.Sprintf("singbox-panel-selfupdate-%d", time.Now().UnixNano()),
		"/bin/sh", scriptPath,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func buildSwapScript(liveBin, stagedBin, stageDir, readyURL, lockPath, dbPath, rollbackDB string) string {
	return fmt.Sprintf(`set -u
umask 077
STAGE=%[1]s
ROLLBACK="$STAGE/rollback"
BIN=%[2]s
NEWBIN=%[3]s
SERVICE=%[4]s
READY=%[5]s
LOCK=%[6]s
DB=%[7]s
ROLLBACK_DB=%[8]s
RESULT="$STAGE/../result.json"
OPERATION=${STAGE##*/}
RESULT_RECORDED=0
SNAPSHOT_READY=0
ROLLBACK_FAILED=0

report_result() {
  printf '{"id":"%%s","status":"%%s"}\n' "$OPERATION" "$1" > "$RESULT.new" &&
    chmod 0600 "$RESULT.new" && mv -f -- "$RESULT.new" "$RESULT" || return 1
  RESULT_RECORDED=1
}

finish_update() {
  result=$?
  trap - EXIT
  if [ "$RESULT_RECORDED" -eq 0 ]; then report_result failed || true; fi
  rm -f -- "$LOCK"
  exit "$result"
}
trap finish_update EXIT
sleep 2

rollback_update() {
  ROLLBACK_FAILED=0
  if ! systemctl stop "$SERVICE" >/dev/null 2>&1 && systemctl is-active --quiet "$SERVICE"; then
    echo "rollback: unable to stop $SERVICE" >&2
    return 1
  fi
  rm -f -- "$BIN.new" || ROLLBACK_FAILED=1
  if [ -f "$ROLLBACK/panel" ]; then
    install -m 0755 "$ROLLBACK/panel" "$BIN.new" && mv -f "$BIN.new" "$BIN" || ROLLBACK_FAILED=1
  else
    ROLLBACK_FAILED=1
  fi
  if [ "$SNAPSHOT_READY" -eq 1 ]; then
    rm -f -- "$DB-wal" "$DB-shm" "$DB-journal" "$DB.rollback-new" || ROLLBACK_FAILED=1
    if cp -p -- "$ROLLBACK_DB" "$DB.rollback-new"; then
      chmod 0600 "$DB.rollback-new" && mv -f "$DB.rollback-new" "$DB" || ROLLBACK_FAILED=1
    else
      rm -f -- "$DB.rollback-new"
      ROLLBACK_FAILED=1
    fi
    for suffix in -wal -journal; do
      if [ -f "$ROLLBACK_DB$suffix" ]; then
        cp -p -- "$ROLLBACK_DB$suffix" "$DB$suffix" && chmod 0600 "$DB$suffix" || ROLLBACK_FAILED=1
      fi
    done
  fi
  if [ "$ROLLBACK_FAILED" -eq 0 ]; then
    systemctl restart "$SERVICE" >/dev/null 2>&1 || ROLLBACK_FAILED=1
  fi
  if [ "$ROLLBACK_FAILED" -ne 0 ]; then
    echo "rollback failed; recovery files remain in $STAGE" >&2
    return 1
  fi
  return 0
}

perform_update() {
  systemctl stop "$SERVICE" || return 1
  # No API or Agent writer remains after stop. Preserve WAL/rollback journals
  # as well: committed writes need not have been checkpointed into the DB yet.
  # SHM is only an index and SQLite rebuilds it from WAL on the next open.
  cp -p -- "$DB" "$ROLLBACK_DB" && chmod 0600 "$ROLLBACK_DB" || return 1
  for suffix in -wal -journal; do
    if [ -f "$DB$suffix" ]; then
      cp -p -- "$DB$suffix" "$ROLLBACK_DB$suffix" && chmod 0600 "$ROLLBACK_DB$suffix" || return 1
    fi
  done
  SNAPSHOT_READY=1
  install -m 0755 "$NEWBIN" "$BIN.new" || return 1
  mv -f "$BIN.new" "$BIN" || return 1
  systemctl restart "$SERVICE" || return 1
}

mkdir -p "$ROLLBACK"
cp -p "$BIN" "$ROLLBACK/panel" || exit 1
if ! perform_update; then
  if rollback_update; then report_result rolled_back && rm -rf -- "$STAGE"; fi
  exit 1
fi

i=0
while [ "$i" -lt 30 ]; do
  if systemctl is-active --quiet "$SERVICE"; then
    if command -v curl >/dev/null 2>&1 && curl --noproxy '*' -fsS --max-time 3 "$READY" >/dev/null 2>&1; then
      report_result succeeded || exit 1
      rm -rf -- "$STAGE"
      exit 0
    fi
    if command -v wget >/dev/null 2>&1 && wget --no-proxy -qO- -T 3 "$READY" >/dev/null 2>&1; then
      report_result succeeded || exit 1
      rm -rf -- "$STAGE"
      exit 0
    fi
  fi
  i=$((i + 1))
  sleep 2
done
if rollback_update; then report_result rolled_back && rm -rf -- "$STAGE"; fi
exit 1`,
		shellQuote(stageDir), shellQuote(liveBin), shellQuote(stagedBin),
		shellQuote(serviceUnitName), shellQuote(readyURL), shellQuote(lockPath), shellQuote(dbPath), shellQuote(rollbackDB))
}

func normalizeExecutablePath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.TrimSuffix(p, " (deleted)")
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// panelBinaryPath returns the path to the running panel binary so the swap
// overwrites the correct file even for a non-standard install.
func panelBinaryPath() string {
	if p, err := os.Executable(); err == nil {
		if clean := normalizeExecutablePath(p); clean != "" {
			if _, statErr := os.Stat(clean); statErr == nil || !strings.HasSuffix(p, " (deleted)") {
				return clean
			}
			if _, fallbackErr := os.Stat("/usr/local/bin/singbox-panel"); fallbackErr == nil {
				return "/usr/local/bin/singbox-panel"
			}
			return clean
		}
	}
	return "/usr/local/bin/singbox-panel"
}
