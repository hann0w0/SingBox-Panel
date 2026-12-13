package panel

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

var (
	errFutureTrafficBucket  = errors.New("future traffic bucket timestamp")
	errInvalidTrafficBucket = errors.New("invalid traffic bucket timestamp")
)

func validateTrafficBucketTime(bucketTime int64, now time.Time) error {
	if bucketTime <= 0 || bucketTime%60 != 0 {
		return errInvalidTrafficBucket
	}
	if bucketTime > now.Add(maxAgentClockSkew).Unix() {
		return errFutureTrafficBucket
	}
	return nil
}

func validateTrafficReport(report *protocol.TrafficReport, now time.Time) error {
	if report == nil {
		return nil
	}
	if _, err := uuid.Parse(report.Session); err != nil || len(report.Session) != 36 || report.Sequence == 0 {
		return fmt.Errorf("invalid traffic report identity")
	}
	if len(report.Buckets) == 0 || len(report.Buckets) > 128 {
		return fmt.Errorf("invalid traffic batch size")
	}
	for _, bucket := range report.Buckets {
		// Old samples are expected after an outage. Never clamp them to receive
		// time: doing so would move pre-reset usage into the new billing cycle.
		if err := validateTrafficBucketTime(bucket.Time, now); err != nil {
			return err
		}
	}
	return nil
}

// recordTimestampedTraffic persists history and its receipt in the same
// transaction. Unlike legacy cumulative telemetry, version 2 heartbeats
// cannot contribute bytes, and duplicate batches cannot be charged twice.
func recordTimestampedTraffic(db *gorm.DB, serverID uint, snapshot *protocol.TrafficSnapshot, now time.Time) error {
	if err := validateTrafficReport(snapshot.Report, now); err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var server model.Server
		if err := tx.Select("id", "config_mode").First(&server, serverID).Error; err != nil {
			return err
		}
		live := map[string]any{
			"traffic_available":   !snapshot.Unavailable,
			"traffic_upload_rate": snapshot.UploadRate, "traffic_download_rate": snapshot.DownloadRate,
			"traffic_tcp_connections": snapshot.TCPConnections, "traffic_udp_connections": snapshot.UDPConnections,
		}
		if !snapshot.Unavailable {
			live["traffic_updated_at"] = trafficSampleTime(snapshot.SampledAt, now)
			live["traffic_remote_upload"], live["traffic_remote_download"] = snapshot.UploadTotal, snapshot.DownloadTotal
		} else {
			live["traffic_upload_rate"], live["traffic_download_rate"] = 0, 0
			live["traffic_tcp_connections"], live["traffic_udp_connections"] = 0, 0
		}
		if snapshot.HostAvailable {
			live["host_traffic_available"] = true
			live["host_traffic_upload_rate"] = snapshot.HostUploadRate
			live["host_traffic_download_rate"] = snapshot.HostDownloadRate
			live["host_traffic_updated_at"] = trafficSampleTime(snapshot.SampledAt, now)
			if len(snapshot.HostInterfaces) > 0 {
				live["host_traffic_interfaces"] = strings.Join(snapshot.HostInterfaces, ",")
			}
		}
		if err := tx.Model(&model.Server{}).Where("id = ?", serverID).Updates(live).Error; err != nil {
			return err
		}
		report := snapshot.Report
		if report == nil {
			return nil
		}
		cursor := model.TrafficReportCursor{ServerID: serverID, Session: report.Session}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&cursor).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&cursor, "server_id = ? AND session = ?", serverID, report.Session).Error; err != nil {
			return err
		}
		if report.Sequence <= cursor.Sequence {
			return nil
		}
		// Restoring an older panel database can rewind this cursor while the
		// Agent keeps running with newer, already acknowledged sequence numbers.
		// Missing historical batches cannot be recovered from that Agent, but
		// they must not prevent its subsequent usage from being accepted.
		inbounds, err := loadTrafficInbounds(tx, serverID)
		if err != nil {
			return err
		}
		inboundIDs := make(map[string]uint, len(inbounds))
		for _, inbound := range inbounds {
			inboundIDs[inbound.Tag] = inbound.ID
		}
		var deltas []trafficBucketDelta
		var hostDeltas []hostTrafficBucketDelta
		var users []userTrafficDelta
		var multiUser map[string]uint
		var upload, download uint64
		var hostUpload, hostDownload uint64
		for _, bucket := range report.Buckets {
			at := time.Unix(bucket.Time, 0).UTC()
			upload += bucket.Upload
			download += bucket.Download
			if bucket.Upload > 0 || bucket.Download > 0 || bucket.UploadRate > 0 || bucket.DownloadRate > 0 || bucket.TCPConnections > 0 || bucket.UDPConnections > 0 {
				deltas = append(deltas, trafficBucketDelta{
					Key: trafficBucketKey{ServerID: serverID, Bucket: at},
					Value: trafficBucketValue{Upload: bucket.Upload, Download: bucket.Download,
						UploadRate: bucket.UploadRate, DownloadRate: bucket.DownloadRate,
						TCPConnections: bucket.TCPConnections, UDPConnections: bucket.UDPConnections},
				})
			}
			if bucket.HostUpload > 0 || bucket.HostDownload > 0 || bucket.HostUploadRate > 0 || bucket.HostDownloadRate > 0 {
				hostUpload += bucket.HostUpload
				hostDownload += bucket.HostDownload
				hostDeltas = append(hostDeltas, hostTrafficBucketDelta{
					Key: hostTrafficBucketKey{ServerID: serverID, Bucket: at},
					Value: hostTrafficBucketValue{
						Upload: bucket.HostUpload, Download: bucket.HostDownload,
						UploadRate: bucket.HostUploadRate, DownloadRate: bucket.HostDownloadRate,
					},
				})
			}
			for _, port := range bucket.Ports {
				if id := inboundIDs[port.Inbound]; id != 0 {
					deltas = append(deltas, trafficBucketDelta{
						Key: trafficBucketKey{ServerID: serverID, InboundID: id, Bucket: at},
						Value: trafficBucketValue{Upload: port.Upload, Download: port.Download,
							UploadRate: port.UploadRate, DownloadRate: port.DownloadRate},
					})
				}
			}
			if server.ConfigMode != model.ConfigModeRaw && len(bucket.Users) > 0 {
				if multiUser == nil {
					multiUser = multiUserInboundIDs(inbounds)
				}
				users = appendUserTrafficDeltas(users, serverID, multiUser, bucket.Users, userTrafficBucket(at, now.Location()))
			}
		}
		resolver := &trafficWriter{db: tx}
		resolved, err := resolver.resolveUserDeltas(users, now)
		if err != nil {
			return err
		}
		if err := upsertTrafficBucketsWithDB(tx, deltas); err != nil {
			return err
		}
		if err := upsertHostTrafficBucketsWithDB(tx, hostDeltas); err != nil {
			return err
		}
		if err := upsertUserTrafficBucketsWithDB(tx, resolved); err != nil {
			return err
		}
		serverCounters := map[string]any{}
		if upload > 0 || download > 0 {
			serverCounters["traffic_upload"] = gorm.Expr("traffic_upload + ?", upload)
			serverCounters["traffic_download"] = gorm.Expr("traffic_download + ?", download)
		}
		if hostUpload > 0 || hostDownload > 0 {
			serverCounters["host_traffic_upload"] = gorm.Expr("host_traffic_upload + ?", hostUpload)
			serverCounters["host_traffic_download"] = gorm.Expr("host_traffic_download + ?", hostDownload)
		}
		if len(serverCounters) > 0 {
			if err := tx.Model(&model.Server{}).Where("id = ?", serverID).Updates(serverCounters).Error; err != nil {
				return err
			}
		}
		return tx.Model(&cursor).Update("sequence", report.Sequence).Error
	})
}
