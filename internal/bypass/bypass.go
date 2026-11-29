// Package bypass implements the direct/proxy/block routing decisions and the
// NO_PROXY / Chromium bypass-list strings.
package bypass

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/bykenx/antigravity-proxy-macos/internal/config"
)

// Decision is the routing outcome for one target.
type Decision int

const (
	// Proxy sends the target through the upstream proxy.
	Proxy Decision = iota
	// Direct connects to the target without the upstream proxy.
	Direct
	// Block rejects the target.
	Block
)

func (d Decision) String() string {
	switch d {
	case Proxy:
		return "proxy"
	case Direct:
		return "direct"
	case Block:
		return "block"
	default:
		return "unknown"
	}
}

type domainRule struct {
	all    bool
	exact  string
	suffix string // includes the leading dot
}

// Matcher decides whether a host:port goes through the proxy.
type Matcher struct {
	rules     config.ProxyRules
	domains   []domainRule
	cidrs     []*net.IPNet
	allowed   map[int]bool
	allowAll  bool
	effective []string // CIDRs actually used, for display/tests
}

// New builds a matcher from proxy_rules.
func New(rules config.ProxyRules) (*Matcher, error) {
	m := &Matcher{
		rules:   rules,
		allowed: map[int]bool{},
	}
	for _, port := range rules.AllowedPorts {
		m.allowed[port] = true
	}
	m.allowAll = len(rules.AllowedPorts) == 0

	for _, raw := range rules.BypassDomains {
		rule, ok := parseDomainRule(raw)
		if ok {
			m.domains = append(m.domains, rule)
		}
	}

	cidrs := append([]string(nil), rules.BypassCIDRs...)
	if rules.UseDefaultPrivate {
		cidrs = append(cidrs, config.DefaultPrivateCIDRs...)
	}
	seen := map[string]bool{}
	for _, raw := range cidrs {
		raw = strings.TrimSpace(raw)
		if raw == "" || seen[raw] {
			continue
		}
		seen[raw] = true
		ipnet, err := parseCIDROrIP(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid bypass CIDR %q: %w", raw, err)
		}
		m.cidrs = append(m.cidrs, ipnet)
		m.effective = append(m.effective, raw)
	}
	return m, nil
}

func parseDomainRule(raw string) (domainRule, bool) {
	raw = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(raw, ".")))
	if raw == "" {
		return domainRule{}, false
	}
	if raw == "*" {
		return domainRule{all: true}, true
	}
	if strings.HasPrefix(raw, "*.") {
		return domainRule{suffix: "." + strings.TrimPrefix(raw, "*.")}, true
	}
	if strings.HasPrefix(raw, ".") {
		return domainRule{suffix: raw}, true
	}
	return domainRule{exact: raw}, true
}

func parseCIDROrIP(raw string) (*net.IPNet, error) {
	if _, ipnet, err := net.ParseCIDR(raw); err == nil {
		return ipnet, nil
	}
	ip := net.ParseIP(strings.Trim(raw, "[]"))
	if ip == nil {
		return nil, fmt.Errorf("not an IP or CIDR")
	}
	bits := 128
	if ip.To4() != nil {
		bits = 32
		ip = ip.To4()
	}
	return &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)}, nil
}

// Decide returns the routing decision for host:port.
func (m *Matcher) Decide(host string, port int) Decision {
	host = normalizeHost(host)
	if host == "" {
		return Direct
	}
	if IsLoopbackHost(host) {
		return Direct
	}
	if ip := parseHostIP(host); ip != nil {
		if m.matchesCIDR(ip) {
			return Direct
		}
		return m.portDecision(port)
	}
	if m.matchesDomain(host) {
		return Direct
	}
	return m.portDecision(port)
}

func (m *Matcher) portDecision(port int) Decision {
	if m.allowAll || m.allowed[port] {
		return Proxy
	}
	if m.rules.DisallowedAction == "block" {
		return Block
	}
	return Direct
}

func (m *Matcher) matchesDomain(host string) bool {
	for _, rule := range m.domains {
		if rule.all {
			return true
		}
		if rule.exact != "" && host == rule.exact {
			return true
		}
		if rule.suffix != "" {
			if host == strings.TrimPrefix(rule.suffix, ".") || strings.HasSuffix(host, rule.suffix) {
				return true
			}
		}
	}
	return false
}

func (m *Matcher) matchesCIDR(ip net.IP) bool {
	for _, cidr := range m.cidrs {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}

// PortAllowed reports whether the port whitelist permits proxying.
func (m *Matcher) PortAllowed(port int) bool {
	return m.allowAll || m.allowed[port]
}

// NoProxyString builds the value for NO_PROXY / no_proxy.
// Go's httpproxy supports CIDR entries and leading-dot domains.
func (m *Matcher) NoProxyString() string {
	items := []string{"localhost", "127.0.0.1", "::1"}
	seen := map[string]bool{}
	for _, item := range items {
		seen[item] = true
	}
	for _, rule := range m.rules.BypassDomains {
		rule = strings.ToLower(strings.TrimSpace(rule))
		if rule == "" || rule == "*" {
			continue
		}
		if strings.HasPrefix(rule, "*.") {
			rule = "." + strings.TrimPrefix(rule, "*.")
		}
		if !seen[rule] {
			seen[rule] = true
			items = append(items, rule)
		}
	}
	for _, cidr := range m.effective {
		if !seen[cidr] {
			seen[cidr] = true
			items = append(items, cidr)
		}
	}
	return strings.Join(items, ",")
}

// ChromiumBypassString builds the value for --proxy-bypass-list.
// Chromium uses semicolons and supports <local>.
func (m *Matcher) ChromiumBypassString() string {
	items := []string{"<local>", "localhost", "127.0.0.1", "[::1]"}
	seen := map[string]bool{}
	for _, item := range items {
		seen[item] = true
	}
	for _, rule := range m.rules.BypassDomains {
		rule = strings.ToLower(strings.TrimSpace(rule))
		if rule == "" || rule == "*" {
			continue
		}
		if !seen[rule] {
			seen[rule] = true
			items = append(items, rule)
		}
	}
	for _, cidr := range m.effective {
		if !seen[cidr] {
			seen[cidr] = true
			items = append(items, cidr)
		}
	}
	return strings.Join(items, ";")
}

// EffectiveCIDRs returns the CIDRs actually used by the matcher.
func (m *Matcher) EffectiveCIDRs() []string {
	return append([]string(nil), m.effective...)
}

// IsLoopbackHost reports whether host is localhost / a loopback / unspecified
// address. Loopback must always be direct to avoid routing the app's own
// language-server traffic back into the bridge.
func IsLoopbackHost(host string) bool {
	host = normalizeHost(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := parseHostIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsUnspecified() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.IsLoopback() || v4.IsUnspecified()
	}
	return false
}

func normalizeHost(host string) string {
	host = strings.TrimSpace(host)
	if i := strings.LastIndex(host, "%"); i >= 0 { // strip IPv6 zone
		host = host[:i]
	}
	host = strings.Trim(host, "[]")
	host = strings.TrimSuffix(host, ".")
	return strings.ToLower(host)
}

func parseHostIP(host string) net.IP {
	if ip := net.ParseIP(host); ip != nil {
		return ip
	}
	return nil
}

// ParseTarget splits a host:port authority. It accepts bracketed IPv6.
func ParseTarget(authority string, defaultPort int) (string, int, error) {
	authority = strings.TrimSpace(authority)
	if authority == "" {
		return "", 0, fmt.Errorf("empty target")
	}
	host := authority
	port := defaultPort
	if h, portStr, err := net.SplitHostPort(authority); err == nil {
		host = h
		parsed, err := strconv.Atoi(portStr)
		if err != nil {
			return "", 0, fmt.Errorf("invalid port in %q", authority)
		}
		port = parsed
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return "", 0, fmt.Errorf("empty host in %q", authority)
	}
	if port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("invalid port %d", port)
	}
	return host, port, nil
}
