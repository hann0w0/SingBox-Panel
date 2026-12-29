package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPanelConfigValidateRequiresHTTPSOutsideDevelopment(t *testing.T) {
	for _, cfg := range []PanelConfig{
		{Environment: "production", BaseURL: "http://panel.example.com"},
		{Environment: "", BaseURL: "http://panel.example.com"},
	} {
		if err := cfg.Validate(); err == nil {
			t.Fatalf("Validate() accepted insecure production config: %#v", cfg)
		}
	}
}

func TestPanelConfigValidateAllowsLocalHTTPOnlyInDevelopment(t *testing.T) {
	if err := (PanelConfig{Environment: "development", BaseURL: "http://127.0.0.1:8080"}).Validate(); err != nil {
		t.Fatalf("development HTTP config rejected: %v", err)
	}
	if err := (PanelConfig{Environment: "production", BaseURL: "https://panel.example.com"}).Validate(); err != nil {
		t.Fatalf("production HTTPS config rejected: %v", err)
	}
}

func TestPanelConfigValidateRejectsAmbiguousURLs(t *testing.T) {
	for _, raw := range []string{
		"panel.example.com",
		"https://user:pass@panel.example.com",
		"https://panel.example.com/?token=secret",
		"https://panel.example.com/#admin",
	} {
		if err := (PanelConfig{Environment: "production", BaseURL: raw}).Validate(); err == nil {
			t.Fatalf("Validate() accepted unsafe URL %q", raw)
		}
	}
}

func TestDatabasePoolConfigLoadsDurationsAndEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "panel.yaml")
	if err := os.WriteFile(path, []byte(`
environment: development
base_url: http://127.0.0.1:8080
database:
  driver: postgres
  dsn: test
  max_open_conns: 40
  max_idle_conns: 12
  conn_max_lifetime: 45m
  conn_max_idle_time: 7m
`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SINGBOX_PANEL_DB_MAX_OPEN_CONNS", "50")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.MaxOpenConns != 50 || cfg.Database.MaxIdleConns != 12 ||
		cfg.Database.ConnMaxLifetime != 45*time.Minute || cfg.Database.ConnMaxIdleTime != 7*time.Minute {
		t.Fatalf("unexpected pool config: %+v", cfg.Database)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestDatabasePoolConfigRejectsInvalidEnvironmentValue(t *testing.T) {
	t.Setenv("SINGBOX_PANEL_DB_CONN_MAX_LIFETIME", "tomorrow")
	if _, err := Load(""); err == nil {
		t.Fatal("invalid pool duration was accepted")
	}
}

func TestTrustedProxiesParseAndValidate(t *testing.T) {
	t.Setenv("SINGBOX_PANEL_TRUSTED_PROXIES", "127.0.0.1, 172.18.0.0/16 ,::1")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	prefixes, err := cfg.TrustedProxyPrefixes()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"127.0.0.1/32", "172.18.0.0/16", "::1/128"}
	if len(prefixes) != len(want) {
		t.Fatalf("prefixes = %v", prefixes)
	}
	for i, p := range prefixes {
		if p.String() != want[i] {
			t.Fatalf("prefix %d = %s, want %s", i, p, want[i])
		}
	}
	cfg.BaseURL = "https://panel.example.com"
	cfg.TrustedProxies = []string{"not-an-ip"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("invalid trusted proxy accepted")
	}
}

func TestExplicitEmptyTrustedProxiesDisablesDefaultTrust(t *testing.T) {
	t.Setenv("SINGBOX_PANEL_TRUSTED_PROXIES", "none")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	prefixes, err := cfg.TrustedProxyPrefixes()
	if err != nil {
		t.Fatal(err)
	}
	if prefixes == nil || len(prefixes) != 0 {
		t.Fatalf("explicit empty trusted_proxies = %v, want non-nil empty", prefixes)
	}
}

func TestTrustedProxyIPv4MappedCIDRAndSubscriptionPrefixValidation(t *testing.T) {
	cfg := PanelConfig{
		Environment:    "production",
		BaseURL:        "https://panel.example.com",
		TrustedProxies: []string{"::ffff:127.0.0.0/104"},
	}
	prefixes, err := cfg.TrustedProxyPrefixes()
	if err != nil {
		t.Fatal(err)
	}
	if len(prefixes) != 1 || prefixes[0].String() != "127.0.0.0/8" {
		t.Fatalf("normalized mapped CIDR = %v, want [127.0.0.0/8]", prefixes)
	}

	for _, bad := range []string{"/", "api/sub", "/api/admin", "/api/admin/sub", "/api", "/sub?foo=1", "/api//sub", "/assets"} {
		cfg.Subscription.PathPrefix = bad
		if err := cfg.Validate(); err == nil {
			t.Fatalf("Validate() accepted unsafe subscription.path_prefix %q", bad)
		}
	}
	for _, good := range []string{"", "/api/sub", "/s", "/custom/sub"} {
		cfg.Subscription.PathPrefix = good
		if err := cfg.Validate(); err != nil {
			t.Fatalf("Validate() rejected valid subscription.path_prefix %q: %v", good, err)
		}
	}
}

func TestAdminPasswordFileEnvSupport(t *testing.T) {
	secretFile := filepath.Join(t.TempDir(), "admin_password")
	if err := os.WriteFile(secretFile, []byte("from-secret-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADMIN_PASSWORD", "")
	t.Setenv("SINGBOX_PANEL_ADMIN_PASSWORD", "")
	t.Setenv("SINGBOX_PANEL_ADMIN_PASSWORD_FILE", secretFile)
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load with password file: %v", err)
	}
	if cfg.Admin.Password != "from-secret-file" {
		t.Fatalf("Admin.Password = %q, want from-secret-file", cfg.Admin.Password)
	}

	t.Setenv("SINGBOX_PANEL_ADMIN_PASSWORD_FILE", filepath.Join(t.TempDir(), "missing"))
	if _, err := Load(""); err == nil {
		t.Fatal("expected unreadable SINGBOX_PANEL_ADMIN_PASSWORD_FILE to fail")
	}
}
