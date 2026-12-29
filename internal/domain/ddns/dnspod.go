package ddns

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultDNSPodEndpoint = "https://dnspod.tencentcloudapi.com"
	dnspodService         = "dnspod"
	dnspodVersion         = "2021-03-23"
)

type dnspodProvider struct {
	secretID  string
	secretKey string
	endpoint  string
	host      string
	client    *http.Client
}

func newDNSPodProvider(creds Credentials, client *http.Client, allowHTTP bool) (*dnspodProvider, error) {
	sid := strings.TrimSpace(creds.SecretID)
	skey := strings.TrimSpace(creds.SecretKey)
	if sid == "" || skey == "" {
		return nil, fmt.Errorf("腾讯云 DNS SecretId 和 SecretKey 不能为空")
	}
	ep := strings.TrimRight(strings.TrimSpace(creds.Endpoint), "/")
	if ep == "" {
		ep = defaultDNSPodEndpoint
	}
	parsed, err := validateEndpointURL(ep, allowHTTP)
	if err != nil {
		return nil, fmt.Errorf("无效的腾讯云 DNS 端点地址: %w", err)
	}
	return &dnspodProvider{
		secretID:  sid,
		secretKey: skey,
		endpoint:  ep,
		host:      parsed.Host,
		client:    client,
	}, nil
}

func (p *dnspodProvider) Type() string { return ProviderDNSPod }

func hmacSHA256(key []byte, msg string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(msg))
	return h.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type tcResponse[T any] struct {
	Response struct {
		Error *struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		} `json:"Error"`
		RequestId string `json:"RequestId"`
		Data      T      `json:"-"`
	} `json:"Response"`
}

func (p *dnspodProvider) call(ctx context.Context, action string, payload any, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	ts := strconv.FormatInt(now.Unix(), 10)
	date := now.Format("2006-01-02")

	contentType := "application/json; charset=utf-8"
	canonicalHeaders := fmt.Sprintf("content-type:%s\nhost:%s\nx-tc-action:%s\n", contentType, p.host, strings.ToLower(action))
	signedHeaders := "content-type;host;x-tc-action"
	canonicalRequest := fmt.Sprintf("POST\n/\n\n%s\n%s\n%s", canonicalHeaders, signedHeaders, sha256Hex(body))

	credentialScope := fmt.Sprintf("%s/%s/tc3_request", date, dnspodService)
	stringToSign := fmt.Sprintf("TC3-HMAC-SHA256\n%s\n%s\n%s", ts, credentialScope, sha256Hex([]byte(canonicalRequest)))

	secretDate := hmacSHA256([]byte("TC3"+p.secretKey), date)
	secretService := hmacSHA256(secretDate, dnspodService)
	secretSigning := hmacSHA256(secretService, "tc3_request")
	signature := hex.EncodeToString(hmacSHA256(secretSigning, stringToSign))
	authHeader := fmt.Sprintf("TC3-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		p.secretID, credentialScope, signedHeaders, signature)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint+"/", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Host = p.host
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-TC-Action", action)
	req.Header.Set("X-TC-Version", dnspodVersion)
	req.Header.Set("X-TC-Timestamp", ts)
	req.Header.Set("Authorization", authHeader)

	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("腾讯云 DNS 请求失败: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return fmt.Errorf("读取腾讯云 DNS 响应失败: %w", err)
	}
	var errCheck struct {
		Response struct {
			Error *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(data, &errCheck); err == nil && errCheck.Response.Error != nil {
		return fmt.Errorf("腾讯云 DNS 错误 [%s]: %s", errCheck.Response.Error.Code, errCheck.Response.Error.Message)
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("腾讯云 DNS HTTP %d: %s", resp.StatusCode, truncateErrBody(data, maxDDNSErrorBodyBytes))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("解析腾讯云 DNS 响应失败: %w", err)
		}
	}
	return nil
}

func (p *dnspodProvider) Validate(ctx context.Context) error {
	_, err := p.ListZones(ctx)
	return err
}

func (p *dnspodProvider) ListZones(ctx context.Context) ([]Zone, error) {
	const limit = 100
	var zones []Zone
	for page := 0; page < 20; page++ {
		var resp struct {
			Response struct {
				DomainList []struct {
					DomainId uint64 `json:"DomainId"`
					Name     string `json:"Name"`
				} `json:"DomainList"`
			} `json:"Response"`
		}
		payload := map[string]any{"Limit": limit}
		if page > 0 {
			payload["Offset"] = page * limit
		}
		if err := p.call(ctx, "DescribeDomainList", payload, &resp); err != nil {
			if strings.Contains(err.Error(), "NoDataOfDomain") {
				break
			}
			return nil, err
		}
		for _, d := range resp.Response.DomainList {
			zones = append(zones, Zone{ID: strconv.FormatUint(d.DomainId, 10), Name: NormalizeDomain(d.Name)})
		}
		if len(resp.Response.DomainList) < limit {
			break
		}
	}
	return zones, nil
}

func (p *dnspodProvider) UpsertRecord(ctx context.Context, req UpsertRequest) (RecordResult, error) {
	sub, zone, err := SplitDomain(req.Domain, req.Zone)
	if err != nil {
		return RecordResult{}, err
	}
	ttl := req.TTL
	if ttl <= 0 {
		ttl = 600
	}

	var listResp struct {
		Response struct {
			RecordList []struct {
				RecordId uint64 `json:"RecordId"`
				Value    string `json:"Value"`
				TTL      int    `json:"TTL"`
				Line     string `json:"Line"`
			} `json:"RecordList"`
		} `json:"Response"`
	}
	listErr := p.call(ctx, "DescribeRecordList", map[string]any{
		"Domain":     zone,
		"Subdomain":  sub,
		"RecordType": req.RecordType,
		"Limit":      20,
	}, &listResp)
	// DNSPod returns ResourceNotFound.NoDataOfRecord when no record exists yet.
	if listErr != nil && !strings.Contains(listErr.Error(), "NoDataOfRecord") {
		return RecordResult{}, listErr
	}

	if len(listResp.Response.RecordList) > 0 {
		existing := listResp.Response.RecordList[0]
		matchedByID := false
		if req.RemoteID != "" {
			if wantID, err := strconv.ParseUint(req.RemoteID, 10, 64); err == nil && wantID > 0 {
				for _, candidate := range listResp.Response.RecordList {
					if candidate.RecordId == wantID {
						existing = candidate
						matchedByID = true
						break
					}
				}
			}
		}
		if !matchedByID {
			for _, candidate := range listResp.Response.RecordList {
				if candidate.Line == "默认" || strings.EqualFold(candidate.Line, "default") {
					existing = candidate
					break
				}
			}
		}
		idStr := strconv.FormatUint(existing.RecordId, 10)
		if strings.EqualFold(existing.Value, req.Value) && (req.TTL <= 0 || existing.TTL == ttl) {
			return RecordResult{RemoteID: idStr, Changed: false}, nil
		}
		line := existing.Line
		if line == "" {
			line = "默认"
		}
		var modResp struct {
			Response struct {
				RecordId uint64 `json:"RecordId"`
			} `json:"Response"`
		}
		if err := p.call(ctx, "ModifyRecord", map[string]any{
			"Domain":     zone,
			"RecordId":   existing.RecordId,
			"SubDomain":  sub,
			"RecordType": req.RecordType,
			"RecordLine": line,
			"Value":      req.Value,
			"TTL":        ttl,
		}, &modResp); err != nil {
			return RecordResult{}, err
		}
		if modResp.Response.RecordId > 0 {
			idStr = strconv.FormatUint(modResp.Response.RecordId, 10)
		}
		return RecordResult{RemoteID: idStr, Changed: true}, nil
	}

	var createResp struct {
		Response struct {
			RecordId uint64 `json:"RecordId"`
		} `json:"Response"`
	}
	if err := p.call(ctx, "CreateRecord", map[string]any{
		"Domain":     zone,
		"SubDomain":  sub,
		"RecordType": req.RecordType,
		"RecordLine": "默认",
		"Value":      req.Value,
		"TTL":        ttl,
	}, &createResp); err != nil {
		return RecordResult{}, err
	}
	return RecordResult{RemoteID: strconv.FormatUint(createResp.Response.RecordId, 10), Changed: true}, nil
}

func (p *dnspodProvider) DeleteRecord(ctx context.Context, req DeleteRequest) error {
	sub, zone, err := SplitDomain(req.Domain, req.Zone)
	if err != nil {
		return err
	}
	var recordID uint64
	if req.RemoteID != "" {
		recordID, _ = strconv.ParseUint(req.RemoteID, 10, 64)
	}
	if recordID == 0 {
		var listResp struct {
			Response struct {
				RecordList []struct {
					RecordId uint64 `json:"RecordId"`
				} `json:"RecordList"`
			} `json:"Response"`
		}
		if err := p.call(ctx, "DescribeRecordList", map[string]any{
			"Domain":     zone,
			"Subdomain":  sub,
			"RecordType": req.RecordType,
			"Limit":      20,
		}, &listResp); err != nil {
			if strings.Contains(err.Error(), "NoDataOfRecord") {
				return nil
			}
			return err
		}
		if len(listResp.Response.RecordList) == 0 {
			return nil
		}
		recordID = listResp.Response.RecordList[0].RecordId
	}
	err = p.call(ctx, "DeleteRecord", map[string]any{
		"Domain":   zone,
		"RecordId": recordID,
	}, nil)
	if err != nil && (strings.Contains(err.Error(), "NoDataOfRecord") || strings.Contains(err.Error(), "RecordIdInvalid")) {
		return nil
	}
	return err
}
