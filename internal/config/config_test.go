package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDefaultRoundTripAndPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := Save(path, Default()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("permissions = %04o, want 0600", got)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Proxy.Port != 7890 || cfg.Proxy.Type != "auto" {
		t.Fatalf("unexpected proxy defaults: %+v", cfg.Proxy)
	}
	if !cfg.Bridge.Enabled || cfg.Bridge.Listen != "127.0.0.1:17890" {
		t.Fatalf("unexpected bridge defaults: %+v", cfg.Bridge)
	}
	if len(cfg.ProxyRules.AllowedPorts) != 3 {
		t.Fatalf("allowed ports = %v", cfg.ProxyRules.AllowedPorts)
	}
}

func TestLoadAppliesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"proxy":{"host":"127.0.0.1","port":7891}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Proxy.Type != "auto" {
		t.Fatalf("type = %q", cfg.Proxy.Type)
	}
	if !cfg.Bridge.Enabled || cfg.Bridge.DialTimeoutMS != 10000 {
		t.Fatalf("bridge defaults not applied: %+v", cfg.Bridge)
	}
	if !cfg.Chromium.DisableQUIC {
		t.Fatal("disable_quic default not applied")
	}
}

func TestValidateRejectsBadValues(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{"port zero", func(c *Config) { c.Proxy.Port = 0 }},
		{"bad type", func(c *Config) { c.Proxy.Type = "socks4" }},
		{"non-loopback bridge", func(c *Config) { c.Bridge.Listen = "0.0.0.0:17890" }},
		{"empty-host bridge", func(c *Config) { c.Bridge.Listen = ":17890" }},
		{"bad bridge port", func(c *Config) { c.Bridge.Listen = "127.0.0.1:99999" }},
		{"bad listen", func(c *Config) { c.Bridge.Listen = "nope" }},
		{"bad cidr", func(c *Config) { c.ProxyRules.BypassCIDRs = []string{"not-a-cidr"} }},
		{"bad action", func(c *Config) { c.ProxyRules.DisallowedAction = "allow" }},
		{"bad quit mode", func(c *Config) { c.App.QuitRunning = "always" }},
		{"bad on error", func(c *Config) { c.Launch.OnProxyError = "ignore" }},
		{"bad launch method", func(c *Config) { c.Launch.Method = "spawn" }},
		{"relative app", func(c *Config) { c.App.Path = "Antigravity.app" }},
		{"bad logging", func(c *Config) { c.Logging.Level = "verbose" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Default()
			tt.mutate(cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected validation error")
			}
		})
	}
}

func TestNormalizeDedupesAndSorts(t *testing.T) {
	cfg := Default()
	cfg.ProxyRules.AllowedPorts = []int{443, 80, 443, 0, 70000}
	cfg.ProxyRules.BypassDomains = []string{" a.com ", "a.com", ""}
	cfg.Normalize()
	if got := strings.Join(intsToStrings(cfg.ProxyRules.AllowedPorts), ","); got != "80,443" {
		t.Fatalf("ports = %s", got)
	}
	if len(cfg.ProxyRules.BypassDomains) != 1 || cfg.ProxyRules.BypassDomains[0] != "a.com" {
		t.Fatalf("domains = %v", cfg.ProxyRules.BypassDomains)
	}
}

func intsToStrings(in []int) []string {
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = strconv.Itoa(v)
	}
	return out
}

func TestRedactedAndHash(t *testing.T) {
	cfg := Default()
	cfg.Proxy.Password = "secret"
	red := cfg.Redacted()
	if red.Proxy.Password != "***" {
		t.Fatalf("redacted password = %q", red.Proxy.Password)
	}
	if cfg.Proxy.Password != "secret" {
		t.Fatal("original password mutated")
	}
	before := cfg.Hash()
	cfg.Proxy.Port = 7891
	if cfg.Hash() == before {
		t.Fatal("hash did not change")
	}
}

func TestSaveWithBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := Default()
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Proxy.Port = 7891
	if err := SaveWithBackup(path, cfg); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(backup), `"port": 7890`) {
		t.Fatalf("backup does not contain old port: %s", backup)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Proxy.Port != 7891 {
		t.Fatalf("port = %d", loaded.Proxy.Port)
	}
}

func TestBridgeEndpoint(t *testing.T) {
	cfg := Default()
	host, port, err := cfg.BridgeEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	if host != "127.0.0.1" || port != 17890 {
		t.Fatalf("got %s:%d", host, port)
	}
}
