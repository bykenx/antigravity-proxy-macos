// Package client talks to the bridge daemon's Unix health socket.
package client

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/bridge"
)

type request struct {
	Cmd string `json:"cmd"`
}

type response struct {
	OK     bool           `json:"ok"`
	Error  string         `json:"error,omitempty"`
	Status *bridge.Status `json:"status,omitempty"`
}

// Query sends one command to the daemon.
func Query(ctx context.Context, socket, cmd string) (*bridge.Status, error) {
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	deadline := time.Now().Add(3 * time.Second)
	_ = conn.SetDeadline(deadline)
	data, _ := json.Marshal(request{Cmd: cmd})
	data = append(data, '\n')
	if _, err := conn.Write(data); err != nil {
		return nil, err
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return nil, err
	}
	var resp response
	if err := json.Unmarshal([]byte(line), &resp); err != nil {
		return nil, fmt.Errorf("invalid daemon response: %w", err)
	}
	if !resp.OK {
		if resp.Error == "" {
			resp.Error = "daemon returned an error"
		}
		return resp.Status, fmt.Errorf("%s", resp.Error)
	}
	return resp.Status, nil
}

// Ping reports whether the daemon answers.
func Ping(ctx context.Context, socket string) bool {
	_, err := Query(ctx, socket, "status")
	return err == nil
}

// Stop asks the daemon to exit gracefully.
func Stop(ctx context.Context, socket string) error {
	_, err := Query(ctx, socket, "stop")
	return err
}
