package panel

import "testing"

func TestIsLoopbackOrUnspecifiedHost(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"127.255.255.254",
		"::1",
		"[::1]",
		"::ffff:127.0.0.1",
		"localhost",
		"sub.localhost.",
		"0.0.0.0",
		"0.1.2.3",
		"0.255.255.255",
		"::ffff:0.1.2.3",
		"[::ffff:0.1.2.3]",
		"::",
		"[::]",
		"0",
		"0.1",
		"127.1",
		"0177.0.0.1",
		"2130706433",
		"0x7f000001",
	}
	for _, host := range blocked {
		if !isLoopbackOrUnspecifiedHost(host) {
			t.Fatalf("expected host %q to be rejected as loopback/unspecified/ambiguous", host)
		}
	}

	allowed := []string{
		"",
		"1.1.1.1",
		"10.0.0.1",
		"192.168.1.1",
		"100.64.0.1",
		"2606:4700:4700::1111",
		"example.com",
		"node1.example.com.",
	}
	for _, host := range allowed {
		if isLoopbackOrUnspecifiedHost(host) {
			t.Fatalf("expected host %q to be allowed", host)
		}
	}
}
