package client

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type loopbackWKServer struct {
	ln   net.Listener
	done chan struct{}
}

func startLoopbackWKServer(t *testing.T, onFrame func(conn net.Conn, proto *codec.WKProto, f frame.Frame)) *loopbackWKServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	s := &loopbackWKServer{ln: ln, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		var wg sync.WaitGroup
		defer wg.Wait()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				proto := codec.New()
				for {
					f, err := proto.DecodePacketWithConn(c, frame.LatestVersion)
					if err != nil {
						return
					}
					onFrame(c, proto, f)
				}
			}(conn)
		}
	}()
	return s
}

func (s *loopbackWKServer) addr() string { return s.ln.Addr().String() }
func (s *loopbackWKServer) close() {
	_ = s.ln.Close()
	<-s.done
}

func writeLoopbackFrame(conn net.Conn, proto *codec.WKProto, f frame.Frame) {
	data, err := proto.EncodeFrame(f, frame.LatestVersion)
	if err != nil {
		return
	}
	_, _ = conn.Write(data)
}

func TestTCPHotpathClientOptimizationFailureModes(t *testing.T) {
	t.Run("max_inflight_one_flushes_without_waiting_batch_max_wait", func(t *testing.T) {
		srv := startLoopbackWKServer(t, func(c net.Conn, proto *codec.WKProto, f frame.Frame) {
			switch pkt := f.(type) {
			case *frame.ConnectPacket:
				writeLoopbackFrame(c, proto, &frame.ConnackPacket{
					Framer:        frame.Framer{FrameType: frame.CONNACK, HasServerVersion: true},
					ServerVersion: frame.LatestVersion,
					ReasonCode:    frame.ReasonSuccess,
					NodeId:        1,
				})
			case *frame.SendPacket:
				writeLoopbackFrame(c, proto, &frame.SendackPacket{
					Framer:      frame.Framer{FrameType: frame.SENDACK},
					MessageID:   int64(pkt.ClientSeq),
					MessageSeq:  pkt.ClientSeq,
					ClientSeq:   pkt.ClientSeq,
					ClientMsgNo: pkt.ClientMsgNo,
					ReasonCode:  frame.ReasonSuccess,
				})
			}
		})
		defer srv.close()

		c, err := New(Config{
			Addr:            srv.addr(),
			MaxInflight:     1,
			BatchMaxRecords: 512,
			BatchMaxWait:    80 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer c.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := c.Connect(ctx, ConnectOptions{UID: "u1", DeviceID: "d1"}); err != nil {
			t.Fatalf("Connect: %v", err)
		}

		res, err := c.Send(ctx, Message{
			ClientMsgNo: "fast-flush-1",
			ChannelID:   "ch-1",
			ChannelType: 1,
			Payload:     []byte("hi"),
		})
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if wait := res.WriteStartedAt.Sub(res.PendingStartedAt); wait >= 40*time.Millisecond {
			t.Fatalf("pending-to-write = %s with MaxInflight=1 and BatchMaxWait=80ms; expected immediate flush", wait)
		}
	})

	t.Run("tcp_fast_write_honors_canceled_and_expired_context_and_backpressure_cancel", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		defer ln.Close()

		acceptedCh := make(chan net.Conn, 1)
		go func() {
			conn, err := ln.Accept()
			if err == nil {
				acceptedCh <- conn
			}
		}()

		clientConn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer clientConn.Close()
		serverConn := <-acceptedCh
		defer serverConn.Close()

		c, err := New(Config{Addr: ln.Addr().String(), OperationTimeout: 5 * time.Second})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer c.Close()

		var guard writerCancelGuard
		defer guard.detach()

		// 1. Already-canceled context must NOT write bytes.
		canceledCtx, cancelNow := context.WithCancel(context.Background())
		cancelNow()
		if err := c.writeDataWithDeadlineWithGuard(canceledCtx, clientConn, []byte("never"), &guard); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled ctx write err = %v, want context.Canceled", err)
		}

		// 2. Already-expired deadline context must fail without writing.
		expiredCtx, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancelExpired()
		if err := c.writeDataWithDeadlineWithGuard(expiredCtx, clientConn, []byte("expired"), &guard); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expired ctx write err = %v, want context.DeadlineExceeded", err)
		}

		// 3. Normal alternating deadline-bearing and non-deadline writes deliver exact bytes.
		drainCtx, drainCancel := context.WithCancel(context.Background())
		defer drainCancel()
		want := bytes.NewBuffer(nil)
		for i := 0; i < 16; i++ {
			sendCtx, sendCancel := context.WithTimeout(context.Background(), 2*time.Second)
			chunk := []byte("hello-tcp-fast-write\n")
			if err := c.writeDataWithDeadlineWithGuard(sendCtx, clientConn, chunk, &guard); err != nil {
				sendCancel()
				t.Fatalf("send write %d: %v", i, err)
			}
			sendCancel()
			want.Write(chunk)

			ack := []byte("ack\n")
			if err := c.writeDataWithDeadlineWithGuard(drainCtx, clientConn, ack, &guard); err != nil {
				t.Fatalf("drain write %d: %v", i, err)
			}
			want.Write(ack)
		}
		got := make([]byte, want.Len())
		_ = serverConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		readTotal := 0
		for readTotal < len(got) {
			n, err := serverConn.Read(got[readTotal:])
			if err != nil {
				t.Fatalf("server Read: %v", err)
			}
			readTotal += n
		}
		if !bytes.Equal(got, want.Bytes()) {
			t.Fatalf("tcp fast write byte mismatch: got %d bytes", len(got))
		}

		// 4. Backpressure (full kernel buffer) must fall back to blocking write and honor ctx cancellation.
		if tcp, ok := clientConn.(*net.TCPConn); ok {
			_ = tcp.SetWriteBuffer(4096)
		}
		if tcp, ok := serverConn.(*net.TCPConn); ok {
			_ = tcp.SetReadBuffer(4096)
		}
		big := bytes.Repeat([]byte("Z"), 256*1024)
		blockCtx, blockCancel := context.WithTimeout(context.Background(), 5*time.Second)
		errCh := make(chan error, 1)
		go func() {
			for i := 0; i < 64; i++ {
				if err := c.writeDataWithDeadlineWithGuard(blockCtx, clientConn, big, &guard); err != nil {
					errCh <- err
					return
				}
			}
			errCh <- nil
		}()
		time.Sleep(30 * time.Millisecond)
		blockCancel()
		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("blocked TCP write after cancel = %v, want context.Canceled", err)
		}
	})

	t.Run("sync_send_pending_entry_pool_no_race_on_caller_cancel_and_late_ack", func(t *testing.T) {
		var releaseAck sync.Mutex
		releaseAck.Lock()
		ackReady := make(chan struct{}, 1)

		srv := startLoopbackWKServer(t, func(c net.Conn, proto *codec.WKProto, f frame.Frame) {
			switch pkt := f.(type) {
			case *frame.ConnectPacket:
				writeLoopbackFrame(c, proto, &frame.ConnackPacket{
					Framer:        frame.Framer{FrameType: frame.CONNACK, HasServerVersion: true},
					ServerVersion: frame.LatestVersion,
					ReasonCode:    frame.ReasonSuccess,
					NodeId:        1,
				})
			case *frame.SendPacket:
				if pkt.ClientMsgNo == "cancel-me" {
					select {
					case ackReady <- struct{}{}:
					default:
					}
					releaseAck.Lock()
					releaseAck.Unlock()
				}
				writeLoopbackFrame(c, proto, &frame.SendackPacket{
					Framer:      frame.Framer{FrameType: frame.SENDACK},
					MessageID:   int64(pkt.ClientSeq),
					MessageSeq:  pkt.ClientSeq,
					ClientSeq:   pkt.ClientSeq,
					ClientMsgNo: pkt.ClientMsgNo,
					ReasonCode:  frame.ReasonSuccess,
				})
			}
		})
		defer srv.close()

		c, err := New(Config{
			Addr:           srv.addr(),
			MaxInflight:    4,
			BatchMaxWait:   -1,
			AckTimeout:     2 * time.Second,
			ReadBufferSize: 512,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer c.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := c.Connect(ctx, ConnectOptions{UID: "u2", DeviceID: "d2"}); err != nil {
			t.Fatalf("Connect: %v", err)
		}

		// Cancel caller while SENDACK is delayed; entry must not be recycled early.
		shortCtx, shortCancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, err := c.Send(shortCtx, Message{
				ClientMsgNo: "cancel-me",
				ChannelID:   "ch-1",
				ChannelType: 1,
				Payload:     []byte("delayed"),
			})
			errCh <- err
		}()
		<-ackReady
		shortCancel()
		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled Send err = %v, want context.Canceled", err)
		}

		// Release late SENDACK and run 32 more sequential Sends to verify clean recycling.
		releaseAck.Unlock()
		for i := 0; i < 32; i++ {
			res, err := c.Send(ctx, Message{
				ClientMsgNo: "ok-send",
				ChannelID:   "ch-1",
				ChannelType: 1,
				Payload:     []byte("payload"),
			})
			if err != nil {
				t.Fatalf("Send(%d): %v", i, err)
			}
			if res.ClientMsgNo != "ok-send" || res.ReasonCode != frame.ReasonSuccess {
				t.Fatalf("Send(%d) unexpected result: %+v", i, res)
			}
		}
	})

	t.Run("send_payload_mutation_after_send_async_does_not_corrupt_wire_frame", func(t *testing.T) {
		received := make(chan []byte, 1)
		srv := startLoopbackWKServer(t, func(c net.Conn, proto *codec.WKProto, f frame.Frame) {
			switch pkt := f.(type) {
			case *frame.ConnectPacket:
				writeLoopbackFrame(c, proto, &frame.ConnackPacket{
					Framer:        frame.Framer{FrameType: frame.CONNACK, HasServerVersion: true},
					ServerVersion: frame.LatestVersion,
					ReasonCode:    frame.ReasonSuccess,
					NodeId:        1,
				})
			case *frame.SendPacket:
				received <- append([]byte(nil), pkt.Payload...)
				writeLoopbackFrame(c, proto, &frame.SendackPacket{
					Framer:      frame.Framer{FrameType: frame.SENDACK},
					MessageID:   1,
					MessageSeq:  1,
					ClientSeq:   pkt.ClientSeq,
					ClientMsgNo: pkt.ClientMsgNo,
					ReasonCode:  frame.ReasonSuccess,
				})
			}
		})
		defer srv.close()

		c, err := New(Config{
			Addr:            srv.addr(),
			BatchMaxWait:    15 * time.Millisecond,
			BatchMaxRecords: 4,
			MaxInflight:     4,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer c.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := c.Connect(ctx, ConnectOptions{UID: "u3", DeviceID: "d3"}); err != nil {
			t.Fatalf("Connect: %v", err)
		}

		payload := []byte("immutable-before-mutate")
		fut, err := c.SendAsync(ctx, Message{
			ClientMsgNo: "mut-test",
			ChannelID:   "ch-1",
			ChannelType: 1,
			Payload:     payload,
		})
		if err != nil {
			t.Fatalf("SendAsync: %v", err)
		}
		copy(payload, "MUTATED--MUTATED--MUTAT")
		if _, err := fut.Wait(ctx); err != nil {
			t.Fatalf("Wait: %v", err)
		}
		got := <-received
		if string(got) != "immutable-before-mutate" {
			t.Fatalf("server saw mutated payload %q", string(got))
		}
	})
}
