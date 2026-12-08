package agent

import (
	"os"
	"sort"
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

// parseProcNetDev parses /proc/net/dev and aggregates TX (upload) and RX
// (download) byte counters across all non-virtual interfaces.
func parseProcNetDev(raw string) (uploadTotal, downloadTotal uint64, interfaces []string, ok bool) {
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
		downloadTotal += rxBytes
		uploadTotal += txBytes
		interfaces = append(interfaces, iface)
	}
	if len(interfaces) == 0 {
		return 0, 0, nil, false
	}
	sort.Strings(interfaces)
	return uploadTotal, downloadTotal, interfaces, true
}

func readHostNetDev() (uploadTotal, downloadTotal uint64, interfaces []string, ok bool) {
	raw, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return 0, 0, nil, false
	}
	return parseProcNetDev(string(raw))
}
