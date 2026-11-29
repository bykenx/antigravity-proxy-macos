package bridge

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/config"
	"github.com/bykenx/antigravity-proxy-macos/internal/paths"
)

type fakeUpstream struct {
	called     int32
	targetAddr string
}

func (f *fakeUpstream) Name() string { return "fake" }

func (f *fakeUpstream) Connect(ctx context.Context, host string, port int) (net.Conn, error) {
	atomic.AddInt32(&f.called, 1)
	if f.targetAddr != "" {
		return net.Dial("tcp", f.targetAddr)
	}
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		buf := make([]byte, 4096)
		for {
			n, err := server.Read(buf)
			if n > 0 {
				if _, werr := server.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return client, nil
}

func baseTestConfig() *config.Config {
	cfg := config.Default()
	cfg.Bridge.Listen = "127.0.0.1:0"
	cfg.Bridge.DialTimeoutMS = 2000
	cfg.Bridge.HandshakeTimeoutMS = 2000
	cfg.Bridge.IdleTimeoutMS = 2000
	cfg.ProxyRules.AllowedPorts = []int{80, 443}
	cfg.ProxyRules.UseDefaultPrivate = false
	cfg.ProxyRules.BypassCIDRs = nil
	cfg.ProxyRules.BypassDomains = nil
	return cfg
}

func startTestServer(t *testing.T, cfg *config.Config, up Upstream) (*Server, paths.Paths) {
	t.Helper()
	p := paths.FromHome(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	server, err := New(cfg, Options{Paths: p, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	server.upstream = up
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = server.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutdownCancel()
		_ = server.Shutdown(shutdownCtx)
	})
	waitForDial(t, server.Addr())
	return server, p
}

func waitForDial(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not start at %s: %v", addr, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func dialBridge(t *testing.T, server *Server) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", server.Addr(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func readLine(t *testing.T, br *bufio.Reader) string {
	t.Helper()
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return line
}

func readResponseHeaders(t *testing.T, br *bufio.Reader) string {
	t.Helper()
	var b strings.Builder
	for {
		line := readLine(t, br)
		b.WriteString(line)
		if line == "\r\n" || line == "\n" {
			return b.String()
		}
	}
}

func echoThroughTunnel(t *testing.T, conn net.Conn, br *bufio.Reader) {
	t.Helper()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(br, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("echo = %q", buf)
	}
}

func TestHTTPConnectTunnel(t *testing.T) {
	up := &fakeUpstream{}
	server, _ := startTestServer(t, baseTestConfig(), up)
	conn := dialBridge(t, server)
	br := bufio.NewReader(conn)

	fmt.Fprint(conn, "CONNECT example.test:443 HTTP/1.1\r\nHost: example.test:443\r\n\r\n")
	status := readLine(t, br)
	if !strings.Contains(status, "200") {
		t.Fatalf("status = %q", status)
	}
	_ = readResponseHeaders(t, br)
	echoThroughTunnel(t, conn, br)

	if got := atomic.LoadInt32(&up.called); got != 1 {
		t.Fatalf("upstream calls = %d", got)
	}
	st := server.Status()
	if st.Stats.Total != 1 || st.Stats.Proxied != 1 {
		t.Fatalf("stats = %+v", st.Stats)
	}
}

func TestHTTPConnectDirectLoopback(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				buf := make([]byte, 4096)
				for {
					n, err := conn.Read(buf)
					if n > 0 {
						if _, werr := conn.Write(buf[:n]); werr != nil {
							return
						}
					}
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	up := &fakeUpstream{}
	server, _ := startTestServer(t, baseTestConfig(), up)
	conn := dialBridge(t, server)
	br := bufio.NewReader(conn)
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", listener.Addr().String(), listener.Addr().String())
	status := readLine(t, br)
	if !strings.Contains(status, "200") {
		t.Fatalf("status = %q", status)
	}
	_ = readResponseHeaders(t, br)
	echoThroughTunnel(t, conn, br)
	if got := atomic.LoadInt32(&up.called); got != 0 {
		t.Fatalf("loopback incorrectly used upstream %d times", got)
	}
}

func TestHTTPConnectBlocked(t *testing.T) {
	cfg := baseTestConfig()
	cfg.ProxyRules.AllowedPorts = []int{80}
	cfg.ProxyRules.DisallowedAction = "block"
	up := &fakeUpstream{}
	server, _ := startTestServer(t, cfg, up)
	conn := dialBridge(t, server)
	br := bufio.NewReader(conn)
	fmt.Fprint(conn, "CONNECT example.test:443 HTTP/1.1\r\nHost: example.test:443\r\n\r\n")
	status := readLine(t, br)
	if !strings.Contains(status, "403") {
		t.Fatalf("status = %q, want 403", status)
	}
	if got := atomic.LoadInt32(&up.called); got != 0 {
		t.Fatalf("blocked target used upstream %d times", got)
	}
}

func TestSOCKS5ConnectTunnel(t *testing.T) {
	up := &fakeUpstream{}
	server, _ := startTestServer(t, baseTestConfig(), up)
	conn := dialBridge(t, server)
	br := bufio.NewReader(conn)

	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(br, reply); err != nil {
		t.Fatal(err)
	}
	if reply[0] != 5 || reply[1] != 0 {
		t.Fatalf("greeting reply = %v", reply)
	}
	target := "example.test"
	request := []byte{0x05, 0x01, 0x00, 0x03, byte(len(target))}
	request = append(request, []byte(target)...)
	request = append(request, 0x01, 0xbb)
	if _, err := conn.Write(request); err != nil {
		t.Fatal(err)
	}
	connectReply := make([]byte, 10)
	if _, err := io.ReadFull(br, connectReply); err != nil {
		t.Fatal(err)
	}
	if connectReply[1] != 0 {
		t.Fatalf("connect reply = %v", connectReply)
	}
	echoThroughTunnel(t, conn, br)
	if got := atomic.LoadInt32(&up.called); got != 1 {
		t.Fatalf("upstream calls = %d", got)
	}
}

func TestSOCKS5UDPAssociateUnsupported(t *testing.T) {
	up := &fakeUpstream{}
	server, _ := startTestServer(t, baseTestConfig(), up)
	conn := dialBridge(t, server)
	br := bufio.NewReader(conn)
	_, _ = conn.Write([]byte{0x05, 0x01, 0x00})
	_, _ = io.ReadFull(br, make([]byte, 2))
	_, _ = conn.Write([]byte{0x05, 0x03, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
	reply := make([]byte, 10)
	if _, err := io.ReadFull(br, reply); err != nil {
		t.Fatal(err)
	}
	if reply[1] != 0x07 {
		t.Fatalf("UDP reply code = %d, want 7", reply[1])
	}
}

func TestHTTPPlainForwarding(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hello" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer target.Close()
	up := &fakeUpstream{targetAddr: target.Listener.Addr().String()}
	server, _ := startTestServer(t, baseTestConfig(), up)

	conn := dialBridge(t, server)
	fmt.Fprint(conn, "GET http://example.test/hello HTTP/1.1\r\nHost: example.test\r\nConnection: close\r\n\r\n")
	req, _ := http.NewRequest(http.MethodGet, "http://example.test/hello", nil)
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "ok" {
		t.Fatalf("status=%d body=%q", resp.StatusCode, body)
	}
	if got := atomic.LoadInt32(&up.called); got != 1 {
		t.Fatalf("upstream calls = %d", got)
	}
}

func TestHealthSocket(t *testing.T) {
	up := &fakeUpstream{}
	server, p := startTestServer(t, baseTestConfig(), up)
	conn, err := net.Dial("unix", p.SocketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := fmt.Fprintln(conn, `{"cmd":"status"}`); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		OK     bool    `json:"ok"`
		Status *Status `json:"status"`
	}
	if err := json.Unmarshal([]byte(line), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Status == nil {
		t.Fatalf("response = %s", line)
	}
	if resp.Status.Listen != server.Addr() {
		t.Fatalf("listen = %q, want %q", resp.Status.Listen, server.Addr())
	}
}
