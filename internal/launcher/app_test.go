package launcher

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/bykenx/antigravity-proxy-macos/internal/config"
)

type fakeRunner struct {
	mu       sync.Mutex
	runFn    func(name string, args []string) (string, string, error)
	startFn  func(name string, args, env []string) error
	runCalls []string
	starts   []string
}

func (f *fakeRunner) Run(ctx context.Context, name string, args ...string) (string, string, error) {
	f.mu.Lock()
	f.runCalls = append(f.runCalls, name)
	f.mu.Unlock()
	if f.runFn == nil {
		return "", "", nil
	}
	return f.runFn(name, args)
}

func (f *fakeRunner) StartDetached(ctx context.Context, name string, args, env []string, stdoutPath, stderrPath string) error {
	f.mu.Lock()
	f.starts = append(f.starts, name)
	f.mu.Unlock()
	if f.startFn != nil {
		return f.startFn(name, args, env)
	}
	return nil
}

func (f *fakeRunner) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.runCalls...)
}

func makeFakeApp(t *testing.T) string {
	t.Helper()
	app := filepath.Join(t.TempDir(), "Fake.app")
	if err := os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte("test"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "Contents", "MacOS", "Fake"), []byte("test"), 0o755); err != nil {
		t.Fatal(err)
	}
	return app
}

func plistRunner(t *testing.T, app, bundleID, version, exe string) *fakeRunner {
	return &fakeRunner{runFn: func(name string, args []string) (string, string, error) {
		if name == "/usr/libexec/PlistBuddy" {
			switch args[1] {
			case "Print :CFBundleIdentifier":
				return bundleID + "\n", "", nil
			case "Print :CFBundleShortVersionString":
				return version + "\n", "", nil
			case "Print :CFBundleExecutable":
				return exe + "\n", "", nil
			}
		}
		if name == "/usr/bin/pgrep" {
			return "", "", nil
		}
		return "", "", nil
	}}
}

func TestDetectorFindsApp(t *testing.T) {
	app := makeFakeApp(t)
	runner := plistRunner(t, app, "com.test.fake", "1.2.3", "Fake")
	detector := &Detector{Runner: runner}
	cfg := configForApp(app, "com.test.fake")
	info, err := detector.Detect(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if info.Path != app || info.BundleID != "com.test.fake" || info.Version != "1.2.3" || info.Executable != "Fake" {
		t.Fatalf("unexpected app: %+v", info)
	}
	if info.Running() {
		t.Fatal("should not be running")
	}
}

func TestDetectorRejectsBundleMismatch(t *testing.T) {
	app := makeFakeApp(t)
	runner := plistRunner(t, app, "com.other.app", "1.0", "Fake")
	detector := &Detector{Runner: runner}
	cfg := configForApp(app, "com.test.fake")
	if _, err := detector.Detect(context.Background(), cfg); err == nil {
		t.Fatal("expected bundle id mismatch error")
	}
}

func configForApp(app, bundleID string) *config.Config {
	cfg := config.Default()
	cfg.App.Path = app
	cfg.App.BundleID = bundleID
	return cfg
}
