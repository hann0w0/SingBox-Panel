package panel

import (
	"testing"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func TestManagedNodeNamesFollowServerName(t *testing.T) {
	db := testDB(t)
	hk := model.Server{Name: "🇭🇰 香港", AgentToken: "name-hk", Address: "hk.example.com"}
	jp := model.Server{Name: "日本", AgentToken: "name-jp", Address: "jp.example.com"}
	us := model.Server{Name: "美国", AgentToken: "name-us", Address: "us.example.com"}
	for _, srv := range []*model.Server{&hk, &jp, &us} {
		if err := db.Create(srv).Error; err != nil {
			t.Fatal(err)
		}
	}
	hkSS := model.Inbound{ServerID: hk.ID, Tag: "ss-in", Type: model.InboundShadowsocks, ListenPort: 20001, Enabled: true}
	jpVLESS := model.Inbound{ServerID: jp.ID, Tag: "vless-a1b2c3", Type: model.InboundVLESS, ListenPort: 20002, Enabled: true}
	jpTrojan := model.Inbound{ServerID: jp.ID, Tag: "trojan-cdn", Type: model.InboundTrojan, ListenPort: 20003, Enabled: true}
	usVLESS := model.Inbound{ServerID: us.ID, Tag: "vless-in", Type: model.InboundVLESS, ListenPort: 20004, Enabled: true}
	usTrojan := model.Inbound{ServerID: us.ID, Tag: "trojan-in", Type: model.InboundTrojan, ListenPort: 20005, Enabled: true}
	for _, ib := range []*model.Inbound{&hkSS, &jpVLESS, &jpTrojan, &usVLESS, &usTrojan} {
		if err := db.Create(ib).Error; err != nil {
			t.Fatal(err)
		}
	}
	// The user holds every inbound on 香港 and 日本 but only one of the two
	// inbounds on 美国, so 美国 contributes a single node to this subscription.
	user := model.User{
		Email: "name-user", Password: "unused", Role: model.RoleUser, Enabled: true,
		ServerIDs:  []uint{hk.ID, jp.ID, us.ID},
		InboundIDs: []uint{hkSS.ID, jpVLESS.ID, jpTrojan.ID, usTrojan.ID},
		SubToken:   "name-token",
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}

	nodes := (&App{db: db}).gatherNodes(&user)
	var got []string
	for _, n := range nodes {
		got = append(got, n.name)
	}
	want := []string{"🇭🇰 香港", "日本-VLESS", "日本-Trojan", "美国"}
	if len(got) != len(want) {
		t.Fatalf("node names = %q; want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("node names = %q; want %q", got, want)
		}
	}
}

func TestCompactNodeNamingWithForwardsAndSameProtocolPorts(t *testing.T) {
	db := testDB(t)
	single := model.Server{Name: "HK-Po0", AgentToken: "compact-hk", Address: "hk.example.com"}
	multi := model.Server{Name: "JP-Tokyo", AgentToken: "compact-jp", Address: "jp.example.com"}
	sameProto := model.Server{Name: "US-LA", AgentToken: "compact-us", Address: "us.example.com"}
	for _, srv := range []*model.Server{&single, &multi, &sameProto} {
		if err := db.Create(srv).Error; err != nil {
			t.Fatal(err)
		}
	}
	multiUserSettings := []byte(`{"multi_user":true,"method":"2022-blake3-aes-128-gcm","ss_server_psk":"MDEyMzQ1Njc4OWFiY2RlZg=="}`)
	vlessSettings := []byte(`{"multi_user":true}`)

	hkSS := model.Inbound{ServerID: single.ID, Tag: "po0hk-ss2022", Type: model.InboundShadowsocks, ListenPort: 61189, Enabled: true, Settings: multiUserSettings}
	jpSS := model.Inbound{ServerID: multi.ID, Tag: "jp-ss-custom", Type: model.InboundShadowsocks, ListenPort: 20001, Enabled: true, Settings: multiUserSettings}
	jpHY2 := model.Inbound{ServerID: multi.ID, Tag: "jp-hy2-custom", Type: model.InboundHysteria2, ListenPort: 20002, Enabled: true, Settings: vlessSettings}
	usV1 := model.Inbound{ServerID: sameProto.ID, Tag: "us-a", Type: model.InboundVLESS, ListenPort: 443, Enabled: true, Settings: vlessSettings}
	usV2 := model.Inbound{ServerID: sameProto.ID, Tag: "us-b", Type: model.InboundVLESS, ListenPort: 8443, Enabled: true, Settings: vlessSettings}
	for _, ib := range []*model.Inbound{&hkSS, &jpSS, &jpHY2, &usV1, &usV2} {
		if err := db.Create(ib).Error; err != nil {
			t.Fatal(err)
		}
	}
	user := model.User{
		Email: "compact-user", Password: "unused", Role: model.RoleUser, Enabled: true, ForwardingEnabled: true,
		ServerIDs:  []uint{single.ID, multi.ID, sameProto.ID},
		InboundIDs: []uint{hkSS.ID, jpSS.ID, jpHY2.ID, usV1.ID, usV2.ID},
		SubToken:   "compact-token",
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	landing := model.Outbound{
		ServerID: 0, OwnerUserID: user.ID, Tag: "HKT-1-1G", Type: "vless",
		Settings: []byte(`{"server":"hkt.example","server_port":40068,"uuid":"11111111-2222-4333-8444-555555555555"}`),
	}
	if err := db.Create(&landing).Error; err != nil {
		t.Fatal(err)
	}
	fwdSingle := model.UserForward{UserID: user.ID, ServerID: single.ID, InboundID: hkSS.ID, OutboundID: landing.ID}
	fwdMulti := model.UserForward{UserID: user.ID, ServerID: multi.ID, InboundID: jpSS.ID, OutboundID: landing.ID}
	for _, f := range []*model.UserForward{&fwdSingle, &fwdMulti} {
		if err := db.Create(f).Error; err != nil {
			t.Fatal(err)
		}
	}

	nodes := (&App{db: db}).gatherNodes(&user)
	got := make([]string, 0, len(nodes))
	for _, n := range nodes {
		got = append(got, n.name)
	}
	want := []string{
		"HK-Po0",
		"HK-Po0→HKT-1-1G",
		"JP-Tokyo-SS",
		"JP-Tokyo-HY2",
		"JP-Tokyo-SS→HKT-1-1G",
		"US-LA-VLESS-443",
		"US-LA-VLESS-8443",
	}
	if len(got) != len(want) {
		t.Fatalf("node names = %q; want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("node names = %q; want %q", got, want)
		}
	}
}
