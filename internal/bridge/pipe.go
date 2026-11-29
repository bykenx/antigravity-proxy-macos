package bridge

import (
	"bufio"
	"io"
	"net"
	"sync"
	"time"
)

// idleConn refreshes the read/write deadline on each operation.
type idleConn struct {
	net.Conn
	timeout time.Duration
}

func (c idleConn) Read(p []byte) (int, error) {
	if c.timeout > 0 {
		_ = c.Conn.SetReadDeadline(time.Now().Add(c.timeout))
	}
	return c.Conn.Read(p)
}

func (c idleConn) Write(p []byte) (int, error) {
	if c.timeout > 0 {
		_ = c.Conn.SetWriteDeadline(time.Now().Add(c.timeout))
	}
	return c.Conn.Write(p)
}

func (c idleConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Conn.Close()
}

// bufferedConn returns data already buffered by a protocol handshake before
// falling back to the underlying connection.
type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.reader.Read(p)
}

func (c *bufferedConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Conn.Close()
}

func closeWrite(conn net.Conn) {
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = conn.Close()
}

// pipeTunnel copies bytes bidirectionally until both directions close or the
// idle timeout fires. initial contains bytes already read from client.
// bytesOut counts client -> target; bytesIn counts target -> client.
func pipeTunnel(client, target net.Conn, initial []byte, idle time.Duration) (bytesIn, bytesOut int64) {
	clientIdle := idleConn{Conn: client, timeout: idle}
	targetIdle := idleConn{Conn: target, timeout: idle}

	if len(initial) > 0 {
		n, err := targetIdle.Write(initial)
		bytesOut += int64(n)
		if err != nil {
			return 0, bytesOut
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		n, _ := io.Copy(targetIdle, clientIdle)
		bytesOut += n
		closeWrite(targetIdle)
	}()

	go func() {
		defer wg.Done()
		n, _ := io.Copy(clientIdle, targetIdle)
		bytesIn += n
		closeWrite(clientIdle)
	}()

	wg.Wait()
	_ = client.Close()
	_ = target.Close()
	return bytesIn, bytesOut
}
