package multiraft

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
	"go.etcd.io/raft/v3/raftpb"
)

// TestStorageAppendResponseEntryShareOptContract defines all failure modes for
// sharing freshly-detached immutable append entries across follower MsgApp
// responses inside cloneStorageMessageWithSlab before implementation:
//  1. Follower MsgApp responses whose entries match (full or contiguous suffix)
//     the freshly detached immutable c.Entries reuse c.Entries[off:off+n:off+n]
//     with full-slice capacity isolation (cap == len), zero extra entry/data
//     allocations, and full detachment from original input slices.
//  2. Mismatched MsgApp entries (different Index, Term, Type, or Data bytes)
//     still clone independently without aliasing c.Entries.
//  3. When dataSlabPtr != nil (pooled applyDataSlab), Responses NEVER share
//     pooled slab memory.
//  4. Inline entry capacity covers 6-entry MsgStorageAppend without heap entry
//     slice allocation, and applyDataSlab rounds growth to power-of-2 within
//     maxPooledStorageWorkApplyData.
func TestStorageAppendResponseEntryShareOptContract(t *testing.T) {
	makeAppendMsg := func(n int) raftpb.Message {
		entries := make([]raftpb.Entry, n)
		for i := 0; i < n; i++ {
			entries[i] = raftpb.Entry{
				Term:  7,
				Index: uint64(100 + i),
				Type:  raftpb.EntryNormal,
				Data:  bytes.Repeat([]byte{byte('a' + i%26)}, 128),
			}
		}
		return raftpb.Message{
			Type:    raftpb.MsgStorageAppend,
			From:    1,
			To:      1,
			Term:    7,
			Entries: entries,
			Responses: []raftpb.Message{
				{Type: raftpb.MsgStorageAppendResp, From: 1, To: 1, Term: 7, Index: uint64(100 + n - 1)},
				{Type: raftpb.MsgApp, From: 1, To: 2, Term: 7, Index: 99, LogTerm: 7, Entries: entries},
				{Type: raftpb.MsgApp, From: 1, To: 3, Term: 7, Index: 101, LogTerm: 7, Entries: entries[2:]},
			},
		}
	}

	t.Run("detachment_isolation_and_mismatch_safety", func(t *testing.T) {
		orig := makeAppendMsg(6)
		wantData0 := append([]byte(nil), orig.Entries[0].Data...)
		wantData2 := append([]byte(nil), orig.Entries[2].Data...)

		var inlineResp [inlineStorageRespCap]raftpb.Message
		var inlineEntries [inlineStorageEntriesCap]raftpb.Entry
		cloned := cloneStorageMessageWithSlab(orig, inlineResp[:0], inlineEntries[:0], nil)

		// Mutate original backing bytes after clone — cloned Entries and Responses must be untouched.
		orig.Entries[0].Data[0] ^= 0xff
		orig.Entries[2].Data[0] ^= 0xff
		require.Equal(t, wantData0, cloned.Entries[0].Data)
		require.Equal(t, wantData0, cloned.Responses[1].Entries[0].Data)
		require.Equal(t, wantData2, cloned.Responses[2].Entries[0].Data)

		// Shared responses must have full-slice isolation so append cannot alias c.Entries.
		require.Equal(t, len(cloned.Responses[1].Entries), cap(cloned.Responses[1].Entries))
		require.Equal(t, len(cloned.Responses[2].Entries), cap(cloned.Responses[2].Entries))
		require.Same(t, &cloned.Entries[0].Data[0], &cloned.Responses[1].Entries[0].Data[0],
			"matching full MsgApp response should share freshly detached immutable c.Entries data")
		require.Same(t, &cloned.Entries[2].Data[0], &cloned.Responses[2].Entries[0].Data[0],
			"matching suffix MsgApp response should share freshly detached immutable c.Entries data")

		// Mismatched MsgApp entry data must NOT alias c.Entries.
		mismatch := makeAppendMsg(4)
		alt := make([]raftpb.Entry, 2)
		alt[0] = raftpb.Entry{Term: 7, Index: 100, Type: raftpb.EntryNormal, Data: bytes.Repeat([]byte{'Z'}, 128)}
		alt[1] = raftpb.Entry{Term: 7, Index: 101, Type: raftpb.EntryNormal, Data: bytes.Repeat([]byte{'Y'}, 128)}
		mismatch.Responses[1].Entries = alt
		clonedMismatch := cloneStorageMessageWithSlab(mismatch, nil, nil, nil)
		require.Equal(t, bytes.Repeat([]byte{'Z'}, 128), clonedMismatch.Responses[1].Entries[0].Data)
		require.NotEqual(t, clonedMismatch.Entries[0].Data, clonedMismatch.Responses[1].Entries[0].Data)

		// When dataSlabPtr != nil (pooled applyDataSlab), Responses must NEVER share the pooled slab.
		var slab []byte
		pooled := makeAppendMsg(3)
		clonedPooled := cloneStorageMessageWithSlab(pooled, nil, nil, &slab)
		require.NotEmpty(t, slab)
		slab[0] ^= 0xff
		require.Equal(t, wantData0, clonedPooled.Responses[1].Entries[0].Data,
			"response entries must never alias pooled applyDataSlab")
	})

	t.Run("allocation_budget_and_apply_slab_power_of_two", func(t *testing.T) {
		if raceEnabled {
			t.Skip("allocation assertions disabled under -race")
		}
		budget, err := newStorageBudget(2, 4)
		require.NoError(t, err)
		p := newStoragePipeline(1, budget, nil)
		defer p.close()

		msg6 := makeAppendMsg(6)
		// 6-entry MsgStorageAppend with 2 follower MsgApp responses + 1 local resp:
		// Must allocate ONLY 1 heap object (the single detached dataSlab for c.Entries).
		// Before optimization: 1 entry slice (>4) + 1 dataSlab + 2*(entry slice + dataSlab) = 6 allocs/op.
		allocs := testing.AllocsPerRun(100, func() {
			w := p.acquireWork()
			w.hasAppend = true
			w.append = msg6
			w.cloneMessagesIntoInline()
			if len(w.append.Entries) != 6 || len(w.append.Responses[1].Entries) != 6 || len(w.append.Responses[2].Entries) != 4 {
				t.Fatal("unexpected cloned lengths")
			}
			p.releaseWork(w)
		})
		require.LessOrEqual(t, allocs, 1.0, "6-entry MsgStorageAppend + 2 follower MsgApp allocs = %.1f, want <= 1", allocs)

		// applyDataSlab should round growth capacity up to power-of-2 within
		// maxPooledStorageWorkApplyData so slight step increases reuse without reallocating.
		var slab []byte
		applySmall := raftpb.Message{
			Type:    raftpb.MsgStorageApply,
			Entries: []raftpb.Entry{{Term: 7, Index: 1, Type: raftpb.EntryNormal, Data: bytes.Repeat([]byte{'x'}, 192)}},
		}
		_ = cloneStorageMessageWithSlab(applySmall, nil, nil, &slab)
		require.GreaterOrEqual(t, cap(slab), 256, "applyDataSlab cap=%d should round 192 up to >= 256", cap(slab))
		require.LessOrEqual(t, cap(slab), maxPooledStorageWorkApplyData)
	})
}
