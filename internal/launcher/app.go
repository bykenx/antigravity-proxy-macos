package launcher

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/bykenx/antigravity-proxy-macos/internal/config"
)

// AppInfo describes the detected Antigravity installation.
type AppInfo struct {
	Path       string
	BundleID   string
	Version    string
	Executable string
	PIDs       []int
}

// Running reports whether at least one main process is alive.
func (a *AppInfo) Running() bool { return len(a.PIDs) > 0 }

// InfoPlist returns the path to the bundle's Info.plist.
func (a *AppInfo) InfoPlist() string {
	return filepath.Join(a.Path, "Contents", "Info.plist")
}

// ExecutablePath returns the main executable path.
func (a *AppInfo) ExecutablePath() string {
	return filepath.Join(a.Path, "Contents", "MacOS", a.Executable)
}

// Detector discovers the Antigravity bundle and its running processes.
type Detector struct {
	Runner Runner
	Home   string
}

// Detect finds the app. It prefers app.path, then the standard locations.
func (d *Detector) Detect(ctx context.Context, cfg *config.Config) (*AppInfo, error) {
	home := d.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	candidates := []string{}
	if cfg.App.Path != "" {
		candidates = append(candidates, cfg.App.Path)
	}
	candidates = append(candidates,
		"/Applications/Antigravity.app",
		filepath.Join(home, "Applications", "Antigravity.app"),
	)
	seen := map[string]bool{}
	var mismatch []string
	for _, candidate := range candidates {
		if candidate == "" || seen[candidate] {
			continue
		}
		seen[candidate] = true
		infoPath := filepath.Join(candidate, "Contents", "Info.plist")
		if _, err := os.Stat(infoPath); err != nil {
			continue
		}
		app := &AppInfo{
			Path:       candidate,
			BundleID:   d.plistValue(ctx, infoPath, "CFBundleIdentifier"),
			Version:    d.plistValue(ctx, infoPath, "CFBundleShortVersionString"),
			Executable: d.plistValue(ctx, infoPath, "CFBundleExecutable"),
		}
		if app.Executable == "" {
			app.Executable = "Antigravity"
		}
		if cfg.App.BundleID != "" && app.BundleID != "" && app.BundleID != cfg.App.BundleID {
			mismatch = append(mismatch, fmt.Sprintf("%s (bundle id %s)", candidate, app.BundleID))
			continue
		}
		if err := d.RefreshRunning(ctx, app); err != nil {
			return nil, err
		}
		return app, nil
	}
	if len(mismatch) > 0 {
		return nil, fmt.Errorf("Antigravity not found with expected bundle id %q; found: %s", cfg.App.BundleID, strings.Join(mismatch, ", "))
	}
	return nil, fmt.Errorf("Antigravity.app not found in %s", strings.Join(candidates, ", "))
}

func (d *Detector) plistValue(ctx context.Context, infoPath, key string) string {
	stdout, _, err := d.Runner.Run(ctx, "/usr/libexec/PlistBuddy", "-c", "Print :"+key, infoPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(stdout)
}

// RefreshRunning updates PIDs from pgrep.
func (d *Detector) RefreshRunning(ctx context.Context, app *AppInfo) error {
	pids, err := d.runningPIDs(ctx, app)
	if err != nil {
		return err
	}
	app.PIDs = pids
	return nil
}

func (d *Detector) runningPIDs(ctx context.Context, app *AppInfo) ([]int, error) {
	pattern := app.ExecutablePath()
	stdout, _, err := d.Runner.Run(ctx, "/usr/bin/pgrep", "-f", pattern)
	// pgrep exits 1 when there is no match; that is not an error for us.
	if err != nil && strings.TrimSpace(stdout) == "" {
		return nil, nil
	}
	var pids []int
	seen := map[int]bool{}
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		pid, err := strconv.Atoi(line)
		if err != nil || seen[pid] {
			continue
		}
		seen[pid] = true
		pids = append(pids, pid)
	}
	return pids, nil
}
