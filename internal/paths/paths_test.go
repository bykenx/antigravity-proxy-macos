package paths

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFromHome(t *testing.T) {
	home := t.TempDir()
	p := FromHome(home)
	for _, path := range []string{p.DataDir, p.LogsDir, p.ConfigPath, p.StatePath, p.LauncherApp, p.LaunchAgentPath, p.BinPath} {
		if !strings.HasPrefix(path, home) {
			t.Errorf("%s is not under home %s", path, home)
		}
	}
	if len(p.SocketPath) >= 104 {
		t.Fatalf("socket path too long for sun_path: %d %q", len(p.SocketPath), p.SocketPath)
	}
	if filepath.Base(p.SocketPath) == "daemon.sock" {
		t.Fatalf("socket should use the short temp path, got %s", p.SocketPath)
	}
}

func TestEnsureCreatesDirectories(t *testing.T) {
	p := FromHome(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{p.DataDir, p.LogsDir, filepath.Dir(p.LauncherApp), filepath.Dir(p.LaunchAgentPath), filepath.Dir(p.BinPath)} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("missing %s: %v", dir, err)
		}
		if !info.IsDir() {
			t.Fatalf("%s is not a directory", dir)
		}
	}
}
