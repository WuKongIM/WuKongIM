package multiraft

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type blockingPinnedSnapshot struct {
	payload   []byte
	started   chan struct{}
	release   <-chan struct{}
	onStart   func()
	onEnd     func()
	closeCnt  *atomic.Int32
	startOnce *sync.Once
}

func (p *blockingPinnedSnapshot) MaterializeWithPrefix(ctx context.Context, prefixLen int) (Snapshot, error) {
	if p.onStart != nil {
		p.onStart()
	}
	if p.onEnd != nil {
		defer p.onEnd()
	}
	if p.startOnce != nil && p.started != nil {
		p.startOnce.Do(func() { close(p.started) })
	}
	if p.release != nil {
		select {
		case <-p.release:
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	buf := make([]byte, prefixLen+len(p.payload))
	copy(buf[prefixLen:], p.payload)
	return Snapshot{Data: buf}, nil
}

func (p *blockingPinnedSnapshot) Close() error {
	if p.closeCnt != nil {
		p.closeCnt.Add(1)
	}
	return nil
}

type pinnedContractSM struct {
	mu           sync.Mutex
	lastCmd      string
	lastIndex    uint64
	blockNext    bool
	started      chan struct{}
	release      <-chan struct{}
	startOnce    *sync.Once
	onStart      func()
	onEnd        func()
	pinCount     atomic.Int32
	closeCount   atomic.Int32
	restoreCount atomic.Int32
}

var _ PinnedSnapshotStateMachine = (*pinnedContractSM)(nil)

func (m *pinnedContractSM) Apply(_ context.Context, cmd Command) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastIndex = cmd.Index
	m.lastCmd = fmt.Sprintf("idx=%d data=%s", cmd.Index, cmd.Data)
	return []byte("ok"), nil
}

func (m *pinnedContractSM) Restore(_ context.Context, _ Snapshot) error {
	m.restoreCount.Add(1)
	return nil
}

func (m *pinnedContractSM) Snapshot(_ context.Context) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Snapshot{Data: []byte(m.lastCmd)}, nil
}

func (m *pinnedContractSM) PinSnapshot(_ context.Context) (PinnedSnapshot, error) {
	m.mu.Lock()
	payload := []byte(m.lastCmd)
	block := m.blockNext
	if block {
		m.blockNext = false
	}
	started := m.started
	release := m.release
	startOnce := m.startOnce
	onStart := m.onStart
	onEnd := m.onEnd
	m.mu.Unlock()

	m.pinCount.Add(1)
	p := &blockingPinnedSnapshot{
		payload:  payload,
		onStart:  onStart,
		onEnd:    onEnd,
		closeCnt: &m.closeCount,
	}
	if block {
		p.started = started
		p.release = release
		p.startOnce = startOnce
	}
	return p, nil
}

// TestAsyncPacedSlotCompactionOptContract defines all failure modes for
// off-owner automatic compaction, runtime-wide 1-at-a-time pacing, trigger
// stagger, and lifecycle fencing before implementation:
//  1. While automatic compaction is blocked inside MaterializeWithPrefix,
//     ReadBarrier and Propose on the same Slot complete promptly without
//     blocking on the compaction goroutine; after release, the pinned snapshot
//     is persisted and post-pin entries remain intact.
//  2. Across 4 Slots crossing TriggerEntries simultaneously on one Runtime,
//     at most 1 automatic compaction executes concurrently (maxInFlight == 1),
//     and all 4 Slots eventually compact via deferred dispatch with zero
//     extra proposals.
//  3. Per-(NodeID, SlotID) deterministic initial trigger stagger spreads
//     TriggerEntries >= 64 across [TriggerEntries, TriggerEntries + TriggerEntries/4),
//     while leaving TriggerEntries < 64 unstaggered.
//  4. Closing a Slot or issuing manual CompactLog while async compaction is
//     blocked cancels the background compaction, releases its PinnedSnapshot,
//     and returns promptly without deadlock or race.
func TestAsyncPacedSlotCompactionOptContract(t *testing.T) {
	t.Run("async_compaction_does_not_block_read_barrier_or_propose", func(t *testing.T) {
		rt := newCompactionRuntime(t, LogCompactionConfig{
			Enabled:        true,
			EnabledSet:     true,
			TriggerEntries: 3, // bootstrap(1) + leader-noop(2), trigger on Propose(1) at index 3
			CheckInterval:  time.Nanosecond,
		})
		started := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		// Registered AFTER newCompactionRuntime's rt.Close cleanup (LIFO).
		t.Cleanup(unblock)

		var startOnce sync.Once
		store := &internalFakeStorage{}
		fsm := &pinnedContractSM{
			blockNext: true,
			started:   started,
			release:   release,
			startOnce: &startOnce,
		}
		slotID := SlotID(301)
		if err := rt.BootstrapSlot(context.Background(), BootstrapSlotRequest{
			Slot:   SlotOptions{ID: slotID, Storage: store, StateMachine: fsm},
			Voters: []NodeID{1},
		}); err != nil {
			t.Fatalf("BootstrapSlot() error = %v", err)
		}
		waitForSingleNodeLeader(t, rt, slotID)

		// First proposal triggers automatic compaction pinned at res1.Index.
		f1, err := rt.Propose(context.Background(), slotID, proposalString("before-pin"))
		if err != nil {
			t.Fatalf("Propose(1) error = %v", err)
		}
		res1 := waitForFutureResult(t, f1)

		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("async compaction did not start MaterializeWithPrefix")
		}

		// While compaction is blocked in MaterializeWithPrefix, ReadBarrier MUST
		// complete immediately without waiting for compaction.
		rbCtx, rbCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer rbCancel()
		if err := rt.ReadBarrier(rbCtx, slotID); err != nil {
			t.Fatalf("ReadBarrier blocked during async compaction: %v", err)
		}

		// Concurrent Propose while compaction is blocked MUST also commit & apply!
		propCtx, propCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer propCancel()
		f2, err := rt.Propose(propCtx, slotID, proposalString("during-compaction"))
		if err != nil {
			t.Fatalf("Propose(2) during async compaction error = %v", err)
		}
		res2, err := f2.Wait(propCtx)
		if err != nil {
			t.Fatalf("Propose(2).Wait during async compaction error = %v", err)
		}
		if res2.Index <= res1.Index {
			t.Fatalf("res2.Index = %d, want > %d", res2.Index, res1.Index)
		}

		// Release compaction and confirm durable snapshot reflects pre-pin state
		// while post-pin entry res2 remains retained in storage.
		unblock()
		waitForCondition(t, func() bool {
			snap, err := store.Snapshot(context.Background())
			return err == nil && snap.Metadata.Index >= res1.Index
		})
		snap, err := store.Snapshot(context.Background())
		if err != nil {
			t.Fatalf("Snapshot() error = %v", err)
		}
		if snap.Metadata.Index != res1.Index {
			t.Fatalf("Snapshot().Index = %d, want pinned index %d", snap.Metadata.Index, res1.Index)
		}
		raw, _, err := decodeSlotSnapshotData(snap.Data)
		if err != nil {
			t.Fatalf("decodeSlotSnapshotData error = %v", err)
		}
		wantRaw := fmt.Sprintf("idx=%d data=before-pin", res1.Index)
		if string(raw) != wantRaw {
			t.Fatalf("pinned snapshot payload = %q, want %q", raw, wantRaw)
		}
		entries, err := store.Entries(context.Background(), res1.Index+1, res2.Index+1, 0)
		if err != nil || len(entries) == 0 || entries[len(entries)-1].Index != res2.Index {
			t.Fatalf("post-pin entries = %+v err=%v, want entry %d retained", entries, err, res2.Index)
		}
		if fsm.closeCount.Load() != fsm.pinCount.Load() {
			t.Fatalf("PinnedSnapshot close count = %d, pin count = %d (leaked pin)", fsm.closeCount.Load(), fsm.pinCount.Load())
		}
	})

	t.Run("runtime_paces_auto_compaction_to_one_slot_at_a_time_and_drains_deferred", func(t *testing.T) {
		rt, err := New(Options{
			NodeID:       1,
			TickInterval: 10 * time.Millisecond,
			Workers:      4,
			Transport:    &internalFakeTransport{},
			Raft: RaftOptions{
				ElectionTick:  10,
				HeartbeatTick: 1,
				LogCompaction: LogCompactionConfig{
					Enabled:        true,
					EnabledSet:     true,
					TriggerEntries: 3,                     // bootstrap(1) + leader-noop(2), all 4 trigger together on Propose at index 3
					CheckInterval:  40 * time.Millisecond, // cooldown = 20ms
				},
			},
		})
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}
		t.Cleanup(func() {
			if err := rt.Close(); err != nil {
				t.Fatalf("Close() error = %v", err)
			}
		})

		var inFlight atomic.Int32
		var maxInFlight atomic.Int32
		onStart := func() {
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		onEnd := func() {
			inFlight.Add(-1)
		}

		const slotCount = 4
		stores := make([]*internalFakeStorage, slotCount)
		fsms := make([]*pinnedContractSM, slotCount)
		targetIdx := make([]uint64, slotCount)
		for i := range slotCount {
			slotID := SlotID(310 + i)
			stores[i] = &internalFakeStorage{}
			fsms[i] = &pinnedContractSM{onStart: onStart, onEnd: onEnd}
			if err := rt.BootstrapSlot(context.Background(), BootstrapSlotRequest{
				Slot:   SlotOptions{ID: slotID, Storage: stores[i], StateMachine: fsms[i]},
				Voters: []NodeID{1},
			}); err != nil {
				t.Fatalf("BootstrapSlot(%d) error = %v", slotID, err)
			}
			waitForSingleNodeLeader(t, rt, slotID)
		}

		// Propose to all 4 Slots simultaneously so all 4 cross TriggerEntries together.
		var wg sync.WaitGroup
		for i := range slotCount {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				f, err := rt.Propose(context.Background(), SlotID(310+idx), proposalString(fmt.Sprintf("slot-%d", idx)))
				if err != nil {
					t.Errorf("Propose(%d) error = %v", idx, err)
					return
				}
				res := waitForFutureResult(t, f)
				targetIdx[idx] = res.Index
			}(i)
		}
		wg.Wait()

		// All 4 Slots MUST eventually compact via deferred dispatch with ZERO
		// extra writes, while never exceeding 1 concurrent compaction.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			allDone := true
			for i := range slotCount {
				snap, err := stores[i].Snapshot(context.Background())
				if err != nil || snap.Metadata.Index < targetIdx[i] {
					allDone = false
					break
				}
			}
			if allDone {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		for i := range slotCount {
			snap, err := stores[i].Snapshot(context.Background())
			if err != nil || snap.Metadata.Index < targetIdx[i] {
				t.Fatalf("slot %d did not compact via deferred dispatch: snap=%d want>=%d err=%v", i, snap.Metadata.Index, targetIdx[i], err)
			}
		}
		if got := maxInFlight.Load(); got != 1 {
			t.Fatalf("max concurrent auto compactions = %d, want 1", got)
		}
	})

	t.Run("deterministic_initial_trigger_stagger_only_above_64", func(t *testing.T) {
		cfgSmall := LogCompactionConfig{Enabled: true, EnabledSet: true, TriggerEntries: 10, CheckInterval: time.Second}
		cSmall := newLogCompactorForSlot(cfgSmall, 0, NodeID(2), SlotID(5))
		if cSmall.initialStagger != 0 {
			t.Fatalf("small TriggerEntries=10 initialStagger = %d, want 0", cSmall.initialStagger)
		}

		cfgLarge := LogCompactionConfig{Enabled: true, EnabledSet: true, TriggerEntries: 1000, CheckInterval: 5 * time.Second}
		distinct := make(map[uint64]struct{})
		for node := NodeID(1); node <= 3; node++ {
			for sid := SlotID(1); sid <= 12; sid++ {
				c := newLogCompactorForSlot(cfgLarge, 0, node, sid)
				if c.initialStagger >= cfgLarge.TriggerEntries/4 {
					t.Fatalf("stagger(%d,%d) = %d, want < %d", node, sid, c.initialStagger, cfgLarge.TriggerEntries/4)
				}
				distinct[c.initialStagger] = struct{}{}
			}
		}
		if len(distinct) < 8 {
			t.Fatalf("distinct staggers across 36 (node,slot) pairs = %d, want >= 8", len(distinct))
		}
	})

	t.Run("close_slot_and_manual_compact_fence_in_flight_async_compaction", func(t *testing.T) {
		rt := newCompactionRuntime(t, LogCompactionConfig{
			Enabled:        true,
			EnabledSet:     true,
			TriggerEntries: 3, // trigger on Propose(1) at index 3
			CheckInterval:  time.Nanosecond,
		})
		started := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(unblock)

		var startOnce sync.Once
		store := &internalFakeStorage{}
		fsm := &pinnedContractSM{
			blockNext: true,
			started:   started,
			release:   release,
			startOnce: &startOnce,
		}
		slotID := SlotID(320)
		if err := rt.BootstrapSlot(context.Background(), BootstrapSlotRequest{
			Slot:   SlotOptions{ID: slotID, Storage: store, StateMachine: fsm},
			Voters: []NodeID{1},
		}); err != nil {
			t.Fatalf("BootstrapSlot() error = %v", err)
		}
		waitForSingleNodeLeader(t, rt, slotID)

		f1, err := rt.Propose(context.Background(), slotID, proposalString("fence-manual"))
		if err != nil {
			t.Fatalf("Propose() error = %v", err)
		}
		res1 := waitForFutureResult(t, f1)

		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("async compaction did not start")
		}

		// Manual CompactLog cancels and waits for the blocked async compaction
		// (without us ever calling unblock!), then completes cleanly.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		manualRes, err := rt.CompactLog(ctx, slotID)
		if err != nil {
			t.Fatalf("manual CompactLog() while async compaction blocked error = %v", err)
		}
		if !manualRes.Compacted || manualRes.AfterSnapshotIndex != res1.Index {
			t.Fatalf("manual CompactLog() = %+v, want compacted at %d", manualRes, res1.Index)
		}
		if fsm.closeCount.Load() != fsm.pinCount.Load() {
			t.Fatalf("PinnedSnapshot close count = %d, pin count = %d after cancel", fsm.closeCount.Load(), fsm.pinCount.Load())
		}

		// Trigger another blocked async compaction (need 3 more entries to cross TriggerEntries=3)
		// and verify CloseSlot cancels and joins cleanly without calling unblock!
		started2 := make(chan struct{})
		var startOnce2 sync.Once
		fsm.mu.Lock()
		fsm.blockNext = true
		fsm.started = started2
		fsm.startOnce = &startOnce2
		fsm.mu.Unlock()

		for i := range 3 {
			f2, err := rt.Propose(context.Background(), slotID, proposalString(fmt.Sprintf("fence-close-%d", i)))
			if err != nil {
				t.Fatalf("Propose(2.%d) error = %v", i, err)
			}
			waitForFutureResult(t, f2)
		}
		select {
		case <-started2:
		case <-time.After(2 * time.Second):
			t.Fatal("second async compaction did not start")
		}

		if err := rt.CloseSlot(context.Background(), slotID); err != nil {
			t.Fatalf("CloseSlot() while async compaction blocked error = %v", err)
		}
		if fsm.closeCount.Load() != fsm.pinCount.Load() {
			t.Fatalf("PinnedSnapshot close count = %d, pin count = %d after CloseSlot", fsm.closeCount.Load(), fsm.pinCount.Load())
		}
	})

	t.Run("conf_change_refreshes_snapshot_synchronously_with_new_learner_conf_state", func(t *testing.T) {
		rt := newCompactionRuntime(t, LogCompactionConfig{
			Enabled:        true,
			EnabledSet:     true,
			TriggerEntries: 1000000,
			CheckInterval:  time.Hour,
		})
		store := &internalFakeStorage{}
		fsm := &pinnedContractSM{}
		slotID := SlotID(325)
		if err := rt.BootstrapSlot(context.Background(), BootstrapSlotRequest{
			Slot:   SlotOptions{ID: slotID, Storage: store, StateMachine: fsm},
			Voters: []NodeID{1},
		}); err != nil {
			t.Fatalf("BootstrapSlot() error = %v", err)
		}
		waitForSingleNodeLeader(t, rt, slotID)

		// Establish a pre-membership snapshot so AddLearner triggers compactionRefresh.
		f1, err := rt.Propose(context.Background(), slotID, proposalString("before-learner"))
		if err != nil {
			t.Fatalf("Propose() error = %v", err)
		}
		waitForFutureResult(t, f1)
		manual, err := rt.CompactLog(context.Background(), slotID)
		if err != nil || !manual.Compacted {
			t.Fatalf("CompactLog() = %+v err=%v", manual, err)
		}

		// Apply AddLearner(2): snapshot MUST refresh synchronously with Node 2 in
		// Learners before ChangeConfig's post-apply Ready returns, ignoring the
		// 1-hour CheckInterval and 1M TriggerEntries.
		cf, err := rt.ChangeConfig(context.Background(), slotID, ConfigChange{
			Type:   AddLearner,
			NodeID: 2,
		})
		if err != nil {
			t.Fatalf("ChangeConfig(AddLearner) error = %v", err)
		}
		ccRes := waitForFutureResult(t, cf)

		waitForCondition(t, func() bool {
			snap, sErr := store.Snapshot(context.Background())
			if sErr != nil || snap.Metadata.Index < ccRes.Index {
				return false
			}
			for _, id := range snap.Metadata.ConfState.Learners {
				if id == 2 {
					return true
				}
			}
			return false
		})
	})
}
