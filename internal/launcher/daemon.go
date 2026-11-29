package launcher

import (
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/client"
	"github.com/bykenx/antigravity-proxy-macos/internal/config"
	"github.com/bykenx/antigravity-proxy-macos/internal/paths"
)

// DaemonManager makes sure the bridge is running and returns its local port.
type DaemonManager interface {
	Ensure(ctx context.Context, cfg *config.Config, configPath string) (int, error)
}

// RealDaemonManager starts/kickstarts the installed LaunchAgent or a detached
// `aqp daemon` process.
type RealDaemonManager struct {
	Paths      paths.Paths
	Runner     Runner
	Executable string
}

// Ensure implements DaemonManager.
func (m RealDaemonManager) Ensure(ctx context.Context, cfg *config.Config, configPath string) (int, error) {
	if !cfg.Bridge.Enabled {
		return 0, nil
	}
	if status, err := client.Query(ctx, m.Paths.SocketPath, "status"); err == nil && status != nil {
		if status.ConfigHash == cfg.Hash() {
			if port := listenPort(status.Listen); port > 0 {
				return port, nil
			}
		}
		// Config changed: restart the daemon, then fall through.
		m.kickstart(ctx)
		if port, err := m.waitForDaemon(ctx, 5*time.Second); err == nil {
			return port, nil
		}
		_ = client.Stop(ctx, m.Paths.SocketPath)
		time.Sleep(300 * time.Millisecond)
	}

	m.kickstart(ctx)
	if port, err := m.waitForDaemon(ctx, 5*time.Second); err == nil {
		return port, nil
	}

	exe := m.Executable
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			return 0, fmt.Errorf("resolve own executable: %w", err)
		}
	}
	if err := m.Runner.StartDetached(ctx, exe,
		[]string{"daemon", "--config", configPath},
		os.Environ(),
		m.Paths.BridgeLogPath,
		m.Paths.BridgeLogPath,
	); err != nil {
		return 0, fmt.Errorf("start bridge daemon: %w", err)
	}
	return m.waitForDaemon(ctx, 10*time.Second)
}

func (m RealDaemonManager) kickstart(ctx context.Context) {
	uid := strconv.Itoa(os.Getuid())
	_, _, _ = m.Runner.Run(ctx, "/bin/launchctl", "kickstart", "-k", "gui/"+uid+"/"+paths.LaunchAgentLabel)
}

func (m RealDaemonManager) waitForDaemon(ctx context.Context, timeout time.Duration) (int, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		if status, err := client.Query(ctx, m.Paths.SocketPath, "status"); err == nil && status != nil {
			if port := listenPort(status.Listen); port > 0 {
				return port, nil
			}
			lastErr = fmt.Errorf("daemon is running but has no listen port")
		} else if err != nil {
			lastErr = err
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("timeout waiting for bridge daemon")
	}
	return 0, lastErr
}

func listenPort(addr string) int {
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return 0
	}
	return port
}
