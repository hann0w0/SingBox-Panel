package panel

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hann0w0/singbox-panel/internal/assets"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func (a *App) renderAgentInstallScript() string {
	baseURL := strings.TrimRight(a.baseURL(), "/")
	if baseURL == "" {
		return agentInstallScript
	}
	return strings.Replace(agentInstallScript, `DEFAULT_URL=""`, "DEFAULT_URL="+shellQuote(baseURL), 1)
}

func (a *App) handleAgentInstallScript(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "text/x-shellscript; charset=utf-8", []byte(a.renderAgentInstallScript()))
}

const agentInstallCodeTTL = 10 * time.Minute

type agentInstallCode struct {
	ServerID  uint
	TokenHash [sha256.Size]byte
	Expires   time.Time
}

func hashAgentToken(token string) [sha256.Size]byte {
	return sha256.Sum256([]byte(token))
}

type agentArtifactChecksum struct {
	Size     int64
	ModTime  time.Time
	Checksum string
}

func (a *App) agentRegisterGuard() *loginGuard {
	a.agentInstallMu.Lock()
	defer a.agentInstallMu.Unlock()
	if a.agentRegisterLimiter == nil {
		a.agentRegisterLimiter = newLoginGuard()
	}
	return a.agentRegisterLimiter
}

func (a *App) newAgentInstallCommand(serverID uint) string {
	var srv model.Server
	if a.db == nil || a.db.Select("id", "agent_token").
		Where("id = ? AND agent_token <> ''", serverID).
		First(&srv).Error != nil || srv.AgentToken == "" {
		return ""
	}
	tokenHash := hashAgentToken(srv.AgentToken)
	now := time.Now()
	a.agentInstallMu.Lock()
	if a.agentInstallCodes == nil {
		a.agentInstallCodes = make(map[string]agentInstallCode)
	}
	var reusedCode string
	var reusedExpires time.Time
	for existing, entry := range a.agentInstallCodes {
		if now.After(entry.Expires) {
			delete(a.agentInstallCodes, existing)
			continue
		}
		if entry.ServerID == serverID {
			if subtle.ConstantTimeCompare(entry.TokenHash[:], tokenHash[:]) != 1 {
				delete(a.agentInstallCodes, existing)
				continue
			}
			if entry.Expires.Sub(now) >= agentInstallCodeTTL/2 {
				if reusedCode == "" || entry.Expires.After(reusedExpires) {
					reusedCode = existing
					reusedExpires = entry.Expires
				}
			}
		}
	}
	if reusedCode != "" {
		a.agentInstallMu.Unlock()
		return installCommand(a.baseURL(), reusedCode)
	}
	for len(a.agentInstallCodes) >= 4096 {
		var oldestCode string
		var oldestExpires time.Time
		for existing, entry := range a.agentInstallCodes {
			if oldestCode == "" || entry.Expires.Before(oldestExpires) {
				oldestCode = existing
				oldestExpires = entry.Expires
			}
		}
		if oldestCode == "" {
			break
		}
		delete(a.agentInstallCodes, oldestCode)
	}
	code := randHex(24)
	a.agentInstallCodes[code] = agentInstallCode{
		ServerID:  serverID,
		TokenHash: tokenHash,
		Expires:   now.Add(agentInstallCodeTTL),
	}
	a.agentInstallMu.Unlock()
	return installCommand(a.baseURL(), code)
}

func (a *App) invalidateAgentInstallCodes(serverID uint) {
	a.agentInstallMu.Lock()
	defer a.agentInstallMu.Unlock()
	for code, entry := range a.agentInstallCodes {
		if entry.ServerID == serverID {
			delete(a.agentInstallCodes, code)
		}
	}
}

func (a *App) exchangeAgentInstallCode(c *gin.Context) {
	peerKey := "agentreg:" + rateLimitPeerKey(clientIP(c))
	limiter := a.agentRegisterGuard()
	if wait := limiter.retryAfter(peerKey); wait > 0 {
		secs := int(wait.Seconds()) + 1
		c.Header("Retry-After", strconv.Itoa(secs))
		c.String(http.StatusTooManyRequests, "too many invalid registration attempts, retry after %d seconds", secs)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
	if err := c.Request.ParseForm(); err != nil {
		limiter.fail(peerKey)
		c.String(http.StatusBadRequest, "invalid registration request")
		return
	}
	code := strings.TrimSpace(c.PostForm("code"))
	now := time.Now()
	a.agentInstallMu.Lock()
	entry, ok := a.agentInstallCodes[code]
	if ok && (code == "" || now.After(entry.Expires)) {
		delete(a.agentInstallCodes, code)
		ok = false
	}
	a.agentInstallMu.Unlock()
	if !ok {
		limiter.fail(peerKey)
		c.String(http.StatusUnauthorized, "invalid or expired registration code")
		return
	}

	// Credential resets and server deletion take the same per-server auth lock
	// before invalidating install codes. Recheck and consume the code only after
	// acquiring that lock so an exchange cannot return an obsolete token after a
	// reset or deletion has completed.
	unlockAuth := a.lockAgentAuth(entry.ServerID)
	defer unlockAuth()
	a.agentInstallMu.Lock()
	current, ok := a.agentInstallCodes[code]
	if ok && current == entry && !time.Now().After(current.Expires) {
		delete(a.agentInstallCodes, code)
	} else {
		ok = false
	}
	a.agentInstallMu.Unlock()
	if !ok {
		limiter.fail(peerKey)
		c.String(http.StatusUnauthorized, "invalid or expired registration code")
		return
	}

	var token string
	if err := a.db.Model(&model.Server{}).
		Where("id = ?", entry.ServerID).
		Pluck("agent_token", &token).Error; err != nil || token == "" {
		c.String(http.StatusUnauthorized, "registration target no longer exists")
		return
	}
	actualHash := hashAgentToken(token)
	if subtle.ConstantTimeCompare(entry.TokenHash[:], actualHash[:]) != 1 {
		limiter.fail(peerKey)
		c.String(http.StatusUnauthorized, "invalid or expired registration code")
		return
	}
	limiter.succeed(peerKey)
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(token))
}

func (a *App) authenticateAgentArtifact(c *gin.Context) bool {
	peerKey := "artifact:" + rateLimitPeerKey(clientIP(c))
	guard := a.agentRegisterGuard()
	if wait := guard.retryAfter(peerKey); wait > 0 {
		c.Header("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "too many failed requests"})
		return false
	}
	token := bearerToken(c)
	if token == "" {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing agent token"})
		return false
	}
	var count int64
	if err := a.db.Model(&model.Server{}).
		Where("agent_token = ?", token).
		Count(&count).Error; err != nil {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid agent token"})
		return false
	}
	if count != 1 {
		guard.fail(peerKey)
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid agent token"})
		return false
	}
	guard.succeed(peerKey)
	return true
}

func (a *App) handleAgentDownload(c *gin.Context) {
	if !a.authenticateAgentArtifact(c) {
		return
	}
	arch := c.Query("arch")
	switch arch {
	case "amd64", "arm64":
	default:
		c.String(http.StatusBadRequest, "unsupported arch %q", arch)
		return
	}
	if fsys, cacheable := a.agentsFS(); fsys != nil {
		name := "singbox-panel-agent-linux-" + arch
		checksum, err := assets.AgentChecksumFromFS(fsys, arch, cacheable)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				c.String(http.StatusNotFound, "agent binary not found")
				return
			}
			log.Printf("checksum embedded agent binary (%s): %v", name, err)
			c.String(http.StatusInternalServerError, "failed to read agent binary checksum")
			return
		}
		etag := `"sha256-` + checksum + `"`
		c.Header("X-SingBox-Panel-SHA256", checksum)
		c.Header("ETag", etag)
		c.Header("Cache-Control", "private, max-age=300, must-revalidate")
		c.Header("Content-Disposition", `attachment; filename="singbox-panel-agent"`)
		c.Header("Content-Type", "application/octet-stream")
		if strings.TrimSpace(c.GetHeader("If-None-Match")) == etag {
			c.Status(http.StatusNotModified)
			return
		}
		rc, size, modTime, err := assets.OpenAgentBinary(fsys, arch)
		if err != nil {
			c.String(http.StatusNotFound, "agent binary not found")
			return
		}
		defer rc.Close()
		if rs, ok := rc.(io.ReadSeeker); ok {
			http.ServeContent(c.Writer, c.Request, "singbox-panel-agent", modTime, rs)
			return
		}
		if size >= 0 {
			c.Header("Content-Length", strconv.FormatInt(size, 10))
		}
		c.Status(http.StatusOK)
		if c.Request.Method == http.MethodHead {
			return
		}
		if _, err := io.Copy(c.Writer, rc); err != nil {
			log.Printf("stream embedded agent binary (%s): %v", name, err)
		}
		return
	}
	path := filepath.Join(a.cfg.AgentsDir, "singbox-panel-agent-linux-"+arch)
	if _, err := os.Stat(path); err != nil {
		log.Printf("agent artifact missing (%s): %v", path, err)
		c.String(http.StatusNotFound, "agent binary not found")
		return
	}
	checksum, err := a.cachedFileChecksum(path)
	if err != nil {
		log.Printf("checksum agent binary (%s): %v", path, err)
		c.String(http.StatusInternalServerError, "failed to read agent binary checksum")
		return
	}
	c.Header("X-SingBox-Panel-SHA256", checksum)
	c.Header("ETag", `"sha256-`+checksum+`"`)
	c.Header("Cache-Control", "private, max-age=300, must-revalidate")
	c.FileAttachment(path, "singbox-panel-agent")
}

func (a *App) handleAgentChecksum(c *gin.Context) {
	if !a.authenticateAgentArtifact(c) {
		return
	}
	arch := c.Query("arch")
	if arch != "amd64" && arch != "arm64" {
		c.String(http.StatusBadRequest, "unsupported arch %q", arch)
		return
	}
	if fsys, cacheable := a.agentsFS(); fsys != nil {
		checksum, err := assets.AgentChecksumFromFS(fsys, arch, cacheable)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				c.String(http.StatusNotFound, "agent binary not found")
				return
			}
			log.Printf("checksum embedded agent binary (%s): %v", arch, err)
			c.String(http.StatusInternalServerError, "failed to read agent binary checksum")
			return
		}
		c.Header("Cache-Control", "private, max-age=300, must-revalidate")
		c.String(http.StatusOK, "%s\n", checksum)
		return
	}
	path := filepath.Join(a.cfg.AgentsDir, "singbox-panel-agent-linux-"+arch)
	checksum, err := a.cachedFileChecksum(path)
	if err != nil {
		if os.IsNotExist(err) {
			c.String(http.StatusNotFound, "agent binary not found")
			return
		}
		log.Printf("checksum agent binary (%s): %v", path, err)
		c.String(http.StatusInternalServerError, "failed to read agent binary checksum")
		return
	}
	c.Header("Cache-Control", "private, max-age=300, must-revalidate")
	c.String(http.StatusOK, "%s\n", checksum)
}

func (a *App) cachedFileChecksum(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	a.agentArtifactMu.Lock()
	entry, ok := a.agentArtifacts[path]
	a.agentArtifactMu.Unlock()
	if ok && entry.Size == info.Size() && entry.ModTime.Equal(info.ModTime()) {
		return entry.Checksum, nil
	}
	checksum, err := fileChecksum(path)
	if err != nil {
		return "", err
	}
	a.agentArtifactMu.Lock()
	if a.agentArtifacts == nil {
		a.agentArtifacts = make(map[string]agentArtifactChecksum)
	}
	a.agentArtifacts[path] = agentArtifactChecksum{Size: info.Size(), ModTime: info.ModTime(), Checksum: checksum}
	a.agentArtifactMu.Unlock()
	return checksum, nil
}

func fileChecksum(path string) (string, error) {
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

// installCommand returns a command containing only a short-lived, one-time
// registration code. The long-lived Agent token is exchanged over HTTPS and
// therefore never lands in shell history or the process argument list.
func installCommand(baseURL, code string) string {
	baseURL = strings.TrimRight(baseURL, "/")
	scriptURL := shellArg(baseURL + "/api/agent/install.sh")
	return fmt.Sprintf("curl -fsSL %s | sh -s -- --code %s", scriptURL, shellArg(code))
}

// shellArg omits single quotes for safe URL/code tokens so the copied one-liner
// stays compact, while quoting anything containing shell metacharacters.
func shellArg(value string) string {
	if value == "" {
		return "''"
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		safe := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '/' || c == ':'
		if !safe {
			return shellQuote(value)
		}
	}
	return value
}

// shellQuote returns one POSIX-shell argument. The generated command is copied
// into an administrator's terminal, so configuration values must never be able
// to split the command or introduce shell syntax.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}
