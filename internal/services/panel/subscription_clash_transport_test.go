package panel

import (
	"reflect"
	"strings"
	"testing"

	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

func TestClashProxyGRPCAndHTTPTransports(t *testing.T) {
	makeNode := func(typ string, tr singbox.TransportSettings) node {
		return node{
			name:   typ + "-" + tr.Type,
			server: "edge.example.com",
			port:   443,
			typ:    typ,
			settings: singbox.InboundSettings{
				TLS: singbox.TLSSettings{
					Enabled:    true,
					ServerName: "edge.example.com",
				},
				Transport: tr,
			},
			user: singbox.ProxyUser{
				UUID:     "11111111-2222-4333-8444-555555555555",
				Password: "secret-password",
			},
		}
	}

	t.Run("grpc transport mapped for vless, vmess, and trojan", func(t *testing.T) {
		for _, typ := range []string{"vless", "vmess", "trojan"} {
			n := makeNode(typ, singbox.TransportSettings{
				Type:        "grpc",
				ServiceName: "GunService",
			})
			proxy := clashProxy(n, map[string]int{})
			if proxy == nil {
				t.Fatalf("%s grpc returned nil", typ)
			}
			if proxy["network"] != "grpc" {
				t.Fatalf("%s network = %v, want grpc", typ, proxy["network"])
			}
			opts, ok := proxy["grpc-opts"].(map[string]any)
			if !ok {
				t.Fatalf("%s missing grpc-opts: %#v", typ, proxy)
			}
			if opts["grpc-service-name"] != "GunService" {
				t.Fatalf("%s grpc-service-name = %v, want GunService", typ, opts["grpc-service-name"])
			}
			data, err := marshalClashProxiesYAML([]map[string]any{proxy})
			if err != nil {
				t.Fatalf("%s marshalClashProxiesYAML: %v", typ, err)
			}
			yamlStr := string(data)
			if !strings.Contains(yamlStr, "network: grpc") || !strings.Contains(yamlStr, "grpc-service-name: GunService") {
				t.Fatalf("%s unexpected YAML output:\n%s", typ, yamlStr)
			}
		}
	})

	t.Run("http transport mapped for vless, vmess, and trojan", func(t *testing.T) {
		for _, typ := range []string{"vless", "vmess", "trojan"} {
			tr := singbox.TransportSettings{
				Type:     "http",
				Method:   "PUT",
				Path:     "/stream",
				HostList: []string{"cdn-a.example.com", "cdn-b.example.com"},
			}
			tr.SetHeaderValues("X-Trace", []string{"one", "two"})
			n := makeNode(typ, tr)
			proxy := clashProxy(n, map[string]int{})
			if proxy == nil {
				t.Fatalf("%s http returned nil", typ)
			}
			if proxy["network"] != "http" {
				t.Fatalf("%s network = %v, want http", typ, proxy["network"])
			}
			opts, ok := proxy["http-opts"].(map[string]any)
			if !ok {
				t.Fatalf("%s missing http-opts: %#v", typ, proxy)
			}
			if opts["method"] != "PUT" {
				t.Fatalf("%s http-opts.method = %v, want PUT", typ, opts["method"])
			}
			if !reflect.DeepEqual(opts["path"], []string{"/stream"}) {
				t.Fatalf("%s http-opts.path = %#v, want [/stream]", typ, opts["path"])
			}
			headers, ok := opts["headers"].(map[string][]string)
			if !ok {
				t.Fatalf("%s http-opts.headers = %#v, want map[string][]string", typ, opts["headers"])
			}
			if !reflect.DeepEqual(headers["Host"], []string{"cdn-a.example.com", "cdn-b.example.com"}) {
				t.Fatalf("%s http-opts.headers.Host = %#v", typ, headers["Host"])
			}
			if !reflect.DeepEqual(headers["X-Trace"], []string{"one", "two"}) {
				t.Fatalf("%s http-opts.headers.X-Trace = %#v", typ, headers["X-Trace"])
			}
		}
	})

	t.Run("unsupported transports return nil instead of degrading to tcp", func(t *testing.T) {
		for _, typ := range []string{"vless", "vmess", "trojan"} {
			for _, badTransport := range []string{"quic", "kcp", "xhttp"} {
				n := makeNode(typ, singbox.TransportSettings{Type: badTransport})
				if proxy := clashProxy(n, map[string]int{}); proxy != nil {
					t.Fatalf("%s transport %q should be skipped (nil), got %#v", typ, badTransport, proxy)
				}
			}
		}
		proxies, names := clashProxies([]node{
			makeNode("vless", singbox.TransportSettings{Type: "quic"}),
			makeNode("vless", singbox.TransportSettings{Type: "grpc", ServiceName: "ok"}),
		})
		if len(proxies) != 1 || len(names) != 1 || proxies[0]["network"] != "grpc" {
			t.Fatalf("clashProxies did not skip quic cleanly: proxies=%#v names=%#v", proxies, names)
		}
	})

	t.Run("skipped nodes do not consume unique proxy names", func(t *testing.T) {
		skippedQUIC := makeNode("vless", singbox.TransportSettings{Type: "quic"})
		skippedQUIC.name = "Edge"

		skippedHTTPPath := node{
			name:   "Edge",
			server: "edge.example.com",
			port:   8080,
			typ:    "http",
			settings: singbox.InboundSettings{
				HTTPPath: "/connect",
			},
		}

		skippedUnknown := makeNode("wireguard", singbox.TransportSettings{})
		skippedUnknown.name = "Edge"

		firstExportable := makeNode("vless", singbox.TransportSettings{Type: "grpc", ServiceName: "ok"})
		firstExportable.name = "Edge"

		secondExportable := makeNode("trojan", singbox.TransportSettings{Type: "ws", Path: "/ws"})
		secondExportable.name = "Edge"

		proxies, names := clashProxies([]node{
			skippedQUIC,
			skippedHTTPPath,
			skippedUnknown,
			firstExportable,
			secondExportable,
		})
		wantNames := []string{"Edge", "Edge-2"}
		if !reflect.DeepEqual(names, wantNames) {
			t.Fatalf("clashProxies names = %#v, want %#v (proxies=%#v)", names, wantNames, proxies)
		}
		if len(proxies) != 2 || proxies[0]["name"] != "Edge" || proxies[1]["name"] != "Edge-2" {
			t.Fatalf("unexpected exported proxy names: %#v", proxies)
		}
	})
}
