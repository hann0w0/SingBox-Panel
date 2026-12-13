package agent

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

func TestParseProcNetDevExcludesVirtualInterfaces(t *testing.T) {
	sample := `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 1000000    1000    0    0    0     0          0         0  1000000    1000    0    0    0     0       0          0
  eth0: 5000000    5000    0    0    0     0          0         0  3000000    3000    0    0    0     0       0          0
 ens18: 2000000    2000    0    0    0     0          0         0  1000000    1000    0    0    0     0       0          0
docker0: 999999     999    0    0    0     0          0         0   999999     999    0    0    0     0       0          0
veth3a1b: 888888    888    0    0    0     0          0         0   888888     888    0    0    0     0       0          0
br-1234: 777777     777    0    0    0     0          0         0   777777     777    0    0    0     0       0          0
  tun0: 666666      666    0    0    0     0          0         0   666666     666    0    0    0     0       0          0
   wg0: 555555      555    0    0    0     0          0         0   555555     555    0    0    0     0       0          0
tailscale0: 444444  444    0    0    0     0          0         0   444444     444    0    0    0     0       0          0
sing-tun: 333333    333    0    0    0     0          0         0   333333     333    0    0    0     0       0          0
`
	counters := parseProcNetDev(sample)
	if len(counters) != 2 || counters["eth0"] != (interfaceCounters{3000000, 5000000}) || counters["ens18"] != (interfaceCounters{1000000, 2000000}) {
		t.Fatalf("unexpected counters: %v", counters)
	}
}

func TestHostNetTopologyChanges(t *testing.T) {
	s := newTrafficSampler()
	now := time.Now().UTC().Truncate(time.Minute)
	s.ingestHostNet(hostCounters{"a": {9000, 18000}, "b": {1000, 2000}}, now)
	s.ingestHostNet(hostCounters{"a": {9010, 18020}}, now.Add(time.Second))
	s.ingestHostNet(hostCounters{"a": {9020, 18040}, "b": {5000, 8000}}, now.Add(2*time.Second))
	s.ingestHostNet(hostCounters{"a": {10, 18060}, "b": {5000, 8000}}, now.Add(3*time.Second))
	b := s.accountingSnapshot().Report.Buckets[0]
	if b.HostUpload != 30 || b.HostDownload != 60 || b.HostUploadRate != 10 || b.HostDownloadRate != 20 {
		t.Fatalf("unexpected traffic: %+v", b)
	}
}

func TestIsVirtualInterfaceKeepsOpenVZVenet(t *testing.T) {
	if isVirtualInterface("venet0") {
		t.Fatal("venet0 should not be treated as excluded virtual interface")
	}
	for _, name := range []string{"lo", "docker0", "veth12ab", "br-abcd", "tun0", "wg0", "tailscale0", "utun3", "sing0", "dummy0"} {
		if !isVirtualInterface(name) {
			t.Fatalf("expected %q to be excluded as virtual interface", name)
		}
	}
}

func TestTrafficSamplerHostNetIndependentOfSingbox(t *testing.T) {
	s := newTrafficSampler()
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	s.ingestHostNet(hostCounters{"eth0": {1000, 2000}}, base)
	s.ingestHostNet(hostCounters{"eth0": {4000, 12000}}, base.Add(2*time.Second))

	snap := s.accountingSnapshot()
	if snap == nil {
		t.Fatal("expected accountingSnapshot when host net is available")
	}
	if !snap.Unavailable {
		t.Fatal("expected sing-box traffic Unavailable=true when Clash API has no samples")
	}
	if !snap.HostAvailable {
		t.Fatal("expected HostAvailable=true")
	}
	if snap.HostUploadRate != 1500 || snap.HostDownloadRate != 5000 {
		t.Fatalf("unexpected host rates: up=%d down=%d", snap.HostUploadRate, snap.HostDownloadRate)
	}
	if snap.Report == nil || len(snap.Report.Buckets) != 1 {
		t.Fatalf("expected 1 report bucket, got %+v", snap.Report)
	}
	b := snap.Report.Buckets[0]
	if b.HostUpload != 3000 || b.HostDownload != 10000 {
		t.Fatalf("unexpected bucket host deltas: up=%d down=%d", b.HostUpload, b.HostDownload)
	}

	// Counter reset (e.g. host reboot): new counters become delta from 0.
	s.ingestHostNet(hostCounters{"eth0": {500, 800}}, base.Add(4*time.Second))
	s.acknowledgeReport(protocol.TrafficAck{Session: snap.Report.Session, Sequence: snap.Report.Sequence})
	snap2 := s.accountingSnapshot()
	if snap2 == nil || snap2.Report == nil || len(snap2.Report.Buckets) != 1 {
		t.Fatalf("expected second report bucket, got %+v", snap2)
	}
	if snap2.Report.Buckets[0].HostUpload != 500 || snap2.Report.Buckets[0].HostDownload != 800 {
		t.Fatalf("unexpected post-reset deltas: %+v", snap2.Report.Buckets[0])
	}
}

func TestTrafficSamplerHostSpoolRoundTrip(t *testing.T) {
	dir := t.TempDir()
	spool := filepath.Join(dir, "spool.json")
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	s1 := newTrafficSampler()
	s1.spoolPath = spool
	s1.ingestHostNet(hostCounters{"eth0": {10000, 20000}}, base)
	if err := s1.saveSpool(); err != nil {
		t.Fatalf("saveSpool: %v", err)
	}

	s2 := newTrafficSampler()
	s2.spoolPath = spool
	if err := s2.loadSpool(); err != nil {
		t.Fatalf("loadSpool: %v", err)
	}
	s2.ingestHostNet(hostCounters{"eth0": {15000, 30000}}, base.Add(5*time.Second))
	snap := s2.accountingSnapshot()
	if snap == nil || snap.Report == nil || len(snap.Report.Buckets) != 1 {
		t.Fatalf("expected bucket after spool reload, got %+v", snap)
	}
	if snap.Report.Buckets[0].HostUpload != 5000 || snap.Report.Buckets[0].HostDownload != 10000 {
		t.Fatalf("unexpected deltas after spool reload: %+v", snap.Report.Buckets[0])
	}
}

func TestParseCPUModelAndVirtualizationHint(t *testing.T) {
	cpuinfo := `processor	: 0
vendor_id	: GenuineIntel
model name	: Intel(R) Xeon(R)   Platinum 8259CL CPU @ 2.50GHz
`
	if got := parseCPUModel(cpuinfo); got != "Intel(R) Xeon(R) Platinum 8259CL CPU @ 2.50GHz" {
		t.Fatalf("unexpected CPU model: %q", got)
	}
	if got := parseVirtualizationHint("KVM/QEMU"); got != "KVM" {
		t.Fatalf("unexpected virt: %q", got)
	}
	if got := parseVirtualizationHint("VMware Virtual Platform"); got != "VMware" {
		t.Fatalf("unexpected virt: %q", got)
	}
	idle, total, ok := parseProcStatLine("cpu  100 20 30 400 50 0 0 0 0 0")
	if !ok || idle != 450 || total != 600 {
		t.Fatalf("unexpected proc stat parse: idle=%d total=%d ok=%v", idle, total, ok)
	}
}
