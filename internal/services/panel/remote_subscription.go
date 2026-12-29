package panel

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hann0w0/singbox-panel/internal/domain/singbox"
)

const (
	remoteSubscriptionTimeout      = 15 * time.Second
	remoteSubscriptionMaxRedirects = 3
)

// singleRemoteSubscriptionURL accepts only a single HTTP(S) URL. URLs found
// inside pasted or downloaded subscription content are deliberately never
// followed.
func singleRemoteSubscriptionURL(source string) (*url.URL, bool) {
	if strings.ContainsAny(source, "\r\n") {
		return nil, false
	}
	u, err := url.ParseRequestURI(strings.TrimSpace(source))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, false
	}
	return u, true
}

type redactedHTTPError struct {
	msg   string
	cause error
}

func (e *redactedHTTPError) Error() string { return e.msg }
func (e *redactedHTTPError) Unwrap() error { return e.cause }

func redactURLToOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Scheme == "" || u.Host == "" {
		return "<redacted>"
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
}

// sanitizeHTTPError strips credentials, paths, query parameters, and fragments
// from any *url.Error (preserving Op, scheme://host, and the wrapped error chain
// so errors.Is checks for context.Canceled and context.DeadlineExceeded stay intact).
func sanitizeHTTPError(err error) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	cleanURL := redactURLToOrigin(urlErr.URL)
	cleanInner := sanitizeHTTPError(urlErr.Err)
	sanitized := &url.Error{
		Op:  urlErr.Op,
		URL: cleanURL,
		Err: cleanInner,
	}
	if direct, ok := err.(*url.Error); ok && direct == urlErr {
		return sanitized
	}
	msg := err.Error()
	if rawInner := urlErr.Error(); rawInner != "" && strings.Contains(msg, rawInner) {
		msg = strings.ReplaceAll(msg, rawInner, sanitized.Error())
	} else if urlErr.URL != "" {
		msg = strings.ReplaceAll(msg, strconv.Quote(urlErr.URL), strconv.Quote(cleanURL))
		msg = strings.ReplaceAll(msg, urlErr.URL, cleanURL)
	}
	return &redactedHTTPError{msg: msg, cause: sanitized}
}

// fetchRemoteSubscription downloads a subscription while preventing local or
// private network access, including DNS rebinding between validation and dial.
func fetchRemoteSubscription(parent context.Context, u *url.URL) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, remoteSubscriptionTimeout)
	defer cancel()
	if err := validateRemoteSubscriptionURL(ctx, u); err != nil {
		return nil, err
	}

	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialPublicSubscriptionAddress,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		IdleConnTimeout:       15 * time.Second,
		DisableKeepAlives:     true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   remoteSubscriptionTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > remoteSubscriptionMaxRedirects {
				return errors.New("订阅地址重定向次数过多")
			}
			return validateRemoteSubscriptionURL(req.Context(), req.URL)
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("订阅地址无效: %w", sanitizeHTTPError(err))
	}
	req.Header.Set("Accept", "text/yaml, application/yaml, text/plain, application/octet-stream;q=0.9, */*;q=0.1")
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("User-Agent", "SingBox-Panel/1 subscription-import")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("获取订阅失败: %w", sanitizeHTTPError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("订阅服务器返回 HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > singbox.SubscriptionImportMaxBytes {
		return nil, fmt.Errorf("订阅响应超过 %d 字节限制", singbox.SubscriptionImportMaxBytes)
	}

	reader := io.LimitReader(resp.Body, singbox.SubscriptionImportMaxBytes+1)
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(reader)
		if err != nil {
			return nil, fmt.Errorf("解压订阅响应失败: %w", err)
		}
		defer gz.Close()
		reader = io.LimitReader(gz, singbox.SubscriptionImportMaxBytes+1)
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("读取订阅响应失败: %w", err)
	}
	if len(body) > singbox.SubscriptionImportMaxBytes {
		return nil, fmt.Errorf("订阅响应超过 %d 字节限制", singbox.SubscriptionImportMaxBytes)
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil, errors.New("订阅服务器返回空内容")
	}
	return body, nil
}

func validateRemoteSubscriptionURL(ctx context.Context, u *url.URL) error {
	if u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("仅支持 HTTP(S) 订阅地址")
	}
	if u.User != nil {
		return errors.New("订阅地址不能包含 URL 用户名或密码")
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return errors.New("订阅地址端口无效")
		}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return errors.New("订阅地址指向本机或内网，已拒绝")
	}
	ips, err := resolveSubscriptionHost(ctx, host)
	if err != nil {
		return fmt.Errorf("解析订阅服务器失败: %w", err)
	}
	return requirePublicSubscriptionIPs(ips)
}

func isAmbiguousNumericHost(host string) bool {
	if host == "" || strings.Contains(host, ":") {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	// RFC 3696 §2: valid public TLDs are never all-numeric or 0x-hex literals.
	// Rejecting numeric/hex final labels blocks decimal (2130706433), octal
	// (0177.0.0.1), hex (0x7f000001), and shorthand (127.1) IPv4 notations.
	last := host
	if dot := strings.LastIndexByte(host, '.'); dot >= 0 {
		last = host[dot+1:]
	}
	if last == "" {
		return true
	}
	if strings.HasPrefix(last, "0x") || strings.HasPrefix(last, "0X") {
		hexPart := last[2:]
		if len(hexPart) == 0 {
			return true
		}
		for i := 0; i < len(hexPart); i++ {
			c := hexPart[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(last); i++ {
		if last[i] < '0' || last[i] > '9' {
			return false
		}
	}
	return true
}

func resolveSubscriptionHost(ctx context.Context, host string) ([]net.IP, error) {
	if zoneAt := strings.LastIndexByte(host, '%'); zoneAt >= 0 {
		host = host[:zoneAt]
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return []net.IP{addr.AsSlice()}, nil
	}
	if isAmbiguousNumericHost(host) {
		return nil, errors.New("订阅地址包含非标准数字 IP 写法，已拒绝")
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, addr := range addrs {
		ips = append(ips, addr.IP)
	}
	if len(ips) == 0 {
		return nil, errors.New("域名没有 IP 地址")
	}
	return ips, nil
}

func requirePublicSubscriptionIPs(ips []net.IP) error {
	if len(ips) == 0 {
		return errors.New("订阅地址没有可用 IP")
	}
	for _, ip := range ips {
		if ip == nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
			ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() ||
			isSpecialUseSubscriptionIP(ip) {
			return errors.New("订阅地址指向本机或内网，已拒绝")
		}
	}
	return nil
}

func isSpecialUseSubscriptionIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	for _, prefix := range []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("::/96"),
		netip.MustParsePrefix("64:ff9b::/96"),
		netip.MustParsePrefix("64:ff9b:1::/48"),
		netip.MustParsePrefix("100::/64"),
		netip.MustParsePrefix("2001::/23"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2002::/16"),
		netip.MustParsePrefix("fec0::/10"),
	} {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// dialPublicSubscriptionAddress resolves and validates the destination again
// immediately before opening the socket. This closes the DNS-rebinding gap
// between initial URL validation and http.Transport's connection attempt.
func dialPublicSubscriptionAddress(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("订阅服务器地址无效: %w", err)
	}
	ips, err := resolveSubscriptionHost(ctx, host)
	if err != nil {
		return nil, err
	}
	if err := requirePublicSubscriptionIPs(ips); err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 8 * time.Second, KeepAlive: -1}
	var lastErr error
	for _, ip := range ips {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}
