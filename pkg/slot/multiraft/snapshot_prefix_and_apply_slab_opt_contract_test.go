package multiraft

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.etcd.io/raft/v3/raftpb"
)

type borrowedContractSM struct {
	prefixData []byte
	borrowed   bool
}

func (m *borrowedContractSM) Apply(context.Context, Command) ([]byte, error) { return nil, nil }
func (m *borrowedContractSM) Restore(context.Context, Snapshot) error        { return nil }
func (m *borrowedContractSM) Snapshot(context.Context) (Snapshot, error) {
	return Snapshot{Data: append([]byte(nil), m.prefixData...)}, nil
}
func (m *borrowedContractSM) SnapshotWithPrefix(_ context.Context, prefixLen int) (Snapshot, error) {
	out := make([]byte, prefixLen+len(m.prefixData))
	copy(out[prefixLen:], m.prefixData)
	return Snapshot{Data: out}, nil
}
func (m *borrowedContractSM) SupportsBorrowedApplyCommandData() bool { return m.borrowed }

// TestSnapshotPrefixAndApplySlabOptContract defines all failure modes for:
//  1. PrefixSnapshotStateMachine in-place header stamping vs encodeSlotSnapshotData:
//     - Byte-for-byte identical output and exact decodeSlotSnapshotData round-trip.
//     - Short/empty buffer safely falls back to encodeSlotSnapshotData.
//  2. BorrowedApplyCommandStateMachine + pooled storageWork.applyDataSlab:
//     - Normal w.apply.Entries reuse w.applyDataSlab with 0 heap allocs/op on
//     recycled storageWork when supportsBorrowedApplyData is true.
//     - w.append.Entries ALWAYS stay detached (mutating applyDataSlab never
//     corrupts w.append.Entries[i].Data).
//     - Non-borrowed StateMachines, EntryConfChange, and Snapshot messages
//     NEVER use applyDataSlab.
//     - Oversized applyDataSlab (> maxPooledStorageWorkApplyData) is discarded
//     on releaseWork so pooled memory stays strictly bounded.
func TestSnapshotPrefixAndApplySlabOptContract(t *testing.T) {
	t.Run("stamp_header_matches_encode_and_handles_fallback", func(t *testing.T) {
		payload := []byte("WKDB-payload-bytes-for-slot-snapshot")
		const cfgIdx uint64 = 424242

		want := encodeSlotSnapshotData(payload, cfgIdx)
		sm := &borrowedContractSM{prefixData: payload}
		snap, err := sm.SnapshotWithPrefix(context.Background(), slotSnapshotDataHeaderSize)
		require.NoError(t, err)
		got := stampSlotSnapshotDataHeader(snap.Data, cfgIdx)
		require.True(t, bytes.Equal(want, got))
		require.Same(t, &snap.Data[0], &got[0], "stamping header must reuse prefixed buffer without copying")

		decPayload, decIdx, err := decodeSlotSnapshotData(got)
		require.NoError(t, err)
		require.Equal(t, cfgIdx, decIdx)
		require.Equal(t, payload, decPayload)

		// Short buffer fallback must not panic.
		short := stampSlotSnapshotDataHeader([]byte("short"), cfgIdx)
		decShort, decShortIdx, err := decodeSlotSnapshotData(short)
		require.NoError(t, err)
		require.Equal(t, cfgIdx, decShortIdx)
		require.Equal(t, []byte("short"), decShort)
	})

	t.Run("storage_work_apply_data_slab_isolation_zero_alloc_and_cap", func(t *testing.T) {
		budget, err := newStorageBudget(2, 4)
		require.NoError(t, err)
		p := newStoragePipeline(1, budget, nil)
		defer p.close()

		borrowedSlot := &slot{id: 1, storagePipeline: p, supportsBorrowedApplyData: true}
		detachedSlot := &slot{id: 2, storagePipeline: p, supportsBorrowedApplyData: false}

		appendPayload := []byte("append-entry-must-stay-detached")
		applyPayload := []byte("apply-entry-uses-pooled-slab")

		w := p.acquireWork()
		w.slot = borrowedSlot
		w.hasAppend = true
		w.hasApply = true
		w.append = raftpb.Message{
			Entries: []raftpb.Entry{{Index: 1, Term: 1, Type: raftpb.EntryNormal, Data: appendPayload}},
		}
		w.apply = raftpb.Message{
			Entries: []raftpb.Entry{{Index: 1, Term: 1, Type: raftpb.EntryNormal, Data: applyPayload}},
		}
		w.cloneMessagesIntoInline()

		require.Equal(t, appendPayload, w.append.Entries[0].Data)
		require.Equal(t, applyPayload, w.apply.Entries[0].Data)
		require.NotEmpty(t, w.applyDataSlab)
		require.Same(t, &w.applyDataSlab[0], &w.apply.Entries[0].Data[0], "borrowed apply entry must use w.applyDataSlab")

		// Mutating applyDataSlab must NOT affect w.append.Entries[0].Data!
		savedAppend := w.append.Entries[0].Data
		w.applyDataSlab[0] ^= 0xFF
		require.Equal(t, appendPayload, savedAppend, "w.append.Entries must remain independently detached")

		// Release recycles w with len(applyDataSlab)==0 and cap preserved.
		p.releaseWork(w)
		w2 := p.acquireWork()
		require.Same(t, w, w2)
		require.Len(t, w2.applyDataSlab, 0)
		require.GreaterOrEqual(t, cap(w2.applyDataSlab), len(applyPayload))

		// Warm steady-state apply-only clone must allocate 0 bytes/op.
		warmEntries := []raftpb.Entry{{Index: 2, Term: 1, Type: raftpb.EntryNormal, Data: applyPayload}}
		allocs := testing.AllocsPerRun(20, func() {
			w2.slot = borrowedSlot
			w2.hasAppend = false
			w2.hasApply = true
			w2.apply = raftpb.Message{Entries: warmEntries}
			w2.cloneMessagesIntoInline()
		})
		require.Equal(t, float64(0), allocs, "warm borrowed apply clone must allocate 0 allocs/op")

		// Non-borrowed slot must NOT alias applyDataSlab.
		w2.slot = detachedSlot
		w2.hasAppend = false
		w2.hasApply = true
		w2.apply = raftpb.Message{
			Entries: []raftpb.Entry{{Index: 3, Term: 1, Type: raftpb.EntryNormal, Data: applyPayload}},
		}
		w2.cloneMessagesIntoInline()
		require.NotSame(t, &w2.applyDataSlab[:cap(w2.applyDataSlab)][0], &w2.apply.Entries[0].Data[0],
			"non-borrowed StateMachine must receive detached apply entry bytes")

		// EntryConfChange must NOT use applyDataSlab even on borrowed slot.
		w2.slot = borrowedSlot
		w2.apply = raftpb.Message{
			Entries: []raftpb.Entry{{Index: 4, Term: 1, Type: raftpb.EntryConfChangeV2, Data: applyPayload}},
		}
		w2.cloneMessagesIntoInline()
		require.NotSame(t, &w2.applyDataSlab[:cap(w2.applyDataSlab)][0], &w2.apply.Entries[0].Data[0],
			"ConfChange entries must remain detached")

		// Oversized apply payload (> maxPooledStorageWorkApplyData) drops slab on releaseWork.
		bigPayload := make([]byte, maxPooledStorageWorkApplyData+1024)
		w2.slot = borrowedSlot
		w2.apply = raftpb.Message{
			Entries: []raftpb.Entry{{Index: 5, Term: 1, Type: raftpb.EntryNormal, Data: bigPayload}},
		}
		w2.cloneMessagesIntoInline()
		require.Equal(t, len(bigPayload), len(w2.apply.Entries[0].Data))
		p.releaseWork(w2)

		w3 := p.acquireWork()
		require.Same(t, w2, w3)
		require.Nil(t, w3.applyDataSlab, "oversized applyDataSlab must be discarded on releaseWork")
		p.releaseWork(w3)
	})
}
