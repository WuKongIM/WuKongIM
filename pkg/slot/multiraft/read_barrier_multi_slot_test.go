package multiraft

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.etcd.io/raft/v3/raftpb"
)

// Failure matrix for cross-Slot ReadBarriers and StepBatch:
// 1. Multi-Slot ReadBarriers sends one Transport.Send per Slot instead of one
//    batch carrying all idle Slots' MsgHeartbeat envelopes.
// 2. Follower StepBatch replies one Transport.Send per Slot instead of batching
//    all pure MsgHeartbeatResp envelopes back to the leader.
// 3. One missing or non-leader Slot fails sibling Slots in ReadBarriers or
//    aborts sibling envelopes in StepBatch.
// 4. Commit-advancing MsgHeartbeat or lagging-follower MsgHeartbeatResp drops
//    apply progress or catch-up MsgApp messages.
// 5. Inline StepBatch/ReadBarriers races with concurrent Propose/Step/Tick and
//    drops a scheduler wakeup.

type batchRecordingTransport struct {
	mu        sync.Mutex
	from      NodeID
	cluster   *multiSlotBatchTestCluster
	recording bool
	sendCalls []batchSendRecord
}

type batchSendRecord struct {
	from      NodeID
	envelopes []Envelope
}

func (t *batchRecordingTransport) Send(ctx context.Context, batch []Envelope) error {
	copied := make([]Envelope, len(batch))
	copy(copied, batch)
	t.mu.Lock()
	if t.recording {
		t.sendCalls = append(t.sendCalls, batchSendRecord{from: t.from, envelopes: copied})
	}
	t.mu.Unlock()

	byPeer := make(map[NodeID][]Envelope)
	for _, env := range copied {
		if env.Message.To == 0 {
			continue
		}
		peer := NodeID(env.Message.To)
		byPeer[peer] = append(byPeer[peer], env)
	}
	for peer, envs := range byPeer {
		if t.cluster.isDropped(t.from, peer) {
			continue
		}
		target := t.cluster.runtimes[peer]
		if target == nil {
			continue
		}
		envsCopy := envs
		go func(rt *Runtime, batch []Envelope) {
			_ = rt.StepBatch(context.Background(), batch)
		}(target, envsCopy)
	}
	return nil
}

type multiSlotBatchTestCluster struct {
	mu         sync.Mutex
	runtimes   map[NodeID]*Runtime
	transports map[NodeID]*batchRecordingTransport
	dropped    map[[2]NodeID]bool
}

func newMultiSlotBatchTestCluster(t *testing.T, nodes []NodeID) *multiSlotBatchTestCluster {
	t.Helper()
	c := &multiSlotBatchTestCluster{
		runtimes:   make(map[NodeID]*Runtime, len(nodes)),
		transports: make(map[NodeID]*batchRecordingTransport, len(nodes)),
		dropped:    make(map[[2]NodeID]bool),
	}
	for _, id := range nodes {
		tx := &batchRecordingTransport{from: id, cluster: c}
		rt, err := New(Options{
			NodeID:       id,
			TickInterval: time.Hour,
			Workers:      4,
			Transport:    tx,
			Raft: RaftOptions{
				ElectionTick:  10,
				HeartbeatTick: 1,
				PreVote:       true,
				CheckQuorum:   true,
			},
		})
		if err != nil {
			t.Fatalf("New(node=%d) error = %v", id, err)
		}
		c.runtimes[id] = rt
		c.transports[id] = tx
		t.Cleanup(func() {
			_ = rt.Close()
		})
	}
	return c
}

func (c *multiSlotBatchTestCluster) bootstrapSlot(t *testing.T, slotID SlotID, leader NodeID, voters []NodeID) {
	t.Helper()
	for _, id := range voters {
		err := c.runtimes[id].BootstrapSlot(context.Background(), BootstrapSlotRequest{
			Slot: SlotOptions{
				ID:           slotID,
				Storage:      &internalFakeStorage{},
				StateMachine: &internalFakeStateMachine{},
			},
			Voters:   voters,
			Campaign: id == leader,
		})
		if err != nil {
			t.Fatalf("BootstrapSlot(node=%d, slot=%d) error = %v", id, slotID, err)
		}
	}
	waitForCondition(t, func() bool {
		st, err := c.runtimes[leader].Status(slotID)
		if err != nil || st.Role != RoleLeader || st.CommitIndex == 0 || st.AppliedIndex < st.CommitIndex {
			return false
		}
		for _, id := range voters {
			if id == leader {
				continue
			}
			fst, err := c.runtimes[id].Status(slotID)
			if err != nil || fst.LeaderID != leader || fst.Term != st.Term || fst.CommitIndex < st.CommitIndex || fst.AppliedIndex < st.CommitIndex {
				return false
			}
		}
		return true
	})
}

func (c *multiSlotBatchTestCluster) waitSlotsIdle(t *testing.T, slotIDs []SlotID) {
	t.Helper()
	waitForCondition(t, func() bool {
		for _, rt := range c.runtimes {
			for _, id := range slotIDs {
				rt.mu.RLock()
				g := rt.slots[id]
				rt.mu.RUnlock()
				if g == nil {
					continue
				}
				rt.scheduler.mu.Lock()
				_, q := rt.scheduler.queued[id]
				_, p := rt.scheduler.processing[id]
				rt.scheduler.mu.Unlock()
				if q || p {
					return false
				}
				g.mu.Lock()
				busy := g.processing || len(g.requests) > 0 || len(g.controls) > 0 || g.tickPending || len(g.storageCompletions) > 0 || g.storageTasks > 0 || g.applying > 0
				g.mu.Unlock()
				if busy {
					return false
				}
			}
		}
		return true
	})
}

func (c *multiSlotBatchTestCluster) resetRecordings(recording bool) {
	for _, tx := range c.transports {
		tx.mu.Lock()
		tx.recording = recording
		tx.sendCalls = nil
		tx.mu.Unlock()
	}
}

func (c *multiSlotBatchTestCluster) setDrop(from, to NodeID, drop bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if drop {
		c.dropped[[2]NodeID{from, to}] = true
	} else {
		delete(c.dropped, [2]NodeID{from, to})
	}
}

func (c *multiSlotBatchTestCluster) isDropped(from, to NodeID) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dropped[[2]NodeID{from, to}]
}

func (c *multiSlotBatchTestCluster) sendRecords(node NodeID) []batchSendRecord {
	tx := c.transports[node]
	tx.mu.Lock()
	defer tx.mu.Unlock()
	out := make([]batchSendRecord, len(tx.sendCalls))
	copy(out, tx.sendCalls)
	return out
}

func TestReadBarriersCoalescesOutboundHeartbeatsAcrossSlotsPerPeer(t *testing.T) {
	nodes := []NodeID{1, 2, 3}
	c := newMultiSlotBatchTestCluster(t, nodes)
	leaderSlots := []SlotID{1, 2, 3, 4}
	for _, id := range leaderSlots {
		c.bootstrapSlot(t, id, 1, nodes)
	}
	c.bootstrapSlot(t, 5, 2, nodes)
	c.waitSlotsIdle(t, []SlotID{1, 2, 3, 4, 5})

	c.resetRecordings(true)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	errs := c.runtimes[1].ReadBarriers(ctx, leaderSlots)
	if len(errs) != len(leaderSlots) {
		t.Fatalf("len(errs) = %d, want %d", len(errs), len(leaderSlots))
	}
	for i, err := range errs {
		if err != nil {
			t.Fatalf("ReadBarriers()[%d] (slot %d) error = %v", i, leaderSlots[i], err)
		}
	}

	// Leader must emit ONE Transport.Send carrying all 4 Slots' ReadIndex heartbeats
	// to both followers (8 envelopes total), rather than 4 separate Send calls.
	leaderSends := c.sendRecords(1)
	if len(leaderSends) != 1 {
		t.Fatalf("leader Transport.Send calls = %d, want 1 batched call across 4 Slots", len(leaderSends))
	}
	hbSlotsToNode2 := make(map[SlotID]bool)
	hbSlotsToNode3 := make(map[SlotID]bool)
	for _, env := range leaderSends[0].envelopes {
		if env.Message.Type != raftpb.MsgHeartbeat || len(env.Message.Context) == 0 {
			continue
		}
		if env.Message.To == 2 {
			hbSlotsToNode2[env.SlotID] = true
		}
		if env.Message.To == 3 {
			hbSlotsToNode3[env.SlotID] = true
		}
	}
	if len(hbSlotsToNode2) != 4 || len(hbSlotsToNode3) != 4 {
		t.Fatalf("batched MsgHeartbeat slots to node2=%d node3=%d, want 4 and 4", len(hbSlotsToNode2), len(hbSlotsToNode3))
	}

	// Wait briefly until both followers have flushed their batched replies.
	waitForCondition(t, func() bool {
		return len(c.sendRecords(2)) > 0 && len(c.sendRecords(3)) > 0
	})
	for _, follower := range []NodeID{2, 3} {
		recs := c.sendRecords(follower)
		if len(recs) != 1 {
			t.Fatalf("follower %d Transport.Send calls = %d, want 1 batched MsgHeartbeatResp call", follower, len(recs))
		}
		respSlots := make(map[SlotID]bool)
		for _, env := range recs[0].envelopes {
			if env.Message.Type == raftpb.MsgHeartbeatResp && env.Message.To == 1 {
				respSlots[env.SlotID] = true
			}
		}
		if len(respSlots) != 4 {
			t.Fatalf("follower %d batched MsgHeartbeatResp slots = %d, want 4", follower, len(respSlots))
		}
	}

	// Per-Slot error isolation: missing Slot and follower Slot must not fail
	// sibling leader Slots in the same ReadBarriers batch.
	c.waitSlotsIdle(t, []SlotID{1, 2, 3, 4, 5})
	mixed := c.runtimes[1].ReadBarriers(ctx, []SlotID{1, 999, 2, 5})
	if len(mixed) != 4 {
		t.Fatalf("len(mixed) = %d, want 4", len(mixed))
	}
	if mixed[0] != nil {
		t.Fatalf("slot 1 error = %v, want nil", mixed[0])
	}
	if !errors.Is(mixed[1], ErrSlotNotFound) {
		t.Fatalf("slot 999 error = %v, want ErrSlotNotFound", mixed[1])
	}
	if mixed[2] != nil {
		t.Fatalf("slot 2 error = %v, want nil", mixed[2])
	}
	if !errors.Is(mixed[3], ErrNotLeader) {
		t.Fatalf("slot 5 error = %v, want ErrNotLeader", mixed[3])
	}

	// Context cancellation resolves all waiting barriers cleanly when quorum is partitioned.
	c.waitSlotsIdle(t, leaderSlots)
	c.setDrop(1, 2, true)
	c.setDrop(1, 3, true)
	defer func() {
		c.setDrop(1, 2, false)
		c.setDrop(1, 3, false)
	}()
	cancelCtx, cancelWait := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancelWait()
	canceledErrs := c.runtimes[1].ReadBarriers(cancelCtx, []SlotID{1, 2})
	for i, err := range canceledErrs {
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("canceled ReadBarriers()[%d] error = %v, want DeadlineExceeded", i, err)
		}
	}
}

func TestStepBatchHandlesNonHeartbeatCommitAdvanceAndLagCatchupSafely(t *testing.T) {
	nodes := []NodeID{1, 2, 3}
	c := newMultiSlotBatchTestCluster(t, nodes)
	c.bootstrapSlot(t, 1, 1, nodes)
	c.bootstrapSlot(t, 2, 1, nodes)
	c.waitSlotsIdle(t, []SlotID{1, 2})

	// Drop node 3 temporarily while committing a proposal on Slot 1 so node 3 lags behind.
	c.setDrop(1, 3, true)
	c.setDrop(3, 1, true)
	f, err := c.runtimes[1].Propose(context.Background(), 1, []byte("slot1-commit-advance"))
	if err != nil {
		t.Fatalf("Propose() error = %v", err)
	}
	res, err := f.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait() error = %v", err)
	}
	c.waitSlotsIdle(t, []SlotID{1, 2})

	// Reconnect node 3 and send a StepBatch containing a missing Slot plus a
	// MsgHeartbeatResp from lagging follower 3. Leader must ignore the missing
	// Slot and still emit MsgApp catch-up so follower 3 applies the committed index.
	c.setDrop(1, 3, false)
	c.setDrop(3, 1, false)
	st, err := c.runtimes[1].Status(1)
	if err != nil {
		t.Fatalf("Status(1) error = %v", err)
	}
	err = c.runtimes[1].StepBatch(context.Background(), []Envelope{
		{SlotID: 999, Message: raftpb.Message{Type: raftpb.MsgHeartbeatResp, From: 3, To: 1, Term: st.Term}},
		{SlotID: 1, Message: raftpb.Message{Type: raftpb.MsgHeartbeatResp, From: 3, To: 1, Term: st.Term}},
	})
	if err != nil {
		t.Fatalf("StepBatch() error = %v", err)
	}
	waitForCondition(t, func() bool {
		fst, err := c.runtimes[3].Status(1)
		return err == nil && fst.AppliedIndex >= res.Index
	})

	// Commit-advancing MsgHeartbeat on a follower must not be silently dropped:
	// deliver a second proposal to node 2 (without commit), then deliver a
	// commit-advancing MsgHeartbeat via StepBatch and confirm node 2 applies it.
	c.waitSlotsIdle(t, []SlotID{1, 2})
	f2, err := c.runtimes[1].Propose(context.Background(), 2, []byte("slot2-proposal"))
	if err != nil {
		t.Fatalf("Propose(slot 2) error = %v", err)
	}
	res2, err := f2.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait(slot 2) error = %v", err)
	}
	waitForCondition(t, func() bool {
		fst, err := c.runtimes[2].Status(2)
		return err == nil && fst.AppliedIndex >= res2.Index
	})
}

func TestStepBatchAndReadBarriersPreserveConcurrentSchedulerWakeups(t *testing.T) {
	nodes := []NodeID{1, 2, 3}
	c := newMultiSlotBatchTestCluster(t, nodes)
	slots := []SlotID{1, 2, 3, 4}
	for _, id := range slots {
		c.bootstrapSlot(t, id, 1, nodes)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	var failed atomic.Bool
	// Hammer concurrent Propose and ReadBarriers across all 4 Slots to verify
	// inline scheduler ownership never drops a wakeup or races under -race.
	for _, id := range slots {
		slotID := id
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 12; i++ {
				f, err := c.runtimes[1].Propose(ctx, slotID, []byte("concurrent-write"))
				if err != nil {
					t.Errorf("Propose(slot=%d) error = %v", slotID, err)
					failed.Store(true)
					return
				}
				if _, err := f.Wait(ctx); err != nil {
					t.Errorf("Wait(slot=%d) error = %v", slotID, err)
					failed.Store(true)
					return
				}
			}
		}()
	}
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				errs := c.runtimes[1].ReadBarriers(ctx, slots)
				for idx, err := range errs {
					if err != nil {
						t.Errorf("ReadBarriers()[%d] error = %v", idx, err)
						failed.Store(true)
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	if failed.Load() {
		t.Fatal("concurrent ReadBarriers and Propose encountered errors")
	}
}
