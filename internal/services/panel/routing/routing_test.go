package routing

import (
	"testing"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func TestRuntimePrivateOutboundTagRoundTrip(t *testing.T) {
	tag := RuntimePrivateOutboundTag(42, 7)
	if tag != "ufwd_u42_o7" {
		t.Fatalf("tag = %q, want ufwd_u42_o7", tag)
	}
	uid, oid, ok := ParseRuntimePrivateOutboundTag(tag)
	if !ok || uid != 42 || oid != 7 {
		t.Fatalf("parsed = (%d, %d, %v), want (42, 7, true)", uid, oid, ok)
	}
	for _, bad := range []string{"", "direct", "ufwd_u0_o1", "ufwd_u1_o0", "ufwd_u1", "ufwd_ua_o2"} {
		if _, _, ok := ParseRuntimePrivateOutboundTag(bad); ok {
			t.Fatalf("unexpected parse success for %q", bad)
		}
	}
}

func TestMergeLayeredRulesOrdering(t *testing.T) {
	const prefix = "__singbox_panel_forward__:"
	saved := []model.RouteRule{
		{Outbound: "sniff", Match: model.JSONText(`{"action":"sniff"}`)},
		{Outbound: "direct", Match: model.JSONText(`{"domain_suffix":["cn"]}`)},
		{Outbound: "block", Match: model.JSONText(`{"action":"reject","ip_is_private":true}`)},
		{Outbound: "stale", Match: model.JSONText(`{"auth_user":["__singbox_panel_forward__:1:1:abc"]}`)},
	}
	bypass := []model.RouteRule{{Outbound: "ufwd_u1_o1"}}
	fallback := []model.RouteRule{{Outbound: "ufwd_u1_o2"}}

	got := MergeLayeredRules(saved, bypass, fallback, prefix)
	want := []string{"sniff", "block", "ufwd_u1_o1", "direct", "ufwd_u1_o2"}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d (%+v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Outbound != want[i] {
			t.Fatalf("rule[%d] = %q, want %q", i, got[i].Outbound, want[i])
		}
	}
}
