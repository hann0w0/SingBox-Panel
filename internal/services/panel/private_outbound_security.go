package panel

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	privateOutboundDNSValidationTimeout    = 2 * time.Second
	privateOutboundImportValidationTimeout = 10 * time.Second
	userOutboundImportWindow               = time.Minute
	userOutboundImportBurst                = 20
	userOutboundImportBlock                = 30 * time.Second
	maxUserOutboundImportPeers             = 4096
)

var lookupPrivateOutboundIPAddrs = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	if isDocumentationDomain(host) {
		return nil, &net.DNSError{Err: "documentation domain", Name: host, IsNotFound: true}
	}
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

func isDocumentationDomain(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	for _, reserved := range []string{"example", "example.com", "example.net", "example.org", "test", "invalid"} {
		if host == reserved || strings.HasSuffix(host, "."+reserved) {
			return true
		}
	}
	return false
}

// privateOutboundHostValidator caches normalized hostname lookup verdicts
// across a single batch import so repeated hostnames do not trigger redundant
// DNS queries.
type privateOutboundHostValidator struct {
	cache map[string]bool
}

func newPrivateOutboundHostValidator() *privateOutboundHostValidator {
	return &privateOutboundHostValidator{cache: make(map[string]bool)}
}

func (v *privateOutboundHostValidator) forbidden(ctx context.Context, raw string) bool {
	if v == nil {
		return forbiddenPrivateOutboundHostWithCache(ctx, raw, nil)
	}
	return forbiddenPrivateOutboundHostWithCache(ctx, raw, v.cache)
}

func forbiddenPrivateOutboundHost(raw string) bool {
	return forbiddenPrivateOutboundHostWithCache(context.Background(), raw, nil)
}

func forbiddenPrivateOutboundHostContext(ctx context.Context, raw string) bool {
	return forbiddenPrivateOutboundHostWithCache(ctx, raw, nil)
}

func forbiddenPrivateOutboundHostWithCache(ctx context.Context, raw string, cache map[string]bool) bool {
	if isLoopbackOrUnspecifiedHost(raw) {
		return true
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "%") {
		return true
	}
	host := strings.Trim(trimmed, "[]")
	if isAmbiguousNumericHost(strings.TrimSuffix(strings.ToLower(host), ".")) {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return requirePublicSubscriptionIPs([]net.IP{addr.AsSlice()}) != nil
	}
	if address := net.ParseIP(host); address != nil {
		return requirePublicSubscriptionIPs([]net.IP{address}) != nil
	}
	normalized, err := normalizeNodeAddress(trimmed)
	if err != nil || normalized == "" {
		return true
	}
	if cache != nil {
		if forbidden, ok := cache[normalized]; ok {
			return forbidden
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	lookupCtx, cancel := context.WithTimeout(ctx, privateOutboundDNSValidationTimeout)
	defer cancel()
	forbidden := false
	if addrs, lookupErr := lookupPrivateOutboundIPAddrs(lookupCtx, normalized); lookupErr == nil && len(addrs) > 0 {
		ips := make([]net.IP, 0, len(addrs))
		for _, addr := range addrs {
			ips = append(ips, addr.IP)
		}
		if requirePublicSubscriptionIPs(ips) != nil {
			forbidden = true
		}
	}
	// Cache the verdict only when the parent budget/context is still alive so a
	// canceled or expired lookup does not poison later evaluations.
	if cache != nil && ctx.Err() == nil {
		cache[normalized] = forbidden
	}
	return forbidden
}

type userOutboundImportLimiter struct {
	mu      sync.Mutex
	entries map[uint]*wsHandshakeEntry
}

func newUserOutboundImportLimiter() *userOutboundImportLimiter {
	return &userOutboundImportLimiter{entries: make(map[uint]*wsHandshakeEntry)}
}

func (l *userOutboundImportLimiter) allow(userID uint, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry := l.entries[userID]
	if entry == nil {
		entry = &wsHandshakeEntry{}
		l.entries[userID] = entry
	}
	if wait := entry.blockedTill.Sub(now); wait > 0 {
		return wait
	}
	cutoff := now.Add(-userOutboundImportWindow)
	kept := entry.attempts[:0]
	for _, attempt := range entry.attempts {
		if attempt.After(cutoff) {
			kept = append(kept, attempt)
		}
	}
	entry.attempts = kept
	if len(entry.attempts) >= userOutboundImportBurst {
		entry.blockedTill = now.Add(userOutboundImportBlock)
		return userOutboundImportBlock
	}
	entry.attempts = append(entry.attempts, now)
	if len(l.entries) > maxUserOutboundImportPeers {
		for candidate, candidateEntry := range l.entries {
			if candidate != userID && candidateEntry.blockedTill.Before(now) &&
				(len(candidateEntry.attempts) == 0 || candidateEntry.attempts[len(candidateEntry.attempts)-1].Before(cutoff)) {
				delete(l.entries, candidate)
			}
		}
		for len(l.entries) > maxUserOutboundImportPeers {
			var oldestKey uint
			var oldestAt time.Time
			found := false
			for key, e := range l.entries {
				if key == userID && len(l.entries) > 1 {
					continue
				}
				activity := e.blockedTill
				if n := len(e.attempts); n > 0 && e.attempts[n-1].After(activity) {
					activity = e.attempts[n-1]
				}
				if !found || activity.Before(oldestAt) {
					oldestKey = key
					oldestAt = activity
					found = true
				}
			}
			if !found {
				break
			}
			delete(l.entries, oldestKey)
		}
	}
	return 0
}
