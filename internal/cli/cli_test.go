package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bykenx/antigravity-proxy-macos/internal/config"
	"github.com/bykenx/antigravity-proxy-macos/internal/paths"
)

func TestRunVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"version"}, &out, &errOut); code != 0 {
		t.Fatalf("code = %d, stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "0.1.0") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestRunUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"nope"}, &out, &errOut); code != 2 {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(errOut.String(), "unknown command") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestConfigSetAndShow(t *testing.T) {
	t.Setenv("AQP_HOME", t.TempDir())
	t.Setenv("AQP_CONFIG", "")
	p, err := paths.Default()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Proxy.Password = "secret"
	if err := config.Save(p.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	code := Run([]string{"config", "set", "proxy.port=7891", "proxy.type=http", "proxy_rules.allowed_ports=80,443"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d stderr=%s", code, errOut.String())
	}
	loaded, err := config.Load(p.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Proxy.Port != 7891 || loaded.Proxy.Type != "http" {
		t.Fatalf("config = %+v", loaded.Proxy)
	}
	if len(loaded.ProxyRules.AllowedPorts) != 2 {
		t.Fatalf("ports = %v", loaded.ProxyRules.AllowedPorts)
	}

	out.Reset()
	errOut.Reset()
	code = Run([]string{"config", "show"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("show code=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"password": "***"`) {
		t.Fatalf("password not redacted: %s", out.String())
	}
	if strings.Contains(out.String(), "secret") {
		t.Fatalf("secret leaked: %s", out.String())
	}
}

func TestConfigSetRejectsBadValue(t *testing.T) {
	t.Setenv("AQP_HOME", t.TempDir())
	p, _ := paths.Default()
	_ = p.Ensure()
	if err := config.Save(p.ConfigPath, config.Default()); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Run([]string{"config", "set", "proxy.port=not-a-number"}, &out, &errOut); code != 2 {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(errOut.String(), "expected integer") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestStatusJSONWithoutConfig(t *testing.T) {
	t.Setenv("AQP_HOME", t.TempDir())
	var out, errOut bytes.Buffer
	if code := Run([]string{"status", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("code=%d stderr=%s", code, errOut.String())
	}
	var decoded map[string]any
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if decoded["config_valid"] != false {
		t.Fatalf("config_valid = %v", decoded["config_valid"])
	}
}

func TestInstallDryRun(t *testing.T) {
	t.Setenv("AQP_HOME", t.TempDir())
	var out, errOut bytes.Buffer
	if code := Run([]string{"install", "--dry-run"}, &out, &errOut); code != 0 {
		t.Fatalf("code=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "would create launcher app") {
		t.Fatalf("output = %s", out.String())
	}
	p, _ := paths.Default()
	if _, err := os.Stat(p.ConfigPath); !os.IsNotExist(err) {
		t.Fatal("dry-run wrote config")
	}
}

func TestStopWhenNotRunning(t *testing.T) {
	t.Setenv("AQP_HOME", t.TempDir())
	var out, errOut bytes.Buffer
	if code := Run([]string{"stop"}, &out, &errOut); code != 1 {
		t.Fatalf("code = %d", code)
	}
}

func TestLogsMissing(t *testing.T) {
	t.Setenv("AQP_HOME", t.TempDir())
	var out, errOut bytes.Buffer
	if code := Run([]string{"logs"}, &out, &errOut); code != 1 {
		t.Fatalf("code = %d", code)
	}
}

func TestTailFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	if err := os.WriteFile(path, []byte("1\n2\n3\n4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := tailFile(path, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got != "3\n4\n" {
		t.Fatalf("got %q", got)
	}
}

func TestApplyConfigValue(t *testing.T) {
	cfg := config.Default()
	cases := []struct {
		key   string
		value string
		check func() bool
	}{
		{"proxy.host", "10.0.0.1", func() bool { return cfg.Proxy.Host == "10.0.0.1" }},
		{"proxy.port", "7891", func() bool { return cfg.Proxy.Port == 7891 }},
		{"bridge.enabled", "false", func() bool { return !cfg.Bridge.Enabled }},
		{"chromium.disable_quic", "false", func() bool { return !cfg.Chromium.DisableQUIC }},
		{"proxy_rules.allowed_ports", "80,443", func() bool { return len(cfg.ProxyRules.AllowedPorts) == 2 }},
		{"proxy_rules.bypass_domains", "a.com,b.com", func() bool { return len(cfg.ProxyRules.BypassDomains) == 2 }},
		{"launch.method", "open", func() bool { return cfg.Launch.Method == "open" }},
		{"logging.level", "debug", func() bool { return cfg.Logging.Level == "debug" }},
		{"doctor.probe_target", "example.com:443", func() bool { return cfg.Doctor.ProbeTarget == "example.com:443" }},
	}
	for _, tc := range cases {
		if err := applyConfigValue(cfg, tc.key, tc.value); err != nil {
			t.Fatalf("%s: %v", tc.key, err)
		}
		if !tc.check() {
			t.Fatalf("%s did not apply", tc.key)
		}
	}
	if err := applyConfigValue(cfg, "unknown.key", "x"); err == nil {
		t.Fatal("unknown key should fail")
	}
}
