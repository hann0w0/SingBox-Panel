package panel

import (
	"fmt"
	"strings"

	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

func regionFromName(name string) string {
	const base = 0x1F1E6
	runes := []rune(name)
	for i := 0; i+1 < len(runes); i++ {
		a, b := runes[i], runes[i+1]
		if a >= base && a <= base+25 && b >= base && b <= base+25 {
			return string(rune('A'+(a-base))) + string(rune('A'+(b-base)))
		}
	}
	return ""
}

// nameServerNodes names the panel-managed nodes one server contributes to a
// node list. A server's only node is named after the server alone; when the
// same server contributes multiple nodes, a compact protocol short name is
// appended (<server>-<proto>), and the client port is added when multiple
// nodes on that server share the same protocol (<server>-<proto>-<port>).
func nameServerNodes(serverName string, nodes []node) {
	serverName = strings.TrimSpace(serverName)
	if len(nodes) == 1 && serverName != "" {
		nodes[0].name = serverName
		return
	}
	protoCounts := make(map[string]int, len(nodes))
	for _, n := range nodes {
		protoCounts[strings.ToLower(strings.TrimSpace(n.typ))]++
	}
	for i := range nodes {
		base := formatNodeDisplayName(serverName, nodes[i].typ)
		protoKey := strings.ToLower(strings.TrimSpace(nodes[i].typ))
		if protoCounts[protoKey] > 1 && nodes[i].port > 0 {
			nodes[i].name = fmt.Sprintf("%s-%d", base, nodes[i].port)
			continue
		}
		nodes[i].name = base
	}
}

func formatNodeDisplayName(serverName, typ string) string {
	serverName = strings.TrimSpace(serverName)
	proto := formatProtocolDisplayName(typ)
	if serverName == "" {
		return proto
	}
	if proto == "" {
		return serverName
	}
	return serverName + "-" + proto
}

func formatForwardDisplayName(entryName, outboundTag, remark string) string {
	entryName = strings.TrimSpace(entryName)
	outboundTag = strings.TrimSpace(outboundTag)
	if remark = strings.TrimSpace(remark); remark != "" {
		if entryName != "" {
			return entryName + "→" + remark
		}
		return remark
	}
	if entryName == "" {
		return outboundTag
	}
	if outboundTag == "" {
		return entryName
	}
	return entryName + "→" + outboundTag
}

func formatProtocolDisplayName(typ string) string {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "shadowsocks":
		return "SS"
	case "socks":
		return "SOCKS5"
	case "http":
		return "HTTP"
	case "vless":
		return "VLESS"
	case "vmess":
		return "VMess"
	case "trojan":
		return "Trojan"
	case "hysteria2":
		return "HY2"
	case "hysteria":
		return "HY"
	case "mixed":
		return "Mixed"
	case "tuic":
		return "TUIC"
	case "anytls":
		return "AnyTLS"
	case "snell":
		return "Snell"
	default:
		return strings.ToUpper(strings.TrimSpace(typ))
	}
}

func (n node) getUserIdentity() singbox.ProxyUser {
	identity := n.user
	if identity.Name == "" && identity.Username == "" && identity.UUID == "" && identity.Password == "" {
		identity = n.settings.SingleUserIdentity()
	}
	return identity
}

func (n node) sniHost() string {
	if n.sniFallback != "" {
		return n.sniFallback
	}
	return n.server
}

func (n node) clientNode() singbox.ClientNode {
	return singbox.ClientNode{
		Name:        n.name,
		Server:      n.server,
		ServerPort:  n.port,
		Type:        n.typ,
		Settings:    n.settings,
		User:        n.getUserIdentity(),
		SNIFallback: n.sniFallback,
	}
}

// writeLinks emits one share URI per line (Shadowrocket and friends accept
// plain text; base64 only makes the output unreadable).
