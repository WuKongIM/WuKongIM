package conn

import (
	"bytes"
	"context"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
	"github.com/WuKongIM/WuKongIM/pkg/transport/wire"
)

type scriptedReadConn struct {
	mu       sync.Mutex
	data     []byte
	maxChunk int
	reads    atomic.Int64
	closed   chan struct{}
	once     sync.Once
}

func newScriptedReadConn(data []byte, maxChunk int) *scriptedReadConn {
	return &scriptedReadConn{
		data:     append([]byte(nil), data...),
		maxChunk: maxChunk,
		closed:   make(chan struct{}),
	}
}

func (c *scriptedReadConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	if len(c.data) > 0 {
		n := len(p)
		if c.maxChunk > 0 && n > c.maxChunk {
			n = c.maxChunk
		}
		if n > len(c.data) {
			n = len(c.data)
		}
		copy(p[:n], c.data[:n])
		c.data = c.data[n:]
		c.reads.Add(1)
		c.mu.Unlock()
		return n, nil
	}
	c.mu.Unlock()
	<-c.closed
	return 0, io.EOF
}

func (c *scriptedReadConn) Write(p []byte) (int, error) { return len(p), nil }

func (c *scriptedReadConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *scriptedReadConn) LocalAddr() net.Addr                { return fakeAddr("local") }
func (c *scriptedReadConn) RemoteAddr() net.Addr               { return fakeAddr("remote") }
func (c *scriptedReadConn) SetDeadline(time.Time) error        { return nil }
func (c *scriptedReadConn) SetReadDeadline(time.Time) error    { return nil }
func (c *scriptedReadConn) SetWriteDeadline(time.Time) error   { return nil }

func encodeTestFrames(t *testing.T, bodies [][]byte, maxBodyBytes int) []byte {
	t.Helper()
	var wireBuf bytes.Buffer
	frames := make([]wire.Frame, len(bodies))
	for i, body := range bodies {
		frames[i] = wire.Frame{
			Header: wire.Header{
				Kind:      core.FrameKindData,
				Priority:  core.PriorityRPC,
				ServiceID: uint16(10 + i),
				RequestID: uint64(100 + i),
			},
			Body: core.CopyOwnedBuffer(body),
		}
	}
	if err := wire.WriteFrames(&wireBuf, frames, maxBodyBytes); err != nil {
		t.Fatalf("WriteFrames: %v", err)
	}
	return wireBuf.Bytes()
}

// TestConnReadLoopBuffersCoalescedFramesOptContract verifies that Conn.readLoop
// reads multiple queued frames from a single underlying socket Read rather than
// issuing two Read syscalls per frame (header + body), while preserving chunked
// reassembly, large-frame (>64 KiB) integrity, and prompt Close unblocking.
func TestConnReadLoopBuffersCoalescedFramesOptContract(t *testing.T) {
	t.Run("coalesced_burst_uses_single_underlying_read", func(t *testing.T) {
		const frameCount = 8
		bodies := make([][]byte, frameCount)
		for i := range bodies {
			bodies[i] = bytes.Repeat([]byte{byte('a' + i)}, 128)
		}
		limits := testLimits()
		rawBytes := encodeTestFrames(t, bodies, limits.MaxFrameBodyBytes)
		raw := newScriptedReadConn(rawBytes, 0)

		var (
			gotCount            int
			readsAtLastDispatch int64
			allDone             = make(chan struct{})
			received            = make([][]byte, 0, frameCount)
		)
		c := New(raw, Config{Limits: limits}, DispatchFunc(func(_ context.Context, in Inbound) {
			received = append(received, append([]byte(nil), in.Payload.Bytes()...))
			in.Payload.Release()
			gotCount++
			if gotCount == frameCount {
				readsAtLastDispatch = raw.reads.Load()
				close(allDone)
			}
		}))
		c.Start()
		defer c.Close(nil)

		select {
		case <-allDone:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %d frames (got %d)", frameCount, gotCount)
		}
		if readsAtLastDispatch != 1 {
			t.Fatalf("underlying Read calls for %d contiguous frames = %d, want 1", frameCount, readsAtLastDispatch)
		}
		for i, want := range bodies {
			if !bytes.Equal(received[i], want) {
				t.Fatalf("frame[%d] body mismatch", i)
			}
		}
	})

	t.Run("tiny_chunks_and_large_frame_beyond_buffer_preserve_bytes", func(t *testing.T) {
		large := make([]byte, 96*1024)
		for i := range large {
			large[i] = byte(i * 31)
		}
		small := bytes.Repeat([]byte("tail-frame-"), 8)
		bodies := [][]byte{small, large, small}
		limits := testLimits()
		limits.MaxFrameBodyBytes = 256 * 1024
		rawBytes := encodeTestFrames(t, bodies, limits.MaxFrameBodyBytes)

		// First test partial 7-byte chunks on two small frames.
		chunkBytes := encodeTestFrames(t, [][]byte{small, bytes.Repeat([]byte("mid-"), 13)}, limits.MaxFrameBodyBytes)
		rawChunk := newScriptedReadConn(chunkBytes, 7)
		var chunkGot [][]byte
		chunkDone := make(chan struct{})
		c1 := New(rawChunk, Config{Limits: limits}, DispatchFunc(func(_ context.Context, in Inbound) {
			chunkGot = append(chunkGot, append([]byte(nil), in.Payload.Bytes()...))
			in.Payload.Release()
			if len(chunkGot) == 2 {
				close(chunkDone)
			}
		}))
		c1.Start()
		select {
		case <-chunkDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out on chunked frames")
		}
		c1.Close(nil)
		if !bytes.Equal(chunkGot[0], small) || !bytes.Equal(chunkGot[1], bytes.Repeat([]byte("mid-"), 13)) {
			t.Fatal("chunked frame body mismatch")
		}

		// Now test small -> 96 KiB large -> small frame sequence.
		rawLarge := newScriptedReadConn(rawBytes, 0)
		var largeGot [][]byte
		largeDone := make(chan struct{})
		c2 := New(rawLarge, Config{Limits: limits}, DispatchFunc(func(_ context.Context, in Inbound) {
			largeGot = append(largeGot, append([]byte(nil), in.Payload.Bytes()...))
			in.Payload.Release()
			if len(largeGot) == len(bodies) {
				close(largeDone)
			}
		}))
		c2.Start()
		select {
		case <-largeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out on large frame sequence")
		}
		c2.Close(nil)
		waitCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := c2.WaitContext(waitCtx); err != nil {
			t.Fatalf("WaitContext after Close: %v", err)
		}
		for i, want := range bodies {
			if !bytes.Equal(largeGot[i], want) {
				t.Fatalf("large sequence frame[%d] mismatch (got %d bytes, want %d)", i, len(largeGot[i]), len(want))
			}
		}
	})
}
