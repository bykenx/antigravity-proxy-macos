package client

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func fakeHealthServer(t *testing.T, response string) (string, func()) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "d.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4096)
		_, _ = conn.Read(buf)
		_, _ = fmt.Fprintln(conn, response)
	}()
	return socket, func() {
		_ = listener.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	}
}

func TestQueryStatus(t *testing.T) {
	response := `{"ok":true,"status":{"pid":42,"listen":"127.0.0.1:17890","stats":{"total":1,"proxied":1}}}`
	socket, closeServer := fakeHealthServer(t, response)
	defer closeServer()
	status, err := Query(context.Background(), socket, "status")
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || status.PID != 42 || status.Listen != "127.0.0.1:17890" {
		t.Fatalf("status = %+v", status)
	}
	if status.Stats.Total != 1 || status.Stats.Proxied != 1 {
		t.Fatalf("stats = %+v", status.Stats)
	}
}

func TestQueryError(t *testing.T) {
	socket, closeServer := fakeHealthServer(t, `{"ok":false,"error":"nope"}`)
	defer closeServer()
	if _, err := Query(context.Background(), socket, "status"); err == nil {
		t.Fatal("expected error")
	}
}

func TestPingMissingSocket(t *testing.T) {
	if Ping(context.Background(), filepath.Join(t.TempDir(), "missing.sock")) {
		t.Fatal("expected ping to fail")
	}
}

func TestStop(t *testing.T) {
	socket, closeServer := fakeHealthServer(t, `{"ok":true}`)
	defer closeServer()
	if err := Stop(context.Background(), socket); err != nil {
		t.Fatal(err)
	}
}

func TestQueryParsesStats(t *testing.T) {
	response := `{"ok":true,"status":{"stats":{"total":2,"proxied":1,"recent":[{"target":"example.com:443","route":"proxy"}]}}}`
	socket, closeServer := fakeHealthServer(t, response)
	defer closeServer()
	status, err := Query(context.Background(), socket, "status")
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Stats.Recent) != 1 || status.Stats.Recent[0].Target != "example.com:443" {
		t.Fatalf("recent = %+v", status.Stats.Recent)
	}
}
