package agent

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProbeTCPAndHTTP(t *testing.T) {
	withLoopbackAllowed(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	ms, loss := probeLatency(context.Background(), "tcp", ln.Addr().String())
	if loss || ms < 0 {
		t.Fatalf("expected tcp probe success, got ms=%v loss=%v", ms, loss)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	ms, loss = probeLatency(context.Background(), "http", srv.URL)
	if loss || ms < 0 {
		t.Fatalf("expected http probe success, got ms=%v loss=%v", ms, loss)
	}
}

func TestParsePingTimeMs(t *testing.T) {
	linuxOut := `PING 1.1.1.1 (1.1.1.1) 56(84) bytes of data.
64 bytes from 1.1.1.1: icmp_seq=1 ttl=57 time=12.4 ms`
	ms, ok := parsePingTimeMs(linuxOut)
	if !ok || ms != 12.4 {
		t.Fatalf("got ms=%v ok=%v, want 12.4 true", ms, ok)
	}

	alpineBusyBoxOut := `PING 1.1.1.1 (1.1.1.1): 56 data bytes
64 bytes from 1.1.1.1: seq=0 ttl=57 time=14.230 ms`
	ms, ok = parsePingTimeMs(alpineBusyBoxOut)
	if !ok || ms != 14.23 {
		t.Fatalf("alpine busybox got ms=%v ok=%v, want 14.23 true", ms, ok)
	}
}

func TestIsSafeICMPHost(t *testing.T) {
	for _, valid := range []string{"1.1.1.1", "2606:4700:4700::1111", "example.com", "sub-1.example.co"} {
		if !isSafeICMPHost(valid) {
			t.Errorf("expected %q to be safe", valid)
		}
	}
	for _, invalid := range []string{"", "-i", "--flood", "1.1.1.1;id", "1.1.1.1 2.2.2.2", "host\nname"} {
		if isSafeICMPHost(invalid) {
			t.Errorf("expected %q to be rejected", invalid)
		}
	}
	if ms, loss := probeLatencyICMP(context.Background(), "-f"); !loss || ms >= 0 {
		t.Fatalf("expected flag-like target to fail immediately, got ms=%v loss=%v", ms, loss)
	}
}
