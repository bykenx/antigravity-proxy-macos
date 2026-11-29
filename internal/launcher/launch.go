package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/config"
	"github.com/bykenx/antigravity-proxy-macos/internal/logging"
	"github.com/bykenx/antigravity-proxy-macos/internal/paths"
)

// ErrCanceled is returned when the user declines the relaunch prompt.
var ErrCanceled = errors.New("launch cancelled")

// Options controls one launch.
type Options struct {
	Paths        paths.Paths
	ConfigPath   string
	DryRun       bool
	Yes          bool
	NoQuit       bool
	Direct       bool
	Args         []string
	Out          io.Writer
	FromLauncher bool
}

// Launcher implements the macOS launch/relaunch flow.
type Launcher struct {
	Detector *Detector
	Dialogs  Dialogs
	Runner   Runner
	Daemons  DaemonManager
	Log      *logging.Logger
}

// NewDefault wires the production implementations.
func NewDefault(p paths.Paths, log *logging.Logger, out io.Writer) *Launcher {
	runner := ExecRunner{}
	return &Launcher{
		Detector: &Detector{Runner: runner},
		Dialogs:  OSADialogs{Runner: runner},
		Runner:   runner,
		Daemons:  RealDaemonManager{Paths: p, Runner: runner},
		Log:      log,
	}
}

// Run executes the launch flow.
func (l *Launcher) Run(ctx context.Context, opts Options) (err error) {
	defer func() {
		if err != nil && opts.FromLauncher && !errors.Is(err, ErrCanceled) {
			l.alertRaw(ctx, "Antigravity Proxy", err.Error())
		}
	}()
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	configPath := opts.ConfigPath
	if configPath == "" {
		configPath = opts.Paths.ConfigPath
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("config not found at %s; run 'aqp install' first", configPath)
		}
		return err
	}
	app, err := l.Detector.Detect(ctx, cfg)
	if err != nil {
		return err
	}

	if opts.DryRun {
		return l.printPlan(out, cfg, app, opts)
	}

	if app.Running() {
		if opts.NoQuit {
			return fmt.Errorf("Antigravity is already running (pid %v); quit it and retry, or drop --no-quit", app.PIDs)
		}
		if cfg.App.QuitRunning == "never" {
			return fmt.Errorf("Antigravity is already running and app.quit_running is 'never'")
		}
		if !opts.Yes {
			ok, err := l.Dialogs.Confirm(ctx, "Antigravity Proxy",
				"Antigravity is running. It must be quit and relaunched to receive the proxy environment.",
				"Quit and Relaunch")
			if err != nil {
				return fmt.Errorf("confirmation dialog: %w", err)
			}
			if !ok {
				return ErrCanceled
			}
		}
		if err := l.quitApp(ctx, app); err != nil {
			return err
		}
	}

	if opts.Direct {
		return l.launchDirect(ctx, cfg, app, opts)
	}

	if !l.proxyReachable(cfg) {
		if cfg.Launch.OnProxyError == "direct" {
			l.alert(ctx, cfg, "Antigravity Proxy",
				fmt.Sprintf("Proxy %s is not reachable. Launching Antigravity without the proxy.", cfg.Proxy.Endpoint()))
			l.logf("proxy unreachable; launching direct")
			return l.launchDirect(ctx, cfg, app, opts)
		}
		return fmt.Errorf("proxy %s is not reachable", cfg.Proxy.Endpoint())
	}

	bridgePort := 0
	if cfg.Bridge.Enabled {
		port, err := l.Daemons.Ensure(ctx, cfg, configPath)
		if err != nil {
			if cfg.Launch.OnProxyError == "direct" {
				l.alert(ctx, cfg, "Antigravity Proxy",
					"Could not start the local proxy bridge: "+err.Error()+"\n\nLaunching without the proxy.")
				l.logf("bridge start failed: %v", err)
				return l.launchDirect(ctx, cfg, app, opts)
			}
			return fmt.Errorf("start proxy bridge: %w", err)
		}
		bridgePort = port
	}

	proxyURL, err := BuildProxyURL(cfg, bridgePort)
	if err != nil {
		return err
	}
	env, err := BuildEnv(cfg, bridgePort)
	if err != nil {
		return err
	}
	chromiumArgs, err := BuildChromiumArgs(cfg, proxyURL)
	if err != nil {
		return err
	}
	appArgs := append(append([]string{}, chromiumArgs...), opts.Args...)
	if cfg.Launch.Method == "open" {
		return l.launchWithOpen(ctx, cfg, app, opts, env, appArgs)
	}
	return l.launchWithExec(ctx, cfg, app, opts, env, appArgs)
}

func (l *Launcher) printPlan(out io.Writer, cfg *config.Config, app *AppInfo, opts Options) error {
	_, _ = fmt.Fprintf(out, "App: %s\n", app.Path)
	_, _ = fmt.Fprintf(out, "Bundle: %s %s\n", app.BundleID, app.Version)
	if app.Running() {
		_, _ = fmt.Fprintf(out, "Running: yes (pids %v) — a real launch would quit it\n", app.PIDs)
	} else {
		_, _ = fmt.Fprintln(out, "Running: no")
	}
	if opts.Direct {
		_, _ = fmt.Fprintf(out, "Mode: direct\nCommand: %s\n", FormatCommand("/usr/bin/open", []string{"-a", app.Path}))
		return nil
	}
	port := 0
	if cfg.Bridge.Enabled {
		_, portStr, err := net.SplitHostPort(cfg.Bridge.Listen)
		if err == nil {
			port, _ = strconv.Atoi(portStr)
		}
		if port == 0 {
			port = 17890
		}
	}
	proxyURL, err := BuildProxyURL(cfg, port)
	if err != nil {
		return err
	}
	env, err := BuildEnv(cfg, port)
	if err != nil {
		return err
	}
	chromiumArgs, err := BuildChromiumArgs(cfg, proxyURL)
	if err != nil {
		return err
	}
	appArgs := append(append([]string{}, chromiumArgs...), opts.Args...)
	_, _ = fmt.Fprintf(out, "Bridge: %s (configured port %d)\n", cfg.Bridge.Listen, port)
	_, _ = fmt.Fprintln(out, "Environment:")
	_, _ = fmt.Fprintln(out, FormatEnv(env))
	if cfg.Launch.Method == "open" {
		openArgs := BuildOpenArgs(app.Path, env, appArgs)
		_, _ = fmt.Fprintf(out, "Method: open (open --env/--args)\nCommand: %s\n", FormatCommand("/usr/bin/open", openArgs))
		return nil
	}
	_, _ = fmt.Fprintf(out, "Method: exec (direct spawn)\nCommand: %s\n", FormatCommand(app.ExecutablePath(), appArgs))
	return nil
}

func (l *Launcher) launchWithExec(ctx context.Context, cfg *config.Config, app *AppInfo, opts Options, env map[string]string, appArgs []string) error {
	l.logf("launching via exec: %s (proxy %s)", FormatCommand(app.ExecutablePath(), appArgs), env["HTTPS_PROXY"])
	if err := l.execDetached(ctx, opts, app, env, appArgs); err != nil {
		return fmt.Errorf("start Antigravity: %w", err)
	}
	if err := l.verifyStarted(ctx, cfg, app); err != nil {
		return err
	}
	l.logf("Antigravity started with proxy %s", env["HTTPS_PROXY"])
	return nil
}

func (l *Launcher) launchWithOpen(ctx context.Context, cfg *config.Config, app *AppInfo, opts Options, env map[string]string, appArgs []string) error {
	l.logf("launching via open: %s", FormatCommand("/usr/bin/open", BuildOpenArgs(app.Path, env, appArgs)))
	openArgs := BuildOpenArgs(app.Path, env, appArgs)
	l.logf("launching: %s", FormatCommand("/usr/bin/open", openArgs))
	stdout, stderr, err := l.Runner.Run(ctx, "/usr/bin/open", openArgs...)
	if err != nil {
		l.logf("open failed (stdout=%q stderr=%q): %v; falling back to direct exec", strings.TrimSpace(stdout), strings.TrimSpace(stderr), err)
		if fallbackErr := l.execDetached(ctx, opts, app, env, appArgs); fallbackErr != nil {
			return fmt.Errorf("open failed: %v; direct exec failed: %w", err, fallbackErr)
		}
	}
	if err := l.verifyStarted(ctx, cfg, app); err != nil {
		return err
	}
	l.logf("Antigravity started with proxy %s", env["HTTPS_PROXY"])
	return nil
}

func (l *Launcher) launchDirect(ctx context.Context, cfg *config.Config, app *AppInfo, opts Options) error {
	if app.Running() {
		l.logf("Antigravity already running; leaving it as-is")
		return nil
	}
	args := []string{"-a", app.Path}
	l.logf("launching direct: %s", FormatCommand("/usr/bin/open", args))
	_, stderr, err := l.Runner.Run(ctx, "/usr/bin/open", args...)
	if err != nil {
		l.logf("direct open failed (stderr=%q): %v; falling back to exec", strings.TrimSpace(stderr), err)
		if fallbackErr := l.execDetached(ctx, opts, app, nil, nil); fallbackErr != nil {
			return fmt.Errorf("open failed: %v; direct exec failed: %w", err, fallbackErr)
		}
	}
	return l.verifyStarted(ctx, cfg, app)
}

func (l *Launcher) execDetached(ctx context.Context, opts Options, app *AppInfo, env map[string]string, appArgs []string) error {
	envList := mergeEnv(os.Environ(), env)
	stdoutPath := opts.Paths.CLILogPath
	if stdoutPath == "" {
		stdoutPath = os.DevNull
	}
	if err := l.Runner.StartDetached(ctx, app.ExecutablePath(), appArgs, envList, stdoutPath, stdoutPath); err != nil {
		return err
	}
	return nil
}

func (l *Launcher) verifyStarted(ctx context.Context, cfg *config.Config, app *AppInfo) error {
	if cfg.Launch.WaitForStartMS <= 0 {
		return nil
	}
	deadline := time.Now().Add(time.Duration(cfg.Launch.WaitForStartMS) * time.Millisecond)
	for {
		if err := l.Detector.RefreshRunning(ctx, app); err == nil && app.Running() {
			return nil
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return fmt.Errorf("Antigravity did not appear to start within %dms; see the Antigravity log", cfg.Launch.WaitForStartMS)
}

func (l *Launcher) proxyReachable(cfg *config.Config) bool {
	conn, err := net.DialTimeout("tcp", cfg.Proxy.Endpoint(), 2*time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func (l *Launcher) quitApp(ctx context.Context, app *AppInfo) error {
	bundle := app.BundleID
	if bundle == "" {
		bundle = "Antigravity"
	}
	script := fmt.Sprintf(`tell application id "%s" to quit`, strings.ReplaceAll(bundle, `"`, `\"`))
	if app.BundleID == "" {
		script = fmt.Sprintf(`tell application "%s" to quit`, strings.ReplaceAll(bundle, `"`, `\"`))
	}
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, stderr, err := l.Runner.Run(qctx, "/usr/bin/osascript", "-e", script)
	cancel()
	if err != nil {
		l.logf("osascript quit failed: %v (%s)", err, strings.TrimSpace(stderr))
	}
	if l.waitUntilStopped(ctx, app, 20*time.Second) {
		return nil
	}

	// AppleScript may be blocked by automation permissions; fall back to SIGTERM
	// so the app gets a chance to shut down its language server.
	for _, pid := range app.PIDs {
		_, _, _ = l.Runner.Run(ctx, "/bin/kill", "-TERM", strconv.Itoa(pid))
	}
	if l.waitUntilStopped(ctx, app, 5*time.Second) {
		return nil
	}
	return fmt.Errorf("Antigravity did not quit (pids %v); quit it manually and retry", app.PIDs)
}

func (l *Launcher) waitUntilStopped(ctx context.Context, app *AppInfo, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		_ = l.Detector.RefreshRunning(ctx, app)
		if !app.Running() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (l *Launcher) alert(ctx context.Context, cfg *config.Config, title, message string) {
	if !cfg.Launch.Notify {
		return
	}
	l.alertRaw(ctx, title, message)
}

func (l *Launcher) alertRaw(ctx context.Context, title, message string) {
	if l.Dialogs == nil {
		return
	}
	dctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := l.Dialogs.Alert(dctx, title, message); err != nil {
		l.logf("alert failed: %v", err)
	}
}

func (l *Launcher) logf(format string, args ...any) {
	if l.Log != nil {
		l.Log.Infof(format, args...)
	}
}

func mergeEnv(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return append([]string(nil), base...)
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		key := entry
		if i := strings.IndexByte(entry, '='); i >= 0 {
			key = entry[:i]
		}
		if _, ok := overrides[key]; ok {
			continue
		}
		out = append(out, entry)
	}
	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		out = append(out, key+"="+overrides[key])
	}
	return out
}
