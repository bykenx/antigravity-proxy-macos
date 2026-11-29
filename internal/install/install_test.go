package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bykenx/antigravity-proxy-macos/internal/config"
	"github.com/bykenx/antigravity-proxy-macos/internal/paths"
)

func TestInstallAndUninstall(t *testing.T) {
	home := t.TempDir()
	p := paths.FromHome(home)
	opts := Options{
		Paths:           p,
		Version:         "1.2.3",
		SkipLaunchAgent: true,
		SkipSign:        true,
	}
	if err := Install(context.Background(), opts); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if _, err := os.Stat(p.ConfigPath); err != nil {
		t.Fatalf("config missing: %v", err)
	}
	info, err := os.Stat(p.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %04o", info.Mode().Perm())
	}
	if _, err := os.Stat(p.BinPath); err != nil {
		t.Fatalf("cli missing: %v", err)
	}
	infoPlist := filepath.Join(p.LauncherApp, "Contents", "Info.plist")
	plistData, err := os.ReadFile(infoPlist)
	if err != nil {
		t.Fatalf("Info.plist missing: %v", err)
	}
	if !strings.Contains(string(plistData), paths.LauncherBundleID) {
		t.Fatalf("Info.plist missing bundle id:\n%s", plistData)
	}
	if _, err := os.Stat(filepath.Join(p.LauncherApp, "Contents", "MacOS", "AntigravityProxy")); err != nil {
		t.Fatalf("launcher executable missing: %v", err)
	}
	agentData, err := os.ReadFile(p.LaunchAgentPath)
	if err != nil {
		t.Fatalf("LaunchAgent missing: %v", err)
	}
	if !strings.Contains(string(agentData), p.BinPath) || !strings.Contains(string(agentData), p.ConfigPath) {
		t.Fatalf("LaunchAgent missing paths:\n%s", agentData)
	}

	// A second install must preserve an existing config.
	cfg, err := config.Load(p.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Proxy.Port = 7999
	if err := config.Save(p.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}
	if err := Install(context.Background(), opts); err != nil {
		t.Fatalf("second Install: %v", err)
	}
	reloaded, err := config.Load(p.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Proxy.Port != 7999 {
		t.Fatalf("config overwritten: port=%d", reloaded.Proxy.Port)
	}

	opts.Purge = true
	if err := Uninstall(context.Background(), opts); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	for _, target := range []string{p.LauncherApp, p.BinPath, p.LaunchAgentPath, p.DataDir, p.LogsDir} {
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Errorf("%s still exists (err=%v)", target, err)
		}
	}
}

func TestInstallDryRun(t *testing.T) {
	p := paths.FromHome(t.TempDir())
	err := Install(context.Background(), Options{Paths: p, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.ConfigPath); !os.IsNotExist(err) {
		t.Fatalf("dry-run wrote config: %v", err)
	}
	if _, err := os.Stat(p.LauncherApp); !os.IsNotExist(err) {
		t.Fatalf("dry-run created app: %v", err)
	}
}

func TestSafeRemoveAllRejectsOutsideHome(t *testing.T) {
	home := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := safeRemoveAll(home, outside); err == nil {
		t.Fatal("expected refusal outside home")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside path was removed: %v", err)
	}
}

func TestXmlEscape(t *testing.T) {
	if got := xmlEscape(`a&b<c>"d"`); got != `a&amp;b&lt;c&gt;&#34;d&#34;` {
		t.Fatalf("got %q", got)
	}
}
