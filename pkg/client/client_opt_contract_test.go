package client

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
)

func newContractClient(t *testing.T, cfg Config) *Client {
	t.Helper()
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:1"
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestReaderLoopOverflowReuseAndPayloadIsolation(t *testing.T) {
	t.Parallel()

	c := newContractClient(t, Config{ReadBufferSize: 256})
	defer c.Close()

	// Exercise repeated >ReadBufferSize frames, huge (>64 KiB) frames, and small
	// frames in one stream so pooled overflow buffers are acquired, reused,
	// bypassed for >64 KiB, and returned to base cleanly without corrupting any
	// previously delivered payload.
	wantPayloads := [][]byte{
		bytes.Repeat([]byte{'a'}, 1200),
		bytes.Repeat([]byte{'b'}, 1400),
		bytes.Repeat([]byte{'c'}, 80<<10),
		bytes.Repeat([]byte{'d'}, 1200),
		[]byte("tiny-tail"),
	}
	var stream []byte
	for i, p := range wantPayloads {
		pkt := &frame.RecvPacket{
			Setting:     frame.SettingNoEncrypt,
			MessageID:   int64(i + 1),
			MessageSeq:  uint64(i + 1),
			FromUID:     "sender-uid",
			ChannelID:   "channel-id-overflow",
			ChannelType: 2,
			ClientMsgNo: "cmn-overflow",
			Payload:     p,
		}
		enc, err := c.proto.EncodeFrame(pkt, frame.LatestVersion)
		if err != nil {
			t.Fatalf("EncodeFrame(%d): %v", i, err)
		}
		stream = append(stream, enc...)
	}

	// Deliver stream in small fragmented chunks to force growth on every large frame.
	var chunks [][]byte
	for len(stream) > 0 {
		n := min(256, len(stream))
		chunks = append(chunks, stream[:n])
		stream = stream[n:]
	}
	conn := &contractChunkConn{chunks: chunks}
	c.conn = conn
	c.recvNotify = make(chan struct{})
	c.recvErr = nil
	c.recvCh = make(chan *frame.RecvPacket, len(wantPayloads)+2)
	c.recvOwnership = &inboundOwnership{recvCh: c.recvCh}

	c.readerLoop(conn, c.pending, nil)

	if len(c.recvCh) != len(wantPayloads) {
		t.Fatalf("queued recv count = %d, want %d", len(c.recvCh), len(wantPayloads))
	}
	for i, want := range wantPayloads {
		got := <-c.recvCh
		if got.MessageID != int64(i+1) {
			t.Fatalf("pkt[%d].MessageID = %d, want %d", i, got.MessageID, i+1)
		}
		if !bytes.Equal(got.Payload, want) {
			t.Fatalf("pkt[%d].Payload corrupted (len=%d want=%d)", i, len(got.Payload), len(want))
		}
	}
}

func TestReaderLoopDiscardAndEncryptedRecvContracts(t *testing.T) {
	t.Parallel()

	t.Run("discard_mode_still_routes_auto_recvack", func(t *testing.T) {
		serverConn, clientConn := net.Pipe()
		defer serverConn.Close()
		defer clientConn.Close()

		c, err := New(Config{
			Addr:               "127.0.0.1:1",
			OperationTimeout:   2 * time.Second,
			DiscardInboundRecv: true,
			AutoRecvAck:        true,
			ReadBufferSize:     256,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer c.Close()

		c.mu.Lock()
		c.conn = clientConn
		c.pending = newPendingTracker()
		c.recvCh = make(chan *frame.RecvPacket, 4)
		c.recvOwnership = &inboundOwnership{recvCh: c.recvCh}
		c.recvNotify = make(chan struct{})
		c.mu.Unlock()
		c.startLoops(clientConn, c.pending, nil)

		pkt := &frame.RecvPacket{
			Setting:     frame.SettingNoEncrypt,
			MessageID:   77,
			MessageSeq:  88,
			FromUID:     "u1",
			ChannelID:   "g1",
			ChannelType: 2,
			ClientMsgNo: "c77",
			Payload:     bytes.Repeat([]byte{'x'}, 1100),
		}
		enc, err := c.proto.EncodeFrame(pkt, frame.LatestVersion)
		if err != nil {
			t.Fatalf("EncodeFrame: %v", err)
		}
		go func() { _, _ = serverConn.Write(enc) }()

		_ = serverConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		gotFrame, err := codec.New().DecodePacketWithConn(serverConn, frame.LatestVersion)
		if err != nil {
			t.Fatalf("DecodePacketWithConn: %v", err)
		}
		ack, ok := gotFrame.(*frame.RecvackPacket)
		if !ok || ack.MessageID != 77 || ack.MessageSeq != 88 {
			t.Fatalf("unexpected frame: %#v", gotFrame)
		}
	})

	t.Run("encrypted_recv_decrypts_cleanly", func(t *testing.T) {
		sessionCrypto, err := wkprotoenc.NewSessionCrypto(wkprotoenc.SessionKeys{
			AESKey: []byte("0123456789abcdef"),
			AESIV:  []byte("fedcba9876543210"),
		})
		if err != nil {
			t.Fatalf("NewSessionCrypto: %v", err)
		}
		plain := bytes.Repeat([]byte("hello-encrypted-"), 64)
		sealed, err := wkprotoenc.SealRecvPacketWithCrypto(&frame.RecvPacket{
			MessageID:   99,
			MessageSeq:  100,
			FromUID:     "u1",
			ChannelID:   "g1",
			ChannelType: 2,
			ClientMsgNo: "c99",
			Payload:     plain,
		}, sessionCrypto)
		if err != nil {
			t.Fatalf("SealRecvPacketWithCrypto: %v", err)
		}

		c := newContractClient(t, Config{ReadBufferSize: 256})
		defer c.Close()

		enc, err := c.proto.EncodeFrame(sealed, frame.LatestVersion)
		if err != nil {
			t.Fatalf("EncodeFrame: %v", err)
		}
		conn := &contractChunkConn{chunks: [][]byte{enc[:200], enc[200:]}}
		c.conn = conn
		c.recvNotify = make(chan struct{})
		c.recvErr = nil
		c.recvCh = make(chan *frame.RecvPacket, 4)
		c.recvOwnership = &inboundOwnership{recvCh: c.recvCh}

		c.readerLoop(conn, c.pending, sessionCrypto)

		got := <-c.recvCh
		if !bytes.Equal(got.Payload, plain) {
			t.Fatalf("decrypted payload mismatch: got %d bytes want %d", len(got.Payload), len(plain))
		}
	})
}

func TestWriterCancelReuseAndBlockingFailureModes(t *testing.T) {
	t.Parallel()

	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	c, err := New(Config{
		Addr:             "127.0.0.1:1",
		OperationTimeout: 2 * time.Second,
		AckTimeout:       2 * time.Second,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer c.Close()

	c.mu.Lock()
	c.conn = clientConn
	c.pending = newPendingTracker()
	c.mu.Unlock()
	c.startLoops(clientConn, c.pending, nil)

	// Drain initial writes on server side while testing repeated RecvAck with one shared cancel ctx.
	drainDone := make(chan struct{})
	var draining atomic.Bool
	draining.Store(true)
	go func() {
		defer close(drainDone)
		buf := make([]byte, 4096)
		for draining.Load() {
			_ = serverConn.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
			_, _ = serverConn.Read(buf)
		}
	}()

	sharedCtx, sharedCancel := context.WithCancel(context.Background())
	for i := 1; i <= 10; i++ {
		if err := c.RecvAck(sharedCtx, int64(i), uint64(i)); err != nil {
			t.Fatalf("RecvAck(%d): %v", i, err)
		}
	}

	// Stop server reads so the next write blocks inside net.Pipe Write, then cancel sharedCtx.
	draining.Store(false)
	<-drainDone

	errCh := make(chan error, 1)
	go func() {
		errCh <- c.RecvAck(sharedCtx, 99, 99)
	}()
	time.Sleep(25 * time.Millisecond)
	sharedCancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("blocked RecvAck after cancel = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked RecvAck did not unblock on shared context cancel")
	}

	// After sharedCtx canceled, a fresh context on the same connection must still succeed
	// once the peer reads again (no lingering poisoned deadline). Drain continuously so
	// an in-flight canceled write that races with context.AfterFunc cannot consume a
	// single server read and starve the fresh RecvAck on the unbuffered net.Pipe.
	stopFreshDrain := make(chan struct{})
	freshDrainDone := make(chan struct{})
	go func() {
		defer close(freshDrainDone)
		buf := make([]byte, 4096)
		for {
			select {
			case <-stopFreshDrain:
				return
			default:
			}
			_ = serverConn.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
			if _, err := serverConn.Read(buf); err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					continue
				}
				return
			}
		}
	}()
	defer func() {
		close(stopFreshDrain)
		<-freshDrainDone
	}()
	freshCtx, freshCancel := context.WithTimeout(context.Background(), time.Second)
	defer freshCancel()
	if err := c.RecvAck(freshCtx, 100, 100); err != nil {
		t.Fatalf("RecvAck with fresh ctx after cancel failed: %v", err)
	}
}

func TestReadFrameAndLeaseOwnershipAccounting(t *testing.T) {
	t.Parallel()

	c := newContractClient(t, Config{})
	defer c.Close()

	c.mu.Lock()
	c.conn = &contractChunkConn{}
	c.recvCh = make(chan *frame.RecvPacket, 4)
	c.recvOwnership = &inboundOwnership{recvCh: c.recvCh}
	c.recvNotify = make(chan struct{})
	c.mu.Unlock()

	p1 := &frame.RecvPacket{MessageID: 1, MessageSeq: 1}
	p2 := &frame.RecvPacket{MessageID: 2, MessageSeq: 2}
	c.enqueueRecv(p1, c.conn)
	c.enqueueRecv(p2, c.conn)

	// ReadFrame without lease must drop handoffs to 0 immediately.
	got1, err := c.ReadFrame(context.Background())
	if err != nil || got1.(*frame.RecvPacket).MessageID != 1 {
		t.Fatalf("ReadFrame = %v, %v", got1, err)
	}
	if snap := c.InboundQueueSnapshot(); snap.Depth != 1 || snap.Handoffs != 0 {
		t.Fatalf("after ReadFrame snapshot = %+v, want Depth=1 Handoffs=0", snap)
	}

	// ReadFrameWithLease must keep Handoffs=1 until Release().
	got2, lease, err := c.ReadFrameWithLease(context.Background())
	if err != nil || lease == nil || got2.(*frame.RecvPacket).MessageID != 2 {
		t.Fatalf("ReadFrameWithLease = %v, %v, %v", got2, lease, err)
	}
	if snap := c.InboundQueueSnapshot(); snap.Depth != 0 || snap.Handoffs != 1 {
		t.Fatalf("while leased snapshot = %+v, want Depth=0 Handoffs=1", snap)
	}
	lease.Release()
	if snap := c.InboundQueueSnapshot(); snap.Depth != 0 || snap.Handoffs != 0 {
		t.Fatalf("after lease.Release snapshot = %+v, want Depth=0 Handoffs=0", snap)
	}
}

type contractChunkConn struct {
	mu     sync.Mutex
	chunks [][]byte
}

func (c *contractChunkConn) Read(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.chunks) == 0 {
		return 0, io.EOF
	}
	n := copy(b, c.chunks[0])
	if n < len(c.chunks[0]) {
		c.chunks[0] = c.chunks[0][n:]
	} else {
		c.chunks = c.chunks[1:]
	}
	return n, nil
}
func (c *contractChunkConn) Write(b []byte) (int, error)      { return len(b), nil }
func (c *contractChunkConn) Close() error                     { return nil }
func (c *contractChunkConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *contractChunkConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *contractChunkConn) SetDeadline(time.Time) error      { return nil }
func (c *contractChunkConn) SetReadDeadline(time.Time) error  { return nil }
func (c *contractChunkConn) SetWriteDeadline(time.Time) error { return nil }
