package gnet

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
)

// TestLoopOutboundAdaptiveBurstOptContract defines all failure modes for
// adaptive EventLoop outbound burst coalescing and OnTraffic piggyback draining
// before implementation:
//  1. Idle/low-rate fast path (0us delay): initial write on an
//     enableBurstCoalescing queue triggers AsyncWrite immediately without arming
//     any timer.
//  2. Sustained burst mode: after >= loopOutboundBurstMinStreak consecutive
//     drains within loopOutboundBurstGap, writes arm the reusable burst timer
//     (0 immediate AsyncWrite), coalesce sequential writes across connections,
//     and flush immediately in one anchor once loopOutboundBurstFlushCount is
//     reached or when the timer fires, preserving strict per-connection FIFO.
//  3. OnTraffic piggyback drain: drainTimerPendingOnLoop() drains all
//     timer-queued items directly via raw.Write with 0 AsyncWrite calls when
//     timerArmed && !anchorInFlight, and is a strict no-op when anchorInFlight
//     is true (never reordering ahead of an in-flight anchor).
//  4. Close safety: q.close() stops armed timers cleanly without post-close fires.
//  5. Real loopback TCP engineGroup burst traffic delivers 100% of frames in
//     exact byte order under -race.
func TestLoopOutboundAdaptiveBurstOptContract(t *testing.T) {
	t.Run("idle_immediate_then_sustained_burst_coalesce_and_ontraffic_piggyback", func(t *testing.T) {
		q := &loopOutboundQueue{enableBurstCoalescing: true}
		defer q.close()

		rawA := &loopBatchTestConn{}
		rawB := &loopBatchTestConn{}
		stateA := &connState{raw: rawA, mode: connModeTCP, loopOutbound: q}
		stateB := &connState{raw: rawB, mode: connModeTCP, loopOutbound: q}
		rawA.SetContext(stateA)
		rawB.SetContext(stateB)
		scA := &stateConn{state: stateA}
		scB := &stateConn{state: stateB}

		// 1. First two drains build burstStreak cleanly via immediate 0us anchors.
		for i := range loopOutboundBurstMinStreak {
			if err := scA.WriteOwned([]byte(fmt.Sprintf("warm-%d", i)), nil); err != nil {
				t.Fatalf("warm write %d: %v", i, err)
			}
			if rawA.asyncWriteCount() != i+1 {
				t.Fatalf("warm write %d asyncWrites = %d, want %d (0us immediate fast path)", i, rawA.asyncWriteCount(), i+1)
			}
			if !rawA.flushNextAsyncCB(nil) {
				t.Fatalf("warm write %d missing async callback", i)
			}
		}

		// 2. Now sustained burst mode is active: writes arm timer with 0 immediate AsyncWrite.
		baseAsyncA := rawA.asyncWriteCount()
		relA := &countingPayloadReleaser{}
		relB := &countingPayloadReleaser{}
		if err := scA.WriteOwned([]byte("piggy-a1"), relA); err != nil {
			t.Fatalf("piggy-a1: %v", err)
		}
		if err := scB.WriteOwned([]byte("piggy-b1"), relB); err != nil {
			t.Fatalf("piggy-b1: %v", err)
		}
		if err := scA.WriteOwned([]byte("piggy-a2"), relA); err != nil {
			t.Fatalf("piggy-a2: %v", err)
		}
		if rawA.asyncWriteCount() != baseAsyncA || rawB.asyncWriteCount() != 0 {
			t.Fatalf("burst writes triggered immediate AsyncWrite: A=%d (base=%d) B=%d", rawA.asyncWriteCount(), baseAsyncA, rawB.asyncWriteCount())
		}
		if !q.hasTimerPending.Load() {
			t.Fatal("expected hasTimerPending=true while burst timer is armed")
		}

		// 3. OnTraffic piggyback drains ALL 3 items directly via raw.Write with 0 AsyncWrite calls!
		q.drainTimerPendingOnLoop()
		if q.hasTimerPending.Load() {
			t.Fatal("hasTimerPending must be false after drainTimerPendingOnLoop")
		}
		if rawA.asyncWriteCount() != baseAsyncA || rawB.asyncWriteCount() != 0 {
			t.Fatalf("OnTraffic piggyback drain should incur 0 AsyncWrite calls: A=%d B=%d", rawA.asyncWriteCount(), rawB.asyncWriteCount())
		}
		if relA.count.Load() != 2 || relB.count.Load() != 1 {
			t.Fatalf("releasers A=%d B=%d, want 2 and 1", relA.count.Load(), relB.count.Load())
		}
		gotA := rawA.writtenPayloads()
		if string(gotA[len(gotA)-2]) != "piggy-a1" || string(gotA[len(gotA)-1]) != "piggy-a2" {
			t.Fatalf("FIFO mismatch on A: %q", gotA)
		}
		gotB := rawB.writtenPayloads()
		if len(gotB) != 1 || string(gotB[0]) != "piggy-b1" {
			t.Fatalf("FIFO mismatch on B: %q", gotB)
		}

		// 4. Threshold flush: submitting loopOutboundBurstFlushCount items flushes immediately
		//    via ONE single AsyncWrite anchor (even if head belongs to another connection!).
		for i := range loopOutboundBurstFlushCount {
			target := scA
			if i == loopOutboundBurstFlushCount-1 {
				target = scB // last submit triggers anchor belonging to stateA!
			}
			if err := target.WriteOwned([]byte(fmt.Sprintf("thresh-%02d", i)), nil); err != nil {
				t.Fatalf("thresh-%02d: %v", i, err)
			}
		}
		if rawA.asyncWriteCount() != baseAsyncA+1 {
			t.Fatalf("threshold flush asyncWrites on A = %d, want %d", rawA.asyncWriteCount(), baseAsyncA+1)
		}
		// While anchorInFlight is true, drainTimerPendingOnLoop MUST be a no-op (strict FIFO).
		q.drainTimerPendingOnLoop()
		if !rawA.flushNextAsyncCB(nil) {
			t.Fatal("expected anchor callback from threshold flush")
		}

		// 5. Timer fire flush: single burst item flushes automatically when timer expires.
		baseAsyncA2 := rawA.asyncWriteCount()
		if err := scA.WriteOwned([]byte("timer-fired"), nil); err != nil {
			t.Fatalf("timer-fired: %v", err)
		}
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			if rawA.asyncWriteCount() > baseAsyncA2 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		if rawA.asyncWriteCount() != baseAsyncA2+1 {
			t.Fatalf("timer did not fire anchor AsyncWrite: got %d want %d", rawA.asyncWriteCount(), baseAsyncA2+1)
		}
		_ = rawA.flushNextAsyncCB(nil)

		// 6. Close stops any armed timer cleanly.
		if err := scA.WriteOwned([]byte("after-close-cancel"), nil); err != nil {
			t.Fatalf("after-close-cancel: %v", err)
		}
		q.close()
		if q.hasTimerPending.Load() {
			t.Fatal("hasTimerPending must be false after close")
		}
	})

	t.Run("real_loopback_tcp_sustained_burst_under_race", func(t *testing.T) {
		const (
			numConns     = 4
			msgsPerConn  = 64
			payloadBytes = 32
		)
		var (
			mu    sync.Mutex
			conns []transport.Conn
			ready = make(chan struct{}, numConns)
		)
		handler := &callbackConnHandler{
			onOpen: func(c transport.Conn) error {
				mu.Lock()
				conns = append(conns, c)
				mu.Unlock()
				ready <- struct{}{}
				return nil
			},
			onData: func(_ transport.Conn, _ []byte) error {
				return nil
			},
		}
		group := newEngineGroupWithOptions([]transport.ListenerSpec{{
			Options: transport.ListenerOptions{
				Name:             "tcp-adaptive-burst-test",
				Network:          "tcp",
				Address:          "127.0.0.1:0",
				MaxOutboundBytes: 4 << 20,
			},
			Handler: handler,
		}}, Options{})
		rt := group.runtimes[0]
		if err := group.start(rt); err != nil {
			t.Fatalf("group.start: %v", err)
		}
		defer func() { _ = group.stop(rt) }()

		clients := make([]net.Conn, numConns)
		for i := range clients {
			c, err := net.DialTimeout("tcp", rt.addr(), 2*time.Second)
			if err != nil {
				t.Fatalf("Dial %d: %v", i, err)
			}
			clients[i] = c
			defer func() { _ = c.Close() }()
			// Send a non-PROXY preface byte so proxyHandshake completes and
			// invokes OnOpen in deterministic dial order.
			if _, err := c.Write([]byte("X")); err != nil {
				t.Fatalf("client %d preface write: %v", i, err)
			}
			select {
			case <-ready:
			case <-time.After(3 * time.Second):
				t.Fatalf("timed out waiting for server conn %d open", i)
			}
		}

		// Concurrently push inbound traffic (exercising OnTraffic piggyback)
		// and outbound bursts across all connections.
		var wg sync.WaitGroup
		for idx := range numConns {
			client := clients[idx]
			mu.Lock()
			srv := conns[idx]
			mu.Unlock()
			wg.Add(2)
			go func(id int, sc transport.Conn) {
				defer wg.Done()
				for m := range msgsPerConn {
					msg := fmt.Sprintf("c%02d-m%04d-0123456789abcdefghijkl", id, m)[:payloadBytes]
					if err := sc.Write([]byte(msg)); err != nil {
						t.Errorf("server write c%d m%d: %v", id, m, err)
						return
					}
					if m%4 == 0 {
						_, _ = clients[id].Write([]byte("ping"))
					}
				}
			}(idx, srv)
			go func(id int, nc net.Conn) {
				defer wg.Done()
				wantTotal := msgsPerConn * payloadBytes
				got := make([]byte, wantTotal)
				_ = nc.SetReadDeadline(time.Now().Add(5 * time.Second))
				if _, err := io.ReadFull(nc, got); err != nil {
					t.Errorf("client %d ReadFull: %v", id, err)
					return
				}
				var expected bytes.Buffer
				for m := range msgsPerConn {
					expected.WriteString(fmt.Sprintf("c%02d-m%04d-0123456789abcdefghijkl", id, m)[:payloadBytes])
				}
				if !bytes.Equal(got, expected.Bytes()) {
					t.Errorf("client %d received out-of-order or corrupted bytes", id)
				}
			}(idx, client)
		}
		wg.Wait()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = ctx
	})

	t.Run("multi_loop_inter_write_gap_stays_coalesced_and_idle_resets", func(t *testing.T) {
		if loopOutboundBurstGap < 10*time.Millisecond {
			t.Fatalf("loopOutboundBurstGap = %s, want >= 10ms for multi-EventLoop sustained bursts", loopOutboundBurstGap)
		}
		if loopOutboundBurstWindow < time.Millisecond {
			t.Fatalf("loopOutboundBurstWindow = %s, want >= 1ms", loopOutboundBurstWindow)
		}
		q := &loopOutboundQueue{enableBurstCoalescing: true}
		defer q.close()

		rawA := &loopBatchTestConn{}
		stateA := &connState{raw: rawA, mode: connModeTCP, loopOutbound: q}
		rawA.SetContext(stateA)
		scA := &stateConn{state: stateA}

		// Warm burst streak, then simulate a 3ms inter-drain gap (typical ~300 writes/s/loop).
		for i := range loopOutboundBurstMinStreak {
			if err := scA.WriteOwned([]byte(fmt.Sprintf("gap-warm-%d", i)), nil); err != nil {
				t.Fatalf("gap-warm-%d: %v", i, err)
			}
			if !rawA.flushNextAsyncCB(nil) {
				t.Fatalf("gap-warm-%d missing async callback", i)
			}
		}
		q.mu.Lock()
		q.lastDrainAt = time.Now().Add(-3 * time.Millisecond)
		q.mu.Unlock()

		baseAsync := rawA.asyncWriteCount()
		if err := scA.WriteOwned([]byte("gap-coalesced"), nil); err != nil {
			t.Fatalf("gap-coalesced: %v", err)
		}
		if rawA.asyncWriteCount() != baseAsync || !q.hasTimerPending.Load() {
			t.Fatalf("expected 3ms inter-drain gap to stay in burst coalescing mode (asyncWrites=%d base=%d timerPending=%v)",
				rawA.asyncWriteCount(), baseAsync, q.hasTimerPending.Load())
		}
		q.drainTimerPendingOnLoop()

		// Idle gap strictly beyond loopOutboundBurstGap must return to 0us immediate anchor.
		q.mu.Lock()
		q.lastDrainAt = time.Now().Add(-(loopOutboundBurstGap + 2*time.Millisecond))
		q.mu.Unlock()
		if err := scA.WriteOwned([]byte("idle-immediate"), nil); err != nil {
			t.Fatalf("idle-immediate: %v", err)
		}
		if rawA.asyncWriteCount() != baseAsync+1 {
			t.Fatalf("idle write after gap > %s did not dispatch immediately (asyncWrites=%d want %d)",
				loopOutboundBurstGap, rawA.asyncWriteCount(), baseAsync+1)
		}
		_ = rawA.flushNextAsyncCB(nil)
	})
}
