package ddns

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const defaultCloudflareEndpoint = "https://api.cloudflare.com/client/v4"

type cloudflareProvider struct {
	token    string
	endpoint string
	client   *http.Client
}

func newCloudflareProvider(creds Credentials, client *http.Client, allowHTTP bool) (*cloudflareProvider, error) {
	token := strings.TrimSpace(creds.APIToken)
	if token == "" {
		return nil, fmt.Errorf("Cloudflare API Token 不能为空")
	}
	ep := strings.TrimRight(strings.TrimSpace(creds.Endpoint), "/")
	if ep == "" {
		ep = defaultCloudflareEndpoint
	}
	if _, err := validateEndpointURL(ep, allowHTTP); err != nil {
		return nil, fmt.Errorf("无效的 Cloudflare API 端点地址: %w", err)
	}
	return &cloudflareProvider{token: token, endpoint: ep, client: client}, nil
}

func (p *cloudflareProvider) Type() string { return ProviderCloudflare }

type cfResponse[T any] struct {
	Success bool `json:"success"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Result T `json:"result"`
}

func (p *cloudflareProvider) do(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.endpoint+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("Cloudflare 请求失败: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return fmt.Errorf("读取 Cloudflare 响应失败: %w", err)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			if resp.StatusCode >= 400 {
				return fmt.Errorf("Cloudflare HTTP %d: %s", resp.StatusCode, truncateErrBody(data, maxDDNSErrorBodyBytes))
			}
			return fmt.Errorf("解析 Cloudflare 响应失败: %w", err)
		}
	}
	if resp.StatusCode >= 400 {
		var errCheck cfResponse[any]
		if json.Unmarshal(data, &errCheck) == nil && len(errCheck.Errors) > 0 {
			return cfError(errCheck.Errors)
		}
		return fmt.Errorf("Cloudflare HTTP %d: %s", resp.StatusCode, truncateErrBody(data, maxDDNSErrorBodyBytes))
	}
	return nil
}

func cfError(errs []struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}) error {
	if len(errs) == 0 {
		return fmt.Errorf("Cloudflare 返回未知错误")
	}
	parts := make([]string, 0, len(errs))
	for _, e := range errs {
		parts = append(parts, fmt.Sprintf("[%d] %s", e.Code, e.Message))
	}
	return fmt.Errorf("Cloudflare 错误: %s", strings.Join(parts, "; "))
}

func (p *cloudflareProvider) Validate(ctx context.Context) error {
	_, err := p.ListZones(ctx)
	return err
}

func (p *cloudflareProvider) ListZones(ctx context.Context) ([]Zone, error) {
	const perPage = 50
	var zones []Zone
	for page := 1; page <= 20; page++ {
		var resp cfResponse[[]struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}]
		path := fmt.Sprintf("/zones?per_page=%d&page=%d&status=active", perPage, page)
		if err := p.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
			return nil, err
		}
		if !resp.Success {
			return nil, cfError(resp.Errors)
		}
		for _, z := range resp.Result {
			zones = append(zones, Zone{ID: z.ID, Name: NormalizeDomain(z.Name)})
		}
		if len(resp.Result) < perPage {
			break
		}
	}
	return zones, nil
}

func (p *cloudflareProvider) findZoneID(ctx context.Context, zone string) (string, error) {
	z := NormalizeDomain(zone)
	var resp cfResponse[[]struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}]
	if err := p.do(ctx, http.MethodGet, "/zones?name="+url.QueryEscape(z)+"&per_page=1", nil, &resp); err != nil {
		return "", err
	}
	if !resp.Success {
		return "", cfError(resp.Errors)
	}
	if len(resp.Result) == 0 {
		return "", fmt.Errorf("Cloudflare 中未找到主域名 %q", z)
	}
	return resp.Result[0].ID, nil
}

type cfRecord struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied bool   `json:"proxied"`
}

func (p *cloudflareProvider) UpsertRecord(ctx context.Context, req UpsertRequest) (RecordResult, error) {
	_, zone, err := SplitDomain(req.Domain, req.Zone)
	if err != nil {
		return RecordResult{}, err
	}
	zoneID, err := p.findZoneID(ctx, zone)
	if err != nil {
		return RecordResult{}, err
	}
	domain := NormalizeDomain(req.Domain)
	ttl := req.TTL
	if ttl <= 0 || req.Proxied {
		// Cloudflare forces TTL = 1 (Auto) on proxied records.
		ttl = 1
	}

	var listResp cfResponse[[]cfRecord]
	q := fmt.Sprintf("/zones/%s/dns_records?type=%s&name=%s&per_page=50",
		url.PathEscape(zoneID), url.QueryEscape(req.RecordType), url.QueryEscape(domain))
	if err := p.do(ctx, http.MethodGet, q, nil, &listResp); err != nil {
		return RecordResult{}, err
	}
	if !listResp.Success {
		return RecordResult{}, cfError(listResp.Errors)
	}

	payload := map[string]any{
		"type":    req.RecordType,
		"name":    domain,
		"content": req.Value,
		"ttl":     ttl,
		"proxied": req.Proxied,
	}

	if len(listResp.Result) > 0 {
		existing := listResp.Result[0]
		if req.RemoteID != "" {
			for _, candidate := range listResp.Result {
				if candidate.ID == req.RemoteID {
					existing = candidate
					break
				}
			}
		}
		if strings.EqualFold(existing.Content, req.Value) && existing.Proxied == req.Proxied && (req.TTL <= 0 || req.Proxied || existing.TTL == ttl) {
			return RecordResult{RemoteID: existing.ID, Changed: false}, nil
		}
		var updateResp cfResponse[cfRecord]
		u := fmt.Sprintf("/zones/%s/dns_records/%s", url.PathEscape(zoneID), url.PathEscape(existing.ID))
		if err := p.do(ctx, http.MethodPut, u, payload, &updateResp); err != nil {
			return RecordResult{}, err
		}
		if !updateResp.Success {
			return RecordResult{}, cfError(updateResp.Errors)
		}
		return RecordResult{RemoteID: updateResp.Result.ID, Changed: true}, nil
	}

	var createResp cfResponse[cfRecord]
	u := fmt.Sprintf("/zones/%s/dns_records", url.PathEscape(zoneID))
	if err := p.do(ctx, http.MethodPost, u, payload, &createResp); err != nil {
		return RecordResult{}, err
	}
	if !createResp.Success {
		return RecordResult{}, cfError(createResp.Errors)
	}
	return RecordResult{RemoteID: createResp.Result.ID, Changed: true}, nil
}

func (p *cloudflareProvider) DeleteRecord(ctx context.Context, req DeleteRequest) error {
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
		domain := NormalizeDomain(req.Domain)
		var listResp cfResponse[[]cfRecord]
		q := fmt.Sprintf("/zones/%s/dns_records?type=%s&name=%s&per_page=10",
			url.PathEscape(zoneID), url.QueryEscape(req.RecordType), url.QueryEscape(domain))
		if err := p.do(ctx, http.MethodGet, q, nil, &listResp); err != nil {
			return err
		}
		if !listResp.Success {
			return cfError(listResp.Errors)
		}
		if len(listResp.Result) == 0 {
			return nil
		}
		recordID = listResp.Result[0].ID
	}
	var delResp cfResponse[map[string]any]
	u := fmt.Sprintf("/zones/%s/dns_records/%s", url.PathEscape(zoneID), url.PathEscape(recordID))
	if err := p.do(ctx, http.MethodDelete, u, nil, &delResp); err != nil {
		if strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "[81044]") {
			return nil
		}
		return err
	}
	if !delResp.Success {
		for _, e := range delResp.Errors {
			if e.Code == 81044 {
				return nil
			}
		}
		return cfError(delResp.Errors)
	}
	return nil
}
