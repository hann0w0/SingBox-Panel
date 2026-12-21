// Package routing encapsulates the 3-layer sing-box route assembly pipeline and
// isolated runtime outbound tag projection for user-owned forwarding exits.
package routing

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

const runtimePrivateOutboundTagPrefix = "ufwd_u"

// RuntimePrivateOutboundTag projects a user-owned exit into an isolated
// sing-box outbound tag namespace so user exit names can never collide with
// shared server outbounds or imported overlays.
func RuntimePrivateOutboundTag(ownerUserID, outboundID uint) string {
	return fmt.Sprintf("%s%d_o%d", runtimePrivateOutboundTagPrefix, ownerUserID, outboundID)
}

// ParseRuntimePrivateOutboundTag extracts (ownerUserID, outboundID) from an
// isolated runtime outbound tag created by RuntimePrivateOutboundTag.
func ParseRuntimePrivateOutboundTag(tag string) (uint, uint, bool) {
	if !strings.HasPrefix(tag, runtimePrivateOutboundTagPrefix) {
		return 0, 0, false
	}
	rest := strings.TrimPrefix(tag, runtimePrivateOutboundTagPrefix)
	uidText, oidText, ok := strings.Cut(rest, "_o")
	if !ok || uidText == "" || oidText == "" {
		return 0, 0, false
	}
	uid, err := strconv.ParseUint(uidText, 10, 64)
	if err != nil || uid == 0 {
		return 0, 0, false
	}
	oid, err := strconv.ParseUint(oidText, 10, 64)
	if err != nil || oid == 0 {
		return 0, 0, false
	}
	return uint(uid), uint(oid), true
}

// PrecedesBypassForwardRule keeps administrator inspection, DNS, and blocking
// rules ahead of bypass user-forward routes so derived nodes still undergo
// protocol sniffing and cannot bypass server-level block/reject policies.
func PrecedesBypassForwardRule(rule model.RouteRule, match singbox.RuleInput, parsed bool) bool {
	switch strings.ToLower(strings.TrimSpace(rule.Outbound)) {
	case "block", "reject", "sniff", "hijack-dns", "resolve":
		return true
	}
	if !parsed {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(match.Action)) {
	case "reject", "sniff", "hijack-dns", "resolve", "route-options":
		return true
	default:
		return false
	}
}

// MergeLayeredRules combines administrator rules and materialized user forward
// rules in a strict 3-layer order:
//  1. Infrastructure rules (sniff, hijack-dns, resolve, route-options, block/reject)
//  2. Opt-in bypass forward rules (BypassServerRoutes=true)
//  3. Server business split-routing rules
//  4. Default user forward rules (BypassServerRoutes=false), acting as fallback exits
//     before the server's final outbound.
func MergeLayeredRules(saved, derivedBypass, derivedDefault []model.RouteRule, forwardPrefix string) []model.RouteRule {
	rules := make([]model.RouteRule, 0, len(derivedBypass)+len(derivedDefault)+len(saved))
	if len(derivedBypass) == 0 && len(derivedDefault) == 0 {
		for _, rule := range saved {
			var match singbox.RuleInput
			if json.Unmarshal(rule.Match, &match) == nil && len(match.AuthUser) == 1 && strings.HasPrefix(match.AuthUser[0], forwardPrefix) {
				continue
			}
			rules = append(rules, rule)
		}
		return rules
	}
	leading := make([]model.RouteRule, 0, len(saved))
	trailing := make([]model.RouteRule, 0, len(saved))
	for _, rule := range saved {
		var match singbox.RuleInput
		parsed := json.Unmarshal(rule.Match, &match) == nil
		if parsed && len(match.AuthUser) == 1 && strings.HasPrefix(match.AuthUser[0], forwardPrefix) {
			continue
		}
		if PrecedesBypassForwardRule(rule, match, parsed) {
			leading = append(leading, rule)
		} else {
			trailing = append(trailing, rule)
		}
	}
	rules = append(rules, leading...)
	rules = append(rules, derivedBypass...)
	rules = append(rules, trailing...)
	rules = append(rules, derivedDefault...)
	return rules
}

// HasForwardIdentity reports whether a raw rule match references any derived
// user-forward auth_user identity.
func HasForwardIdentity(raw model.JSONText, forwardPrefix string) bool {
	var match singbox.RuleInput
	if json.Unmarshal(raw, &match) != nil {
		return false
	}
	for _, name := range match.AuthUser {
		if strings.HasPrefix(name, forwardPrefix) {
			return true
		}
	}
	return false
}
