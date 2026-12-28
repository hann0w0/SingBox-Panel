// Package model holds the persisted entities (GORM) shared across the panel.
package model

import (
	"bytes"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// JSONText is a JSON-valued DB column stored as text, usable as json.RawMessage.
type JSONText []byte

// GormDataType declares the logical GORM data type for cross-dialect mapping.
func (JSONText) GormDataType() string { return "json_text" }

// GormDBDataType selects LONGTEXT on MySQL so multi-kilobyte configs/overlays
// do not hit MySQL's 64 KiB TEXT column limit.
func (JSONText) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == "mysql" {
		return "LONGTEXT"
	}
	return "TEXT"
}

// Value implements driver.Valuer.
func (j JSONText) Value() (driver.Value, error) {
	if len(j) == 0 {
		return "null", nil
	}
	return string(j), nil
}

// Scan implements sql.Scanner.
func (j *JSONText) Scan(src any) error {
	if src == nil {
		*j = nil
		return nil
	}
	switch v := src.(type) {
	case []byte:
		*j = append((*j)[:0], v...)
	case string:
		*j = append((*j)[:0], v...)
	default:
		return errors.New("model.JSONText: unsupported Scan source")
	}
	return nil
}

// MarshalJSON returns the raw JSON.
func (j JSONText) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("null"), nil
	}
	return j, nil
}

// UnmarshalJSON stores the raw JSON.
func (j *JSONText) UnmarshalJSON(data []byte) error {
	if j == nil {
		return errors.New("model.JSONText: UnmarshalJSON on nil pointer")
	}
	*j = append((*j)[:0], data...)
	return nil
}

// Role is a panel account role.
type Role string

const (
	RoleAdmin Role = "admin"
	RoleUser  Role = "user"

	TrafficCalcBoth     = "both"
	TrafficCalcUpload   = "upload"
	TrafficCalcDownload = "download"
	TrafficCalcMax      = "max"
)

// User is a panel account. On a multi-user-capable inbound its ProxyToken also
// seeds a stable, per-inbound proxy identity; single-credential inbounds still
// use the credential stored in their own settings.
type User struct {
	ID              uint    `gorm:"primaryKey" json:"id"`
	Email           string  `gorm:"uniqueIndex;size:191" json:"email"`
	EmailNormalized *string `gorm:"uniqueIndex;size:191" json:"-"`
	Password        string  `json:"-"` // bcrypt hash
	Role            Role    `gorm:"size:16;index" json:"role"`

	// ServerIDs are the nodes this user is provisioned on and can subscribe to.
	ServerIDs []uint `gorm:"serializer:json" json:"server_ids"`

	// InboundIDs narrows access to specific protocols within those nodes — e.g.
	// a home-broadband inbound kept for personal use only. Empty means every
	// inbound on the selected servers (the previous, server-level behaviour).
	InboundIDs []uint `gorm:"serializer:json" json:"inbound_ids"`

	ExpireAt *time.Time `json:"expire_at"` // nil = never

	// TrafficLimit caps attributed multi-user panel traffic in bytes for the
	// active cycle (0 = unlimited). External/custom nodes are never gated.
	TrafficLimit uint64 `gorm:"not null;default:0" json:"-"`
	// TrafficResetDay is the monthly reset day (1-31) at 00:00 in the panel
	// timezone (clamped to month end). 0 means a one-time total quota.
	TrafficResetDay int `gorm:"not null;default:0" json:"-"`
	// TrafficCalcMode selects how upload/download count toward TrafficLimit:
	// "both" (upload + download), "download" (downlink only), or "max".
	TrafficCalcMode string `gorm:"size:16;not null;default:both" json:"-"`
	// TrafficResetAt and TrafficOffset* support mid-hour manual resets (and
	// one-time quota baselines) without deleting historical TrafficUserHourly rows.
	TrafficResetAt        *time.Time `json:"-"`
	TrafficOffsetUpload   uint64     `gorm:"not null;default:0" json:"-"`
	TrafficOffsetDownload uint64     `gorm:"not null;default:0" json:"-"`

	// ForwardingEnabled lets this account create derived forward nodes from its
	// own private exits. Inbound → outbound routing is an operator capability,
	// so it is opt-in even for accounts that can manage their own outbounds.
	ForwardingEnabled bool `gorm:"not null;default:false" json:"forwarding_enabled"`

	Enabled bool `gorm:"index" json:"enabled"`
	// SubToken is the bearer token in the user's subscription URL. It is never
	// serialized to API responses: the frontend only needs the assembled
	// subscription_url, and a leaked token would keep working even after the
	// account is disabled or the URL is reset from another device. The reset
	// endpoint returns the new token explicitly instead.
	SubToken string `gorm:"uniqueIndex;size:64" json:"-"`
	// ProxyToken independently seeds deterministic per-inbound credentials.
	// Resetting a subscription rotates this seed too; changing a login password
	// leaves proxy credentials unchanged.
	ProxyToken string `gorm:"size:64" json:"-"`
	// TokenVersion revokes every previously-issued JWT when it changes. Password
	// changes, account disabling and other security-sensitive updates increment it.
	TokenVersion uint `json:"-"`

	// Usage tracking from panel logins and subscription fetches. Per-user
	// bytes live in TrafficUserHourly (multi-user inbounds on sing-box 1.14+)
	// and are deliberately not fields here, so /api/user/me never exposes them.
	LastLoginAt   *time.Time `json:"last_login_at"`
	LastLoginIP   string     `gorm:"size:64" json:"last_login_ip"`
	LastSubAt     *time.Time `json:"last_sub_at"`
	LastSubIP     string     `gorm:"size:64" json:"last_sub_ip"`
	LastSubClient string     `gorm:"size:32" json:"last_sub_client"`
	LastSubUA     string     `gorm:"size:255" json:"last_sub_ua"`
	SubFetchCount int64      `gorm:"not null;default:0" json:"sub_fetch_count"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// UserNodeOrder stores one user's mixed subscription order and optional
// per-user display name overrides. NodeType is "managed" for a panel inbound
// and "custom" for an external node. The assignment itself remains in
// User/CustomNode; this table controls the order and custom name emitted for
// that user.
type UserNodeOrder struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	UserID     uint      `gorm:"not null;index;uniqueIndex:idx_user_node_order,priority:1" json:"user_id"`
	NodeType   string    `gorm:"size:16;not null;uniqueIndex:idx_user_node_order,priority:2" json:"node_type"`
	NodeID     uint      `gorm:"not null;uniqueIndex:idx_user_node_order,priority:3" json:"node_id"`
	SortOrder  int       `gorm:"not null;index" json:"sort_order"`
	CustomName string    `gorm:"size:128" json:"custom_name,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// UserServerGrant records an explicit relational grant from a User to a Server.
// AllInbounds makes server-wide vs per-inbound access explicit instead of
// relying on an ambiguous empty JSON slice.
type UserServerGrant struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	UserID      uint      `gorm:"not null;index;uniqueIndex:idx_user_server_grant,priority:1" json:"user_id"`
	ServerID    uint      `gorm:"not null;index;uniqueIndex:idx_user_server_grant,priority:2" json:"server_id"`
	AllInbounds bool      `gorm:"not null;default:false" json:"all_inbounds"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// UserInboundGrant records an explicit relational grant from a User to one
// specific Inbound on a Server.
type UserInboundGrant struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	UserID    uint      `gorm:"not null;index;uniqueIndex:idx_user_inbound_grant,priority:1" json:"user_id"`
	ServerID  uint      `gorm:"not null;index;uniqueIndex:idx_user_inbound_grant,priority:2" json:"server_id"`
	InboundID uint      `gorm:"not null;index;uniqueIndex:idx_user_inbound_grant,priority:3" json:"inbound_id"`
	CreatedAt time.Time `json:"created_at"`
}

const (
	CustomNodeGrantAllow   = "allow"
	CustomNodeGrantExclude = "exclude"
)

// UserCustomNodeGrant records a relational audience entry for a CustomNode
// (either explicit allow or explicit exclude when CustomNode.AllUsers is true).
type UserCustomNodeGrant struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	UserID       uint      `gorm:"not null;index;uniqueIndex:idx_user_custom_node_grant,priority:1" json:"user_id"`
	CustomNodeID uint      `gorm:"not null;index;uniqueIndex:idx_user_custom_node_grant,priority:2" json:"custom_node_id"`
	Mode         string    `gorm:"size:16;not null;default:allow" json:"mode"`
	CreatedAt    time.Time `json:"created_at"`
}

// UserNode is a user-imported landing node decoupled from server-shared
// Outbounds. It can optionally be emitted directly into the owner's
// subscription and/or referenced by UserForward entries, where the orchestrator
// projects it into an isolated runtime sing-box outbound.
type UserNode struct {
	ID                    uint      `gorm:"primaryKey" json:"id"`
	UserID                uint      `gorm:"not null;index" json:"user_id"`
	Name                  string    `gorm:"size:64;not null" json:"name"`
	Type                  string    `gorm:"size:32;not null" json:"type"`
	Settings              JSONText  `json:"settings"`
	Remark                string    `gorm:"size:255" json:"remark"`
	IncludeInSubscription bool      `gorm:"not null;default:false" json:"include_in_subscription"`
	Sort                  int       `gorm:"not null;default:0" json:"sort"`
	LegacyOutboundID      uint      `gorm:"index;not null;default:0" json:"-"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

// UserForward is one user-owned bridge: traffic entering an authorized
// multi-user inbound with this record's dedicated identity is routed to the
// user's private outbound/landing node. The derived identity is independent of
// the normal inbound credential, so the original node stays unchanged and the
// forwarded node can be selected separately in the subscription.
type UserForward struct {
	ID                 uint      `gorm:"primaryKey" json:"id"`
	UserID             uint      `gorm:"not null;index;uniqueIndex:idx_user_forward_pair,priority:1" json:"user_id"`
	ServerID           uint      `gorm:"not null;index;uniqueIndex:idx_user_forward_pair,priority:2" json:"server_id"`
	InboundID          uint      `gorm:"not null;index;uniqueIndex:idx_user_forward_pair,priority:3" json:"inbound_id"`
	OutboundID         uint      `gorm:"not null;index;uniqueIndex:idx_user_forward_pair,priority:4" json:"outbound_id"`
	UserNodeID         uint      `gorm:"index;not null;default:0" json:"user_node_id,omitempty"`
	BypassServerRoutes bool      `gorm:"not null;default:false" json:"bypass_server_routes"`
	Remark             string    `gorm:"size:255" json:"remark"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

const (
	ConfigModeManaged = "managed"
	ConfigModeRaw     = "raw"
)

// Server is one VPS, i.e. one Agent.
type Server struct {
	ID   uint   `gorm:"primaryKey" json:"id"`
	Name string `gorm:"size:64" json:"name"`

	// Stable connection credential used by the Agent for WebSocket and artifact
	// authentication.
	AgentToken string `gorm:"uniqueIndex;size:64" json:"-"`

	// Public host used in share/subscription links (domain or IP the clients dial).
	Address string `gorm:"size:191" json:"address"`
	Remark  string `gorm:"size:255" json:"remark"`
	Region  string `gorm:"size:64" json:"region"`

	// Reported by the agent.
	Online               bool       `gorm:"index" json:"online"`
	LastSeen             *time.Time `json:"last_seen"`
	Hostname             string     `gorm:"size:191" json:"hostname"`
	OS                   string     `gorm:"size:64" json:"os"`
	Arch                 string     `gorm:"size:32" json:"arch"`
	Kernel               string     `gorm:"size:64" json:"kernel"`
	CPUModel             string     `gorm:"size:128" json:"cpu_model"`
	CPUCores             int        `gorm:"not null;default:0" json:"cpu_cores"`
	Virtualization       string     `gorm:"size:32" json:"virtualization"`
	PublicIP             string     `gorm:"size:64" json:"public_ip"`
	PublicIPv6           string     `gorm:"size:64" json:"public_ipv6"`
	PublicIPv4UpdatedAt  *time.Time `json:"public_ipv4_updated_at,omitempty"`
	PublicIPv6UpdatedAt  *time.Time `json:"public_ipv6_updated_at,omitempty"`
	IPv4Available        bool       `gorm:"-" json:"ipv4_available"`
	IPv6Available        bool       `gorm:"-" json:"ipv6_available"`
	AgentVersion         string     `gorm:"size:64" json:"agent_version"`
	AgentHasUpdate       bool       `gorm:"-" json:"agent_has_update,omitempty"`
	AgentLatestVersion   string     `gorm:"-" json:"agent_latest_version,omitempty"`
	SingboxInstalled     bool       `json:"singbox_installed"`
	SingboxVersion       string     `gorm:"size:32" json:"singbox_version"`
	SingboxActive        bool       `json:"singbox_active"`
	SingboxUptime        int64      `gorm:"not null;default:0" json:"singbox_uptime"`
	SingboxHasUpdate     bool       `gorm:"-" json:"singbox_has_update,omitempty"`
	SingboxLatestVersion string     `gorm:"-" json:"singbox_latest_version,omitempty"`
	Uptime               int64      `json:"uptime"`
	Load1                float64    `json:"load1"`
	CPUPercent           float64    `gorm:"not null;default:0" json:"cpu_percent"`
	MemUsed              uint64     `json:"mem_used"`
	MemTotal             uint64     `json:"mem_total"`
	SwapUsed             uint64     `gorm:"not null;default:0" json:"swap_used"`
	SwapTotal            uint64     `gorm:"not null;default:0" json:"swap_total"`
	DiskUsed             uint64     `gorm:"not null;default:0" json:"disk_used"`
	DiskTotal            uint64     `gorm:"not null;default:0" json:"disk_total"`

	// Traffic counters are accumulated from the Agent's loopback Clash API.
	TrafficAvailable      bool       `gorm:"index" json:"traffic_available"`
	TrafficUpload         uint64     `json:"traffic_upload"`
	TrafficDownload       uint64     `json:"traffic_download"`
	TrafficUploadRate     uint64     `json:"traffic_upload_rate"`
	TrafficDownloadRate   uint64     `json:"traffic_download_rate"`
	TrafficTCPConnections int        `json:"traffic_tcp_connections"`
	TrafficUDPConnections int        `json:"traffic_udp_connections"`
	TrafficUpdatedAt      *time.Time `json:"traffic_updated_at"`
	TrafficRemoteUpload   uint64     `json:"-"`
	TrafficRemoteDownload uint64     `json:"-"`
	// TrafficQuota is a retained, unused provider-quota column. The panel
	// measures sing-box traffic, not the host's provider meter.
	TrafficQuota uint64 `gorm:"not null;default:0" json:"-"`
	// TrafficResetDay starts each monthly statistics cycle at 00:00 UTC.
	// Days absent from a month are clamped to that month's final day.
	TrafficResetDay int `gorm:"not null;default:1" json:"traffic_reset_day"`

	// Whole-host non-virtual NIC traffic counters and billing cycle configuration.
	HostTrafficAvailable    bool       `gorm:"not null;default:false" json:"host_traffic_available"`
	HostTrafficUpload       uint64     `gorm:"not null;default:0" json:"host_traffic_upload"`
	HostTrafficDownload     uint64     `gorm:"not null;default:0" json:"host_traffic_download"`
	HostTrafficUploadRate   uint64     `gorm:"not null;default:0" json:"host_traffic_upload_rate"`
	HostTrafficDownloadRate uint64     `gorm:"not null;default:0" json:"host_traffic_download_rate"`
	HostTrafficUpdatedAt    *time.Time `json:"host_traffic_updated_at"`
	HostTrafficInterfaces   string     `gorm:"size:255" json:"host_traffic_interfaces"`
	HostTrafficLimit        uint64     `gorm:"not null;default:0" json:"host_traffic_limit"`
	HostTrafficResetDay     int        `gorm:"not null;default:1" json:"host_traffic_reset_day"`
	HostTrafficResetHour    int        `gorm:"not null;default:0" json:"host_traffic_reset_hour"`
	HostTrafficTimezone     string     `gorm:"size:64;not null;default:UTC" json:"host_traffic_timezone"`
	HostTrafficCalcMode     string     `gorm:"size:16;not null;default:both" json:"host_traffic_calc_mode"`
	// HostTrafficAdjust* are signed byte compensations applied only while the
	// active cycle start matches HostTrafficAdjustCycle (YYYY-MM-DD in UTC).
	HostTrafficAdjust         int64  `gorm:"not null;default:0" json:"host_traffic_adjust"`
	HostTrafficAdjustUpload   int64  `gorm:"not null;default:0" json:"host_traffic_adjust_upload"`
	HostTrafficAdjustDownload int64  `gorm:"not null;default:0" json:"host_traffic_adjust_download"`
	HostTrafficAdjustCycle    string `gorm:"size:16" json:"host_traffic_adjust_cycle"`

	// FinalOutbound is the default route target (default "direct").
	FinalOutbound string `gorm:"size:64" json:"final_outbound"`
	// LogLevel controls sing-box's log.level (default "info").
	LogLevel string `gorm:"size:16;default:info" json:"log_level"`
	// ConfigRevision increments on staged inbound/outbound/routing edits;
	// ConfigAppliedRevision catches up when the node successfully applies the
	// rendered config. ConfigDirty reports whether unapplied edits remain.
	ConfigRevision        uint64 `gorm:"not null;default:0" json:"-"`
	ConfigAppliedRevision uint64 `gorm:"not null;default:0" json:"-"`
	ConfigDirty           bool   `gorm:"-" json:"config_dirty"`

	// ConfigMode selects the source of truth for the node configuration. Managed
	// mode renders the structured inbound/outbound/routing tables; raw mode keeps
	// and re-applies the administrator's complete JSON without dropping fields the
	// panel does not understand.
	ConfigMode string   `gorm:"size:16;default:managed" json:"config_mode"`
	RawConfig  JSONText `json:"-"`
	// ConfigResidual holds the parts of an imported config.json the panel has no
	// editor for (see singbox.Residual). Managed pushes merge it back so a server
	// whose config uses fields outside the panel's model stays editable instead
	// of degrading to raw mode and locking every control.
	ConfigResidual JSONText `json:"-"`
	// ConfigOverlay stores the original JSON, panel input baseline and stable
	// array identities. Both projections use the current renderer on every push.
	ConfigOverlay    JSONText `json:"-"`
	HasConfigOverlay bool     `gorm:"-" json:"has_config_overlay,omitempty"`
	// ConfigInitialized distinguishes a brand-new node (whose existing
	// sing-box config must not be touched) from a deliberately empty managed
	// config after the administrator deletes the last structured record.
	ConfigInitialized bool `gorm:"default:false" json:"config_initialized"`

	// A subscription reset queues a durable credential revision in the same
	// transaction as the new seeds. Only an Agent acknowledgement can settle it.
	ProxySyncRevision        uint64 `gorm:"not null;default:0" json:"-"`
	ProxySyncAppliedRevision uint64 `gorm:"not null;default:0" json:"-"`
	ProxySyncFailed          bool   `gorm:"not null;default:false" json:"-"`

	// AgentURL is the endpoint reported by the running Agent. It makes migrations
	// from an IP address to the panel domain visible and verifiable in the UI.
	AgentURL string `gorm:"size:512" json:"agent_url"`

	Inbounds []Inbound `gorm:"constraint:OnDelete:CASCADE" json:"inbounds,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// EffectiveConfigMode treats rows created before ConfigMode existed as managed.
func (s *Server) EffectiveConfigMode() string {
	trimmed := bytes.TrimSpace(s.RawConfig)
	if s.ConfigMode == ConfigModeRaw && len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		return ConfigModeRaw
	}
	return ConfigModeManaged
}

// InboundType is a supported server-side protocol.
type InboundType string

const (
	InboundVLESS       InboundType = "vless"
	InboundVMess       InboundType = "vmess"
	InboundTrojan      InboundType = "trojan"
	InboundShadowsocks InboundType = "shadowsocks"
	InboundHysteria2   InboundType = "hysteria2"
	InboundTUIC        InboundType = "tuic"
	InboundNaive       InboundType = "naive"
	InboundHysteria    InboundType = "hysteria" // v1
	InboundSocks       InboundType = "socks"
	InboundHTTP        InboundType = "http"
	InboundMixed       InboundType = "mixed"
	InboundShadowTLS   InboundType = "shadowtls"
	InboundAnyTLS      InboundType = "anytls"
	InboundSnell       InboundType = "snell"
)

// Inbound is a protocol listener on a Server. Protocol/transport/tls specifics
// live in Settings as JSON, validated against internal/domain/singbox.InboundSettings.
type Inbound struct {
	ID         uint        `gorm:"primaryKey" json:"id"`
	ServerID   uint        `gorm:"index" json:"server_id"`
	Tag        string      `gorm:"size:64" json:"tag"`
	Type       InboundType `gorm:"size:32" json:"type"`
	ListenPort int         `json:"listen_port"`
	Enabled    bool        `gorm:"index" json:"enabled"`
	Settings   JSONText    `json:"settings"`
	Remark     string      `gorm:"size:255" json:"remark"`
	Sort       int         `json:"sort"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Outbounds imported from another node of the panel keep a reference to their
// source instead of a frozen credential copy: the referenced inbound issues a
// dedicated credential (see sourceOutboundClient), so it keeps working when the
// source's settings change and disappears when the source is removed.
const (
	OutboundSourceInbound    = "inbound"     // a panel-managed inbound (own or another server)
	OutboundSourceCustomNode = "custom_node" // an external/custom node
)

// Outbound is a routing target on a Server: "direct" or a proxy to a landing
// server. Settings holds proxy-specific fields as JSON.
type Outbound struct {
	ID       uint `gorm:"primaryKey" json:"id"`
	ServerID uint `gorm:"index" json:"server_id"`
	// OwnerUserID is 0 for a shared server outbound, or the account that owns a
	// private outbound. Private outbounds never appear in another user's view.
	OwnerUserID uint     `gorm:"index;not null;default:0" json:"owner_user_id,omitempty"`
	Tag         string   `gorm:"size:64" json:"tag"`
	Type        string   `gorm:"size:32" json:"type"` // direct | vless | vmess | trojan | shadowsocks | hysteria2 | tuic
	Settings    JSONText `json:"settings"`
	// SourceKind/SourceID are set for outbounds imported from a panel node.
	// Manual entries and URI imports leave both empty and carry their own
	// credential in Settings; URI imports are independent snapshots.
	SourceKind string    `gorm:"size:16" json:"source_kind,omitempty"`
	SourceID   uint      `gorm:"index" json:"source_id,omitempty"`
	Remark     string    `gorm:"size:255" json:"remark"`
	Sort       int       `json:"sort"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Referenced reports whether this outbound follows a panel node rather than
// storing an independent copy of its connection parameters.
func (o *Outbound) Referenced() bool {
	return (o.SourceKind == OutboundSourceInbound || o.SourceKind == OutboundSourceCustomNode) && o.SourceID != 0
}

// RouteRule is one routing rule on a Server: match conditions -> outbound tag
// (or "block"). Match holds the match fields as JSON.
type RouteRule struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	ServerID  uint      `gorm:"index" json:"server_id"`
	Sort      int       `json:"sort"`
	Match     JSONText  `json:"match"`
	Outbound  string    `gorm:"size:64" json:"outbound"`
	Remark    string    `gorm:"size:255" json:"remark"`
	Enabled   bool      `gorm:"index" json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// RuleSet is a panel-level remote or local rule-set definition (geoip/geosite
// style). Servers reference it by tag after it is assigned, so one definition
// can be reused without duplicating the download and update policy.
type RuleSet struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	Tag            string    `gorm:"size:64;not null;uniqueIndex" json:"tag"`
	Type           string    `gorm:"size:16;not null;default:remote" json:"type"`   // remote | local
	Format         string    `gorm:"size:16;not null;default:binary" json:"format"` // binary | source
	URL            string    `gorm:"size:512" json:"url"`
	Path           string    `gorm:"size:512" json:"path"`
	UpdateInterval string    `gorm:"size:32" json:"update_interval"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ServerRuleSet assigns a panel-level rule-set to one server. DownloadDetour
// stays per-server because outbound tags are local to each node.
type ServerRuleSet struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	ServerID       uint      `gorm:"not null;index;uniqueIndex:idx_server_ruleset,priority:1" json:"server_id"`
	RuleSetID      uint      `gorm:"not null;index;uniqueIndex:idx_server_ruleset,priority:2" json:"ruleset_id"`
	DownloadDetour string    `gorm:"size:64" json:"download_detour"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Setting is a KV configuration row.
type Setting struct {
	Key   string `gorm:"primaryKey;size:64" json:"key"`
	Value string `json:"value"`
}

// TrafficRecord is one one-minute accounting bucket. InboundID=0 stores the
// node total; non-zero rows are attributed to a sing-box inbound port.
type TrafficRecord struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	ServerID       uint      `gorm:"not null;uniqueIndex:idx_traffic_bucket,priority:1;index" json:"server_id"`
	InboundID      uint      `gorm:"not null;default:0;uniqueIndex:idx_traffic_bucket,priority:2;index" json:"inbound_id"`
	Bucket         time.Time `gorm:"not null;uniqueIndex:idx_traffic_bucket,priority:3;index" json:"bucket"`
	Upload         uint64    `gorm:"not null;default:0" json:"upload"`
	Download       uint64    `gorm:"not null;default:0" json:"download"`
	UploadRate     uint64    `gorm:"not null;default:0" json:"upload_rate"`
	DownloadRate   uint64    `gorm:"not null;default:0" json:"download_rate"`
	TCPConnections int       `gorm:"not null;default:0" json:"tcp_connections"`
	UDPConnections int       `gorm:"not null;default:0" json:"udp_connections"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// TrafficHourly is the long-retention hourly rollup of TrafficRecord. It is
// written alongside the minute buckets so long ranges never scan minute rows.
// TCP/UDP connection columns hold the hour's maximum.
type TrafficHourly struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	ServerID       uint      `gorm:"not null;uniqueIndex:idx_traffic_hourly_key,priority:1;index" json:"server_id"`
	InboundID      uint      `gorm:"not null;default:0;uniqueIndex:idx_traffic_hourly_key,priority:2" json:"inbound_id"`
	Bucket         time.Time `gorm:"not null;uniqueIndex:idx_traffic_hourly_key,priority:3;index" json:"bucket"`
	Upload         uint64    `gorm:"not null;default:0" json:"upload"`
	Download       uint64    `gorm:"not null;default:0" json:"download"`
	UploadRate     uint64    `gorm:"not null;default:0" json:"upload_rate"`
	DownloadRate   uint64    `gorm:"not null;default:0" json:"download_rate"`
	TCPConnections int       `gorm:"not null;default:0" json:"tcp_connections"`
	UDPConnections int       `gorm:"not null;default:0" json:"udp_connections"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// TableName keeps the hourly table name stable.
func (TrafficHourly) TableName() string { return "traffic_hourly" }

// HostTrafficRecord is one one-minute accounting bucket of whole-host non-virtual NIC traffic.
type HostTrafficRecord struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	ServerID     uint      `gorm:"not null;uniqueIndex:idx_host_traffic_bucket,priority:1;index" json:"server_id"`
	Bucket       time.Time `gorm:"not null;uniqueIndex:idx_host_traffic_bucket,priority:2;index" json:"bucket"`
	Upload       uint64    `gorm:"not null;default:0" json:"upload"`
	Download     uint64    `gorm:"not null;default:0" json:"download"`
	UploadRate   uint64    `gorm:"not null;default:0" json:"upload_rate"`
	DownloadRate uint64    `gorm:"not null;default:0" json:"download_rate"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// HostTrafficHourly is the long-retention hourly rollup of HostTrafficRecord.
type HostTrafficHourly struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	ServerID     uint      `gorm:"not null;uniqueIndex:idx_host_traffic_hourly_key,priority:1;index" json:"server_id"`
	Bucket       time.Time `gorm:"not null;uniqueIndex:idx_host_traffic_hourly_key,priority:2;index" json:"bucket"`
	Upload       uint64    `gorm:"not null;default:0" json:"upload"`
	Download     uint64    `gorm:"not null;default:0" json:"download"`
	UploadRate   uint64    `gorm:"not null;default:0" json:"upload_rate"`
	DownloadRate uint64    `gorm:"not null;default:0" json:"download_rate"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// TableName keeps the host hourly table name stable.
func (HostTrafficHourly) TableName() string { return "host_traffic_hourly" }

const (
	LatencyTypeTCP  = "tcp"
	LatencyTypeICMP = "icmp"
	LatencyTypeHTTP = "http"
)

// LatencyTask configures one global latency probe target applied to all or
// selected servers (TCP, ICMP, or HTTP).
type LatencyTask struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	Name        string    `gorm:"size:64;not null" json:"name"`
	Type        string    `gorm:"size:16;not null;default:tcp" json:"type"`
	Target      string    `gorm:"size:255;not null" json:"target"`
	IntervalSec int       `gorm:"not null;default:60" json:"interval_sec"`
	AllServers  bool      `gorm:"not null;default:true" json:"all_servers"`
	ServerIDs   []uint    `gorm:"serializer:json" json:"server_ids"`
	Enabled     bool      `gorm:"index;not null;default:true" json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// AppliesToServer reports whether this latency task runs on serverID.
func (t *LatencyTask) AppliesToServer(serverID uint) bool {
	if !t.Enabled {
		return false
	}
	if t.AllServers {
		return true
	}
	for _, id := range t.ServerIDs {
		if id == serverID {
			return true
		}
	}
	return false
}

// LatencyRecord stores one probe measurement for (server, task).
type LatencyRecord struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	ServerID  uint      `gorm:"not null;index:idx_latency_server_task_time,priority:1;index" json:"server_id"`
	TaskID    uint      `gorm:"not null;index:idx_latency_server_task_time,priority:2;index" json:"task_id"`
	LatencyMs float64   `gorm:"not null;default:-1" json:"latency_ms"`
	Loss      bool      `gorm:"not null;default:false" json:"loss"`
	SampledAt time.Time `gorm:"not null;index:idx_latency_server_task_time,priority:3;index" json:"sampled_at"`
}

// TrafficUserHourly is one hour of one panel user's traffic on one multi-user
// inbound, attributed from the sing-box API service connection stream. It is
// visible to administrators only; nothing here is exposed on the User model.
type TrafficUserHourly struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	ServerID  uint      `gorm:"not null;uniqueIndex:idx_traffic_user_hourly_key,priority:1;index" json:"server_id"`
	InboundID uint      `gorm:"not null;uniqueIndex:idx_traffic_user_hourly_key,priority:2" json:"inbound_id"`
	UserID    uint      `gorm:"not null;uniqueIndex:idx_traffic_user_hourly_key,priority:3;index:idx_traffic_user_hourly_user,priority:1" json:"user_id"`
	Bucket    time.Time `gorm:"not null;uniqueIndex:idx_traffic_user_hourly_key,priority:4;index:idx_traffic_user_hourly_user,priority:2;index" json:"bucket"`
	Upload    uint64    `gorm:"not null;default:0" json:"upload"`
	Download  uint64    `gorm:"not null;default:0" json:"download"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TableName keeps the per-user hourly table name stable.
func (TrafficUserHourly) TableName() string { return "traffic_user_hourly" }

// SubscriptionFetch is one subscription download, kept for a limited window
// so administrators can see which clients and addresses use an account.
type SubscriptionFetch struct {
	ID        uint      `gorm:"primaryKey;index:idx_sub_fetch_user_ip_time,priority:4" json:"id"`
	UserID    uint      `gorm:"not null;index:idx_sub_fetch_user_time,priority:1;index:idx_sub_fetch_user_ip_time,priority:1" json:"user_id"`
	IP        string    `gorm:"size:64;index:idx_sub_fetch_user_ip_time,priority:2" json:"ip"`
	Client    string    `gorm:"size:32" json:"client"`
	Format    string    `gorm:"size:16" json:"format"`
	UserAgent string    `gorm:"size:255" json:"user_agent"`
	Status    int       `json:"status"`
	CreatedAt time.Time `gorm:"index;index:idx_sub_fetch_user_time,priority:2;index:idx_sub_fetch_user_ip_time,priority:3" json:"created_at"`
}

// SchemaMigration records one successfully-applied database schema change.
// It deliberately lives outside AllModels: the migration runner bootstraps
// this table before it applies any application schema.
type SchemaMigration struct {
	Version   uint      `gorm:"primaryKey" json:"version"`
	Name      string    `gorm:"size:191;not null" json:"name"`
	Dirty     bool      `gorm:"not null;default:false" json:"dirty"`
	AppliedAt time.Time `gorm:"not null" json:"applied_at"`
}

// NameRewriteRule is one ordered processing rule for nodes managed by a saved
// remote subscription. Actions include rename, protocol exclusion, and node
// inclusion/exclusion. An empty Action and replace_text remain legacy aliases
// for rename so older databases continue to work.
type NameRewriteRule struct {
	Action      string `json:"action,omitempty"`
	Pattern     string `json:"pattern"`
	Replacement string `json:"replacement"`
	MatchMode   string `json:"match_mode,omitempty"`
}

// CustomNode is a hand-added external node that is merged into a user's
// subscription. It is defined either by a standard share link (vless://,
// vmess://, ss://, trojan://, hysteria2://, tuic://, anytls://, socks5://) or
// by structured fields for protocols without a widely-supported share-link
// scheme (snell, mixed). Every subscription format (links/sing-box/clash/
// surge) is derived from one of those two representations. The node is never
// part of the managed sing-box configuration — the panel cannot provision
// credentials on a server it does not control, so the link/params carry the
// complete client credentials. AllUsers keeps the default-for-future-users
// behaviour explicit; ExcludedUserIDs records per-user exceptions without
// collapsing that default into a snapshot of the current account list.
type CustomNode struct {
	ID              uint   `gorm:"primaryKey" json:"id"`
	AllUsers        bool   `gorm:"not null;default:false" json:"all_users"`
	UserIDs         []uint `gorm:"serializer:json" json:"user_ids"`
	ExcludedUserIDs []uint `gorm:"serializer:json" json:"excluded_user_ids"`
	Name            string `gorm:"size:128" json:"name"`
	// SourceName is the name returned by the remote subscription before local
	// name-rewrite rules are applied. Manual nodes leave it empty.
	SourceName string   `gorm:"size:1024" json:"source_name,omitempty"`
	Group      string   `gorm:"size:64;index" json:"group"` // optional admin grouping (e.g. airport name)
	Link       string   `gorm:"type:text" json:"link"`      // share link (optional)
	Protocol   string   `gorm:"size:32" json:"protocol"`    // structured node protocol, e.g. snell
	Address    string   `gorm:"size:255" json:"address"`    // structured node host
	Port       int      `json:"port"`
	Params     JSONText `json:"params"` // protocol-specific JSON (psk, version, obfs...)
	SortOrder  int      `json:"sort_order"`
	// HiddenBySubscriptionRule keeps a filtered subscription node in storage so
	// removing the filter restores its stable row and per-user assignments.
	// Manual nodes never set this field.
	HiddenBySubscriptionRule bool `gorm:"index;not null;default:false" json:"-"`
	// SubscriptionID/SubscriptionKey are set only for nodes managed by a saved
	// remote subscription. Manual nodes keep both fields empty. The key is stable
	// within one subscription and lets refreshes update rows without losing their
	// per-user audience assignments.
	SubscriptionID  *uint     `gorm:"index;uniqueIndex:idx_custom_node_subscription_key" json:"subscription_id,omitempty"`
	SubscriptionKey string    `gorm:"size:64;uniqueIndex:idx_custom_node_subscription_key" json:"-"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// SubscriptionSyncStatus records whether the last refresh applied all, some,
// or none of the subscription snapshot.
type SubscriptionSyncStatus string

const (
	SubscriptionSyncSuccess SubscriptionSyncStatus = "success"
	SubscriptionSyncPartial SubscriptionSyncStatus = "partial"
	SubscriptionSyncFailed  SubscriptionSyncStatus = "failed"
)

// CustomNodeSubscription is a saved HTTP(S) subscription whose generated
// CustomNode rows are reconciled on a schedule. Failed refreshes only update
// the status fields; they never remove the last known-good node set.
type CustomNodeSubscription struct {
	ID                    uint                   `gorm:"primaryKey" json:"id"`
	Name                  string                 `gorm:"size:128;not null" json:"name"`
	URL                   string                 `gorm:"size:2048;not null" json:"url"`
	Group                 string                 `gorm:"size:64;index" json:"group"`
	AutoUpdate            bool                   `gorm:"index;not null;default:true" json:"auto_update"`
	UpdateIntervalMinutes int                    `gorm:"not null;default:60" json:"update_interval_minutes"`
	BaseSortOrder         int                    `json:"base_sort_order"`
	NameRewriteRules      []NameRewriteRule      `gorm:"serializer:json;type:text" json:"name_rewrite_rules"`
	LastSyncAt            *time.Time             `json:"last_sync_at"`
	LastSuccessAt         *time.Time             `json:"last_success_at"`
	LastSyncStatus        SubscriptionSyncStatus `gorm:"size:16;not null;default:''" json:"last_sync_status"`
	LastError             string                 `gorm:"type:text" json:"last_error"`
	SourceType            string                 `gorm:"size:32" json:"source_type"`
	NodeCount             int                    `json:"node_count"`
	CreatedAt             time.Time              `json:"created_at"`
	UpdatedAt             time.Time              `json:"updated_at"`
}

// StagedRoutingRetention persists a consumer server's staged removal of an
// outbound referencing a source server's inbound until the consumer's applied
// configuration revision catches up. Keeping this in the database prevents a
// panel restart from prematurely revoking the source server's routing
// credential while the consumer still routes live traffic through it.
type StagedRoutingRetention struct {
	ConsumerServerID uint      `gorm:"primaryKey;autoIncrement:false" json:"consumer_server_id"`
	SourceInboundID  uint      `gorm:"primaryKey;autoIncrement:false;index" json:"source_inbound_id"`
	CreatedAt        time.Time `json:"created_at"`
}

// PanelEvent records a panel operation or background failure so administrators
// can inspect what happened and why from the settings logs tab.
type PanelEvent struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Level     string    `gorm:"size:16;not null;index" json:"level"`
	Category  string    `gorm:"size:32;not null;index" json:"category"`
	Action    string    `gorm:"size:64;not null" json:"action"`
	Target    string    `gorm:"size:128" json:"target"`
	ServerID  *uint     `gorm:"index" json:"server_id,omitempty"`
	UserID    *uint     `gorm:"index" json:"user_id,omitempty"`
	Actor     string    `gorm:"size:128" json:"actor"`
	Message   string    `gorm:"size:255" json:"message"`
	Error     string    `gorm:"type:text" json:"error,omitempty"`
	CreatedAt time.Time `gorm:"index" json:"created_at"`
}

// DDNSProvider stores encrypted credentials for a DNS provider (Cloudflare,
// Tencent DNSPod, Alibaba Cloud DNS, Huawei Cloud DNS).
type DDNSProvider struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	Name           string    `gorm:"size:128;not null" json:"name"`
	Type           string    `gorm:"size:32;not null;index" json:"type"`
	CredentialsEnc string    `gorm:"type:text;not null" json:"-"`
	DefaultZone    string    `gorm:"size:255" json:"default_zone"`
	IsDefault      bool      `gorm:"default:false" json:"is_default"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// DDNSRecord binds one domain to a server and tracks its DNS sync state.
// A server may hold multiple records (e.g. shared dual-stack domain, or
// separate IPv4 A and IPv6 AAAA domains).
type DDNSRecord struct {
	ID                uint       `gorm:"primaryKey" json:"id"`
	ServerID          uint       `gorm:"not null;index" json:"server_id"`
	ProviderID        uint       `gorm:"not null;index" json:"provider_id"`
	Zone              string     `gorm:"size:255;not null" json:"zone"`
	Domain            string     `gorm:"size:255;not null;uniqueIndex" json:"domain"`
	RecordMode        string     `gorm:"size:16;not null;default:dual" json:"record_mode"` // ipv4 | ipv6 | dual
	TTL               int        `gorm:"default:0" json:"ttl"`
	Proxied           bool       `gorm:"default:false" json:"proxied"`
	SyncServerAddress bool       `gorm:"not null" json:"sync_server_address"`
	Enabled           bool       `gorm:"not null" json:"enabled"`
	LastIPv4          string     `gorm:"size:64" json:"last_ipv4"`
	LastIPv6          string     `gorm:"size:64" json:"last_ipv6"`
	RemoteV4ID        string     `gorm:"size:128" json:"-"`
	RemoteV6ID        string     `gorm:"size:128" json:"-"`
	Status            string     `gorm:"size:32;not null;default:pending" json:"status"` // pending | synced | error | disabled
	LastError         string     `gorm:"type:text" json:"last_error,omitempty"`
	LastSyncedAt      *time.Time `json:"last_synced_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// AllModels lists every entity for AutoMigrate.
func AllModels() []any {
	return []any{
		&User{}, &UserNodeOrder{}, &UserNode{}, &UserServerGrant{}, &UserInboundGrant{}, &UserCustomNodeGrant{}, &Server{}, &Inbound{}, &Outbound{}, &RouteRule{}, &RuleSet{}, &ServerRuleSet{}, &Setting{}, &TrafficRecord{},
		&CustomNodeSubscription{}, &CustomNode{}, &UserForward{}, &TrafficHourly{}, &HostTrafficRecord{}, &HostTrafficHourly{}, &LatencyTask{}, &LatencyRecord{}, &SubscriptionFetch{}, &TrafficUserHourly{}, &UserTrafficIdentity{}, &TrafficReportCursor{}, &InboundTrafficIdentity{}, &StagedRoutingRetention{}, &PanelEvent{},
		&DDNSProvider{}, &DDNSRecord{},
	}
}

// HasServer reports whether the user is provisioned on the given server.
func (u *User) HasServer(id uint) bool {
	for _, sid := range u.ServerIDs {
		if sid == id {
			return true
		}
	}
	return false
}

// HasInbound reports whether the user may use one specific inbound. The user
// must hold the server, and — when a per-inbound selection exists — that
// inbound must be in it. An empty selection means all of the server's inbounds.
func (u *User) HasInbound(serverID, inboundID uint) bool {
	if !u.HasServer(serverID) {
		return false
	}
	if len(u.InboundIDs) == 0 {
		return true
	}
	for _, id := range u.InboundIDs {
		if id == inboundID {
			return true
		}
	}
	return false
}

// HasUser reports whether a custom node is assigned to one account.
func (n *CustomNode) HasUser(userID uint) bool {
	ids := n.UserIDs
	granted := false
	if n.AllUsers {
		ids = n.ExcludedUserIDs
		granted = true
	}
	for _, id := range ids {
		if id == userID {
			return !n.AllUsers
		}
	}
	return granted
}

// Expired reports whether the user's validity period has passed.
//
// Scope: expiry gates panel access and subscriptions. Managed multi-user
// inbounds also remove expired users during reconciliation. A protocol kept in
// single-credential mode cannot revoke one user without rotating its shared
// credential. Per-user traffic is recorded for viewing only; there are no
// traffic quotas.
func (u *User) Expired(now time.Time) bool {
	return u.ExpireAt != nil && now.After(*u.ExpireAt)
}

// String helpers for logging.
func (s *Server) String() string {
	return fmt.Sprintf("Server#%d(%s)", s.ID, s.Name)
}
