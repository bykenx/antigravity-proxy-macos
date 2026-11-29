// Package install creates and removes the user-level launcher app, LaunchAgent
// and CLI copy. It never touches Antigravity.app.
package install

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/client"
	"github.com/bykenx/antigravity-proxy-macos/internal/config"
	"github.com/bykenx/antigravity-proxy-macos/internal/paths"
	"github.com/bykenx/antigravity-proxy-macos/internal/version"
)

// Options controls install/uninstall.
type Options struct {
	Paths           paths.Paths
	Version         string
	DryRun          bool
	SkipLaunchAgent bool
	SkipSign        bool
	Purge           bool
	Out             io.Writer
}

// Install deploys the CLI, launcher app, default config and LaunchAgent.
func Install(ctx context.Context, opts Options) error {
	p := opts.Paths
	if opts.Version == "" {
		opts.Version = version.String()
	}
	w := opts.Out
	if w == nil {
		w = os.Stdout
	}
	if opts.DryRun {
		fmt.Fprintf(w, "would create config: %s\n", p.ConfigPath)
		fmt.Fprintf(w, "would install CLI: %s\n", p.BinPath)
		fmt.Fprintf(w, "would create launcher app: %s\n", p.LauncherApp)
		fmt.Fprintf(w, "would write LaunchAgent: %s\n", p.LaunchAgentPath)
		return nil
	}
	if err := p.Ensure(); err != nil {
		return err
	}
	if _, err := os.Stat(p.ConfigPath); os.IsNotExist(err) {
		if err := config.Save(p.ConfigPath, config.Default()); err != nil {
			return fmt.Errorf("write default config: %w", err)
		}
		fmt.Fprintf(w, "created config: %s\n", p.ConfigPath)
	} else if err != nil {
		return err
	} else {
		if _, err := config.Load(p.ConfigPath); err != nil {
			return fmt.Errorf("existing config is invalid: %w", err)
		}
		fmt.Fprintf(w, "kept config: %s\n", p.ConfigPath)
	}

	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve current executable: %w", err)
	}
	if err := copyFile(self, p.BinPath, 0o755); err != nil {
		return fmt.Errorf("install CLI: %w", err)
	}
	fmt.Fprintf(w, "installed CLI: %s\n", p.BinPath)

	if err := writeLauncherApp(p, self, opts.Version); err != nil {
		return fmt.Errorf("create launcher app: %w", err)
	}
	fmt.Fprintf(w, "created launcher app: %s\n", p.LauncherApp)

	if !opts.SkipSign {
		_, stderr, err := run(ctx, "/usr/bin/codesign", "--force", "--deep", "--sign", "-", p.LauncherApp)
		if err != nil {
			fmt.Fprintf(w, "warning: ad-hoc signing launcher app failed: %v (%s)\n", err, strings.TrimSpace(stderr))
		}
	}

	if err := writeLaunchAgent(p); err != nil {
		return fmt.Errorf("write LaunchAgent: %w", err)
	}
	fmt.Fprintf(w, "wrote LaunchAgent: %s\n", p.LaunchAgentPath)

	if !opts.SkipLaunchAgent {
		if err := loadLaunchAgent(ctx, p.LaunchAgentPath); err != nil {
			fmt.Fprintf(w, "warning: could not load LaunchAgent automatically: %v\n", err)
			fmt.Fprintf(w, "load it manually with: launchctl bootstrap gui/%d %s\n", os.Getuid(), p.LaunchAgentPath)
		} else {
			fmt.Fprintln(w, "bridge daemon loaded; check with 'aqp status'")
		}
	}
	fmt.Fprintln(w, "next: open 'Antigravity Proxy.app' or run 'aqp launch'")
	return nil
}

// Uninstall removes all project-owned files.
func Uninstall(ctx context.Context, opts Options) error {
	p := opts.Paths
	w := opts.Out
	if w == nil {
		w = os.Stdout
	}
	if opts.DryRun {
		fmt.Fprintf(w, "would bootout LaunchAgent %s\n", paths.LaunchAgentLabel)
		fmt.Fprintf(w, "would remove %s\n%s\n%s\n%s\n", p.LauncherApp, p.BinPath, p.LaunchAgentPath, p.StatePath)
		if opts.Purge {
			fmt.Fprintf(w, "would remove %s and %s\n", p.DataDir, p.LogsDir)
		} else {
			fmt.Fprintf(w, "would keep config/logs (no --purge)\n")
		}
		return nil
	}
	if !opts.SkipLaunchAgent {
		uid := strconv.Itoa(os.Getuid())
		_, _, _ = run(ctx, "/bin/launchctl", "bootout", "gui/"+uid+"/"+paths.LaunchAgentLabel)
	}
	stopCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	_ = client.Stop(stopCtx, p.SocketPath)
	cancel()

	targets := []string{p.LaunchAgentPath, p.LauncherApp, p.StatePath}
	for _, target := range targets {
		if err := safeRemoveAll(p.Home, target); err != nil {
			return err
		}
	}
	// The CLI may have been installed with --prefix outside the home directory.
	_ = os.Remove(p.BinPath)
	// The Unix socket intentionally lives in the temp directory so its path
	// stays below the 104-byte sun_path limit.
	_ = os.Remove(p.SocketPath)
	fmt.Fprintln(w, "removed launcher app, CLI, LaunchAgent and runtime state")
	if opts.Purge {
		if err := safeRemoveAll(p.Home, p.DataDir); err != nil {
			return err
		}
		if err := safeRemoveAll(p.Home, p.LogsDir); err != nil {
			return err
		}
		fmt.Fprintln(w, "removed config and logs")
	}
	return nil
}

func writeLauncherApp(p paths.Paths, self, ver string) error {
	macosDir := filepath.Join(p.LauncherApp, "Contents", "MacOS")
	if err := os.MkdirAll(macosDir, 0o755); err != nil {
		return err
	}
	exeName := "AntigravityProxy"
	if err := copyFile(self, filepath.Join(macosDir, exeName), 0o755); err != nil {
		return err
	}
	info := launcherInfoPlist(ver, exeName)
	if err := os.WriteFile(filepath.Join(p.LauncherApp, "Contents", "Info.plist"), []byte(info), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(p.LauncherApp, "Contents", "PkgInfo"), []byte("APPL????"), 0o644)
}

func launcherInfoPlist(ver, exeName string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleIdentifier</key><string>%s</string>
  <key>CFBundleName</key><string>Antigravity Proxy</string>
  <key>CFBundleDisplayName</key><string>Antigravity Proxy</string>
  <key>CFBundleExecutable</key><string>%s</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>%s</string>
  <key>CFBundleVersion</key><string>%s</string>
  <key>LSMinimumSystemVersion</key><string>13.0</string>
  <key>LSUIElement</key><true/>
  <key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
`, paths.LauncherBundleID, exeName, xmlEscape(ver), xmlEscape(ver))
}

func writeLaunchAgent(p paths.Paths) error {
	content := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>daemon</string>
    <string>--config</string>
    <string>%s</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key>
  <dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>30</integer>
  <key>ProcessType</key><string>Background</string>
  <key>WorkingDirectory</key><string>%s</string>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, paths.LaunchAgentLabel,
		xmlEscape(p.BinPath), xmlEscape(p.ConfigPath), xmlEscape(p.DataDir),
		xmlEscape(p.BridgeLogPath), xmlEscape(p.BridgeLogPath))
	if err := os.MkdirAll(filepath.Dir(p.LaunchAgentPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p.LaunchAgentPath, []byte(content), 0o644)
}

func loadLaunchAgent(ctx context.Context, plistPath string) error {
	uid := strconv.Itoa(os.Getuid())
	_, _, _ = run(ctx, "/bin/launchctl", "bootout", "gui/"+uid+"/"+paths.LaunchAgentLabel)
	if _, stderr, err := run(ctx, "/bin/launchctl", "bootstrap", "gui/"+uid, plistPath); err != nil {
		if _, stderr2, err2 := run(ctx, "/bin/launchctl", "load", "-w", plistPath); err2 != nil {
			return fmt.Errorf("bootstrap: %v (%s); load: %v (%s)", err, strings.TrimSpace(stderr), err2, strings.TrimSpace(stderr2))
		}
	}
	_, _, _ = run(ctx, "/bin/launchctl", "enable", "gui/"+uid+"/"+paths.LaunchAgentLabel)
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func safeRemoveAll(home, target string) error {
	if target == "" {
		return nil
	}
	absHome, err := filepath.Abs(home)
	if err != nil {
		return err
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(absHome, absTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("refusing to remove path outside home: %s", target)
	}
	if err := os.RemoveAll(absTarget); err != nil {
		return fmt.Errorf("remove %s: %w", target, err)
	}
	return nil
}

func run(ctx context.Context, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errOut strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err := cmd.Run()
	return out.String(), errOut.String(), err
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
