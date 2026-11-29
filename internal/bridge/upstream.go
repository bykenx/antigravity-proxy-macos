package bridge

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/config"
)

var (
	// ErrBlocked is returned when routing policy rejects a target.
	ErrBlocked = errors.New("blocked by proxy policy")
	// ErrProxyAuth is returned when the upstream proxy rejects credentials.
	ErrProxyAuth = errors.New("upstream proxy authentication failed")
)

// Upstream is an upstream proxy client.
type Upstream interface {
	Name() string
	Connect(ctx context.Context, host string, port int) (net.Conn, error)
}

type prober interface {
	Probe(ctx context.Context, target string) error
}

// NewUpstream creates an upstream client for the configured proxy type.
func NewUpstream(cfg config.ProxyConfig, dialTimeout, handshakeTimeout time.Duration) Upstream {
	httpUp := &httpUpstream{
		addr:             cfg.Endpoint(),
		user:             cfg.Username,
		pass:             cfg.Password,
		useTLS:           strings.EqualFold(cfg.Type, "https"),
		dialTimeout:      dialTimeout,
		handshakeTimeout: handshakeTimeout,
	}
	socksUp := &socks5Upstream{
		addr:             cfg.Endpoint(),
		user:             cfg.Username,
		pass:             cfg.Password,
		dialTimeout:      dialTimeout,
		handshakeTimeout: handshakeTimeout,
	}
	if strings.EqualFold(cfg.Type, "auto") {
		return &autoUpstream{http: httpUp, socks: socksUp}
	}
	if strings.EqualFold(cfg.Type, "socks5") {
		return socksUp
	}
	return httpUp
}

// ProbeUpstream validates the proxy configuration. When target is non-empty,
// it performs a real CONNECT through the proxy; otherwise it only validates the
// protocol handshake (or TCP reachability for plain HTTP).
func ProbeUpstream(ctx context.Context, cfg config.ProxyConfig, dialTimeout, handshakeTimeout time.Duration, target string) (string, error) {
	up := NewUpstream(cfg, dialTimeout, handshakeTimeout)
	if p, ok := up.(prober); ok {
		if err := p.Probe(ctx, target); err != nil {
			return up.Name(), err
		}
		return up.Name(), nil
	}
	if target != "" {
		host, port, err := splitTarget(target, 443)
		if err != nil {
			return up.Name(), err
		}
		conn, err := up.Connect(ctx, host, port)
		if err != nil {
			return up.Name(), err
		}
		_ = conn.Close()
	}
	return up.Name(), nil
}

// ---------------------------------------------------------------- HTTP proxy

type httpUpstream struct {
	addr             string
	user             string
	pass             string
	useTLS           bool
	dialTimeout      time.Duration
	handshakeTimeout time.Duration
}

func (u *httpUpstream) Name() string {
	if u.useTLS {
		return "https"
	}
	return "http"
}

func (u *httpUpstream) dialProxy(ctx context.Context) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: u.dialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", u.addr)
	if err != nil {
		return nil, fmt.Errorf("dial proxy %s: %w", u.addr, err)
	}
	if !u.useTLS {
		return conn, nil
	}
	host, _, _ := net.SplitHostPort(u.addr)
	tlsConn := tls.Client(conn, &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	})
	hctx, cancel := context.WithTimeout(ctx, u.handshakeTimeout)
	defer cancel()
	if err := tlsConn.HandshakeContext(hctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("TLS handshake with proxy %s: %w", u.addr, err)
	}
	return tlsConn, nil
}

func (u *httpUpstream) Connect(ctx context.Context, host string, port int) (net.Conn, error) {
	conn, err := u.dialProxy(ctx)
	if err != nil {
		return nil, err
	}
	if err := conn.SetDeadline(deadlineFrom(ctx, u.handshakeTimeout)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	target := net.JoinHostPort(host, strconv.Itoa(port))
	var req strings.Builder
	fmt.Fprintf(&req, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", target, target)
	if u.user != "" {
		auth := base64.StdEncoding.EncodeToString([]byte(u.user + ":" + u.pass))
		fmt.Fprintf(&req, "Proxy-Authorization: Basic %s\r\n", auth)
	}
	req.WriteString("Proxy-Connection: Keep-Alive\r\n\r\n")
	if _, err := io.WriteString(conn, req.String()); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write CONNECT to proxy: %w", err)
	}
	br := bufio.NewReader(conn)
	status, err := readCONNECTResponse(br)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if status == 407 {
		_ = conn.Close()
		return nil, ErrProxyAuth
	}
	if status < 200 || status > 299 {
		_ = conn.Close()
		return nil, fmt.Errorf("proxy CONNECT %s returned HTTP %d", target, status)
	}
	_ = conn.SetDeadline(time.Time{})
	return &bufferedConn{Conn: conn, reader: br}, nil
}

func (u *httpUpstream) Probe(ctx context.Context, target string) error {
	if target != "" {
		host, port, err := splitTarget(target, 443)
		if err != nil {
			return err
		}
		conn, err := u.Connect(ctx, host, port)
		if err != nil {
			return err
		}
		return conn.Close()
	}
	conn, err := u.dialProxy(ctx)
	if err != nil {
		return err
	}
	return conn.Close()
}

func readCONNECTResponse(br *bufio.Reader) (int, error) {
	line, err := readLimitedLine(br, 8192)
	if err != nil {
		return 0, fmt.Errorf("read proxy response: %w", err)
	}
	fields := strings.Fields(line)
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") {
		return 0, fmt.Errorf("invalid proxy response %q", line)
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, fmt.Errorf("invalid proxy status %q", fields[1])
	}
	total := len(line)
	for {
		header, err := readLimitedLine(br, 8192)
		if err != nil {
			return 0, fmt.Errorf("read proxy headers: %w", err)
		}
		total += len(header)
		if total > 64*1024 {
			return 0, fmt.Errorf("proxy response headers too large")
		}
		if header == "\r\n" || header == "\n" || header == "" {
			break
		}
	}
	return status, nil
}

func readLimitedLine(br *bufio.Reader, max int) (string, error) {
	var buf strings.Builder
	for {
		chunk, err := br.ReadString('\n')
		buf.WriteString(chunk)
		if buf.Len() > max {
			return "", fmt.Errorf("line exceeds %d bytes", max)
		}
		if err != nil {
			return "", err
		}
		if strings.HasSuffix(buf.String(), "\n") {
			return buf.String(), nil
		}
	}
}

// -------------------------------------------------------------- SOCKS5 proxy

type socks5Upstream struct {
	addr             string
	user             string
	pass             string
	dialTimeout      time.Duration
	handshakeTimeout time.Duration
}

func (u *socks5Upstream) Name() string { return "socks5" }

func (u *socks5Upstream) Connect(ctx context.Context, host string, port int) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: u.dialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", u.addr)
	if err != nil {
		return nil, fmt.Errorf("dial SOCKS5 proxy %s: %w", u.addr, err)
	}
	if err := conn.SetDeadline(deadlineFrom(ctx, u.handshakeTimeout)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := socks5Handshake(conn, u.user, u.pass, host, port); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func (u *socks5Upstream) Probe(ctx context.Context, target string) error {
	if target != "" {
		host, port, err := splitTarget(target, 443)
		if err != nil {
			return err
		}
		conn, err := u.Connect(ctx, host, port)
		if err != nil {
			return err
		}
		return conn.Close()
	}
	dialer := &net.Dialer{Timeout: u.dialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", u.addr)
	if err != nil {
		return fmt.Errorf("dial SOCKS5 proxy %s: %w", u.addr, err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadlineFrom(ctx, u.handshakeTimeout)); err != nil {
		return err
	}
	return socks5Greeting(conn, u.user, u.pass)
}

func socks5Greeting(conn net.Conn, user, pass string) error {
	methods := []byte{0x00}
	if user != "" {
		methods = append(methods, 0x02)
	}
	msg := []byte{0x05, byte(len(methods))}
	msg = append(msg, methods...)
	if _, err := conn.Write(msg); err != nil {
		return fmt.Errorf("SOCKS5 greeting: %w", err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return fmt.Errorf("SOCKS5 greeting reply: %w", err)
	}
	if reply[0] != 0x05 {
		return fmt.Errorf("not a SOCKS5 proxy (version %d)", reply[0])
	}
	switch reply[1] {
	case 0x00:
		return nil
	case 0x02:
		if user == "" {
			return ErrProxyAuth
		}
		return socks5Auth(conn, user, pass)
	case 0xFF:
		return ErrProxyAuth
	default:
		return fmt.Errorf("SOCKS5 proxy selected unsupported auth method %d", reply[1])
	}
}

func socks5Auth(conn net.Conn, user, pass string) error {
	if len(user) > 255 || len(pass) > 255 {
		return fmt.Errorf("SOCKS5 username/password too long")
	}
	msg := []byte{0x01, byte(len(user))}
	msg = append(msg, []byte(user)...)
	msg = append(msg, byte(len(pass)))
	msg = append(msg, []byte(pass)...)
	if _, err := conn.Write(msg); err != nil {
		return fmt.Errorf("SOCKS5 auth write: %w", err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return fmt.Errorf("SOCKS5 auth reply: %w", err)
	}
	if reply[1] != 0x00 {
		return ErrProxyAuth
	}
	return nil
}

func socks5Handshake(conn net.Conn, user, pass, host string, port int) error {
	if err := socks5Greeting(conn, user, pass); err != nil {
		return err
	}
	addr, err := encodeSOCKS5Address(host)
	if err != nil {
		return err
	}
	msg := []byte{0x05, 0x01, 0x00}
	msg = append(msg, addr...)
	msg = append(msg, byte(port>>8), byte(port))
	if _, err := conn.Write(msg); err != nil {
		return fmt.Errorf("SOCKS5 CONNECT write: %w", err)
	}
	header := make([]byte, 4)
	if _, err := io.ReadFull(conn, header); err != nil {
		return fmt.Errorf("SOCKS5 CONNECT reply: %w", err)
	}
	if header[0] != 0x05 {
		return fmt.Errorf("invalid SOCKS5 reply version %d", header[0])
	}
	if header[1] != 0x00 {
		return fmt.Errorf("SOCKS5 proxy refused CONNECT: %s", socks5ReplyText(header[1]))
	}
	if err := discardSOCKS5Address(conn, header[3]); err != nil {
		return err
	}
	if _, err := io.ReadFull(conn, make([]byte, 2)); err != nil {
		return fmt.Errorf("SOCKS5 CONNECT bound port: %w", err)
	}
	return nil
}

func encodeSOCKS5Address(host string) ([]byte, error) {
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			return append([]byte{0x01}, v4...), nil
		}
		return append([]byte{0x04}, ip.To16()...), nil
	}
	if len(host) > 255 {
		return nil, fmt.Errorf("domain name too long for SOCKS5: %q", host)
	}
	return append([]byte{0x03, byte(len(host))}, []byte(host)...), nil
}

func discardSOCKS5Address(r io.Reader, atyp byte) error {
	switch atyp {
	case 0x01:
		_, err := io.ReadFull(r, make([]byte, 4))
		return err
	case 0x04:
		_, err := io.ReadFull(r, make([]byte, 16))
		return err
	case 0x03:
		length := make([]byte, 1)
		if _, err := io.ReadFull(r, length); err != nil {
			return err
		}
		_, err := io.ReadFull(r, make([]byte, int(length[0])))
		return err
	default:
		return fmt.Errorf("invalid SOCKS5 address type %d", atyp)
	}
}

func socks5ReplyText(code byte) string {
	switch code {
	case 0x01:
		return "general failure"
	case 0x02:
		return "connection not allowed by ruleset"
	case 0x03:
		return "network unreachable"
	case 0x04:
		return "host unreachable"
	case 0x05:
		return "connection refused"
	case 0x06:
		return "TTL expired"
	case 0x07:
		return "command not supported"
	case 0x08:
		return "address type not supported"
	default:
		return fmt.Sprintf("unknown code 0x%02x", code)
	}
}

// ---------------------------------------------------------------- auto proxy

type autoUpstream struct {
	http  *httpUpstream
	socks *socks5Upstream

	mu       sync.Mutex
	resolved Upstream
	err      error
}

func (a *autoUpstream) Name() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.resolved != nil {
		return "auto→" + a.resolved.Name()
	}
	return "auto"
}

func (a *autoUpstream) Connect(ctx context.Context, host string, port int) (net.Conn, error) {
	up, err := a.resolve(ctx)
	if err != nil {
		return nil, err
	}
	return up.Connect(ctx, host, port)
}

func (a *autoUpstream) Probe(ctx context.Context, target string) error {
	up, err := a.resolve(ctx)
	if err != nil {
		return err
	}
	if p, ok := up.(prober); ok {
		return p.Probe(ctx, target)
	}
	return nil
}

func (a *autoUpstream) resolve(ctx context.Context) (Upstream, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.resolved != nil || a.err != nil {
		return a.resolved, a.err
	}
	if err := a.socks.Probe(ctx, ""); err == nil {
		a.resolved = a.socks
		return a.resolved, nil
	}
	if err := a.http.Probe(ctx, ""); err == nil {
		a.resolved = a.http
		return a.resolved, nil
	}
	a.err = fmt.Errorf("proxy %s did not answer as SOCKS5 or HTTP", a.http.addr)
	return nil, a.err
}

// ---------------------------------------------------------------- helpers

func deadlineFrom(ctx context.Context, timeout time.Duration) time.Time {
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		return ctxDeadline
	}
	return deadline
}

func splitTarget(target string, defaultPort int) (string, int, error) {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return target, defaultPort, nil
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("invalid target port in %q", target)
	}
	return strings.Trim(host, "[]"), port, nil
}
