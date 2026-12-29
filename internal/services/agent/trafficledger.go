package agent

import (
	"time"

	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

// maxTrafficTombstones bounds remembered closed connections. sing-box keeps
// its last 1000 closed connections and replays them on every new stream
// subscription, so the agent must remember at least that many to avoid
// counting a replayed connection twice.
const maxTrafficTombstones = 4096

// Preserve collection minutes until identity discovery. The panel may split
// a UTC hour at local midnight, including half-hour and quarter-hour zones.
const maxUnassignedTrafficHours = 24
const maxUnassignedMinutes = maxUnassignedTrafficHours * 60
const maxTotalUnassignedBuckets = 65536

func (s *trafficSampler) setStatsStreamDisabled(disabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statsStreamDisabled = disabled
	if disabled && s.unassignedCount > 0 {
		for _, entry := range s.ledger {
			entry.unassigned = nil
		}
		for _, entry := range s.tombstones {
			entry.unassigned = nil
		}
		s.unassignedCount = 0
	}
}

// ledgerEntry is the accounting state of one sing-box connection. Both the
// Clash poll and the API connection stream report cumulative per-connection
// totals for the same connection ids; the ledger counts only the part of an
// observed total that has not been counted yet, so whichever source sees a
// byte first counts it and the other never counts it again.
type ledgerEntry struct {
	inbound string
	user    string
	// counted is the highest observed total; baseline is the part of it that
	// predates the first successful node sample and is never attributed.
	counted  [2]uint64
	baseline [2]uint64
	// userCounted is the attributed part already credited to user or excluded
	// after its identity-discovery window expired. A user that becomes known
	// later is credited only the remaining, timestamped part once.
	userCounted [2]uint64
	firstSeen   time.Time
	unassigned  map[int64][2]uint64
	windowStart int64
}

type userTrafficKey struct {
	inbound string
	user    string
}

func (entry *ledgerEntry) pruneUnassigned(now time.Time) {
	if len(entry.unassigned) == 0 {
		return
	}
	start := now.UTC().Truncate(time.Hour).Add(-(maxUnassignedTrafficHours - 1) * time.Hour).Unix()
	end := start + maxUnassignedMinutes*60
	// Scan once per UTC hour. A backward clock step also changes the window.
	if entry.windowStart == start && len(entry.unassigned) <= maxUnassignedMinutes {
		return
	}
	entry.windowStart = start
	for minute, value := range entry.unassigned {
		if minute < start {
			entry.userCounted[0] += value[0]
			entry.userCounted[1] += value[1]
			delete(entry.unassigned, minute)
		} else if minute >= end {
			// Retain already observed bytes when clock calibration moves backwards.
			delete(entry.unassigned, minute)
			key := now.UTC().Truncate(time.Minute).Unix()
			current := entry.unassigned[key]
			entry.unassigned[key] = [2]uint64{current[0] + value[0], current[1] + value[1]}
		}
	}
	if len(entry.unassigned) == 0 {
		entry.unassigned = nil
	}
}

// observeConnection records a cumulative total for one connection and
// attributes the uncounted part to its inbound and (when known) its user.
// baseline marks a connection first seen with history that predates the
// accounting window. Callers hold s.mu.
func (s *trafficSampler) observeConnection(id, inbound, user string, total [2]uint64, baseline bool, now time.Time) {
	entry := s.ledger[id]
	if entry == nil {
		entry = s.tombstones[id]
	}
	if entry == nil {
		entry = &ledgerEntry{firstSeen: now}
		if baseline {
			entry.counted = total
			entry.baseline = total
		}
		s.ledger[id] = entry
	}
	if entry.inbound == "" {
		entry.inbound = inbound
	}
	if entry.user == "" {
		entry.user = user
	}
	var delta [2]uint64
	for i := range total {
		if total[i] > entry.counted[i] {
			delta[i] = total[i] - entry.counted[i]
			entry.counted[i] = total[i]
			if !s.haveSample {
				// The stream can start before Clash, or update an entry first seen
				// by an earlier stream event. Keep advancing its baseline until the
				// node counter baseline exists; none of these bytes may be billed.
				entry.baseline[i] += delta[i]
			}
		}
	}
	if !s.haveSample {
		return
	}
	if entry.inbound == "" {
		return
	}
	if delta[0] > 0 || delta[1] > 0 {
		window := s.portWindow[entry.inbound]
		window[0] += delta[0]
		window[1] += delta[1]
		s.portWindow[entry.inbound] = window
		port := s.pendingPorts[entry.inbound]
		port.Inbound = entry.inbound
		port.Upload += delta[0]
		port.Download += delta[1]
		s.pendingPorts[entry.inbound] = port
		s.addPortBucket(now, entry.inbound, delta)
	}
	effectiveNow := s.effectiveNowLocked(now)
	if entry.user == "" {
		if s.statsStreamDisabled {
			return
		}
		if delta[0] != 0 || delta[1] != 0 {
			key := effectiveNow.UTC().Truncate(time.Minute).Unix()
			if entry.unassigned == nil {
				if s.unassignedCount < maxTotalUnassignedBuckets {
					entry.unassigned = make(map[int64][2]uint64)
				}
			}
			if entry.unassigned != nil {
				if _, exists := entry.unassigned[key]; exists || s.unassignedCount < maxTotalUnassignedBuckets {
					if !exists {
						s.unassignedCount++
					}
					v := entry.unassigned[key]
					v[0] += delta[0]
					v[1] += delta[1]
					entry.unassigned[key] = v
				} else {
					entry.userCounted[0] += delta[0]
					entry.userCounted[1] += delta[1]
				}
			} else {
				entry.userCounted[0] += delta[0]
				entry.userCounted[1] += delta[1]
			}
		}
		before := len(entry.unassigned)
		entry.pruneUnassigned(effectiveNow)
		s.unassignedCount -= before - len(entry.unassigned)
		if s.unassignedCount < 0 {
			s.unassignedCount = 0
		}
		return
	}
	before := len(entry.unassigned)
	entry.pruneUnassigned(effectiveNow)
	s.unassignedCount -= before - len(entry.unassigned)
	if s.unassignedCount < 0 {
		s.unassignedCount = 0
	}
	var userDelta [2]uint64
	for i := range userDelta {
		attributed := entry.counted[i] - entry.baseline[i]
		if attributed > entry.userCounted[i] {
			userDelta[i] = attributed - entry.userCounted[i]
			entry.userCounted[i] = attributed
		}
	}
	if userDelta[0] == 0 && userDelta[1] == 0 {
		return
	}
	key := userTrafficKey{inbound: entry.inbound, user: entry.user}
	pending := s.pendingUsers[key]
	pending.Inbound = entry.inbound
	pending.User = entry.user
	pending.Upload += userDelta[0]
	pending.Download += userDelta[1]
	s.pendingUsers[key] = pending
	// A user may become known after Clash already counted its bytes. Attribute
	// those bytes to their original collection buckets, not the discovery time,
	// without rebasing live minute buckets back to the historical minute.
	nowKey := effectiveNow.UTC().Truncate(time.Minute).Unix()
	s.rebaseFutureClockLocked(nowKey)
	remaining := userDelta
	for bucket, value := range entry.unassigned {
		credit := [2]uint64{min(value[0], remaining[0]), min(value[1], remaining[1])}
		if credit[0] == 0 && credit[1] == 0 {
			continue
		}
		targetBucket := min(bucket, nowKey)
		s.addHistoricalUserBucket(targetBucket, key, credit)
		remaining[0] -= credit[0]
		remaining[1] -= credit[1]
	}
	s.unassignedCount -= len(entry.unassigned)
	if s.unassignedCount < 0 {
		s.unassignedCount = 0
	}
	entry.unassigned = nil
	if remaining[0] != 0 || remaining[1] != 0 {
		s.addUserBucket(now, key, remaining)
	}
}

// closeConnection moves an active entry to the bounded tombstone set, so a
// later final total (stream CLOSED, or a closed connection replayed by a new
// subscription) only adds what was not yet counted. Callers hold s.mu.
func (s *trafficSampler) closeConnection(id string) {
	entry := s.ledger[id]
	if entry == nil {
		return
	}
	delete(s.ledger, id)
	if _, exists := s.tombstones[id]; !exists {
		s.tombstoneOrder = append(s.tombstoneOrder, id)
	}
	s.tombstones[id] = entry
	for len(s.tombstoneOrder) > maxTrafficTombstones {
		evictedID := s.tombstoneOrder[0]
		if evicted := s.tombstones[evictedID]; evicted != nil {
			s.unassignedCount -= len(evicted.unassigned)
			if s.unassignedCount < 0 {
				s.unassignedCount = 0
			}
		}
		delete(s.tombstones, evictedID)
		s.tombstoneOrder[0] = ""
		s.tombstoneOrder = s.tombstoneOrder[1:]
	}
	if cap(s.tombstoneOrder) > 2*maxTrafficTombstones && len(s.tombstoneOrder) <= maxTrafficTombstones {
		compacted := make([]string, len(s.tombstoneOrder), maxTrafficTombstones)
		copy(compacted, s.tombstoneOrder)
		s.tombstoneOrder = compacted
	}
}

// closeMissing closes active entries absent from a complete view of active
// connections taken at viewStartedAt. Entries first seen after that moment
// may be newer than the view and are kept. Callers hold s.mu.
func (s *trafficSampler) closeMissing(active map[string]bool, viewStartedAt time.Time) {
	for id, entry := range s.ledger {
		if !active[id] && entry.firstSeen.Before(viewStartedAt) {
			s.closeConnection(id)
		}
	}
}

// pendingUser returns the unsent delta for one inbound user (tests).
func (s *trafficSampler) pendingUser(inbound, user string) protocol.UserTrafficSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pendingUsers[userTrafficKey{inbound: inbound, user: user}]
}
