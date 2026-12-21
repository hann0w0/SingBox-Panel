package panel

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

const privateOutboundRuntimeTagPrefix = "ufwd_u"

// privateOutboundRuntimeTag projects a user-owned exit into an isolated
// sing-box outbound tag namespace so user exit names can never collide with
// shared server outbounds or imported overlays.
func privateOutboundRuntimeTag(ownerUserID, outboundID uint) string {
	return fmt.Sprintf("%s%d_o%d", privateOutboundRuntimeTagPrefix, ownerUserID, outboundID)
}

// parsePrivateOutboundRuntimeTag extracts (ownerUserID, outboundID) from an
// isolated runtime outbound tag created by privateOutboundRuntimeTag.
func parsePrivateOutboundRuntimeTag(tag string) (uint, uint, bool) {
	if !strings.HasPrefix(tag, privateOutboundRuntimeTagPrefix) {
		return 0, 0, false
	}
	rest := strings.TrimPrefix(tag, privateOutboundRuntimeTagPrefix)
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

// materializeForwardRoutes builds the 3-layer routing pipeline for one server:
//  1. Infrastructure layer (sniff, hijack-dns, resolve, route-options, block/reject)
//  2. Opt-in bypass forwards (BypassServerRoutes=true), followed by server business routes
//  3. Default user forwards (BypassServerRoutes=false), acting as per-forward fallback
//     exits before the server's final outbound so server split-routing remains intact.
func materializeForwardRoutes(db *gorm.DB, serverID uint, inbounds []model.Inbound, saved []model.RouteRule, loc *time.Location) ([]model.RouteRule, error) {
	var forwards []model.UserForward
	if err := db.Where("server_id = ?", serverID).Order("id").Find(&forwards).Error; err != nil {
		return nil, err
	}
	var users []model.User
	var outbounds []model.Outbound
	if len(forwards) > 0 {
		var userIDs []uint
		for _, forward := range forwards {
			userIDs = append(userIDs, forward.UserID)
		}
		if err := db.Where("id IN ?", normalizedIDs(userIDs)).Find(&users).Error; err != nil {
			return nil, err
		}
		if err := db.Where("id IN ?", forwardOutboundIDs(forwards)).Find(&outbounds).Error; err != nil {
			return nil, err
		}
	}
	exceeded, err := exceededQuotaUsers(db, users, time.Now(), loc)
	if err != nil {
		return nil, err
	}
	usersByID := make(map[uint]model.User, len(users))
	for _, user := range users {
		usersByID[user.ID] = user
	}
	inboundsByID := make(map[uint]model.Inbound, len(inbounds))
	for _, inbound := range inbounds {
		inboundsByID[inbound.ID] = inbound
	}
	outboundsByID := make(map[uint]model.Outbound, len(outbounds))
	for _, outbound := range outbounds {
		outboundsByID[outbound.ID] = outbound
	}
	derivedBypass := make([]model.RouteRule, 0, len(forwards))
	derivedDefault := make([]model.RouteRule, 0, len(forwards))
	for _, forward := range forwards {
		user, userExists := usersByID[forward.UserID]
		inbound, inboundExists := inboundsByID[forward.InboundID]
		outbound, outboundExists := outboundsByID[forward.OutboundID]
		if !userExists || !inboundExists || !outboundExists || !userActive(&user) || exceeded[user.ID] || !user.ForwardingEnabled || !user.HasInbound(serverID, inbound.ID) || outbound.OwnerUserID != user.ID || outbound.ServerID != 0 {
			continue
		}
		var settings singbox.InboundSettings
		if json.Unmarshal(inbound.Settings, &settings) != nil || !settings.UseMultiUser(string(inbound.Type)) {
			continue
		}
		match, err := json.Marshal(singbox.RuleInput{
			Action:   "route",
			AuthUser: []string{forwardTrafficName(&user, forward.ID)},
			Inbound:  []string{inbound.Tag},
		})
		if err != nil {
			return nil, err
		}
		rule := model.RouteRule{
			ServerID: serverID,
			Outbound: privateOutboundRuntimeTag(outbound.OwnerUserID, outbound.ID),
			Match:    model.JSONText(match),
			Enabled:  true,
		}
		if forward.BypassServerRoutes {
			derivedBypass = append(derivedBypass, rule)
		} else {
			derivedDefault = append(derivedDefault, rule)
		}
	}
	rules := make([]model.RouteRule, 0, len(derivedBypass)+len(derivedDefault)+len(saved))
	if len(derivedBypass) == 0 && len(derivedDefault) == 0 {
		for _, rule := range saved {
			var match singbox.RuleInput
			if json.Unmarshal(rule.Match, &match) == nil && len(match.AuthUser) == 1 && strings.HasPrefix(match.AuthUser[0], forwardTrafficNamePrefix) {
				continue
			}
			rules = append(rules, rule)
		}
		return rules, nil
	}
	leading := make([]model.RouteRule, 0, len(saved))
	trailing := make([]model.RouteRule, 0, len(saved))
	for _, rule := range saved {
		var match singbox.RuleInput
		parsed := json.Unmarshal(rule.Match, &match) == nil
		if parsed && len(match.AuthUser) == 1 && strings.HasPrefix(match.AuthUser[0], forwardTrafficNamePrefix) {
			continue
		}
		if precedesDerivedForwardRule(rule, match, parsed) {
			leading = append(leading, rule)
		} else {
			trailing = append(trailing, rule)
		}
	}
	rules = append(rules, leading...)
	rules = append(rules, derivedBypass...)
	rules = append(rules, trailing...)
	rules = append(rules, derivedDefault...)
	return rules, nil
}

// precedesDerivedForwardRule keeps administrator inspection, DNS, and blocking
// rules ahead of bypass user-forward routes so derived nodes still undergo
// protocol sniffing and cannot bypass server-level block/reject policies.
func precedesDerivedForwardRule(rule model.RouteRule, match singbox.RuleInput, parsed bool) bool {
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

func derivedForwardMatch(raw model.JSONText) bool {
	var match singbox.RuleInput
	if json.Unmarshal(raw, &match) != nil {
		return false
	}
	for _, name := range match.AuthUser {
		if strings.HasPrefix(name, forwardTrafficNamePrefix) {
			return true
		}
	}
	return false
}
