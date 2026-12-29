package panel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

const (
	minCustomNodeSubscriptionInterval = 15
	maxCustomNodeSubscriptionInterval = 7 * 24 * 60
)

type customNodeSubscriptionManager struct {
	db               *gorm.DB
	locks            *keyedMutex[uint]
	audienceMu       sync.Mutex
	onNodesChanged   func(nodeIDs []uint)
	onServersChanged func(serverIDs []uint)
	// syncSource overrides the per-source sync in tests; nil means m.sync.
	syncSource func(ctx context.Context, id uint) error
	fetch      func(context.Context, *url.URL) ([]byte, error)
}

type customNodeSubscriptionSyncResult struct {
	Created  int `json:"created"`
	Updated  int `json:"updated"`
	Deleted  int `json:"deleted"`
	Total    int `json:"total"`
	Skipped  int `json:"skipped"`
	Filtered int `json:"filtered"`
}

func newCustomNodeSubscriptionManager(db *gorm.DB) *customNodeSubscriptionManager {
	return &customNodeSubscriptionManager{db: db, locks: newKeyedMutex[uint](), fetch: fetchRemoteSubscription}
}

// subscriptionManager keeps focused handler tests and other lightweight App
// constructions safe while NewApp still owns the long-lived production
// manager. The fallback is only used when a caller intentionally omitted the
// optional dependency.
func (a *App) subscriptionManager() *customNodeSubscriptionManager {
	if a.customSubscriptions != nil {
		return a.customSubscriptions
	}
	m := newCustomNodeSubscriptionManager(a.db)
	m.onNodesChanged = a.pushCustomNodeConsumers
	m.onServersChanged = a.pushManagedServers
	return m
}

func (a *App) pushManagedServers(serverIDs []uint) {
	if a == nil || a.orch == nil {
		return
	}
	for _, serverID := range normalizedIDs(serverIDs) {
		a.orch.PushConfigIfManaged(serverID)
	}
}

func normalizeCustomNodeSubscriptionInterval(minutes int) int {
	if minutes == 0 {
		return 60
	}
	if minutes < minCustomNodeSubscriptionInterval {
		return minCustomNodeSubscriptionInterval
	}
	if minutes > maxCustomNodeSubscriptionInterval {
		return maxCustomNodeSubscriptionInterval
	}
	return minutes
}

func validateCustomNodeSubscriptionURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, ok := singleRemoteSubscriptionURL(raw)
	if !ok {
		return "", errors.New("请输入完整的 HTTP(S) 订阅地址")
	}
	if len(raw) > 2048 {
		return "", errors.New("订阅地址过长")
	}
	return u.String(), nil
}

func (m *customNodeSubscriptionManager) lock(id uint) func() {
	return m.locks.lock(id)
}

func (m *customNodeSubscriptionManager) lockAudience() func() {
	m.audienceMu.Lock()
	return m.audienceMu.Unlock
}

func (a *App) lockCustomNodeSubscription(id *uint) func() {
	if id == nil || a.customSubscriptions == nil {
		return func() {}
	}
	return a.customSubscriptions.lock(*id)
}

func (m *customNodeSubscriptionManager) run(ctx context.Context) {
	// Let the HTTP server finish starting before the first due-source scan.
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}

	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		m.syncDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// customNodeSubscriptionSyncWorkers bounds background fan-out. Every sync does
// an outbound HTTP fetch followed by a write transaction, and SQLite runs on a
// single connection, so an unbounded burst (e.g. the first scan after start)
// would queue every admin request and traffic write behind it.
const customNodeSubscriptionSyncWorkers = 3

func (m *customNodeSubscriptionManager) syncDue(parent context.Context) {
	var sources []model.CustomNodeSubscription
	if err := m.db.Where("auto_update = ?", true).Find(&sources).Error; err != nil {
		log.Printf("custom subscriptions: list due sources: %v", err)
		return
	}
	now := time.Now()
	sem := make(chan struct{}, customNodeSubscriptionSyncWorkers)
	var wg sync.WaitGroup
	// Waiting for the round keeps scans from overlapping: a source still queued
	// from this round is not yet marked synced and would otherwise be fetched a
	// second time by the next tick.
	defer wg.Wait()
	for i := range sources {
		source := sources[i]
		interval := time.Duration(normalizeCustomNodeSubscriptionInterval(source.UpdateIntervalMinutes)) * time.Minute
		if source.LastSyncStatus == model.SubscriptionSyncFailed && interval > 30*time.Minute {
			interval = 30 * time.Minute
		}
		if source.LastSyncAt != nil && now.Sub(*source.LastSyncAt) < interval {
			continue
		}
		select {
		case <-parent.Done():
			return
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(id uint) {
			defer wg.Done()
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(parent, 30*time.Second)
			defer cancel()
			var err error
			if m.syncSource != nil {
				err = m.syncSource(ctx, id)
			} else {
				_, err = m.sync(ctx, id)
			}
			if err != nil {
				log.Printf("custom subscriptions: sync %d failed: %v", id, sanitizeHTTPError(err))
			}
		}(source.ID)
	}
}

func (m *customNodeSubscriptionManager) sync(ctx context.Context, id uint) (customNodeSubscriptionSyncResult, error) {
	unlock := m.lock(id)
	defer unlock()

	var source model.CustomNodeSubscription
	if err := m.db.First(&source, id).Error; err != nil {
		return customNodeSubscriptionSyncResult{}, err
	}
	now := time.Now()
	markFailure := func(err error) error {
		err = sanitizeHTTPError(err)
		message := trimRunes(err.Error(), 1000)
		if dbErr := m.db.Model(&model.CustomNodeSubscription{}).Where("id = ?", id).Updates(map[string]any{
			"last_sync_at":     &now,
			"last_error":       message,
			"last_sync_status": model.SubscriptionSyncFailed,
		}).Error; dbErr != nil {
			return fmt.Errorf("%v; save sync error: %w", err, dbErr)
		}
		recordPanelEvent(m.db, model.PanelEvent{
			Level:    panelEventLevelError,
			Category: panelEventCatSubscription,
			Action:   "订阅同步失败",
			Target:   source.Name,
			Message:  "外部节点订阅更新失败",
			Error:    message,
		})
		return err
	}
	compiledRules, err := compileNameRewriteRules(source.NameRewriteRules)
	if err != nil {
		return customNodeSubscriptionSyncResult{}, markFailure(err)
	}

	u, ok := singleRemoteSubscriptionURL(source.URL)
	if !ok {
		return customNodeSubscriptionSyncResult{}, markFailure(errors.New("保存的订阅地址无效"))
	}
	raw, err := m.fetch(ctx, u)
	if err != nil {
		return customNodeSubscriptionSyncResult{}, markFailure(err)
	}
	parsed, err := singbox.ParseSubscription(raw)
	if err != nil {
		return customNodeSubscriptionSyncResult{}, markFailure(err)
	}
	if len(parsed.Nodes) == 0 {
		return customNodeSubscriptionSyncResult{}, markFailure(errors.New("订阅没有返回可用节点，已保留上次同步结果"))
	}
	failedNames := make(map[string]bool, len(parsed.Skipped))
	for _, issue := range parsed.Skipped {
		if strings.TrimSpace(issue.SourceName) == "" {
			// An unidentified or truncated entry cannot establish which old rows
			// are still in the source. Keep the previous snapshot intact rather
			// than inserting new rows while retaining every unmatched old row.
			return customNodeSubscriptionSyncResult{}, markFailure(errors.New("订阅存在无法定位的解析失败条目或超出节点限制，已保留上次同步结果"))
		}
		failedNames[normalizeSubscriptionSourceName(issue.SourceName)] = true
	}

	desired := make(map[string]model.CustomNode, len(parsed.Nodes))
	order := make([]string, 0, len(parsed.Nodes))
	occurrences := make(map[string]int, len(parsed.Nodes))
	definitions := make(map[string]bool, len(parsed.Nodes))
	visibleCount := 0
	for i := range parsed.Nodes {
		definitionKey, keyErr := customNodeSubscriptionDefinitionKey(parsed.Nodes[i])
		if keyErr != nil {
			return customNodeSubscriptionSyncResult{}, markFailure(keyErr)
		}
		// A byte-for-byte-equivalent node is a provider duplicate, not a second
		// independently assignable endpoint. Ignore later copies before assigning
		// occurrence keys; same-name nodes with different connection data remain.
		if definitions[definitionKey] {
			continue
		}
		definitions[definitionKey] = true
		baseKey, keyErr := customNodeSubscriptionBaseKey(parsed.Nodes[i])
		if keyErr != nil {
			return customNodeSubscriptionSyncResult{}, markFailure(keyErr)
		}
		occurrence := occurrences[baseKey]
		occurrences[baseKey] = occurrence + 1
		row, key, buildErr := subscriptionCustomNode(source, parsed.Nodes[i], i, occurrence, compiledRules)
		if buildErr != nil {
			return customNodeSubscriptionSyncResult{}, markFailure(buildErr)
		}
		// Providers occasionally emit duplicate definitions. Keep the first row so
		// sort order is deterministic and one refresh cannot violate the unique key.
		if _, exists := desired[key]; exists {
			continue
		}
		desired[key] = row
		order = append(order, key)
		if !row.HiddenBySubscriptionRule {
			visibleCount++
		}
	}
	if len(desired) == 0 {
		return customNodeSubscriptionSyncResult{}, markFailure(errors.New("订阅节点均无法保存，已保留上次同步结果"))
	}

	result := customNodeSubscriptionSyncResult{
		Total: visibleCount, Skipped: len(parsed.Skipped), Filtered: len(desired) - visibleCount,
	}
	partial := len(parsed.Skipped) > 0
	var changedNodeIDs []uint
	var staleConsumerServerIDs []uint
	unlockAudience := m.lockAudience()
	defer unlockAudience()
	err = m.db.Transaction(func(tx *gorm.DB) error {
		var existing []model.CustomNode
		if err := tx.Where("subscription_id = ?", source.ID).Order("id").Find(&existing).Error; err != nil {
			return err
		}
		matchedDesired, matchedOrder, err := matchSubscriptionNodeKeys(existing, desired, order)
		if err != nil {
			return err
		}
		// A saved subscription is normally assigned as a complete set.  Keep
		// that intent when the upstream provider adds a node (or renames one,
		// which deliberately becomes a new row because the source name is part
		// of the stable key).  The inherited audience is the intersection of
		// every *visible* existing subscription node: a user who was granted
		// only part of a source must not gain its newly added nodes.  Hidden
		// rows are intentionally excluded because rule changes can temporarily
		// hide an otherwise independently assigned node.
		audience, inheritAudience, err := subscriptionNewNodeAudience(tx, existing)
		if err != nil {
			return err
		}
		byKey := make(map[string]*model.CustomNode, len(existing))
		for i := range existing {
			byKey[existing[i].SubscriptionKey] = &existing[i]
		}
		for _, key := range matchedOrder {
			want := matchedDesired[key]
			if current := byKey[key]; current != nil {
				if customNodeRowChanged(current, &want) {
					updates := map[string]any{
						"name": want.Name, "source_name": want.SourceName, "group": want.Group, "link": want.Link,
						"protocol": want.Protocol, "address": want.Address, "port": want.Port,
						"params": want.Params, "sort_order": want.SortOrder,
						"hidden_by_subscription_rule": want.HiddenBySubscriptionRule,
					}
					if err := tx.Model(current).Updates(updates).Error; err != nil {
						return err
					}
					changedNodeIDs = append(changedNodeIDs, current.ID)
				}
				result.Updated++
				delete(byKey, key)
				continue
			}
			if inheritAudience {
				audience.apply(&want)
			}
			if err := tx.Create(&want).Error; err != nil {
				return err
			}
			if err := syncCustomNodeGrants(tx, &want); err != nil {
				return err
			}
			result.Created++
		}
		// Only entries that actually failed in this snapshot may retain their
		// old definitions. One malformed node must not keep every deleted or
		// renamed node from all previous refreshes.
		retained := 0
		var staleIDs []uint
		staleByID := make(map[uint]*model.CustomNode)
		for _, stale := range byKey {
			sourceName := stale.SourceName
			if sourceName == "" {
				sourceName = stale.Name
			}
			if failedNames[normalizeSubscriptionSourceName(sourceName)] {
				retained++
				continue
			}
			staleIDs = append(staleIDs, stale.ID)
			staleByID[stale.ID] = stale
			if err := tx.Delete(stale).Error; err != nil {
				return err
			}
			if err := deleteUserNodeOrderRefs(tx, userNodeTypeCustom, []uint{stale.ID}); err != nil {
				return err
			}
			result.Deleted++
		}
		if len(staleIDs) > 0 {
			if err := tx.Where("custom_node_id IN ?", staleIDs).Delete(&model.UserCustomNodeGrant{}).Error; err != nil {
				return err
			}
			consumers, err := freezeStaleCustomNodeOutbounds(tx, staleByID, staleIDs)
			if err != nil {
				return err
			}
			staleConsumerServerIDs = consumers
		}
		var actualVisible int64
		if err := tx.Model(&model.CustomNode{}).
			Where("subscription_id = ? AND hidden_by_subscription_rule = ?", source.ID, false).
			Count(&actualVisible).Error; err != nil {
			return err
		}
		result.Total = int(actualVisible)
		lastError := ""
		updates := map[string]any{
			"last_sync_at":     &now,
			"last_error":       lastError,
			"last_sync_status": model.SubscriptionSyncSuccess,
			"source_type":      parsed.SourceType,
			"node_count":       actualVisible,
		}
		if partial {
			updates["last_sync_status"] = model.SubscriptionSyncPartial
			updates["last_error"] = fmt.Sprintf("有 %d 个节点解析失败，保留 %d 个仍在源中的旧节点", len(parsed.Skipped), retained)
		} else {
			updates["last_success_at"] = &now
		}
		return tx.Model(&model.CustomNodeSubscription{}).Where("id = ?", source.ID).Updates(updates).Error
	})
	if err != nil {
		return customNodeSubscriptionSyncResult{}, markFailure(fmt.Errorf("保存订阅节点失败: %w", err))
	}
	if len(changedNodeIDs) > 0 && m.onNodesChanged != nil {
		m.onNodesChanged(changedNodeIDs)
	}
	if len(staleConsumerServerIDs) > 0 && m.onServersChanged != nil {
		m.onServersChanged(staleConsumerServerIDs)
	}
	if partial {
		recordPanelEvent(m.db, model.PanelEvent{
			Level:    panelEventLevelWarn,
			Category: panelEventCatSubscription,
			Action:   "订阅部分同步",
			Target:   source.Name,
			Message:  fmt.Sprintf("共 %d 个节点（新增 %d / 更新 %d / 删除 %d）", result.Total, result.Created, result.Updated, result.Deleted),
			Error:    fmt.Sprintf("有 %d 个节点解析失败", result.Skipped),
		})
	} else if result.Created > 0 || result.Updated > 0 || result.Deleted > 0 {
		recordPanelEvent(m.db, model.PanelEvent{
			Level:    panelEventLevelInfo,
			Category: panelEventCatSubscription,
			Action:   "订阅已同步",
			Target:   source.Name,
			Message:  fmt.Sprintf("共 %d 个节点（新增 %d / 更新 %d / 删除 %d）", result.Total, result.Created, result.Updated, result.Deleted),
		})
	}
	return result, nil
}

func customNodeRowChanged(current, want *model.CustomNode) bool {
	if current.Name != want.Name ||
		current.SourceName != want.SourceName ||
		current.Group != want.Group ||
		current.Link != want.Link ||
		current.Protocol != want.Protocol ||
		current.Address != want.Address ||
		current.Port != want.Port ||
		current.SortOrder != want.SortOrder ||
		current.HiddenBySubscriptionRule != want.HiddenBySubscriptionRule {
		return true
	}
	return !equivalentOptionalJSON([]byte(current.Params), []byte(want.Params))
}

// freezeStaleCustomNodeOutbounds detaches outbounds referencing deleted
// subscription nodes while snapshotting each node's last known-good connection
// parameters (preserving local outbound options like detour) so they do not
// silently revert to stale creation-time settings.
func freezeStaleCustomNodeOutbounds(tx *gorm.DB, staleByID map[uint]*model.CustomNode, staleIDs []uint) ([]uint, error) {
	var outbounds []model.Outbound
	if err := tx.Where("source_kind = ? AND source_id IN ?", model.OutboundSourceCustomNode, staleIDs).Find(&outbounds).Error; err != nil {
		return nil, err
	}
	var consumerServerIDs []uint
	for i := range outbounds {
		ob := &outbounds[i]
		if ob.ServerID != 0 {
			consumerServerIDs = append(consumerServerIDs, ob.ServerID)
		}
		updates := map[string]any{
			"source_kind": "",
			"source_id":   0,
		}
		if stale := staleByID[ob.SourceID]; stale != nil {
			if n, ok := (*App)(nil).customNodeToNode(stale); ok {
				if body, err := outboundFromClientNode(n.clientNode()); err == nil {
					mergedSettings := mergeLocalOutboundFields(json.RawMessage(ob.Settings), body.Settings)
					updates["type"] = body.Type
					updates["settings"] = model.JSONText(mergedSettings)
				}
			}
		}
		if err := tx.Model(&model.Outbound{}).Where("id = ?", ob.ID).Updates(updates).Error; err != nil {
			return nil, err
		}
	}
	return normalizedIDs(consumerServerIDs), nil
}

func mergeLocalOutboundFields(existing, next json.RawMessage) json.RawMessage {
	var oldMap map[string]any
	if len(existing) == 0 || json.Unmarshal(existing, &oldMap) != nil {
		return next
	}
	detour, ok := oldMap["detour"].(string)
	if !ok || strings.TrimSpace(detour) == "" {
		return next
	}
	var nextMap map[string]any
	if len(next) == 0 || json.Unmarshal(next, &nextMap) != nil || nextMap == nil {
		return next
	}
	nextMap["detour"] = detour
	out, err := json.Marshal(nextMap)
	if err != nil {
		return next
	}
	return out
}

// customNodeAudience is the assignment portion of a CustomNode.  Keeping it
// separate from the connection fields makes it explicit that subscription
// refreshes only inherit access policy and never credentials or node options.
type customNodeAudience struct {
	AllUsers        bool
	UserIDs         []uint
	ExcludedUserIDs []uint
}

func (a customNodeAudience) apply(node *model.CustomNode) {
	node.AllUsers = a.AllUsers
	node.UserIDs = append([]uint{}, a.UserIDs...)
	node.ExcludedUserIDs = append([]uint{}, a.ExcludedUserIDs...)
}

// subscriptionNewNodeAudience derives the access policy for nodes newly seen
// during a refresh.  It grants only users who can currently use every visible
// node from this source, which preserves intentional per-node assignments.
//
// If all source nodes are global, retain the global form (with the union of
// exclusions) so accounts created later still receive the same subscription.
// Any mixed/global-per-user source is represented as an explicit list of the
// current users that have the complete source.
func subscriptionNewNodeAudience(db *gorm.DB, existing []model.CustomNode) (customNodeAudience, bool, error) {
	visible := make([]model.CustomNode, 0, len(existing))
	for i := range existing {
		if !existing[i].HiddenBySubscriptionRule {
			visible = append(visible, existing[i])
		}
	}
	if len(visible) == 0 {
		return customNodeAudience{}, false, nil
	}

	allUsers := true
	excluded := make([]uint, 0)
	for i := range visible {
		if !visible[i].AllUsers {
			allUsers = false
			break
		}
		excluded = append(excluded, visible[i].ExcludedUserIDs...)
	}
	if allUsers {
		return customNodeAudience{
			AllUsers:        true,
			UserIDs:         []uint{},
			ExcludedUserIDs: normalizedIDs(excluded),
		}, true, nil
	}

	var users []model.User
	if err := db.Select("id").Find(&users).Error; err != nil {
		return customNodeAudience{}, false, err
	}
	granted := make([]uint, 0, len(users))
	for i := range users {
		hasEveryNode := true
		for j := range visible {
			if !visible[j].HasUser(users[i].ID) {
				hasEveryNode = false
				break
			}
		}
		if hasEveryNode {
			granted = append(granted, users[i].ID)
		}
	}
	return customNodeAudience{
		AllUsers:        false,
		UserIDs:         normalizedIDs(granted),
		ExcludedUserIDs: []uint{},
	}, true, nil
}

func subscriptionCustomNode(source model.CustomNodeSubscription, item singbox.ImportedNode, index, occurrence int, rules []compiledNameRewriteRule) (model.CustomNode, string, error) {
	params, err := json.Marshal(item.Params)
	if err != nil {
		return model.CustomNode{}, "", fmt.Errorf("节点 %q 参数无法保存: %w", item.Name, err)
	}
	link := strings.TrimSpace(item.Link)
	if len(link) > 16384 {
		link = ""
	}
	sourceName := normalizeSubscriptionSourceName(item.Name)
	name, hidden := applySubscriptionNodeRules(sourceName, item.Protocol, rules)
	validation := customNodeReq{
		Name: name, Link: link, Protocol: item.Protocol,
		Address: item.Address, Port: item.Port, Params: params,
	}
	if _, err := validateCustomNode(&validation); err != nil {
		return model.CustomNode{}, "", fmt.Errorf("节点 %q 无法保存: %w", item.Name, err)
	}
	key, err := customNodeSubscriptionKey(item, occurrence)
	if err != nil {
		return model.CustomNode{}, "", err
	}
	return model.CustomNode{
		AllUsers: false, UserIDs: []uint{}, ExcludedUserIDs: []uint{},
		Name: name, SourceName: sourceName, Group: source.Group,
		Link: validation.Link, Protocol: validation.Protocol, Address: validation.Address,
		Port: validation.Port, Params: model.JSONText(params),
		HiddenBySubscriptionRule: hidden,
		SortOrder:                source.BaseSortOrder + index, SubscriptionID: &source.ID, SubscriptionKey: key,
	}, key, nil
}

func customNodeSubscriptionBaseKey(item singbox.ImportedNode) (string, error) {
	// Providers normally keep display names stable while rotating endpoint or
	// credentials. Matching by protocol+name preserves the row's user audience
	// through those rotations. A rename is treated as a remove+add, which matches
	// the subscription's visible node list.
	canonical := struct {
		Protocol string `json:"protocol"`
		Name     string `json:"name"`
	}{
		Protocol: strings.ToLower(strings.TrimSpace(item.Protocol)),
		Name:     strings.TrimSpace(item.Name),
	}
	if canonical.Name == "" {
		canonical.Name = fmt.Sprintf("%s %s:%d", canonical.Protocol, strings.ToLower(strings.TrimSpace(item.Address)), item.Port)
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func customNodeSubscriptionDefinitionKey(item singbox.ImportedNode) (string, error) {
	canonical := struct {
		Name     string         `json:"name"`
		Link     string         `json:"link,omitempty"`
		Protocol string         `json:"protocol"`
		Address  string         `json:"address"`
		Port     int            `json:"port"`
		Params   map[string]any `json:"params,omitempty"`
	}{
		Name: strings.TrimSpace(item.Name), Link: strings.TrimSpace(item.Link),
		Protocol: strings.ToLower(strings.TrimSpace(item.Protocol)),
		Address:  strings.ToLower(strings.TrimSpace(item.Address)), Port: item.Port, Params: item.Params,
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func customNodeSubscriptionKey(item singbox.ImportedNode, occurrence int) (string, error) {
	base, err := customNodeSubscriptionBaseKey(item)
	if err != nil {
		return "", err
	}
	if occurrence == 0 {
		return base, nil
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", base, occurrence)))
	return hex.EncodeToString(sum[:]), nil
}
