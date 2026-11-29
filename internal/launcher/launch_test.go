package launcher

import (
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/bykenx/antigravity-proxy-macos/internal/config"
	"github.com/bykenx/antigravity-proxy-macos/internal/paths"
)

type fakeDialogs struct {
	mu        sync.Mutex
	alerts    int
	confirms  int
	confirmOK bool
}

func (d *fakeDialogs) Alert(ctx context.Context, title, message string) error {
	d.mu.Lock()
	d.alerts++
	d.mu.Unlock()
	return nil
}

func (d *fakeDialogs) Confirm(ctx context.Context, title, message, continueLabel string) (bool, error) {
	d.mu.Lock()
	d.confirms++
	d.mu.Unlock()
	return d.confirmOK, nil
}

type fakeDaemonManager struct {
	port  int
	err   error
	calls int
}

func (m *fakeDaemonManager) Ensure(ctx context.Context, cfg *config.Config, configPath string) (int, error) {
	m.calls++
	return m.port, m.err
}

type launchHarness struct {
	app        string
	config     *config.Config
	configPath string
	paths      paths.Paths
	runner     *fakeRunner
	dialogs    *fakeDialogs
	daemon     *fakeDaemonManager
	opened     bool
	mu         sync.Mutex
	openArgs   []string
	startArgs  []string
	startEnv   []string
}

func newLaunchHarness(t *testing.T, mutate func(*config.Config)) *launchHarness {
	t.Helper()
	app := makeFakeApp(t)
	cfg := config.Default()
	cfg.App.Path = app
	cfg.App.BundleID = "com.test.fake"
	cfg.Launch.WaitForStartMS = 1000
	cfg.Bridge.Enabled = true
	cfg.Bridge.Listen = "127.0.0.1:17890"
	if mutate != nil {
		mutate(cfg)
	}
	p := paths.FromHome(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	h := &launchHarness{
		app:        app,
		config:     cfg,
		configPath: cfgPath,
		paths:      p,
		dialogs:    &fakeDialogs{confirmOK: true},
		daemon:     &fakeDaemonManager{port: 17890},
	}
	h.runner = &fakeRunner{
		startFn: func(name string, args, env []string) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.opened = true
			h.startArgs = append([]string(nil), args...)
			h.startEnv = append([]string(nil), env...)
			return nil
		},
		runFn: func(name string, args []string) (string, string, error) {
			switch name {
			case "/usr/libexec/PlistBuddy":
				switch args[1] {
				case "Print :CFBundleIdentifier":
					return "com.test.fake\n", "", nil
				case "Print :CFBundleShortVersionString":
					return "1.0\n", "", nil
				case "Print :CFBundleExecutable":
					return "Fake\n", "", nil
				}
			case "/usr/bin/pgrep":
				h.mu.Lock()
				defer h.mu.Unlock()
				if h.opened {
					return "12345\n", "", nil
				}
				return "", "", nil
			case "/usr/bin/open":
				h.mu.Lock()
				h.opened = true
				h.openArgs = append([]string(nil), args...)
				h.mu.Unlock()
				return "", "", nil
			}
			return "", "", nil
		},
	}
	return h
}

func (h *launchHarness) launcher() *Launcher {
	return &Launcher{
		Detector: &Detector{Runner: h.runner},
		Dialogs:  h.dialogs,
		Runner:   h.runner,
		Daemons:  h.daemon,
	}
}

func (h *launchHarness) openArguments() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.openArgs...)
}

func (h *launchHarness) started() ([]string, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.startArgs...), append([]string(nil), h.startEnv...)
}

func startReachableProxy(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	_, portStr, _ := net.SplitHostPort(listener.Addr().String())
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func TestRunLaunchesWithProxyEnv(t *testing.T) {
	port := startReachableProxy(t)
	h := newLaunchHarness(t, func(cfg *config.Config) {
		cfg.Proxy.Host = "127.0.0.1"
		cfg.Proxy.Port = port
		cfg.Proxy.Type = "http"
	})
	err := h.launcher().Run(context.Background(), Options{
		Paths:      h.paths,
		ConfigPath: h.configPath,
		Out:        io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	startArgs, startEnv := h.started()
	argsJoined := strings.Join(startArgs, " ")
	for _, want := range []string{
		"--proxy-server=http://127.0.0.1:17890",
		"--disable-quic",
	} {
		if !strings.Contains(argsJoined, want) {
			t.Errorf("start args %q missing %q", argsJoined, want)
		}
	}
	envJoined := strings.Join(startEnv, "\n")
	for _, want := range []string{
		"HTTP_PROXY=http://127.0.0.1:17890",
		"HTTPS_PROXY=http://127.0.0.1:17890",
	} {
		if !strings.Contains(envJoined, want) {
			t.Errorf("start env missing %q", want)
		}
	}
	if h.daemon.calls != 1 {
		t.Fatalf("daemon calls = %d", h.daemon.calls)
	}
}

func TestRunLaunchesWithOpenMethod(t *testing.T) {
	port := startReachableProxy(t)
	h := newLaunchHarness(t, func(cfg *config.Config) {
		cfg.Proxy.Host = "127.0.0.1"
		cfg.Proxy.Port = port
		cfg.Proxy.Type = "http"
		cfg.Launch.Method = "open"
	})
	err := h.launcher().Run(context.Background(), Options{
		Paths:      h.paths,
		ConfigPath: h.configPath,
		Out:        io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(h.openArguments(), " ")
	if !strings.Contains(joined, "--env HTTPS_PROXY=http://127.0.0.1:17890") || !strings.Contains(joined, "--proxy-server=http://127.0.0.1:17890") {
		t.Fatalf("open args = %s", joined)
	}
	if len(h.startArgs) != 0 {
		t.Fatalf("exec path used despite launch.method=open: %v", h.startArgs)
	}
}

func TestRunDryRunDoesNotLaunch(t *testing.T) {
	h := newLaunchHarness(t, func(cfg *config.Config) {
		cfg.Proxy.Host = "127.0.0.1"
		cfg.Proxy.Port = 1
	})
	var out strings.Builder
	err := h.launcher().Run(context.Background(), Options{
		Paths:      h.paths,
		ConfigPath: h.configPath,
		DryRun:     true,
		Out:        &out,
	})
	if err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "HTTPS_PROXY=http://127.0.0.1:17890") {
		t.Fatalf("dry-run missing env: %s", text)
	}
	if !strings.Contains(text, "Method: exec") || !strings.Contains(text, "--proxy-server=http://127.0.0.1:17890") {
		t.Fatalf("dry-run missing exec command: %s", text)
	}
	if h.daemon.calls != 0 {
		t.Fatalf("dry-run started daemon %d times", h.daemon.calls)
	}
	if len(h.openArguments()) != 0 {
		t.Fatal("dry-run executed open")
	}
}

func TestRunNoQuitWhenRunning(t *testing.T) {
	h := newLaunchHarness(t, nil)
	h.opened = true // pgrep now reports a running app
	err := h.launcher().Run(context.Background(), Options{
		Paths:      h.paths,
		ConfigPath: h.configPath,
		NoQuit:     true,
		Out:        io.Discard,
	})
	if err == nil {
		t.Fatal("expected an error when the app is running and --no-quit is set")
	}
}

func TestRunCancelAtPrompt(t *testing.T) {
	h := newLaunchHarness(t, nil)
	h.opened = true
	h.dialogs.confirmOK = false
	err := h.launcher().Run(context.Background(), Options{
		Paths:      h.paths,
		ConfigPath: h.configPath,
		Out:        io.Discard,
	})
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("err = %v, want ErrCanceled", err)
	}
}

func TestRunFallsBackToDirectWhenProxyUnreachable(t *testing.T) {
	// Reserve a port, then close it to make it unreachable.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	_, portStr, _ := net.SplitHostPort(addr)
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}

	h := newLaunchHarness(t, func(cfg *config.Config) {
		cfg.Proxy.Host = "127.0.0.1"
		cfg.Proxy.Port = port
		cfg.Launch.OnProxyError = "direct"
	})
	err = h.launcher().Run(context.Background(), Options{
		Paths:      h.paths,
		ConfigPath: h.configPath,
		Out:        io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	if h.dialogs.alerts == 0 {
		t.Fatal("expected a notification about the unreachable proxy")
	}
	args := strings.Join(h.openArguments(), " ")
	if strings.Contains(args, "--env") || strings.Contains(args, "--proxy-server") {
		t.Fatalf("direct fallback still injected proxy args: %s", args)
	}
}

func TestRunAbortsWhenProxyUnreachableAndConfiguredToAbort(t *testing.T) {
	listener, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := listener.Addr().String()
	_ = listener.Close()
	_, portStr, _ := net.SplitHostPort(addr)
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	h := newLaunchHarness(t, func(cfg *config.Config) {
		cfg.Proxy.Host = "127.0.0.1"
		cfg.Proxy.Port = port
		cfg.Launch.OnProxyError = "abort"
	})
	err = h.launcher().Run(context.Background(), Options{
		Paths:      h.paths,
		ConfigPath: h.configPath,
		Out:        io.Discard,
	})
	if err == nil {
		t.Fatal("expected abort")
	}
	if len(h.openArguments()) != 0 {
		t.Fatal("app should not be launched when abort is configured")
	}
}

func TestRunWaitsForStartTimeout(t *testing.T) {
	port := startReachableProxy(t)
	h := newLaunchHarness(t, func(cfg *config.Config) {
		cfg.Proxy.Host = "127.0.0.1"
		cfg.Proxy.Port = port
		cfg.Proxy.Type = "http"
		cfg.Launch.WaitForStartMS = 200
	})
	// Never report a running process after open.
	h.runner.runFn = func(name string, args []string) (string, string, error) {
		switch name {
		case "/usr/libexec/PlistBuddy":
			switch args[1] {
			case "Print :CFBundleIdentifier":
				return "com.test.fake\n", "", nil
			case "Print :CFBundleShortVersionString":
				return "1.0\n", "", nil
			case "Print :CFBundleExecutable":
				return "Fake\n", "", nil
			}
		case "/usr/bin/open":
			return "", "", nil
		case "/usr/bin/pgrep":
			return "", "", nil
		}
		return "", "", nil
	}
	err := h.launcher().Run(context.Background(), Options{
		Paths:      h.paths,
		ConfigPath: h.configPath,
		Out:        io.Discard,
	})
	if err == nil {
		t.Fatal("expected startup verification failure")
	}
}
