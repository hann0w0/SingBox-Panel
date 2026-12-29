package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	restrictedOutboundLookupTimeout = 8 * time.Second
	maxRestrictedJSONDepth          = 128
)

var restrictedOutboundReservedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("::ffff:0:0:0/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("fec0::/10"),
}

type restrictedOutboundResolver func(context.Context, string) ([]netip.Addr, error)

func resolveRestrictedOutbound(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func preferIPv6RestrictedOutbound() bool {
	// Zero-packet UDP sockets consult only the kernel routing table.
	if conn4, err := net.Dial("udp4", "1.1.1.1:53"); err == nil {
		_ = conn4.Close()
		return false
	}
	if conn6, err := net.Dial("udp6", "[2606:4700:4700::1111]:53"); err == nil {
		_ = conn6.Close()
		return true
	}
	return false
}

func prepareRestrictedOutbounds(ctx context.Context, raw []byte, tags []string, resolve restrictedOutboundResolver) ([]byte, error) {
	return prepareRestrictedOutboundsWithPreference(ctx, raw, tags, resolve, false)
}

func prepareRestrictedOutboundsWithPreference(ctx context.Context, raw []byte, tags []string, resolve restrictedOutboundResolver, preferIPv6 bool) ([]byte, error) {
	if len(tags) == 0 {
		return raw, nil
	}
	if len(raw) > maxConfigSize {
		return nil, fmt.Errorf("restricted outbound validation: config exceeds %d-byte limit", maxConfigSize)
	}
	if err := validateNoDuplicateJSONKeys(raw); err != nil {
		return nil, fmt.Errorf("restricted outbound validation: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, restrictedOutboundLookupTimeout)
	defer cancel()
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil || root == nil {
		return nil, fmt.Errorf("restricted outbound validation requires a JSON config object")
	}
	var outbounds []json.RawMessage
	if err := json.Unmarshal(root["outbounds"], &outbounds); err != nil {
		return nil, fmt.Errorf("restricted outbound validation requires an outbound array: %w", err)
	}
	indexes := make(map[string]int, len(outbounds))
	for index, outbound := range outbounds {
		var header struct {
			Tag string `json:"tag"`
		}
		if err := json.Unmarshal(outbound, &header); err != nil {
			return nil, fmt.Errorf("restricted outbound validation: invalid outbound at index %d: %w", index, err)
		}
		if header.Tag == "" {
			continue
		}
		if _, duplicate := indexes[header.Tag]; duplicate {
			return nil, fmt.Errorf("restricted outbound validation: duplicate outbound tag %q; assign unique tags", header.Tag)
		}
		indexes[header.Tag] = index
	}
	seen := make(map[string]bool, len(tags))
	for _, tag := range tags {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("restricted outbound %q validation canceled: %w", tag, err)
		}
		if strings.TrimSpace(tag) == "" || seen[tag] {
			return nil, fmt.Errorf("restricted outbound validation: empty or duplicate restricted tag %q", tag)
		}
		seen[tag] = true
		index, found := indexes[tag]
		if !found {
			return nil, fmt.Errorf("restricted outbound %q is missing from config; regenerate the configuration", tag)
		}
		prepared, err := pinRestrictedOutbound(ctx, outbounds[index], tag, resolve, preferIPv6)
		if err != nil {
			return nil, err
		}
		outbounds[index] = prepared
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("restricted outbound validation canceled: %w", err)
	}
	root["outbounds"], _ = json.Marshal(outbounds)
	return json.Marshal(root)
}

func pinRestrictedOutbound(ctx context.Context, raw json.RawMessage, tag string, resolve restrictedOutboundResolver, preferIPv6 bool) (json.RawMessage, error) {
	var outbound map[string]json.RawMessage
	if err := json.Unmarshal(raw, &outbound); err != nil {
		return nil, fmt.Errorf("restricted outbound %q has invalid settings: %w", tag, err)
	}
	for k := range outbound {
		switch strings.ToLower(k) {
		case "detour":
			return nil, fmt.Errorf("restricted outbound %q cannot specify detour", tag)
		case "bind_interface", "inet4_bind_address", "inet6_bind_address", "routing_mark",
			"reuse_addr", "protect_path", "domain_resolver", "domain_strategy", "bind_address_no_port":
			return nil, fmt.Errorf("restricted outbound %q cannot specify host dialer option %q", tag, k)
		}
	}
	if rawTLS, ok := outbound["tls"]; ok && len(rawTLS) > 0 {
		if err := rejectRestrictedLocalPaths(rawTLS, tag); err != nil {
			return nil, err
		}
	}
	var typ, server string
	if err := json.Unmarshal(outbound["type"], &typ); err != nil {
		return nil, fmt.Errorf("restricted outbound %q requires a supported proxy type", tag)
	}
	switch typ {
	case "vless", "vmess", "trojan", "shadowsocks", "ss", "hysteria2", "tuic", "socks", "http", "anytls", "snell":
	default:
		return nil, fmt.Errorf("restricted outbound %q has unsupported type %q", tag, typ)
	}
	if err := json.Unmarshal(outbound["server"], &server); err != nil || strings.TrimSpace(server) == "" {
		return nil, fmt.Errorf("restricted outbound %q requires a server hostname or public IP", tag)
	}
	host := strings.TrimSpace(server)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if strings.ContainsAny(host, "%*/\\@# \t\r\n") {
		return nil, fmt.Errorf("restricted outbound %q has invalid server %q; use a hostname or public IP without a zone or wildcard", tag, server)
	}
	address, literalErr := netip.ParseAddr(host)
	var addresses []netip.Addr
	if literalErr == nil {
		addresses = []netip.Addr{address}
	} else {
		normalized := strings.TrimSuffix(strings.ToLower(host), ".")
		if normalized == "localhost" || strings.HasSuffix(normalized, ".localhost") {
			return nil, fmt.Errorf("restricted outbound %q server %q points to localhost; use a public proxy server", tag, server)
		}
		var err error
		addresses, err = resolve(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("restricted outbound %q: resolve server %q on this node failed; check its DNS records: %w", tag, server, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("restricted outbound %q: resolve server %q canceled: %w", tag, server, err)
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("restricted outbound %q server %q has no IP addresses; check its DNS records", tag, server)
	}
	validated := make([]netip.Addr, 0, len(addresses))
	for _, candidate := range addresses {
		if !publicRestrictedOutboundAddress(candidate) {
			return nil, fmt.Errorf("restricted outbound %q server %q resolves to unsafe address %s; every address must be public", tag, server, candidate)
		}
		validated = append(validated, candidate.Unmap())
	}
	slices.SortFunc(validated, func(left, right netip.Addr) int {
		if left.Is4() != right.Is4() {
			if preferIPv6 {
				if left.Is6() {
					return -1
				}
				return 1
			}
			if left.Is4() {
				return -1
			}
			return 1
		}
		return left.Compare(right)
	})
	outbound["server"], _ = json.Marshal(validated[0].String())
	if literalErr != nil && len(outbound["tls"]) > 0 {
		var tls map[string]json.RawMessage
		if err := json.Unmarshal(outbound["tls"], &tls); err != nil {
			return nil, fmt.Errorf("restricted outbound %q has invalid TLS settings: %w", tag, err)
		}
		var enabled bool
		if len(tls["enabled"]) > 0 {
			if err := json.Unmarshal(tls["enabled"], &enabled); err != nil {
				return nil, fmt.Errorf("restricted outbound %q has invalid TLS enabled setting: %w", tag, err)
			}
		}
		var serverName string
		if len(tls["server_name"]) > 0 {
			if err := json.Unmarshal(tls["server_name"], &serverName); err != nil {
				return nil, fmt.Errorf("restricted outbound %q has invalid TLS server_name: %w", tag, err)
			}
		}
		if enabled && serverName == "" {
			tls["server_name"], _ = json.Marshal(host)
			outbound["tls"], _ = json.Marshal(tls)
		}
	}
	if literalErr != nil && len(outbound["transport"]) > 0 {
		var transport map[string]json.RawMessage
		if err := json.Unmarshal(outbound["transport"], &transport); err != nil {
			return nil, fmt.Errorf("restricted outbound %q has invalid transport settings: %w", tag, err)
		}
		var trType string
		if len(transport["type"]) > 0 {
			_ = json.Unmarshal(transport["type"], &trType)
		}
		switch trType {
		case "ws":
			var headers map[string]any
			if len(transport["headers"]) > 0 {
				if err := json.Unmarshal(transport["headers"], &headers); err != nil {
					return nil, fmt.Errorf("restricted outbound %q has invalid transport headers: %w", tag, err)
				}
			}
			if headers == nil {
				headers = map[string]any{}
			}
			hasHost := false
			for k := range headers {
				if strings.EqualFold(k, "host") {
					hasHost = true
					break
				}
			}
			if !hasHost {
				headers["Host"] = host
				transport["headers"], _ = json.Marshal(headers)
				outbound["transport"], _ = json.Marshal(transport)
			}
		case "httpupgrade":
			var trHost string
			if len(transport["host"]) > 0 {
				_ = json.Unmarshal(transport["host"], &trHost)
			}
			if strings.TrimSpace(trHost) == "" {
				transport["host"], _ = json.Marshal(host)
				outbound["transport"], _ = json.Marshal(transport)
			}
		case "http":
			if !hasNonEmptyTransportHost(transport["host"]) {
				transport["host"], _ = json.Marshal([]string{host})
				outbound["transport"], _ = json.Marshal(transport)
			}
		}
	}
	return json.Marshal(outbound)
}

func hasNonEmptyTransportHost(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var single string
	if json.Unmarshal(raw, &single) == nil {
		return strings.TrimSpace(single) != ""
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		for _, item := range list {
			if strings.TrimSpace(item) != "" {
				return true
			}
		}
	}
	return false
}

func publicRestrictedOutboundAddress(address netip.Addr) bool {
	if !address.IsValid() || address.Zone() != "" {
		return false
	}
	address = address.Unmap()
	if address.IsUnspecified() || address.IsLoopback() || address.IsPrivate() ||
		address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() || address.IsMulticast() {
		return false
	}
	for _, prefix := range restrictedOutboundReservedPrefixes {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

// validateNoDuplicateJSONKeys recursively rejects duplicate and case-folding
// colliding object keys so Go's case-insensitive struct unmarshaling in
// sing-box cannot interpret a shadowed key differently from map-based checks.
func validateNoDuplicateJSONKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := validateJSONValueNoDuplicateKeys(dec, 0); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return errors.New("unexpected trailing JSON token")
		}
		return err
	}
	return nil
}

func validateJSONValueNoDuplicateKeys(dec *json.Decoder, depth int) error {
	if depth > maxRestrictedJSONDepth {
		return errors.New("JSON nesting depth limit exceeded")
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]string)
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyTok.(string)
			if !ok {
				return fmt.Errorf("expected JSON object key, got %T", keyTok)
			}
			folded := canonicalFoldKey(key)
			if prev, exists := seen[folded]; exists {
				if prev == key {
					return fmt.Errorf("duplicate JSON key %q", key)
				}
				return fmt.Errorf("case-colliding JSON keys %q and %q", prev, key)
			}
			seen[folded] = key
			if err := validateJSONValueNoDuplicateKeys(dec, depth+1); err != nil {
				return err
			}
		}
		end, err := dec.Token()
		if err != nil {
			return err
		}
		if end != json.Delim('}') {
			return fmt.Errorf("expected '}', got %v", end)
		}
	case '[':
		for dec.More() {
			if err := validateJSONValueNoDuplicateKeys(dec, depth+1); err != nil {
				return err
			}
		}
		end, err := dec.Token()
		if err != nil {
			return err
		}
		if end != json.Delim(']') {
			return fmt.Errorf("expected ']', got %v", end)
		}
	}
	return nil
}

// canonicalFoldKey maps every string to a canonical representative of its
// strings.EqualFold equivalence class (matching encoding/json's Unicode
// SimpleFold field matching, including ASCII letters and runes like U+017F).
func canonicalFoldKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < utf8.RuneSelf {
			if r >= 'A' && r <= 'Z' {
				r += 'a' - 'A'
			}
			b.WriteByte(byte(r))
			continue
		}
		minR := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < minR {
				minR = f
			}
		}
		if minR >= 'A' && minR <= 'Z' {
			minR += 'a' - 'A'
		}
		b.WriteRune(minR)
	}
	return b.String()
}

func rejectRestrictedLocalPaths(raw json.RawMessage, tag string) error {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("restricted outbound %q has invalid tls settings: %w", tag, err)
	}
	var walk func(v any, depth int) error
	walk = func(v any, depth int) error {
		if depth > maxRestrictedJSONDepth {
			return fmt.Errorf("restricted outbound %q tls nesting exceeds maximum depth", tag)
		}
		switch node := v.(type) {
		case map[string]any:
			for k, child := range node {
				lk := strings.ToLower(k)
				if strings.HasSuffix(lk, "_path") || lk == "certificate_provider" {
					return fmt.Errorf("restricted outbound %q cannot specify local path field %q", tag, k)
				}
				if err := walk(child, depth+1); err != nil {
					return err
				}
			}
		case []any:
			for _, child := range node {
				if err := walk(child, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(parsed, 0)
}
