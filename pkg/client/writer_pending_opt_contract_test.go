package client

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type stubDeadlineConn struct {
	net.Conn
	writeBlock   chan struct{}
	writeDeadMu  sync.Mutex
	writeDeadSet chan struct{}
	writeCount   atomic.Int64
}

func (c *stubDeadlineConn) Write(p []byte) (int, error) {
	c.writeCount.Add(1)
	if c.writeBlock != nil {
		select {
		case <-c.writeBlock:
		case <-c.writeDeadSet:
			return 0, context.Canceled
		}
	}
	return len(p), nil
}

func (c *stubDeadlineConn) SetWriteDeadline(t time.Time) error {
	if !t.IsZero() && !t.After(time.Now().Add(time.Millisecond)) && c.writeDeadSet != nil {
		c.writeDeadMu.Lock()
		select {
		case <-c.writeDeadSet:
		default:
			close(c.writeDeadSet)
		}
		c.writeDeadMu.Unlock()
	}
	return nil
}

func TestWriterCancelGuardAndPendingTrackerTimerReuseFailureModes(t *testing.T) {
	t.Run("interleaved_deadline_write_preserves_long_lived_guard_and_honors_both_cancels", func(t *testing.T) {
		c, err := New(Config{Addr: "127.0.0.1:1", OperationTimeout: 5 * time.Second})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer c.Close()

		var guard writerCancelGuard
		defer guard.detach()

		conn := &stubDeadlineConn{}
		drainCtx, drainCancel := context.WithCancel(context.Background())
		defer drainCancel()

		// First write attaches long-lived non-deadline drainCtx to guard.
		if err := c.writeDataWithDeadlineWithGuard(drainCtx, conn, []byte("ack1"), &guard); err != nil {
			t.Fatalf("write drain1: %v", err)
		}
		// Interleaved deadline-bearing Send write must succeed and respect its own cancellation.
		sendCtx, sendCancel := context.WithTimeout(context.Background(), time.Second)
		if err := c.writeDataWithDeadlineWithGuard(sendCtx, conn, []byte("send1"), &guard); err != nil {
			sendCancel()
			t.Fatalf("write send1: %v", err)
		}
		sendCancel()

		// Canceled deadline-bearing Send write must interrupt a blocked socket write.
		blockedConn := &stubDeadlineConn{
			writeBlock:   make(chan struct{}),
			writeDeadSet: make(chan struct{}),
		}
		cancelSendCtx, cancelSend := context.WithTimeout(context.Background(), 5*time.Second)
		errCh := make(chan error, 1)
		go func() {
			errCh <- c.writeDataWithDeadlineWithGuard(cancelSendCtx, blockedConn, []byte("send2"), &guard)
		}()
		cancelSend()
		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled send write err = %v, want context.Canceled", err)
		}

		// Canceling drainCtx must still interrupt a blocked drain write.
		blockedDrainConn := &stubDeadlineConn{
			writeBlock:   make(chan struct{}),
			writeDeadSet: make(chan struct{}),
		}
		drainErrCh := make(chan error, 1)
		go func() {
			drainErrCh <- c.writeDataWithDeadlineWithGuard(drainCtx, blockedDrainConn, []byte("ack2"), &guard)
		}()
		drainCancel()
		if err := <-drainErrCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled drain write err = %v, want context.Canceled", err)
		}
	})

	t.Run("pending_tracker_timer_reuse_no_aba_and_single_finish", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var finishes atomic.Int64
			tracker := newPendingTracker()
			defer tracker.close(ErrClosed)

			// Run repeated add + immediate resolve cycles to exercise timer stop/reuse.
			for i := uint64(1); i <= 8; i++ {
				key := pendingKey{ClientSeq: i, ClientMsgNo: "m"}
				entry, err := tracker.addWithFinish(key, 40*time.Millisecond, func() { finishes.Add(1) })
				if err != nil {
					t.Fatalf("addWithFinish(%d): %v", i, err)
				}
				if !tracker.resolve(&frame.SendackPacket{
					ClientSeq:   i,
					ClientMsgNo: "m",
					MessageID:   int64(i),
					MessageSeq:  i,
					ReasonCode:  frame.ReasonSuccess,
				}) {
					t.Fatalf("resolve(%d) returned false", i)
				}
				out := <-entry.done
				if out.err != nil {
					t.Fatalf("entry(%d) err = %v", i, out.err)
				}
			}
			if finishes.Load() != 8 {
				t.Fatalf("finishes = %d, want 8", finishes.Load())
			}

			// Now verify timeout fires accurately at 40ms with no premature ABA expiry.
			entry, err := tracker.addWithFinish(pendingKey{ClientSeq: 99, ClientMsgNo: "slow"}, 40*time.Millisecond, func() { finishes.Add(1) })
			if err != nil {
				t.Fatalf("addWithFinish(99): %v", err)
			}
			time.Sleep(35 * time.Millisecond)
			synctest.Wait()
			select {
			case out := <-entry.done:
				t.Fatalf("expired prematurely: %+v", out)
			default:
			}
			time.Sleep(10 * time.Millisecond)
			synctest.Wait()
			out := <-entry.done
			if !errors.Is(out.err, ErrAckTimeout) {
				t.Fatalf("timeout err = %v, want ErrAckTimeout", out.err)
			}
			if finishes.Load() != 9 {
				t.Fatalf("finishes after timeout = %d, want 9", finishes.Load())
			}
		})
	})
}

func BenchmarkClientInterleavedSendAndRecvAckGuard(b *testing.B) {
	c, err := New(Config{Addr: "127.0.0.1:1", OperationTimeout: 5 * time.Second})
	if err != nil {
		b.Fatalf("New: %v", err)
	}
	defer c.Close()

	var guard writerCancelGuard
	defer guard.detach()

	conn := &stubDeadlineConn{}
	drainCtx, drainCancel := context.WithCancel(context.Background())
	defer drainCancel()
	data := []byte("frame-bytes")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := c.writeDataWithDeadlineWithGuard(drainCtx, conn, data, &guard); err != nil {
			b.Fatal(err)
		}
		sendCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := c.writeDataWithDeadlineWithGuard(sendCtx, conn, data, &guard)
		cancel()
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPendingTrackerAddResolve(b *testing.B) {
	tracker := newPendingTracker()
	defer tracker.close(ErrClosed)
	onFinish := func() {}
	ack := &frame.SendackPacket{
		ClientMsgNo: "msg-1",
		ReasonCode:  frame.ReasonSuccess,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seq := uint64(i + 1)
		entry, err := tracker.addWithFinish(pendingKey{ClientSeq: seq, ClientMsgNo: "msg-1"}, 5*time.Second, onFinish)
		if err != nil {
			b.Fatal(err)
		}
		ack.ClientSeq = seq
		ack.MessageID = int64(seq)
		ack.MessageSeq = seq
		if !tracker.resolve(ack) {
			b.Fatal("resolve returned false")
		}
		<-entry.done
	}
}
