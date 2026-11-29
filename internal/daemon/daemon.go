// Package daemon runs the long-lived loopback bridge and records its state.
package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/bridge"
	"github.com/bykenx/antigravity-proxy-macos/internal/config"
	"github.com/bykenx/antigravity-proxy-macos/internal/logging"
	"github.com/bykenx/antigravity-proxy-macos/internal/paths"
	"github.com/bykenx/antigravity-proxy-macos/internal/version"
)

// State is persisted next to the config so that `aqp status` can report the
// last known daemon state even when the socket is gone.
type State struct {
	PID        int       `json:"pid"`
	Version    string    `json:"version"`
	StartedAt  time.Time `json:"started_at,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
	Listen     string    `json:"listen,omitempty"`
	Socket     string    `json:"socket"`
	Upstream   string    `json:"upstream,omitempty"`
	ConfigPath string    `json:"config_path,omitempty"`
	ConfigHash string    `json:"config_hash,omitempty"`
	LastError  string    `json:"last_error,omitempty"`
}

// WriteState writes state.json atomically with 0600 permissions.
func WriteState(path string, state State) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	state.UpdatedAt = time.Now()
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".state-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// ReadState reads state.json.
func ReadState(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

// RemoveState removes state.json, ignoring missing files.
func RemoveState(path string) {
	_ = os.Remove(path)
}

// Run is the daemon main loop. It reloads on SIGHUP and exits on SIGTERM.
func Run(ctx context.Context, p paths.Paths, configPath string) error {
	if configPath == "" {
		configPath = p.ConfigPath
	}
	logger, err := logging.Open(p.BridgeLogPath, "info", 5, 3)
	if err != nil {
		return fmt.Errorf("open bridge log: %w", err)
	}
	defer logger.Close()
	connLog, err := logging.OpenJSONL(p.ConnLogPath, 5, 3)
	if err != nil {
		return fmt.Errorf("open connection log: %w", err)
	}
	defer connLog.Close()

	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)

	baseState := State{
		PID:        os.Getpid(),
		Version:    version.String(),
		Socket:     p.SocketPath,
		ConfigPath: configPath,
	}

	for {
		cfg, err := config.Load(configPath)
		if err != nil {
			baseState.LastError = err.Error()
			baseState.Listen = ""
			baseState.Upstream = ""
			_ = WriteState(p.StatePath, baseState)
			logger.Errorf("load config: %v", err)
			if !waitRetry(ctx, hup, 10*time.Second) {
				RemoveState(p.StatePath)
				return nil
			}
			continue
		}
		logger.SetLevel(cfg.Logging.Level)

		srv, err := bridge.New(cfg, bridge.Options{
			Paths:      p,
			Version:    version.String(),
			Logger:     logger,
			ConnLogger: connLog,
		})
		if err != nil {
			baseState.LastError = err.Error()
			baseState.Listen = ""
			baseState.Upstream = ""
			_ = WriteState(p.StatePath, baseState)
			logger.Errorf("start bridge: %v", err)
			if !waitRetry(ctx, hup, 5*time.Second) {
				RemoveState(p.StatePath)
				return nil
			}
			continue
		}

		state := baseState
		state.StartedAt = time.Now()
		state.Listen = srv.Addr()
		state.Upstream = srv.Status().Upstream
		state.ConfigHash = cfg.Hash()
		state.LastError = ""
		_ = WriteState(p.StatePath, state)

		errCh := make(chan error, 1)
		go func() {
			errCh <- srv.Serve(ctx)
		}()

		select {
		case <-ctx.Done():
			shutdownServer(srv)
			RemoveState(p.StatePath)
			return nil
		case <-hup:
			logger.Infof("SIGHUP received, reloading")
			shutdownServer(srv)
			continue
		case err := <-errCh:
			shutdownServer(srv)
			if err == nil {
				// Stopped through the health socket.
				RemoveState(p.StatePath)
				return nil
			}
			baseState.LastError = err.Error()
			baseState.Listen = ""
			baseState.Upstream = ""
			_ = WriteState(p.StatePath, baseState)
			logger.Errorf("bridge stopped: %v", err)
			if !waitRetry(ctx, hup, 3*time.Second) {
				RemoveState(p.StatePath)
				return nil
			}
		}
	}
}

func shutdownServer(srv *bridge.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func waitRetry(ctx context.Context, hup <-chan os.Signal, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-hup:
		return true
	case <-timer.C:
		return true
	}
}
