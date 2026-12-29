package ddns

import (
	"bytes"
	"context"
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

const defaultHuaweiCloudEndpoint = "https://dns.myhuaweicloud.com"

type huaweicloudProvider struct {
	accessKey string
	secretKey string
	endpoint  string
	host      string
	client    *http.Client
}

func newHuaweiCloudProvider(creds Credentials, client *http.Client, allowHTTP bool) (*huaweicloudProvider, error) {
	ak := strings.TrimSpace(creds.AccessKey)
	sk := strings.TrimSpace(creds.Secret)
	if ak == "" || sk == "" {
		return nil, fmt.Errorf("华为云 DNS Access Key (AK) 和 Secret Key (SK) 不能为空")
	}
	region := strings.TrimSpace(creds.Region)
	if err := validateRegion(region); err != nil {
		return nil, fmt.Errorf("无效的华为云区域: %w", err)
	}
	ep := strings.TrimRight(strings.TrimSpace(creds.Endpoint), "/")
	if ep == "" {
		if region != "" {
			ep = fmt.Sprintf("https://dns.%s.myhuaweicloud.com", strings.ToLower(region))
		} else {
			ep = defaultHuaweiCloudEndpoint
		}
	}
	parsed, err := validateEndpointURL(ep, allowHTTP)
	if err != nil {
		return nil, fmt.Errorf("无效的华为云 DNS 端点地址: %w", err)
	}
	return &huaweicloudProvider{
		accessKey: ak,
		secretKey: sk,
		endpoint:  ep,
		host:      parsed.Host,
		client:    client,
	}, nil
}

func (p *huaweicloudProvider) Type() string { return ProviderHuaweiCloud }

func (p *huaweicloudProvider) do(ctx context.Context, method, path string, query map[string]string, body any, out any) error {
	var rawBody []byte
	if body != nil {
		var err error
		rawBody, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}

	now := time.Now().UTC().Format("20060102T150405Z")
	canonicalPath := path
	if !strings.HasSuffix(canonicalPath, "/") {
		canonicalPath += "/"
	}
	qStr := canonicalQuery(query)
	headers := map[string]string{
		"content-type": "application/json",
		"host":         p.host,
		"x-sdk-date":   now,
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
	canonicalReq := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s",
		method, canonicalPath, qStr, canonicalHeaders.String(), signedHeaders, sha256Hex(rawBody))
	stringToSign := fmt.Sprintf("SDK-HMAC-SHA256\n%s\n%s", now, sha256Hex([]byte(canonicalReq)))
	signature := hex.EncodeToString(hmacSHA256([]byte(p.secretKey), stringToSign))
	authHeader := fmt.Sprintf("SDK-HMAC-SHA256 Access=%s, SignedHeaders=%s, Signature=%s",
		p.accessKey, signedHeaders, signature)

	targetURL := p.endpoint + path
	if qStr != "" {
		targetURL += "?" + qStr
	}
	var reader io.Reader
	if len(rawBody) > 0 {
		reader = bytes.NewReader(rawBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, reader)
	if err != nil {
		return err
	}
	req.Host = p.host
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Sdk-Date", now)
	req.Header.Set("Authorization", authHeader)

	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("华为云 DNS 请求失败: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return fmt.Errorf("读取华为云 DNS 响应失败: %w", err)
	}
	if resp.StatusCode >= 400 {
		var errCheck struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(data, &errCheck); err == nil && (errCheck.Code != "" || errCheck.Message != "") {
			return fmt.Errorf("华为云 DNS 错误 [%s]: %s", errCheck.Code, errCheck.Message)
		}
		return fmt.Errorf("华为云 DNS HTTP %d: %s", resp.StatusCode, truncateErrBody(data, maxDDNSErrorBodyBytes))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("解析华为云 DNS 响应失败: %w", err)
		}
	}
	return nil
}

func (p *huaweicloudProvider) Validate(ctx context.Context) error {
	_, err := p.ListZones(ctx)
	return err
}

func (p *huaweicloudProvider) ListZones(ctx context.Context) ([]Zone, error) {
	const pageLimit = 100
	var zones []Zone
	for page := 0; page < 20; page++ {
		var resp struct {
			Zones []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"zones"`
		}
		q := map[string]string{"type": "public", "limit": strconv.Itoa(pageLimit)}
		if page > 0 {
			q["offset"] = strconv.Itoa(page * pageLimit)
		}
		if err := p.do(ctx, http.MethodGet, "/v2/zones", q, nil, &resp); err != nil {
			return nil, err
		}
		for _, z := range resp.Zones {
			zones = append(zones, Zone{ID: z.ID, Name: NormalizeDomain(z.Name)})
		}
		if len(resp.Zones) < pageLimit {
			break
		}
	}
	return zones, nil
}

func (p *huaweicloudProvider) findZoneID(ctx context.Context, zone string) (string, error) {
	z := NormalizeDomain(zone)
	const pageLimit = 100
	for page := 0; page < 20; page++ {
		var resp struct {
			Zones []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"zones"`
		}
		q := map[string]string{"type": "public", "name": z, "search_mode": "equal", "limit": strconv.Itoa(pageLimit)}
		if page > 0 {
			q["offset"] = strconv.Itoa(page * pageLimit)
		}
		if err := p.do(ctx, http.MethodGet, "/v2/zones", q, nil, &resp); err != nil {
			return "", err
		}
		for _, item := range resp.Zones {
			if NormalizeDomain(item.Name) == z {
				return item.ID, nil
			}
		}
		if len(resp.Zones) < pageLimit {
			break
		}
	}
	return "", fmt.Errorf("华为云 DNS 中未找到主域名 %q", z)
}

type hwRecordset struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	TTL     int      `json:"ttl"`
	Records []string `json:"records"`
}

func (p *huaweicloudProvider) UpsertRecord(ctx context.Context, req UpsertRequest) (RecordResult, error) {
	_, zone, err := SplitDomain(req.Domain, req.Zone)
	if err != nil {
		return RecordResult{}, err
	}
	zoneID, err := p.findZoneID(ctx, zone)
	if err != nil {
		return RecordResult{}, err
	}
	fqdn := NormalizeDomain(req.Domain) + "."
	ttl := req.TTL
	if ttl <= 0 {
		ttl = 300
	}

	path := fmt.Sprintf("/v2/zones/%s/recordsets", url.PathEscape(zoneID))
	var matched *hwRecordset
	const pageLimit = 100
	for page := 0; page < 20; page++ {
		var listResp struct {
			Recordsets []hwRecordset `json:"recordsets"`
		}
		q := map[string]string{"name": fqdn, "type": req.RecordType, "search_mode": "equal", "limit": strconv.Itoa(pageLimit)}
		if page > 0 {
			q["offset"] = strconv.Itoa(page * pageLimit)
		}
		if err := p.do(ctx, http.MethodGet, path, q, nil, &listResp); err != nil {
			return RecordResult{}, err
		}
		for i := range listResp.Recordsets {
			rs := listResp.Recordsets[i]
			if !strings.EqualFold(rs.Name, fqdn) || !strings.EqualFold(rs.Type, req.RecordType) {
				continue
			}
			if req.RemoteID != "" && rs.ID == req.RemoteID {
				matched = &rs
				break
			}
			if matched == nil {
				copied := rs
				matched = &copied
			}
		}
		if (matched != nil && (req.RemoteID == "" || matched.ID == req.RemoteID)) || len(listResp.Recordsets) < pageLimit {
			break
		}
	}
	if matched != nil {
		rs := *matched
		if len(rs.Records) == 1 && strings.EqualFold(rs.Records[0], req.Value) && (req.TTL <= 0 || rs.TTL == ttl) {
			return RecordResult{RemoteID: rs.ID, Changed: false}, nil
		}
		var updResp hwRecordset
		updPath := fmt.Sprintf("/v2/zones/%s/recordsets/%s", url.PathEscape(zoneID), url.PathEscape(rs.ID))
		if err := p.do(ctx, http.MethodPut, updPath, nil, map[string]any{
			"name":    fqdn,
			"type":    req.RecordType,
			"ttl":     ttl,
			"records": []string{req.Value},
		}, &updResp); err != nil {
			return RecordResult{}, err
		}
		id := updResp.ID
		if id == "" {
			id = rs.ID
		}
		return RecordResult{RemoteID: id, Changed: true}, nil
	}

	var createResp hwRecordset
	if err := p.do(ctx, http.MethodPost, path, nil, map[string]any{
		"name":    fqdn,
		"type":    req.RecordType,
		"ttl":     ttl,
		"records": []string{req.Value},
	}, &createResp); err != nil {
		return RecordResult{}, err
	}
	return RecordResult{RemoteID: createResp.ID, Changed: true}, nil
}

func (p *huaweicloudProvider) DeleteRecord(ctx context.Context, req DeleteRequest) error {
	_, zone, err := SplitDomain(req.Domain, req.Zone)
	if err != nil {
		return err
	}
	zoneID, err := p.findZoneID(ctx, zone)
	if err != nil {
		return err
	}
	recordID := strings.TrimSpace(req.RemoteID)
	if recordID == "" {
		fqdn := NormalizeDomain(req.Domain) + "."
		path := fmt.Sprintf("/v2/zones/%s/recordsets", url.PathEscape(zoneID))
		const pageLimit = 100
		for page := 0; page < 20 && recordID == ""; page++ {
			var listResp struct {
				Recordsets []hwRecordset `json:"recordsets"`
			}
			q := map[string]string{"name": fqdn, "type": req.RecordType, "search_mode": "equal", "limit": strconv.Itoa(pageLimit)}
			if page > 0 {
				q["offset"] = strconv.Itoa(page * pageLimit)
			}
			if err := p.do(ctx, http.MethodGet, path, q, nil, &listResp); err != nil {
				return err
			}
			for _, rs := range listResp.Recordsets {
				if strings.EqualFold(rs.Name, fqdn) && strings.EqualFold(rs.Type, req.RecordType) {
					recordID = rs.ID
					break
				}
			}
			if len(listResp.Recordsets) < pageLimit {
				break
			}
		}
		if recordID == "" {
			return nil
		}
	}
	delPath := fmt.Sprintf("/v2/zones/%s/recordsets/%s", url.PathEscape(zoneID), url.PathEscape(recordID))
	err = p.do(ctx, http.MethodDelete, delPath, nil, nil, nil)
	if err != nil && (strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "DNS.0312")) {
		return nil
	}
	return err
}
