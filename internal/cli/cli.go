// Package cli implements the aqp command-line interface.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/bridge"
	"github.com/bykenx/antigravity-proxy-macos/internal/client"
	"github.com/bykenx/antigravity-proxy-macos/internal/config"
	"github.com/bykenx/antigravity-proxy-macos/internal/daemon"
	"github.com/bykenx/antigravity-proxy-macos/internal/doctor"
	"github.com/bykenx/antigravity-proxy-macos/internal/install"
	"github.com/bykenx/antigravity-proxy-macos/internal/launcher"
	"github.com/bykenx/antigravity-proxy-macos/internal/logging"
	"github.com/bykenx/antigravity-proxy-macos/internal/paths"
	"github.com/bykenx/antigravity-proxy-macos/internal/version"
)

const usage = `aqp - Antigravity Proxy for macOS

Usage:
  aqp install [--prefix DIR] [--no-launchd] [--no-sign] [--dry-run]
  aqp uninstall [--purge] [--dry-run]
  aqp launch [--config FILE] [--dry-run] [--yes] [--no-quit] [--direct] [--] [app args...]
  aqp daemon [--config FILE] [--foreground]
  aqp status [--config FILE] [--json]
  aqp doctor [--config FILE] [--probe-target HOST:PORT] [--coverage] [--json]
  aqp config path|show|validate|edit|set KEY=VALUE...
  aqp logs [--bridge|--cli] [--follow] [--lines N]
  aqp stop
  aqp version
`

// Run dispatches one CLI invocation and returns an exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stdout, usage)
		return 0
	}
	switch args[0] {
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, version.String())
		return 0
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage)
		return 0
	case "install":
		return cmdInstall(args[1:], stdout, stderr)
	case "uninstall":
		return cmdUninstall(args[1:], stdout, stderr)
	case "launch":
		return cmdLaunch(args[1:], stdout, stderr)
	case "daemon":
		return cmdDaemon(args[1:], stdout, stderr)
	case "status":
		return cmdStatus(args[1:], stdout, stderr)
	case "doctor":
		return cmdDoctor(args[1:], stdout, stderr)
	case "config":
		return cmdConfig(args[1:], stdout, stderr)
	case "logs":
		return cmdLogs(args[1:], stdout, stderr)
	case "stop":
		return cmdStop(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func resolvePaths(configPath string, stderr io.Writer) (paths.Paths, bool) {
	p, err := paths.Default()
	if err != nil {
		fmt.Fprintf(stderr, "resolve paths: %v\n", err)
		return paths.Paths{}, false
	}
	if configPath != "" {
		abs, err := filepath.Abs(configPath)
		if err != nil {
			fmt.Fprintf(stderr, "resolve config path: %v\n", err)
			return paths.Paths{}, false
		}
		p.ConfigPath = abs
	}
	return p, true
}

func openCLILogger(p paths.Paths) *logging.Logger {
	_ = p.Ensure()
	logger, err := logging.Open(p.CLILogPath, "info", 5, 3)
	if err != nil {
		return nil
	}
	return logger
}

func cmdInstall(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("install", stderr)
	var prefix, configPath string
	var noLaunchd, noSign, dryRun bool
	fs.StringVar(&prefix, "prefix", "", "install CLI into this directory")
	fs.StringVar(&configPath, "config", "", "config path")
	fs.BoolVar(&noLaunchd, "no-launchd", false, "do not bootstrap the LaunchAgent")
	fs.BoolVar(&noSign, "no-sign", false, "skip ad-hoc signing")
	fs.BoolVar(&dryRun, "dry-run", false, "print actions only")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p, ok := resolvePaths(configPath, stderr)
	if !ok {
		return 2
	}
	if prefix != "" {
		abs, err := filepath.Abs(prefix)
		if err != nil {
			fmt.Fprintf(stderr, "resolve prefix: %v\n", err)
			return 2
		}
		p.BinPath = filepath.Join(abs, "aqp")
	}
	err := install.Install(context.Background(), install.Options{
		Paths:           p,
		Version:         version.String(),
		DryRun:          dryRun,
		SkipLaunchAgent: noLaunchd,
		SkipSign:        noSign,
		Out:             stdout,
	})
	if err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}
	_ = stdout
	return 0
}

func cmdUninstall(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("uninstall", stderr)
	var configPath, prefix string
	var purge, dryRun, noLaunchd bool
	fs.StringVar(&configPath, "config", "", "config path")
	fs.StringVar(&prefix, "prefix", "", "CLI directory used at install time")
	fs.BoolVar(&purge, "purge", false, "also remove config and logs")
	fs.BoolVar(&dryRun, "dry-run", false, "print actions only")
	fs.BoolVar(&noLaunchd, "no-launchd", false, "do not bootout the LaunchAgent")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p, ok := resolvePaths(configPath, stderr)
	if !ok {
		return 2
	}
	if prefix != "" {
		abs, err := filepath.Abs(prefix)
		if err != nil {
			fmt.Fprintf(stderr, "resolve prefix: %v\n", err)
			return 2
		}
		p.BinPath = filepath.Join(abs, "aqp")
	}
	if err := install.Uninstall(context.Background(), install.Options{
		Paths:           p,
		DryRun:          dryRun,
		SkipLaunchAgent: noLaunchd,
		Purge:           purge,
		Out:             stdout,
	}); err != nil {
		fmt.Fprintf(stderr, "uninstall: %v\n", err)
		return 1
	}
	_ = stdout
	return 0
}

func cmdLaunch(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("launch", stderr)
	var configPath string
	var dryRun, yes, noQuit, direct, fromLauncher bool
	fs.StringVar(&configPath, "config", "", "config path")
	fs.BoolVar(&dryRun, "dry-run", false, "print the env/command instead of launching")
	fs.BoolVar(&yes, "yes", false, "do not prompt before quitting Antigravity")
	fs.BoolVar(&noQuit, "no-quit", false, "fail instead of quitting a running Antigravity")
	fs.BoolVar(&direct, "direct", false, "launch without the proxy (debugging)")
	fs.BoolVar(&fromLauncher, "from-launcher", false, "internal: show dialogs on failure")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p, ok := resolvePaths(configPath, stderr)
	if !ok {
		return 2
	}
	logger := openCLILogger(p)
	if logger != nil {
		defer logger.Close()
	}
	ctx, cancel := signalContext()
	defer cancel()
	l := launcher.NewDefault(p, logger, stdout)
	err := l.Run(ctx, launcher.Options{
		Paths:        p,
		ConfigPath:   p.ConfigPath,
		DryRun:       dryRun,
		Yes:          yes,
		NoQuit:       noQuit,
		Direct:       direct,
		Args:         fs.Args(),
		Out:          stdout,
		FromLauncher: fromLauncher,
	})
	if err != nil {
		if errors.Is(err, launcher.ErrCanceled) {
			if !fromLauncher {
				fmt.Fprintln(stderr, "cancelled")
			}
			return 1
		}
		if !fromLauncher {
			fmt.Fprintf(stderr, "launch: %v\n", err)
		}
		return 1
	}
	return 0
}

func cmdDaemon(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("daemon", stderr)
	var configPath string
	var foreground bool
	fs.StringVar(&configPath, "config", "", "config path")
	fs.BoolVar(&foreground, "foreground", true, "run in the foreground")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_ = foreground
	p, ok := resolvePaths(configPath, stderr)
	if !ok {
		return 2
	}
	if err := p.Ensure(); err != nil {
		fmt.Fprintf(stderr, "prepare dirs: %v\n", err)
		return 1
	}
	if err := daemon.Run(context.Background(), p, p.ConfigPath); err != nil {
		fmt.Fprintf(stderr, "daemon: %v\n", err)
		return 1
	}
	_ = stdout
	return 0
}

type statusOutput struct {
	ConfigPath      string         `json:"config_path"`
	ConfigValid     bool           `json:"config_valid"`
	ConfigError     string         `json:"config_error,omitempty"`
	AppPath         string         `json:"app_path,omitempty"`
	AppRunning      bool           `json:"app_running"`
	AppError        string         `json:"app_error,omitempty"`
	DaemonRunning   bool           `json:"daemon_running"`
	Daemon          *bridge.Status `json:"daemon,omitempty"`
	DaemonError     string         `json:"daemon_error,omitempty"`
	State           *daemon.State  `json:"state,omitempty"`
	ConfigHashMatch bool           `json:"config_hash_match"`
}

func cmdStatus(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("status", stderr)
	var configPath string
	var asJSON bool
	fs.StringVar(&configPath, "config", "", "config path")
	fs.BoolVar(&asJSON, "json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p, ok := resolvePaths(configPath, stderr)
	if !ok {
		return 2
	}
	out := statusOutput{ConfigPath: p.ConfigPath}
	cfg, cfgErr := config.Load(p.ConfigPath)
	if cfgErr != nil {
		out.ConfigError = cfgErr.Error()
	} else {
		out.ConfigValid = true
		runner := launcher.ExecRunner{}
		detector := &launcher.Detector{Runner: runner, Home: p.Home}
		if app, err := detector.Detect(context.Background(), cfg); err == nil {
			out.AppPath = app.Path
			out.AppRunning = app.Running()
		} else {
			out.AppError = err.Error()
		}
		if status, err := client.Query(context.Background(), p.SocketPath, "status"); err == nil && status != nil {
			out.DaemonRunning = true
			out.Daemon = status
			out.ConfigHashMatch = status.ConfigHash == cfg.Hash()
		} else if err != nil {
			out.DaemonError = err.Error()
		}
	}
	if state, err := daemon.ReadState(p.StatePath); err == nil {
		out.State = state
	}
	if asJSON {
		data, _ := json.MarshalIndent(out, "", "  ")
		fmt.Fprintln(stdout, string(data))
		return 0
	}
	fmt.Fprintf(stdout, "config: %s (valid=%v)\n", out.ConfigPath, out.ConfigValid)
	if out.ConfigError != "" {
		fmt.Fprintf(stdout, "  error: %s\n", out.ConfigError)
	}
	if out.AppPath != "" {
		fmt.Fprintf(stdout, "app: %s (running=%v)\n", out.AppPath, out.AppRunning)
	} else if out.AppError != "" {
		fmt.Fprintf(stdout, "app: %s\n", out.AppError)
	}
	if out.DaemonRunning {
		st := out.Daemon
		fmt.Fprintf(stdout, "bridge: running pid=%d listen=%s upstream=%s hash_match=%v\n",
			st.PID, st.Listen, st.Upstream, out.ConfigHashMatch)
		fmt.Fprintf(stdout, "stats: total=%d proxied=%d direct=%d blocked=%d errors=%d active=%d\n",
			st.Stats.Total, st.Stats.Proxied, st.Stats.Direct, st.Stats.Blocked, st.Stats.Errors, st.Stats.Active)
		if st.LastError != "" {
			fmt.Fprintf(stdout, "last_error: %s\n", st.LastError)
		}
	} else {
		fmt.Fprintln(stdout, "bridge: not running")
		if out.DaemonError != "" {
			fmt.Fprintf(stdout, "  error: %s\n", out.DaemonError)
		}
	}
	if out.State != nil && out.State.LastError != "" && !out.DaemonRunning {
		fmt.Fprintf(stdout, "state: last_error=%s\n", out.State.LastError)
	}
	return 0
}

func cmdDoctor(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("doctor", stderr)
	var configPath, probeTarget string
	var coverage, asJSON bool
	fs.StringVar(&configPath, "config", "", "config path")
	fs.StringVar(&probeTarget, "probe-target", "", "optional host:port to CONNECT through the proxy")
	fs.BoolVar(&coverage, "coverage", false, "include coverage details")
	fs.BoolVar(&asJSON, "json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p, ok := resolvePaths(configPath, stderr)
	if !ok {
		return 2
	}
	report := doctor.Run(context.Background(), doctor.Options{
		Paths:       p,
		ConfigPath:  p.ConfigPath,
		ProbeTarget: probeTarget,
		Coverage:    coverage,
		JSON:        asJSON,
		Out:         stdout,
	})
	return report.ExitCode()
}

func cmdConfig(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, "usage: aqp config path|show|validate|edit|set KEY=VALUE...\n")
		return 2
	}
	sub := args[0]
	fs := newFlagSet("config "+sub, stderr)
	var configPath string
	fs.StringVar(&configPath, "config", "", "config path")
	rest := args[1:]
	if err := fs.Parse(rest); err != nil {
		return 2
	}
	p, ok := resolvePaths(configPath, stderr)
	if !ok {
		return 2
	}
	switch sub {
	case "path":
		fmt.Fprintln(stdout, p.ConfigPath)
		return 0
	case "show":
		cfg, err := config.Load(p.ConfigPath)
		if err != nil {
			fmt.Fprintf(stderr, "config: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, cfg.Redacted().JSON())
		return 0
	case "validate":
		if _, err := config.Load(p.ConfigPath); err != nil {
			fmt.Fprintf(stderr, "invalid: %v\n", err)
			return 2
		}
		fmt.Fprintln(stdout, "ok")
		return 0
	case "edit":
		if err := editConfig(p.ConfigPath); err != nil {
			fmt.Fprintf(stderr, "edit: %v\n", err)
			return 1
		}
		if _, err := config.Load(p.ConfigPath); err != nil {
			fmt.Fprintf(stderr, "edited config is invalid: %v\n", err)
			return 2
		}
		signalReload(p, stdout)
		return 0
	case "set":
		if len(fs.Args()) == 0 {
			fmt.Fprintln(stderr, "usage: aqp config set key=value [key=value ...]")
			return 2
		}
		cfg, err := config.Load(p.ConfigPath)
		if err != nil {
			fmt.Fprintf(stderr, "load config: %v\n", err)
			return 1
		}
		for _, assignment := range fs.Args() {
			key, value, found := strings.Cut(assignment, "=")
			if !found || strings.TrimSpace(key) == "" {
				fmt.Fprintf(stderr, "invalid assignment %q; expected key=value\n", assignment)
				return 2
			}
			if err := applyConfigValue(cfg, strings.TrimSpace(key), value); err != nil {
				fmt.Fprintf(stderr, "%s: %v\n", key, err)
				return 2
			}
		}
		if err := config.SaveWithBackup(p.ConfigPath, cfg); err != nil {
			fmt.Fprintf(stderr, "save config: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "saved %s\n", p.ConfigPath)
		signalReload(p, stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown config subcommand %q\n", sub)
		return 2
	}
}

func cmdLogs(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("logs", stderr)
	var configPath string
	var bridgeLog, cliLog, follow bool
	var lines int
	fs.StringVar(&configPath, "config", "", "config path")
	fs.BoolVar(&bridgeLog, "bridge", false, "bridge log (default)")
	fs.BoolVar(&cliLog, "cli", false, "CLI log")
	fs.BoolVar(&follow, "follow", false, "follow the log")
	fs.IntVar(&lines, "lines", 100, "number of lines")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p, ok := resolvePaths(configPath, stderr)
	if !ok {
		return 2
	}
	logPath := p.BridgeLogPath
	if cliLog {
		logPath = p.CLILogPath
	}
	if _, err := os.Stat(logPath); err != nil {
		fmt.Fprintf(stderr, "log not found: %s\n", logPath)
		return 1
	}
	if follow {
		cmd := exec.Command("/usr/bin/tail", "-n", strconv.Itoa(lines), "-f", logPath)
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(stderr, "tail: %v\n", err)
			return 1
		}
		return 0
	}
	tail, err := tailFile(logPath, lines)
	if err != nil {
		fmt.Fprintf(stderr, "read log: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, tail)
	return 0
}

func cmdStop(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("stop", stderr)
	var configPath string
	fs.StringVar(&configPath, "config", "", "config path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p, ok := resolvePaths(configPath, stderr)
	if !ok {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := client.Stop(ctx, p.SocketPath); err == nil {
		fmt.Fprintln(stdout, "bridge stopped")
		return 0
	}
	state, err := daemon.ReadState(p.StatePath)
	if err != nil || state.PID <= 0 {
		fmt.Fprintln(stderr, "bridge is not running")
		return 1
	}
	if err := syscall.Kill(state.PID, syscall.SIGTERM); err != nil {
		fmt.Fprintf(stderr, "signal daemon: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "sent SIGTERM to pid %d\n", state.PID)
	return 0
}

func applyConfigValue(cfg *config.Config, key, value string) error {
	switch key {
	case "proxy.host":
		cfg.Proxy.Host = value
	case "proxy.port":
		n, err := parseInt(value)
		if err != nil {
			return err
		}
		cfg.Proxy.Port = n
	case "proxy.type":
		cfg.Proxy.Type = value
	case "proxy.username":
		cfg.Proxy.Username = value
	case "proxy.password":
		cfg.Proxy.Password = value
	case "app.path":
		cfg.App.Path = value
	case "app.bundle_id":
		cfg.App.BundleID = value
	case "app.quit_running":
		cfg.App.QuitRunning = value
	case "bridge.enabled":
		b, err := parseBool(value)
		if err != nil {
			return err
		}
		cfg.Bridge.Enabled = b
	case "bridge.listen":
		cfg.Bridge.Listen = value
	case "bridge.dial_timeout_ms":
		n, err := parseInt(value)
		if err != nil {
			return err
		}
		cfg.Bridge.DialTimeoutMS = n
	case "bridge.handshake_timeout_ms":
		n, err := parseInt(value)
		if err != nil {
			return err
		}
		cfg.Bridge.HandshakeTimeoutMS = n
	case "bridge.idle_timeout_ms":
		n, err := parseInt(value)
		if err != nil {
			return err
		}
		cfg.Bridge.IdleTimeoutMS = n
	case "chromium.disable_quic":
		b, err := parseBool(value)
		if err != nil {
			return err
		}
		cfg.Chromium.DisableQUIC = b
	case "chromium.force_webrtc_non_proxied_udp":
		b, err := parseBool(value)
		if err != nil {
			return err
		}
		cfg.Chromium.ForceWebRTCNonProxiedUDP = b
	case "proxy_rules.allowed_ports":
		ports, err := parseIntList(value)
		if err != nil {
			return err
		}
		cfg.ProxyRules.AllowedPorts = ports
	case "proxy_rules.disallowed_action":
		cfg.ProxyRules.DisallowedAction = value
	case "proxy_rules.use_default_private":
		b, err := parseBool(value)
		if err != nil {
			return err
		}
		cfg.ProxyRules.UseDefaultPrivate = b
	case "proxy_rules.bypass_domains":
		cfg.ProxyRules.BypassDomains = splitList(value)
	case "proxy_rules.bypass_cidrs":
		cfg.ProxyRules.BypassCIDRs = splitList(value)
	case "launch.method":
		cfg.Launch.Method = value
	case "launch.on_proxy_error":
		cfg.Launch.OnProxyError = value
	case "launch.notify":
		b, err := parseBool(value)
		if err != nil {
			return err
		}
		cfg.Launch.Notify = b
	case "launch.wait_for_start_ms":
		n, err := parseInt(value)
		if err != nil {
			return err
		}
		cfg.Launch.WaitForStartMS = n
	case "logging.level":
		cfg.Logging.Level = value
	case "logging.max_size_mb":
		n, err := parseInt(value)
		if err != nil {
			return err
		}
		cfg.Logging.MaxSizeMB = n
	case "logging.files":
		n, err := parseInt(value)
		if err != nil {
			return err
		}
		cfg.Logging.Files = n
	case "doctor.probe_target":
		cfg.Doctor.ProbeTarget = value
	default:
		return fmt.Errorf("unknown key")
	}
	return nil
}

func parseInt(value string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("expected integer, got %q", value)
	}
	return n, nil
}

func parseBool(value string) (bool, error) {
	b, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return false, fmt.Errorf("expected boolean, got %q", value)
	}
	return b, nil
}

func splitList(value string) []string {
	var out []string
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func parseIntList(value string) ([]int, error) {
	var out []int
	for _, part := range splitList(value) {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, fmt.Errorf("invalid port %q", part)
		}
		out = append(out, n)
	}
	return out, nil
}

func signalReload(p paths.Paths, stdout io.Writer) {
	state, err := daemon.ReadState(p.StatePath)
	if err != nil || state.PID <= 0 {
		return
	}
	if err := syscall.Kill(state.PID, syscall.SIGHUP); err == nil {
		fmt.Fprintf(stdout, "signalled bridge pid %d to reload\n", state.PID)
	}
}

func editConfig(path string) error {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	cmd := exec.Command("/bin/sh", "-c", editor+" "+shellQuote(path))
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func tailFile(path string, lines int) (string, error) {
	if lines < 1 {
		lines = 100
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	all := strings.Split(string(data), "\n")
	if len(all) > 0 && all[len(all)-1] == "" {
		all = all[:len(all)-1]
	}
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	if len(all) == 0 {
		return "", nil
	}
	return strings.Join(all, "\n") + "\n", nil
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}
