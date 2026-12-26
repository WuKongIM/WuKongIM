package multiraft

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.etcd.io/raft/v3/raftpb"
)

func firstTestReadIndexHeartbeatCtx(t *testing.T, msgs []raftpb.Message) []byte {
	t.Helper()
	for _, m := range msgs {
		if m.Type == raftpb.MsgHeartbeat && len(m.Context) > 0 {
			return m.Context
		}
	}
	t.Fatal("expected ReadIndex MsgHeartbeat with non-empty Context")
	return nil
}

// TestReadBarrierSingleSlotSequentialNoWaveTrapContract defines all failure
// modes where single-Slot ReadBarrier point-read loops (such as conversation
// sync hidden-candidate replenishment issuing 1 multi-Slot ReadBarriers page
// followed by N sequential single-Slot ReadBarrier point reads across 8
// concurrent workers) could self-sustainably trap into N * readWaveWindow
// artificial latency amplification:
//  1. After a coalesced cross-Slot wave enters phase-lock idle grace
//     (readWaveLastCoalesced=true, readWaveArmed=false), multi-Slot
//     shouldParkIntoReadWave MUST remain true within the 3x grace window,
//     whereas single-Slot shouldJoinArmedReadWave MUST return false unless a
//     synchronized wave is actually armed right now.
//  2. Single-Slot callers piggybacking onto nextReadWave solely behind an
//     in-flight ReadIndex round (!allowPacedWave, readWaveArmed=false) MUST NOT
//     arm readWaveArmed and MUST flush immediately upon Round 1 confirmation
//     (flushNextReadWaveIfIdle) instead of re-arming a new wave window from
//     phase-lock idle grace.
//  3. Concurrent workers executing 1 multi-Slot ReadBarriers round followed by
//     30 sequential single-Slot ReadBarrier rounds under a 15ms wave window
//     MUST complete without trapping into 30 * 15ms = 450ms+ per-worker loops,
//     while an explicitly armed wave still parks single-Slot arrivals cleanly.
func TestReadBarrierSingleSlotSequentialNoWaveTrapContract(t *testing.T) {
	t.Run("single_slot_joins_only_armed_wave_and_never_rearms_from_idle_grace", func(t *testing.T) {
		const window = 10 * time.Millisecond
		rt := &Runtime{
			readWaveWindow:  window,
			readWaveWake:    make(chan struct{}, 1),
			readWaveFlushCh: make(chan struct{}, 1),
		}
		now := time.Now()
		rt.recordReadWaveFlushOutcome(true, now)

		// Inside 3x idle grace with readWaveArmed == false:
		// multi-Slot callers stay phase-locked, single-Slot point reads do NOT re-arm.
		probeAt := now.Add(2 * time.Millisecond)
		if !rt.shouldParkIntoReadWave(probeAt) {
			t.Fatal("multi-Slot shouldParkIntoReadWave = false inside phase-lock grace, want true")
		}
		if rt.shouldJoinArmedReadWave(probeAt) {
			t.Fatal("single-Slot shouldJoinArmedReadWave = true when readWaveArmed is false, want false")
		}

		// Once a wave is armed, single-Slot point reads DO join that open wave.
		rt.armReadWaveForTest(now.Add(window))
		if !rt.shouldJoinArmedReadWave(probeAt) {
			t.Fatal("single-Slot shouldJoinArmedReadWave = false while wave is armed, want true")
		}
	})

	t.Run("inflight_single_slot_piggyback_flushes_immediately_on_confirm_without_rearming_grace", func(t *testing.T) {
		const window = 50 * time.Millisecond
		g := newReadBarrierBatchLeader(t)
		rt := &Runtime{
			readWaveWindow:  window,
			readWaveWake:    make(chan struct{}, 1),
			readWaveFlushCh: make(chan struct{}, 1),
		}
		g.runtime = rt

		// Seed Runtime into active phase-lock idle grace (armed=false).
		now := time.Now()
		rt.recordReadWaveFlushOutcome(true, now)

		// Start Round 1 on Slot g.
		r1 := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		g.issueReadBarrier(r1)
		rd1 := g.rawNode.Ready()
		hbCtx := firstTestReadIndexHeartbeatCtx(t, rd1.Messages)
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, rd1)

		// Single-Slot r2 (ownerBatch == nil) arrives while Round 1 is unconfirmed.
		r2 := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		allowPaced := rt.shouldJoinArmedReadWave(now.Add(time.Millisecond))
		if allowPaced {
			t.Fatal("shouldJoinArmedReadWave unexpectedly true while disarmed")
		}
		parked, _ := g.tryParkReadBarrierNextWaveWithPacing(r2, allowPaced, now.Add(time.Millisecond))
		if !parked {
			t.Fatal("r2 failed to park behind in-flight Round 1")
		}

		// Confirm Round 1: flushNextReadWaveIfIdle MUST flush single-Slot r2
		// immediately instead of re-arming a 50ms wave hold from phase-lock grace.
		if err := g.rawNode.Step(raftpb.Message{
			Type:    raftpb.MsgHeartbeatResp,
			From:    2,
			To:      1,
			Term:    g.status.Term,
			Context: hbCtx,
		}); err != nil {
			t.Fatal(err)
		}
		confirmed1 := g.rawNode.Ready()
		g.durableAppliedIndex = g.rawNode.BasicStatus().Commit
		g.acceptReadStates(confirmed1.ReadStates)
		if !g.flushNextReadWaveIfIdle() {
			t.Fatal("flushNextReadWaveIfIdle held single-Slot piggyback instead of flushing immediately")
		}
		finishReadBarrierFixtureReady(t, g.rawNode, g.storageView.memory.MemoryStorage, confirmed1)
		if armed, _, _ := rt.readWaveTimerState(); armed {
			t.Fatal("single-Slot in-flight piggyback flush unexpectedly armed readWave timer")
		}
	})

	t.Run("concurrent_multi_slot_prefix_plus_sequential_single_slot_loop_avoids_bistable_trap", func(t *testing.T) {
		nodes := []NodeID{1, 2, 3}
		c := newMultiSlotBatchTestCluster(t, nodes)
		slots := []SlotID{1, 2, 3, 4}
		for _, id := range slots {
			c.bootstrapSlot(t, id, 1, nodes)
		}
		c.waitSlotsIdle(t, slots)

		// Use a 15ms wave window: if 30 sequential single-Slot rounds trap into
		// paced waves after the initial 4-Slot ReadBarriers overlap, each worker
		// pass takes >= 30 * 15ms = 450ms (2 passes >= 900ms). Without the trap,
		// each pass takes 1 wave (<= 15ms) + 30 inline single-Slot barriers (< 30ms).
		const testWindow = 15 * time.Millisecond
		const sequentialSingleRounds = 30
		const passesPerWorker = 2
		const workers = 8
		c.runtimes[1].setReadBarrierWaveWindowForTest(testWindow)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		var (
			wg      sync.WaitGroup
			startCh = make(chan struct{})
			errCh   = make(chan error, workers)
			maxPass atomic.Int64
		)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				<-startCh
				for pass := 0; pass < passesPerWorker; pass++ {
					passStart := time.Now()
					// Round 0: multi-Slot ReadBarriers across all 4 Slots (seeds phase-lock).
					for _, err := range c.runtimes[1].ReadBarriers(ctx, slots) {
						if err != nil {
							errCh <- err
							return
						}
					}
					// Rounds 1..30: sequential single-Slot point ReadBarriers.
					for r := 0; r < sequentialSingleRounds; r++ {
						slotID := slots[(worker+r)%len(slots)]
						if err := c.runtimes[1].ReadBarrier(ctx, slotID); err != nil {
							errCh <- err
							return
						}
					}
					dur := time.Since(passStart).Nanoseconds()
					for {
						cur := maxPass.Load()
						if dur <= cur || maxPass.CompareAndSwap(cur, dur) {
							break
						}
					}
				}
			}(w)
		}
		close(startCh)
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("worker barrier error: %v", err)
		}

		worstPass := time.Duration(maxPass.Load())
		// Trapped behavior takes >= 450ms per pass; untrapped completes well under 220ms even on 2-vCPU CI.
		if worstPass >= 250*time.Millisecond {
			t.Fatalf("worst worker pass took %v (>= 250ms), single-Slot sequential loop trapped into %v paced waves", worstPass, testWindow)
		}
	})
}
