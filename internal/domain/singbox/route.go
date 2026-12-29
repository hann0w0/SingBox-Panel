package singbox

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"time"
)

// OutboundInput describes one outbound (a landing/forward target or direct).
type OutboundInput struct {
	Tag  string
	Type string // direct | vless | vmess | trojan | shadowsocks | hysteria2 | tuic | anytls | snell | socks

	// Proxy-type fields (reuses the client-outbound builder).
	Server     string
	ServerPort int
	Username   string
	UUID       string
	Password   string
	Settings   InboundSettings // method/flow/tls/transport/etc.
}

// RuleInput describes one route rule: match conditions → an outbound (or reject).
// The match fields carry json tags so a stored rule's Match blob unmarshals
// straight into this struct; Outbound is set separately from its own column.
type RuleInput struct {
	Action                   string         `json:"action,omitempty"`
	Method                   string         `json:"method,omitempty"`
	AuthUser                 []string       `json:"auth_user,omitempty"`
	Inbound                  []string       `json:"inbound,omitempty"` // match by which inbound received the traffic
	Domain                   []string       `json:"domain,omitempty"`
	DomainSuffix             []string       `json:"domain_suffix,omitempty"`
	DomainKeyword            []string       `json:"domain_keyword,omitempty"`
	IPCIDR                   []string       `json:"ip_cidr,omitempty"`
	SourceIPCIDR             []string       `json:"source_ip_cidr,omitempty"`
	Port                     []int          `json:"port,omitempty"`
	Protocol                 []string       `json:"protocol,omitempty"`
	Sniffer                  []string       `json:"sniffer,omitempty"`
	Network                  []string       `json:"network,omitempty"`  // tcp | udp | icmp
	RuleSet                  []string       `json:"rule_set,omitempty"` // referenced rule-set tags
	RuleSetIPCIDRMatchSource bool           `json:"rule_set_ip_cidr_match_source,omitempty"`
	Outbound                 string         `json:"-"` // target tag; "block"/"reject" => reject
	Extra                    map[string]any `json:"-"` // arbitrary sing-box rule fields preserved losslessly
}

var knownRuleJSONKeys = map[string]bool{
	"action": true, "method": true, "auth_user": true, "inbound": true,
	"domain": true, "domain_suffix": true, "domain_keyword": true,
	"ip_cidr": true, "source_ip_cidr": true, "port": true, "protocol": true,
	"sniffer": true, "network": true, "rule_set": true,
	"rule_set_ip_cidr_match_source": true, "outbound": true,
}

type ruleInputAlias RuleInput

func unmarshalListableStrings(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		if single == "" {
			return nil, nil
		}
		return []string{single}, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func unmarshalListableInts(raw json.RawMessage) ([]int, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var single int
	if err := json.Unmarshal(raw, &single); err == nil {
		return []int{single}, nil
	}
	var list []int
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	return list, nil
}

// UnmarshalJSON decodes known typed fields while preserving any additional
// sing-box route rule fields (such as domain_regex, process_name, invert) in Extra.
// Native sing-box configs accept single scalar values for all Listable rule
// match fields (e.g. "network": "tcp", "domain": "a.com", "port": 443); both
// scalar and slice forms are accepted.
func (r *RuleInput) UnmarshalJSON(data []byte) error {
	type ruleInputWire struct {
		ruleInputAlias
		AuthUser      json.RawMessage `json:"auth_user,omitempty"`
		Inbound       json.RawMessage `json:"inbound,omitempty"`
		Domain        json.RawMessage `json:"domain,omitempty"`
		DomainSuffix  json.RawMessage `json:"domain_suffix,omitempty"`
		DomainKeyword json.RawMessage `json:"domain_keyword,omitempty"`
		IPCIDR        json.RawMessage `json:"ip_cidr,omitempty"`
		SourceIPCIDR  json.RawMessage `json:"source_ip_cidr,omitempty"`
		Port          json.RawMessage `json:"port,omitempty"`
		Protocol      json.RawMessage `json:"protocol,omitempty"`
		Sniffer       json.RawMessage `json:"sniffer,omitempty"`
		Network       json.RawMessage `json:"network,omitempty"`
		RuleSet       json.RawMessage `json:"rule_set,omitempty"`
	}
	var wire ruleInputWire
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*r = RuleInput(wire.ruleInputAlias)
	var err error
	if r.AuthUser, err = unmarshalListableStrings(wire.AuthUser); err != nil {
		return err
	}
	if r.Inbound, err = unmarshalListableStrings(wire.Inbound); err != nil {
		return err
	}
	if r.Domain, err = unmarshalListableStrings(wire.Domain); err != nil {
		return err
	}
	if r.DomainSuffix, err = unmarshalListableStrings(wire.DomainSuffix); err != nil {
		return err
	}
	if r.DomainKeyword, err = unmarshalListableStrings(wire.DomainKeyword); err != nil {
		return err
	}
	if r.IPCIDR, err = unmarshalListableStrings(wire.IPCIDR); err != nil {
		return err
	}
	if r.SourceIPCIDR, err = unmarshalListableStrings(wire.SourceIPCIDR); err != nil {
		return err
	}
	if r.Port, err = unmarshalListableInts(wire.Port); err != nil {
		return err
	}
	if r.Protocol, err = unmarshalListableStrings(wire.Protocol); err != nil {
		return err
	}
	if r.Sniffer, err = unmarshalListableStrings(wire.Sniffer); err != nil {
		return err
	}
	if r.Network, err = unmarshalListableStrings(wire.Network); err != nil {
		return err
	}
	if r.RuleSet, err = unmarshalListableStrings(wire.RuleSet); err != nil {
		return err
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	var extra map[string]any
	for key, val := range raw {
		if knownRuleJSONKeys[key] {
			continue
		}
		if extra == nil {
			extra = make(map[string]any)
		}
		extra[key] = val
	}
	r.Extra = extra
	return nil
}

// MarshalJSON encodes typed fields together with any preserved Extra keys.
func (r RuleInput) MarshalJSON() ([]byte, error) {
	encoded, err := json.Marshal(ruleInputAlias(r))
	if err != nil {
		return nil, err
	}
	if len(r.Extra) == 0 {
		return encoded, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(encoded, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		obj = make(map[string]any, len(r.Extra))
	}
	for key, val := range r.Extra {
		if knownRuleJSONKeys[key] {
			continue
		}
		if _, taken := obj[key]; !taken {
			obj[key] = val
		}
	}
	return json.Marshal(obj)
}

// RuleSetInput describes a local or remote rule-set used by route rules.
type RuleSetInput struct {
	Tag            string
	Type           string // local | remote
	URL            string
	Path           string
	Format         string // binary | source
	DownloadDetour string
	UpdateInterval string
}

// buildOutbound renders one outbound object.
func buildOutbound(o OutboundInput) (json.RawMessage, error) {
	if o.Type == "" || o.Type == "direct" {
		return json.Marshal(map[string]any{"type": "direct", "tag": o.Tag})
	}
	var renderedRaw json.RawMessage
	var err error
	switch o.Type {
	case "shadowsocks":
		pw := o.Password
		if pw == "" {
			pw = o.Settings.SSServerPSK
		}
		m := map[string]any{
			"type": "shadowsocks", "tag": o.Tag,
			"server": o.Server, "server_port": o.ServerPort,
			"method": o.Settings.Method, "password": pw,
		}
		if plugin, opts := ShadowsocksPluginFields(o.Settings.SSPlugin); plugin != "" {
			m["plugin"] = plugin
			if opts != "" {
				m["plugin_opts"] = opts
			}
		}
		renderedRaw, err = json.Marshal(m)
	case "socks":
		m := map[string]any{
			"type": "socks", "tag": o.Tag,
			"server": o.Server, "server_port": o.ServerPort,
		}
		user := o.Username
		if user == "" {
			user = o.Settings.Username
		}
		if user != "" {
			m["username"] = user
		}
		pw := o.Password
		if pw == "" {
			pw = o.Settings.Password
		}
		if pw != "" {
			m["password"] = pw
		}
		renderedRaw, err = json.Marshal(m)
	default:
		settings := o.Settings
		if settings.Username == "" && o.Username != "" {
			settings.Username = o.Username
		}
		renderedRaw, err = BuildClientOutbound(ClientNode{
			Name:       o.Tag,
			Server:     o.Server,
			ServerPort: o.ServerPort,
			Type:       o.Type,
			Settings:   settings,
			User:       ProxyUser{UUID: o.UUID, Password: o.Password},
		})
	}
	if err != nil || len(o.Settings.Raw) == 0 {
		return renderedRaw, err
	}
	var rendered map[string]any
	if err := json.Unmarshal(renderedRaw, &rendered); err != nil {
		return nil, err
	}
	base := deepCloneMap(o.Settings.Raw)
	cleanStaleRawOutbound(base, o, rendered)
	merged := deepMergeMaps(base, rendered)
	if _, hasPE := o.Settings.Raw["packet_encoding"]; !hasPE && o.Settings.PacketEncoding == "" {
		delete(merged, "packet_encoding")
	}
	if o.Type == "tuic" && o.Settings.TUICUDPRelayMode == "" {
		if rawMode, ok := o.Settings.Raw["udp_relay_mode"].(string); ok {
			if strings.TrimSpace(rawMode) != "" {
				merged["udp_relay_mode"] = strings.TrimSpace(rawMode)
			} else {
				delete(merged, "udp_relay_mode")
			}
		}
	}
	return json.Marshal(merged)
}

func cleanStaleRawOutbound(base map[string]any, o OutboundInput, rendered map[string]any) {
	// Clean stale TLS fields before merging rendered TLS on top.
	if !o.Settings.TLS.tlsEnabled() {
		delete(base, "tls")
	} else if tlsMap, ok := base["tls"].(map[string]any); ok {
		renderedTLS, _ := rendered["tls"].(map[string]any)
		if !o.Settings.TLS.ClientInsecure() {
			delete(tlsMap, "insecure")
		}
		if mStr(renderedTLS, "server_name") == "" {
			delete(tlsMap, "server_name")
		}
		if len(o.Settings.TLS.ALPN) == 0 {
			delete(tlsMap, "alpn")
		}
		if !o.Settings.TLS.Reality.Enabled {
			delete(tlsMap, "reality")
		} else if rm, ok := tlsMap["reality"].(map[string]any); ok && len(o.Settings.TLS.Reality.ShortID) == 0 {
			delete(rm, "short_id")
		}
		if _, hasUTLS := renderedTLS["utls"]; !hasUTLS {
			delete(tlsMap, "utls")
		}
	}
	// Clean stale transport fields before merging rendered transport on top.
	cleanStaleRawInboundTransport(base, o.Settings.Transport)
	// Clean stale protocol-specific fields.
	switch o.Type {
	case "vless":
		if o.Settings.Flow == "" {
			delete(base, "flow")
		}
	case "shadowsocks":
		plugin, opts := ShadowsocksPluginFields(o.Settings.SSPlugin)
		if plugin == "" {
			delete(base, "plugin")
			delete(base, "plugin_opts")
		} else if opts == "" {
			delete(base, "plugin_opts")
		}
	case "socks", "http":
		user := o.Username
		if user == "" {
			user = o.Settings.Username
		}
		pw := o.Password
		if pw == "" {
			pw = o.Settings.Password
		}
		if user == "" {
			delete(base, "username")
		}
		if pw == "" {
			delete(base, "password")
		}
		if o.Type == "http" {
			if o.Settings.HTTPPath == "" {
				delete(base, "path")
			}
			if len(o.Settings.HTTPHeaders) == 0 {
				delete(base, "headers")
			}
		}
	case "hysteria2":
		if o.Settings.UpMbps <= 0 {
			delete(base, "up_mbps")
		}
		if o.Settings.DownMbps <= 0 {
			delete(base, "down_mbps")
		}
		if buildHysteria2Obfs(o.Settings) == nil {
			delete(base, "obfs")
		} else if obfsMap, ok := base["obfs"].(map[string]any); ok {
			if o.Settings.ObfsType != "gecko" || o.Settings.GeckoMinPacketSize <= 0 {
				delete(obfsMap, "min_packet_size")
			}
			if o.Settings.ObfsType != "gecko" || o.Settings.GeckoMaxPacketSize <= 0 {
				delete(obfsMap, "max_packet_size")
			}
		}
	case "snell":
		if o.Settings.SnellVersion != 4 || o.Settings.SnellObfsMode == "" || o.Settings.SnellObfsMode == "none" {
			delete(base, "obfs_mode")
			delete(base, "obfs_host")
		} else if o.Settings.SnellObfsHost == "" {
			delete(base, "obfs_host")
		}
		if o.Settings.SnellVersion != 6 || o.Settings.SnellMode == "" || o.Settings.SnellMode == "default" {
			delete(base, "mode")
		}
		if !o.Settings.SnellReuse {
			delete(base, "reuse")
		}
		if o.Settings.SnellNetwork == "" {
			delete(base, "network")
		}
	}
}

// ruleNeedsSniff reports whether a rule matches on a sniffed domain or protocol.
func ruleNeedsSniff(r RuleInput) bool {
	if routeRuleAction(r) == "hijack-dns" {
		return true
	}
	if len(r.Domain) > 0 || len(r.DomainSuffix) > 0 || len(r.DomainKeyword) > 0 || len(r.Protocol) > 0 {
		return true
	}
	return len(mStrSlice(r.Extra, "domain_regex")) > 0 || len(mStrSlice(r.Extra, "client")) > 0
}

// HasRuleMatch reports whether any condition field is populated. Shared by the
// API validator and config checks so conditions carried in Extra (ip_is_private,
// process_name, wifi_ssid, ...) are not mistaken for an empty rule.
func HasRuleMatch(r RuleInput) bool {
	if len(r.AuthUser) > 0 || len(r.Inbound) > 0 || len(r.Domain) > 0 ||
		len(r.DomainSuffix) > 0 || len(r.DomainKeyword) > 0 || len(r.IPCIDR) > 0 ||
		len(r.SourceIPCIDR) > 0 || len(r.Port) > 0 || len(r.Protocol) > 0 ||
		len(r.Network) > 0 || len(r.RuleSet) > 0 {
		return true
	}
	for key, val := range r.Extra {
		if isRuleActionOptionKey(key) || isEmptyRuleExtraValue(val) {
			continue
		}
		return true
	}
	return false
}

func isEmptyRuleExtraValue(val any) bool {
	if val == nil || val == false {
		return true
	}
	if s, ok := val.(string); ok {
		return strings.TrimSpace(s) == ""
	}
	rv := reflect.ValueOf(val)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map:
		return rv.Len() == 0
	}
	return false
}

// isRuleActionOptionKey lists rule keys that configure an action rather than
// match traffic.
func isRuleActionOptionKey(key string) bool {
	switch key {
	case "strategy", "server", "timeout", "override_address", "override_port",
		"disable_cache", "disable_optimistic_cache", "rewrite_ttl", "client_subnet",
		"udp_disable_domain_unmapping", "udp_connect", "udp_timeout",
		"network_strategy", "fallback_network_type", "fallback_delay",
		"tls_fragment", "tls_fragment_fallback_delay", "tls_record_fragment",
		"tls_spoof", "tls_spoof_method", "invert", "no_drop",
		"rule_set_ip_cidr_accept_empty":
		return true
	}
	return false
}

// allowedRuleActionOptionActions returns the actions that accept an action
// option key in sing-box, or nil if the key is not restricted to specific actions.
func allowedRuleActionOptionActions(key string) []string {
	switch key {
	case "no_drop":
		return []string{"reject"}
	case "timeout":
		return []string{"sniff", "resolve"}
	case "server", "strategy", "disable_cache", "disable_optimistic_cache", "rewrite_ttl", "client_subnet":
		return []string{"resolve"}
	case "override_address", "override_port",
		"udp_disable_domain_unmapping", "udp_connect", "udp_timeout",
		"network_strategy", "fallback_network_type", "fallback_delay",
		"tls_fragment", "tls_fragment_fallback_delay", "tls_record_fragment",
		"tls_spoof", "tls_spoof_method":
		return []string{"route", "route-options"}
	}
	return nil
}

func ruleActionOptionAllowed(action, key string) bool {
	allowed := allowedRuleActionOptionActions(key)
	if len(allowed) == 0 {
		return true
	}
	for _, a := range allowed {
		if a == action {
			return true
		}
	}
	return false
}

// ValidateRuleActionFields checks that action-specific options in Extra match
// the rule's action and that duration / subnet fields are valid for sing-box.
func ValidateRuleActionFields(r RuleInput) error {
	act := routeRuleAction(r)
	for key, val := range r.Extra {
		if isEmptyRuleExtraValue(val) {
			continue
		}
		if !ruleActionOptionAllowed(act, key) {
			allowed := allowedRuleActionOptionActions(key)
			return fmt.Errorf("参数 %s 仅支持用于 %s 动作", key, strings.Join(allowed, " / "))
		}
		switch key {
		case "timeout", "udp_timeout", "fallback_delay", "tls_fragment_fallback_delay":
			text, ok := val.(string)
			if !ok {
				return fmt.Errorf("%s 必须是时长字符串", key)
			}
			trimmed := strings.TrimSpace(text)
			if trimmed == "" {
				continue
			}
			d, err := time.ParseDuration(trimmed)
			if err != nil {
				return fmt.Errorf("%s 时长格式无效，例如 300ms", key)
			}
			if d <= 0 {
				return fmt.Errorf("%s 时长必须大于 0", key)
			}
		case "client_subnet":
			text, ok := val.(string)
			if !ok {
				return fmt.Errorf("client_subnet 必须是 IP 或 CIDR 字符串")
			}
			trimmed := strings.TrimSpace(text)
			if trimmed == "" {
				continue
			}
			if _, err := netip.ParsePrefix(trimmed); err != nil {
				if _, addrErr := netip.ParseAddr(trimmed); addrErr != nil {
					return fmt.Errorf("client_subnet 必须是合法的 IP 或 CIDR，例如 1.1.1.0/24")
				}
			}
		}
	}
	return nil
}

func routeRuleAction(r RuleInput) string {
	if r.Action != "" {
		return r.Action
	}
	switch r.Outbound {
	case "block", "reject":
		return "reject"
	case "sniff":
		return "sniff"
	case "hijack-dns":
		return "hijack-dns"
	case "resolve":
		return "resolve"
	case "route-options":
		return "route-options"
	default:
		return "route"
	}
}

// buildRouteRule renders one route rule object.
func buildRouteRule(r RuleInput) map[string]any {
	m := deepCloneMap(r.Extra)
	if m == nil {
		m = map[string]any{}
	}
	if len(r.AuthUser) > 0 {
		m["auth_user"] = r.AuthUser
	}
	if len(r.Inbound) > 0 {
		m["inbound"] = r.Inbound
	}
	if len(r.Domain) > 0 {
		m["domain"] = r.Domain
	}
	if len(r.DomainSuffix) > 0 {
		m["domain_suffix"] = r.DomainSuffix
	}
	if len(r.DomainKeyword) > 0 {
		m["domain_keyword"] = r.DomainKeyword
	}
	if len(r.IPCIDR) > 0 {
		m["ip_cidr"] = r.IPCIDR
	}
	if len(r.SourceIPCIDR) > 0 {
		m["source_ip_cidr"] = r.SourceIPCIDR
	}
	if len(r.Port) > 0 {
		m["port"] = r.Port
	}
	if len(r.Protocol) > 0 {
		m["protocol"] = r.Protocol
	}
	if len(r.Network) > 0 {
		m["network"] = r.Network
	}
	if len(r.RuleSet) > 0 {
		m["rule_set"] = r.RuleSet
	}
	if r.RuleSetIPCIDRMatchSource {
		m["rule_set_ip_cidr_match_source"] = true
	}

	act := routeRuleAction(r)
	for key := range m {
		if !ruleActionOptionAllowed(act, key) {
			delete(m, key)
			continue
		}
		switch key {
		case "timeout", "udp_timeout", "fallback_delay", "tls_fragment_fallback_delay", "client_subnet":
			if text, ok := m[key].(string); ok {
				trimmed := strings.TrimSpace(text)
				if trimmed == "" {
					delete(m, key)
				} else {
					m[key] = trimmed
				}
			}
		}
	}
	// The panel intentionally exposes only the meaningful match fields for these
	// action rules. Dropping stale hidden fields also keeps an edited route rule
	// from carrying domain/IP/port conditions after it is changed to sniff/DNS.
	if act == "sniff" {
		for key := range m {
			if key != "inbound" && key != "auth_user" && key != "timeout" && key != "invert" && key != "sniffer" {
				delete(m, key)
			}
		}
	} else if act == "hijack-dns" {
		for key := range m {
			if key != "inbound" && key != "protocol" && key != "auth_user" && key != "invert" {
				delete(m, key)
			}
		}
	}

	if act == "sniff" {
		m["action"] = "sniff"
		if len(r.Sniffer) > 0 {
			m["sniffer"] = r.Sniffer
		} else if len(r.Protocol) > 0 {
			m["sniffer"] = r.Protocol
		}
	} else if act == "reject" {
		m["action"] = "reject"
		if r.Method != "" && r.Method != "default" {
			m["method"] = r.Method
		}
		if r.Method == "drop" {
			delete(m, "no_drop")
		}
	} else if act == "hijack-dns" {
		m["action"] = "hijack-dns"
		m["protocol"] = []string{"dns"}
	} else if act == "resolve" || act == "route-options" {
		m["action"] = act
	} else {
		m["action"] = "route"
		m["outbound"] = r.Outbound
	}
	return m
}

func buildRuleSet(rs RuleSetInput) map[string]any {
	typ := rs.Type
	if typ == "" {
		typ = "remote"
	}
	format := rs.Format
	if format == "" {
		format = "binary"
	}
	m := map[string]any{
		"type":   typ,
		"tag":    rs.Tag,
		"format": format,
	}
	if typ == "local" {
		m["path"] = rs.Path
		return m
	}
	m["url"] = rs.URL
	// Download routing is emitted by BuildServerConfig as an explicit
	// http_client: the legacy download_detour and the implicit default HTTP
	// client were deprecated in sing-box 1.14 and are fatal from 1.15 on.
	if rs.UpdateInterval != "" {
		m["update_interval"] = rs.UpdateInterval
	}
	return m
}

// Tags of the HTTP clients the panel generates for remote rule-set downloads.
const (
	HTTPClientDirectTag    = "http-direct"
	httpClientDetourPrefix = "http-via-"
)

// ruleSetHTTPClients assigns each remote rule-set an explicit top-level HTTP
// client, one per distinct download route, in first-use order.
type ruleSetHTTPClients struct {
	final      string
	directTags map[string]bool
	byTag      map[string]bool
	list       []map[string]any
}

func newRuleSetHTTPClients(final string, directTags map[string]bool) *ruleSetHTTPClients {
	return &ruleSetHTTPClients{final: final, directTags: directTags, byTag: map[string]bool{}}
}

// tagFor returns the HTTP client tag that downloads through detour. An empty
// detour keeps the pre-1.14 meaning (the default outbound, i.e. route.final).
// A direct outbound becomes a client without detour: sing-box rejects a dial
// detour to an empty direct outbound, and no detour already dials directly.
func (c *ruleSetHTTPClients) tagFor(detour string) string {
	if detour == "" {
		detour = c.final
	}
	tag := HTTPClientDirectTag
	client := map[string]any{"tag": tag}
	if detour != "" && !c.directTags[detour] {
		tag = httpClientDetourPrefix + detour
		client = map[string]any{"tag": tag, "detour": detour}
	}
	if !c.byTag[tag] {
		c.byTag[tag] = true
		c.list = append(c.list, client)
	}
	return tag
}
