// Package paths resolves the user-level locations used by the macOS
// implementation. Everything lives under the user's home directory; nothing
// outside it is created.
package paths

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

const (
	// AppName is the on-disk directory name.
	AppName = "AntigravityProxy"
	// LauncherBundleID is the bundle id of the generated launcher app.
	LauncherBundleID = "io.github.bykenx.antigravityproxy"
	// LaunchAgentLabel is the launchd label of the bridge daemon.
	LaunchAgentLabel = "io.github.bykenx.antigravityproxy.bridge"
)

// Paths is the complete set of user-level paths.
type Paths struct {
	Home            string
	DataDir         string
	LogsDir         string
	ConfigPath      string
	StatePath       string
	SocketPath      string
	BridgeLogPath   string
	ConnLogPath     string
	CLILogPath      string
	LauncherApp     string
	LaunchAgentPath string
	BinPath         string
}

// Default resolves paths using $AQP_HOME (tests) or the current user's home.
// $AQP_CONFIG overrides only the config file path.
func Default() (Paths, error) {
	home := os.Getenv("AQP_HOME")
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return Paths{}, fmt.Errorf("resolve home directory: %w", err)
		}
	}
	p := FromHome(home)
	if override := os.Getenv("AQP_CONFIG"); override != "" {
		abs, err := filepath.Abs(override)
		if err != nil {
			return Paths{}, fmt.Errorf("resolve AQP_CONFIG: %w", err)
		}
		p.ConfigPath = abs
	}
	return p, nil
}

// FromHome builds the path set for an explicit home directory.
func FromHome(home string) Paths {
	abs, err := filepath.Abs(home)
	if err == nil {
		home = abs
	}
	dataDir := filepath.Join(home, "Library", "Application Support", AppName)
	logsDir := filepath.Join(home, "Library", "Logs", AppName)
	return Paths{
		Home:       home,
		DataDir:    dataDir,
		LogsDir:    logsDir,
		ConfigPath: filepath.Join(dataDir, "config.json"),
		StatePath:  filepath.Join(dataDir, "state.json"),
		// macOS sun_path is limited to 104 bytes. The Application Support path
		// can exceed that with long home directories, so use a short, per-home
		// socket name under the user's temp directory.
		SocketPath:      shortSocketPath(home),
		BridgeLogPath:   filepath.Join(logsDir, "bridge.log"),
		ConnLogPath:     filepath.Join(logsDir, "bridge.jsonl"),
		CLILogPath:      filepath.Join(logsDir, "aqp.log"),
		LauncherApp:     filepath.Join(home, "Applications", "Antigravity Proxy.app"),
		LaunchAgentPath: filepath.Join(home, "Library", "LaunchAgents", LaunchAgentLabel+".plist"),
		BinPath:         filepath.Join(home, ".local", "bin", "aqp"),
	}
}

// Ensure creates the directories used by the project with user-only
// permissions where appropriate.
func (p Paths) Ensure() error {
	dirs := []struct {
		path string
		mode os.FileMode
	}{
		{p.DataDir, 0o700},
		{p.LogsDir, 0o700},
		{filepath.Dir(p.LauncherApp), 0o755},
		{filepath.Dir(p.LaunchAgentPath), 0o755},
		{filepath.Dir(p.BinPath), 0o755},
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d.path, d.mode); err != nil {
			return fmt.Errorf("create %s: %w", d.path, err)
		}
	}
	return nil
}

func shortSocketPath(home string) string {
	sum := sha256.Sum256([]byte(home))
	base := os.TempDir()
	if len(base) > 60 {
		base = "/tmp"
	}
	return filepath.Join(base, fmt.Sprintf("aqp-%d-%s.sock", os.Getuid(), hex.EncodeToString(sum[:4])))
}

// LanguageServerLogPath is the log written by Antigravity's language server.
func (p Paths) LanguageServerLogPath() string {
	return filepath.Join(p.Home, "Library", "Logs", "Antigravity", "language_server.log")
}
