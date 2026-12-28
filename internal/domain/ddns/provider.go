package ddns

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	ProviderCloudflare  = "cloudflare"
	ProviderDNSPod      = "dnspod"
	ProviderAliyun      = "aliyun"
	ProviderHuaweiCloud = "huaweicloud"
)

const (
	RecordModeIPv4 = "ipv4"
	RecordModeIPv6 = "ipv6"
	RecordModeDual = "dual"
)

const (
	StatusPending  = "pending"
	StatusSynced   = "synced"
	StatusError    = "error"
	StatusDisabled = "disabled"
)

// Credentials holds provider-specific authentication secrets.
type Credentials struct {
	// Cloudflare
	APIToken string `json:"api_token,omitempty"`
	// Tencent Cloud DNSPod
	SecretID  string `json:"secret_id,omitempty"`
	SecretKey string `json:"secret_key,omitempty"`
	// Alibaba Cloud DNS
	AccessKeyID     string `json:"access_key_id,omitempty"`
	AccessKeySecret string `json:"access_key_secret,omitempty"`
	// Huawei Cloud DNS
	AccessKey string `json:"access_key,omitempty"`
	Secret    string `json:"secret,omitempty"`
	Region    string `json:"region,omitempty"`
	// Optional custom API endpoint override (used by tests or private clouds).
	Endpoint string `json:"endpoint,omitempty"`
}

// Zone represents a managed DNS root zone.
type Zone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// UpsertRequest describes one A or AAAA record update.
type UpsertRequest struct {
	Zone       string
	Domain     string
	RecordType string // "A" or "AAAA"
	Value      string
	TTL        int
	Proxied    bool
	RemoteID   string // Optional cached remote record ID.
}

// RecordResult reports the remote record ID and whether a remote write occurred.
type RecordResult struct {
	RemoteID string
	Changed  bool
}

// DeleteRequest describes one A or AAAA record deletion.
type DeleteRequest struct {
	Zone       string
	Domain     string
	RecordType string // "A" or "AAAA"
	RemoteID   string
}

// Provider is implemented by each DNS cloud adapter.
type Provider interface {
	Type() string
	Validate(ctx context.Context) error
	ListZones(ctx context.Context) ([]Zone, error)
	UpsertRecord(ctx context.Context, req UpsertRequest) (RecordResult, error)
	DeleteRecord(ctx context.Context, req DeleteRequest) error
}

// IsValidProviderType reports whether typ is one of the 4 supported providers.
func IsValidProviderType(typ string) bool {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case ProviderCloudflare, ProviderDNSPod, ProviderAliyun, ProviderHuaweiCloud:
		return true
	default:
		return false
	}
}

// IsValidRecordMode reports whether mode is ipv4, ipv6, or dual.
func IsValidRecordMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case RecordModeIPv4, RecordModeIPv6, RecordModeDual:
		return true
	default:
		return false
	}
}

// NormalizeDomain trims spaces, lowercases, and strips trailing dots.
func NormalizeDomain(raw string) string {
	d := strings.ToLower(strings.TrimSpace(raw))
	d = strings.TrimSuffix(d, ".")
	return d
}

// SplitDomain splits a full domain into (subDomain / RR, zone).
// When domain equals zone, subDomain is "@".
func SplitDomain(domain, zone string) (subDomain string, rootZone string, err error) {
	d := NormalizeDomain(domain)
	z := NormalizeDomain(zone)
	if d == "" {
		return "", "", fmt.Errorf("域名不能为空")
	}
	if z == "" {
		parts := strings.Split(d, ".")
		if len(parts) < 2 {
			return "", "", fmt.Errorf("无效域名 %q", domain)
		}
		z = strings.Join(parts[len(parts)-2:], ".")
	}
	if d == z {
		return "@", z, nil
	}
	suffix := "." + z
	if !strings.HasSuffix(d, suffix) {
		return "", "", fmt.Errorf("域名 %q 不属于主域名 %q", d, z)
	}
	sub := strings.TrimSuffix(d, suffix)
	if sub == "" {
		return "@", z, nil
	}
	return sub, z, nil
}

// MaskSecret returns a safe preview of a secret value for API responses.
func MaskSecret(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "****"
	}
	return "****" + s[len(s)-4:]
}

func defaultHTTPClient(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 12 * time.Second}
}

// NewProvider constructs a Provider implementation for the given type.
func NewProvider(typ string, creds Credentials, client *http.Client) (Provider, error) {
	httpClient := defaultHTTPClient(client)
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case ProviderCloudflare:
		return newCloudflareProvider(creds, httpClient)
	case ProviderDNSPod:
		return newDNSPodProvider(creds, httpClient)
	case ProviderAliyun:
		return newAliyunProvider(creds, httpClient)
	case ProviderHuaweiCloud:
		return newHuaweiCloudProvider(creds, httpClient)
	default:
		return nil, fmt.Errorf("不支持的 DNS 服务商: %s", typ)
	}
}
