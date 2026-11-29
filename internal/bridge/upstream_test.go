package bridge

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/config"
)

func startFakeProxy(t *testing.T, handler func(net.Conn)) (string, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				handler(conn)
			}()
		}
	}()
	return listener.Addr().String(), func() {
		_ = listener.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

func echoLoop(conn net.Conn) {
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
}

func proxyConfig(addr, typ, user, pass string) config.ProxyConfig {
	host, portStr, _ := net.SplitHostPort(addr)
	port := 0
	_, _ = fmt.Sscanf(portStr, "%d", &port)
	return config.ProxyConfig{Host: host, Port: port, Type: typ, Username: user, Password: pass}
}

func readHeaders(br *bufio.Reader) (string, error) {
	var b strings.Builder
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return b.String(), err
		}
		b.WriteString(line)
		if line == "\r\n" || line == "\n" {
			return b.String(), nil
		}
	}
}

func TestHTTPUpstreamConnectAndAuth(t *testing.T) {
	authCh := make(chan string, 1)
	addr, closeServer := startFakeProxy(t, func(conn net.Conn) {
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		br := bufio.NewReader(conn)
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		headers, err := readHeaders(br)
		if err != nil {
			return
		}
		if !strings.HasPrefix(line, "CONNECT example.test:443 ") {
			return
		}
		for _, h := range strings.Split(headers, "\r\n") {
			if strings.HasPrefix(strings.ToLower(h), "proxy-authorization:") {
				authCh <- strings.TrimSpace(h)
			}
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		echoLoop(conn)
	})
	defer closeServer()

	up := NewUpstream(proxyConfig(addr, "http", "user", "pass"), 2*time.Second, 2*time.Second)
	conn, err := up.Connect(context.Background(), "example.test", 443)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	select {
	case auth := <-authCh:
		if !strings.Contains(auth, "Basic ") {
			t.Fatalf("unexpected auth header %q", auth)
		}
	case <-time.After(time.Second):
		t.Fatal("no Proxy-Authorization header")
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("echo = %q", buf)
	}
}

func TestHTTPUpstreamAuthFailure(t *testing.T) {
	addr, closeServer := startFakeProxy(t, func(conn net.Conn) {
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		br := bufio.NewReader(conn)
		_, _ = br.ReadString('\n')
		_, _ = readHeaders(br)
		_, _ = io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\n\r\n")
	})
	defer closeServer()
	up := NewUpstream(proxyConfig(addr, "http", "", ""), 2*time.Second, time.Second)
	if _, err := up.Connect(context.Background(), "example.test", 443); !errors.Is(err, ErrProxyAuth) {
		t.Fatalf("err = %v, want ErrProxyAuth", err)
	}
}

func TestSOCKS5UpstreamNoAuth(t *testing.T) {
	addr, closeServer := startFakeProxy(t, func(conn net.Conn) {
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		handshake := make([]byte, 2)
		if _, err := io.ReadFull(conn, handshake); err != nil {
			return
		}
		methods := make([]byte, int(handshake[1]))
		if _, err := io.ReadFull(conn, methods); err != nil {
			return
		}
		_, _ = conn.Write([]byte{0x05, 0x00})
		request := make([]byte, 4)
		if _, err := io.ReadFull(conn, request); err != nil {
			return
		}
		// domain + port
		length := make([]byte, 1)
		if _, err := io.ReadFull(conn, length); err != nil {
			return
		}
		domain := make([]byte, int(length[0]))
		if _, err := io.ReadFull(conn, domain); err != nil {
			return
		}
		if string(domain) != "example.test" {
			return
		}
		port := make([]byte, 2)
		if _, err := io.ReadFull(conn, port); err != nil {
			return
		}
		_, _ = conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		echoLoop(conn)
	})
	defer closeServer()
	up := NewUpstream(proxyConfig(addr, "socks5", "", ""), 2*time.Second, 2*time.Second)
	conn, err := up.Connect(context.Background(), "example.test", 443)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("hi"))
	buf := make([]byte, 2)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "hi" {
		t.Fatalf("echo = %q", buf)
	}
}

func TestSOCKS5UpstreamAuth(t *testing.T) {
	addr, closeServer := startFakeProxy(t, func(conn net.Conn) {
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		header := make([]byte, 2)
		if _, err := io.ReadFull(conn, header); err != nil {
			return
		}
		methods := make([]byte, int(header[1]))
		if _, err := io.ReadFull(conn, methods); err != nil {
			return
		}
		_, _ = conn.Write([]byte{0x05, 0x02})
		auth := make([]byte, 2)
		if _, err := io.ReadFull(conn, auth); err != nil {
			return
		}
		user := make([]byte, int(auth[1]))
		if _, err := io.ReadFull(conn, user); err != nil {
			return
		}
		plen := make([]byte, 1)
		if _, err := io.ReadFull(conn, plen); err != nil {
			return
		}
		pass := make([]byte, int(plen[0]))
		if _, err := io.ReadFull(conn, pass); err != nil {
			return
		}
		if string(user) != "u" || string(pass) != "p" {
			_, _ = conn.Write([]byte{0x01, 0x01})
			return
		}
		_, _ = conn.Write([]byte{0x01, 0x00})
		// request
		req := make([]byte, 4)
		if _, err := io.ReadFull(conn, req); err != nil {
			return
		}
		length := make([]byte, 1)
		if _, err := io.ReadFull(conn, length); err != nil {
			return
		}
		_, _ = io.ReadFull(conn, make([]byte, int(length[0])))
		_, _ = io.ReadFull(conn, make([]byte, 2))
		_, _ = conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		echoLoop(conn)
	})
	defer closeServer()
	up := NewUpstream(proxyConfig(addr, "socks5", "u", "p"), 2*time.Second, 2*time.Second)
	conn, err := up.Connect(context.Background(), "example.test", 443)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("ok"))
	buf := make([]byte, 2)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ok" {
		t.Fatalf("echo = %q", buf)
	}
}

func TestAutoUpstreamResolvesSOCKS5(t *testing.T) {
	addr, closeServer := startFakeProxy(t, func(conn net.Conn) {
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		header := make([]byte, 2)
		if _, err := io.ReadFull(conn, header); err != nil {
			return
		}
		_, _ = io.ReadFull(conn, make([]byte, int(header[1])))
		_, _ = conn.Write([]byte{0x05, 0x00})
		req := make([]byte, 4)
		if _, err := io.ReadFull(conn, req); err != nil {
			return
		}
		length := make([]byte, 1)
		_, _ = io.ReadFull(conn, length)
		_, _ = io.ReadFull(conn, make([]byte, int(length[0])))
		_, _ = io.ReadFull(conn, make([]byte, 2))
		_, _ = conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		echoLoop(conn)
	})
	defer closeServer()
	up := NewUpstream(proxyConfig(addr, "auto", "", ""), 2*time.Second, 2*time.Second)
	conn, err := up.Connect(context.Background(), "example.test", 443)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if !strings.Contains(up.Name(), "socks5") {
		t.Fatalf("resolved = %s", up.Name())
	}
}

func TestProbeUpstreamWithTarget(t *testing.T) {
	addr, closeServer := startFakeProxy(t, func(conn net.Conn) {
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		br := bufio.NewReader(conn)
		_, _ = br.ReadString('\n')
		_, _ = readHeaders(br)
		_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		_, _ = io.Copy(io.Discard, br)
	})
	defer closeServer()
	cfg := proxyConfig(addr, "http", "", "")
	name, err := ProbeUpstream(context.Background(), cfg, time.Second, time.Second, "example.test:443")
	if err != nil {
		t.Fatal(err)
	}
	if name != "http" {
		t.Fatalf("name = %s", name)
	}
}
