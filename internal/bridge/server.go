package bridge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/bypass"
	"github.com/bykenx/antigravity-proxy-macos/internal/config"
	"github.com/bykenx/antigravity-proxy-macos/internal/logging"
	"github.com/bykenx/antigravity-proxy-macos/internal/paths"
)

// Options are injected dependencies for the bridge server.
type Options struct {
	Paths      paths.Paths
	Version    string
	Logger     *logging.Logger
	ConnLogger *logging.JSONL
}

// Status is the health/status payload exposed on the Unix socket.
type Status struct {
	PID        int           `json:"pid"`
	Version    string        `json:"version"`
	StartedAt  time.Time     `json:"started_at"`
	Listen     string        `json:"listen"`
	Socket     string        `json:"socket"`
	Upstream   string        `json:"upstream"`
	ConfigHash string        `json:"config_hash"`
	Stats      StatsSnapshot `json:"stats"`
	LastError  string        `json:"last_error,omitempty"`
}

// Server is the loopback HTTP/SOCKS5 proxy bridge.
type Server struct {
	cfg      *config.Config
	opts     Options
	matcher  *bypass.Matcher
	upstream Upstream
	log      *logging.Logger
	connLog  *logging.JSONL
	stats    *Stats

	tcpListener    net.Listener
	healthListener net.Listener
	listenAddr     string
	socketPath     string

	httpTransport *http.Transport

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	started   time.Time
	lastError atomic.Value
}

// New creates and binds the bridge. The caller owns Serve/Shutdown.
func New(cfg *config.Config, opts Options) (*Server, error) {
	matcher, err := bypass.New(cfg.ProxyRules)
	if err != nil {
		return nil, fmt.Errorf("build bypass matcher: %w", err)
	}
	dialTimeout := time.Duration(cfg.Bridge.DialTimeoutMS) * time.Millisecond
	handshakeTimeout := time.Duration(cfg.Bridge.HandshakeTimeoutMS) * time.Millisecond

	tcpListener, err := net.Listen("tcp", cfg.Bridge.Listen)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", cfg.Bridge.Listen, err)
	}
	socketPath := opts.Paths.SocketPath
	if socketPath == "" {
		socketPath = paths.FromHome(opts.Paths.Home).SocketPath
	}
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o700); err != nil {
		_ = tcpListener.Close()
		return nil, fmt.Errorf("create socket dir: %w", err)
	}
	if err := os.Remove(socketPath); err != nil && !os.IsNotExist(err) {
		_ = tcpListener.Close()
		return nil, fmt.Errorf("remove stale socket: %w", err)
	}
	healthListener, err := net.Listen("unix", socketPath)
	if err != nil {
		_ = tcpListener.Close()
		return nil, fmt.Errorf("listen on unix socket %s: %w", socketPath, err)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		_ = tcpListener.Close()
		_ = healthListener.Close()
		return nil, fmt.Errorf("chmod socket: %w", err)
	}

	s := &Server{
		cfg:            cfg,
		opts:           opts,
		matcher:        matcher,
		upstream:       NewUpstream(cfg.Proxy, dialTimeout, handshakeTimeout),
		log:            opts.Logger,
		connLog:        opts.ConnLogger,
		stats:          NewStats(),
		tcpListener:    tcpListener,
		healthListener: healthListener,
		listenAddr:     tcpListener.Addr().String(),
		socketPath:     socketPath,
	}
	s.lastError.Store("")
	s.httpTransport = &http.Transport{
		Proxy:                 nil,
		DisableCompression:    true,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     false,
		ResponseHeaderTimeout: handshakeTimeout,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, portStr, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			port, err := strconv.Atoi(portStr)
			if err != nil {
				return nil, err
			}
			decision := s.routeFor(host, port)
			return s.dialWithDecision(ctx, host, port, decision)
		},
	}
	return s, nil
}

// Serve starts the accept loops and blocks until the context is cancelled or a
// listener fails.
func (s *Server) Serve(ctx context.Context) error {
	s.ctx, s.cancel = context.WithCancel(ctx)
	s.started = time.Now()
	if s.log != nil {
		s.log.Infof("bridge listening on %s (socket %s, upstream %s)", s.listenAddr, s.socketPath, s.upstream.Name())
	}
	errCh := make(chan error, 2)
	go s.serveTCP(errCh)
	go s.serveHealth(errCh)
	select {
	case <-s.ctx.Done():
		return nil
	case err := <-errCh:
		s.cancel()
		return err
	}
}

// Shutdown closes listeners and waits briefly for active handlers.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.cancel != nil {
		s.cancel()
	}
	if s.tcpListener != nil {
		_ = s.tcpListener.Close()
	}
	if s.healthListener != nil {
		_ = s.healthListener.Close()
	}
	if s.httpTransport != nil {
		s.httpTransport.CloseIdleConnections()
	}
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	if s.socketPath != "" {
		_ = os.Remove(s.socketPath)
	}
	return nil
}

// Addr returns the actual TCP listen address.
func (s *Server) Addr() string { return s.listenAddr }

// Config returns the config used by this server instance.
func (s *Server) Config() *config.Config { return s.cfg }

// Status returns a snapshot for the health socket and CLI.
func (s *Server) Status() Status {
	last, _ := s.lastError.Load().(string)
	return Status{
		PID:        os.Getpid(),
		Version:    s.opts.Version,
		StartedAt:  s.started,
		Listen:     s.listenAddr,
		Socket:     s.socketPath,
		Upstream:   s.upstream.Name(),
		ConfigHash: s.cfg.Hash(),
		Stats:      s.stats.Snapshot(),
		LastError:  last,
	}
}

func (s *Server) setLastError(err error) {
	if err == nil {
		s.lastError.Store("")
		return
	}
	s.lastError.Store(err.Error())
}

func (s *Server) serveTCP(errCh chan<- error) {
	for {
		conn, err := s.tcpListener.Accept()
		if err != nil {
			select {
			case <-s.ctx.Done():
				return
			default:
			}
			if ne, ok := err.(net.Error); ok && ne.Temporary() {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			errCh <- err
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handleConn(conn)
		}()
	}
}

func (s *Server) serveHealth(errCh chan<- error) {
	for {
		conn, err := s.healthListener.Accept()
		if err != nil {
			select {
			case <-s.ctx.Done():
				return
			default:
			}
			errCh <- err
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handleHealth(conn)
		}()
	}
}

type healthRequest struct {
	Cmd string `json:"cmd"`
}

type healthResponse struct {
	OK     bool    `json:"ok"`
	Error  string  `json:"error,omitempty"`
	Status *Status `json:"status,omitempty"`
}

func (s *Server) handleHealth(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReader(conn)
	line, err := readLimitedLine(br, 64*1024)
	if err != nil {
		return
	}
	var req healthRequest
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		_ = writeJSONLine(conn, healthResponse{OK: false, Error: "invalid request"})
		return
	}
	switch req.Cmd {
	case "status", "":
		st := s.Status()
		_ = writeJSONLine(conn, healthResponse{OK: true, Status: &st})
	case "stop":
		_ = writeJSONLine(conn, healthResponse{OK: true})
		if s.cancel != nil {
			go s.cancel()
		}
	default:
		_ = writeJSONLine(conn, healthResponse{OK: false, Error: "unknown command"})
	}
}

func writeJSONLine(conn net.Conn, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = conn.Write(data)
	return err
}

func (s *Server) handleConn(conn net.Conn) {
	defer func() {
		if r := recover(); r != nil {
			if s.log != nil {
				s.log.Errorf("panic handling connection: %v", r)
			}
		}
		_ = conn.Close()
	}()
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	br := bufio.NewReader(conn)
	first, err := br.Peek(1)
	if err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	if len(first) == 1 && first[0] == 0x05 {
		s.handleSOCKS5(conn, br)
		return
	}
	s.handleHTTP(conn, br)
}

func (s *Server) routeFor(host string, port int) bypass.Decision {
	if bypass.IsLoopbackHost(host) || s.isSelfTarget(host, port) {
		return bypass.Direct
	}
	return s.matcher.Decide(host, port)
}

func (s *Server) isSelfTarget(host string, port int) bool {
	target := net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
	return strings.EqualFold(target, s.listenAddr) || strings.EqualFold(target, s.cfg.Proxy.Endpoint())
}

func (s *Server) dialWithDecision(ctx context.Context, host string, port int, decision bypass.Decision) (net.Conn, error) {
	switch decision {
	case bypass.Block:
		return nil, ErrBlocked
	case bypass.Direct:
		dialer := &net.Dialer{Timeout: time.Duration(s.cfg.Bridge.DialTimeoutMS) * time.Millisecond}
		return dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	default:
		return s.upstream.Connect(ctx, host, port)
	}
}

// finish records one completed target connection.
func (s *Server) finish(conn net.Conn, host string, port int, decision bypass.Decision, bytesIn, bytesOut int64, start time.Time, err error) {
	rec := ConnRecord{
		Time:       start,
		Target:     net.JoinHostPort(host, strconv.Itoa(port)),
		Route:      decision.String(),
		BytesIn:    bytesIn,
		BytesOut:   bytesOut,
		DurationMS: time.Since(start).Milliseconds(),
	}
	if conn != nil && conn.RemoteAddr() != nil {
		rec.Src = conn.RemoteAddr().String()
	}
	if decision == bypass.Proxy {
		rec.Upstream = s.upstream.Name()
	}
	if err != nil {
		rec.Error = err.Error()
		s.setLastError(err)
		if s.log != nil {
			s.log.Warnf("target %s via %s failed: %v", rec.Target, rec.Route, err)
		}
	} else if s.log != nil {
		s.log.Debugf("target %s via %s done (%d in, %d out)", rec.Target, rec.Route, bytesIn, bytesOut)
	}
	s.stats.End(rec)
	s.connLog.Write(rec)
}

func bufferedBytes(br *bufio.Reader) []byte {
	n := br.Buffered()
	if n == 0 {
		return nil
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(br, buf); err != nil {
		return nil
	}
	return buf
}

func writeHTTPError(conn net.Conn, status int, message string) {
	body := message + "\n"
	fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		status, http.StatusText(status), len(body), body)
}

func httpStatusForError(err error) int {
	switch {
	case errors.Is(err, ErrBlocked):
		return http.StatusForbidden
	case errors.Is(err, ErrProxyAuth):
		return http.StatusBadGateway
	default:
		return http.StatusBadGateway
	}
}

func splitHostPortOrDefault(addr string, defaultPort int) (string, int, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, defaultPort, nil
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("invalid port in %q", addr)
	}
	return strings.Trim(host, "[]"), port, nil
}
