package ddns

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAliyunEndpoint = "https://alidns.aliyuncs.com"
	aliyunVersion         = "2015-01-09"
)

type aliyunProvider struct {
	accessKeyID     string
	accessKeySecret string
	endpoint        string
	host            string
	client          *http.Client
}

func newAliyunProvider(creds Credentials, client *http.Client, allowHTTP bool) (*aliyunProvider, error) {
	ak := strings.TrimSpace(creds.AccessKeyID)
	sk := strings.TrimSpace(creds.AccessKeySecret)
	if ak == "" || sk == "" {
		return nil, fmt.Errorf("阿里云 DNS AccessKey ID 和 AccessKey Secret 不能为空")
	}
	ep := strings.TrimRight(strings.TrimSpace(creds.Endpoint), "/")
	if ep == "" {
		ep = defaultAliyunEndpoint
	}
	parsed, err := validateEndpointURL(ep, allowHTTP)
	if err != nil {
		return nil, fmt.Errorf("无效的阿里云 DNS 端点地址: %w", err)
	}
	return &aliyunProvider{
		accessKeyID:     ak,
		accessKeySecret: sk,
		endpoint:        ep,
		host:            parsed.Host,
		client:          client,
	}, nil
}

func (p *aliyunProvider) Type() string { return ProviderAliyun }

func randomNonce() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func percentEncode(s string) string {
	encoded := url.QueryEscape(s)
	encoded = strings.ReplaceAll(encoded, "+", "%20")
	encoded = strings.ReplaceAll(encoded, "*", "%2A")
	encoded = strings.ReplaceAll(encoded, "%7E", "~")
	return encoded
}

func canonicalQuery(params map[string]string) string {
	if len(params) == 0 {
		return ""
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, percentEncode(k)+"="+percentEncode(params[k]))
	}
	return strings.Join(parts, "&")
}

func (p *aliyunProvider) call(ctx context.Context, action string, params map[string]string, out any) error {
	now := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	nonce := randomNonce()
	payloadHash := sha256Hex(nil)
	query := canonicalQuery(params)

	headers := map[string]string{
		"host":                  p.host,
		"x-acs-action":          action,
		"x-acs-content-sha256":  payloadHash,
		"x-acs-date":            now,
		"x-acs-signature-nonce": nonce,
		"x-acs-version":         aliyunVersion,
	}
	headerKeys := make([]string, 0, len(headers))
	for k := range headers {
		headerKeys = append(headerKeys, k)
	}
	sort.Strings(headerKeys)
	var canonicalHeaders strings.Builder
	for _, k := range headerKeys {
		canonicalHeaders.WriteString(k)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(strings.TrimSpace(headers[k]))
		canonicalHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(headerKeys, ";")
	canonicalReq := fmt.Sprintf("POST\n/\n%s\n%s\n%s\n%s", query, canonicalHeaders.String(), signedHeaders, payloadHash)
	stringToSign := "ACS3-HMAC-SHA256\n" + sha256Hex([]byte(canonicalReq))
	signature := hex.EncodeToString(hmacSHA256([]byte(p.accessKeySecret), stringToSign))
	authHeader := fmt.Sprintf("ACS3-HMAC-SHA256 Credential=%s,SignedHeaders=%s,Signature=%s",
		p.accessKeyID, signedHeaders, signature)

	targetURL := p.endpoint + "/"
	if query != "" {
		targetURL += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, nil)
	if err != nil {
		return err
	}
	for k, v := range headers {
		if k == "host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	req.Header.Set("Authorization", authHeader)

	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("阿里云 DNS 请求失败: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return fmt.Errorf("读取阿里云 DNS 响应失败: %w", err)
	}
	var errCheck struct {
		Code    string `json:"Code"`
		Message string `json:"Message"`
	}
	if err := json.Unmarshal(data, &errCheck); err == nil && errCheck.Code != "" {
		return fmt.Errorf("阿里云 DNS 错误 [%s]: %s", errCheck.Code, errCheck.Message)
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("阿里云 DNS HTTP %d: %s", resp.StatusCode, truncateErrBody(data, maxDDNSErrorBodyBytes))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("解析阿里云 DNS 响应失败: %w", err)
		}
	}
	return nil
}

func (p *aliyunProvider) Validate(ctx context.Context) error {
	_, err := p.ListZones(ctx)
	return err
}

func (p *aliyunProvider) ListZones(ctx context.Context) ([]Zone, error) {
	const pageSize = 100
	var zones []Zone
	for page := 1; page <= 20; page++ {
		var resp struct {
			Domains struct {
				Domain []struct {
					DomainId   string `json:"DomainId"`
					DomainName string `json:"DomainName"`
				} `json:"Domain"`
			} `json:"Domains"`
		}
		if err := p.call(ctx, "DescribeDomains", map[string]string{
			"PageNumber": strconv.Itoa(page),
			"PageSize":   strconv.Itoa(pageSize),
		}, &resp); err != nil {
			return nil, err
		}
		for _, d := range resp.Domains.Domain {
			zones = append(zones, Zone{ID: d.DomainId, Name: NormalizeDomain(d.DomainName)})
		}
		if len(resp.Domains.Domain) < pageSize {
			break
		}
	}
	return zones, nil
}

func (p *aliyunProvider) UpsertRecord(ctx context.Context, req UpsertRequest) (RecordResult, error) {
	sub, zone, err := SplitDomain(req.Domain, req.Zone)
	if err != nil {
		return RecordResult{}, err
	}
	ttl := req.TTL
	if ttl <= 0 {
		ttl = 600
	}

	type aliRecord struct {
		RecordId string `json:"RecordId"`
		RR       string `json:"RR"`
		Type     string `json:"Type"`
		Value    string `json:"Value"`
		TTL      int    `json:"TTL"`
	}
	var matched *aliRecord
	const pageSize = 50
	for page := 1; page <= 20; page++ {
		var listResp struct {
			DomainRecords struct {
				Record []aliRecord `json:"Record"`
			} `json:"DomainRecords"`
		}
		if err := p.call(ctx, "DescribeDomainRecords", map[string]string{
			"DomainName": zone,
			"RRKeyWord":  sub,
			"Type":       req.RecordType,
			"SearchMode": "COMBINATION",
			"PageNumber": strconv.Itoa(page),
			"PageSize":   strconv.Itoa(pageSize),
		}, &listResp); err != nil {
			return RecordResult{}, err
		}
		for i := range listResp.DomainRecords.Record {
			rec := listResp.DomainRecords.Record[i]
			if !strings.EqualFold(rec.RR, sub) || !strings.EqualFold(rec.Type, req.RecordType) {
				continue
			}
			if req.RemoteID != "" && rec.RecordId == req.RemoteID {
				matched = &rec
				break
			}
			if matched == nil {
				copied := rec
				matched = &copied
			}
		}
		if (matched != nil && (req.RemoteID == "" || matched.RecordId == req.RemoteID)) || len(listResp.DomainRecords.Record) < pageSize {
			break
		}
	}
	if matched != nil {
		rec := *matched
		if strings.EqualFold(rec.Value, req.Value) && (req.TTL <= 0 || rec.TTL == ttl) {
			return RecordResult{RemoteID: rec.RecordId, Changed: false}, nil
		}
		var updResp struct {
			RecordId string `json:"RecordId"`
		}
		if err := p.call(ctx, "UpdateDomainRecord", map[string]string{
			"RecordId": rec.RecordId,
			"RR":       sub,
			"Type":     req.RecordType,
			"Value":    req.Value,
			"TTL":      strconv.Itoa(ttl),
		}, &updResp); err != nil {
			return RecordResult{}, err
		}
		id := updResp.RecordId
		if id == "" {
			id = rec.RecordId
		}
		return RecordResult{RemoteID: id, Changed: true}, nil
	}

	var addResp struct {
		RecordId string `json:"RecordId"`
	}
	if err := p.call(ctx, "AddDomainRecord", map[string]string{
		"DomainName": zone,
		"RR":         sub,
		"Type":       req.RecordType,
		"Value":      req.Value,
		"TTL":        strconv.Itoa(ttl),
	}, &addResp); err != nil {
		return RecordResult{}, err
	}
	return RecordResult{RemoteID: addResp.RecordId, Changed: true}, nil
}

func (p *aliyunProvider) DeleteRecord(ctx context.Context, req DeleteRequest) error {
	sub, zone, err := SplitDomain(req.Domain, req.Zone)
	if err != nil {
		return err
	}
	recordID := strings.TrimSpace(req.RemoteID)
	if recordID == "" {
		const pageSize = 50
		for page := 1; page <= 20 && recordID == ""; page++ {
			var listResp struct {
				DomainRecords struct {
					Record []struct {
						RecordId string `json:"RecordId"`
						RR       string `json:"RR"`
						Type     string `json:"Type"`
					} `json:"Record"`
				} `json:"DomainRecords"`
			}
			if err := p.call(ctx, "DescribeDomainRecords", map[string]string{
				"DomainName": zone,
				"RRKeyWord":  sub,
				"Type":       req.RecordType,
				"SearchMode": "COMBINATION",
				"PageNumber": strconv.Itoa(page),
				"PageSize":   strconv.Itoa(pageSize),
			}, &listResp); err != nil {
				return err
			}
			for _, rec := range listResp.DomainRecords.Record {
				if strings.EqualFold(rec.RR, sub) && strings.EqualFold(rec.Type, req.RecordType) {
					recordID = rec.RecordId
					break
				}
			}
			if len(listResp.DomainRecords.Record) < pageSize {
				break
			}
		}
		if recordID == "" {
			return nil
		}
	}
	err = p.call(ctx, "DeleteDomainRecord", map[string]string{"RecordId": recordID}, nil)
	if err != nil && strings.Contains(err.Error(), "EntityNotExist.DomainRecord") {
		return nil
	}
	return err
}
