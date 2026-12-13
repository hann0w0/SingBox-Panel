package agent

import (
	"os"
	"strconv"
	"strings"
)

var virtualInterfacePrefixes = []string{
	"docker",
	"veth",
	"br-",
	"virbr",
	"cni",
	"flannel",
	"kube",
	"cali",
	"tun",
	"tap",
	"wg",
	"tailscale",
	"utun",
	"sing",
	"dummy",
	"sit",
	"gre",
	"ip6tnl",
	"ip6gre",
	"ifb",
	"lo:",
	"zt",
	"warp",
	"cloudflare",
	"podman",
	"lxc",
	"lxd",
	"incus",
	"ovs",
	"vnet",
}

// isVirtualInterface reports whether a Linux network interface name belongs to
// a loopback, container, bridge, tunnel, or other virtual device that should be
// excluded from whole-host traffic accounting to prevent double counting.
func isVirtualInterface(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" || n == "lo" {
		return true
	}
	for _, prefix := range virtualInterfacePrefixes {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

type interfaceCounters struct {
	Upload   uint64 `json:"upload"`
	Download uint64 `json:"download"`
}

type hostCounters map[string]interfaceCounters

func parseProcNetDev(raw string) hostCounters {
	counters := make(hostCounters)
	lines := strings.Split(raw, "\n")
	for i, line := range lines {
		if i < 2 {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		iface := strings.TrimSpace(line[:colon])
		if isVirtualInterface(iface) {
			continue
		}
		fields := strings.Fields(line[colon+1:])
		if len(fields) < 9 {
			continue
		}
		rxBytes, rxErr := strconv.ParseUint(fields[0], 10, 64)
		txBytes, txErr := strconv.ParseUint(fields[8], 10, 64)
		if rxErr != nil || txErr != nil {
			continue
		}
		counters[iface] = interfaceCounters{Upload: txBytes, Download: rxBytes}
	}
	return counters
}

func readHostNetDev() hostCounters {
	raw, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return nil
	}
	return parseProcNetDev(string(raw))
}
