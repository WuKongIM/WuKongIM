//go:build !unix

package client

import "net"

type tcpFastWriter struct{}

func (w *tcpFastWriter) reset() {}

func (w *tcpFastWriter) tryWrite(net.Conn, []byte) (int, bool) {
	return 0, false
}
