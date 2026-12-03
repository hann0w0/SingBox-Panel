package panel

import (
	"context"
	"errors"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

var logTrafficUserPattern = regexp.MustCompile(`\[(` +
	regexp.QuoteMeta(proxyTrafficNamePrefix) + `[0-9]+:[0-9a-f]{32}|` +
	regexp.QuoteMeta(forwardTrafficNamePrefix) + `[0-9]+:[0-9]+:[0-9a-f]{32})\]`)

const (
	logUserCacheTTL             = 5 * time.Second
	logForwardUserCacheMaxItems = 1024
)

type forwardUserCacheEntry struct {
	name      string
	expiresAt time.Time
}

// Each history request or SSE connection owns its resolver. A short-lived
// snapshot avoids database queries per log line without hiding later renames.
type logUserResolver struct {
	db           *gorm.DB
	serverID     uint
	names        map[string]string
	refreshAt    time.Time
	forwardNames map[string]forwardUserCacheEntry
	nowFn        func() time.Time
}

func (r *logUserResolver) now() time.Time {
	if r.nowFn != nil {
		return r.nowFn()
	}
	return time.Now()
}

func (r *logUserResolver) resolve(ctx context.Context, text string) string {
	if !logTrafficUserPattern.MatchString(text) {
		return text
	}
	if now := r.now(); !now.Before(r.refreshAt) {
		if r.refreshAt.IsZero() {
			r.forwardNames = nil
		}
		r.refreshAt = now.Add(logUserCacheTTL)
		r.names = nil
		if err := r.load(ctx); err != nil {
			// Keep the original log available even if display-name lookup fails.
			log.Printf("resolve log users for server %d: %v", r.serverID, err)
			return text
		}
	}
	return logTrafficUserPattern.ReplaceAllStringFunc(text, func(token string) string {
		raw := token[1 : len(token)-1]
		if name := r.names[raw]; name != "" {
			return "[" + name + "]"
		}
		if strings.HasPrefix(raw, forwardTrafficNamePrefix) {
			if name := r.forwardUserDisplayName(ctx, raw); name != "" {
				return "[" + name + "]"
			}
		}
		return token
	})
}

func (r *logUserResolver) load(ctx context.Context) error {
	var rows []struct {
		Name       string
		UserKey    string
		UserID     uint
		Email      string
		ProxyToken string
		SubToken   string
	}
	if err := r.db.WithContext(ctx).Table("user_traffic_identities AS identities").
		Select("DISTINCT identities.name, identities.user_key, users.id AS user_id, users.email, users.proxy_token, users.sub_token").
		Joins("JOIN users ON users.id = identities.user_id").
		Where("identities.server_id = ?", r.serverID).
		Scan(&rows).Error; err != nil {
		return err
	}
	r.names = make(map[string]string, len(rows))
	for _, row := range rows {
		user := model.User{ID: row.UserID, Email: row.Email, ProxyToken: row.ProxyToken, SubToken: row.SubToken}
		// A deleted/restored numeric ID alone is not proof of ownership. Keep
		// unknown or obsolete identities intact instead of labelling a new owner.
		if row.UserKey != proxyTrafficName(&user) {
			continue
		}
		name := user.Email
		if name == "" {
			name = "u" + strconv.FormatUint(uint64(user.ID), 10)
		}
		// Preserve the single-line [user] log format for legacy or unusual names.
		r.names[row.Name] = sanitizeLogUserLabel(name)
	}
	return nil
}

func sanitizeLogUserLabel(name string) string {
	quoted := strconv.QuoteToGraphic(name)
	return strings.NewReplacer("[", `\u005b`, "]", `\u005d`).Replace(quoted[1 : len(quoted)-1])
}

// forwardUserDisplayName resolves a derived forward identity to the owning
// account plus a forward label. Results (both positive and negative) are cached
// for logUserCacheTTL with a bounded capacity to eliminate per-line N+1 queries.
func (r *logUserResolver) forwardUserDisplayName(ctx context.Context, token string) string {
	now := r.now()
	if r.forwardNames != nil {
		if entry, ok := r.forwardNames[token]; ok && now.Before(entry.expiresAt) {
			return entry.name
		}
	}
	name, cacheable := r.lookupForwardUserDisplayName(ctx, token)
	if cacheable {
		r.cacheForwardUserDisplayName(token, name, now)
	}
	return name
}

func (r *logUserResolver) lookupForwardUserDisplayName(ctx context.Context, token string) (string, bool) {
	parts := strings.Split(strings.TrimPrefix(token, forwardTrafficNamePrefix), ":")
	if len(parts) != 3 {
		return "", true
	}
	userID, err := strconv.ParseUint(parts[0], 10, 64)
	if err != nil || userID == 0 {
		return "", true
	}
	forwardID, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil || forwardID == 0 {
		return "", true
	}
	if r.db == nil {
		return "", false
	}
	var row struct {
		Email      string
		ProxyToken string
		SubToken   string
	}
	if err := r.db.WithContext(ctx).Table("users").
		Select("email, proxy_token, sub_token").Where("id = ?", userID).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", true
		}
		return "", false
	}
	user := model.User{ID: uint(userID), ProxyToken: row.ProxyToken, SubToken: row.SubToken}
	if forwardTrafficName(&user, uint(forwardID)) != token {
		return "", true
	}
	name := row.Email
	if name == "" {
		name = "u" + parts[0]
	}
	return sanitizeLogUserLabel(name) + " → 转发", true
}

func (r *logUserResolver) cacheForwardUserDisplayName(token, name string, now time.Time) {
	if r.forwardNames == nil {
		r.forwardNames = make(map[string]forwardUserCacheEntry)
	}
	if _, exists := r.forwardNames[token]; !exists && len(r.forwardNames) >= logForwardUserCacheMaxItems {
		for k, entry := range r.forwardNames {
			if !now.Before(entry.expiresAt) {
				delete(r.forwardNames, k)
			}
		}
		if len(r.forwardNames) >= logForwardUserCacheMaxItems {
			var oldestKey string
			var oldestExp time.Time
			for k, entry := range r.forwardNames {
				if oldestKey == "" || entry.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = entry.expiresAt
				}
			}
			if oldestKey != "" {
				delete(r.forwardNames, oldestKey)
			}
		}
	}
	r.forwardNames[token] = forwardUserCacheEntry{
		name:      name,
		expiresAt: now.Add(logUserCacheTTL),
	}
}

func (r *logUserResolver) event(ctx context.Context, event liveEvent) liveEvent {
	if entry, ok := event.Data.(protocol.LogEvt); event.Kind == "log" && ok {
		entry.Msg = r.resolve(ctx, entry.Msg)
		event.Data = entry
	}
	return event
}
