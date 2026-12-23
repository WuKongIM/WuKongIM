package conn

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/sched"
	"github.com/WuKongIM/WuKongIM/pkg/transport/wire"
)

type blockingReadConn struct {
	mu      sync.Mutex
	closed  bool
	closeCh chan struct{}
}

func newBlockingReadConn() *blockingReadConn {
	return &blockingReadConn{closeCh: make(chan struct{})}
}

func (c *blockingReadConn) Read([]byte) (int, error) {
	<-c.closeCh
	return 0, io.EOF
}

func (c *blockingReadConn) Write(p []byte) (int, error) {
	return len(p), nil
}

func (c *blockingReadConn) Close() error {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.closeCh)
	}
	c.mu.Unlock()
	return nil
}

func (c *blockingReadConn) LocalAddr() net.Addr              { return fakeAddr("local") }
func (c *blockingReadConn) RemoteAddr() net.Addr             { return fakeAddr("remote") }
func (c *blockingReadConn) SetDeadline(time.Time) error      { return nil }
func (c *blockingReadConn) SetReadDeadline(time.Time) error  { return nil }
func (c *blockingReadConn) SetWriteDeadline(time.Time) error { return nil }

func makeRPCOutboundItem(body string) sched.TypedItem[Outbound] {
	return sched.TypedItem[Outbound]{
		Priority: core.PriorityRPC,
		Bytes:    len(body),
		Value: Outbound{
			Kind:     core.FrameKindRPCRequest,
			Priority: core.PriorityRPC,
			Payload:  core.CopyOwnedBuffer([]byte(body)),
		},
	}
}

// TestAdaptiveWriteBurstCoalescingOptContract defines all failure modes for
// zero-alloc adaptive burst write micro-coalescing in Conn.writeLoop before
// implementation:
//  1. Idle and sequential single-caller PriorityRPC writes MUST take the 0us
//     immediate path (writeBurstWarm remains false, zero timer delay).
//  2. Natural multi-frame overlap (len(batch) >= 2) arms adaptive burst mode,
//     coalescing staggered single-frame PriorityRPC/PriorityBulk writes within
//     AdaptiveWriteBurstMaxWait into one batch with 0 steady-state timer allocs.
//  3. PriorityRaft and PriorityControl frames MUST never wait for adaptive
//     coalescing and MUST immediately interrupt an active burst wait via
//     UrgentReady().
//  4. Reaching adaptiveWriteBurstFlushFrames MUST immediately wake an active
//     burst wait via BurstReady() without waiting out AdaptiveWriteBurstMaxWait.
//  5. Hysteresis and idle expiry: 1 quiet single-frame wait dip stays warm
//     (writeBurstQuietStreak == 1); 2 consecutive quiet waits OR exceeding
//     adaptiveWriteBurstIdleWindow MUST exit back to the 0us immediate path.
//  6. Connection shutdown / Close MUST interrupt an active burst wait promptly
//     and dispose writeBatchTimer cleanly (including under testing/synctest).
//  7. Explicit WriteBatchMaxWait > 0 MUST keep existing static coalescing
//     precedence, and negative AdaptiveWriteBurstMaxWait MUST fail validation.
func TestAdaptiveWriteBurstCoalescingOptContract(t *testing.T) {
	t.Run("idle_and_sequential_single_caller_zero_delay", func(t *testing.T) {
		raw, peer := net.Pipe()
		defer peer.Close()

		limits := testLimits()
		limits.WriteBatchMaxWait = 0
		limits.AdaptiveWriteBurstMaxWait = 200 * time.Millisecond

		c := New(raw, Config{Limits: limits}, nil)
		c.Start()
		defer c.Close(nil)

		const seqCount = 20
		started := time.Now()
		for i := 0; i < seqCount; i++ {
			if err := c.Send(context.Background(), Outbound{
				Kind:      core.FrameKindRPCRequest,
				Priority:  core.PriorityRPC,
				ServiceID: 7,
				Payload:   core.CopyOwnedBuffer([]byte("seq")),
			}); err != nil {
				t.Fatalf("Send[%d] error = %v", i, err)
			}
			frame, err := wire.ReadFrame(peer, limits.MaxFrameBodyBytes)
			if err != nil {
				t.Fatalf("ReadFrame[%d] error = %v", i, err)
			}
			frame.Body.Release()
		}
		if elapsed := time.Since(started); elapsed > 100*time.Millisecond {
			t.Fatalf("%d sequential RPC writes took %v with AdaptiveWriteBurstMaxWait=200ms, expected 0us fast path", seqCount, elapsed)
		}
	})

	t.Run("natural_overlap_arms_adaptive_burst_and_coalesces_staggered_rpc", func(t *testing.T) {
		limits := testLimits()
		limits.WriteBatchMaxWait = 0
		limits.AdaptiveWriteBurstMaxWait = 20 * time.Millisecond
		c := New(newDeadlineConn(), Config{Limits: limits}, nil)
		defer func() {
			if c.writeBatchTimer != nil {
				c.writeBatchTimer.Stop()
			}
			c.Close(nil)
		}()

		// Cold state: single RPC item does not wait.
		one := []sched.TypedItem[Outbound]{makeRPCOutboundItem("cold")}
		if delay, adaptive := c.writeBatchWaitDelay(one); delay != 0 || adaptive {
			releaseSchedItems(one)
			t.Fatalf("cold writeBatchWaitDelay = (%v, %v), want (0, false)", delay, adaptive)
		}
		releaseSchedItems(one)

		// Natural overlap (batchFrames >= 2) warms adaptive burst mode.
		c.recordWriteBatchOutcome(2, false)
		if !c.writeBurstWarm {
			t.Fatal("writeBurstWarm = false after natural 2-frame overlap, want true")
		}

		// Warm state: staggered single-frame RPC waits and coalesces sibling arrival.
		first := []sched.TypedItem[Outbound]{makeRPCOutboundItem("one")}
		delay, adaptive := c.writeBatchWaitDelay(first)
		if delay != limits.AdaptiveWriteBurstMaxWait || !adaptive {
			releaseSchedItems(first)
			t.Fatalf("warm writeBatchWaitDelay = (%v, %v), want (%v, true)", delay, adaptive, limits.AdaptiveWriteBurstMaxWait)
		}
		done := make(chan []sched.TypedItem[Outbound], 1)
		go func() {
			batch, _, waited := c.collectAvailableWriteItemsWithDelay(first, nil, delay, adaptive)
			c.recordWriteBatchOutcome(len(batch), waited)
			done <- batch
		}()
		time.Sleep(3 * time.Millisecond)
		if err := c.scheduler.Enqueue(context.Background(), makeRPCOutboundItem("two")); err != nil {
			t.Fatalf("Enqueue sibling error = %v", err)
		}
		select {
		case batch := <-done:
			defer releaseSchedItems(batch)
			if len(batch) != 2 {
				t.Fatalf("coalesced batch len = %d, want 2", len(batch))
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for adaptive burst coalesced batch")
		}
		if !c.writeBurstWarm || c.writeBurstQuietStreak != 0 {
			t.Fatalf("after coalesced batch warm=%v quietStreak=%d, want true/0", c.writeBurstWarm, c.writeBurstQuietStreak)
		}

		// Steady-state pooled timer wait must incur 0 allocs/op after initial creation.
		c.waitForWriteBatchPooled(time.Microsecond, true)
		allocs := testing.AllocsPerRun(50, func() {
			c.waitForWriteBatchPooled(time.Microsecond, true)
		})
		if allocs != 0 {
			t.Fatalf("waitForWriteBatchPooled steady-state allocs = %.1f/op, want 0", allocs)
		}
	})

	t.Run("urgent_frames_never_wait_and_interrupt_active_burst_wait", func(t *testing.T) {
		limits := testLimits()
		limits.WriteBatchMaxWait = 0
		limits.AdaptiveWriteBurstMaxWait = 5 * time.Second
		c := New(newDeadlineConn(), Config{Limits: limits}, nil)
		defer func() {
			if c.writeBatchTimer != nil {
				c.writeBatchTimer.Stop()
			}
			c.Close(nil)
		}()

		c.recordWriteBatchOutcome(2, false)
		for _, prio := range []core.Priority{core.PriorityRaft, core.PriorityControl} {
			item := []sched.TypedItem[Outbound]{{
				Priority: prio,
				Bytes:    3,
				Value: Outbound{
					Kind:     core.FrameKindData,
					Priority: prio,
					Payload:  core.CopyOwnedBuffer([]byte("urg")),
				},
			}}
			delay, adaptive := c.writeBatchWaitDelay(item)
			releaseSchedItems(item)
			if delay != 0 || adaptive {
				t.Fatalf("priority %v writeBatchWaitDelay = (%v, %v), want (0, false)", prio, delay, adaptive)
			}
		}

		// Urgent frame interrupts an active 5s adaptive burst wait immediately.
		first := []sched.TypedItem[Outbound]{makeRPCOutboundItem("rpc")}
		delay, adaptive := c.writeBatchWaitDelay(first)
		if delay != 5*time.Second || !adaptive {
			releaseSchedItems(first)
			t.Fatalf("warm delay = (%v, %v), want (5s, true)", delay, adaptive)
		}
		done := make(chan []sched.TypedItem[Outbound], 1)
		go func() {
			batch, _, _ := c.collectAvailableWriteItemsWithDelay(first, nil, delay, adaptive)
			done <- batch
		}()
		time.Sleep(5 * time.Millisecond)
		if err := c.scheduler.Enqueue(context.Background(), sched.TypedItem[Outbound]{
			Priority: core.PriorityRaft,
			Bytes:    4,
			Value: Outbound{
				Kind:     core.FrameKindData,
				Priority: core.PriorityRaft,
				Payload:  core.CopyOwnedBuffer([]byte("raft")),
			},
		}); err != nil {
			t.Fatalf("Enqueue urgent error = %v", err)
		}
		select {
		case batch := <-done:
			defer releaseSchedItems(batch)
			if len(batch) < 2 {
				t.Fatalf("urgent-interrupted batch len = %d, want >= 2", len(batch))
			}
		case <-time.After(time.Second):
			t.Fatal("urgent frame failed to interrupt 5s adaptive burst wait")
		}
	})

	t.Run("early_flush_threshold_interrupts_burst_wait", func(t *testing.T) {
		limits := testLimits()
		limits.WriteBatchMaxWait = 0
		limits.AdaptiveWriteBurstMaxWait = 5 * time.Second
		c := New(newDeadlineConn(), Config{Limits: limits}, nil)
		defer func() {
			if c.writeBatchTimer != nil {
				c.writeBatchTimer.Stop()
			}
			c.Close(nil)
		}()

		c.recordWriteBatchOutcome(2, false)
		first := []sched.TypedItem[Outbound]{makeRPCOutboundItem("0")}
		delay, adaptive := c.writeBatchWaitDelay(first)
		done := make(chan []sched.TypedItem[Outbound], 1)
		started := time.Now()
		go func() {
			batch, _, _ := c.collectAvailableWriteItemsWithDelay(first, nil, delay, adaptive)
			done <- batch
		}()
		time.Sleep(5 * time.Millisecond)
		for i := 1; i < adaptiveWriteBurstFlushFrames; i++ {
			if err := c.scheduler.Enqueue(context.Background(), makeRPCOutboundItem("x")); err != nil {
				t.Fatalf("Enqueue[%d] error = %v", i, err)
			}
		}
		select {
		case batch := <-done:
			defer releaseSchedItems(batch)
			if len(batch) != adaptiveWriteBurstFlushFrames {
				t.Fatalf("early-flush batch len = %d, want %d", len(batch), adaptiveWriteBurstFlushFrames)
			}
			if elapsed := time.Since(started); elapsed > time.Second {
				t.Fatalf("early-flush took %v with 5s AdaptiveWriteBurstMaxWait", elapsed)
			}
		case <-time.After(time.Second):
			t.Fatal("reaching adaptiveWriteBurstFlushFrames failed to interrupt 5s adaptive burst wait")
		}
	})

	t.Run("hysteresis_and_idle_expiry_exit_burst_mode", func(t *testing.T) {
		limits := testLimits()
		limits.WriteBatchMaxWait = 0
		limits.AdaptiveWriteBurstMaxWait = 350 * time.Microsecond
		c := New(newDeadlineConn(), Config{Limits: limits}, nil)
		defer c.Close(nil)

		one := []sched.TypedItem[Outbound]{makeRPCOutboundItem("one")}
		defer releaseSchedItems(one)

		c.recordWriteBatchOutcome(2, false)
		if !c.writeBurstWarm {
			t.Fatal("expected warm after 2-frame batch")
		}
		// 1st quiet single-frame wait dip stays warm (hysteresis).
		c.recordWriteBatchOutcome(1, true)
		if !c.writeBurstWarm || c.writeBurstQuietStreak != 1 {
			t.Fatalf("after 1 quiet dip warm=%v quietStreak=%d, want true/1", c.writeBurstWarm, c.writeBurstQuietStreak)
		}
		if delay, adaptive := c.writeBatchWaitDelay(one); delay != limits.AdaptiveWriteBurstMaxWait || !adaptive {
			t.Fatalf("after 1 quiet dip delay=(%v,%v), want (%v,true)", delay, adaptive, limits.AdaptiveWriteBurstMaxWait)
		}
		// 2nd consecutive quiet single-frame wait exits back to 0us fast path.
		c.recordWriteBatchOutcome(1, true)
		if c.writeBurstWarm || c.writeBurstQuietStreak != 0 {
			t.Fatalf("after 2 quiet dips warm=%v quietStreak=%d, want false/0", c.writeBurstWarm, c.writeBurstQuietStreak)
		}
		if delay, adaptive := c.writeBatchWaitDelay(one); delay != 0 || adaptive {
			t.Fatalf("after exiting burst mode delay=(%v,%v), want (0,false)", delay, adaptive)
		}

		// Idle expiry independently clears writeBurstWarm without waiting.
		c.recordWriteBatchOutcome(2, false)
		c.writeBurstExpireAt = time.Now().Add(-time.Millisecond)
		if delay, adaptive := c.writeBatchWaitDelay(one); delay != 0 || adaptive {
			t.Fatalf("after idle expiry delay=(%v,%v), want (0,false)", delay, adaptive)
		}
		if c.writeBurstWarm {
			t.Fatal("writeBurstWarm remained true after idle expiry")
		}
	})

	t.Run("shutdown_interrupts_burst_wait_and_synctest_clean_close", func(t *testing.T) {
		limits := testLimits()
		limits.WriteBatchMaxWait = 0
		limits.AdaptiveWriteBurstMaxWait = 5 * time.Second
		c := New(newBlockingReadConn(), Config{Limits: limits}, nil)
		c.recordWriteBatchOutcome(2, false)
		first := []sched.TypedItem[Outbound]{makeRPCOutboundItem("one")}
		delay, adaptive := c.writeBatchWaitDelay(first)
		done := make(chan []sched.TypedItem[Outbound], 1)
		go func() {
			batch, _, _ := c.collectAvailableWriteItemsWithDelay(first, nil, delay, adaptive)
			done <- batch
		}()
		time.Sleep(5 * time.Millisecond)
		c.shutdown(core.ErrStopped)
		select {
		case batch := <-done:
			releaseSchedItems(batch)
		case <-time.After(time.Second):
			t.Fatal("shutdown failed to interrupt 5s adaptive burst wait")
		}
		if c.writeBatchTimer != nil {
			c.writeBatchTimer.Stop()
		}

		// Verify full Conn lifecycle with adaptive burst timer closes cleanly inside synctest bubble.
		synctest.Test(t, func(t *testing.T) {
			raw := newBlockingReadConn()
			lim := testLimits()
			lim.WriteBatchMaxWait = 0
			lim.AdaptiveWriteBurstMaxWait = 20 * time.Millisecond
			sc := New(raw, Config{Limits: lim}, nil)
			// Enqueue 2 frames before Start so the first writeLoop batch has len>=2 and arms burst mode.
			if err := sc.Send(context.Background(), Outbound{
				Kind:      core.FrameKindRPCRequest,
				Priority:  core.PriorityRPC,
				ServiceID: 7,
				Payload:   core.CopyOwnedBuffer([]byte("a")),
			}); err != nil {
				t.Fatalf("Send(a): %v", err)
			}
			if err := sc.Send(context.Background(), Outbound{
				Kind:      core.FrameKindRPCRequest,
				Priority:  core.PriorityRPC,
				ServiceID: 7,
				Payload:   core.CopyOwnedBuffer([]byte("b")),
			}); err != nil {
				t.Fatalf("Send(b): %v", err)
			}
			sc.Start()
			synctest.Wait()
			// Now send 1 frame to enter the 20ms adaptive burst timer wait, then close immediately.
			if err := sc.Send(context.Background(), Outbound{
				Kind:      core.FrameKindRPCRequest,
				Priority:  core.PriorityRPC,
				ServiceID: 7,
				Payload:   core.CopyOwnedBuffer([]byte("c")),
			}); err != nil {
				t.Fatalf("Send(c): %v", err)
			}
			synctest.Wait()
			sc.Close(nil)
		})
	})

	t.Run("explicit_static_write_batch_wait_takes_precedence_and_negative_rejected", func(t *testing.T) {
		limits := testLimits()
		limits.WriteBatchMaxWait = 2 * time.Millisecond
		limits.AdaptiveWriteBurstMaxWait = 50 * time.Millisecond
		c := New(newDeadlineConn(), Config{Limits: limits}, nil)
		defer c.Close(nil)

		one := []sched.TypedItem[Outbound]{makeRPCOutboundItem("static")}
		defer releaseSchedItems(one)
		delay, adaptive := c.writeBatchWaitDelay(one)
		if delay != 2*time.Millisecond || adaptive {
			t.Fatalf("static precedence delay = (%v, %v), want (2ms, false)", delay, adaptive)
		}

		bad := testLimits()
		bad.AdaptiveWriteBurstMaxWait = -time.Microsecond
		if err := bad.Validate(); !errors.Is(err, core.ErrInvalidConfig) {
			t.Fatalf("negative AdaptiveWriteBurstMaxWait Validate() = %v, want ErrInvalidConfig", err)
		}
	})
}
