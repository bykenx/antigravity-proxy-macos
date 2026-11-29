// Package config contains the JSON schema, defaults, validation and persistence
// for the macOS implementation.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// DefaultPrivateCIDRs are the RFC1918/loopback/link-local ranges that are
// bypassed by default. They match the Windows implementation's
// use_default_private behaviour, with explicit loopback handling in bypass.
var DefaultPrivateCIDRs = []string{
	"127.0.0.0/8",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"169.254.0.0/16",
	"::1/128",
	"fe80::/10",
	"fc00::/7",
}

// Config is the complete on-disk configuration.
type Config struct {
	Proxy      ProxyConfig    `json:"proxy"`
	App        AppConfig      `json:"app"`
	Bridge     BridgeConfig   `json:"bridge"`
	Chromium   ChromiumConfig `json:"chromium"`
	ProxyRules ProxyRules     `json:"proxy_rules"`
	Launch     LaunchConfig   `json:"launch"`
	Logging    LoggingConfig  `json:"logging"`
	Doctor     DoctorConfig   `json:"doctor"`
}

// ProxyConfig describes the upstream proxy.
type ProxyConfig struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Type     string `json:"type"` // auto | socks5 | http | https
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

// AppConfig describes the Antigravity app to launch.
type AppConfig struct {
	BundleID    string `json:"bundle_id"`
	Path        string `json:"path"`
	QuitRunning string `json:"quit_running"` // prompt | auto | never
}

// BridgeConfig describes the loopback proxy bridge.
type BridgeConfig struct {
	Enabled            bool   `json:"enabled"`
	Listen             string `json:"listen"`
	DialTimeoutMS      int    `json:"dial_timeout_ms"`
	HandshakeTimeoutMS int    `json:"handshake_timeout_ms"`
	IdleTimeoutMS      int    `json:"idle_timeout_ms"`
}

// ChromiumConfig controls Electron/Chromium switches.
type ChromiumConfig struct {
	DisableQUIC              bool `json:"disable_quic"`
	ForceWebRTCNonProxiedUDP bool `json:"force_webrtc_non_proxied_udp"`
}

// ProxyRules controls routing and bypass behaviour.
type ProxyRules struct {
	AllowedPorts      []int    `json:"allowed_ports"`
	DisallowedAction  string   `json:"disallowed_action"` // direct | block
	UseDefaultPrivate bool     `json:"use_default_private"`
	BypassDomains     []string `json:"bypass_domains"`
	BypassCIDRs       []string `json:"bypass_cidrs"`
}

// LaunchConfig controls the launch/relaunch behaviour.
type LaunchConfig struct {
	Method         string `json:"method"`         // exec | open
	OnProxyError   string `json:"on_proxy_error"` // direct | abort
	Notify         bool   `json:"notify"`
	WaitForStartMS int    `json:"wait_for_start_ms"`
}

// LoggingConfig controls log rotation.
type LoggingConfig struct {
	Level     string `json:"level"` // debug | info | warn | error
	MaxSizeMB int    `json:"max_size_mb"`
	Files     int    `json:"files"`
}

// DoctorConfig controls optional doctor probes.
type DoctorConfig struct {
	ProbeTarget string `json:"probe_target,omitempty"`
}

// Default returns a complete configuration with production defaults.
func Default() *Config {
	return &Config{
		Proxy: ProxyConfig{
			Host: "127.0.0.1",
			Port: 7890,
			Type: "auto",
		},
		App: AppConfig{
			BundleID:    "com.google.antigravity",
			Path:        "/Applications/Antigravity.app",
			QuitRunning: "prompt",
		},
		Bridge: BridgeConfig{
			Enabled:            true,
			Listen:             "127.0.0.1:17890",
			DialTimeoutMS:      10000,
			HandshakeTimeoutMS: 10000,
			IdleTimeoutMS:      300000,
		},
		Chromium: ChromiumConfig{
			DisableQUIC: true,
		},
		ProxyRules: ProxyRules{
			AllowedPorts:      []int{80, 443, 3478},
			DisallowedAction:  "direct",
			UseDefaultPrivate: true,
			BypassDomains:     []string{"localhost", "*.local"},
			BypassCIDRs:       append([]string(nil), DefaultPrivateCIDRs...),
		},
		Launch: LaunchConfig{
			Method:         "exec",
			OnProxyError:   "direct",
			Notify:         true,
			WaitForStartMS: 5000,
		},
		Logging: LoggingConfig{
			Level:     "info",
			MaxSizeMB: 5,
			Files:     3,
		},
	}
}

// Load reads, normalises and validates a config file.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg := Default()
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", path, err)
	}
	return cfg, nil
}

// LoadOrCreate creates the file with defaults when it does not exist.
func LoadOrCreate(path string) (*Config, error) {
	if _, err := os.Stat(path); err == nil {
		return Load(path)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	cfg := Default()
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := Save(path, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Save writes the config atomically with 0600 permissions.
func Save(path string, cfg *Config) error {
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace config: %w", err)
	}
	return nil
}

// SaveWithBackup copies an existing config to <path>.bak before writing.
func SaveWithBackup(path string, cfg *Config) error {
	if old, err := os.ReadFile(path); err == nil {
		if err := os.WriteFile(path+".bak", old, 0o600); err != nil {
			return fmt.Errorf("write config backup: %w", err)
		}
	}
	return Save(path, cfg)
}

// Normalize trims and canonicalises user input.
func (c *Config) Normalize() {
	c.Proxy.Host = strings.TrimSpace(c.Proxy.Host)
	c.Proxy.Type = strings.ToLower(strings.TrimSpace(c.Proxy.Type))
	c.App.BundleID = strings.TrimSpace(c.App.BundleID)
	c.App.Path = strings.TrimSpace(c.App.Path)
	c.App.QuitRunning = strings.ToLower(strings.TrimSpace(c.App.QuitRunning))
	c.Bridge.Listen = strings.TrimSpace(c.Bridge.Listen)
	c.ProxyRules.DisallowedAction = strings.ToLower(strings.TrimSpace(c.ProxyRules.DisallowedAction))
	c.Launch.Method = strings.ToLower(strings.TrimSpace(c.Launch.Method))
	c.Launch.OnProxyError = strings.ToLower(strings.TrimSpace(c.Launch.OnProxyError))
	c.Logging.Level = strings.ToLower(strings.TrimSpace(c.Logging.Level))
	c.Doctor.ProbeTarget = strings.TrimSpace(c.Doctor.ProbeTarget)

	seenPorts := map[int]bool{}
	var ports []int
	for _, port := range c.ProxyRules.AllowedPorts {
		if port <= 0 || port > 65535 || seenPorts[port] {
			continue
		}
		seenPorts[port] = true
		ports = append(ports, port)
	}
	sort.Ints(ports)
	c.ProxyRules.AllowedPorts = ports

	c.ProxyRules.BypassDomains = dedupeStrings(c.ProxyRules.BypassDomains)
	c.ProxyRules.BypassCIDRs = dedupeStrings(c.ProxyRules.BypassCIDRs)
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, item := range in {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

// Validate returns a user-facing error for invalid configurations.
func (c *Config) Validate() error {
	if c.Proxy.Host == "" {
		return fmt.Errorf("proxy.host must not be empty")
	}
	if c.Proxy.Port < 1 || c.Proxy.Port > 65535 {
		return fmt.Errorf("proxy.port must be 1..65535, got %d", c.Proxy.Port)
	}
	switch c.Proxy.Type {
	case "auto", "socks5", "http", "https":
	default:
		return fmt.Errorf("proxy.type must be auto, socks5, http or https, got %q", c.Proxy.Type)
	}
	if c.Bridge.Listen == "" {
		return fmt.Errorf("bridge.listen must not be empty")
	}
	host, port, err := net.SplitHostPort(c.Bridge.Listen)
	if err != nil {
		return fmt.Errorf("bridge.listen must be host:port: %w", err)
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 0 || portNumber > 65535 {
		return fmt.Errorf("bridge.listen has invalid port %q", port)
	}
	if host == "" || !isLoopbackHost(host) {
		return fmt.Errorf("bridge.listen must bind to loopback (127.0.0.1, ::1 or localhost), got %q", host)
	}
	if c.Bridge.DialTimeoutMS <= 0 {
		return fmt.Errorf("bridge.dial_timeout_ms must be > 0")
	}
	if c.Bridge.HandshakeTimeoutMS <= 0 {
		return fmt.Errorf("bridge.handshake_timeout_ms must be > 0")
	}
	if c.Bridge.IdleTimeoutMS <= 0 {
		return fmt.Errorf("bridge.idle_timeout_ms must be > 0")
	}
	for _, p := range c.ProxyRules.AllowedPorts {
		if p < 1 || p > 65535 {
			return fmt.Errorf("proxy_rules.allowed_ports contains invalid port %d", p)
		}
	}
	switch c.ProxyRules.DisallowedAction {
	case "direct", "block":
	default:
		return fmt.Errorf("proxy_rules.disallowed_action must be direct or block, got %q", c.ProxyRules.DisallowedAction)
	}
	for _, cidr := range c.ProxyRules.BypassCIDRs {
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			// Allow bare IPs as /32 or /128.
			if ip := net.ParseIP(cidr); ip == nil {
				return fmt.Errorf("proxy_rules.bypass_cidrs contains invalid CIDR %q", cidr)
			}
		}
	}
	switch c.App.QuitRunning {
	case "prompt", "auto", "never":
	default:
		return fmt.Errorf("app.quit_running must be prompt, auto or never, got %q", c.App.QuitRunning)
	}
	if c.App.Path != "" && !filepath.IsAbs(c.App.Path) {
		return fmt.Errorf("app.path must be absolute, got %q", c.App.Path)
	}
	switch c.Launch.Method {
	case "exec", "open":
	default:
		return fmt.Errorf("launch.method must be exec or open, got %q", c.Launch.Method)
	}
	switch c.Launch.OnProxyError {
	case "direct", "abort":
	default:
		return fmt.Errorf("launch.on_proxy_error must be direct or abort, got %q", c.Launch.OnProxyError)
	}
	if c.Launch.WaitForStartMS < 0 {
		return fmt.Errorf("launch.wait_for_start_ms must be >= 0")
	}
	switch c.Logging.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("logging.level must be debug, info, warn or error, got %q", c.Logging.Level)
	}
	if c.Logging.MaxSizeMB <= 0 {
		return fmt.Errorf("logging.max_size_mb must be > 0")
	}
	if c.Logging.Files < 1 {
		return fmt.Errorf("logging.files must be >= 1")
	}
	if c.Doctor.ProbeTarget != "" {
		if _, _, err := net.SplitHostPort(c.Doctor.ProbeTarget); err != nil {
			return fmt.Errorf("doctor.probe_target must be host:port: %w", err)
		}
	}
	return nil
}

func isLoopbackHost(host string) bool {
	host = strings.Trim(host, "[]")
	if host == "" || strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Endpoint returns host:port for the upstream proxy.
func (p ProxyConfig) Endpoint() string {
	return net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
}

// URL returns the upstream URL without credentials.
func (p ProxyConfig) URL() string {
	scheme := p.Type
	if scheme == "auto" {
		scheme = "http"
	}
	return scheme + "://" + p.Endpoint()
}

// BridgeEndpoint parses bridge.listen.
func (c *Config) BridgeEndpoint() (string, int, error) {
	host, port, err := net.SplitHostPort(c.Bridge.Listen)
	if err != nil {
		return "", 0, err
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		return "", 0, err
	}
	return host, n, nil
}

// Hash returns a stable sha256 of the normalised config.
func (c *Config) Hash() string {
	clone := c.Clone()
	clone.Normalize()
	data, _ := json.Marshal(clone)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Clone returns a deep-ish copy safe for redaction.
func (c *Config) Clone() *Config {
	out := *c
	out.ProxyRules.AllowedPorts = append([]int(nil), c.ProxyRules.AllowedPorts...)
	out.ProxyRules.BypassDomains = append([]string(nil), c.ProxyRules.BypassDomains...)
	out.ProxyRules.BypassCIDRs = append([]string(nil), c.ProxyRules.BypassCIDRs...)
	return &out
}

// Redacted returns a copy with the proxy password masked.
func (c *Config) Redacted() *Config {
	out := c.Clone()
	if out.Proxy.Password != "" {
		out.Proxy.Password = "***"
	}
	return out
}

// JSON returns indented JSON for display.
func (c *Config) JSON() string {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(bytes.TrimSpace(data))
}
