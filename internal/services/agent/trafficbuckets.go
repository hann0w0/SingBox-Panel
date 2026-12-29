package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

type collectedTrafficBucket struct {
	protocol.TrafficTimeBucket
	ports map[string]protocol.PortTrafficSnapshot
	users map[userTrafficKey]protocol.UserTrafficSnapshot
}

const maxBufferedTrafficMinutes = 10080 // 7 days of minute buckets

// Callers hold s.mu. Collection runs regardless of panel connectivity.
func (s *trafficSampler) bucket(now time.Time) *collectedTrafficBucket {
	key := s.effectiveNowLocked(now).UTC().Truncate(time.Minute).Unix()
	s.rebaseFutureClockLocked(key)
	return s.bucketAtLocked(key)
}

// bucketAtLocked returns (or creates) a bucket for an explicit UTC timestamp
// without rebasing newer buckets. Historical attributions (such as late user
// identity replay from unassigned minute buckets) must use this so an earlier
// timestamp never masquerades as a backward clock jump.
func (s *trafficSampler) bucketAtLocked(key int64) *collectedTrafficBucket {
	if s.buckets == nil {
		s.buckets = make(map[int64]*collectedTrafficBucket)
	}
	b := s.buckets[key]
	if b == nil {
		b = &collectedTrafficBucket{TrafficTimeBucket: protocol.TrafficTimeBucket{Time: key},
			ports: make(map[string]protocol.PortTrafficSnapshot), users: make(map[userTrafficKey]protocol.UserTrafficSnapshot)}
		s.buckets[key] = b
		s.trimExcessBucketsLocked()
	}
	return b
}

// rebaseFutureClockLocked repairs timestamps recorded before NTP stepped a
// fast RTC clock backward. Without this, an unacknowledged report stamped in
// the future is rejected by the panel forever and blocks all subsequent reports.
func (s *trafficSampler) rebaseFutureClockLocked(nowKey int64) {
	if s.report != nil {
		rebased := false
		for i := range s.report.Buckets {
			if s.report.Buckets[i].Time > nowKey {
				s.report.Buckets[i].Time = nowKey
				rebased = true
			}
		}
		if rebased && len(s.report.Buckets) > 1 {
			s.report.Buckets = mergeReportBucketsByTime(s.report.Buckets)
		}
	}
	var futureKeys []int64
	for k := range s.buckets {
		if k > nowKey {
			futureKeys = append(futureKeys, k)
		}
	}
	if len(futureKeys) == 0 {
		return
	}
	dst := s.buckets[nowKey]
	if dst == nil {
		dst = &collectedTrafficBucket{
			TrafficTimeBucket: protocol.TrafficTimeBucket{Time: nowKey},
			ports:             make(map[string]protocol.PortTrafficSnapshot),
			users:             make(map[userTrafficKey]protocol.UserTrafficSnapshot),
		}
		s.buckets[nowKey] = dst
	}
	for _, fk := range futureKeys {
		mergeCollectedTrafficBucket(dst, s.buckets[fk])
		delete(s.buckets, fk)
	}
}

func (s *trafficSampler) trimExcessBucketsLocked() {
	for len(s.buckets) > maxBufferedTrafficMinutes {
		var oldest, secondOldest int64
		hasOldest, hasSecond := false, false
		for k := range s.buckets {
			if !hasOldest || k < oldest {
				if hasOldest {
					secondOldest, hasSecond = oldest, true
				}
				oldest, hasOldest = k, true
			} else if !hasSecond || k < secondOldest {
				secondOldest, hasSecond = k, true
			}
		}
		if !hasOldest || !hasSecond {
			return
		}
		mergeCollectedTrafficBucket(s.buckets[secondOldest], s.buckets[oldest])
		delete(s.buckets, oldest)
	}
}

func mergeCollectedTrafficBucket(dst, src *collectedTrafficBucket) {
	if dst == nil || src == nil {
		return
	}
	dst.Upload += src.Upload
	dst.Download += src.Download
	dst.UploadRate = max(dst.UploadRate, src.UploadRate)
	dst.DownloadRate = max(dst.DownloadRate, src.DownloadRate)
	dst.TCPConnections = max(dst.TCPConnections, src.TCPConnections)
	dst.UDPConnections = max(dst.UDPConnections, src.UDPConnections)
	dst.HostUpload += src.HostUpload
	dst.HostDownload += src.HostDownload
	dst.HostUploadRate = max(dst.HostUploadRate, src.HostUploadRate)
	dst.HostDownloadRate = max(dst.HostDownloadRate, src.HostDownloadRate)
	for tag, p := range src.ports {
		cur := dst.ports[tag]
		cur.Inbound = tag
		cur.Upload += p.Upload
		cur.Download += p.Download
		cur.UploadRate = max(cur.UploadRate, p.UploadRate)
		cur.DownloadRate = max(cur.DownloadRate, p.DownloadRate)
		dst.ports[tag] = cur
	}
	for uk, u := range src.users {
		cur := dst.users[uk]
		cur.Inbound, cur.User = uk.inbound, uk.user
		cur.Upload += u.Upload
		cur.Download += u.Download
		dst.users[uk] = cur
	}
}

func mergeReportBucketsByTime(buckets []protocol.TrafficTimeBucket) []protocol.TrafficTimeBucket {
	byTime := make(map[int64]*collectedTrafficBucket, len(buckets))
	keys := make([]int64, 0, len(buckets))
	for _, b := range buckets {
		dst := byTime[b.Time]
		if dst == nil {
			dst = &collectedTrafficBucket{
				TrafficTimeBucket: protocol.TrafficTimeBucket{Time: b.Time},
				ports:             make(map[string]protocol.PortTrafficSnapshot),
				users:             make(map[userTrafficKey]protocol.UserTrafficSnapshot),
			}
			byTime[b.Time] = dst
			keys = append(keys, b.Time)
		}
		src := &collectedTrafficBucket{
			TrafficTimeBucket: b,
			ports:             make(map[string]protocol.PortTrafficSnapshot, len(b.Ports)),
			users:             make(map[userTrafficKey]protocol.UserTrafficSnapshot, len(b.Users)),
		}
		for _, p := range b.Ports {
			src.ports[p.Inbound] = p
		}
		for _, u := range b.Users {
			src.users[userTrafficKey{inbound: u.Inbound, user: u.User}] = u
		}
		mergeCollectedTrafficBucket(dst, src)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	out := make([]protocol.TrafficTimeBucket, 0, len(keys))
	for _, k := range keys {
		b := byTime[k]
		item := b.TrafficTimeBucket
		for _, p := range b.ports {
			item.Ports = append(item.Ports, p)
		}
		for _, u := range b.users {
			item.Users = append(item.Users, u)
		}
		sort.Slice(item.Ports, func(i, j int) bool { return item.Ports[i].Inbound < item.Ports[j].Inbound })
		sort.Slice(item.Users, func(i, j int) bool {
			if item.Users[i].Inbound != item.Users[j].Inbound {
				return item.Users[i].Inbound < item.Users[j].Inbound
			}
			return item.Users[i].User < item.Users[j].User
		})
		out = append(out, item)
	}
	return out
}

func (s *trafficSampler) addPortBucket(now time.Time, inbound string, delta [2]uint64) {
	b := s.bucket(now)
	p := b.ports[inbound]
	p.Inbound = inbound
	p.Upload += delta[0]
	p.Download += delta[1]
	b.ports[inbound] = p
}

func (s *trafficSampler) addUserBucket(now time.Time, key userTrafficKey, delta [2]uint64) {
	b := s.bucket(now)
	addUserDeltaToBucket(b, key, delta)
}

func (s *trafficSampler) addHistoricalUserBucket(bucketUnix int64, key userTrafficKey, delta [2]uint64) {
	b := s.bucketAtLocked(bucketUnix)
	addUserDeltaToBucket(b, key, delta)
}

func addUserDeltaToBucket(b *collectedTrafficBucket, key userTrafficKey, delta [2]uint64) {
	u := b.users[key]
	u.Inbound, u.User = key.inbound, key.user
	u.Upload += delta[0]
	u.Download += delta[1]
	b.users[key] = u
}

func cloneTrafficReport(src *protocol.TrafficReport) *protocol.TrafficReport {
	if src == nil {
		return nil
	}
	dst := *src
	if len(src.Buckets) > 0 {
		dst.Buckets = make([]protocol.TrafficTimeBucket, len(src.Buckets))
		for i, b := range src.Buckets {
			copied := b
			if len(b.Ports) > 0 {
				copied.Ports = append([]protocol.PortTrafficSnapshot(nil), b.Ports...)
			}
			if len(b.Users) > 0 {
				copied.Users = append([]protocol.UserTrafficSnapshot(nil), b.Users...)
			}
			dst.Buckets[i] = copied
		}
	}
	return &dst
}

// accountingSnapshot freezes one bounded batch, leaving newly collected
// bytes in separate buckets. Successful socket writes do not drain it: only
// the panel's post-commit receipt can do that, even after a reconnect.
func (s *trafficSampler) accountingSnapshot() *protocol.TrafficSnapshot {
	snapshot := s.snapshot()
	if snapshot == nil {
		snapshot = &protocol.TrafficSnapshot{Unavailable: true}
	}
	s.mu.Lock()
	freeze := s.report == nil && len(s.buckets) > 0
	if freeze {
		if s.accountingSession == "" {
			s.accountingSession = uuid.NewString()
		}
		keys := make([]int64, 0, len(s.buckets))
		for key := range s.buckets {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
		if len(keys) > 128 {
			keys = keys[:128]
		}
		s.reportSequence++
		s.report = &protocol.TrafficReport{Session: s.accountingSession, Sequence: s.reportSequence}
		entries := 0
		for _, key := range keys {
			b := s.buckets[key]
			out := b.TrafficTimeBucket
			for tag, p := range b.ports {
				if entries >= 4096 {
					break
				}
				out.Ports = append(out.Ports, p)
				delete(b.ports, tag)
				entries++
			}
			for key, u := range b.users {
				if entries >= 4096 {
					break
				}
				out.Users = append(out.Users, u)
				delete(b.users, key)
				entries++
			}
			sort.Slice(out.Ports, func(i, j int) bool { return out.Ports[i].Inbound < out.Ports[j].Inbound })
			sort.Slice(out.Users, func(i, j int) bool {
				if out.Users[i].Inbound != out.Users[j].Inbound {
					return out.Users[i].Inbound < out.Users[j].Inbound
				}
				return out.Users[i].User < out.Users[j].User
			})
			s.report.Buckets = append(s.report.Buckets, out)
			// A very busy minute can span multiple reports. Its node total is
			// emitted once; remaining port/user rows keep the same UTC timestamp.
			b.TrafficTimeBucket = protocol.TrafficTimeBucket{Time: key}
			if len(b.ports) == 0 && len(b.users) == 0 {
				delete(s.buckets, key)
			}
			if entries >= 4096 {
				break
			}
		}
		// These aggregate mirrors are retained for rate-window bookkeeping;
		// the immutable report above now owns all timestamped accounting bytes.
		clear(s.pendingPorts)
		clear(s.pendingUsers)
		s.peakUpload, s.peakDownload = 0, 0
	}
	snapshot.AccountingVersion = 2
	snapshot.Report = cloneTrafficReport(s.report)
	snapshot.Ports, snapshot.Users = nil, nil
	s.mu.Unlock()
	// Persist the immutable sequence before the panel can acknowledge it.
	if freeze && s.spoolPath != "" {
		if err := s.saveSpool(); err != nil {
			log.Printf("traffic: checkpoint report: %v", err)
		}
	}
	return snapshot
}

func (s *trafficSampler) runSpoolWorker(ctx context.Context) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.spoolSaveCh = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.spoolSaveCh = nil
		s.mu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
			if err := s.saveSpool(); err != nil {
				log.Printf("traffic: checkpoint receipt: %v", err)
			}
		}
	}
}

func (s *trafficSampler) acknowledgeReport(ack protocol.TrafficAck) {
	s.mu.Lock()
	if ack.ServerTime > 0 {
		serverNow := time.Unix(ack.ServerTime, 0).UTC()
		s.clockOffset = serverNow.Sub(s.sampleNow().UTC())
		s.rebaseFutureClockLocked(serverNow.Truncate(time.Minute).Unix())
	}
	matched := ack.Sequence > 0 && s.report != nil && s.report.Session == ack.Session && s.report.Sequence == ack.Sequence
	if matched {
		s.report = nil
	}
	asyncCh := s.spoolSaveCh
	spoolPath := s.spoolPath
	s.mu.Unlock()
	if matched && spoolPath != "" {
		if asyncCh != nil {
			select {
			case asyncCh <- struct{}{}:
			default:
			}
		} else if err := s.saveSpool(); err != nil {
			log.Printf("traffic: checkpoint receipt: %v", err)
		}
	}
}

type trafficSpoolState struct {
	AccountingSession  string                       `json:"accounting_session,omitempty"`
	ReportSequence     uint64                       `json:"report_sequence,omitempty"`
	Endpoint           string                       `json:"endpoint,omitempty"`
	LastUpload         uint64                       `json:"last_upload,omitempty"`
	LastDownload       uint64                       `json:"last_download,omitempty"`
	LastSampleUnix     int64                        `json:"last_sample_unix,omitempty"`
	HostPrevious       hostCounters                 `json:"host_previous,omitempty"`
	HostHaveSample     bool                         `json:"host_have_sample,omitempty"`
	HostLastUpload     uint64                       `json:"host_last_upload,omitempty"`
	HostLastDownload   uint64                       `json:"host_last_download,omitempty"`
	HostLastSampleUnix int64                        `json:"host_last_sample_unix,omitempty"`
	Report             *protocol.TrafficReport      `json:"report,omitempty"`
	Buckets            []protocol.TrafficTimeBucket `json:"buckets,omitempty"`
}

func (s *trafficSampler) hasPendingAccounting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.report != nil || len(s.buckets) > 0
}

func (s *trafficSampler) saveSpool() error {
	return s.saveSpoolToPath(s.spoolPath)
}

func (s *trafficSampler) saveSpoolToPath(path string) error {
	if path == "" {
		return nil
	}
	s.spoolMu.Lock()
	defer s.spoolMu.Unlock()
	s.mu.Lock()
	state := trafficSpoolState{
		AccountingSession: s.accountingSession,
		ReportSequence:    s.reportSequence,
		Report:            cloneTrafficReport(s.report),
	}
	if s.haveSample && s.endpoint != "" {
		state.Endpoint = s.endpoint
		state.LastUpload = s.lastUpload
		state.LastDownload = s.lastDownload
		if !s.lastSample.IsZero() {
			state.LastSampleUnix = s.lastSample.UTC().Unix()
		}
	}
	if s.hostHaveSample {
		state.HostHaveSample = true
		state.HostPrevious = s.hostPrevious
		state.HostLastUpload = s.hostLastUpload
		state.HostLastDownload = s.hostLastDownload
		if !s.hostLastSample.IsZero() {
			state.HostLastSampleUnix = s.hostLastSample.UTC().Unix()
		}
	}
	if len(s.buckets) > 0 {
		keys := make([]int64, 0, len(s.buckets))
		for k := range s.buckets {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
		for _, k := range keys {
			b := s.buckets[k]
			item := b.TrafficTimeBucket
			for _, p := range b.ports {
				item.Ports = append(item.Ports, p)
			}
			for _, u := range b.users {
				item.Users = append(item.Users, u)
			}
			sort.Slice(item.Ports, func(i, j int) bool { return item.Ports[i].Inbound < item.Ports[j].Inbound })
			sort.Slice(item.Users, func(i, j int) bool {
				if item.Users[i].Inbound != item.Users[j].Inbound {
					return item.Users[i].Inbound < item.Users[j].Inbound
				}
				return item.Users[i].User < item.Users[j].User
			})
			state.Buckets = append(state.Buckets, item)
		}
	}
	s.mu.Unlock()

	warnPermission := func(op string, err error) {
		s.mu.Lock()
		already := s.spoolPermWarned
		s.spoolPermWarned = true
		s.mu.Unlock()
		if !already {
			log.Printf("traffic: spool %s %q skipped due to permissions (traffic may not survive restart): %v", op, path, err)
		}
	}
	if state.Report == nil && len(state.Buckets) == 0 && state.Endpoint == "" && !state.HostHaveSample {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if errors.Is(err, os.ErrPermission) {
			warnPermission("remove", err)
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		if errors.Is(err, os.ErrPermission) {
			warnPermission("mkdir", err)
			return nil
		}
		return err
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := writeAtomicFile(path, raw, 0o600); err != nil {
		if errors.Is(err, os.ErrPermission) {
			warnPermission("write", err)
			return nil
		}
		return err
	}
	return nil
}

func (s *trafficSampler) loadSpool() error {
	return s.loadSpoolFromPath(s.spoolPath)
}

func (s *trafficSampler) loadSpoolFromPath(path string) error {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			return nil
		}
		return err
	}
	var state trafficSpoolState
	if err := json.Unmarshal(raw, &state); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.accountingSession == "" && state.AccountingSession != "" {
		s.accountingSession = state.AccountingSession
	}
	if state.ReportSequence > s.reportSequence {
		s.reportSequence = state.ReportSequence
	}
	if s.report == nil && state.Report != nil {
		s.report = cloneTrafficReport(state.Report)
	}
	if !s.haveSample && state.Endpoint != "" {
		s.endpoint = state.Endpoint
		s.lastUpload = state.LastUpload
		s.lastDownload = state.LastDownload
		if state.LastSampleUnix > 0 {
			s.lastSample = time.Unix(state.LastSampleUnix, 0).UTC()
			s.startedAt = s.lastSample
		}
		s.haveSample = true
	}
	if !s.hostHaveSample && state.HostHaveSample {
		// Older spools only have totals. Establish per-interface baselines on the next poll.
		s.hostPrevious = state.HostPrevious
		s.hostLastUpload = state.HostLastUpload
		s.hostLastDownload = state.HostLastDownload
		if state.HostLastSampleUnix > 0 {
			s.hostLastSample = time.Unix(state.HostLastSampleUnix, 0).UTC()
		}
		s.hostHaveSample = true
	}
	if len(state.Buckets) > 0 {
		if s.buckets == nil {
			s.buckets = make(map[int64]*collectedTrafficBucket, len(state.Buckets))
		}
		for _, b := range state.Buckets {
			dst := s.bucketAtLocked(b.Time)
			src := &collectedTrafficBucket{
				TrafficTimeBucket: b,
				ports:             make(map[string]protocol.PortTrafficSnapshot, len(b.Ports)),
				users:             make(map[userTrafficKey]protocol.UserTrafficSnapshot, len(b.Users)),
			}
			for _, p := range b.Ports {
				src.ports[p.Inbound] = p
			}
			for _, u := range b.Users {
				src.users[userTrafficKey{inbound: u.Inbound, user: u.User}] = u
			}
			mergeCollectedTrafficBucket(dst, src)
		}
	}
	return nil
}
