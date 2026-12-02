package singbox

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// ClientNode is a single (server-inbound, user) pair to render for a client.
type ClientNode struct {
	Name        string // display name shown in the client
	Server      string // public host clients dial
	ServerPort  int
	Type        string
	Settings    InboundSettings
	User        ProxyUser
	SNIFallback string // original host for implicit TLS names when Server is overridden
}

func (n ClientNode) sniHost() string {
	if n.SNIFallback != "" {
		return n.SNIFallback
	}
	return n.Server
}

func firstShortID(ids []string) string {
	if len(ids) > 0 {
		return ids[0]
	}
	return ""
}

// fingerprintOf resolves the uTLS fingerprint clients present. chrome is the
// documented default; an explicit setting (e.g. safari, firefox, random) is
// mirrored verbatim into share links so all clients fingerprint identically.
func fingerprintOf(t TLSSettings) string {
	if t.Fingerprint != "" {
		return t.Fingerprint
	}
	return "chrome"
}

// clientSNI resolves the server_name used by the client.
func clientSNI(t TLSSettings, server string) string {
	return clientSNIWithTransport(t, TransportSettings{}, server)
}

func clientSNIWithTransport(t TLSSettings, tr TransportSettings, server string) string {
	if t.ServerName != "" {
		return t.ServerName
	}
	if t.Reality.Enabled {
		return t.Reality.HandshakeServer
	}
	if t.ACMEDomain != "" {
		return t.ACMEDomain
	}
	if h := tr.Host(); h != "" && net.ParseIP(strings.Trim(strings.TrimSpace(server), "[]")) != nil {
		return h
	}
	return strings.Trim(strings.TrimSpace(server), "[]")
}

// tlsEnabled reports whether the inbound carries TLS/REALITY/ACME.
func (t TLSSettings) tlsEnabled() bool {
	return t.Enabled || t.SelfSigned || t.ACMEDomain != "" || t.Reality.Enabled
}

func networkOf(s TransportSettings) string {
	if s.normalized() == nil {
		return "tcp"
	}
	return s.Type
}

// buildClientTLS renders a client-side tls object, or nil for no TLS. nodeType
// gates uTLS: QUIC-based protocols (hysteria2/tuic/hysteria) must NOT carry a
// utls block — sing-box's QUIC dialer rejects a uTLS config at runtime with
// "unsupported usage for uTLS", so the node passes `check` but never connects.
// uTLS stays on for the TCP protocols (vless/vmess/trojan/anytls) and is
// mandatory for REALITY (TCP-only, vless).
func buildClientTLS(t TLSSettings, server, nodeType string) map[string]any {
	if !t.tlsEnabled() {
		return nil
	}
	tls := map[string]any{
		"enabled":     true,
		"server_name": clientSNI(t, server),
	}
	switch nodeType {
	case "hysteria2", "tuic", "hysteria":
		// QUIC: no uTLS (see doc comment).
	default:
		tp := t.Fingerprint
		if tp == "" {
			tp = "chrome"
		}
		tls["utls"] = map[string]any{"enabled": true, "fingerprint": tp}
	}
	if len(t.ALPN) > 0 {
		tls["alpn"] = t.ALPN
	} else if nodeType == "tuic" {
		tls["alpn"] = []string{"h3"}
	}
	if t.ClientInsecure() {
		tls["insecure"] = true
	}
	if t.Reality.Enabled {
		tls["reality"] = map[string]any{
			"enabled":    true,
			"public_key": t.Reality.PublicKey,
			"short_id":   firstShortID(t.Reality.ShortID),
		}
	}
	return tls
}

// BuildClientOutbound renders a sing-box client outbound for the given node.
func BuildClientOutbound(n ClientNode) (json.RawMessage, error) {
	if err := n.Settings.ValidateMultiUser(n.Type); err != nil {
		return nil, err
	}
	serverHost := strings.Trim(strings.TrimSpace(n.Server), "[]")
	base := map[string]any{
		"type":        n.Type,
		"tag":         n.Name,
		"server":      serverHost,
		"server_port": n.ServerPort,
	}
	tls := buildClientTLS(n.Settings.TLS, clientSNIWithTransport(n.Settings.TLS, n.Settings.Transport, n.sniHost()), n.Type)
	tr := buildTransport(n.Settings.Transport)

	switch n.Type {
	case "vless":
		base["uuid"] = n.User.UUID
		if n.Settings.Flow != "" {
			base["flow"] = n.Settings.Flow
		}
		pe := n.Settings.PacketEncoding
		if pe == "" {
			pe = "xudp"
		} else if pe == "none" {
			pe = ""
		}
		base["packet_encoding"] = pe
		if tls != nil {
			base["tls"] = tls
		}
		if tr != nil {
			base["transport"] = tr
		}
	case "vmess":
		base["uuid"] = n.User.UUID
		base["security"] = n.Settings.VMessSecurityValue()
		base["alter_id"] = n.Settings.VMessAlterID
		if tls != nil {
			base["tls"] = tls
		}
		if tr != nil {
			base["transport"] = tr
		}
	case "trojan":
		base["password"] = n.User.Password
		// sing-box's trojan outbound has no packet_encoding field (UDP is
		// carried natively); a vless-only option must not leak into it.
		if tls != nil {
			base["tls"] = tls
		}
		if tr != nil {
			base["transport"] = tr
		}
	case "shadowsocks":
		base["method"] = n.Settings.Method
		base["password"] = SSClientPassword(n.Settings, n.User.Password)
		if plugin, opts := ShadowsocksPluginFields(n.Settings.SSPlugin); plugin != "" {
			base["plugin"] = plugin
			if opts != "" {
				base["plugin_opts"] = opts
			}
		}
		// sing-box's shadowsocks outbound has no packet_encoding field either.
	case "hysteria2":
		base["password"] = n.User.Password
		if tls != nil {
			base["tls"] = tls
		}
		if obfs := buildHysteria2Obfs(n.Settings); obfs != nil {
			base["obfs"] = obfs
		}
		if n.Settings.UpMbps > 0 {
			base["up_mbps"] = n.Settings.UpMbps
		}
		if n.Settings.DownMbps > 0 {
			base["down_mbps"] = n.Settings.DownMbps
		}
	case "tuic":
		base["uuid"] = n.User.UUID
		base["password"] = n.User.Password
		if tls != nil {
			base["tls"] = tls
		}
		cc := n.Settings.CongestionControl
		if cc == "" {
			cc = "cubic"
		}
		base["congestion_control"] = cc
		if v := n.Settings.TUICRelayModeValue(); v != "" {
			base["udp_relay_mode"] = v
		}
		base["zero_rtt_handshake"] = n.Settings.ZeroRTTHandshake
		base["heartbeat"] = n.Settings.TUICHeartbeatValue()
	case "hysteria":
		base["auth_str"] = n.User.Password
		up, down := HysteriaBandwidth(n.Settings)
		base["up_mbps"] = up
		base["down_mbps"] = down
		if n.Settings.ObfsPassword != "" {
			base["obfs"] = n.Settings.ObfsPassword
		}
		if tls != nil {
			base["tls"] = tls
		}
	case "anytls":
		base["password"] = n.User.Password
		// AnyTLS always relays UDP over the TLS stream (UOT); the official
		// outbound schema has no udp_over_stream switch, so nothing to emit.
		if tls != nil {
			base["tls"] = tls
		}
	case "snell":
		base["psk"] = SnellClientPSK(n.Settings, n.User.Password)
		if n.Settings.SnellVersion > 0 {
			base["version"] = SnellOutboundVersion(n.Settings.SnellVersion)
		}
		if n.Settings.SnellReuse {
			base["reuse"] = true
		}
		if n.Settings.SnellNetwork != "" {
			base["network"] = n.Settings.SnellNetwork
		}
		if SnellOutboundVersion(n.Settings.SnellVersion) == 4 && n.Settings.SnellObfsMode != "" && n.Settings.SnellObfsMode != "none" {
			base["obfs_mode"] = n.Settings.SnellObfsMode
		}
		if SnellOutboundVersion(n.Settings.SnellVersion) == 4 && n.Settings.SnellObfsHost != "" {
			base["obfs_host"] = n.Settings.SnellObfsHost
		}
		if n.Settings.SnellVersion == 6 && n.Settings.SnellMode != "" && n.Settings.SnellMode != "default" {
			base["mode"] = n.Settings.SnellMode
		}
	case "http", "socks":
		if n.Type == "http" {
			if tls != nil {
				base["tls"] = tls
			}
			if n.Settings.HTTPPath != "" {
				base["path"] = n.Settings.HTTPPath
			}
			if len(n.Settings.HTTPHeaders) > 0 {
				base["headers"] = n.Settings.HTTPHeaders
			}
		}
		user := n.User.Username
		if user == "" {
			user = n.Settings.Username
		}
		pw := n.User.Password
		if pw == "" {
			pw = n.Settings.Password
		}
		if user != "" {
			base["username"] = user
		}
		if pw != "" {
			base["password"] = pw
		}
		if n.Type == "http" && user == "" && pw != "" {
			// sing-box only derives Basic auth when username is nonempty.
			// Keep password-only credentials meaningful through an explicit
			// header, without changing the caller's settings or header map.
			headers := make(map[string][]string, len(n.Settings.HTTPHeaders)+1)
			hasAuthorization := false
			for key, values := range n.Settings.HTTPHeaders {
				headers[key] = values
				if strings.EqualFold(key, "Proxy-Authorization") {
					hasAuthorization = true
				}
			}
			if !hasAuthorization {
				headers["Proxy-Authorization"] = []string{"Basic " + base64.StdEncoding.EncodeToString([]byte(":"+pw))}
			}
			base["headers"] = headers
		}
	case "mixed": // client dials it as SOCKS5 (HTTP is a server-side convenience)
		base["type"] = "socks"
		user := n.User.Username
		if user == "" {
			user = n.Settings.Username
		}
		pw := n.User.Password
		if pw == "" {
			pw = n.Settings.Password
		}
		if user != "" {
			base["username"] = user
		}
		if pw != "" {
			base["password"] = pw
		}
	default:
		// naive and shadowtls have no sing-box OUTBOUND type (naive is
		// inbound-only). Returning an error makes the caller skip just this node
		// instead of emitting a type sing-box rejects, which would invalidate the
		// subscriber's whole profile.
		return nil, fmt.Errorf("unsupported node type %q", n.Type)
	}
	return json.Marshal(base)
}

// BuildShareLink renders a scheme URI (vless://, vmess://, trojan://, ss://,
// hysteria2://, tuic://) for plain-text share-link subscriptions.
func BuildShareLink(n ClientNode) (string, error) {
	if err := n.Settings.ValidateMultiUser(n.Type); err != nil {
		return "", err
	}
	host := strings.Trim(n.Server, "[]")
	port := strconv.Itoa(n.ServerPort)
	hostPort := net.JoinHostPort(host, port)
	name := url.PathEscape(n.Name)
	t := n.Settings.TLS
	sniHost := n.sniHost()

	switch n.Type {
	case "vless":
		q := url.Values{}
		q.Set("encryption", "none")
		q.Set("type", networkOf(n.Settings.Transport))
		switch {
		case t.Reality.Enabled:
			q.Set("security", "reality")
			q.Set("pbk", t.Reality.PublicKey)
			if sid := firstShortID(t.Reality.ShortID); sid != "" {
				q.Set("sid", sid)
			}
			q.Set("fp", fingerprintOf(t))
			q.Set("sni", clientSNIWithTransport(t, n.Settings.Transport, sniHost))
		case t.tlsEnabled():
			q.Set("security", "tls")
			q.Set("fp", fingerprintOf(t))
			q.Set("sni", clientSNIWithTransport(t, n.Settings.Transport, sniHost))
		default:
			q.Set("security", "none")
		}
		if n.Settings.Flow != "" {
			q.Set("flow", n.Settings.Flow)
		}
		switch networkOf(n.Settings.Transport) {
		case "ws", "httpupgrade":
			if n.Settings.Transport.Path != "" {
				q.Set("path", n.Settings.Transport.Path)
			}
			if h := n.Settings.Transport.Host(); h != "" {
				q.Set("host", h)
			}
			if networkOf(n.Settings.Transport) == "ws" && n.Settings.Transport.MaxEarlyData > 0 {
				q.Set("maxEarlyData", strconv.Itoa(n.Settings.Transport.MaxEarlyData))
				if n.Settings.Transport.EarlyDataHeader != "" {
					q.Set("earlyDataHeaderName", n.Settings.Transport.EarlyDataHeader)
				}
			}
		case "grpc":
			if n.Settings.Transport.ServiceName != "" {
				q.Set("serviceName", n.Settings.Transport.ServiceName)
			}
		case "http":
			if n.Settings.Transport.Path != "" {
				q.Set("path", n.Settings.Transport.Path)
			}
			if h := n.Settings.Transport.Host(); h != "" {
				q.Set("host", h)
			}
		}
		if t.tlsEnabled() && len(t.ALPN) > 0 {
			q.Set("alpn", strings.Join(t.ALPN, ","))
		}
		if t.tlsEnabled() && t.ClientInsecure() && !t.Reality.Enabled {
			q.Set("allowInsecure", "1")
		}
		pe := n.Settings.PacketEncoding
		if pe == "" {
			pe = "xudp"
		}
		q.Set("packetEncoding", pe)
		return fmt.Sprintf("vless://%s@%s?%s#%s", n.User.UUID, hostPort, q.Encode(), name), nil

	case "vmess":
		net := networkOf(n.Settings.Transport)
		obj := map[string]any{
			"v": "2", "ps": n.Name, "add": host, "port": port,
			"id": n.User.UUID, "aid": strconv.Itoa(n.Settings.VMessAlterID), "scy": n.Settings.VMessSecurityValue(),
			"net": net, "type": "none", "host": "", "path": "",
			"tls": "", "sni": "",
		}
		switch net {
		case "ws", "httpupgrade", "http":
			obj["path"] = n.Settings.Transport.Path
			obj["host"] = n.Settings.Transport.Host()
		case "grpc":
			obj["path"] = n.Settings.Transport.ServiceName
			obj["type"] = "gun"
		}
		if t.Reality.Enabled {
			obj["tls"] = "reality"
			obj["sni"] = clientSNIWithTransport(t, n.Settings.Transport, sniHost)
			obj["fp"] = fingerprintOf(t)
			obj["pbk"] = t.Reality.PublicKey
			obj["sid"] = firstShortID(t.Reality.ShortID)
		} else if t.tlsEnabled() {
			obj["tls"] = "tls"
			obj["sni"] = clientSNIWithTransport(t, n.Settings.Transport, sniHost)
			obj["fp"] = fingerprintOf(t)
		}
		if len(t.ALPN) > 0 {
			obj["alpn"] = strings.Join(t.ALPN, ",")
		}
		if t.tlsEnabled() && t.ClientInsecure() && !t.Reality.Enabled {
			obj["allowInsecure"] = "1"
		}
		raw, _ := json.Marshal(obj)
		return "vmess://" + base64.StdEncoding.EncodeToString(raw), nil

	case "trojan":
		q := url.Values{}
		q.Set("type", networkOf(n.Settings.Transport))
		// Trojan can run over REALITY too (reality is generic across inbound
		// types). Mirror the VLESS branch so the client is told to do REALITY,
		// not plain TLS against a REALITY-only server (which fails the handshake).
		if t.Reality.Enabled {
			q.Set("security", "reality")
			q.Set("pbk", t.Reality.PublicKey)
			if sid := firstShortID(t.Reality.ShortID); sid != "" {
				q.Set("sid", sid)
			}
			q.Set("fp", fingerprintOf(t))
		} else {
			q.Set("security", "tls")
			q.Set("fp", fingerprintOf(t))
			if t.ClientInsecure() {
				q.Set("allowInsecure", "1")
			}
		}
		q.Set("sni", clientSNIWithTransport(t, n.Settings.Transport, sniHost))
		if len(t.ALPN) > 0 {
			q.Set("alpn", strings.Join(t.ALPN, ","))
		}
		switch networkOf(n.Settings.Transport) {
		case "ws", "httpupgrade":
			if n.Settings.Transport.Path != "" {
				q.Set("path", n.Settings.Transport.Path)
			}
			if h := n.Settings.Transport.Host(); h != "" {
				q.Set("host", h)
			}
			if networkOf(n.Settings.Transport) == "ws" && n.Settings.Transport.MaxEarlyData > 0 {
				q.Set("maxEarlyData", strconv.Itoa(n.Settings.Transport.MaxEarlyData))
				if n.Settings.Transport.EarlyDataHeader != "" {
					q.Set("earlyDataHeaderName", n.Settings.Transport.EarlyDataHeader)
				}
			}
		case "grpc":
			if n.Settings.Transport.ServiceName != "" {
				q.Set("serviceName", n.Settings.Transport.ServiceName)
			}
		case "http":
			if n.Settings.Transport.Path != "" {
				q.Set("path", n.Settings.Transport.Path)
			}
			if h := n.Settings.Transport.Host(); h != "" {
				q.Set("host", h)
			}
		}
		return fmt.Sprintf("trojan://%s@%s?%s#%s", url.User(n.User.Password).String(), hostPort, q.Encode(), name), nil

	case "shadowsocks":
		password := SSClientPassword(n.Settings, n.User.Password)
		userinfo := base64.RawURLEncoding.EncodeToString([]byte(n.Settings.Method + ":" + password))
		q := url.Values{}
		if n.Settings.SSPlugin != "" {
			q.Set("plugin", n.Settings.SSPlugin)
		}
		if len(q) > 0 {
			return fmt.Sprintf("ss://%s@%s/?%s#%s", userinfo, hostPort, q.Encode(), name), nil
		}
		return fmt.Sprintf("ss://%s@%s#%s", userinfo, hostPort, name), nil

	case "http":
		if n.Settings.HTTPPath != "" || len(n.Settings.HTTPHeaders) > 0 {
			return "", fmt.Errorf("HTTP proxy path/headers require a structured subscription format")
		}
		username, password := n.User.Username, n.User.Password
		if username == "" {
			username = n.Settings.Username
		}
		if password == "" {
			password = n.Settings.Password
		}
		u := url.URL{Scheme: "http", Host: hostPort, Fragment: n.Name}
		if username != "" || password != "" {
			u.User = url.UserPassword(username, password)
		}
		if t.tlsEnabled() {
			u.Scheme = "https"
			q := url.Values{}
			if t.ServerName != "" {
				q.Set("sni", t.ServerName)
			} else if n.SNIFallback != "" {
				q.Set("sni", n.SNIFallback)
			}
			if t.ClientInsecure() {
				q.Set("insecure", "1")
			}
			if len(t.ALPN) > 0 {
				q.Set("alpn", strings.Join(t.ALPN, ","))
			}
			if t.Fingerprint != "" {
				q.Set("fp", t.Fingerprint)
			}
			u.RawQuery = q.Encode()
		}
		return u.String(), nil

	case "socks":
		username := n.User.Username
		if username == "" {
			username = n.Settings.Username
		}
		password := n.User.Password
		if password == "" {
			password = n.Settings.Password
		}
		authority := hostPort
		if username != "" || password != "" {
			authority = url.UserPassword(username, password).String() + "@" + hostPort
		}
		return fmt.Sprintf("socks5://%s#%s", authority, name), nil

	case "mixed": // one port speaks HTTP + SOCKS5; clients dial it as SOCKS5
		username := n.User.Username
		if username == "" {
			username = n.Settings.Username
		}
		password := n.User.Password
		if password == "" {
			password = n.Settings.Password
		}
		authority := hostPort
		if username != "" || password != "" {
			authority = url.UserPassword(username, password).String() + "@" + hostPort
		}
		return fmt.Sprintf("socks5://%s#%s", authority, name), nil

	case "hysteria2":
		q := url.Values{}
		q.Set("sni", clientSNI(t, sniHost))
		if n.Settings.ObfsPassword != "" {
			obfsType := n.Settings.ObfsType
			if obfsType == "" {
				obfsType = "salamander"
			}
			q.Set("obfs", obfsType)
			q.Set("obfs-password", n.Settings.ObfsPassword)
			if obfsType == "gecko" {
				if n.Settings.GeckoMinPacketSize > 0 {
					q.Set("obfs-min-packet-size", strconv.Itoa(n.Settings.GeckoMinPacketSize))
				}
				if n.Settings.GeckoMaxPacketSize > 0 {
					q.Set("obfs-max-packet-size", strconv.Itoa(n.Settings.GeckoMaxPacketSize))
				}
			}
		}
		if n.Settings.UpMbps > 0 {
			q.Set("up", strconv.Itoa(n.Settings.UpMbps))
		}
		if n.Settings.DownMbps > 0 {
			q.Set("down", strconv.Itoa(n.Settings.DownMbps))
		}
		if len(t.ALPN) > 0 {
			q.Set("alpn", strings.Join(t.ALPN, ","))
		}
		if t.ClientInsecure() {
			q.Set("insecure", "1")
		}
		return fmt.Sprintf("hysteria2://%s@%s?%s#%s", url.User(n.User.Password).String(), hostPort, q.Encode(), name), nil

	case "tuic":
		q := url.Values{}
		cc := n.Settings.CongestionControl
		if cc == "" {
			cc = "cubic"
		}
		q.Set("congestion_control", cc)
		if v := n.Settings.TUICRelayModeValue(); v != "" {
			q.Set("udp_relay_mode", v)
		}
		q.Set("sni", clientSNI(t, sniHost))
		if len(t.ALPN) > 0 {
			q.Set("alpn", strings.Join(t.ALPN, ","))
		} else {
			q.Set("alpn", "h3")
		}
		if t.ClientInsecure() {
			q.Set("allow_insecure", "1")
		}
		return fmt.Sprintf("tuic://%s@%s?%s#%s",
			url.UserPassword(n.User.UUID, n.User.Password).String(), hostPort, q.Encode(), name), nil

	case "anytls":
		q := url.Values{}
		q.Set("sni", clientSNI(t, sniHost))
		if len(t.ALPN) > 0 {
			q.Set("alpn", strings.Join(t.ALPN, ","))
		}
		// Mirror the other TCP protocols: always advertise the uTLS fingerprint
		// (chrome unless overridden) so every client handshakes identically.
		q.Set("fp", fingerprintOf(t))
		if n.Settings.AnyTLSUDPOverStream {
			q.Set("udp_over_stream", "1")
		}
		if t.ClientInsecure() {
			q.Set("insecure", "1")
		}
		return fmt.Sprintf("anytls://%s@%s?%s#%s",
			url.User(n.User.Password).String(), hostPort, q.Encode(), name), nil

	case "hysteria": // v1
		q := url.Values{}
		q.Set("protocol", "udp")
		q.Set("auth", n.User.Password)
		q.Set("peer", clientSNI(t, sniHost))
		up, down := HysteriaBandwidth(n.Settings)
		q.Set("upmbps", strconv.Itoa(up))
		q.Set("downmbps", strconv.Itoa(down))
		if n.Settings.ObfsPassword != "" {
			q.Set("obfs", "xplus")
			q.Set("obfsParam", n.Settings.ObfsPassword)
		}
		if t.ClientInsecure() {
			q.Set("insecure", "1")
		}
		return fmt.Sprintf("hysteria://%s?%s#%s", hostPort, q.Encode(), name), nil

	case "naive":
		return fmt.Sprintf("naive+https://%s@%s#%s",
			url.UserPassword(n.User.Name, n.User.Password).String(), hostPort, name), nil

	default:
		// snell and shadowtls have no widely-supported share-link scheme; the
		// panel shows their parameters instead of inventing a URI.
		return "", fmt.Errorf("unsupported node type %q", n.Type)
	}
}
