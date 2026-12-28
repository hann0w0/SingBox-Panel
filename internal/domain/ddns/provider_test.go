package ddns

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSplitDomain(t *testing.T) {
	sub, zone, err := SplitDomain("jp1.node.example.com.", "Example.COM")
	if err != nil || sub != "jp1.node" || zone != "example.com" {
		t.Fatalf("got (%q, %q, %v)", sub, zone, err)
	}
	sub, zone, err = SplitDomain("example.com", "example.com")
	if err != nil || sub != "@" || zone != "example.com" {
		t.Fatalf("apex got (%q, %q, %v)", sub, zone, err)
	}
	if _, _, err := SplitDomain("other.net", "example.com"); err == nil {
		t.Fatal("expected mismatch zone error")
	}
}

func TestCloudflareProviderLifecycle(t *testing.T) {
	var records []cfRecord
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cf-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"bad token"}]}`))
			return
		}
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/zones") && !strings.Contains(r.URL.Path, "/dns_records"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"result":  []map[string]any{{"id": "z1", "name": "example.com"}},
			})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/dns_records"):
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": records})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/dns_records"):
			var body cfRecord
			_ = json.NewDecoder(r.Body).Decode(&body)
			body.ID = "rec-1"
			records = []cfRecord{body}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": body})
		case r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/dns_records/rec-1"):
			var body cfRecord
			_ = json.NewDecoder(r.Body).Decode(&body)
			body.ID = "rec-1"
			records = []cfRecord{body}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": body})
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/dns_records/rec-1"):
			records = nil
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": "rec-1"}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p, err := NewProvider(ProviderCloudflare, Credentials{APIToken: "cf-token", Endpoint: srv.URL}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	zones, err := p.ListZones(ctx)
	if err != nil || len(zones) != 1 || zones[0].Name != "example.com" {
		t.Fatalf("ListZones = %+v, err=%v", zones, err)
	}
	res, err := p.UpsertRecord(ctx, UpsertRequest{Zone: "example.com", Domain: "jp.example.com", RecordType: "A", Value: "198.51.100.1"})
	if err != nil || !res.Changed || res.RemoteID != "rec-1" {
		t.Fatalf("Create = %+v, err=%v", res, err)
	}
	res, err = p.UpsertRecord(ctx, UpsertRequest{Zone: "example.com", Domain: "jp.example.com", RecordType: "A", Value: "198.51.100.1"})
	if err != nil || res.Changed {
		t.Fatalf("Idempotent = %+v, err=%v", res, err)
	}
	res, err = p.UpsertRecord(ctx, UpsertRequest{Zone: "example.com", Domain: "jp.example.com", RecordType: "A", Value: "198.51.100.2"})
	if err != nil || !res.Changed {
		t.Fatalf("Update = %+v, err=%v", res, err)
	}
	if err := p.DeleteRecord(ctx, DeleteRequest{Zone: "example.com", Domain: "jp.example.com", RecordType: "A", RemoteID: "rec-1"}); err != nil {
		t.Fatalf("Delete err=%v", err)
	}
}

func TestDNSPodAliyunHuaweiProviders(t *testing.T) {
	ctx := context.Background()

	// Tencent DNSPod
	dpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "TC3-HMAC-SHA256 ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Header.Get("X-TC-Action") {
		case "DescribeDomainList":
			_, _ = w.Write([]byte(`{"Response":{"DomainList":[{"DomainId":11,"Name":"example.com"}]}}`))
		case "DescribeRecordList":
			_, _ = w.Write([]byte(`{"Response":{"Error":{"Code":"ResourceNotFound.NoDataOfRecord","Message":"none"}}}`))
		case "CreateRecord":
			_, _ = w.Write([]byte(`{"Response":{"RecordId":99}}`))
		}
	}))
	defer dpSrv.Close()
	dp, err := NewProvider(ProviderDNSPod, Credentials{SecretID: "sid", SecretKey: "skey", Endpoint: dpSrv.URL}, dpSrv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := dp.Validate(ctx); err != nil {
		t.Fatalf("dnspod validate: %v", err)
	}
	if res, err := dp.UpsertRecord(ctx, UpsertRequest{Zone: "example.com", Domain: "a.example.com", RecordType: "A", Value: "198.51.100.9"}); err != nil || !res.Changed || res.RemoteID != "99" {
		t.Fatalf("dnspod upsert: %+v, %v", res, err)
	}

	// Aliyun DNS
	aliSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "ACS3-HMAC-SHA256 ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Header.Get("x-acs-action") {
		case "DescribeDomains":
			_, _ = w.Write([]byte(`{"Domains":{"Domain":[{"DomainId":"d1","DomainName":"example.com"}]}}`))
		case "DescribeDomainRecords":
			_, _ = w.Write([]byte(`{"DomainRecords":{"Record":[]}}`))
		case "AddDomainRecord":
			_, _ = w.Write([]byte(`{"RecordId":"ali-1"}`))
		}
	}))
	defer aliSrv.Close()
	ali, err := NewProvider(ProviderAliyun, Credentials{AccessKeyID: "ak", AccessKeySecret: "sk", Endpoint: aliSrv.URL}, aliSrv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := ali.Validate(ctx); err != nil {
		t.Fatalf("aliyun validate: %v", err)
	}
	if res, err := ali.UpsertRecord(ctx, UpsertRequest{Zone: "example.com", Domain: "b.example.com", RecordType: "AAAA", Value: "2001:db8::1"}); err != nil || !res.Changed || res.RemoteID != "ali-1" {
		t.Fatalf("aliyun upsert: %+v, %v", res, err)
	}

	// Huawei Cloud DNS
	hwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "SDK-HMAC-SHA256 ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v2/zones":
			_, _ = w.Write([]byte(`{"zones":[{"id":"hwz1","name":"example.com."}]}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/recordsets"):
			_, _ = w.Write([]byte(`{"recordsets":[]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/recordsets"):
			_, _ = w.Write([]byte(`{"id":"hw-r1","name":"c.example.com.","type":"A","ttl":300,"records":["198.51.100.3"]}`))
		}
	}))
	defer hwSrv.Close()
	hw, err := NewProvider(ProviderHuaweiCloud, Credentials{AccessKey: "ak", Secret: "sk", Endpoint: hwSrv.URL}, hwSrv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := hw.Validate(ctx); err != nil {
		t.Fatalf("huawei validate: %v", err)
	}
	if res, err := hw.UpsertRecord(ctx, UpsertRequest{Zone: "example.com", Domain: "c.example.com", RecordType: "A", Value: "198.51.100.3"}); err != nil || !res.Changed || res.RemoteID != "hw-r1" {
		t.Fatalf("huawei upsert: %+v, %v", res, err)
	}
}
