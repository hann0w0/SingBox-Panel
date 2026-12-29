package panel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

const sessionTTL = 72 * time.Hour

type loginReq struct {
	Username string `json:"username"`
	// email is accepted for backward compatibility; the account identifier is a
	// username stored in the User.Email column.
	Email    string `json:"email"`
	Password string `json:"password"`
}

// handleLogin authenticates by username + password. Self-registration is
// disabled: accounts are created by an admin in the panel.
// tooMany rejects a caller that is currently throttled.
func tooMany(c *gin.Context, wait time.Duration) {
	secs := int(wait.Seconds()) + 1
	c.Header("Retry-After", strconv.Itoa(secs))
	c.JSON(http.StatusTooManyRequests, gin.H{
		"error": fmt.Sprintf("尝试过于频繁，请 %d 秒后再试", secs),
	})
}

// loginFailed records the failure and answers 401, or 429 once the account has
// been guessed at too often.
func (a *App) loginFailed(c *gin.Context, ipKey, pairKey, acctKey string) {
	a.login.fail(ipKey, pairKey, acctKey)
	if wait := a.login.retryAfter(acctKey, pairKey); wait > 0 {
		tooMany(c, wait)
		return
	}
	c.JSON(http.StatusUnauthorized, gin.H{"error": "用户名或密码错误"})
}

func (a *App) waitLoginSoftDelay(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return true
	}
	if a.loginSoftSleep != nil {
		return a.loginSoftSleep(ctx, delay)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (a *App) handleLogin(c *gin.Context) {
	var req loginReq
	if !bindJSONLimit(c, &req, maxLoginJSONBytes) {
		return
	}
	account := req.Username
	if account == "" {
		account = req.Email
	}
	account = strings.TrimSpace(account)
	if _, normalized, err := validateUsername(account); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	} else {
		account = normalized
	}
	if err := validateLoginPassword(req.Password); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Only caller-controlled keys (ip and ip|account) may hard-reject before
	// checking the password. Pure acctKey never hard-blocks so a stranger
	// cannot lock the owner out of their panel; instead it applies a bounded
	// soft delay to slow cross-IP brute forcing.
	peerKey := rateLimitPeerKey(clientIP(c))
	ipKey := "ip:" + peerKey
	accountSum := sha256.Sum256([]byte(account))
	accountKey := hex.EncodeToString(accountSum[:])
	pairKey := "ip:" + peerKey + "|acct:" + accountKey
	acctKey := "acct:" + accountKey
	if wait := a.login.retryAfterHard(ipKey, ipHardFails); wait > 0 {
		tooMany(c, wait)
		return
	}
	if wait := a.login.retryAfterHard(pairKey, pairBackoffFails); wait > 0 {
		tooMany(c, wait)
		return
	}
	if delay := a.login.softDelay(acctKey); delay > 0 {
		if !a.waitLoginSoftDelay(c.Request.Context(), delay) {
			return
		}
	}

	// Case-insensitive username match (the stored name preserves its case).
	var u model.User
	if err := a.db.WithContext(c.Request.Context()).Where("email_normalized = ? OR (email_normalized IS NULL AND LOWER(email) = ?)", account, account).First(&u).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			log.Printf("auth: lookup user failed: %v", err)
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "服务暂时不可用，请稍后重试"})
			return
		}
		// Spend the same time as a real bcrypt compare so a missing account is
		// not distinguishable from a wrong password by response timing.
		_, _ = checkPasswordContext(c.Request.Context(), dummyHash, req.Password)
		a.loginFailed(c, ipKey, pairKey, acctKey)
		return
	}
	ok, err := checkPasswordContext(c.Request.Context(), u.Password, req.Password)
	if err != nil {
		return
	}
	if !ok {
		a.loginFailed(c, ipKey, pairKey, acctKey)
		return
	}
	// Disabled or expired accounts must not get a session or reset rate-limit
	// counters. The panel UI refuses to disable an admin, so an admin landing
	// here was disabled out of band (DB edit) — answer 403 with a clear reason
	// instead of issuing a token that the auth middleware would reject on the
	// very next request.
	if !userActive(&u) {
		c.JSON(http.StatusForbidden, gin.H{"error": "账号已停用或已到期"})
		return
	}
	// Clear only the caller|account and account counters: logging into a
	// different valid account must not wipe ipKey failures accumulated while
	// brute-forcing another account from the same source address.
	a.login.succeed(pairKey, acctKey)
	tok, err := a.auth.Issue(&u, sessionTTL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "token error"})
		return
	}
	a.recordLogin(c, &u)
	c.JSON(http.StatusOK, gin.H{"token": a.sessionResponse(c, tok), "user": u})
}

func (a *App) handleLogout(c *gin.Context) {
	uid := currentUID(c)
	if uid == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	result := a.db.Model(&model.User{}).Where("id = ?", uid).
		UpdateColumn("token_version", gorm.Expr("token_version + 1"))
	if result.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "退出登录失败"})
		return
	}
	if result.RowsAffected != 1 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	a.sessionResponse(c, "")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
