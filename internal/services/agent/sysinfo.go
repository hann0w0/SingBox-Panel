package agent

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var publicIPv4Endpoints = []string{
	"https://api4.ipify.org",
	"https://ipv4.icanhazip.com",
}

type publicAddresses struct {
	IPv4 *string
	IPv6 *string
}

func detectPublicAddresses(ctx context.Context) publicAddresses {
	var addresses publicAddresses
	var probes sync.WaitGroup
	probes.Add(2)
	go func() {
		defer probes.Done()
		if address := DetectPublicIPv4(ctx); address != "" {
			addresses.IPv4 = &address
		}
	}()
	go func() {
		defer probes.Done()
		if address, err := detectLocalIPv6(ctx); err == nil {
			addresses.IPv6 = &address
		}
	}()
	probes.Wait()
	return addresses
}

func selectLocalIPv6(candidates []netip.Addr, preferred netip.Addr) string {
	available := make([]netip.Addr, 0, len(candidates))
	for _, address := range candidates {
		if usablePublicAddress(address, true) {
			if address == preferred {
				return address.String()
			}
			available = append(available, address)
		}
	}
	slices.SortFunc(available, func(left, right netip.Addr) int { return left.Compare(right) })
	if len(available) == 0 {
		return ""
	}
	return available[0].String()
}

func detectLocalIPv6(ctx context.Context) (string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	var candidates []netip.Addr
	for _, network := range interfaces {
		if network.Flags&net.FlagUp == 0 || network.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := network.Addrs()
		if err != nil {
			return "", err
		}
		for _, value := range addresses {
			if prefix, err := netip.ParsePrefix(value.String()); err == nil {
				candidates = append(candidates, prefix.Addr())
			}
		}
	}
	preferred := netip.Addr{}
	dialer := net.Dialer{Timeout: 500 * time.Millisecond}
	if connection, err := dialer.DialContext(ctx, "udp6", "[2606:4700:4700::1111]:53"); err == nil {
		if local, ok := connection.LocalAddr().(*net.UDPAddr); ok {
			preferred = local.AddrPort().Addr()
		}
		connection.Close()
	}
	return selectLocalIPv6(candidates, preferred), nil
}

func usablePublicAddress(address netip.Addr, ipv6 bool) bool {
	return address.IsValid() && address.Is6() == ipv6 && !address.Is4In6() && address.IsGlobalUnicast() && !address.IsPrivate() && address.Zone() == ""
}

// SysInfo is a snapshot of host metrics reported to the panel.
type SysInfo struct {
	Hostname       string
	OS             string
	Arch           string
	Kernel         string
	CPUModel       string
	CPUCores       int
	Virtualization string
	Load1          float64
	CPUPercent     float64
	MemUsed        uint64
	MemTotal       uint64
	SwapUsed       uint64
	SwapTotal      uint64
	DiskUsed       uint64
	DiskTotal      uint64
	Uptime         int64
}

var (
	staticSysInfoOnce      sync.Once
	staticSysHostname      string
	staticSysOS            string
	staticSysKernel        string
	staticSysCPUModel      string
	staticSysCPUCores      int
	staticSysVirtualization string

	cpuSamplerMu    sync.Mutex
	cpuPrevIdle     uint64
	cpuPrevTotal    uint64
	cpuLastPercent  float64
)

func loadStaticSysInfo(ctx context.Context) (hostname, osName, kernel, cpuModel string, cpuCores int, virt string) {
	staticSysInfoOnce.Do(func() {
		staticSysHostname, _ = os.Hostname()
		staticSysOS = osPrettyName()
		if raw, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
			staticSysKernel = strings.TrimSpace(string(raw))
		}
		if staticSysKernel == "" {
			if out, err := run(ctx, "uname", "-r"); err == nil {
				staticSysKernel = strings.TrimSpace(out)
			}
		}
		staticSysCPUModel = cpuModelName(ctx)
		staticSysCPUCores = runtime.NumCPU()
		staticSysVirtualization = detectVirtualization()
	})
	return staticSysHostname, staticSysOS, staticSysKernel, staticSysCPUModel, staticSysCPUCores, staticSysVirtualization
}

// CollectSysInfo gathers host metrics (Linux /proc; degrades gracefully elsewhere).
func CollectSysInfo(ctx context.Context) SysInfo {
	hostname, osName, kernel, cpuModel, cpuCores, virt := loadStaticSysInfo(ctx)
	memUsed, memTotal, swapUsed, swapTotal := memAndSwapInfo()
	diskUsed, diskTotal := diskUsageRoot()
	si := SysInfo{
		Hostname:       hostname,
		OS:             osName,
		Arch:           runtime.GOARCH,
		Kernel:         kernel,
		CPUModel:       cpuModel,
		CPUCores:       cpuCores,
		Virtualization: virt,
		Load1:          loadAvg1(),
		CPUPercent:     sampleCPUPercent(),
		MemUsed:        memUsed,
		MemTotal:       memTotal,
		SwapUsed:       swapUsed,
		SwapTotal:      swapTotal,
		DiskUsed:       diskUsed,
		DiskTotal:      diskTotal,
		Uptime:         uptimeSeconds(),
	}
	return si
}

// DetectPublicIPv4 asks IPv4-only endpoints for the host's public address.
// The WebSocket itself may prefer IPv6, so its observed source address is not
// a reliable way to populate the panel's default IPv4 display.
func DetectPublicIPv4(ctx context.Context) string {
	return detectPublicIPv4From(ctx, publicIPv4Endpoints)
}

func detectPublicIPv4From(ctx context.Context, endpoints []string) string {
	return detectPublicAddressFrom(ctx, endpoints, false)
}

func detectPublicAddressFrom(ctx context.Context, endpoints []string, ipv6 bool) string {
	network := "tcp4"
	if ipv6 {
		network = "tcp6"
	}
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _ string, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, address)
		},
		TLSHandshakeTimeout: 2 * time.Second,
		ForceAttemptHTTP2:   true,
		DisableKeepAlives:   true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}

	for _, endpoint := range endpoints {
		reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			cancel()
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 64))
		resp.Body.Close()
		cancel()
		if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			continue
		}
		addr, err := netip.ParseAddr(strings.TrimSpace(string(raw)))
		if err == nil && usablePublicAddress(addr, ipv6) {
			return addr.String()
		}
	}
	return ""
}

func osPrettyName() string {
	raw, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return runtime.GOOS
	}
	if name := parseOSPrettyName(string(raw)); name != "" {
		return name
	}
	return runtime.GOOS
}

func parseOSPrettyName(raw string) string {
	var fallbackName string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			if trimmed := strings.Trim(v, `"'`); trimmed != "" {
				return trimmed
			}
		}
		if fallbackName == "" {
			if v, ok := strings.CutPrefix(line, "NAME="); ok {
				fallbackName = strings.Trim(v, `"'`)
			}
		}
	}
	return fallbackName
}

func loadAvg1() float64 {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(fields[0], 64)
	return v
}

func memInfo() (used, total uint64) {
	used, total, _, _ = memAndSwapInfo()
	return used, total
}

func memAndSwapInfo() (memUsed, memTotal, swapUsed, swapTotal uint64) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0, 0, 0
	}
	defer f.Close()
	var memAvail, swapFree uint64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			memTotal, _ = strconv.ParseUint(fields[1], 10, 64)
		case "MemAvailable:":
			memAvail, _ = strconv.ParseUint(fields[1], 10, 64)
		case "SwapTotal:":
			swapTotal, _ = strconv.ParseUint(fields[1], 10, 64)
		case "SwapFree:":
			swapFree, _ = strconv.ParseUint(fields[1], 10, 64)
		}
	}
	// values are in kB.
	memTotal *= 1024
	memAvail *= 1024
	if memAvail > memTotal {
		memAvail = memTotal
	}
	swapTotal *= 1024
	swapFree *= 1024
	if swapFree > swapTotal {
		swapFree = swapTotal
	}
	return memTotal - memAvail, memTotal, swapTotal - swapFree, swapTotal
}

func sampleCPUPercent() float64 {
	idle, total, ok := readProcStatCPU()
	if !ok {
		return 0
	}
	cpuSamplerMu.Lock()
	defer cpuSamplerMu.Unlock()
	if cpuPrevTotal != 0 && total > cpuPrevTotal {
		dt := total - cpuPrevTotal
		var di uint64
		if idle >= cpuPrevIdle {
			di = idle - cpuPrevIdle
		}
		if di > dt {
			di = dt
		}
		if dt > 0 {
			cpuLastPercent = 100 * float64(dt-di) / float64(dt)
		}
	}
	cpuPrevIdle = idle
	cpuPrevTotal = total
	return cpuLastPercent
}

func readProcStatCPU() (idle, total uint64, ok bool) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return 0, 0, false
	}
	return parseProcStatLine(sc.Text())
}

func parseProcStatLine(line string) (idle, total uint64, ok bool) {
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, false
	}
	for i, s := range fields[1:] {
		v, _ := strconv.ParseUint(s, 10, 64)
		total += v
		if i == 3 || i == 4 { // idle + iowait
			idle += v
		}
	}
	return idle, total, true
}

func cpuModelName(ctx context.Context) string {
	var procCPUInfo string
	if raw, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		procCPUInfo = string(raw)
		if model := parseCPUModelDirect(procCPUInfo); model != "" {
			return model
		}
	}
	// On ARM64 Linux (e.g. Oracle Cloud Ampere Altra), /proc/cpuinfo omits "model name".
	// Prefer lscpu when installed (Ubuntu/Debian/RHEL), then fall back to ARM64
	// implementer/part decoding (works on minimal Alpine Linux without lscpu).
	if model := lscpuModelName(ctx); model != "" {
		return model
	}
	if procCPUInfo != "" {
		if model := parseARMCPUModel(procCPUInfo); model != "" {
			return model
		}
	}
	if raw, err := os.ReadFile("/proc/device-tree/model"); err == nil {
		if model := strings.TrimSpace(strings.TrimRight(string(raw), "\x00")); model != "" {
			return model
		}
	}
	return ""
}

func lscpuModelName(ctx context.Context) string {
	if runtime.GOOS != "linux" {
		return ""
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "lscpu")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return parseLscpuModel(string(out))
}

func parseLscpuModel(raw string) string {
	var modelName, biosModel string
	for _, line := range strings.Split(raw, "\n") {
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.Join(strings.Fields(strings.TrimSpace(val)), " ")
		if val == "" || val == "-" || strings.EqualFold(val, "unknown") {
			continue
		}
		switch key {
		case "bios model name":
			if biosModel == "" {
				biosModel = val
			}
		case "model name":
			if modelName == "" {
				modelName = val
			}
		}
	}
	if biosModel != "" {
		return biosModel
	}
	return modelName
}

func parseCPUModel(raw string) string {
	if model := parseCPUModelDirect(raw); model != "" {
		return model
	}
	return parseARMCPUModel(raw)
}

func parseCPUModelDirect(raw string) string {
	var fallback string
	for _, line := range strings.Split(raw, "\n") {
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.Join(strings.Fields(strings.TrimSpace(val)), " ")
		if val == "" {
			continue
		}
		if key == "model name" {
			return val
		}
		if fallback == "" && (key == "hardware" || key == "model" || key == "processor") {
			if _, err := strconv.Atoi(val); err != nil {
				fallback = val
			}
		}
	}
	return fallback
}

var armImplementers = map[uint64]string{
	0x41: "ARM",
	0x42: "Broadcom",
	0x43: "Cavium",
	0x44: "DEC",
	0x46: "Fujitsu",
	0x48: "HiSilicon",
	0x4e: "NVIDIA",
	0x50: "APM",
	0x51: "Qualcomm",
	0x53: "Samsung",
	0x56: "Marvell",
	0x61: "Apple",
	0x68: "Huami",
	0x69: "Intel",
	0x70: "Phytium",
	0xc0: "Ampere",
}

var armParts = map[uint64]map[uint64]string{
	0x41: {
		0xd03: "ARM Cortex-A53",
		0xd04: "ARM Cortex-A35",
		0xd05: "ARM Cortex-A55",
		0xd07: "ARM Cortex-A57",
		0xd08: "ARM Cortex-A72",
		0xd09: "ARM Cortex-A73",
		0xd0a: "ARM Cortex-A75",
		0xd0b: "ARM Cortex-A76",
		0xd0c: "ARM Neoverse-N1",
		0xd0d: "ARM Cortex-A77",
		0xd0e: "ARM Cortex-A76AE",
		0xd40: "ARM Neoverse-V1",
		0xd41: "ARM Cortex-A78",
		0xd44: "ARM Cortex-X1",
		0xd46: "ARM Cortex-A510",
		0xd47: "ARM Cortex-A710",
		0xd48: "ARM Cortex-X2",
		0xd49: "ARM Neoverse-N2",
		0xd4a: "ARM Neoverse-E1",
		0xd4d: "ARM Cortex-A715",
		0xd4e: "ARM Cortex-X3",
		0xd4f: "ARM Neoverse-V2",
	},
	0x48: {
		0xd01: "HiSilicon Kunpeng-920",
		0xd02: "HiSilicon Kunpeng-930",
	},
	0x4e: {
		0x003: "NVIDIA Denver",
		0x004: "NVIDIA Carmel",
	},
	0x51: {
		0x800: "Qualcomm Kryo",
		0xc00: "Qualcomm Falkor",
	},
	0xc0: {
		0xac3: "AmpereOne",
		0xac4: "AmpereOne M",
	},
}

func parseARMCPUModel(raw string) string {
	var implStr, partStr string
	for _, line := range strings.Split(raw, "\n") {
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		if key == "cpu implementer" && implStr == "" {
			implStr = val
		} else if key == "cpu part" && partStr == "" {
			partStr = val
		}
		if implStr != "" && partStr != "" {
			break
		}
	}
	if implStr == "" {
		return ""
	}
	impl, err := strconv.ParseUint(implStr, 0, 64)
	if err != nil {
		return ""
	}
	var part uint64
	hasPart := false
	if partStr != "" {
		if p, pErr := strconv.ParseUint(partStr, 0, 64); pErr == nil {
			part = p
			hasPart = true
		}
	}
	if hasPart {
		if byPart, ok := armParts[impl]; ok {
			if name, ok := byPart[part]; ok {
				return name
			}
		}
	}
	if vendor, ok := armImplementers[impl]; ok {
		if impl == 0x61 {
			return "Apple Silicon"
		}
		if hasPart {
			return fmt.Sprintf("%s (0x%x)", vendor, part)
		}
		return vendor
	}
	if hasPart {
		return fmt.Sprintf("ARM64 (0x%x/0x%x)", impl, part)
	}
	return ""
}

func detectVirtualization() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return "Docker"
	}
	if raw, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		if v := parseVirtualizationHint(string(raw)); v != "" {
			return v
		}
	}
	if _, err := os.Stat("/proc/vz"); err == nil {
		if _, bcErr := os.Stat("/proc/bc"); os.IsNotExist(bcErr) {
			return "OpenVZ"
		}
	}
	for _, path := range []string{
		"/sys/hypervisor/type",
		"/sys/class/dmi/id/product_name",
		"/sys/class/dmi/id/sys_vendor",
		"/sys/class/dmi/id/board_vendor",
	} {
		if raw, err := os.ReadFile(path); err == nil {
			if v := parseVirtualizationHint(string(raw)); v != "" {
				return v
			}
		}
	}
	if raw, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		if strings.Contains(strings.ToLower(string(raw)), "hypervisor") {
			return "VM"
		}
	}
	return "Bare Metal"
}

func parseVirtualizationHint(s string) string {
	lower := strings.ToLower(strings.TrimSpace(s))
	if lower == "" {
		return ""
	}
	switch {
	case strings.Contains(lower, "docker"):
		return "Docker"
	case strings.Contains(lower, "lxc"):
		return "LXC"
	case strings.Contains(lower, "openvz"):
		return "OpenVZ"
	case strings.Contains(lower, "vmware"):
		return "VMware"
	case strings.Contains(lower, "virtualbox"), strings.Contains(lower, "innotek"):
		return "VirtualBox"
	case strings.Contains(lower, "microsoft"), strings.Contains(lower, "hyper-v"):
		return "Hyper-V"
	case strings.Contains(lower, "xen"):
		return "Xen"
	case strings.Contains(lower, "kvm"), strings.Contains(lower, "qemu"), strings.Contains(lower, "bochs"),
		strings.Contains(lower, "openstack"), strings.Contains(lower, "alibaba"), strings.Contains(lower, "tencent"),
		strings.Contains(lower, "amazon"), strings.Contains(lower, "google"), strings.Contains(lower, "digitalocean"),
		strings.Contains(lower, "vultr"), strings.Contains(lower, "linode"), strings.Contains(lower, "hetzner"):
		return "KVM"
	default:
		return ""
	}
}

func uptimeSeconds() int64 {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(fields[0], 64)
	return int64(v)
}
