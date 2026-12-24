package multiraft

import (
	"context"
	"encoding/binary"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	raft "go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

func makeTestProposalEnvelope(hashSlot uint16, body []byte) []byte {
	out := make([]byte, proposalEnvelopeSize+len(body))
	binary.BigEndian.PutUint16(out[:2], hashSlot)
	copy(out[proposalEnvelopeSize:], body)
	return out
}

type recordingApplyScratchSM struct {
	applyCalls      int
	batchCalls      int
	lastBatchLen    int
	seenIndexes     []uint64
	seenCheckpoints []uint64
	persisted       []RecoveryCheckpoint
	sawCtxWrapped   bool
	baseCtx         context.Context
}

func (s *recordingApplyScratchSM) Apply(ctx context.Context, cmd Command) ([]byte, error) {
	s.applyCalls++
	s.seenIndexes = append(s.seenIndexes, cmd.Index)
	if cmd.Checkpoint != nil {
		s.seenCheckpoints = append(s.seenCheckpoints, cmd.Checkpoint.AppliedIndex)
	}
	if s.baseCtx != nil && ctx != s.baseCtx {
		s.sawCtxWrapped = true
	}
	return nil, nil
}

func (s *recordingApplyScratchSM) ApplyBatch(ctx context.Context, cmds []Command) ([][]byte, error) {
	s.batchCalls++
	s.lastBatchLen = len(cmds)
	for _, cmd := range cmds {
		s.seenIndexes = append(s.seenIndexes, cmd.Index)
		if cmd.Checkpoint != nil {
			s.seenCheckpoints = append(s.seenCheckpoints, cmd.Checkpoint.AppliedIndex)
		}
	}
	if s.baseCtx != nil && ctx != s.baseCtx {
		s.sawCtxWrapped = true
	}
	return nil, nil
}

func (s *recordingApplyScratchSM) Restore(context.Context, Snapshot) error { return nil }
func (s *recordingApplyScratchSM) Snapshot(context.Context) (Snapshot, error) {
	return Snapshot{}, nil
}
func (s *recordingApplyScratchSM) RecoveryState(context.Context) (CheckpointState, error) {
	return CheckpointState{Enabled: true, LiveEpoch: 1}, nil
}
func (s *recordingApplyScratchSM) PersistRecoveryCheckpoint(_ context.Context, proof RecoveryCheckpoint) error {
	s.persisted = append(s.persisted, proof)
	return nil
}

type noopAllocStorage struct {
	lastHS raftpb.HardState
}

func (s *noopAllocStorage) InitialState(context.Context) (BootstrapState, error) {
	return BootstrapState{}, nil
}
func (s *noopAllocStorage) Entries(context.Context, uint64, uint64, uint64) ([]raftpb.Entry, error) {
	return nil, nil
}
func (s *noopAllocStorage) Term(context.Context, uint64) (uint64, error) { return 0, nil }
func (s *noopAllocStorage) LastIndex(context.Context) (uint64, error)    { return 0, nil }
func (s *noopAllocStorage) FirstIndex(context.Context) (uint64, error)   { return 1, nil }
func (s *noopAllocStorage) Snapshot(context.Context) (raftpb.Snapshot, error) {
	return raftpb.Snapshot{}, nil
}
func (s *noopAllocStorage) Save(_ context.Context, st PersistentState) error {
	if st.HardState != nil {
		s.lastHS = *st.HardState
	}
	return nil
}
func (s *noopAllocStorage) MarkApplied(context.Context, uint64) error       { return nil }
func (s *noopAllocStorage) MarkConfigApplied(context.Context, uint64) error { return nil }
func (s *noopAllocStorage) Compact(context.Context, uint64) error           { return nil }

type recordingStageObserver struct {
	stages []string
}

func (o *recordingStageObserver) ObserveProposalStage(stage string, _ string, _ time.Duration) {
	o.stages = append(o.stages, stage)
}

// TestMultiraftApplyAndReadyScratchOptContract specifies the Round 20 contracts
// for slot apply scratch reuse, zero-observer fast path, inline checkpoint
// advancement on noop entries, and storageWork.inlineHardState reuse:
//  1. applyCommittedEntries handles single-entry, multi-entry batched, and
//     noop-only tails with exact lastApplied and RecoveryCheckpoint progression.
//  2. Bounded apply scratch slices (<= 64) are reused across calls and trimmed
//     when an oversized (> 64) batch runs, leaving zero retained pointers.
//  3. When no future carries a stage observer, ctx is passed directly without
//     allocating observer slices or context.WithValue; when an observer IS
//     present, ObserveProposalStage still receives exact stage callbacks.
//  4. persistReadyDurableInto with storageWork.inlineHardState and
//     storageAppendMemberState avoid HardState heap escapes on HardState-only
//     Ready persistence.
//  5. Warm single-entry and batched applyCommittedEntries eliminate the
//     batchEntries / batchProofs / observer slice heap allocations.
func TestMultiraftApplyAndReadyScratchOptContract(t *testing.T) {
	newTestSlot := func(sm StateMachine) *slot {
		mem := raft.NewMemoryStorage()
		st := &noopAllocStorage{}
		sv := newStorageAdapter(st)
		sv.memory = newLoadedMemoryStorage(mem, st, raftpb.ConfState{Voters: []uint64{1, 2, 3}})
		cp := newCheckpointProof("cluster-1", 1, 7, [32]byte{1}, raftpb.SnapshotMetadata{}, [32]byte{2}, 0)
		g := &slot{
			id:               7,
			clusterID:        "cluster-1",
			storage:          st,
			stateMachine:     sm,
			storageView:      sv,
			pendingProposals: make(map[uint64]trackedFuture),
			checkpointBuf:    cp,
		}
		g.checkpoint = &g.checkpointBuf
		return g
	}

	t.Run("single_batch_noop_and_scratch_cap_trimming", func(t *testing.T) {
		ctx := context.Background()
		sm := &recordingApplyScratchSM{baseCtx: ctx}
		g := newTestSlot(sm)
		payload := makeTestProposalEnvelope(3, []byte("cmd-payload"))

		var lastApplied uint64
		res := make([]futureResolution, 0, 8)
		// 1. Single normal entry (index 1).
		entries1 := [][]raftpb.Entry{{{Index: 1, Term: 1, Type: raftpb.EntryNormal, Data: payload}}}
		res, cfgChanged := g.applyCommittedEntries(ctx, entries1, &lastApplied, res[:0], sm, true)
		require.False(t, cfgChanged)
		require.Equal(t, uint64(1), lastApplied)
		require.Equal(t, 1, sm.applyCalls)
		require.False(t, sm.sawCtxWrapped, "zero-observer apply must pass ctx directly")
		require.Len(t, res, 1)
		require.Equal(t, []uint64{1}, sm.seenCheckpoints)

		// 2. Multi-entry batch (indexes 2, 3) + trailing noop (index 4).
		entries2 := [][]raftpb.Entry{{
			{Index: 2, Term: 1, Type: raftpb.EntryNormal, Data: payload},
			{Index: 3, Term: 1, Type: raftpb.EntryNormal, Data: payload},
			{Index: 4, Term: 1, Type: raftpb.EntryNormal, Data: nil},
		}}
		res, cfgChanged = g.applyCommittedEntries(ctx, entries2, &lastApplied, res[:0], sm, true)
		require.False(t, cfgChanged)
		require.Equal(t, uint64(4), lastApplied)
		require.Equal(t, 1, sm.batchCalls)
		require.Equal(t, 2, sm.lastBatchLen)
		require.False(t, sm.sawCtxWrapped)
		require.Len(t, sm.persisted, 1, "noop tail must certify via PersistRecoveryCheckpoint")
		require.Equal(t, uint64(4), sm.persisted[0].AppliedIndex)
		require.LessOrEqual(t, cap(g.applyBatchEntries), maxRetainedApplyScratchCap)
		require.LessOrEqual(t, cap(g.applyBatchProofs), maxRetainedApplyScratchCap)

		// 3. Oversized batch (> 64) must drop oversized scratch after return.
		big := make([]raftpb.Entry, 70)
		for i := range big {
			big[i] = raftpb.Entry{Index: uint64(5 + i), Term: 1, Type: raftpb.EntryNormal, Data: payload}
		}
		res, _ = g.applyCommittedEntries(ctx, [][]raftpb.Entry{big}, &lastApplied, res[:0], sm, true)
		require.Equal(t, uint64(74), lastApplied)
		require.LessOrEqual(t, cap(g.applyBatchEntries), maxRetainedApplyScratchCap)
		require.LessOrEqual(t, cap(g.applyBatchProofs), maxRetainedApplyScratchCap)
		require.LessOrEqual(t, cap(g.applyCommands), maxRetainedApplyScratchCap)
		require.LessOrEqual(t, cap(g.applyFutures), maxRetainedApplyScratchCap)
	})

	t.Run("observer_present_preserves_stage_callbacks", func(t *testing.T) {
		ctx := context.Background()
		sm := &recordingApplyScratchSM{baseCtx: ctx}
		g := newTestSlot(sm)
		payload := makeTestProposalEnvelope(3, []byte("observed"))
		obs := &recordingStageObserver{}
		fut := &future{
			done:      make(chan struct{}),
			trackedAt: time.Now(),
			observers: []ProposalStageObserver{obs},
		}
		g.pendingProposals[1] = trackedFuture{future: fut, term: 1}

		var lastApplied uint64
		res, _ := g.applyCommittedEntries(ctx, [][]raftpb.Entry{{{Index: 1, Term: 1, Type: raftpb.EntryNormal, Data: payload}}}, &lastApplied, nil, sm, true)
		require.Len(t, res, 1)
		require.True(t, sm.sawCtxWrapped, "observer-bearing apply must wrap ctx with observers")
		require.Contains(t, obs.stages, "meta_create_slot_raft_commit_wait")
		require.Contains(t, obs.stages, "meta_create_slot_fsm_apply")
	})

	t.Run("persistReadyDurableInto_and_memberState_zero_hardstate_allocs", func(t *testing.T) {
		st := &noopAllocStorage{}
		mem := raft.NewMemoryStorage()
		sv := newStorageAdapter(st)
		sv.memory = newLoadedMemoryStorage(mem, st, raftpb.ConfState{})
		w := &storageWork{
			hasAppend: true,
			append:    raftpb.Message{Term: 3, Vote: 1, Commit: 10},
		}
		rd := storageAppendReady(w.append)
		allocs := testing.AllocsPerRun(50, func() {
			p, err := sv.persistReadyDurableInto(context.Background(), rd, &w.inlineHardState)
			if err != nil {
				t.Fatalf("persistReadyDurableInto error: %v", err)
			}
			if p.HardState == nil || p.HardState.Commit != 10 {
				t.Fatalf("unexpected HardState: %+v", p.HardState)
			}
			m := storageAppendMemberState(w)
			if m.HardState == nil || m.HardState.Commit != 10 {
				t.Fatalf("unexpected member HardState: %+v", m.HardState)
			}
		})
		require.Equal(t, 0.0, allocs, "HardState-only persistReadyDurableInto + storageAppendMemberState should allocate 0 objects, got %.2f", allocs)
	})

	t.Run("warm_applyCommittedEntries_allocation_bound", func(t *testing.T) {
		ctx := context.Background()
		sm := &recordingApplyScratchSM{}
		g := newTestSlot(sm)
		g.checkpoint = nil // isolate applyCommittedEntries scratch allocs from checkpoint sha256
		payload := makeTestProposalEnvelope(3, []byte("alloc-check"))
		entries := [][]raftpb.Entry{{
			{Index: 1, Term: 1, Type: raftpb.EntryNormal, Data: payload},
			{Index: 2, Term: 1, Type: raftpb.EntryNormal, Data: payload},
		}}
		res := make([]futureResolution, 0, 8)
		var lastApplied uint64
		// Warm scratch buffers.
		for i := 0; i < 4; i++ {
			res, _ = g.applyCommittedEntries(ctx, entries, &lastApplied, res[:0], sm, true)
		}
		sm.seenIndexes = sm.seenIndexes[:0]
		allocs := testing.AllocsPerRun(50, func() {
			sm.seenIndexes = sm.seenIndexes[:0]
			res, _ = g.applyCommittedEntries(ctx, entries, &lastApplied, res[:0], sm, true)
		})
		require.Equal(t, 0.0, allocs, "warm batched applyCommittedEntries should allocate 0 objects, got %.2f", allocs)
	})
}
