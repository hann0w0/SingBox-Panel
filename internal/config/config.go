// Package config loads panel configuration from a YAML file with env overrides.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// PanelConfig is the panel server configuration.
type PanelConfig struct {
	// Environment controls security-sensitive development exceptions. Production
	// rejects insecure public URLs; development may use localhost HTTP.
	Environment string `yaml:"environment"`
	// Listen is the HTTP listen address, e.g. ":8080".
	Listen string `yaml:"listen"`
	// BaseURL is the public origin of the panel (used to build subscription
	// links and the agent one-line install command), e.g. https://panel.example.com.
	BaseURL string `yaml:"base_url"`
	// JWTSecret signs admin/user session tokens. Auto-generated if empty.
	JWTSecret string `yaml:"jwt_secret"`

	// AgentsDir holds prebuilt agent binaries served to VPSes by the one-line
	// installer, named singbox-panel-agent-linux-<arch>.
	AgentsDir string `yaml:"agents_dir"`

	// WebDir is the path to the compiled frontend static files (web/dist).
	// Defaults to "./web/dist"; override with SINGBOX_PANEL_WEB_DIR env or
	// the web_dir YAML field for binary installs.
	WebDir string `yaml:"web_dir"`

	// Timezone is the IANA zone used for user traffic history boundaries.
	// Server traffic and monthly reset cycles always use UTC.
	// Defaults to Asia/Shanghai.
	Timezone string `yaml:"timezone"`

	// TrustedProxies lists the reverse-proxy addresses or CIDRs whose
	// X-Real-IP header is believed. Empty keeps the default of any loopback,
	// private or link-local peer; set it when other hosts or containers on that
	// network could reach the panel directly and forge the header.
	TrustedProxies []string `yaml:"trusted_proxies"`

	Database     DatabaseConfig `yaml:"database"`
	Admin        AdminBootstrap `yaml:"admin"`
	Subscription SubConfig      `yaml:"subscription"`
}

// DatabaseConfig selects the backing store.
type DatabaseConfig struct {
	// Driver: sqlite | mysql | postgres.
	Driver string `yaml:"driver"`
	// DSN: for sqlite, a file path (e.g. ./data/singbox-panel.db); otherwise a full DSN.
	DSN string `yaml:"dsn"`
	// SkipMigrationBackup is an explicit operator override. Normal upgrades
	// continue to create a consistent SQLite snapshot before migration.
	SkipMigrationBackup bool `yaml:"skip_migration_backup,omitempty"`
	// Pool settings apply to MySQL and Postgres. SQLite is always constrained
	// to one connection to preserve deterministic transaction ordering.
	MaxOpenConns    int           `yaml:"max_open_conns"`
	MaxIdleConns    int           `yaml:"max_idle_conns"`
	ConnMaxLifetime time.Duration `yaml:"conn_max_lifetime"`
	ConnMaxIdleTime time.Duration `yaml:"conn_max_idle_time"`
}

// AdminBootstrap seeds the first admin account on an empty database.
type AdminBootstrap struct {
	Email    string `yaml:"email"`
	Password string `yaml:"password"`
}

// SubConfig tunes subscription output.
type SubConfig struct {
	// Prefix for the subscription path, default "/api/sub".
	PathPrefix string `yaml:"path_prefix"`
}

// Default returns a config with sensible defaults applied.
func Default() PanelConfig {
	return PanelConfig{
		Environment: "production",
		Listen:      ":8080",
		BaseURL:     "http://localhost:8080",
		AgentsDir:   "./dist/agents",
		WebDir:      "./web/dist",
		Timezone:    DefaultTimezone,
		Database: DatabaseConfig{
			Driver:          "sqlite",
			DSN:             "./data/singbox-panel.db",
			MaxOpenConns:    25,
			MaxIdleConns:    10,
			ConnMaxLifetime: 30 * time.Minute,
			ConnMaxIdleTime: 5 * time.Minute,
		},
		Subscription: SubConfig{
			PathPrefix: "/api/sub",
		},
	}
}

// Load reads a YAML config file, applies defaults for missing fields, then
// overlays environment variables (SINGBOX_PANEL_*).
func Load(path string) (PanelConfig, error) {
	cfg := Default()
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return cfg, fmt.Errorf("read config: %w", err)
		}
		dec := yaml.NewDecoder(bytes.NewReader(raw))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
			return cfg, fmt.Errorf("parse config: %w", err)
		}
	}
	if err := applyEnv(&cfg); err != nil {
		return cfg, err
	}
	applyDefaults(&cfg)
	return cfg, nil
}

// firstEnv returns the first non-empty value among the given env var names.
// Short, unprefixed names (ADMIN, ADMIN_PASSWORD, JWT_SECRET, BASE_URL) are
// accepted alongside the SINGBOX_PANEL_-prefixed ones for a simpler .env.
func firstEnv(names ...string) string {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return v
		}
	}
	return ""
}

func applyEnv(cfg *PanelConfig) error {
	if v := firstEnv("SINGBOX_PANEL_ENV"); v != "" {
		cfg.Environment = v
	}
	if v := firstEnv("LISTEN", "SINGBOX_PANEL_LISTEN"); v != "" {
		cfg.Listen = v
	}
	if v := firstEnv("SINGBOX_PANEL_BASE_URL", "BASE_URL", "WEB"); v != "" {
		cfg.BaseURL = v
	}
	if v := firstEnv("JWT_SECRET", "SINGBOX_PANEL_JWT_SECRET"); v != "" {
		cfg.JWTSecret = v
	}
	if v := firstEnv("SINGBOX_PANEL_AGENTS_DIR"); v != "" {
		cfg.AgentsDir = v
	}
	if v := firstEnv("SINGBOX_PANEL_WEB_DIR"); v != "" {
		cfg.WebDir = v
	}
	if v := firstEnv("SINGBOX_PANEL_TIMEZONE"); v != "" {
		cfg.Timezone = v
	}
	if v := firstEnv("SINGBOX_PANEL_TRUSTED_PROXIES"); v != "" {
		cfg.TrustedProxies = []string{}
		if !strings.EqualFold(strings.TrimSpace(v), "none") {
			for _, item := range strings.Split(v, ",") {
				if item = strings.TrimSpace(item); item != "" {
					cfg.TrustedProxies = append(cfg.TrustedProxies, item)
				}
			}
		}
	}
	if v := firstEnv("SINGBOX_PANEL_DB_DRIVER"); v != "" {
		cfg.Database.Driver = v
	}
	if v := firstEnv("SINGBOX_PANEL_DB_DSN"); v != "" {
		cfg.Database.DSN = v
	}
	if v := firstEnv("SINGBOX_PANEL_SKIP_MIGRATION_BACKUP"); v != "" {
		parsed, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("SINGBOX_PANEL_SKIP_MIGRATION_BACKUP: %w", err)
		}
		cfg.Database.SkipMigrationBackup = parsed
	}
	for _, item := range []struct {
		name string
		dest *int
	}{
		{"SINGBOX_PANEL_DB_MAX_OPEN_CONNS", &cfg.Database.MaxOpenConns},
		{"SINGBOX_PANEL_DB_MAX_IDLE_CONNS", &cfg.Database.MaxIdleConns},
	} {
		if v := firstEnv(item.name); v != "" {
			parsed, err := strconv.Atoi(v)
			if err != nil {
				return fmt.Errorf("%s must be an integer: %w", item.name, err)
			}
			*item.dest = parsed
		}
	}
	for _, item := range []struct {
		name string
		dest *time.Duration
	}{
		{"SINGBOX_PANEL_DB_CONN_MAX_LIFETIME", &cfg.Database.ConnMaxLifetime},
		{"SINGBOX_PANEL_DB_CONN_MAX_IDLE_TIME", &cfg.Database.ConnMaxIdleTime},
	} {
		if v := firstEnv(item.name); v != "" {
			parsed, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("%s must be a duration: %w", item.name, err)
			}
			*item.dest = parsed
		}
	}
	if v := firstEnv("ADMIN", "SINGBOX_PANEL_ADMIN_EMAIL"); v != "" {
		cfg.Admin.Email = v
	}
	if v := firstEnv("ADMIN_PASSWORD", "SINGBOX_PANEL_ADMIN_PASSWORD"); v != "" {
		cfg.Admin.Password = v
	} else if path := firstEnv("SINGBOX_PANEL_ADMIN_PASSWORD_FILE"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read SINGBOX_PANEL_ADMIN_PASSWORD_FILE: %w", err)
		}
		cfg.Admin.Password = strings.TrimRight(string(raw), "\r\n")
	}
	return nil
}

func applyDefaults(cfg *PanelConfig) {
	if cfg.Environment == "" {
		cfg.Environment = "production"
	}
	if cfg.Listen == "" {
		cfg.Listen = ":8080"
	}
	if cfg.Database.Driver == "" {
		cfg.Database.Driver = "sqlite"
	}
	if cfg.Database.Driver == "sqlite" && cfg.Database.DSN == "" {
		cfg.Database.DSN = "./data/singbox-panel.db"
	}
	if cfg.Database.MaxOpenConns == 0 {
		cfg.Database.MaxOpenConns = 25
	}
	if cfg.Database.MaxIdleConns == 0 {
		cfg.Database.MaxIdleConns = 10
	}
	if cfg.Database.ConnMaxLifetime == 0 {
		cfg.Database.ConnMaxLifetime = 30 * time.Minute
	}
	if cfg.Database.ConnMaxIdleTime == 0 {
		cfg.Database.ConnMaxIdleTime = 5 * time.Minute
	}
	if cfg.Subscription.PathPrefix == "" {
		cfg.Subscription.PathPrefix = "/api/sub"
	}
	if cfg.AgentsDir == "" {
		cfg.AgentsDir = "./dist/agents"
	}
	if cfg.WebDir == "" {
		cfg.WebDir = "./web/dist"
	}
	if strings.TrimSpace(cfg.Timezone) == "" {
		cfg.Timezone = DefaultTimezone
	}
}

// DefaultTimezone is used for traffic day boundaries when none is configured.
const DefaultTimezone = "Asia/Shanghai"

// Location resolves the configured timezone, falling back to the default
// and finally to UTC when the zone database lacks the name.
func (cfg PanelConfig) Location() *time.Location {
	for _, name := range []string{strings.TrimSpace(cfg.Timezone), DefaultTimezone} {
		if name == "" {
			continue
		}
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	return time.UTC
}

// TrustedProxyPrefixes parses TrustedProxies. A bare address is a single-host
// prefix. A nil result means "use the default private-network rule"; a non-nil
// empty slice means "trust no X-Real-IP headers".
func (cfg PanelConfig) TrustedProxyPrefixes() ([]netip.Prefix, error) {
	if cfg.TrustedProxies == nil {
		return nil, nil
	}
	prefixes := make([]netip.Prefix, 0, len(cfg.TrustedProxies))
	for _, raw := range cfg.TrustedProxies {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.EqualFold(raw, "none") {
			continue
		}
		if strings.Contains(raw, "/") {
			prefix, err := netip.ParsePrefix(raw)
			if err != nil {
				return nil, fmt.Errorf("trusted_proxies entry %q is not a valid CIDR: %w", raw, err)
			}
			prefix = prefix.Masked()
			if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
				prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96).Masked()
			}
			prefixes = append(prefixes, prefix)
			continue
		}
		addr, err := netip.ParseAddr(raw)
		if err != nil {
			return nil, fmt.Errorf("trusted_proxies entry %q is not a valid IP address: %w", raw, err)
		}
		addr = addr.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return prefixes, nil
}

// Validate checks settings that must be safe before the HTTP server starts.
// TLS terminates at the configured reverse proxy, so the panel itself still
// listens on HTTP internally; BaseURL is the externally reachable origin.
func (cfg PanelConfig) Validate() error {
	if cfg.Database.MaxOpenConns < 0 || cfg.Database.MaxIdleConns < 0 ||
		cfg.Database.ConnMaxLifetime < 0 || cfg.Database.ConnMaxIdleTime < 0 {
		return fmt.Errorf("database pool settings must not be negative")
	}
	if cfg.Database.MaxOpenConns > 0 && cfg.Database.MaxIdleConns > cfg.Database.MaxOpenConns {
		return fmt.Errorf("database max_idle_conns must not exceed max_open_conns")
	}
	if tz := strings.TrimSpace(cfg.Timezone); tz != "" {
		if _, err := time.LoadLocation(tz); err != nil {
			return fmt.Errorf("timezone %q is not a valid IANA zone: %w", tz, err)
		}
	}
	if _, err := cfg.TrustedProxyPrefixes(); err != nil {
		return err
	}
	if err := validateSubscriptionPathPrefix(cfg.Subscription.PathPrefix); err != nil {
		return err
	}
	env := strings.ToLower(strings.TrimSpace(cfg.Environment))
	if env == "" {
		env = "production"
	}
	if env != "production" && env != "development" {
		return fmt.Errorf("environment must be production or development")
	}
	u, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || u.Host == "" {
		return fmt.Errorf("base_url must be an absolute URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("base_url must not contain credentials, query, or fragment")
	}
	if u.Path != "" && u.Path != "/" {
		return fmt.Errorf("base_url must be an origin without a path")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("base_url scheme must be https or http")
	}
	if env != "development" && u.Scheme != "https" {
		return fmt.Errorf("production base_url must use HTTPS; set SINGBOX_PANEL_ENV=development only for local HTTP testing")
	}
	return nil
}

func validateSubscriptionPathPrefix(raw string) error {
	if raw == "" {
		return nil
	}
	if strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, " \t\r\n?#\\") {
		return fmt.Errorf("subscription.path_prefix %q must not contain whitespace, query, fragment, or backslash", raw)
	}
	if !strings.HasPrefix(raw, "/") || raw == "/" || strings.Contains(raw, "//") {
		return fmt.Errorf("subscription.path_prefix %q must start with '/' and be a non-root clean path", raw)
	}
	trimmed := strings.TrimRight(raw, "/")
	if trimmed == "" || trimmed == "/api" {
		return fmt.Errorf("subscription.path_prefix %q collides with reserved root/API path", raw)
	}
	for _, reserved := range []string{
		"/api/admin", "/api/auth", "/api/user", "/api/agent",
		"/api/health", "/api/ready", "/assets", "/logos",
	} {
		if trimmed == reserved || strings.HasPrefix(trimmed, reserved+"/") {
			return fmt.Errorf("subscription.path_prefix %q collides with reserved path %s", raw, reserved)
		}
	}
	return nil
}
