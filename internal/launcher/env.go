package launcher

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/bykenx/antigravity-proxy-macos/internal/bypass"
	"github.com/bykenx/antigravity-proxy-macos/internal/config"
)

// BuildProxyURL returns the proxy URL that clients should use.
func BuildProxyURL(cfg *config.Config, bridgePort int) (string, error) {
	if cfg.Bridge.Enabled {
		if bridgePort < 1 || bridgePort > 65535 {
			return "", fmt.Errorf("invalid bridge port %d", bridgePort)
		}
		return "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(bridgePort)), nil
	}
	if cfg.Proxy.Username != "" || cfg.Proxy.Password != "" {
		return "", fmt.Errorf("bridge must be enabled to keep proxy credentials out of environment/argv")
	}
	switch cfg.Proxy.Type {
	case "http", "https", "socks5":
		return cfg.Proxy.URL(), nil
	case "auto":
		return "", fmt.Errorf("bridge must be enabled when proxy.type is auto")
	default:
		return "", fmt.Errorf("unsupported proxy.type %q", cfg.Proxy.Type)
	}
}

// BuildEnv builds the proxy environment for Antigravity and its children.
func BuildEnv(cfg *config.Config, bridgePort int) (map[string]string, error) {
	proxyURL, err := BuildProxyURL(cfg, bridgePort)
	if err != nil {
		return nil, err
	}
	matcher, err := bypass.New(cfg.ProxyRules)
	if err != nil {
		return nil, err
	}
	noProxy := matcher.NoProxyString()
	return map[string]string{
		"HTTP_PROXY":  proxyURL,
		"HTTPS_PROXY": proxyURL,
		"ALL_PROXY":   proxyURL,
		"http_proxy":  proxyURL,
		"https_proxy": proxyURL,
		"all_proxy":   proxyURL,
		"NO_PROXY":    noProxy,
		"no_proxy":    noProxy,
	}, nil
}

// BuildChromiumArgs builds the Electron/Chromium proxy switches.
func BuildChromiumArgs(cfg *config.Config, proxyURL string) ([]string, error) {
	matcher, err := bypass.New(cfg.ProxyRules)
	if err != nil {
		return nil, err
	}
	args := []string{
		"--proxy-server=" + proxyURL,
		"--proxy-bypass-list=" + matcher.ChromiumBypassString(),
	}
	if cfg.Chromium.DisableQUIC {
		args = append(args, "--disable-quic")
	}
	if cfg.Chromium.ForceWebRTCNonProxiedUDP {
		args = append(args, "--force-webrtc-ip-handling-policy=disable_non_proxied_udp")
	}
	return args, nil
}

// BuildOpenArgs builds argv for /usr/bin/open. --args must be last.
func BuildOpenArgs(appPath string, env map[string]string, appArgs []string) []string {
	args := []string{"-a", appPath}
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		args = append(args, "--env", key+"="+env[key])
	}
	if len(appArgs) > 0 {
		args = append(args, "--args")
		args = append(args, appArgs...)
	}
	return args
}

// FormatEnv renders env for --dry-run in deterministic order.
func FormatEnv(env map[string]string) string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		fmt.Fprintf(&b, "%s=%s\n", key, env[key])
	}
	return strings.TrimRight(b.String(), "\n")
}

// ShellQuote quotes an argument for display only.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') &&
			!strings.ContainsRune("._-/:=@%+,", r) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// FormatCommand renders argv for display only.
func FormatCommand(name string, args []string) string {
	parts := []string{ShellQuote(name)}
	for _, arg := range args {
		parts = append(parts, ShellQuote(arg))
	}
	return strings.Join(parts, " ")
}
