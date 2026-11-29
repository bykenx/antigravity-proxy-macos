package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/client"
	"github.com/bykenx/antigravity-proxy-macos/internal/config"
	"github.com/bykenx/antigravity-proxy-macos/internal/paths"
)

func TestStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	state := State{PID: 123, Version: "test", Socket: "/tmp/x.sock", Listen: "127.0.0.1:17890"}
	if err := WriteState(path, state); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %04o", info.Mode().Perm())
	}
	got, err := ReadState(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.PID != 123 || got.Listen != "127.0.0.1:17890" || got.Socket != "/tmp/x.sock" {
		t.Fatalf("state = %+v", got)
	}
	RemoveState(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("state not removed: %v", err)
	}
}

func TestRunAndStop(t *testing.T) {
	p := paths.FromHome(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Bridge.Listen = "127.0.0.1:0"
	cfg.Proxy.Host = "127.0.0.1"
	cfg.Proxy.Port = 1
	cfg.Proxy.Type = "http"
	if err := config.Save(p.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, p, p.ConfigPath) }()

	var statusListen string
	deadline := time.Now().Add(3 * time.Second)
	for {
		if status, err := client.Query(context.Background(), p.SocketPath, "status"); err == nil && status != nil {
			statusListen = status.Listen
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("daemon did not become ready")
		}
		time.Sleep(25 * time.Millisecond)
	}
	if statusListen == "" {
		cancel()
		t.Fatal("empty listen address")
	}
	if state, err := ReadState(p.StatePath); err != nil {
		cancel()
		t.Fatalf("state missing: %v", err)
	} else if state.PID != os.Getpid() {
		cancel()
		t.Fatalf("state pid = %d", state.PID)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("daemon did not stop")
	}
	if _, err := os.Stat(p.StatePath); !os.IsNotExist(err) {
		t.Fatalf("state not removed after stop: %v", err)
	}
}

func TestRunStaysAliveOnBadConfigUntilCancelled(t *testing.T) {
	p := paths.FromHome(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.ConfigPath, []byte(`{"proxy":{"port":0}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, p, p.ConfigPath) }()
	// It should not exit immediately on a bad config.
	select {
	case err := <-done:
		t.Fatalf("daemon exited on bad config: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("daemon did not stop")
	}
}
