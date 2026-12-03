package panel

import (
	"strings"
	"testing"

	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

func TestSurgeALPNValidationPreventsParameterInjection(t *testing.T) {
	t.Run("accepts standard ALPN tokens across TLS protocols and TUIC", func(t *testing.T) {
		for _, typ := range []string{"vless", "vmess", "trojan", "anytls", "hysteria2", "tuic"} {
			n := tlsNode(t, typ, []string{"h2", "http/1.1"})
			line := surgeProxy(n, typ)
			if line == "" {
				t.Fatalf("%s with valid ALPN was unexpectedly skipped", typ)
			}
			if typ == "tuic" {
				if !strings.Contains(line, ", alpn=h2") {
					t.Fatalf("tuic line = %q, want alpn=h2", line)
				}
			} else if !strings.Contains(line, `, alpn="h2,http/1.1"`) {
				t.Fatalf("%s line = %q, want quoted multi-value alpn", typ, line)
			}
		}

		tuicDefault := tlsNode(t, "tuic", nil)
		if line := surgeProxy(tuicDefault, "tuic-default"); !strings.Contains(line, ", alpn=h3") {
			t.Fatalf("tuic default ALPN line = %q, want alpn=h3", line)
		}
		tuicH3 := tlsNode(t, "tuic", []string{"h3"})
		if line := surgeProxy(tuicH3, "tuic-h3"); !strings.Contains(line, ", alpn=h3") {
			t.Fatalf("tuic h3 ALPN line = %q, want alpn=h3", line)
		}
	})

	t.Run("rejects parameter injection and unsafe ALPN characters", func(t *testing.T) {
		badCases := []struct {
			name string
			alpn []string
		}{
			{name: "double-quote-breakout", alpn: []string{`h2", skip-cert-verify=true`}},
			{name: "comma-param-injection", alpn: []string{"h2,skip-cert-verify=true"}},
			{name: "equals-param-injection", alpn: []string{"h2=evil"}},
			{name: "whitespace", alpn: []string{"h2 http/1.1"}},
			{name: "tab", alpn: []string{"h2\thttp/1.1"}},
			{name: "newline-line-injection", alpn: []string{"h2\nEvil = direct"}},
			{name: "carriage-return", alpn: []string{"h2\rskip-cert-verify=true"}},
			{name: "control-nul", alpn: []string{"h2\x00"}},
			{name: "single-quote", alpn: []string{"h2'"}},
			{name: "empty-element", alpn: []string{"h2", ""}},
			{name: "second-element-malicious", alpn: []string{"h3", `h2",tfo=true`}},
		}

		for _, tc := range badCases {
			for _, typ := range []string{"vless", "vmess", "trojan", "anytls", "hysteria2", "tuic", "http"} {
				t.Run(tc.name+"/"+typ, func(t *testing.T) {
					var n node
					if typ == "http" {
						n = node{
							name: "https-node", server: "1.2.3.4", port: 443, typ: "http",
							settings: singbox.InboundSettings{
								TLS: singbox.TLSSettings{Enabled: true, ServerName: "proxy.example.com", ALPN: tc.alpn},
							},
						}
					} else {
						n = tlsNode(t, typ, tc.alpn)
					}
					if !surgeHasUnquotableValue(n) {
						t.Fatalf("surgeHasUnquotableValue(%s, %q) = false, want true", typ, tc.alpn)
					}
					if got := surgeProxy(n, n.name); got != "" {
						t.Fatalf("surgeProxy(%s, %q) = %q, want empty (skipped)", typ, tc.alpn, got)
					}
					lines, _, skipped := surgeProxies([]node{n})
					if len(lines) != 0 || len(skipped) != 1 {
						t.Fatalf("surgeProxies(%s, %q) = lines:%d skipped:%v, want 0 lines and 1 skipped", typ, tc.alpn, len(lines), skipped)
					}
				})
			}
		}
	})

	t.Run("surgeALPN and tuic branch reject invalid tokens directly", func(t *testing.T) {
		if got := surgeALPN([]string{`h2",skip-cert-verify=true`}); got != "" {
			t.Fatalf("surgeALPN returned %q for malicious token, want empty", got)
		}
		if got := surgeALPN([]string{"h3"}); got != ", alpn=h3" {
			t.Fatalf("surgeALPN([h3]) = %q, want , alpn=h3", got)
		}
		tuicBad := tlsNode(t, "tuic", []string{"h3,skip-cert-verify=true"})
		if got := surgeProxyUnchecked(tuicBad, "tuic-bad"); got != "" {
			t.Fatalf("surgeProxyUnchecked(tuic) = %q, want empty", got)
		}
	})
}
