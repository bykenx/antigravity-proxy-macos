package bypass

import (
	"strings"
	"testing"

	"github.com/bykenx/antigravity-proxy-macos/internal/config"
)

func TestDecide(t *testing.T) {
	rules := config.Default().ProxyRules
	m, err := New(rules)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		host string
		port int
		want Decision
	}{
		{"localhost", 443, Direct},
		{"127.0.0.1", 443, Direct},
		{"127.0.0.2", 443, Direct},
		{"::1", 443, Direct},
		{"10.1.2.3", 443, Direct},
		{"192.168.1.1", 443, Direct},
		{"example.com", 443, Proxy},
		{"example.com", 80, Proxy},
		{"example.com", 22, Direct},
		{"example.com", 3478, Proxy},
		{"api.example.com", 22, Direct},
		{"foo.local", 443, Direct},
	}
	for _, tt := range tests {
		if got := m.Decide(tt.host, tt.port); got != tt.want {
			t.Errorf("Decide(%q,%d) = %s, want %s", tt.host, tt.port, got, tt.want)
		}
	}
}

func TestBlockAction(t *testing.T) {
	rules := config.Default().ProxyRules
	rules.AllowedPorts = []int{80}
	rules.DisallowedAction = "block"
	m, err := New(rules)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Decide("example.com", 443); got != Block {
		t.Fatalf("got %s, want block", got)
	}
	if got := m.Decide("example.com", 80); got != Proxy {
		t.Fatalf("got %s, want proxy", got)
	}
}

func TestEmptyAllowedPortsMeansAll(t *testing.T) {
	rules := config.Default().ProxyRules
	rules.AllowedPorts = nil
	m, err := New(rules)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Decide("example.com", 12345); got != Proxy {
		t.Fatalf("got %s, want proxy", got)
	}
}

func TestDomainRules(t *testing.T) {
	rules := config.Default().ProxyRules
	rules.BypassDomains = []string{"*.corp.example.com", "exact.example.com", "*.local"}
	m, err := New(rules)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]Decision{
		"a.corp.example.com": Direct,
		"corp.example.com":   Direct,
		"exact.example.com":  Direct,
		"other.example.com":  Proxy,
		"foo.local":          Direct,
	}
	for host, want := range cases {
		if got := m.Decide(host, 443); got != want {
			t.Errorf("Decide(%q) = %s, want %s", host, got, want)
		}
	}
}

func TestDefaultPrivateDisabled(t *testing.T) {
	rules := config.Default().ProxyRules
	rules.UseDefaultPrivate = false
	rules.BypassCIDRs = nil
	m, err := New(rules)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Decide("10.1.2.3", 443); got != Proxy {
		t.Fatalf("got %s, want proxy", got)
	}
	// Loopback is always direct.
	if got := m.Decide("127.0.0.1", 443); got != Direct {
		t.Fatalf("got %s, want direct", got)
	}
}

func TestNoProxyStrings(t *testing.T) {
	m, err := New(config.Default().ProxyRules)
	if err != nil {
		t.Fatal(err)
	}
	noProxy := m.NoProxyString()
	for _, want := range []string{"localhost", "127.0.0.1", "::1", "10.0.0.0/8", ".local"} {
		if !strings.Contains(noProxy, want) {
			t.Errorf("NO_PROXY %q missing %q", noProxy, want)
		}
	}
	chromium := m.ChromiumBypassString()
	for _, want := range []string{"<local>", "localhost", "[::1]", "*.local"} {
		if !strings.Contains(chromium, want) {
			t.Errorf("Chromium bypass %q missing %q", chromium, want)
		}
	}
	if strings.Contains(chromium, ",") {
		t.Errorf("Chromium bypass list must use semicolons: %q", chromium)
	}
}

func TestParseTarget(t *testing.T) {
	tests := []struct {
		in       string
		def      int
		wantHost string
		wantPort int
		wantErr  bool
	}{
		{"example.com:443", 80, "example.com", 443, false},
		{"example.com", 80, "example.com", 80, false},
		{"[::1]:443", 80, "::1", 443, false},
		{"example.com:0", 80, "", 0, true},
		{"example.com:99999", 80, "", 0, true},
	}
	for _, tt := range tests {
		host, port, err := ParseTarget(tt.in, tt.def)
		if tt.wantErr {
			if err == nil {
				t.Errorf("ParseTarget(%q) expected error", tt.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseTarget(%q): %v", tt.in, err)
			continue
		}
		if host != tt.wantHost || port != tt.wantPort {
			t.Errorf("ParseTarget(%q) = %s:%d, want %s:%d", tt.in, host, port, tt.wantHost, tt.wantPort)
		}
	}
}
