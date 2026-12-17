package multiraft

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.etcd.io/raft/v3/raftpb"
)

// TestTickBatchAndReadWaveCoalescingOptContract defines all failure modes for
// batched idle Slot ticks and non-disruptive tick/idle read-wave holding before
// implementation:
//  1. A periodic tick across multiple idle leader Slots packs all periodic
//     MsgHeartbeat frames into ONE Transport.Send call (instead of one Send per
//     Slot) while incrementing each Slot's tickCount accurately.
//  2. Busy Slots that fail inline ownership safely fall back to markTickPending
//     and scheduler enqueue so no tick is ever lost.
//  3. Periodic ticks MUST NOT shatter an active, non-stalled synchronized
//     ReadBarrier wave; parked callers remain held until the synchronized wave
//     flushes sibling Slots together.
//  4. Tick fallback MUST still rescue a parked nextReadWave when an earlier
//     unconfirmed round's heartbeat was dropped (no active synchronized hold).
//  5. Under sustained coalescing, flushNextReadWaveIfIdle re-arms/holds onto
//     the synchronized cross-Slot wave instead of firing isolated single-Slot
//     ReadIndex rounds, while idle/sequential traffic retains 0ms dispatch.
//  6. Runtime.Close and CloseSlot drain batched ticks cleanly under
//     testing/synctest with zero leaked goroutines or timers.
func TestTickBatchAndReadWaveCoalescingOptContract(t *testing.T) {
	t.Run("batched_idle_tick_packs_multi_slot_heartbeats_into_one_send", func(t *testing.T) {
		nodes := []NodeID{1, 2, 3}
		c := newMultiSlotBatchTestCluster(t, nodes)
		slots := []SlotID{1, 2, 3, 4}
		for _, id := range slots {
			c.bootstrapSlot(t, id, 1, nodes)
		}
		c.waitSlotsIdle(t, slots)

		rt := c.runtimes[1]
		// Reset recordings and drive enough tick passes to trigger one full
		// HeartbeatTick cycle across all 4 idle leader Slots.
		c.resetRecordings(true)
		hbInterval := rt.opts.Raft.HeartbeatTick
		for i := 0; i < hbInterval; i++ {
			rt.runBatchedTickPass()
		}

		recs := c.sendRecords(1)
		multiSlotHeartbeatBatch := false
		heartbeatSends := 0
		for _, rec := range recs {
			seenSlots := make(map[SlotID]struct{})
			for _, env := range rec.envelopes {
				if env.Message.Type == raftpb.MsgHeartbeat {
					seenSlots[env.SlotID] = struct{}{}
				}
			}
			if len(seenSlots) > 0 {
				heartbeatSends++
			}
			if len(seenSlots) == len(slots) {
				multiSlotHeartbeatBatch = true
			}
		}
		if !multiSlotHeartbeatBatch {
			t.Fatalf("expected one Transport.Send carrying MsgHeartbeat for all %d idle leader slots, got %d heartbeat sends (%+v)", len(slots), heartbeatSends, recs)
		}
		if heartbeatSends != 1 {
			t.Fatalf("heartbeat Transport.Send count = %d, want 1 batched send for %d idle slots", heartbeatSends, len(slots))
		}
	})

	t.Run("busy_slot_falls_back_to_scheduler_without_losing_tick", func(t *testing.T) {
		nodes := []NodeID{1, 2, 3}
		c := newMultiSlotBatchTestCluster(t, nodes)
		slots := []SlotID{1, 2}
		for _, id := range slots {
			c.bootstrapSlot(t, id, 1, nodes)
		}
		c.waitSlotsIdle(t, slots)

		rt := c.runtimes[1]
		rt.mu.RLock()
		g1 := rt.slots[1]
		g2 := rt.slots[2]
		rt.mu.RUnlock()

		g1.mu.Lock()
		before1 := g1.tickCount
		g1.mu.Unlock()
		g2.mu.Lock()
		before2 := g2.tickCount
		g2.mu.Unlock()

		// Pin slot 1 as busy via scheduler.tryBegin so tryInlineTick must fall
		// back to markTickPending + scheduler enqueue for slot 1 while still
		// ticking idle slot 2 inline.
		if !rt.scheduler.tryBegin(1) {
			t.Fatal("failed to pin idle slot 1 for busy fallback test")
		}
		rt.runBatchedTickPass()

		g2.mu.Lock()
		after2 := g2.tickCount
		g2.mu.Unlock()
		if after2 <= before2 {
			rt.scheduler.finish(1, true)
			t.Fatalf("idle slot 2 tickCount = %d, want > %d", after2, before2)
		}
		g1.mu.Lock()
		pending1 := g1.tickPending
		g1.mu.Unlock()
		if !pending1 {
			rt.scheduler.finish(1, false)
			t.Fatal("busy slot 1 did not record tickPending fallback")
		}
		// Release slot 1 back to scheduler and confirm worker processes the tick.
		rt.scheduler.finish(1, true)
		waitForCondition(t, func() bool {
			g1.mu.Lock()
			defer g1.mu.Unlock()
			return g1.tickCount > before1 && !g1.tickPending
		})
	})

	t.Run("tick_does_not_shatter_active_non_stalled_synchronized_read_wave", func(t *testing.T) {
		g := newReadBarrierBatchLeader(t)
		rt := &Runtime{
			readWaveWindow: 20 * time.Millisecond,
			readWaveWake:   make(chan struct{}, 1),
		}
		g.runtime = rt

		now := time.Now()
		rt.readWaveMu.Lock()
		rt.readWaveArmed = true
		rt.readWaveDeadline = now.Add(20 * time.Millisecond)
		rt.readWaveSlots = append(rt.readWaveSlots, g)
		rt.readWaveMu.Unlock()

		req := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		if parked, _ := g.tryParkReadBarrierNextWaveWithPacing(req, true, now); !parked {
			t.Fatal("req failed to park into active synchronized wave")
		}

		// Periodic tick arrives 1ms into a 20ms active wave -> must NOT shatter it.
		if g.flushNextReadWaveForTick() {
			t.Fatal("flushNextReadWaveForTick shattered an active non-stalled synchronized wave")
		}
		g.mu.Lock()
		rem := len(g.nextReadWave)
		g.mu.Unlock()
		if rem != 1 {
			t.Fatalf("nextReadWave len = %d, want 1 still parked", rem)
		}

		// Once the parked wave ages past readWaveWindow (stalled), tick fallback
		// MUST flush it so dropped heartbeats can never stall parked callers.
		g.mu.Lock()
		g.nextReadWaveSince = time.Now().Add(-25 * time.Millisecond)
		g.mu.Unlock()
		if !g.flushNextReadWaveForTick() {
			t.Fatal("flushNextReadWaveForTick failed to rescue a stalled parked wave")
		}
		rd := g.rawNode.Ready()
		foundHB := false
		for _, m := range rd.Messages {
			if m.Type == raftpb.MsgHeartbeat && len(m.Context) > 0 {
				foundHB = true
				break
			}
		}
		if !foundHB {
			t.Fatal("stalled tick rescue did not emit a ReadIndex heartbeat")
		}
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, rd)
	})

	t.Run("should_hold_read_wave_rearms_during_sustained_coalescing_window", func(t *testing.T) {
		g := newReadBarrierBatchLeader(t)
		rt := &Runtime{
			readWaveWindow:         10 * time.Millisecond,
			readWaveWake:           make(chan struct{}, 1),
			readWaveLastCoalesced:  true,
			readWaveNextEligibleAt: time.Now().Add(8 * time.Millisecond),
		}
		g.runtime = rt

		// Prior wave just flushed (readWaveArmed=false), but we are still in the
		// sustained coalescing window; flushNextReadWaveIfIdle must hold and re-arm
		// the synchronized wave instead of firing an isolated single-slot ReadIndex.
		req := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		if parked, _ := g.tryParkReadBarrierNextWaveWithPacing(req, true, time.Now()); !parked {
			t.Fatal("req failed to park during sustained coalescing window")
		}
		if g.flushNextReadWaveIfIdle() {
			t.Fatal("flushNextReadWaveIfIdle fired an isolated round instead of re-arming synchronized wave")
		}
		armed, _, _ := rt.readWaveTimerState()
		if !armed {
			t.Fatal("expected synchronized wave to be re-armed when holding under sustained coalescing")
		}
		select {
		case <-rt.readWaveWake:
		default:
			t.Fatal("expected readWaveWake signal when re-arming synchronized wave")
		}
	})

	t.Run("synctest_close_drains_batched_ticks_without_leaks", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rt, err := New(Options{
				NodeID:       1,
				TickInterval: 10 * time.Millisecond,
				Workers:      2,
				Transport:    noopReadBarrierTransport{},
				Raft: RaftOptions{
					ElectionTick:  10,
					HeartbeatTick: 2,
				},
			})
			if err != nil {
				t.Fatalf("New(): %v", err)
			}
			for _, id := range []SlotID{1, 2, 3, 4} {
				if err := rt.BootstrapSlot(context.Background(), BootstrapSlotRequest{
					Slot:     SlotOptions{ID: id, Storage: &internalFakeStorage{}, StateMachine: &internalFakeStateMachine{}},
					Voters:   []NodeID{1},
					Campaign: true,
				}); err != nil {
					t.Fatalf("BootstrapSlot(%d): %v", id, err)
				}
			}
			time.Sleep(50 * time.Millisecond)
			synctest.Wait()

			// Concurrent CloseSlot during active ticks must also join cleanly.
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = rt.CloseSlot(context.Background(), 1)
			}()
			time.Sleep(30 * time.Millisecond)
			wg.Wait()

			if err := rt.Close(); err != nil {
				t.Fatalf("Close(): %v", err)
			}
		})
	})
}
