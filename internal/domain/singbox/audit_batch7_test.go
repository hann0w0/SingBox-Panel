package singbox

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildOutboundCleansStaleRawTLSAndObfs(t *testing.T) {
	raw, err := buildOutbound(OutboundInput{
		Tag: "vl-out", Type: "vless", Server: "edge.example.com", ServerPort: 443,
		UUID: "11111111-2222-4333-8444-555555555555",
		Settings: InboundSettings{
			TLS: TLSSettings{Enabled: true, ServerName: "edge.example.com"},
			Raw: map[string]any{
				"type": "vless",
				"flow": "xtls-rprx-vision",
				"tls": map[string]any{
					"enabled":     true,
					"server_name": "stale.example.com",
					"insecure":    true,
					"alpn":        []any{"h2"},
					"utls":        map[string]any{"enabled": true, "fingerprint": "chrome"},
					"reality":     map[string]any{"enabled": true, "public_key": "stale-pbk"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("buildOutbound: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	if _, hasFlow := obj["flow"]; hasFlow {
		t.Fatalf("stale flow leaked: %s", raw)
	}
	tlsObj, _ := obj["tls"].(map[string]any)
	for _, staleKey := range []string{"insecure", "alpn", "reality"} {
		if _, leaked := tlsObj[staleKey]; leaked {
			t.Fatalf("stale tls.%s leaked: %s", staleKey, raw)
		}
	}
	if tlsObj["server_name"] != "edge.example.com" {
		t.Fatalf("server_name = %v", tlsObj["server_name"])
	}

	// QUIC outbound (hysteria2) must strip stale raw tls.utls and obfs.
	hyRaw, err := buildOutbound(OutboundInput{
		Tag: "hy-out", Type: "hysteria2", Server: "hy.example.com", ServerPort: 443, Password: "pw",
		Settings: InboundSettings{
			TLS: TLSSettings{Enabled: true, ServerName: "hy.example.com"},
			Raw: map[string]any{
				"type": "hysteria2",
				"obfs": map[string]any{"type": "salamander", "password": "old"},
				"tls":  map[string]any{"enabled": true, "utls": map[string]any{"enabled": true, "fingerprint": "chrome"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("buildOutbound hysteria2: %v", err)
	}
	if strings.Contains(string(hyRaw), `"utls"`) || strings.Contains(string(hyRaw), `"obfs"`) {
		t.Fatalf("stale utls/obfs leaked on hysteria2 outbound: %s", hyRaw)
	}
}

func TestRuleInputUnmarshalListableScalars(t *testing.T) {
	var r RuleInput
	err := json.Unmarshal([]byte(`{
		"inbound": "in-1",
		"auth_user": "alice",
		"domain": "example.com",
		"domain_suffix": ".org",
		"domain_keyword": "test",
		"ip_cidr": "1.1.1.0/24",
		"source_ip_cidr": "10.0.0.0/8",
		"port": 443,
		"protocol": "tls",
		"sniffer": "http",
		"network": "tcp",
		"rule_set": "geoip-cn"
	}`), &r)
	if err != nil {
		t.Fatalf("Unmarshal scalar listables: %v", err)
	}
	if len(r.Inbound) != 1 || r.Inbound[0] != "in-1" ||
		len(r.AuthUser) != 1 || r.AuthUser[0] != "alice" ||
		len(r.Domain) != 1 || r.Domain[0] != "example.com" ||
		len(r.Port) != 1 || r.Port[0] != 443 ||
		len(r.RuleSet) != 1 || r.RuleSet[0] != "geoip-cn" {
		t.Fatalf("unexpected decoded RuleInput: %+v", r)
	}
}

func TestNeedsAutoSniffScopedAndHijackDNS(t *testing.T) {
	// Explicit unscoped global sniff rule suppresses duplicate auto-sniff even when reordered.
	if needsAutoSniff([]RuleInput{
		{Domain: []string{"example.com"}, Outbound: "direct"},
		{Action: "sniff"},
	}) {
		t.Fatal("explicit global sniff rule must not trigger a duplicate auto-sniff")
	}
	// AuthUser-scoped or inverted sniff must not suppress auto-sniff.
	if !needsAutoSniff([]RuleInput{
		{Action: "sniff", AuthUser: []string{"alice"}},
		{Domain: []string{"example.com"}, Outbound: "direct"},
	}) {
		t.Fatal("expected auto-sniff when sniff rule is scoped by auth_user")
	}
	if !needsAutoSniff([]RuleInput{
		{Action: "sniff", Extra: map[string]any{"invert": true}},
		{Domain: []string{"example.com"}, Outbound: "direct"},
	}) {
		t.Fatal("expected auto-sniff when sniff rule is inverted")
	}
	// hijack-dns needs protocol=dns sniffing.
	if !needsAutoSniff([]RuleInput{{Action: "hijack-dns"}}) {
		t.Fatal("expected hijack-dns to require auto-sniff")
	}
}

func TestBuildServerConfigStatsAPISecretAndLoopbackGuard(t *testing.T) {
	if _, err := BuildServerConfig(ServerConfigInput{StatsAPI: "127.0.0.1:29092"}); err == nil {
		t.Fatal("expected StatsAPI without StatsSecret to fail")
	}
	raw, err := BuildServerConfig(ServerConfigInput{StatsAPI: "127.0.0.1:29092", StatsSecret: "secret"})
	if err != nil {
		t.Fatalf("BuildServerConfig StatsAPI: %v", err)
	}
	var root struct {
		Route struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	if len(root.Route.Rules) == 0 || !IsLoopbackGuardRule(root.Route.Rules[len(root.Route.Rules)-1]) {
		t.Fatalf("expected LoopbackGuardRule when StatsAPI is enabled: %s", raw)
	}
}

func TestBuildInboundIPv6OnlyRejectsNonCanonicalUnspecified(t *testing.T) {
	for _, addr := range []string{"::0", "0:0:0:0:0:0:0:0"} {
		_, err := BuildInbound(InboundInput{
			Tag: "v6", Type: "socks", ListenPort: 1080,
			Settings: InboundSettings{Listen: addr, IPv6Only: true},
		})
		if err == nil {
			t.Fatalf("expected non-canonical unspecified IPv6 %q to be rejected", addr)
		}
	}
}

func TestValidateProtocolHardening(t *testing.T) {
	cases := []struct {
		name string
		typ  string
		st   InboundSettings
	}{
		{
			name: "invalid packet encoding",
			typ:  "vless",
			st:   InboundSettings{PacketEncoding: "bogus"},
		},
		{
			name: "vision with ws transport",
			typ:  "vless",
			st: InboundSettings{
				Flow:      "xtls-rprx-vision",
				TLS:       TLSSettings{Enabled: true},
				Transport: TransportSettings{Type: "ws"},
			},
		},
		{
			name: "invalid uTLS fingerprint",
			typ:  "vless",
			st:   InboundSettings{TLS: TLSSettings{Enabled: true, Fingerprint: "evil-fp"}},
		},
		{
			name: "invalid shadowsocks method",
			typ:  "shadowsocks",
			st:   InboundSettings{Method: "not-a-cipher"},
		},
		{
			name: "negative max_early_data",
			typ:  "vless",
			st:   InboundSettings{Transport: TransportSettings{Type: "ws", MaxEarlyData: -1}},
		},
		{
			name: "negative gecko packet size",
			typ:  "hysteria2",
			st: InboundSettings{
				TLS:                TLSSettings{Enabled: true},
				ObfsType:           "gecko",
				ObfsPassword:       "pw",
				GeckoMinPacketSize: -10,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.st.ValidateClientOutbound(tc.typ); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestParseShareLinkRequiresCredentialsAndValidObfsTLS(t *testing.T) {
	for _, uri := range []string{
		"hysteria2://hy.example.com:443?sni=hy.example.com#missing-pw",
		"hysteria2://pw@hy.example.com:443?obfs=unknown#bad-obfs",
		"hysteria://hy.example.com:443?peer=hy.example.com#missing-auth",
		"tuic://11111111-1111-4111-8111-111111111111@tuic.example.com:443#missing-pw",
	} {
		if _, err := ParseShareLink(uri); err == nil {
			t.Fatalf("expected ParseShareLink(%q) to fail", uri)
		}
	}
}

func TestSubscriptionImportDispatchAndEdgeCases(t *testing.T) {
	// Share link containing "=trojan," in query must NOT be misclassified as Surge.
	res, err := ParseSubscription([]byte("vless://11111111-1111-4111-8111-111111111111@edge.example.com:443?security=tls&sni=edge.example.com&note=trojan,x#VL"))
	if err != nil || res.SourceType != "links" || len(res.Nodes) != 1 {
		t.Fatalf("URI misclassified: %+v err=%v", res, err)
	}

	// SIP008 invalid SS2022 key must be rejected by validation.
	_, err = ParseSubscription([]byte(`[{"server":"ss.example.com","server_port":443,"method":"2022-blake3-aes-128-gcm","password":"bad","remarks":"bad"}]`))
	if err == nil {
		t.Fatal("expected invalid SIP008 SS2022 key to fail")
	}

	// Quantumult X obfs=over-tls enables TLS.
	qx, err := ParseSubscription([]byte("[server_local]\nvmess=vm.example.com:443, method=aes-128-gcm, password=11111111-1111-4111-8111-111111111111, obfs=over-tls, tls-host=vm.example.com, tag=QX-TLS\n"))
	if err != nil || len(qx.Nodes) != 1 || qx.Nodes[0].Params["tls"] != "tls" {
		t.Fatalf("QX obfs=over-tls failed: %+v err=%v", qx, err)
	}

	// Clash http-upgrade-opts.host and integer TUIC heartbeat.
	clash, err := ParseSubscription([]byte(`
proxies:
  - name: VL-UP
    type: vless
    server: 1.2.3.4
    port: 443
    uuid: 11111111-1111-4111-8111-111111111111
    tls: true
    network: httpupgrade
    http-upgrade-opts:
      path: /up
      host: cdn.example.com
  - name: TUIC-HB
    type: tuic
    server: 1.2.3.4
    port: 443
    uuid: 11111111-1111-4111-8111-111111111111
    password: secret
    heartbeat: 15000
`))
	if err != nil || len(clash.Nodes) != 2 {
		t.Fatalf("Clash parse failed: %+v err=%v", clash, err)
	}
	if clash.Nodes[0].Params["host"] != "cdn.example.com" {
		t.Fatalf("httpupgrade host lost: %+v", clash.Nodes[0].Params)
	}
	if clash.Nodes[1].Params["heartbeat"] != "15s" {
		t.Fatalf("integer TUIC heartbeat = %v, want 15s", clash.Nodes[1].Params["heartbeat"])
	}

	// Surge bracketed IPv6 and 2-field host:port form.
	surge, err := ParseSubscription([]byte("[Proxy]\nV6 = socks5, [2001:db8::1]:1080\n"))
	if err != nil || len(surge.Nodes) != 1 || surge.Nodes[0].Address != "2001:db8::1" || surge.Nodes[0].Port != 1080 {
		t.Fatalf("Surge bracketed IPv6 failed: %+v err=%v", surge, err)
	}

	// Skipped cap bounds pathological inputs.
	var lines strings.Builder
	lines.WriteString("trojan://pw@ok.example.com:443#OK\n")
	for i := 0; i < SubscriptionImportMaxSkipped+50; i++ {
		lines.WriteString("bad-line\n")
	}
	capped, err := ParseSubscription([]byte(lines.String()))
	if err != nil || len(capped.Skipped) != SubscriptionImportMaxSkipped {
		t.Fatalf("expected skipped capped at %d, got %d (err=%v)", SubscriptionImportMaxSkipped, len(capped.Skipped), err)
	}
}

func TestSchemaPolymorphicFieldsAndNoHTTPRealm(t *testing.T) {
	bundle := GetSchemaBundle()
	if _, hasRealm := bundle.Inbound.Variants["http"].Properties["realm"]; hasRealm {
		t.Fatal("http inbound schema must not expose nonexistent realm field")
	}
	if err := ValidateJSONAgainstSchema(bundle.Inbound, map[string]any{
		"type": "hysteria2", "listen_port": float64(443),
		"masquerade": map[string]any{"type": "proxy", "url": "https://example.com"},
		"tls":        map[string]any{"enabled": true, "certificate_provider": "shared-acme"},
	}); err != nil {
		t.Fatalf("polymorphic inbound fields rejected: %v", err)
	}
	if err := ValidateJSONAgainstSchema(bundle.Outbound, map[string]any{
		"type": "shadowsocks", "server": "1.2.3.4", "server_port": float64(443),
		"domain_resolver": map[string]any{"server": "local"},
		"udp_over_tcp":    map[string]any{"enabled": true, "version": float64(2)},
	}); err != nil {
		t.Fatalf("polymorphic outbound fields rejected: %v", err)
	}
	if err := ValidateJSONAgainstSchema(bundle.Outbound, map[string]any{
		"type": "trojan", "server": "1.2.3.4", "server_port": float64(443),
		"tls": map[string]any{"enabled": true, "alpn": "h2"},
	}); err != nil {
		t.Fatalf("listable outbound alpn scalar rejected: %v", err)
	}
}

func TestParseResidualAndOverlayEdgeCases(t *testing.T) {
	// SS2022 with 1 user in users[] emits multi-user import warning; unknown
	// download_detour falls back to default outbound.
	raw := []byte(`{
		"inbounds": [{"type":"shadowsocks","tag":"ss22","listen_port":8388,"method":"2022-blake3-aes-128-gcm","password":"MTIzNDU2Nzg5MDEyMzQ1Ng==","users":[{"name":"u1","password":"MTIzNDU2Nzg5MDEyMzQ1Ng=="}]}],
		"outbounds": [{"type":"direct","tag":"direct"}],
		"route": {"rule_set": [{"type":"remote","tag":"rs1","format":"binary","url":"https://example.com/a.srs","download_detour":"missing-out"}]}
	}`)
	parsed, err := ParseServerConfig(raw)
	if err != nil {
		t.Fatalf("ParseServerConfig: %v", err)
	}
	if len(parsed.RuleSets) != 1 || parsed.RuleSets[0].DownloadDetour != "" {
		t.Fatalf("expected unknown download_detour to reset, got %+v", parsed.RuleSets)
	}
	foundSSWarn := false
	for _, s := range parsed.Skipped {
		if strings.Contains(s, "手写用户凭证") {
			foundSSWarn = true
		}
	}
	if !foundSSWarn {
		t.Fatalf("expected multi-user warning for SS2022 users[1], got skipped=%v", parsed.Skipped)
	}

	// ExtractResidual(raw, nil) must not panic.
	if _, err := ExtractResidual(raw, nil); err != nil {
		t.Fatalf("ExtractResidual(raw, nil): %v", err)
	}

	// projectionObjects must not mutate caller Rules slice.
	rules := []RuleInput{{Domain: []string{"example.com"}}}
	p := ConfigProjection{
		Input:       ServerConfigInput{Rules: rules},
		IDs:         map[string][]string{"rules": {"r1"}},
		RuleTargets: []string{"direct"},
	}
	if _, _, err := projectionObjects(p); err != nil {
		t.Fatalf("projectionObjects: %v", err)
	}
	if rules[0].Outbound != "" {
		t.Fatalf("projectionObjects mutated caller Rules slice: %+v", rules[0])
	}
}
