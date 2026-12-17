package multiraft

import (
	"context"
	"encoding/binary"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"go.etcd.io/raft/v3/raftpb"
)

type monotonicApplyStateMachine struct {
	mu      sync.Mutex
	applied uint64
}

func (m *monotonicApplyStateMachine) Apply(_ context.Context, cmd Command) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(cmd.Data) == 8 {
		v := binary.BigEndian.Uint64(cmd.Data)
		if v > m.applied {
			m.applied = v
		}
	}
	return nil, nil
}

func (m *monotonicApplyStateMachine) Snapshot(context.Context) (Snapshot, error) {
	return Snapshot{}, nil
}

func (m *monotonicApplyStateMachine) Restore(context.Context, Snapshot) error {
	return nil
}

func (m *monotonicApplyStateMachine) value() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.applied
}

// TestReadBarrierSynchronizedWaveOptContract defines all failure modes for
// runtime-wide synchronized cross-Slot ReadBarrier wave pacing and single-Slot
// inline ReadBarrier before implementation:
//  1. Sustained mixed single-Slot ReadBarrier and multi-Slot ReadBarriers
//     arrivals across multiple leader Slots coalesce onto synchronized cross-Slot
//     waves, dramatically reducing Transport.Send frames and Raft ReadIndex
//     heartbeats while packing sibling Slots into shared peer batches.
//  2. Strict linearizability holds under active paced waves: a ReadBarrier
//     started after a committed Propose MUST NOT return before durable apply of
//     that write (never reuses an earlier ReadState).
//  3. Idle and purely sequential single-caller ReadBarrier loops take the 0ms
//     immediate fast path without artificial pacing stalls.
//  4. Early flush threshold (readBarrierWaveFlushThreshold), mid-wave caller
//     cancellation, leadership loss / term change while parked, busy-Slot
//     fallback without waiting for Tick, and clean Runtime.Close under
//     testing/synctest all behave deterministically with zero leaks.
func TestReadBarrierSynchronizedWaveOptContract(t *testing.T) {
	t.Run("coalesces_sustained_mixed_barriers_across_slots_into_batched_waves", func(t *testing.T) {
		nodes := []NodeID{1, 2, 3}
		c := newMultiSlotBatchTestCluster(t, nodes)
		slots := []SlotID{1, 2, 3, 4}
		for _, id := range slots {
			c.bootstrapSlot(t, id, 1, nodes)
		}
		c.waitSlotsIdle(t, slots)

		// Exercise a bounded wave window with sustained concurrent single-Slot
		// and multi-Slot barriers; the leader must pack multi-Slot heartbeats
		// together and keep total Transport.Send calls far below total barriers.
		c.runtimes[1].setReadBarrierWaveWindowForTest(6 * time.Millisecond)
		c.resetRecordings(true)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var (
			ready        sync.WaitGroup
			wg           sync.WaitGroup
			start        = make(chan struct{})
			totalOps     atomic.Int64
			errCh        = make(chan error, 32)
			workerCounts = 12
		)
		var stopAt atomic.Int64
		ready.Add(workerCounts)
		for w := 0; w < workerCounts; w++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				ready.Done()
				<-start
				iter := 0
				for time.Now().UnixNano() < stopAt.Load() {
					iter++
					if worker%3 == 0 {
						errs := c.runtimes[1].ReadBarriers(ctx, slots)
						for _, err := range errs {
							if err != nil {
								select {
								case errCh <- err:
								default:
								}
								return
							}
						}
						totalOps.Add(int64(len(slots)))
					} else {
						if err := c.runtimes[1].ReadBarrier(ctx, slots[(worker+iter)%len(slots)]); err != nil {
							select {
							case errCh <- err:
							default:
							}
							return
						}
						totalOps.Add(1)
					}
					runtime.Gosched()
				}
			}(w)
		}
		ready.Wait()
		c.resetRecordings(true)
		loopStarted := time.Now()
		stopAt.Store(loopStarted.Add(90 * time.Millisecond).UnixNano())
		close(start)
		wg.Wait()
		elapsed := time.Since(loopStarted)
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent ReadBarrier(s) failed: %v", err)
		}

		recs := c.sendRecords(1)
		ops := totalOps.Load()
		if ops < 40 {
			t.Fatalf("too few barrier operations executed (%d) to validate coalescing", ops)
		}
		hbRounds := 0
		multiSlotBatches := 0
		for _, rec := range recs {
			seenSlots := make(map[SlotID]struct{})
			for _, env := range rec.envelopes {
				if env.Message.Type == raftpb.MsgHeartbeat && len(env.Message.Context) > 0 {
					seenSlots[env.SlotID] = struct{}{}
				}
			}
			if len(seenSlots) > 0 {
				hbRounds += len(seenSlots)
			}
			if len(seenSlots) >= 2 {
				multiSlotBatches++
			}
		}
		// With a 6ms synchronized wave window (scaling with actual elapsed wall
		// time on loaded CI runners), leader Transport.Send calls must remain
		// bounded far below total barrier ops and carry sibling slots together.
		maxSends := max(60, int(elapsed/(6*time.Millisecond))*4+30)
		if len(recs) > maxSends || int64(len(recs))*3 >= ops {
			t.Fatalf("leader Transport.Send calls = %d for %d barrier ops in %s (hbRounds=%d), expected synchronized cross-slot wave pacing <= %d and < ops/3", len(recs), ops, elapsed, hbRounds, maxSends)
		}
		if multiSlotBatches == 0 {
			t.Fatalf("multiSlotBatches = 0 out of %d sends for %d ops, expected cross-slot heartbeat batching", len(recs), ops)
		}
		if int64(hbRounds)*2 >= ops {
			t.Fatalf("hbRounds = %d for %d barrier ops, expected >=2x per-slot ReadIndex coalescing", hbRounds, ops)
		}
	})

	t.Run("strict_linearizability_after_propose_during_active_paced_waves", func(t *testing.T) {
		nodes := []NodeID{1, 2, 3}
		c := newMultiSlotBatchTestCluster(t, nodes)
		sms := make(map[NodeID]*monotonicApplyStateMachine, len(nodes))
		for _, id := range nodes {
			sm := &monotonicApplyStateMachine{}
			sms[id] = sm
			if err := c.runtimes[id].BootstrapSlot(context.Background(), BootstrapSlotRequest{
				Slot: SlotOptions{
					ID:           1,
					Storage:      &internalFakeStorage{},
					StateMachine: sm,
				},
				Voters:   nodes,
				Campaign: id == 1,
			}); err != nil {
				t.Fatalf("BootstrapSlot(node=%d): %v", id, err)
			}
		}
		waitForCondition(t, func() bool {
			st, err := c.runtimes[1].Status(1)
			return err == nil && st.Role == RoleLeader && st.CommitIndex > 0 && st.AppliedIndex >= st.CommitIndex
		})
		c.runtimes[1].setReadBarrierWaveWindowForTest(5 * time.Millisecond)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Background concurrent barriers keep synchronized wave pacing active.
		bgDone := make(chan struct{})
		var bgWG sync.WaitGroup
		for w := 0; w < 4; w++ {
			bgWG.Add(1)
			go func() {
				defer bgWG.Done()
				for {
					select {
					case <-bgDone:
						return
					default:
						_ = c.runtimes[1].ReadBarrier(ctx, 1)
					}
				}
			}()
		}
		defer func() {
			close(bgDone)
			bgWG.Wait()
		}()

		var payload [8]byte
		for seq := uint64(1); seq <= 12; seq++ {
			binary.BigEndian.PutUint64(payload[:], seq)
			fut, err := c.runtimes[1].Propose(ctx, 1, proposalPayload(0, payload[:]))
			if err != nil {
				t.Fatalf("Propose(%d): %v", seq, err)
			}
			if _, err := fut.Wait(ctx); err != nil {
				t.Fatalf("Propose(%d).Wait: %v", seq, err)
			}
			if err := c.runtimes[1].ReadBarrier(ctx, 1); err != nil {
				t.Fatalf("ReadBarrier after Propose(%d): %v", seq, err)
			}
			if got := sms[1].value(); got < seq {
				t.Fatalf("linearizability violation: ReadBarrier returned with applied=%d < committed=%d", got, seq)
			}
		}
	})

	t.Run("sequential_single_caller_uses_zero_delay_idle_fast_path", func(t *testing.T) {
		nodes := []NodeID{1, 2, 3}
		c := newMultiSlotBatchTestCluster(t, nodes)
		c.bootstrapSlot(t, 1, 1, nodes)
		c.waitSlotsIdle(t, []SlotID{1})

		// Deliberately set a very large pacing window (200ms) so any unintended
		// sequential pacing would immediately blow past the elapsed bound.
		c.runtimes[1].setReadBarrierWaveWindowForTest(200 * time.Millisecond)

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		started := time.Now()
		for i := 0; i < 20; i++ {
			if err := c.runtimes[1].ReadBarrier(ctx, 1); err != nil {
				t.Fatalf("sequential ReadBarrier[%d]: %v", i, err)
			}
		}
		if elapsed := time.Since(started); elapsed > 150*time.Millisecond {
			t.Fatalf("20 sequential ReadBarriers took %v (window=200ms), expected immediate idle fast path without pacing delay", elapsed)
		}
	})

	t.Run("early_flush_threshold_cancellation_stepdown_busy_fallback_and_synctest", func(t *testing.T) {
		// 1. Early flush threshold: reaching readBarrierWaveFlushThreshold flushes
		// immediately instead of waiting for a 5s wave window.
		nodes := []NodeID{1, 2, 3}
		c := newMultiSlotBatchTestCluster(t, nodes)
		c.bootstrapSlot(t, 1, 1, nodes)
		c.waitSlotsIdle(t, []SlotID{1})
		c.runtimes[1].setReadBarrierWaveWindowForTest(5 * time.Second)

		// Force paced window open on runtime 1, then launch readBarrierWaveFlushThreshold
		// concurrent barriers; all must flush immediately without waiting 5s.
		c.runtimes[1].armReadWaveForTest(time.Now().Add(5 * time.Second))
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var wg sync.WaitGroup
		errCh := make(chan error, readBarrierWaveFlushThreshold)
		started := time.Now()
		for i := 0; i < readBarrierWaveFlushThreshold; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := c.runtimes[1].ReadBarrier(ctx, 1); err != nil {
					errCh <- err
				}
			}()
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("early-flush ReadBarrier error: %v", err)
		}
		if elapsed := time.Since(started); elapsed > time.Second {
			t.Fatalf("early-flush threshold waited %v (window=5s)", elapsed)
		}

		// 2. Mid-wave cancellation wakes immediately without disturbing siblings.
		c.waitSlotsIdle(t, []SlotID{1})
		c.runtimes[1].armReadWaveForTest(time.Now().Add(5 * time.Second))
		cancelCtx, cancelOne := context.WithCancel(context.Background())
		canceledDone := make(chan error, 1)
		go func() {
			canceledDone <- c.runtimes[1].ReadBarrier(cancelCtx, 1)
		}()
		waitForCondition(t, func() bool {
			c.runtimes[1].mu.RLock()
			g := c.runtimes[1].slots[1]
			c.runtimes[1].mu.RUnlock()
			g.mu.Lock()
			n := len(g.nextReadWave)
			g.mu.Unlock()
			return n == 1
		})
		cancelOne()
		select {
		case err := <-canceledDone:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled parked barrier err = %v, want context.Canceled", err)
			}
		case <-time.After(time.Second):
			t.Fatal("canceled parked barrier did not wake promptly")
		}

		// 3. Term change / leadership loss fails parked wave callers immediately.
		c.runtimes[1].mu.RLock()
		g1 := c.runtimes[1].slots[1]
		c.runtimes[1].mu.RUnlock()
		g1.mu.Lock()
		beforeWave := len(g1.nextReadWave)
		g1.mu.Unlock()
		c.runtimes[1].armReadWaveForTest(time.Now().Add(5 * time.Second))
		parkedDone := make(chan error, 1)
		go func() {
			parkedDone <- c.runtimes[1].ReadBarrier(context.Background(), 1)
		}()
		waitForCondition(t, func() bool {
			g1.mu.Lock()
			n := len(g1.nextReadWave)
			g1.mu.Unlock()
			return n > beforeWave
		})
		g1.mu.Lock()
		g1.status.Term++
		g1.completeReadBarriersLocked()
		g1.mu.Unlock()
		select {
		case err := <-parkedDone:
			if !errors.Is(err, ErrNotLeader) {
				t.Fatalf("stepdown parked barrier err = %v, want ErrNotLeader", err)
			}
		case <-time.After(time.Second):
			t.Fatal("stepdown parked barrier did not fail promptly")
		}

		// 4. Busy-Slot fallback during wave flush: if a Slot is occupied while
		// flushScheduledReadWaves runs, scheduler enqueue + processSlot must flush
		// its parked nextReadWave immediately once released (without waiting for
		// the 1-hour TickInterval).
		cBusy := newMultiSlotBatchTestCluster(t, nodes)
		cBusy.bootstrapSlot(t, 1, 1, nodes)
		cBusy.waitSlotsIdle(t, []SlotID{1})
		cBusy.runtimes[1].setReadBarrierWaveWindowForTest(5 * time.Millisecond)
		cBusy.runtimes[1].mu.RLock()
		gBusy := cBusy.runtimes[1].slots[1]
		cBusy.runtimes[1].mu.RUnlock()
		if !cBusy.runtimes[1].scheduler.tryBegin(1) {
			t.Fatal("failed to claim scheduler ownership for busy fallback test")
		}
		cBusy.runtimes[1].armReadWaveForTest(time.Now().Add(5 * time.Millisecond))
		busyDone := make(chan error, 1)
		go func() {
			busyDone <- cBusy.runtimes[1].ReadBarrier(context.Background(), 1)
		}()
		waitForCondition(t, func() bool {
			gBusy.mu.Lock()
			n := len(gBusy.nextReadWave)
			gBusy.mu.Unlock()
			return n == 1
		})
		// Wait until wave window expires so flushScheduledReadWaves hits the busy
		// fallback and enqueues slot 1 on the scheduler.
		waitForCondition(t, func() bool {
			cBusy.runtimes[1].readWaveMu.Lock()
			armed := cBusy.runtimes[1].readWaveArmed
			cBusy.runtimes[1].readWaveMu.Unlock()
			return !armed
		})
		cBusy.runtimes[1].scheduler.finish(1, false)
		select {
		case err := <-busyDone:
			if err != nil {
				t.Fatalf("busy-fallback parked barrier err = %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("busy-fallback parked barrier stalled instead of flushing via processSlot")
		}

		// 5. synctest bubble clean close after arming paced read wave.
		synctest.Test(t, func(t *testing.T) {
			rt, err := New(Options{
				NodeID:       1,
				Workers:      1,
				TickInterval: time.Hour,
				Transport:    noopReadBarrierTransport{},
				Raft:         RaftOptions{ElectionTick: 5, HeartbeatTick: 1},
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if err := rt.BootstrapSlot(context.Background(), BootstrapSlotRequest{
				Slot: SlotOptions{
					ID:           1,
					Storage:      &internalFakeStorage{},
					StateMachine: &internalFakeStateMachine{},
				},
				Voters:   []NodeID{1},
				Campaign: true,
			}); err != nil {
				t.Fatalf("BootstrapSlot: %v", err)
			}
			synctest.Wait()
			rt.setReadBarrierWaveWindowForTest(5 * time.Millisecond)
			rt.armReadWaveForTest(time.Now().Add(5 * time.Millisecond))
			if err := rt.ReadBarrier(context.Background(), 1); err != nil {
				t.Fatalf("ReadBarrier in synctest paced wave: %v", err)
			}
			if err := rt.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
		})
	})
}
