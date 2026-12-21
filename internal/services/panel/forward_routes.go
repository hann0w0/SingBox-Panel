package panel

import (
	"encoding/json"
	"time"

	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
	"github.com/hann0w0/singbox-panel/internal/services/panel/routing"
)

func privateOutboundRuntimeTag(ownerUserID, outboundID uint) string {
	return routing.RuntimePrivateOutboundTag(ownerUserID, outboundID)
}

func parsePrivateOutboundRuntimeTag(tag string) (uint, uint, bool) {
	return routing.ParseRuntimePrivateOutboundTag(tag)
}

// materializeForwardRoutes builds the 3-layer routing pipeline for one server
// by delegating rule ordering to internal/services/panel/routing.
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
	return routing.MergeLayeredRules(saved, derivedBypass, derivedDefault, forwardTrafficNamePrefix), nil
}

func derivedForwardMatch(raw model.JSONText) bool {
	return routing.HasForwardIdentity(raw, forwardTrafficNamePrefix)
}
