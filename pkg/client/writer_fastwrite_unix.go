//go:build unix

package client

import (
	"net"
	"syscall"
)

// tcpFastWriter caches one syscall.RawConn and a bound Write callback on the
// single client writer goroutine so uncontended TCP writes avoid
// SetWriteDeadline timer churn and per-write context.AfterFunc allocations.
type tcpFastWriter struct {
	conn     net.Conn
	raw      syscall.RawConn
	writeFn  func(uintptr) bool
	buf      []byte
	written  int
	fallback bool
}

func (w *tcpFastWriter) reset() {
	w.conn = nil
	w.raw = nil
	w.buf = nil
	w.written = 0
	w.fallback = false
}

// tryWrite attempts a single non-blocking write sequence directly against a
// *net.TCPConn socket fd. It returns (written, true) only when all bytes were
// accepted by the kernel without blocking or error; otherwise it returns
// (written, false) so the caller falls back to the standard deadline and
// cancellation-guarded conn.Write on data[written:].
func (w *tcpFastWriter) tryWrite(conn net.Conn, data []byte) (int, bool) {
	if len(data) == 0 {
		return 0, true
	}
	if w.conn != conn {
		w.conn = conn
		w.raw = nil
		if tcp, ok := conn.(*net.TCPConn); ok {
			if raw, err := tcp.SyscallConn(); err == nil {
				w.raw = raw
				if w.writeFn == nil {
					w.writeFn = w.doWrite
				}
			}
		}
	}
	if w.raw == nil {
		return 0, false
	}
	w.buf = data
	w.written = 0
	w.fallback = false
	rawErr := w.raw.Write(w.writeFn)
	written := w.written
	fallback := w.fallback
	w.buf = nil
	if rawErr != nil || fallback {
		return written, false
	}
	return written, true
}

func (w *tcpFastWriter) doWrite(fd uintptr) bool {
	for len(w.buf) > 0 {
		n, err := syscall.Write(int(fd), w.buf)
		if n > 0 {
			w.written += n
			w.buf = w.buf[n:]
		}
		if err == nil {
			if n == 0 {
				w.fallback = true
				return true
			}
			continue
		}
		if err == syscall.EINTR {
			continue
		}
		w.fallback = true
		return true
	}
	return true
}
