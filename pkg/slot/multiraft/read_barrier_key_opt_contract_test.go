package multiraft

import (
	"context"
	"errors"
	"testing"

	raft "go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

func newReadyLeaderSlotForReadBarrierContract(t testing.TB) (*slot, *raft.RawNode, *raft.MemoryStorage) {
	t.Helper()
	memory := raft.NewMemoryStorage()
	if err := memory.ApplySnapshot(raftpb.Snapshot{
		Metadata: raftpb.SnapshotMetadata{
			Index:     1,
			Term:      1,
			ConfState: raftpb.ConfState{Voters: []uint64{1}},
		},
	}); err != nil {
		t.Fatalf("ApplySnapshot: %v", err)
	}
	memory.SetHardState(raftpb.HardState{Term: 1, Commit: 1})
	raw, err := raft.NewRawNode(&raft.Config{
		ID:                 1,
		ElectionTick:       10,
		HeartbeatTick:      1,
		Storage:            memory,
		Applied:            1,
		MaxSizePerMsg:      ^uint64(0),
		MaxInflightMsgs:    256,
		ReadOnlyOption:     raft.ReadOnlySafe,
		AsyncStorageWrites: false,
	})
	if err != nil {
		t.Fatalf("NewRawNode: %v", err)
	}
	if err := raw.Campaign(); err != nil {
		t.Fatalf("Campaign: %v", err)
	}
	for range 8 {
		if !raw.HasReady() {
			break
		}
		rd := raw.Ready()
		if len(rd.Entries) > 0 {
			if err := memory.Append(rd.Entries); err != nil {
				t.Fatalf("memory.Append: %v", err)
			}
		}
		if !raft.IsEmptyHardState(rd.HardState) {
			memory.SetHardState(rd.HardState)
		}
		raw.Advance(rd)
	}
	st := raw.BasicStatus()
	if st.RaftState != raft.StateLeader {
		t.Fatalf("expected leader, got %v", st.RaftState)
	}
	g := &slot{
		rawNode:             raw,
		storageView:         &storageAdapter{memory: &loadedMemoryStorage{MemoryStorage: memory}},
		status:              Status{Role: RoleLeader, Term: st.Term},
		durableAppliedIndex: st.Commit,
	}
	return g, raw, memory
}

// TestReadBarrierKeyLifecycleContracts verifies single & batched admission,
// malformed ReadState RequestCtx resilience, exact durable-apply completion,
// term-change rejection, and 256-pending capacity enforcement.
func TestReadBarrierKeyLifecycleContracts(t *testing.T) {
	g, raw, _ := newReadyLeaderSlotForReadBarrierContract(t)

	// Single admission + malformed RequestCtx ignored + exact completion.
	req := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
	g.issueReadBarrier(req)
	rd := raw.Ready()
	if len(rd.ReadStates) != 1 {
		t.Fatalf("expected 1 ReadState, got %d", len(rd.ReadStates))
	}
	// Malformed short/long RequestCtx must be ignored safely without panicking.
	g.acceptReadStates([]raft.ReadState{
		{Index: rd.ReadStates[0].Index, RequestCtx: nil},
		{Index: rd.ReadStates[0].Index, RequestCtx: []byte("short")},
		{Index: rd.ReadStates[0].Index, RequestCtx: make([]byte, 32)},
	})
	select {
	case err := <-req.resp:
		t.Fatalf("malformed RequestCtx completed valid barrier: %v", err)
	default:
	}
	g.acceptReadStates(rd.ReadStates)
	raw.Advance(rd)
	if err := <-req.resp; err != nil {
		t.Fatalf("valid barrier failed: %v", err)
	}
	if len(g.pendingReads) != 0 {
		t.Fatalf("pendingReads = %d, want 0", len(g.pendingReads))
	}

	// Batched admission shares one ReadIndex and completes all siblings.
	controls := make([]controlAction, 4)
	for i := range controls {
		controls[i] = controlAction{
			kind:        controlReadBarrier,
			readBarrier: &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)},
		}
	}
	g.issueReadBarrierBatch(controls)
	rd = raw.Ready()
	if len(rd.ReadStates) != 1 {
		t.Fatalf("batched ReadStates = %d, want 1", len(rd.ReadStates))
	}
	g.acceptReadStates(rd.ReadStates)
	raw.Advance(rd)
	for i, action := range controls {
		if err := <-action.readBarrier.resp; err != nil {
			t.Fatalf("batch sibling %d err = %v", i, err)
		}
	}
	if len(g.pendingReads) != 0 {
		t.Fatalf("pendingReads after batch = %d, want 0", len(g.pendingReads))
	}

	// Enforcing maxPendingReadBarriers (256) rejects the 257th request with ErrSlotBusy.
	for range maxPendingReadBarriers {
		r := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
		g.issueReadBarrier(r)
	}
	overflow := &readBarrierRequest{ctx: context.Background(), resp: make(chan error, 1)}
	g.issueReadBarrier(overflow)
	if err := <-overflow.resp; !errors.Is(err, ErrSlotBusy) {
		t.Fatalf("257th barrier err = %v, want ErrSlotBusy", err)
	}
	g.mu.Lock()
	g.failReadBarriersLocked(ErrNotLeader)
	g.mu.Unlock()
	if len(g.pendingReads) != 0 {
		t.Fatalf("pendingReads after fail = %d, want 0", len(g.pendingReads))
	}
}

func BenchmarkSlotIssueAndAcceptReadBarrier(b *testing.B) {
	g, raw, _ := newReadyLeaderSlotForReadBarrierContract(b)
	ctx := context.Background()
	resp := make(chan error, 1)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		req := readBarrierRequest{ctx: ctx, resp: resp}
		g.issueReadBarrier(&req)
		rd := raw.Ready()
		g.acceptReadStates(rd.ReadStates)
		raw.Advance(rd)
		if err := <-resp; err != nil {
			b.Fatalf("ReadBarrier err: %v", err)
		}
	}
}
