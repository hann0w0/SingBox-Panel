// Package singbox generates official sing-box 1.14+ server configs
// and client subscription artifacts. It is dependency-free (stdlib only) and
// decoupled from the panel's persistence types; the panel adapts its models to
// the input types here.
//
// The generated config follows the official 1.14 schema and avoids every
// option deprecated by 1.14 (which 1.15 refuses to start with):
//   - no removed special outbounds (block/dns) — DNS hijack via route action
//   - no removed inbound sniff/domain_strategy fields — sniff via route action
//   - new-format DNS servers ({"type":"local"|"udp"|"tls"|...})
//   - transports limited to tcp/ws (official builds omit with_grpc)
//   - experimental.clash_api and the API service only on loopback, always
//     with a secret (the Agent's traffic accounting)
//   - ACME via tls.certificate_provider, not the inline tls.acme object
//   - remote rule-sets download through explicit http_clients, never through
//     download_detour or the implicit default HTTP client
package singbox

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ProxyUser is one proxy identity provisioned into an inbound's users[] array.
type ProxyUser struct {
	Name     string // stable display/name field where the protocol supports one
	Username string // socks5 username
	UUID     string // vless / vmess / tuic
	Password string // trojan / ss / hysteria2 / tuic
}

// TransportSettings configures an optional stream transport. tcp (empty), ws,
// httpupgrade, http, grpc and quic are modeled for server configs/outbounds.
type TransportSettings struct {
	Type        string            `json:"type,omitempty"` // "" (tcp) | "ws" | "httpupgrade" | "http" | "grpc" | "quic"
	Path        string            `json:"path,omitempty"`
	Method      string            `json:"method,omitempty"`
	ServiceName string            `json:"service_name,omitempty"`
	HostList    []string          `json:"host,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	// HeaderValues keeps repeated HTTP header values lossless. Headers remains
	// the compatibility view used by the panel's existing Host field and API.
	// JSON accepts both "Header": "value" and "Header": ["value", "value"].
	HeaderValues map[string][]string `json:"-"`

	// WS early data (0-RTT). When MaxEarlyData > 0 the server and generated
	// clients agree on a max_early_data byte budget and the header name that
	// carries the base64-encoded early payload.
	MaxEarlyData    int    `json:"max_early_data,omitempty"`
	EarlyDataHeader string `json:"early_data_header,omitempty"`
}

// MarshalJSON preserves the official sing-box HTTPHeader and Listable host shapes
// while keeping the historical single-value Headers field usable by older panel data.
func (t TransportSettings) MarshalJSON() ([]byte, error) {
	type transportJSON struct {
		Type            string         `json:"type,omitempty"`
		Path            string         `json:"path,omitempty"`
		Method          string         `json:"method,omitempty"`
		ServiceName     string         `json:"service_name,omitempty"`
		Host            any            `json:"host,omitempty"`
		Headers         map[string]any `json:"headers,omitempty"`
		MaxEarlyData    int            `json:"max_early_data,omitempty"`
		EarlyDataHeader string         `json:"early_data_header,omitempty"`
	}
	values := make(map[string][]string, len(t.Headers)+len(t.HeaderValues))
	for key, value := range t.HeaderValues {
		values[key] = append([]string(nil), value...)
	}
	for key, value := range t.Headers {
		if _, exists := values[key]; !exists {
			values[key] = []string{value}
		}
	}
	headers := make(map[string]any, len(values))
	for key, values := range values {
		if len(values) == 1 {
			headers[key] = values[0]
		} else if len(values) > 1 {
			headers[key] = values
		}
	}
	var host any
	if len(t.HostList) == 1 {
		host = t.HostList[0]
	} else if len(t.HostList) > 1 {
		host = t.HostList
	}
	return json.Marshal(transportJSON{
		Type: t.Type, Path: t.Path, Method: t.Method, ServiceName: t.ServiceName, Host: host, Headers: headers,
		MaxEarlyData: t.MaxEarlyData, EarlyDataHeader: t.EarlyDataHeader,
	})
}

// UnmarshalJSON accepts both the old single-string header form and sing-box's
// repeated-value array form, as well as string or []string transport hosts.
func (t *TransportSettings) UnmarshalJSON(data []byte) error {
	type transportJSON struct {
		Type            string                     `json:"type,omitempty"`
		Path            string                     `json:"path,omitempty"`
		Method          string                     `json:"method,omitempty"`
		ServiceName     string                     `json:"service_name,omitempty"`
		Host            json.RawMessage            `json:"host,omitempty"`
		Headers         map[string]json.RawMessage `json:"headers,omitempty"`
		MaxEarlyData    int                        `json:"max_early_data,omitempty"`
		EarlyDataHeader string                     `json:"early_data_header,omitempty"`
	}
	var raw transportJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*t = TransportSettings{
		Type: raw.Type, Path: raw.Path, Method: raw.Method, ServiceName: raw.ServiceName,
		MaxEarlyData: raw.MaxEarlyData, EarlyDataHeader: raw.EarlyDataHeader,
	}
	if len(raw.Host) > 0 && string(raw.Host) != "null" {
		var single string
		if err := json.Unmarshal(raw.Host, &single); err == nil {
			if single != "" {
				t.HostList = []string{single}
			}
		} else {
			var multiple []string
			if err := json.Unmarshal(raw.Host, &multiple); err != nil {
				return fmt.Errorf("host: expected string or string array: %w", err)
			}
			t.HostList = multiple
		}
	}
	for key, value := range raw.Headers {
		var single string
		if err := json.Unmarshal(value, &single); err == nil {
			t.SetHeaderValues(key, []string{single})
			continue
		}
		var multiple []string
		if err := json.Unmarshal(value, &multiple); err != nil {
			return fmt.Errorf("headers[%q]: expected string or string array: %w", key, err)
		}
		t.SetHeaderValues(key, multiple)
	}
	return nil
}

// SetHeaderValues updates both the lossless values and the legacy first-value
// view. Empty values are retained because an explicit empty HTTP header can be
// meaningful to a provider.
func (t *TransportSettings) SetHeaderValues(key string, values []string) {
	if t.HeaderValues == nil {
		t.HeaderValues = make(map[string][]string)
	}
	t.HeaderValues[key] = append([]string(nil), values...)
	if t.Headers == nil {
		t.Headers = make(map[string]string)
	}
	if len(values) > 0 {
		t.Headers[key] = values[0]
	}
}

// HeaderValuesMap returns a merged lossless view, including legacy Headers.
func (t TransportSettings) HeaderValuesMap() map[string][]string {
	values := make(map[string][]string, len(t.Headers)+len(t.HeaderValues))
	for key, value := range t.HeaderValues {
		values[key] = append([]string(nil), value...)
	}
	for key, value := range t.Headers {
		if _, exists := values[key]; !exists {
			values[key] = []string{value}
		}
	}
	return values
}

// Host returns the first Host header value regardless of header-name casing.
// URI and subscription formats expose Host separately from other HTTP headers.
func (t TransportSettings) Host() string {
	values := t.HeaderValuesMap()
	if host := values["Host"]; len(host) > 0 {
		return host[0]
	}
	for key, host := range values {
		if strings.EqualFold(key, "host") && len(host) > 0 {
			return host[0]
		}
	}
	if len(t.HostList) > 0 {
		return t.HostList[0]
	}
	return ""
}

// HeaderObject returns the JSON-compatible HTTPHeader form: one value is a
// string, repeated values are an array.
func (t TransportSettings) HeaderObject() map[string]any {
	values := t.HeaderValuesMap()
	out := make(map[string]any, len(values))
	for key, list := range values {
		if len(list) == 1 {
			out[key] = list[0]
		} else if len(list) > 1 {
			out[key] = list
		}
	}
	return out
}

// FallbackSettings is the official sing-box server target shape used by the
// Trojan inbound fallback option.
type FallbackSettings struct {
	Server     string `json:"server,omitempty"`
	ServerPort int    `json:"server_port,omitempty"`
}

// RealitySettings configures REALITY (no real certificate required).
type RealitySettings struct {
	Enabled             bool     `json:"enabled,omitempty"`
	HandshakeServer     string   `json:"handshake_server,omitempty"`
	HandshakeServerPort int      `json:"handshake_server_port,omitempty"`
	PrivateKey          string   `json:"private_key,omitempty"` // server side; from `generate reality-keypair`
	PublicKey           string   `json:"public_key,omitempty"`  // client side; carried into share links
	ShortID             []string `json:"short_id,omitempty"`
	MaxTimeDifference   string   `json:"max_time_difference,omitempty"`
}

// TLSSettings configures inbound TLS. Choose exactly one of: explicit cert
// (CertificatePath+KeyPath), ACME (ACMEDomain+ACMEEmail), or REALITY.
type TLSSettings struct {
	Enabled         bool     `json:"enabled,omitempty"`
	ServerName      string   `json:"server_name,omitempty"`
	ALPN            []string `json:"alpn,omitempty"`
	CertificatePath string   `json:"certificate_path,omitempty"`
	KeyPath         string   `json:"key_path,omitempty"`
	// SelfSigned asks the panel to generate a certificate itself. The PEM then
	// lives in Certificate/Key and is emitted INLINE into the config, so nothing
	// has to be created or kept in sync on the node's filesystem.
	SelfSigned  bool            `json:"self_signed,omitempty"`
	Certificate string          `json:"certificate,omitempty"` // PEM
	Key         string          `json:"key,omitempty"`         // PEM
	ACMEDomain  string          `json:"acme_domain,omitempty"`
	ACMEEmail   string          `json:"acme_email,omitempty"`
	Reality     RealitySettings `json:"reality,omitempty"`
	// Insecure asks generated clients to skip certificate verification. SelfSigned
	// implies the same behavior even for older rows where Insecure was not saved.
	Insecure bool `json:"insecure,omitempty"`
	// Fingerprint is the uTLS fingerprint clients present (chrome default).
	// Server configs ignore it; it is mirrored into generated client configs and
	// share links so every subscriber's TLS handshake looks identical.
	Fingerprint string `json:"fingerprint,omitempty"`
}

// ClientInsecure reports whether generated client configurations must skip
// certificate verification. Panel-generated self-signed certificates can
// never pass public CA verification, so they always require this setting.
func (t TLSSettings) ClientInsecure() bool {
	return t.Insecure || t.SelfSigned
}

// InboundSettings is the panel-side, protocol-agnostic representation of an
// inbound's tunables, stored as JSON on model.Inbound.Settings.
type InboundSettings struct {
	Listen   string `json:"listen,omitempty"`
	IPv6Only bool   `json:"ipv6_only,omitempty"`
	// ClientPort is an optional public connection port advertised in client
	// subscriptions, share links, and cross-server outbounds while sing-box
	// continues listening on model.Inbound.ListenPort (e.g. Nginx SNI routing
	// or port-forwarding 443 -> 1443). Zero means use ListenPort.
	ClientPort int `json:"client_port,omitempty"`
	// SubscriptionServer overrides the host clients dial in a subscription.
	SubscriptionServer string `json:"server,omitempty"`
	// shadowsocks
	Method      string `json:"method,omitempty"`        // e.g. 2022-blake3-aes-128-gcm
	SSServerPSK string `json:"ss_server_psk,omitempty"` // top-level server PSK (base64), generated on create
	// SSPlugin mirrors a SIP002 ss://?plugin=… value. The leading plugin name and
	// semicolon-separated options are emitted as sing-box plugin/plugin_opts.
	SSPlugin string `json:"ss_plugin,omitempty"`

	// vless
	Flow string `json:"flow,omitempty"` // "" | xtls-rprx-vision

	// vmess. Security is a client-side option; AlterID is emitted on both the
	// inbound user and generated clients so every subscription stays aligned.
	VMessSecurity string `json:"vmess_security,omitempty"` // auto | none | zero | aes-128-gcm | chacha20-poly1305 | aes-128-cfb
	VMessAlterID  int    `json:"vmess_alter_id,omitempty"` // 0 recommended; 1 enables legacy authentication

	// PacketEncoding is the VLESS UDP wire encoding. Empty keeps the historical
	// xudp default; "none" explicitly disables encoding and survives omitempty.
	// The sing-box wire format represents the disabled state as an empty string.
	PacketEncoding string `json:"packet_encoding,omitempty"` // "" | "none" | "xudp" | "packetaddr"

	// hysteria2
	UpMbps             int    `json:"up_mbps,omitempty"`
	DownMbps           int    `json:"down_mbps,omitempty"`
	ObfsType           string `json:"obfs_type,omitempty"`     // "" | salamander | gecko
	ObfsPassword       string `json:"obfs_password,omitempty"` // salamander/gecko; empty = no obfs
	GeckoMinPacketSize int    `json:"gecko_min_packet_size,omitempty"`
	GeckoMaxPacketSize int    `json:"gecko_max_packet_size,omitempty"`
	// IgnoreClientBandwidth tells the server to ignore client-reported
	// bandwidth (server always uses up_mbps/down_mbps).
	IgnoreClientBandwidth bool `json:"ignore_client_bandwidth,omitempty"`

	// tuic
	CongestionControl string `json:"congestion_control,omitempty"` // cubic | new_reno | bbr
	AuthTimeout       string `json:"auth_timeout,omitempty"`       // default 3s (server only)
	ZeroRTTHandshake  bool   `json:"zero_rtt_handshake,omitempty"` // disabled by default due to replay risk
	Heartbeat         string `json:"heartbeat,omitempty"`          // default 10s
	// TUICUDPRelayMode mirrors the tuic://?udp_relay_mode=… client option.
	// The sing-box / mihomo / Surge vocabulary is native | quic. Legacy TUIC v4
	// values (nat | stable | quirky) are normalized to native by
	// TUICRelayModeValue so they can never reach a strict enum check.
	TUICUDPRelayMode string `json:"tuic_udp_relay_mode,omitempty"`

	// trojan
	TrojanFallback *FallbackSettings `json:"trojan_fallback,omitempty"`

	// snell (requires sing-box 1.14+ on the node)
	SnellVersion  int    `json:"snell_version,omitempty"`   // inbound: 5 | 6; sing-box outbound: 4 | 6
	SnellPSK      string `json:"snell_psk,omitempty"`       // server pre-shared key
	SnellReuse    bool   `json:"snell_reuse,omitempty"`     // outbound reuse
	SnellNetwork  string `json:"snell_network,omitempty"`   // outbound: tcp | udp; empty = sing-box default tcp
	SnellObfsMode string `json:"snell_obfs_mode,omitempty"` // inbound v5 / outbound v4: none | http | tls
	SnellObfsHost string `json:"snell_obfs_host,omitempty"` // outbound v4 HTTP/TLS obfs Host
	SnellMode     string `json:"snell_mode,omitempty"`      // v6: default | unshaped | unsafe-raw

	// shadowtls (no TLS object; relays to a real handshake server)
	ShadowTLSVersion       int    `json:"shadowtls_version,omitempty"` // 1 | 2 | 3 (default 3)
	ShadowTLSHandshake     string `json:"shadowtls_handshake,omitempty"`
	ShadowTLSHandshakePort int    `json:"shadowtls_handshake_port,omitempty"`
	ShadowTLSPassword      string `json:"shadowtls_password,omitempty"` // v2 top-level password, generated

	// single-credential mode: when SingleUser is true the inbound presents ONE
	// fixed credential to clients instead of the panel's per-user list — the
	// transit/relay model (and the sing-box template style). UUID/Password are
	// that credential; shadowsocks reuses SSServerPSK, snell reuses SnellPSK.
	SingleUser bool `json:"single_user,omitempty"`
	// MultiUser is an explicit panel-management opt-in. It is separate from
	// SingleUser so old rows and API clients remain single-credential by default;
	// imported raw configs still describe their observed wire shape with
	// SingleUser without being silently adopted as panel-managed multi-user.
	MultiUser   bool                `json:"multi_user,omitempty"`
	HTTPPath    string              `json:"http_path,omitempty"`
	HTTPHeaders map[string][]string `json:"http_headers,omitempty"`

	Username string `json:"username,omitempty"` // socks5 / http username
	UUID     string `json:"uuid,omitempty"`     // vless / vmess / tuic single-user id
	Password string `json:"password,omitempty"` // trojan / hy2 / hysteria / naive / anytls / tuic / shadowtls / snell

	// anytls
	AnyTLSUDPOverStream bool `json:"anytls_udp_over_stream,omitempty"` // udp_over_stream=1 client option

	Transport TransportSettings `json:"transport,omitempty"`
	TLS       TLSSettings       `json:"tls,omitempty"`

	// Raw holds the canonical sing-box JSON fields for this inbound (preserving
	// complex/nested options such as tls.ech, tls.min_version, transport.service_name,
	// multiplex, tcp_fast_open, or protocol types outside the legacy compact form).
	Raw map[string]any `json:"raw,omitempty"`
}

// SupportsMultiUser reports whether the official inbound wire format used by
// this panel can safely assign one credential per panel user. Snell is kept in
// fixed-PSK mode despite its newer schema exposing users[]: clients authenticate
// with the top-level PSK, and the panel does not provision per-user Snell keys.
// SOCKS and legacy Shadowsocks ciphers also use shared credentials in the panel;
// Only the AES variants of Shadowsocks 2022 support multi-user mode.
func SupportsMultiUser(typ string, s InboundSettings) bool {
	switch typ {
	case "vless", "vmess", "trojan", "hysteria2", "tuic", "anytls":
		return true
	case "shadowsocks":
		return s.Method == "2022-blake3-aes-128-gcm" || s.Method == "2022-blake3-aes-256-gcm"
	default:
		return false
	}
}

// UseMultiUser is true only for an explicit opt-in on a capable protocol.
func (s InboundSettings) UseMultiUser(typ string) bool {
	return s.MultiUser && SupportsMultiUser(typ, s)
}

// EffectiveClientPort returns the port clients should dial (subscriptions,
// node exports, and cross-server outbounds), falling back to listenPort when
// no separate client port is configured.
func (s InboundSettings) EffectiveClientPort(listenPort int) int {
	if s.ClientPort > 0 {
		return s.ClientPort
	}
	return listenPort
}

// ValidateMultiUser runs before shared-credential normalization so invalid
// ChaCha opt-ins fail rather than silently replacing per-user credentials.
// Legacy protocols retain their existing shared-credential migration behavior.
func (s InboundSettings) ValidateMultiUser(typ string) error {
	if typ == "shadowsocks" && s.MultiUser && s.Method == "2022-blake3-chacha20-poly1305" {
		return fmt.Errorf("shadowsocks: %s does not support multi-user mode; disable multi_user or use 2022-blake3-aes-128-gcm / 2022-blake3-aes-256-gcm", s.Method)
	}
	return nil
}

// VMessSecurityValue returns the documented VMess client cipher default.
func (s InboundSettings) VMessSecurityValue() string {
	if s.VMessSecurity == "" {
		return "auto"
	}
	return s.VMessSecurity
}

// TUICAuthTimeoutValue returns the official inbound default.
func (s InboundSettings) TUICAuthTimeoutValue() string {
	if s.AuthTimeout == "" {
		return "3s"
	}
	return s.AuthTimeout
}

// TUICHeartbeatValue returns the official heartbeat default shared by the
// server and generated sing-box clients.
func (s InboundSettings) TUICHeartbeatValue() string {
	if s.Heartbeat == "" {
		return "10s"
	}
	return s.Heartbeat
}

// SingleUserIdentity returns the synthetic single user a single-credential
// inbound presents (its own fixed credential), for both server config and
// client subscription so they always match.
func (s InboundSettings) SingleUserIdentity() ProxyUser {
	return ProxyUser{Name: "user", Username: s.Username, UUID: s.UUID, Password: s.Password}
}

// TUICRelayModeValue returns the UDP relay mode in the vocabulary every client
// understands (native | quic), or "" when unset. Anything else — including the
// legacy TUIC v4 values (nat/stable/quirky) — normalizes to native, matching
// what mihomo does for unrecognized values and keeping sing-box's strict enum
// happy.
func (s InboundSettings) TUICRelayModeValue() string {
	switch s.TUICUDPRelayMode {
	case "native", "quic":
		return s.TUICUDPRelayMode
	case "":
		return ""
	default:
		return "native"
	}
}

// HysteriaBandwidth returns the effective Hysteria v1 rates. The server side
// defaults both to 100 when unset, and the client must be told the same numbers
// (sing-box and mihomo treat them as required), so the default lives here and is
// used by every emitter.
func HysteriaBandwidth(s InboundSettings) (up, down int) {
	up, down = s.UpMbps, s.DownMbps
	if up == 0 {
		up = 100
	}
	if down == 0 {
		down = 100
	}
	return up, down
}

// SnellClientPSK returns the shared server PSK required by a Snell client
// outbound. This panel deliberately does not support Snell multi-user keys.
func SnellClientPSK(s InboundSettings, userPassword string) string {
	if s.SnellPSK != "" {
		return s.SnellPSK
	}
	return userPassword
}

// SnellOutboundVersion normalizes the legacy panel value 5 to the sing-box
// outbound value 4. New outbound settings are validated as 4 or 6 only.
func SnellOutboundVersion(version int) int {
	if version == 5 {
		return 4
	}
	return version
}

// ShadowsocksPluginFields converts a SIP002 plugin value into the two fields
// used by sing-box. Clash commonly calls simple-obfs "obfs"; sing-box uses the
// implementation name "obfs-local".
func ShadowsocksPluginFields(value string) (plugin, opts string) {
	parts := strings.Split(strings.TrimSpace(value), ";")
	if len(parts) == 0 {
		return "", ""
	}
	plugin = strings.TrimSpace(parts[0])
	if plugin == "obfs" {
		plugin = "obfs-local"
	}
	if len(parts) > 1 {
		clean := make([]string, 0, len(parts)-1)
		for _, part := range parts[1:] {
			if part = strings.TrimSpace(part); part != "" {
				clean = append(clean, part)
			}
		}
		opts = strings.Join(clean, ";")
	}
	return plugin, opts
}

// JoinShadowsocksPluginFields stores sing-box's split plugin fields in the
// panel's SIP002-compatible representation.
func JoinShadowsocksPluginFields(plugin, opts string) string {
	plugin = strings.TrimSpace(plugin)
	opts = strings.Trim(strings.TrimSpace(opts), ";")
	if plugin == "" {
		return ""
	}
	if opts == "" {
		return plugin
	}
	return plugin + ";" + opts
}

// ValidateClientOutbound validates settings used by a managed sing-box
// outbound. Snell inbound versions are 5/6, but its outbound schema accepts
// only 4/6; a Snell v5 server is dialed with outbound version 4.
func (s InboundSettings) ValidateClientOutbound(typ string) error {
	return s.validateOutbound(typ, false)
}

// ValidateServerOutbound validates settings used by a panel server outbound,
// allowing extended sing-box stream transports (grpc, http, quic).
func (s InboundSettings) ValidateServerOutbound(typ string) error {
	return s.validateOutbound(typ, true)
}

func validSS2022OutboundKey(method, raw string) bool {
	if raw == "" {
		return true
	}
	for _, part := range strings.Split(raw, ":") {
		if !ValidSS2022Key(method, part) {
			return false
		}
	}
	return true
}

func (s InboundSettings) validateOutbound(typ string, allowExtendedTransport bool) error {
	if typ != "snell" {
		if err := s.validateProtocol(typ, allowExtendedTransport); err != nil {
			return err
		}
		if typ == "shadowsocks" && IsSS2022(s.Method) && !validSS2022OutboundKey(s.Method, s.SSServerPSK) {
			return fmt.Errorf("shadowsocks: %s requires %d-byte base64 key(s)", s.Method, SS2022KeyLen(s.Method))
		}
		if s.TLS.Reality.Enabled && strings.TrimSpace(s.TLS.Reality.PublicKey) == "" {
			return fmt.Errorf("%s: REALITY public key is required", typ)
		}
		return nil
	}
	if s.SnellVersion != 4 && s.SnellVersion != 6 {
		return fmt.Errorf("snell outbound: version must be 4 or 6")
	}
	if s.SnellNetwork != "" && s.SnellNetwork != "tcp" && s.SnellNetwork != "udp" {
		return fmt.Errorf("snell outbound: network must be tcp or udp")
	}
	psk := s.SnellPSK
	if psk == "" {
		psk = s.Password
	}
	if psk == "" {
		return fmt.Errorf("snell outbound: psk is required")
	}
	if s.SnellVersion == 4 {
		if s.SnellObfsMode != "" && s.SnellObfsMode != "none" && s.SnellObfsMode != "http" && s.SnellObfsMode != "tls" {
			return fmt.Errorf("snell outbound: unsupported v4 obfs_mode %q", s.SnellObfsMode)
		}
		if s.SnellObfsHost != "" && s.SnellObfsMode != "http" && s.SnellObfsMode != "tls" {
			return fmt.Errorf("snell outbound: obfs_host requires obfs_mode=http or tls")
		}
		if s.SnellMode != "" && s.SnellMode != "default" {
			return fmt.Errorf("snell outbound: mode is only supported by version 6")
		}
	} else {
		if s.SnellObfsMode != "" && s.SnellObfsMode != "none" {
			return fmt.Errorf("snell outbound: obfs_mode is only supported by version 4")
		}
		if s.SnellObfsHost != "" {
			return fmt.Errorf("snell outbound: obfs_host is only supported by version 4")
		}
	}
	if s.SnellVersion == 6 && (len(psk) < 12 || len(psk) > 255) {
		return fmt.Errorf("snell outbound: PSK length must be 12-255 bytes")
	}
	if s.SnellVersion == 6 && s.SnellMode != "" && s.SnellMode != "default" &&
		s.SnellMode != "unshaped" && s.SnellMode != "unsafe-raw" {
		return fmt.Errorf("snell: unsupported v6 mode %q", s.SnellMode)
	}
	return nil
}

// SSClientPassword returns the client-side shadowsocks password. Single-user
// and non-multi-user-capable inbounds present the server PSK verbatim;
// multi-user AES 2022 inbounds present serverPSK:userPSK.
func SSClientPassword(s InboundSettings, userPassword string) string {
	if s.SingleUser || !SupportsMultiUser("shadowsocks", s) {
		return s.SSServerPSK
	}
	return s.SSServerPSK + ":" + DeriveSSUserKey(userPassword, s.Method)
}

// SS2022KeyLen returns the base64-decoded key length for a Shadowsocks 2022
// method, or 0 if the method is not a 2022 method.
func SS2022KeyLen(method string) int {
	switch method {
	case "2022-blake3-aes-128-gcm":
		return 16
	case "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305":
		return 32
	default:
		return 0
	}
}

// IsSS2022 reports whether method belongs to Shadowsocks 2022, including the
// single-user-only ChaCha20 variant. Use SupportsMultiUser for user capability.
func IsSS2022(method string) bool { return SS2022KeyLen(method) > 0 }

// ValidSS2022Key reports whether key is a valid standard-base64 key of the
// byte length required by a Shadowsocks 2022 method. Returns true for
// non-SS2022 methods.
func ValidSS2022Key(method, key string) bool {
	n := SS2022KeyLen(method)
	if n == 0 {
		return true
	}
	if key == "" {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(key)
	return err == nil && len(decoded) == n
}

// DeriveSSUserKey deterministically derives a user's SS2022 password (base64 of
// the method's key length) from the user's proxy password. The same derivation
// is used for both the server config and the client subscription so they match.
func DeriveSSUserKey(userPassword, method string) string {
	n := SS2022KeyLen(method)
	if n == 0 {
		return userPassword
	}
	sum := sha256.Sum256([]byte("singbox-panel-ss2022:" + userPassword))
	return base64.StdEncoding.EncodeToString(sum[:n])
}

// transportForClient builds the transport clause shared between inbound and
// client outbound. Returns nil when tcp (no transport).
func (t TransportSettings) normalized() *TransportSettings {
	if t.Type == "" || strings.EqualFold(t.Type, "tcp") {
		return nil
	}
	return &t
}

var validShadowsocksMethods = map[string]bool{
	"2022-blake3-aes-128-gcm":       true,
	"2022-blake3-aes-256-gcm":       true,
	"2022-blake3-chacha20-poly1305": true,
	"none":                          true,
	"aes-128-gcm":                   true,
	"aes-192-gcm":                   true,
	"aes-256-gcm":                   true,
	"chacha20-ietf-poly1305":        true,
	"xchacha20-ietf-poly1305":       true,
	"aes-128-ctr":                   true,
	"aes-192-ctr":                   true,
	"aes-256-ctr":                   true,
	"aes-128-cfb":                   true,
	"aes-192-cfb":                   true,
	"aes-256-cfb":                   true,
	"rc4-md5":                       true,
	"chacha20-ietf":                 true,
	"xchacha20":                     true,
	"aes-128-ccm":                   true,
	"aes-192-ccm":                   true,
	"aes-256-ccm":                   true,
	"aes-128-ocb":                   true,
	"aes-192-ocb":                   true,
	"aes-256-ocb":                   true,
}

var validUTLSFingerprints = map[string]bool{
	"":           true,
	"chrome":     true,
	"firefox":    true,
	"safari":     true,
	"ios":        true,
	"android":    true,
	"edge":       true,
	"360":        true,
	"qq":         true,
	"random":     true,
	"randomized": true,
}

func (s InboundSettings) validateProtocol(typ string, allowExtendedTransport bool) error {
	switch typ {
	case "shadowsocks":
		if s.Method == "" {
			return fmt.Errorf("shadowsocks: method is required")
		}
		if !validShadowsocksMethods[s.Method] {
			return fmt.Errorf("shadowsocks: unsupported method %q", s.Method)
		}
		if plugin, _ := ShadowsocksPluginFields(s.SSPlugin); plugin != "" && plugin != "obfs-local" && plugin != "v2ray-plugin" {
			return fmt.Errorf("shadowsocks: unsupported plugin %q", plugin)
		}
	case "vmess":
		switch s.VMessSecurityValue() {
		case "auto", "none", "zero", "aes-128-gcm", "chacha20-poly1305", "aes-128-cfb":
		default:
			return fmt.Errorf("vmess: unsupported security %q", s.VMessSecurity)
		}
		if s.VMessAlterID < 0 {
			return fmt.Errorf("vmess: alterId must be 0 or greater")
		}
	case "hysteria2", "tuic", "trojan", "naive", "hysteria", "anytls":
		if !s.TLS.tlsEnabled() {
			return fmt.Errorf("%s: TLS is required", typ)
		}
	case "shadowtls":
		if s.ShadowTLSHandshake == "" {
			return fmt.Errorf("shadowtls: handshake server is required")
		}
	case "snell":
		if s.SnellVersion != 5 && s.SnellVersion != 6 {
			return fmt.Errorf("snell: version must be 5 or 6")
		}
		if s.SnellPSK == "" {
			return fmt.Errorf("snell: psk is required")
		}
		if s.SnellVersion == 5 {
			if s.SnellObfsMode != "" && s.SnellObfsMode != "none" && s.SnellObfsMode != "http" && s.SnellObfsMode != "tls" {
				return fmt.Errorf("snell: unsupported v5 obfs_mode %q", s.SnellObfsMode)
			}
			if s.SnellMode != "" && s.SnellMode != "default" {
				return fmt.Errorf("snell: mode is only supported by version 6")
			}
		} else {
			if s.SnellObfsMode != "" && s.SnellObfsMode != "none" {
				return fmt.Errorf("snell: obfs_mode is only supported by version 5")
			}
			if len(s.SnellPSK) < 12 || len(s.SnellPSK) > 255 {
				return fmt.Errorf("snell: v6 PSK length must be 12-255 bytes")
			}
		}
		if s.SnellVersion == 6 && s.SnellMode != "" && s.SnellMode != "default" &&
			s.SnellMode != "unshaped" && s.SnellMode != "unsafe-raw" {
			return fmt.Errorf("snell: unsupported v6 mode %q", s.SnellMode)
		}
	}
	if typ == "hysteria2" && s.ObfsType != "" && s.ObfsType != "salamander" && s.ObfsType != "gecko" {
		return fmt.Errorf("hysteria2: unsupported obfs type %q", s.ObfsType)
	}
	if typ == "hysteria2" && s.ObfsType == "gecko" && s.ObfsPassword == "" {
		return fmt.Errorf("hysteria2: gecko obfs password is required")
	}
	if typ == "hysteria2" && s.ObfsType == "gecko" && (s.GeckoMinPacketSize < 0 || s.GeckoMaxPacketSize < 0 || (s.GeckoMinPacketSize > 0 && s.GeckoMinPacketSize < 512) || (s.GeckoMaxPacketSize > 0 && s.GeckoMaxPacketSize < 512)) {
		return fmt.Errorf("hysteria2: gecko packet sizes must be at least 512")
	}
	if typ == "hysteria2" && s.ObfsType == "gecko" && s.GeckoMinPacketSize > 0 && s.GeckoMaxPacketSize > 0 && s.GeckoMinPacketSize > s.GeckoMaxPacketSize {
		return fmt.Errorf("hysteria2: gecko min packet size must not exceed max packet size")
	}
	if s.Transport.MaxEarlyData < 0 {
		return fmt.Errorf("transport: max_early_data must be 0 or greater")
	}
	switch s.PacketEncoding {
	case "", "none", "xudp", "packetaddr":
	default:
		return fmt.Errorf("%s: unsupported packet_encoding %q", typ, s.PacketEncoding)
	}
	if !validUTLSFingerprints[strings.ToLower(strings.TrimSpace(s.TLS.Fingerprint))] {
		return fmt.Errorf("%s: unsupported uTLS fingerprint %q", typ, s.TLS.Fingerprint)
	}
	if typ == "hysteria2" && s.IgnoreClientBandwidth && (s.UpMbps > 0 || s.DownMbps > 0) {
		return fmt.Errorf("hysteria2: ignore_client_bandwidth conflicts with up_mbps/down_mbps")
	}
	if typ == "tuic" {
		switch s.CongestionControl {
		case "", "cubic", "new_reno", "bbr":
		default:
			return fmt.Errorf("tuic: unsupported congestion_control %q", s.CongestionControl)
		}
		for name, value := range map[string]string{
			"auth_timeout": s.TUICAuthTimeoutValue(),
			"heartbeat":    s.TUICHeartbeatValue(),
		} {
			d, err := time.ParseDuration(value)
			if err != nil || d <= 0 {
				return fmt.Errorf("tuic: %s must be a positive duration", name)
			}
		}
	}
	if typ == "trojan" && s.TrojanFallback != nil {
		if strings.TrimSpace(s.TrojanFallback.Server) == "" {
			return fmt.Errorf("trojan: fallback server is required")
		}
		if s.TrojanFallback.ServerPort < 1 || s.TrojanFallback.ServerPort > 65535 {
			return fmt.Errorf("trojan: fallback server_port must be between 1 and 65535")
		}
	}
	if tr := strings.ToLower(s.Transport.Type); tr != "" && tr != "tcp" && tr != "ws" && tr != "httpupgrade" {
		if !allowExtendedTransport || (tr != "grpc" && tr != "http" && tr != "quic") {
			return fmt.Errorf("unsupported transport %q", s.Transport.Type)
		}
	}
	// A v2ray transport only exists on vless/vmess/trojan.
	// Attaching it to any other type makes `sing-box check` reject the config
	// with an unknown-field error, so guard it here rather than only in the UI.
	if tr := strings.ToLower(s.Transport.Type); tr != "" && tr != "tcp" {
		switch typ {
		case "vless", "vmess", "trojan":
		default:
			return fmt.Errorf("%s: %s transport is only supported on vless/vmess/trojan", typ, s.Transport.Type)
		}
	}
	// VLESS flow=xtls-rprx-vision requires a real TLS/REALITY connection over
	// raw TCP; with plain TCP or a v2ray transport (ws/grpc/httpupgrade/etc.)
	// sing-box rejects or aborts at runtime.
	if typ == "vless" && s.Flow != "" {
		if s.Flow != "xtls-rprx-vision" {
			return fmt.Errorf("vless: unsupported flow %q", s.Flow)
		}
		if !s.TLS.tlsEnabled() {
			return fmt.Errorf("vless: flow %q requires TLS or REALITY", s.Flow)
		}
		if s.Transport.normalized() != nil {
			return fmt.Errorf("vless: flow %q is only supported over raw TCP transport", s.Flow)
		}
	}
	return nil
}

func (t TLSSettings) validateInbound() error {
	if !t.tlsEnabled() {
		return nil
	}
	hasInlineCert := strings.TrimSpace(t.Certificate) != "" || strings.TrimSpace(t.Key) != ""
	hasPathCert := strings.TrimSpace(t.CertificatePath) != "" || strings.TrimSpace(t.KeyPath) != ""
	modes := 0
	for _, enabled := range []bool{t.Reality.Enabled, t.ACMEDomain != "", hasInlineCert, hasPathCert} {
		if enabled {
			modes++
		}
	}
	if modes > 1 {
		return fmt.Errorf("TLS: choose exactly one of certificate, certificate path, ACME, or REALITY")
	}
	if t.Reality.Enabled {
		if strings.TrimSpace(t.Reality.HandshakeServer) == "" {
			return fmt.Errorf("TLS REALITY: handshake server is required")
		}
		if t.Reality.HandshakeServerPort < 0 || t.Reality.HandshakeServerPort > 65535 {
			return fmt.Errorf("TLS REALITY: handshake server port must be between 1 and 65535")
		}
		if strings.TrimSpace(t.Reality.PrivateKey) == "" {
			return fmt.Errorf("TLS REALITY: private key is required")
		}
		return nil
	}
	if t.ACMEDomain != "" {
		return nil
	}
	if hasInlineCert {
		if strings.TrimSpace(t.Certificate) == "" || strings.TrimSpace(t.Key) == "" {
			return fmt.Errorf("TLS: inline certificate and key must both be set")
		}
		return nil
	}
	if hasPathCert {
		if strings.TrimSpace(t.CertificatePath) == "" || strings.TrimSpace(t.KeyPath) == "" {
			return fmt.Errorf("TLS: certificate_path and key_path must both be set")
		}
		return nil
	}
	return fmt.Errorf("TLS: certificate, certificate path, ACME, or REALITY configuration is required")
}

// Validate rejects invalid server-side settings before they reach the agent's
// `sing-box check`. Client outbounds use ValidateClientOutbound because their
// TLS object does not carry server certificate material.
func (s InboundSettings) Validate(typ string) error {
	if err := s.validateListen(); err != nil {
		return err
	}
	if s.ClientPort < 0 || s.ClientPort > 65535 {
		return fmt.Errorf("连接端口必须在 1-65535 之间")
	}
	if typ == "tun" && s.ClientPort != 0 {
		return fmt.Errorf("tun 入站不支持设置连接端口")
	}
	if err := s.ValidateMultiUser(typ); err != nil {
		return err
	}
	if err := s.validateProtocol(typ, true); err != nil {
		return err
	}
	if typ == "shadowsocks" && IsSS2022(s.Method) && !ValidSS2022Key(s.Method, s.SSServerPSK) {
		return fmt.Errorf("shadowsocks: %s 要求 %d 字节的 Base64 密钥（请留空自动生成或点击“随机”）", s.Method, SS2022KeyLen(s.Method))
	}
	// The panel requires paired credentials for its own SOCKS listeners.
	// External SOCKS outbounds retain the provider's independently optional
	// username/password fields instead of inheriting this server-side rule.
	if typ == "socks" {
		if s.MultiUser && (s.Username == "" || s.Password == "") {
			return fmt.Errorf("socks: legacy multi-user settings must be migrated to shared credentials")
		}
		if (s.Username == "") != (s.Password == "") {
			return fmt.Errorf("socks: username and password must both be set or both be empty")
		}
	}
	if value := s.TLS.Reality.MaxTimeDifference; s.TLS.Reality.Enabled && value != "" {
		if duration, err := time.ParseDuration(value); err != nil || duration < 0 {
			return fmt.Errorf("REALITY 时间差限制必须为非负时长，例如 1m")
		}
	}
	if len(s.Raw) > 0 {
		if rawType, ok := s.Raw["type"].(string); ok && rawType != "" && rawType != typ {
			return fmt.Errorf("原始配置中的协议类型 %q 与入站类型 %q 不一致", rawType, typ)
		}
		rawDoc := deepCloneMap(s.Raw)
		rawDoc["type"] = typ
		in := InboundInput{Type: typ, Settings: s}
		cleanStaleRawInboundUsers(rawDoc, in)
		cleanStaleRawInboundProtocolFields(rawDoc, in)
		var overlayTLS map[string]any
		if tls := buildTLS(s.TLS); tls != nil {
			if b, err := json.Marshal(tls); err == nil {
				_ = json.Unmarshal(b, &overlayTLS)
			}
		}
		cleanStaleRawInboundTLS(rawDoc, s.TLS, map[string]any{"tls": overlayTLS})
		cleanStaleRawInboundTransport(rawDoc, s.Transport)
		if err := ValidateJSONAgainstSchema(InboundSchema(), rawDoc); err != nil {
			return err
		}
	}
	return s.TLS.validateInbound()
}

// SyncFromRaw refreshes typed InboundSettings fields from s.Raw while
// preserving panel-only metadata (SelfSigned, Insecure, PublicKey, Guard, MultiUser).
func (s *InboundSettings) SyncFromRaw(typ string) {
	if len(s.Raw) == 0 {
		return
	}
	m := s.Raw
	if listen := mStr(m, "listen"); listen != "" && listen != s.ListenAddress() {
		s.Listen = listen
		s.IPv6Only = specificIPv6(s.Listen)
	}
	if tlsMap := mMap(m, "tls"); tlsMap != nil {
		parsedTLS := parseTLS(tlsMap)
		if parsedTLS.Fingerprint == "" {
			parsedTLS.Fingerprint = s.TLS.Fingerprint
		}
		if !parsedTLS.Insecure {
			parsedTLS.Insecure = s.TLS.Insecure
		}
		if !parsedTLS.Reality.Enabled && parsedTLS.ACMEDomain == "" && parsedTLS.CertificatePath == "" {
			parsedTLS.SelfSigned = s.TLS.SelfSigned
		}
		if parsedTLS.Reality.PublicKey == "" {
			parsedTLS.Reality.PublicKey = s.TLS.Reality.PublicKey
		}
		s.TLS = parsedTLS
	} else if _, explicitNoTLS := m["tls"]; explicitNoTLS {
		s.TLS = TLSSettings{Fingerprint: s.TLS.Fingerprint}
	}
	if trMap := mMap(m, "transport"); trMap != nil {
		s.Transport = parseTransport(trMap)
	} else if hasMapKey(m, "transport") || hasMapKey(m, "type") {
		s.Transport = TransportSettings{}
	}
	switch typ {
	case "vless":
		if flow := mStr(m, "flow"); flow != "" || hasMapKey(m, "flow") {
			s.Flow = flow
		}
		if pe := mStr(m, "packet_encoding"); pe != "" || hasMapKey(m, "packet_encoding") {
			if pe == "" {
				s.PacketEncoding = "none"
			} else {
				s.PacketEncoding = pe
			}
		}
	case "shadowsocks":
		if method := mStr(m, "method"); method != "" {
			s.Method = method
		}
		if pw := mStr(m, "password"); pw != "" {
			s.SSServerPSK = pw
		}
	case "hysteria2":
		if hasMapKey(m, "up_mbps") {
			s.UpMbps = mInt(m, "up_mbps")
		}
		if hasMapKey(m, "down_mbps") {
			s.DownMbps = mInt(m, "down_mbps")
		}
		if hasMapKey(m, "ignore_client_bandwidth") {
			s.IgnoreClientBandwidth = mBool(m, "ignore_client_bandwidth")
		}
		if obfs := mMap(m, "obfs"); obfs != nil {
			s.ObfsType = mStr(obfs, "type")
			s.ObfsPassword = mStr(obfs, "password")
			s.GeckoMinPacketSize = mInt(obfs, "min_packet_size")
			s.GeckoMaxPacketSize = mInt(obfs, "max_packet_size")
		} else if hasMapKey(m, "obfs") || hasMapKey(m, "type") {
			s.ObfsType = ""
			s.ObfsPassword = ""
			s.GeckoMinPacketSize = 0
			s.GeckoMaxPacketSize = 0
		}
	case "tuic":
		if cc := mStr(m, "congestion_control"); cc != "" {
			s.CongestionControl = cc
		}
		if at := mStr(m, "auth_timeout"); at != "" {
			s.AuthTimeout = at
		}
		if hasMapKey(m, "zero_rtt_handshake") {
			s.ZeroRTTHandshake = mBool(m, "zero_rtt_handshake")
		}
		if hb := mStr(m, "heartbeat"); hb != "" {
			s.Heartbeat = hb
		}
		if hasMapKey(m, "udp_relay_mode") {
			s.TUICUDPRelayMode = mStr(m, "udp_relay_mode")
		}
	case "snell":
		if hasMapKey(m, "version") {
			s.SnellVersion = mInt(m, "version")
		}
		if psk := mStr(m, "psk"); psk != "" {
			s.SnellPSK = psk
		}
		if hasMapKey(m, "obfs_mode") {
			s.SnellObfsMode = mStr(m, "obfs_mode")
		}
		if hasMapKey(m, "mode") {
			s.SnellMode = mStr(m, "mode")
		}
	case "trojan":
		if fb := mMap(m, "fallback"); fb != nil {
			s.TrojanFallback = &FallbackSettings{Server: mStr(fb, "server"), ServerPort: mInt(fb, "server_port")}
		} else if hasMapKey(m, "fallback") || hasMapKey(m, "type") {
			s.TrojanFallback = nil
		}
	}
}

func hasMapKey(m map[string]any, key string) bool {
	_, ok := m[key]
	return ok
}

func deepCloneValue(val any) any {
	switch v := val.(type) {
	case map[string]any:
		return deepCloneMap(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = deepCloneValue(item)
		}
		return out
	default:
		return v
	}
}

func deepCloneMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = deepCloneValue(v)
	}
	return out
}

// deepMergeMaps overlays src onto dst recursively. Nested maps merge key-by-key
// so extra/complex fields in dst survive while src values remain authoritative.
func deepMergeMaps(dst, src map[string]any) map[string]any {
	if dst == nil {
		dst = make(map[string]any, len(src))
	}
	for k, sv := range src {
		if sm, ok := sv.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				dst[k] = deepMergeMaps(dm, sm)
				continue
			}
		}
		dst[k] = deepCloneValue(sv)
	}
	return dst
}
