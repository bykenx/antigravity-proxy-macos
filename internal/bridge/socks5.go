package bridge

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"time"

	"github.com/bykenx/antigravity-proxy-macos/internal/bypass"
)

func (s *Server) handleSOCKS5(conn net.Conn, br *bufio.Reader) {
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))

	version, err := br.ReadByte()
	if err != nil || version != 0x05 {
		return
	}
	methodCount, err := br.ReadByte()
	if err != nil {
		return
	}
	methods := make([]byte, int(methodCount))
	if _, err := io.ReadFull(br, methods); err != nil {
		return
	}
	method := byte(0xFF)
	for _, candidate := range methods {
		if candidate == 0x00 {
			method = 0x00
			break
		}
	}
	if _, err := conn.Write([]byte{0x05, method}); err != nil {
		return
	}
	if method == 0xFF {
		return
	}

	header := make([]byte, 4)
	if _, err := io.ReadFull(br, header); err != nil {
		return
	}
	if header[0] != 0x05 {
		writeSOCKS5Reply(conn, 0x01)
		return
	}
	switch header[1] {
	case 0x01: // CONNECT
	case 0x03: // UDP ASSOCIATE
		writeSOCKS5Reply(conn, 0x07)
		return
	case 0x02: // BIND
		writeSOCKS5Reply(conn, 0x07)
		return
	default:
		writeSOCKS5Reply(conn, 0x07)
		return
	}
	host, port, err := readSOCKS5Target(br, header[3])
	if err != nil {
		writeSOCKS5Reply(conn, 0x08)
		return
	}
	_ = conn.SetDeadline(time.Time{})

	decision := s.routeFor(host, port)
	start := time.Now()
	s.stats.Begin(decision.String())
	if decision == bypass.Block {
		writeSOCKS5Reply(conn, 0x02)
		s.finish(conn, host, port, decision, 0, 0, start, nil)
		return
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	target, err := s.dialWithDecision(ctx, host, port, decision)
	if err != nil {
		writeSOCKS5Reply(conn, socks5CodeForError(err))
		s.finish(conn, host, port, decision, 0, 0, start, err)
		return
	}
	defer target.Close()
	writeSOCKS5Reply(conn, 0x00)
	initial := bufferedBytes(br)
	bytesIn, bytesOut := pipeTunnel(conn, target, initial, time.Duration(s.cfg.Bridge.IdleTimeoutMS)*time.Millisecond)
	s.finish(conn, host, port, decision, bytesIn, bytesOut, start, nil)
}

func readSOCKS5Target(r io.Reader, atyp byte) (string, int, error) {
	host := ""
	switch atyp {
	case 0x01:
		buf := make([]byte, 4)
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", 0, err
		}
		host = net.IP(buf).String()
	case 0x04:
		buf := make([]byte, 16)
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", 0, err
		}
		host = net.IP(buf).String()
	case 0x03:
		length := make([]byte, 1)
		if _, err := io.ReadFull(r, length); err != nil {
			return "", 0, err
		}
		buf := make([]byte, int(length[0]))
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", 0, err
		}
		host = string(buf)
	default:
		return "", 0, fmt.Errorf("unsupported SOCKS5 address type %d", atyp)
	}
	portBuf := make([]byte, 2)
	if _, err := io.ReadFull(r, portBuf); err != nil {
		return "", 0, err
	}
	port := int(portBuf[0])<<8 | int(portBuf[1])
	if host == "" || port == 0 {
		return "", 0, fmt.Errorf("invalid SOCKS5 target %q:%d", host, port)
	}
	return host, port, nil
}

func writeSOCKS5Reply(conn net.Conn, code byte) {
	// BND.ADDR/BND.PORT are zero; clients only need the status byte.
	_, _ = conn.Write([]byte{0x05, code, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
}

func socks5CodeForError(err error) byte {
	switch {
	case errors.Is(err, ErrBlocked):
		return 0x02
	case errors.Is(err, ErrProxyAuth):
		return 0x01
	case errors.Is(err, syscall.ECONNREFUSED):
		return 0x05
	case errors.Is(err, syscall.EHOSTUNREACH):
		return 0x04
	case errors.Is(err, syscall.ENETUNREACH):
		return 0x03
	default:
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return 0x06
		}
		return 0x01
	}
}
