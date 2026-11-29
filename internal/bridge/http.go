package bridge

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/bypass"
)

func (s *Server) handleHTTP(conn net.Conn, br *bufio.Reader) {
	req, err := http.ReadRequest(br)
	if err != nil {
		writeHTTPError(conn, http.StatusBadRequest, "bad proxy request: "+err.Error())
		return
	}
	defer req.Body.Close()

	if req.Method == http.MethodConnect {
		target := req.Host
		if target == "" && req.URL != nil {
			target = req.URL.Host
		}
		host, port, err := bypass.ParseTarget(target, 443)
		if err != nil {
			writeHTTPError(conn, http.StatusBadRequest, "invalid CONNECT target: "+err.Error())
			return
		}
		s.handleTunnel(conn, br, host, port)
		return
	}

	if req.URL == nil || req.URL.Host == "" {
		writeHTTPError(conn, http.StatusBadRequest, "proxy requests must use absolute-form")
		return
	}
	host, port, err := bypass.ParseTarget(req.URL.Host, 80)
	if err != nil {
		writeHTTPError(conn, http.StatusBadRequest, "invalid target: "+err.Error())
		return
	}

	decision := s.routeFor(host, port)
	start := time.Now()
	s.stats.Begin(decision.String())
	if decision == bypass.Block {
		writeHTTPError(conn, http.StatusForbidden, "blocked by proxy policy")
		s.finish(conn, host, port, decision, 0, 0, start, nil)
		return
	}

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	outReq := req.Clone(ctx)
	outReq.RequestURI = ""
	outReq.URL.Scheme = "http"
	outReq.URL.Host = req.URL.Host
	outReq.Host = req.URL.Host
	outReq.Close = true
	stripHopByHop(outReq.Header)
	outReq.Header.Del("Proxy-Authorization")
	outReq.Header.Del("Proxy-Connection")

	resp, err := s.httpTransport.RoundTrip(outReq)
	if err != nil {
		writeHTTPError(conn, httpStatusForError(err), "upstream request failed: "+err.Error())
		s.finish(conn, host, port, decision, 0, 0, start, err)
		return
	}
	defer resp.Body.Close()

	cw := &countingWriter{w: conn}
	writeErr := resp.Write(cw)
	s.finish(conn, host, port, decision, cw.n, 0, start, writeErr)
}

func (s *Server) handleTunnel(conn net.Conn, br *bufio.Reader, host string, port int) {
	decision := s.routeFor(host, port)
	start := time.Now()
	s.stats.Begin(decision.String())

	if decision == bypass.Block {
		writeHTTPError(conn, http.StatusForbidden, "blocked by proxy policy")
		s.finish(conn, host, port, decision, 0, 0, start, nil)
		return
	}

	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	target, err := s.dialWithDecision(ctx, host, port, decision)
	if err != nil {
		writeHTTPError(conn, httpStatusForError(err), "cannot reach target: "+err.Error())
		s.finish(conn, host, port, decision, 0, 0, start, err)
		return
	}
	defer target.Close()

	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		s.finish(conn, host, port, decision, 0, 0, start, err)
		return
	}
	initial := bufferedBytes(br)
	bytesIn, bytesOut := pipeTunnel(conn, target, initial, time.Duration(s.cfg.Bridge.IdleTimeoutMS)*time.Millisecond)
	s.finish(conn, host, port, decision, bytesIn, bytesOut, start, nil)
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

var hopByHopHeaders = []string{
	"Connection",
	"Proxy-Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Te",
	"Trailer",
	"Transfer-Encoding",
	"Upgrade",
}

func stripHopByHop(h http.Header) {
	for _, value := range h.Values("Connection") {
		for _, token := range strings.Split(value, ",") {
			token = strings.TrimSpace(token)
			if token != "" {
				h.Del(token)
			}
		}
	}
	for _, key := range hopByHopHeaders {
		h.Del(key)
	}
}

// formatTarget is used in tests and error messages.
func formatTarget(host string, port int) string {
	return net.JoinHostPort(host, fmt.Sprintf("%d", port))
}
