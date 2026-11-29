// Package doctor implements `aqp doctor` and the coverage report used to decide
// whether the non-invasive launch model is sufficient.
package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/bridge"
	"github.com/bykenx/antigravity-proxy-macos/internal/client"
	"github.com/bykenx/antigravity-proxy-macos/internal/config"
	"github.com/bykenx/antigravity-proxy-macos/internal/daemon"
	"github.com/bykenx/antigravity-proxy-macos/internal/launcher"
	"github.com/bykenx/antigravity-proxy-macos/internal/paths"
)

// Options controls one doctor run.
type Options struct {
	Paths       paths.Paths
	ConfigPath  string
	ProbeTarget string
	Coverage    bool
	JSON        bool
	Out         io.Writer
}

// Report is the JSON/text doctor result.
type Report struct {
	GeneratedAt time.Time      `json:"generated_at"`
	MacOS       string         `json:"macos"`
	Arch        string         `json:"arch"`
	App         AppReport      `json:"app"`
	Config      ConfigReport   `json:"config"`
	Proxy       ProxyReport    `json:"proxy"`
	Daemon      DaemonReport   `json:"daemon"`
	Coverage    CoverageReport `json:"coverage"`
	SystemProxy string         `json:"system_proxy,omitempty"`
	Warnings    []string       `json:"warnings,omitempty"`
	Errors      []string       `json:"errors,omitempty"`
}

// AppReport describes the detected app and its signature.
type AppReport struct {
	Path                      string `json:"path,omitempty"`
	BundleID                  string `json:"bundle_id,omitempty"`
	Version                   string `json:"version,omitempty"`
	Exists                    bool   `json:"exists"`
	Running                   bool   `json:"running"`
	SignatureValid            bool   `json:"signature_valid"`
	HardenedRuntime           bool   `json:"hardened_runtime"`
	AllowsDYLDEnvironment     bool   `json:"allows_dyld_environment"`
	DisablesLibraryValidation bool   `json:"disables_library_validation"`
	Error                     string `json:"error,omitempty"`
}

// ConfigReport describes the loaded config.
type ConfigReport struct {
	Path        string `json:"path"`
	Exists      bool   `json:"exists"`
	Valid       bool   `json:"valid"`
	Permissions string `json:"permissions,omitempty"`
	Error       string `json:"error,omitempty"`
}

// ProxyReport describes upstream reachability and protocol detection.
type ProxyReport struct {
	Endpoint    string `json:"endpoint"`
	Type        string `json:"type"`
	Reachable   bool   `json:"reachable"`
	Protocol    string `json:"protocol,omitempty"`
	ProbeTarget string `json:"probe_target,omitempty"`
	Error       string `json:"error,omitempty"`
}

// DaemonReport describes the bridge daemon.
type DaemonReport struct {
	Running           bool                 `json:"running"`
	PID               int                  `json:"pid,omitempty"`
	Listen            string               `json:"listen,omitempty"`
	Upstream          string               `json:"upstream,omitempty"`
	ConfigHashMatch   bool                 `json:"config_hash_match"`
	LaunchAgentLoaded bool                 `json:"launch_agent_loaded"`
	Stats             bridge.StatsSnapshot `json:"stats"`
	LastError         string               `json:"last_error,omitempty"`
	Error             string               `json:"error,omitempty"`
}

// CoverageReport is the measured effect of the launch model.
type CoverageReport struct {
	LanguageServerLog string   `json:"language_server_log"`
	ProxyEnvDetected  bool     `json:"proxy_env_detected"`
	ProxyEnvLine      string   `json:"proxy_env_line,omitempty"`
	LSApiTargets      []string `json:"ls_api_targets,omitempty"`
	ProxiedTargets    []string `json:"proxied_targets,omitempty"`
	Total             int64    `json:"total"`
	Proxied           int64    `json:"proxied"`
	Direct            int64    `json:"direct"`
	Blocked           int64    `json:"blocked"`
	Verdict           string   `json:"verdict"` // covered | partial | not_covered
	Gaps              []string `json:"gaps,omitempty"`
}

// Run collects all checks and prints a report.
func Run(ctx context.Context, opts Options) Report {
	p := opts.Paths
	if opts.ConfigPath == "" {
		opts.ConfigPath = p.ConfigPath
	}
	report := Report{
		GeneratedAt: time.Now(),
		MacOS:       macOSVersion(ctx),
		Arch:        runtime.GOARCH,
	}
	report.App = inspectApp(ctx, p, opts.ConfigPath)
	cfg, configReport := inspectConfig(opts.ConfigPath)
	report.Config = configReport
	if cfg != nil {
		report.Proxy = inspectProxy(ctx, cfg, opts.ProbeTarget)
		report.Daemon = inspectDaemon(ctx, p, cfg)
		report.Coverage = inspectCoverage(p, report.Daemon, opts.Coverage)
	}
	report.SystemProxy = systemProxy(ctx)
	report.Warnings, report.Errors = summarize(report)
	if opts.JSON {
		if opts.Out == nil {
			opts.Out = os.Stdout
		}
		_, _ = fmt.Fprintln(opts.Out, report.JSON())
	} else {
		printReport(opts.Out, report)
	}
	return report
}

func inspectApp(ctx context.Context, p paths.Paths, configPath string) AppReport {
	cfg, err := config.Load(configPath)
	if err != nil {
		// Doctor should still be able to inspect the app when the config is
		// missing or invalid.
		cfg = config.Default()
	}
	runner := launcher.ExecRunner{}
	detector := &launcher.Detector{Runner: runner, Home: p.Home}
	app, err := detector.Detect(ctx, cfg)
	if err != nil {
		return AppReport{Error: err.Error()}
	}
	out := AppReport{
		Path:     app.Path,
		BundleID: app.BundleID,
		Version:  app.Version,
		Exists:   true,
		Running:  app.Running(),
	}
	_, _, verifyErr := runner.Run(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", app.Path)
	out.SignatureValid = verifyErr == nil
	stdout, stderr, _ := runner.Run(ctx, "/usr/bin/codesign", "-dv", "--entitlements", ":-", app.Path)
	details := stdout + stderr
	out.HardenedRuntime = strings.Contains(details, "flags=0x10000(runtime)")
	out.AllowsDYLDEnvironment = strings.Contains(details, "allow-dyld-environment-variables")
	out.DisablesLibraryValidation = strings.Contains(details, "disable-library-validation")
	return out
}

func inspectConfig(path string) (*config.Config, ConfigReport) {
	report := ConfigReport{Path: path}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			report.Error = "config not found; run 'aqp install'"
		} else {
			report.Error = err.Error()
		}
		return nil, report
	}
	report.Exists = true
	report.Permissions = fmt.Sprintf("%04o", info.Mode().Perm())
	cfg, err := config.Load(path)
	if err != nil {
		report.Error = err.Error()
		return nil, report
	}
	report.Valid = true
	return cfg, report
}

func inspectProxy(ctx context.Context, cfg *config.Config, overrideTarget string) ProxyReport {
	target := overrideTarget
	if target == "" {
		target = cfg.Doctor.ProbeTarget
	}
	report := ProxyReport{
		Endpoint:    cfg.Proxy.Endpoint(),
		Type:        cfg.Proxy.Type,
		ProbeTarget: target,
	}
	conn, err := net.DialTimeout("tcp", cfg.Proxy.Endpoint(), 2*time.Second)
	if err != nil {
		report.Error = err.Error()
		return report
	}
	_ = conn.Close()
	report.Reachable = true

	dialTimeout := time.Duration(cfg.Bridge.DialTimeoutMS) * time.Millisecond
	handshakeTimeout := time.Duration(cfg.Bridge.HandshakeTimeoutMS) * time.Millisecond
	name, err := bridge.ProbeUpstream(ctx, cfg.Proxy, dialTimeout, handshakeTimeout, target)
	report.Protocol = name
	if err != nil {
		report.Error = err.Error()
	}
	return report
}

func inspectDaemon(ctx context.Context, p paths.Paths, cfg *config.Config) DaemonReport {
	report := DaemonReport{}
	status, err := client.Query(ctx, p.SocketPath, "status")
	if err == nil && status != nil {
		report.Running = true
		report.PID = status.PID
		report.Listen = status.Listen
		report.Upstream = status.Upstream
		report.ConfigHashMatch = status.ConfigHash == cfg.Hash()
		report.Stats = status.Stats
		report.LastError = status.LastError
	} else {
		if err != nil {
			report.Error = err.Error()
		}
		if state, stateErr := daemon.ReadState(p.StatePath); stateErr == nil {
			report.PID = state.PID
			report.Listen = state.Listen
			report.Upstream = state.Upstream
			report.LastError = state.LastError
		}
	}
	uid := strconv.Itoa(os.Getuid())
	if _, _, laErr := (launcher.ExecRunner{}).Run(ctx, "/bin/launchctl", "print", "gui/"+uid+"/"+paths.LaunchAgentLabel); laErr == nil {
		report.LaunchAgentLoaded = true
	}
	return report
}

func inspectCoverage(p paths.Paths, daemonReport DaemonReport, enabled bool) CoverageReport {
	report := CoverageReport{
		LanguageServerLog: p.LanguageServerLogPath(),
	}
	report.Total = daemonReport.Stats.Total
	report.Proxied = daemonReport.Stats.Proxied
	report.Direct = daemonReport.Stats.Direct
	report.Blocked = daemonReport.Stats.Blocked

	lsLines, _ := tailLines(report.LanguageServerLog, 512*1024)
	for _, line := range lsLines {
		if strings.Contains(line, "Proxy URL detected") {
			report.ProxyEnvDetected = true
			if idx := strings.Index(line, "Proxy URL detected"); idx >= 0 {
				report.ProxyEnvLine = strings.TrimSpace(line[idx:])
			}
			break
		}
	}

	targets := map[string]bool{}
	recordLines, _ := tailLines(p.ConnLogPath, 512*1024)
	for _, line := range recordLines {
		var rec bridge.ConnRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec.Target == "" {
			continue
		}
		targets[rec.Target] = true
	}
	for target := range targets {
		report.ProxiedTargets = append(report.ProxiedTargets, target)
		if isLanguageServerTarget(target) {
			report.LSApiTargets = append(report.LSApiTargets, target)
		}
	}
	report.ProxiedTargets = limitSorted(report.ProxiedTargets, 40)
	report.LSApiTargets = limitSorted(report.LSApiTargets, 20)

	switch {
	case report.ProxyEnvDetected || len(report.LSApiTargets) > 0:
		report.Verdict = "covered"
	case report.Proxied > 0 || len(report.ProxiedTargets) > 0:
		report.Verdict = "partial"
	default:
		report.Verdict = "not_covered"
	}
	if !report.ProxyEnvDetected && len(report.LSApiTargets) == 0 {
		report.Gaps = append(report.Gaps, "language_server_env_not_observed")
	}
	if report.Proxied == 0 && len(report.ProxiedTargets) == 0 {
		report.Gaps = append(report.Gaps, "no_bridge_traffic")
	}
	report.Gaps = append(report.Gaps, "udp_webrtc_not_measured")
	return report
}

func isLanguageServerTarget(target string) bool {
	host := target
	if h, _, err := net.SplitHostPort(target); err == nil {
		host = h
	}
	host = strings.ToLower(host)
	for _, suffix := range []string{
		"cloudcode-pa.googleapis.com",
		"cloudcode.googleapis.com",
		"daily-cloudcode-pa.googleapis.com",
		"generativelanguage.googleapis.com",
		"aiplatform.googleapis.com",
		"play.googleapis.com",
	} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

func isGoogleTarget(target string) bool {
	host := target
	if h, _, err := net.SplitHostPort(target); err == nil {
		host = h
	}
	host = strings.ToLower(host)
	for _, suffix := range []string{
		"googleapis.com", "google.com", "gstatic.com", "googleusercontent.com",
		"googleapis.cn", "googlesource.com",
	} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

func summarize(report Report) ([]string, []string) {
	var warnings, errors []string
	if report.App.Error != "" {
		errors = append(errors, "app: "+report.App.Error)
	} else {
		if !report.App.SignatureValid {
			errors = append(errors, "Antigravity code signature verification failed; the app may have been modified")
		}
	}
	if !report.Config.Exists {
		errors = append(errors, "config: "+report.Config.Error)
	} else if !report.Config.Valid {
		errors = append(errors, "config: "+report.Config.Error)
	} else if report.Config.Permissions != "0600" {
		warnings = append(warnings, "config permissions are "+report.Config.Permissions+"; expected 0600")
	}
	if !report.Proxy.Reachable {
		errors = append(errors, "proxy "+report.Proxy.Endpoint+" is not reachable")
	} else if report.Proxy.Error != "" {
		warnings = append(warnings, "proxy handshake: "+report.Proxy.Error)
	}
	if !report.Daemon.Running {
		warnings = append(warnings, "bridge daemon is not running; open the launcher or run aqp status")
	}
	if report.Coverage.ProxyEnvDetected && len(report.Coverage.LSApiTargets) == 0 {
		warnings = append(warnings, "language server logged the proxy env but no language-server API target has been seen yet; use Antigravity for a minute and rerun")
	}
	if report.Coverage.Verdict == "partial" {
		warnings = append(warnings, "coverage is partial: traffic is reaching the bridge, but the language-server proxy env has not been observed")
	}
	if report.Coverage.Verdict == "not_covered" {
		warnings = append(warnings, "no bridge traffic observed; launch Antigravity through the launcher and use it for a minute")
	}
	return warnings, errors
}

func printReport(out io.Writer, report Report) {
	if out == nil {
		out = os.Stdout
	}
	fmt.Fprintf(out, "macOS: %s (%s)\n", report.MacOS, report.Arch)
	if report.App.Exists {
		fmt.Fprintf(out, "App: %s\n  bundle=%s version=%s running=%v\n  signature_valid=%v hardened_runtime=%v allows_dyld_env=%v disables_library_validation=%v\n",
			report.App.Path, report.App.BundleID, report.App.Version, report.App.Running,
			report.App.SignatureValid, report.App.HardenedRuntime, report.App.AllowsDYLDEnvironment, report.App.DisablesLibraryValidation)
	} else {
		fmt.Fprintf(out, "App: NOT FOUND (%s)\n", report.App.Error)
	}
	fmt.Fprintf(out, "Config: %s exists=%v valid=%v permissions=%s\n",
		report.Config.Path, report.Config.Exists, report.Config.Valid, report.Config.Permissions)
	if report.Config.Error != "" {
		fmt.Fprintf(out, "  error: %s\n", report.Config.Error)
	}
	fmt.Fprintf(out, "Proxy: %s type=%s reachable=%v protocol=%s\n",
		report.Proxy.Endpoint, report.Proxy.Type, report.Proxy.Reachable, report.Proxy.Protocol)
	if report.Proxy.Error != "" {
		fmt.Fprintf(out, "  error: %s\n", report.Proxy.Error)
	}
	fmt.Fprintf(out, "Bridge: running=%v pid=%d listen=%s upstream=%s launch_agent=%v config_hash_match=%v\n",
		report.Daemon.Running, report.Daemon.PID, report.Daemon.Listen, report.Daemon.Upstream,
		report.Daemon.LaunchAgentLoaded, report.Daemon.ConfigHashMatch)
	fmt.Fprintf(out, "  stats: total=%d proxied=%d direct=%d blocked=%d errors=%d active=%d\n",
		report.Daemon.Stats.Total, report.Daemon.Stats.Proxied, report.Daemon.Stats.Direct,
		report.Daemon.Stats.Blocked, report.Daemon.Stats.Errors, report.Daemon.Stats.Active)
	if report.SystemProxy != "" {
		fmt.Fprintf(out, "System proxy: %s\n", report.SystemProxy)
	}
	fmt.Fprintf(out, "Coverage: verdict=%s proxy_env_detected=%v\n",
		report.Coverage.Verdict, report.Coverage.ProxyEnvDetected)
	if report.Coverage.ProxyEnvLine != "" {
		fmt.Fprintf(out, "  language_server: %s\n", report.Coverage.ProxyEnvLine)
	}
	if len(report.Coverage.LSApiTargets) > 0 {
		fmt.Fprintf(out, "  language-server targets: %s\n", strings.Join(report.Coverage.LSApiTargets, ", "))
	}
	if len(report.Coverage.ProxiedTargets) > 0 {
		fmt.Fprintf(out, "  recent targets: %s\n", strings.Join(report.Coverage.ProxiedTargets, ", "))
	}
	if len(report.Coverage.Gaps) > 0 {
		fmt.Fprintf(out, "  gaps: %s\n", strings.Join(report.Coverage.Gaps, ", "))
	}
	for _, warning := range report.Warnings {
		fmt.Fprintf(out, "WARN: %s\n", warning)
	}
	for _, err := range report.Errors {
		fmt.Fprintf(out, "ERROR: %s\n", err)
	}
}

func macOSVersion(ctx context.Context) string {
	out, _, err := (launcher.ExecRunner{}).Run(ctx, "/usr/bin/sw_vers", "-productVersion")
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(out)
}

func systemProxy(ctx context.Context) string {
	out, _, err := (launcher.ExecRunner{}).Run(ctx, "/usr/sbin/scutil", "--proxy")
	if err != nil {
		return ""
	}
	var parts []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "HTTPEnable : 1") || strings.HasPrefix(line, "HTTPSEnable : 1") || strings.HasPrefix(line, "SOCKSEnable : 1") {
			parts = append(parts, line)
		}
	}
	return strings.Join(parts, "; ")
}

func tailLines(path string, maxBytes int64) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	start := int64(0)
	partial := false
	if info.Size() > maxBytes {
		start = info.Size() - maxBytes
		// Only drop the first line when the window starts mid-line.
		if _, err := f.Seek(start-1, io.SeekStart); err == nil {
			one := make([]byte, 1)
			if _, err := io.ReadFull(f, one); err == nil && one[0] != '\n' {
				partial = true
			}
		}
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(data), "\n")
	if partial && len(lines) > 0 {
		lines = lines[1:]
	}
	return lines, nil
}

func limitSorted(in []string, max int) []string {
	if len(in) == 0 {
		return nil
	}
	out := append([]string(nil), in...)
	// Simple insertion sort keeps the helper dependency-free.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	if len(out) > max {
		out = out[:max]
	}
	return out
}

// JSON returns the report as indented JSON.
func (r Report) JSON() string {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(data)
}

// ExitCode maps report severity to a CLI exit code.
func (r Report) ExitCode() int {
	if len(r.Errors) > 0 {
		return 2
	}
	if len(r.Warnings) > 0 {
		return 1
	}
	return 0
}

// ConfigPathDisplay is a tiny helper used by tests.
func ConfigPathDisplay(p paths.Paths) string {
	abs, err := filepath.Abs(p.ConfigPath)
	if err != nil {
		return p.ConfigPath
	}
	return abs
}
