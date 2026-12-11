package client

import (
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
)

const (
	readerOverflowBucket0Size = 4 << 10
	readerOverflowBucket1Size = 16 << 10
	readerOverflowBucket2Size = 64 << 10
)

var readerOverflowBufPools = [3]sync.Pool{
	{New: func() any { b := make([]byte, readerOverflowBucket0Size); return &b }},
	{New: func() any { b := make([]byte, readerOverflowBucket1Size); return &b }},
	{New: func() any { b := make([]byte, readerOverflowBucket2Size); return &b }},
}

func acquireReaderOverflowBuf(need int) *[]byte {
	switch {
	case need <= readerOverflowBucket0Size:
		return readerOverflowBufPools[0].Get().(*[]byte)
	case need <= readerOverflowBucket1Size:
		return readerOverflowBufPools[1].Get().(*[]byte)
	case need <= readerOverflowBucket2Size:
		return readerOverflowBufPools[2].Get().(*[]byte)
	default:
		return nil
	}
}

func releaseReaderOverflowBuf(ptr *[]byte) {
	if ptr == nil {
		return
	}
	switch cap(*ptr) {
	case readerOverflowBucket0Size:
		*ptr = (*ptr)[:readerOverflowBucket0Size]
		readerOverflowBufPools[0].Put(ptr)
	case readerOverflowBucket1Size:
		*ptr = (*ptr)[:readerOverflowBucket1Size]
		readerOverflowBufPools[1].Put(ptr)
	case readerOverflowBucket2Size:
		*ptr = (*ptr)[:readerOverflowBucket2Size]
		readerOverflowBufPools[2].Put(ptr)
	}
}

// readerLoop reads WKProto frames from one captured TCP stream and routes them.
func (c *Client) readerLoop(conn net.Conn, pending *pendingTracker, session *wkprotoenc.SessionCrypto) {
	if conn == nil {
		c.failRead(nil, nil, ErrNotConnected)
		return
	}

	base := make([]byte, c.cfg.ReadBufferSize)
	buf := base[:0]
	var overflow *[]byte
	var sendack frame.SendackPacket
	wkProto, _ := c.proto.(*codec.WKProto)
	detachDirectly := wkProto != nil && !c.cfg.DiscardInboundRecv && session == nil
	defer func() {
		if overflow != nil {
			releaseReaderOverflowBuf(overflow)
			overflow = nil
		}
	}()
	for {
		// Read into the owned tail instead of retaining a second scratch buffer.
		// Only a full incomplete frame needs growth; decoded payloads detach below.
		if len(buf) == cap(buf) {
			need := len(buf) + max(len(buf), c.cfg.ReadBufferSize)
			if nextPtr := acquireReaderOverflowBuf(need); nextPtr != nil {
				next := (*nextPtr)[:len(buf)]
				copy(next, buf)
				if overflow != nil {
					releaseReaderOverflowBuf(overflow)
				}
				overflow = nextPtr
				buf = next
			} else {
				next := make([]byte, len(buf), need)
				copy(next, buf)
				if overflow != nil {
					releaseReaderOverflowBuf(overflow)
					overflow = nil
				}
				buf = next
			}
		}
		storage := buf[:cap(buf)]
		n, readErr := conn.Read(storage[len(buf):])
		if n > 0 {
			buf = storage[:len(buf)+n]
			for len(buf) > 0 {
				if wkProto != nil {
					if consumed, matched, decodeErr := wkProto.DecodeSendackInto(&sendack, buf, frame.LatestVersion); matched {
						if decodeErr != nil {
							c.failRead(conn, pending, decodeErr)
							return
						}
						if consumed == 0 {
							break
						}
						observedAt := time.Now()
						if err := c.routeInboundFrameWithPendingAt(&sendack, pending, session, conn, observedAt); err != nil {
							c.failRead(conn, pending, err)
							return
						}
						buf = buf[consumed:]
						continue
					}
				}
				var (
					f         frame.Frame
					consumed  int
					decodeErr error
				)
				if detachDirectly {
					f, consumed, decodeErr = wkProto.DecodeFrameDetached(buf, frame.LatestVersion)
				} else {
					f, consumed, decodeErr = c.proto.DecodeFrame(buf, frame.LatestVersion)
				}
				if decodeErr != nil {
					c.failRead(conn, pending, decodeErr)
					return
				}
				if f == nil || consumed == 0 {
					break
				}
				observedAt := time.Now()
				if !detachDirectly {
					detachPayloadForRoute(f, session, c.cfg.DiscardInboundRecv)
				}
				if err := c.routeInboundFrameWithPendingAt(f, pending, session, conn, observedAt); err != nil {
					c.failRead(conn, pending, err)
					return
				}
				buf = buf[consumed:]
			}
			// Decoded payloads have detached ownership. Reuse the fixed read base
			// for a small suffix, releasing any temporary large-frame allocation.
			if len(buf) <= len(base) {
				copy(base, buf)
				buf = base[:len(buf)]
				if overflow != nil {
					releaseReaderOverflowBuf(overflow)
					overflow = nil
				}
			}
			if err := c.completeTerminalFenceReadBatch(conn, len(buf)); err != nil {
				c.failRead(conn, pending, err)
				return
			}
		}
		if readErr != nil {
			if len(buf) > 0 {
				readErr = fmt.Errorf("client: truncated WKProto frame at stream end: %w", io.ErrUnexpectedEOF)
			}
			c.failRead(conn, pending, readErr)
			return
		}
	}
}

// detachPayload copies payload slices that were decoded from the shared read buffer.
func detachPayload(f frame.Frame) {
	detachPayloadForRoute(f, nil, false)
}

func detachPayloadForRoute(f frame.Frame, session *wkprotoenc.SessionCrypto, discardRecv bool) {
	switch pkt := f.(type) {
	case *frame.SendPacket:
		pkt.Payload = append([]byte(nil), pkt.Payload...)
	case *frame.RecvPacket:
		if discardRecv {
			return
		}
		// Encrypted RECV payloads are synchronously decrypted into a newly
		// allocated plaintext slice before buf is compacted or reused.
		if session != nil && !pkt.Setting.IsSet(frame.SettingNoEncrypt) {
			return
		}
		pkt.Payload = append([]byte(nil), pkt.Payload...)
	case *frame.EventPacket:
		pkt.Data = append([]byte(nil), pkt.Data...)
	}
}

// routeInboundFrame dispatches decoded inbound frames to pending sends or receive buffers.
func (c *Client) routeInboundFrame(f frame.Frame) error {
	c.mu.Lock()
	pending := c.pending
	session := c.crypto.currentSession()
	conn := c.conn
	c.mu.Unlock()
	return c.routeInboundFrameWithPending(f, pending, session, conn)
}

func (c *Client) routeInboundFrameWithPending(f frame.Frame, pending *pendingTracker, session *wkprotoenc.SessionCrypto, conn net.Conn) error {
	return c.routeInboundFrameWithPendingAt(f, pending, session, conn, time.Now())
}

func (c *Client) routeInboundFrameWithPendingAt(f frame.Frame, pending *pendingTracker, session *wkprotoenc.SessionCrypto, conn net.Conn, observedAt time.Time) error {
	if err := c.rejectFrameAfterTerminalFence(f, conn); err != nil {
		return err
	}
	if event, ok := f.(*frame.EventPacket); ok && event != nil && frame.IsTerminalFenceEvent(event) {
		return c.acceptTerminalFenceAck(event, conn)
	}
	switch pkt := f.(type) {
	case *frame.SendackPacket:
		if pending != nil {
			pending.resolveAt(pkt, observedAt)
		}
		return nil
	case *frame.RecvPacket:
		if c.cfg.DiscardInboundRecv {
			if c.cfg.AutoRecvAck {
				_ = c.writeRecvAckToConn(nil, pkt.MessageID, pkt.MessageSeq, conn, false)
			}
			return nil
		}
		if err := c.decryptRecv(pkt, session); err != nil {
			return err
		}
		c.enqueueRecv(pkt, conn)
		if c.cfg.AutoRecvAck {
			_ = c.writeRecvAckToConn(nil, pkt.MessageID, pkt.MessageSeq, conn, false)
		}
		return nil
	case *frame.PongPacket:
		return nil
	case *frame.DisconnectPacket:
		return fmt.Errorf("client: disconnect reason=%s message=%q", pkt.ReasonCode, pkt.Reason)
	default:
		return nil
	}
}

// decryptRecv decrypts encrypted RECV payloads when the negotiated session requires it.
func (c *Client) decryptRecv(pkt *frame.RecvPacket, session *wkprotoenc.SessionCrypto) error {
	if pkt == nil || pkt.Setting.IsSet(frame.SettingNoEncrypt) || session == nil {
		return nil
	}
	payload, err := wkprotoenc.DecryptPayloadWithCrypto(pkt.Payload, session)
	if err != nil {
		return recvDecryptError(pkt, err)
	}
	pkt.Payload = payload
	return nil
}

func recvDecryptError(pkt *frame.RecvPacket, err error) error {
	if pkt == nil {
		return fmt.Errorf("client: decrypt recv payload: packet is nil: %w", err)
	}
	const maxPrefix = 32
	prefix := pkt.Payload
	if len(prefix) > maxPrefix {
		prefix = prefix[:maxPrefix]
	}
	return fmt.Errorf(
		"client: decrypt recv payload: channel_id=%q channel_type=%d from_uid=%q client_msg_no=%q message_id=%d message_seq=%d setting=%d msg_key_empty=%t payload_len=%d payload_prefix=%q payload_prefix_hex=%x: %w",
		pkt.ChannelID,
		pkt.ChannelType,
		pkt.FromUID,
		pkt.ClientMsgNo,
		pkt.MessageID,
		pkt.MessageSeq,
		pkt.Setting.Uint8(),
		pkt.MsgKey == "",
		len(pkt.Payload),
		string(prefix),
		prefix,
		err,
	)
}

// enqueueRecv appends a current-session RECV packet and backpressures the socket
// reader while the bounded queue is full. Close or session replacement releases
// the blocked publisher.
func (c *Client) enqueueRecv(pkt *frame.RecvPacket, conn net.Conn) {
	if pkt == nil {
		return
	}
	c.mu.Lock()
	if c.closed || (conn != nil && c.conn != conn) {
		c.mu.Unlock()
		return
	}
	recvCh := c.recvCh
	recvNotify := c.recvNotify
	ownership := c.recvOwnershipLocked()
	ownership.pending.Add(1)
	c.mu.Unlock()
	if recvCh == nil {
		ownership.pending.Add(-1)
		return
	}
	select {
	case recvCh <- pkt:
	case <-recvNotify:
		ownership.pending.Add(-1)
	case <-c.closeCh:
		ownership.pending.Add(-1)
	}
}

// failRead terminates the failed reader session without closing newer sessions.
func (c *Client) failRead(conn net.Conn, pending *pendingTracker, err error) {
	if err == nil {
		err = net.ErrClosed
	}
	c.failTerminalFenceForRead(conn, err)
	var closePending bool
	c.mu.Lock()
	if conn != nil {
		if c.conn != conn {
			c.mu.Unlock()
			return
		}
		c.conn = nil
		if c.pending == pending {
			c.pending = newPendingTracker()
		}
		c.signalRecvUnavailableLocked(err)
		closePending = true
	}
	c.mu.Unlock()
	if closePending && pending != nil {
		pending.close(wrapSessionReadError(err))
	}
	if conn != nil {
		_ = conn.Close()
	}
}
