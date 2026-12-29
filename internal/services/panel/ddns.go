package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/hann0w0/singbox-panel/internal/domain/ddns"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

type ddnsProviderDTO struct {
	ID             uint      `json:"id"`
	Name           string    `json:"name"`
	Type           string    `json:"type"`
	DefaultZone    string    `json:"default_zone"`
	IsDefault      bool      `json:"is_default"`
	HasCredentials bool      `json:"has_credentials"`
	CredentialHint string    `json:"credential_hint"`
	Region         string    `json:"region,omitempty"`
	Endpoint       string    `json:"endpoint,omitempty"`
	RecordCount    int64     `json:"record_count"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type ddnsRecordDTO struct {
	model.DDNSRecord
	ServerName       string `json:"server_name"`
	ServerOnline     bool   `json:"server_online"`
	ServerAddress    string `json:"server_address"`
	ServerPublicIP   string `json:"server_public_ip"`
	ServerPublicIPv6 string `json:"server_public_ipv6"`
	ProviderName     string `json:"provider_name"`
	ProviderType     string `json:"provider_type"`
}

type ddnsProviderPayload struct {
	Name        string           `json:"name"`
	Type        string           `json:"type"`
	DefaultZone string           `json:"default_zone"`
	IsDefault   bool             `json:"is_default"`
	Credentials ddns.Credentials `json:"credentials"`
}

type ddnsRecordPayload struct {
	ServerID          uint   `json:"server_id"`
	ProviderID        uint   `json:"provider_id"`
	Zone              string `json:"zone"`
	Domain            string `json:"domain"`
	RecordMode        string `json:"record_mode"`
	TTL               int    `json:"ttl"`
	Proxied           bool   `json:"proxied"`
	SyncServerAddress *bool  `json:"sync_server_address"`
	Enabled           *bool  `json:"enabled"`
}

type ddnsBatchBindPayload struct {
	ProviderID        uint   `json:"provider_id"`
	Zone              string `json:"zone"`
	RecordMode        string `json:"record_mode"`
	TTL               int    `json:"ttl"`
	Proxied           bool   `json:"proxied"`
	SyncServerAddress *bool  `json:"sync_server_address"`
	Items             []struct {
		ServerID uint   `json:"server_id"`
		Domain   string `json:"domain"`
	} `json:"items"`
}

func (a *App) encryptDDNSCredentials(creds ddns.Credentials) (string, error) {
	raw, err := json.Marshal(creds)
	if err != nil {
		return "", err
	}
	return a.encryptOneDriveSecret(string(raw))
}

func (a *App) decryptDDNSCredentials(enc string) (ddns.Credentials, error) {
	var creds ddns.Credentials
	if strings.TrimSpace(enc) == "" {
		return creds, errors.New("DDNS 凭据为空")
	}
	plain, err := a.decryptOneDriveSecret(enc)
	if err != nil {
		return creds, fmt.Errorf("解密 DDNS 凭据失败: %w", err)
	}
	if err := json.Unmarshal([]byte(plain), &creds); err != nil {
		return creds, fmt.Errorf("解析 DDNS 凭据失败: %w", err)
	}
	return creds, nil
}

// reencryptDDNSProviders re-encrypts all DDNS provider credentials when a
// backup is restored under a different jwt_secret, or verifies decryptability
// when the backup omitted jwt_secret. It returns a user-facing warning if any
// provider credentials could not be decrypted.
func (a *App) reencryptDDNSProviders(staged *gorm.DB, fromSecret, toSecret string) (string, error) {
	if staged == nil || !staged.Migrator().HasTable(&model.DDNSProvider{}) {
		return "", nil
	}
	fromKey := strings.TrimSpace(fromSecret)
	toKey := strings.TrimSpace(toSecret)
	if toKey == "" {
		return "", nil
	}
	sameExplicitKey := fromKey != "" && fromKey == toKey
	if sameExplicitKey {
		return "", nil
	}
	var providers []model.DDNSProvider
	if err := staged.Find(&providers).Error; err != nil {
		return "", err
	}
	if len(providers) == 0 {
		return "", nil
	}
	if fromKey == "" {
		fromKey = toKey
	}
	fromApp := &App{cfg: a.cfg}
	fromApp.cfg.JWTSecret = fromKey
	toApp := &App{cfg: a.cfg}
	toApp.cfg.JWTSecret = toKey
	unreadable := 0
	for _, p := range providers {
		if strings.TrimSpace(p.CredentialsEnc) == "" {
			continue
		}
		creds, err := fromApp.decryptDDNSCredentials(p.CredentialsEnc)
		if err != nil {
			log.Printf("restore: skip unreadable DDNS provider %d (%s): %v", p.ID, p.Name, err)
			unreadable++
			continue
		}
		if fromKey == toKey {
			continue
		}
		sealed, err := toApp.encryptDDNSCredentials(creds)
		if err != nil {
			return "", fmt.Errorf("重加密 DDNS 账号 %q 失败: %w", p.Name, err)
		}
		if err := staged.Model(&model.DDNSProvider{}).Where("id = ?", p.ID).Update("credentials_enc", sealed).Error; err != nil {
			return "", err
		}
	}
	if unreadable > 0 {
		return fmt.Sprintf("备份中有 %d 个 DDNS 账号凭据无法解密，恢复后请重新填写凭据", unreadable), nil
	}
	return "", nil
}

func ddnsCredentialHint(typ string, creds ddns.Credentials) string {
	switch typ {
	case ddns.ProviderCloudflare:
		return ddns.MaskSecret(creds.APIToken)
	case ddns.ProviderDNSPod:
		return ddns.MaskSecret(creds.SecretID)
	case ddns.ProviderAliyun:
		return ddns.MaskSecret(creds.AccessKeyID)
	case ddns.ProviderHuaweiCloud:
		return ddns.MaskSecret(creds.AccessKey)
	default:
		return ""
	}
}

func mergeDDNSCredentials(typ string, existing, incoming ddns.Credentials) ddns.Credentials {
	out := existing
	if s := strings.TrimSpace(incoming.Endpoint); s != "" {
		out.Endpoint = s
	}
	if s := strings.TrimSpace(incoming.Region); s != "" {
		out.Region = s
	}
	switch typ {
	case ddns.ProviderCloudflare:
		if s := strings.TrimSpace(incoming.APIToken); s != "" {
			out.APIToken = s
		}
	case ddns.ProviderDNSPod:
		if s := strings.TrimSpace(incoming.SecretID); s != "" {
			out.SecretID = s
		}
		if s := strings.TrimSpace(incoming.SecretKey); s != "" {
			out.SecretKey = s
		}
	case ddns.ProviderAliyun:
		if s := strings.TrimSpace(incoming.AccessKeyID); s != "" {
			out.AccessKeyID = s
		}
		if s := strings.TrimSpace(incoming.AccessKeySecret); s != "" {
			out.AccessKeySecret = s
		}
	case ddns.ProviderHuaweiCloud:
		if s := strings.TrimSpace(incoming.AccessKey); s != "" {
			out.AccessKey = s
		}
		if s := strings.TrimSpace(incoming.Secret); s != "" {
			out.Secret = s
		}
	}
	return out
}

func safePublicHTTPClient(timeout time.Duration, httpsOnly bool) *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialPublicSubscriptionAddress,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: timeout,
		IdleConnTimeout:       15 * time.Second,
		DisableKeepAlives:     true,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > remoteSubscriptionMaxRedirects {
				return errors.New("重定向次数过多")
			}
			if httpsOnly && !strings.EqualFold(req.URL.Scheme, "https") {
				return errors.New("仅允许 HTTPS 重定向")
			}
			return validateRemoteSubscriptionURL(req.Context(), req.URL)
		},
	}
}

func (a *App) ddnsClient() *http.Client {
	if a != nil && a.ddnsHTTPClient != nil {
		return a.ddnsHTTPClient
	}
	return safePublicHTTPClient(12*time.Second, true)
}

func (a *App) lockDDNSRecord(recordID uint) func() {
	a.ddnsRecordLocksInitMu.Lock()
	if a.ddnsRecordLocks == nil {
		a.ddnsRecordLocks = newKeyedMutex[uint]()
	}
	locks := a.ddnsRecordLocks
	a.ddnsRecordLocksInitMu.Unlock()
	return locks.lock(recordID)
}

func (a *App) validateDDNSCredentialsEndpoint(ctx context.Context, creds ddns.Credentials) error {
	ep := strings.TrimSpace(creds.Endpoint)
	if ep == "" || (a != nil && a.ddnsHTTPClient != nil) {
		return nil
	}
	u, err := url.Parse(ep)
	if err != nil || u == nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return errors.New("自定义 DNS API 端点必须是合法的 https:// 地址")
	}
	return validateRemoteSubscriptionURL(ctx, u)
}

func hasProviderSecretInput(typ string, incoming ddns.Credentials) bool {
	switch typ {
	case ddns.ProviderCloudflare:
		return strings.TrimSpace(incoming.APIToken) != ""
	case ddns.ProviderDNSPod:
		return strings.TrimSpace(incoming.SecretID) != "" && strings.TrimSpace(incoming.SecretKey) != ""
	case ddns.ProviderAliyun:
		return strings.TrimSpace(incoming.AccessKeyID) != "" && strings.TrimSpace(incoming.AccessKeySecret) != ""
	case ddns.ProviderHuaweiCloud:
		return strings.TrimSpace(incoming.AccessKey) != "" && strings.TrimSpace(incoming.Secret) != ""
	default:
		return false
	}
}

func (a *App) buildDDNSProvider(p model.DDNSProvider) (ddns.Provider, error) {
	creds, err := a.decryptDDNSCredentials(p.CredentialsEnc)
	if err != nil {
		return nil, err
	}
	return ddns.NewProvider(p.Type, creds, a.ddnsClient())
}

func (a *App) ddnsProviderToDTO(p model.DDNSProvider, count int64) ddnsProviderDTO {
	dto := ddnsProviderDTO{
		ID:          p.ID,
		Name:        p.Name,
		Type:        p.Type,
		DefaultZone: p.DefaultZone,
		IsDefault:   p.IsDefault,
		RecordCount: count,
		CreatedAt:   p.CreatedAt,
		UpdatedAt:   p.UpdatedAt,
	}
	if creds, err := a.decryptDDNSCredentials(p.CredentialsEnc); err == nil {
		hint := ddnsCredentialHint(p.Type, creds)
		dto.HasCredentials = hint != ""
		dto.CredentialHint = hint
		dto.Region = creds.Region
		dto.Endpoint = creds.Endpoint
	}
	return dto
}

func (a *App) listDDNSProviders(c *gin.Context) {
	var providers []model.DDNSProvider
	if err := a.db.Order("is_default DESC, id ASC").Find(&providers).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	counts := map[uint]int64{}
	var rows []struct {
		ProviderID uint
		Count      int64
	}
	_ = a.db.Model(&model.DDNSRecord{}).Select("provider_id, COUNT(*) as count").Group("provider_id").Scan(&rows).Error
	for _, r := range rows {
		counts[r.ProviderID] = r.Count
	}
	out := make([]ddnsProviderDTO, 0, len(providers))
	for _, p := range providers {
		out = append(out, a.ddnsProviderToDTO(p, counts[p.ID]))
	}
	c.JSON(http.StatusOK, gin.H{"providers": out})
}

func (a *App) createDDNSProvider(c *gin.Context) {
	var req ddnsProviderPayload
	if !bindJSON(c, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Type = strings.ToLower(strings.TrimSpace(req.Type))
	req.DefaultZone = ddns.NormalizeDomain(req.DefaultZone)
	if req.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "账号名称不能为空"})
		return
	}
	if !ddns.IsValidProviderType(req.Type) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不支持的 DNS 服务商类型"})
		return
	}
	if err := a.validateDDNSCredentialsEndpoint(c.Request.Context(), req.Credentials); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if _, err := ddns.NewProvider(req.Type, req.Credentials, a.ddnsHTTPClient); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	sealed, err := a.encryptDDNSCredentials(req.Credentials)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	p := model.DDNSProvider{
		Name:           req.Name,
		Type:           req.Type,
		CredentialsEnc: sealed,
		DefaultZone:    req.DefaultZone,
		IsDefault:      req.IsDefault,
	}
	if err := a.db.Transaction(func(tx *gorm.DB) error {
		if p.IsDefault {
			if err := tx.Model(&model.DDNSProvider{}).Where("is_default = ?", true).Update("is_default", false).Error; err != nil {
				return err
			}
		}
		return tx.Create(&p).Error
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"provider": a.ddnsProviderToDTO(p, 0)})
}

func (a *App) updateDDNSProvider(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var p model.DDNSProvider
	if err := a.db.First(&p, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "DNS 账号不存在"})
		return
	}
	var req ddnsProviderPayload
	if !bindJSON(c, &req) {
		return
	}
	if name := strings.TrimSpace(req.Name); name != "" {
		p.Name = name
	}
	oldType := p.Type
	if typ := strings.ToLower(strings.TrimSpace(req.Type)); typ != "" {
		if !ddns.IsValidProviderType(typ) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "不支持的 DNS 服务商类型"})
			return
		}
		p.Type = typ
	}
	p.DefaultZone = ddns.NormalizeDomain(req.DefaultZone)
	p.IsDefault = req.IsDefault

	existingCreds, _ := a.decryptDDNSCredentials(p.CredentialsEnc)
	incomingEp := strings.TrimRight(strings.TrimSpace(req.Credentials.Endpoint), "/")
	existingEp := strings.TrimRight(strings.TrimSpace(existingCreds.Endpoint), "/")
	incomingRegion := strings.TrimSpace(req.Credentials.Region)
	existingRegion := strings.TrimSpace(existingCreds.Region)
	endpointChanged := (incomingEp != "" && incomingEp != existingEp) ||
		(incomingRegion != "" && !strings.EqualFold(incomingRegion, existingRegion)) ||
		p.Type != oldType
	if endpointChanged && !hasProviderSecretInput(p.Type, req.Credentials) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "修改服务商类型、区域或 API 端点时需重新填写完整凭据"})
		return
	}
	merged := mergeDDNSCredentials(p.Type, existingCreds, req.Credentials)
	if endpointChanged {
		merged = req.Credentials
	}
	if err := a.validateDDNSCredentialsEndpoint(c.Request.Context(), merged); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if _, err := ddns.NewProvider(p.Type, merged, a.ddnsHTTPClient); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	sealed, err := a.encryptDDNSCredentials(merged)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	p.CredentialsEnc = sealed

	if err := a.db.Transaction(func(tx *gorm.DB) error {
		if p.IsDefault {
			if err := tx.Model(&model.DDNSProvider{}).Where("id <> ? AND is_default = ?", p.ID, true).Update("is_default", false).Error; err != nil {
				return err
			}
		}
		return tx.Save(&p).Error
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var count int64
	_ = a.db.Model(&model.DDNSRecord{}).Where("provider_id = ?", p.ID).Count(&count).Error
	c.JSON(http.StatusOK, gin.H{"provider": a.ddnsProviderToDTO(p, count)})
}

func (a *App) deleteDDNSProvider(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var count int64
	if err := a.db.Model(&model.DDNSRecord{}).Where("provider_id = ?", id).Count(&count).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if count > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("该 DNS 账号下仍有 %d 条解析记录，请先解绑或删除记录", count)})
		return
	}
	if err := a.db.Delete(&model.DDNSProvider{}, id).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (a *App) testDDNSProviderPayload(c *gin.Context) {
	var req ddnsProviderPayload
	if !bindJSON(c, &req) {
		return
	}
	typ := strings.ToLower(strings.TrimSpace(req.Type))
	if !ddns.IsValidProviderType(typ) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不支持的 DNS 服务商类型"})
		return
	}
	if err := a.validateDDNSCredentialsEndpoint(c.Request.Context(), req.Credentials); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	provider, err := ddns.NewProvider(typ, req.Credentials, a.ddnsClient())
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	zones, err := provider.ListZones(ctx)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "zones": zones})
}

func (a *App) testDDNSProviderByID(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var p model.DDNSProvider
	if err := a.db.First(&p, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "DNS 账号不存在"})
		return
	}
	provider, err := a.buildDDNSProvider(p)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	zones, err := provider.ListZones(ctx)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "zones": zones})
}

func (a *App) listDDNSRecords(c *gin.Context) {
	var records []model.DDNSRecord
	query := a.db.Order("id DESC")
	if sid := strings.TrimSpace(c.Query("server_id")); sid != "" {
		parsedSID, err := strconv.ParseUint(sid, 10, 64)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 server_id"})
			return
		}
		query = query.Where("server_id = ?", uint(parsedSID))
	}
	if err := query.Find(&records).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var servers []model.Server
	_ = a.db.Select("id", "name", "address", "public_ip", "public_ipv6").Find(&servers).Error
	srvMap := make(map[uint]model.Server, len(servers))
	for _, s := range servers {
		srvMap[s.ID] = s
	}
	var providers []model.DDNSProvider
	_ = a.db.Select("id", "name", "type").Find(&providers).Error
	provMap := make(map[uint]model.DDNSProvider, len(providers))
	for _, p := range providers {
		provMap[p.ID] = p
	}
	out := make([]ddnsRecordDTO, 0, len(records))
	for _, rec := range records {
		srv := srvMap[rec.ServerID]
		prov := provMap[rec.ProviderID]
		out = append(out, ddnsRecordDTO{
			DDNSRecord:       rec,
			ServerName:       srv.Name,
			ServerOnline:     a.hub != nil && a.hub.IsOnline(srv.ID),
			ServerAddress:    srv.Address,
			ServerPublicIP:   srv.PublicIP,
			ServerPublicIPv6: srv.PublicIPv6,
			ProviderName:     prov.Name,
			ProviderType:     prov.Type,
		})
	}
	c.JSON(http.StatusOK, gin.H{"records": out})
}

func (a *App) createDDNSRecord(c *gin.Context) {
	var req ddnsRecordPayload
	if !bindJSON(c, &req) {
		return
	}
	rec, err := a.createDDNSRecordInternal(req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if rec.Enabled {
		a.runCallback(a.syncDDNSRecordByID, rec.ID)
	}
	c.JSON(http.StatusOK, gin.H{"record": rec})
}

func (a *App) batchCreateDDNSRecords(c *gin.Context) {
	var req ddnsBatchBindPayload
	if !bindJSON(c, &req) {
		return
	}
	if len(req.Items) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请至少选择一台服务器"})
		return
	}
	created := make([]model.DDNSRecord, 0, len(req.Items))
	for _, item := range req.Items {
		enabled := true
		rec, err := a.createDDNSRecordInternal(ddnsRecordPayload{
			ServerID:          item.ServerID,
			ProviderID:        req.ProviderID,
			Zone:              req.Zone,
			Domain:            item.Domain,
			RecordMode:        req.RecordMode,
			TTL:               req.TTL,
			Proxied:           req.Proxied,
			SyncServerAddress: req.SyncServerAddress,
			Enabled:           &enabled,
		})
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("绑定 %s 失败: %v", item.Domain, err)})
			return
		}
		created = append(created, rec)
		a.runCallback(a.syncDDNSRecordByID, rec.ID)
	}
	c.JSON(http.StatusOK, gin.H{"records": created})
}

func (a *App) createDDNSRecordInternal(req ddnsRecordPayload) (model.DDNSRecord, error) {
	var srv model.Server
	if err := a.db.First(&srv, req.ServerID).Error; err != nil {
		return model.DDNSRecord{}, errors.New("关联服务器不存在")
	}
	var prov model.DDNSProvider
	if err := a.db.First(&prov, req.ProviderID).Error; err != nil {
		return model.DDNSRecord{}, errors.New("关联 DNS 账号不存在")
	}
	zone := ddns.NormalizeDomain(req.Zone)
	if zone == "" {
		zone = prov.DefaultZone
	}
	domain := ddns.NormalizeDomain(req.Domain)
	if _, resolvedZone, err := ddns.SplitDomain(domain, zone); err != nil {
		return model.DDNSRecord{}, err
	} else {
		zone = resolvedZone
	}
	mode := strings.ToLower(strings.TrimSpace(req.RecordMode))
	if mode == "" {
		mode = ddns.RecordModeDual
	}
	if !ddns.IsValidRecordMode(mode) {
		return model.DDNSRecord{}, errors.New("无效的记录类型，仅支持 ipv4 / ipv6 / dual")
	}
	syncAddr := true
	if req.SyncServerAddress != nil {
		syncAddr = *req.SyncServerAddress
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	status := ddns.StatusPending
	if !enabled {
		status = ddns.StatusDisabled
	}
	rec := model.DDNSRecord{
		ServerID:          srv.ID,
		ProviderID:        prov.ID,
		Zone:              zone,
		Domain:            domain,
		RecordMode:        mode,
		TTL:               max(0, req.TTL),
		Proxied:           prov.Type == ddns.ProviderCloudflare && req.Proxied,
		SyncServerAddress: syncAddr,
		Enabled:           enabled,
		Status:            status,
	}
	if err := a.db.Transaction(func(tx *gorm.DB) error {
		if rec.SyncServerAddress {
			if err := tx.Model(&model.DDNSRecord{}).
				Where("server_id = ? AND sync_server_address = ?", rec.ServerID, true).
				Update("sync_server_address", false).Error; err != nil {
				return err
			}
		}
		return tx.Create(&rec).Error
	}); err != nil {
		if duplicateDatabaseError(err) {
			return model.DDNSRecord{}, fmt.Errorf("域名 %q 已绑定其他记录", domain)
		}
		return model.DDNSRecord{}, err
	}
	return rec, nil
}

func (a *App) updateDDNSRecord(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var rec model.DDNSRecord
	if err := a.db.First(&rec, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "DDNS 记录不存在"})
		return
	}
	var req ddnsRecordPayload
	if !bindJSON(c, &req) {
		return
	}
	if req.ServerID > 0 {
		var srv model.Server
		if err := a.db.First(&srv, req.ServerID).Error; err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "关联服务器不存在"})
			return
		}
		rec.ServerID = srv.ID
	}
	var prov model.DDNSProvider
	provID := rec.ProviderID
	if req.ProviderID > 0 {
		provID = req.ProviderID
	}
	if err := a.db.First(&prov, provID).Error; err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "关联 DNS 账号不存在"})
		return
	}
	rec.ProviderID = prov.ID

	zone := rec.Zone
	if z := ddns.NormalizeDomain(req.Zone); z != "" {
		zone = z
	}
	domain := rec.Domain
	if d := ddns.NormalizeDomain(req.Domain); d != "" {
		domain = d
	}
	if _, resolvedZone, err := ddns.SplitDomain(domain, zone); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	} else {
		rec.Zone = resolvedZone
		rec.Domain = domain
	}
	if mode := strings.ToLower(strings.TrimSpace(req.RecordMode)); mode != "" {
		if !ddns.IsValidRecordMode(mode) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的记录类型"})
			return
		}
		rec.RecordMode = mode
	}
	rec.TTL = max(0, req.TTL)
	rec.Proxied = prov.Type == ddns.ProviderCloudflare && req.Proxied
	if req.SyncServerAddress != nil {
		rec.SyncServerAddress = *req.SyncServerAddress
	}
	if req.Enabled != nil {
		rec.Enabled = *req.Enabled
		if !rec.Enabled {
			rec.Status = ddns.StatusDisabled
		} else if rec.Status == ddns.StatusDisabled {
			rec.Status = ddns.StatusPending
		}
	}

	if err := a.db.Transaction(func(tx *gorm.DB) error {
		if rec.SyncServerAddress {
			if err := tx.Model(&model.DDNSRecord{}).
				Where("server_id = ? AND id <> ? AND sync_server_address = ?", rec.ServerID, rec.ID, true).
				Update("sync_server_address", false).Error; err != nil {
				return err
			}
		}
		return tx.Save(&rec).Error
	}); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if rec.Enabled {
		a.runCallback(a.syncDDNSRecordByID, rec.ID)
	}
	c.JSON(http.StatusOK, gin.H{"record": rec})
}

func (a *App) deleteDDNSRecord(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	var rec model.DDNSRecord
	if err := a.db.First(&rec, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "DDNS 记录不存在"})
		return
	}
	deleteRemote := c.Query("delete_remote") == "true" || c.Query("delete_remote") == "1"
	var remoteWarning string
	if deleteRemote {
		var prov model.DDNSProvider
		if err := a.db.First(&prov, rec.ProviderID).Error; err != nil {
			remoteWarning = "关联 DNS 账号不存在，未能清理远端解析记录"
		} else if provider, err := a.buildDDNSProvider(prov); err != nil {
			remoteWarning = "无法初始化 DNS 服务商：" + err.Error()
		} else {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
			defer cancel()
			if rec.RecordMode == ddns.RecordModeIPv4 || rec.RecordMode == ddns.RecordModeDual {
				if err := provider.DeleteRecord(ctx, ddns.DeleteRequest{Zone: rec.Zone, Domain: rec.Domain, RecordType: "A", RemoteID: rec.RemoteV4ID}); err != nil {
					remoteWarning = err.Error()
				}
			}
			if rec.RecordMode == ddns.RecordModeIPv6 || rec.RecordMode == ddns.RecordModeDual {
				if err := provider.DeleteRecord(ctx, ddns.DeleteRequest{Zone: rec.Zone, Domain: rec.Domain, RecordType: "AAAA", RemoteID: rec.RemoteV6ID}); err != nil {
					if remoteWarning != "" {
						remoteWarning += "; " + err.Error()
					} else {
						remoteWarning = err.Error()
					}
				}
			}
		}
	}
	if err := a.db.Delete(&rec).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "warning": remoteWarning})
}

func (a *App) syncDDNSRecordNow(c *gin.Context) {
	id, ok := uintParam(c, "id")
	if !ok {
		return
	}
	rec, err := a.syncDDNSRecord(c.Request.Context(), id, true)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "record": rec})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "record": rec})
}

// syncDDNSForServer synchronizes all enabled DDNS records bound to serverID.
func (a *App) syncDDNSForServer(serverID uint) {
	if a.db == nil || serverID == 0 {
		return
	}
	var records []model.DDNSRecord
	if err := a.db.Where("server_id = ? AND enabled = ?", serverID, true).Find(&records).Error; err != nil || len(records) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, rec := range records {
		_, _ = a.syncDDNSRecord(ctx, rec.ID, false)
	}
}

func (a *App) syncDDNSRecordByID(recordID uint) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, _ = a.syncDDNSRecord(ctx, recordID, true)
}

func (a *App) syncDDNSRecord(ctx context.Context, recordID uint, force bool) (model.DDNSRecord, error) {
	unlock := a.lockDDNSRecord(recordID)
	defer unlock()

	var rec model.DDNSRecord
	if err := a.db.First(&rec, recordID).Error; err != nil {
		return rec, errors.New("DDNS 记录不存在")
	}
	if !rec.Enabled && !force {
		return rec, nil
	}
	var srv model.Server
	if err := a.db.First(&srv, rec.ServerID).Error; err != nil {
		return rec, errors.New("关联服务器不存在")
	}
	var prov model.DDNSProvider
	if err := a.db.First(&prov, rec.ProviderID).Error; err != nil {
		return rec, errors.New("关联 DNS 账号不存在")
	}

	v4, hasV4 := publicAddress(srv.PublicIP, false)
	v6, hasV6 := publicAddress(srv.PublicIPv6, true)

	wantV4 := rec.RecordMode == ddns.RecordModeIPv4 || rec.RecordMode == ddns.RecordModeDual
	wantV6 := rec.RecordMode == ddns.RecordModeIPv6 || rec.RecordMode == ddns.RecordModeDual

	if (!wantV4 || !hasV4) && (!wantV6 || !hasV6) {
		msg := "服务器暂无可用的公网 IP，等待 Agent 上报"
		if rec.RecordMode == ddns.RecordModeIPv6 {
			msg = "服务器暂无可用的公网 IPv6，等待 Agent 上报"
		}
		_ = a.db.Model(&model.DDNSRecord{}).Where("id = ?", rec.ID).Updates(map[string]any{
			"status":     ddns.StatusPending,
			"last_error": msg,
		}).Error
		rec.Status = ddns.StatusPending
		rec.LastError = msg
		return rec, errors.New(msg)
	}

	needV4 := wantV4 && hasV4 && (force || rec.LastIPv4 != v4 || rec.Status != ddns.StatusSynced)
	needV6 := wantV6 && hasV6 && (force || rec.LastIPv6 != v6 || rec.Status != ddns.StatusSynced)
	if !needV4 && !needV6 {
		return rec, nil
	}

	provider, err := a.buildDDNSProvider(prov)
	if err != nil {
		a.markDDNSError(&rec, &srv, err)
		return rec, err
	}

	var changedParts []string
	var errs []string
	if needV4 {
		res, err := provider.UpsertRecord(ctx, ddns.UpsertRequest{
			Zone:       rec.Zone,
			Domain:     rec.Domain,
			RecordType: "A",
			Value:      v4,
			TTL:        rec.TTL,
			Proxied:    rec.Proxied,
			RemoteID:   rec.RemoteV4ID,
		})
		if err != nil {
			errs = append(errs, "A: "+err.Error())
		} else {
			rec.RemoteV4ID = res.RemoteID
			if rec.LastIPv4 != v4 || res.Changed {
				changedParts = append(changedParts, "A="+v4)
			}
			rec.LastIPv4 = v4
		}
	}
	if needV6 {
		res, err := provider.UpsertRecord(ctx, ddns.UpsertRequest{
			Zone:       rec.Zone,
			Domain:     rec.Domain,
			RecordType: "AAAA",
			Value:      v6,
			TTL:        rec.TTL,
			Proxied:    rec.Proxied,
			RemoteID:   rec.RemoteV6ID,
		})
		if err != nil {
			errs = append(errs, "AAAA: "+err.Error())
		} else {
			rec.RemoteV6ID = res.RemoteID
			if rec.LastIPv6 != v6 || res.Changed {
				changedParts = append(changedParts, "AAAA="+v6)
			}
			rec.LastIPv6 = v6
		}
	}

	if len(errs) > 0 {
		syncErr := errors.New(strings.Join(errs, "; "))
		a.markDDNSError(&rec, &srv, syncErr)
		return rec, syncErr
	}

	now := time.Now().UTC()
	rec.Status = ddns.StatusSynced
	rec.LastError = ""
	rec.LastSyncedAt = &now
	_ = a.db.Model(&model.DDNSRecord{}).Where("id = ?", rec.ID).Updates(map[string]any{
		"last_ipv4":      rec.LastIPv4,
		"last_ipv6":      rec.LastIPv6,
		"remote_v4_id":   rec.RemoteV4ID,
		"remote_v6_id":   rec.RemoteV6ID,
		"status":         rec.Status,
		"last_error":     "",
		"last_synced_at": now,
	}).Error

	if rec.SyncServerAddress && !strings.EqualFold(strings.TrimSpace(srv.Address), rec.Domain) {
		if err := a.db.Model(&model.Server{}).Where("id = ?", srv.ID).Update("address", rec.Domain).Error; err == nil && a.orch != nil {
			a.runCallback(a.reconcileNodeAddresses, srv.ID)
		}
	}

	if len(changedParts) > 0 {
		recordPanelEvent(a.db, model.PanelEvent{
			Level:    panelEventLevelInfo,
			Category: "ddns",
			Action:   "sync",
			Target:   rec.Domain,
			ServerID: &srv.ID,
			Actor:    "system",
			Message:  fmt.Sprintf("DDNS 已更新 %s (%s)", rec.Domain, strings.Join(changedParts, ", ")),
		})
	}
	return rec, nil
}

func (a *App) markDDNSError(rec *model.DDNSRecord, srv *model.Server, err error) {
	rec.Status = ddns.StatusError
	rec.LastError = err.Error()
	_ = a.db.Model(&model.DDNSRecord{}).Where("id = ?", rec.ID).Updates(map[string]any{
		"last_ipv4":    rec.LastIPv4,
		"last_ipv6":    rec.LastIPv6,
		"remote_v4_id": rec.RemoteV4ID,
		"remote_v6_id": rec.RemoteV6ID,
		"status":       ddns.StatusError,
		"last_error":   err.Error(),
	}).Error
	recordPanelEvent(a.db, model.PanelEvent{
		Level:    panelEventLevelError,
		Category: "ddns",
		Action:   "sync_failed",
		Target:   rec.Domain,
		ServerID: &srv.ID,
		Actor:    "system",
		Message:  fmt.Sprintf("DDNS 同步失败：%s", rec.Domain),
		Error:    err.Error(),
	})
}
