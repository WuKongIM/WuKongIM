package multiraft

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"go.etcd.io/raft/v3/raftpb"
)

// TestStorageWorkPoolAndCheckpointEncodeOptContract verifies failure modes for:
//  1. storagePipeline bounded storageWork pooling:
//     - Single-part (append-only) and two-part (append+apply) lifecycles recycle
//     storageWork ONLY after the final part completes/retires.
//     - Recycled storageWork is completely zeroed (no retained Entries/Responses/slot).
//     - storagePipeline.close() drains the pool and rejects subsequent recycling.
//     - Widened inlineResp [4] and inlineEntries [4] back multi-response / multi-entry
//     Ready messages across append and apply without aliasing.
//  2. Hand-written encodeCheckpointProof matches encoding/json.Marshal byte-for-byte
//     across every RecoveryCheckpoint field and ConfState combination, including
//     HTML/escape characters in ClusterID, and round-trips through decodeCheckpointProof.
func TestStorageWorkPoolAndCheckpointEncodeOptContract(t *testing.T) {
	t.Run("storage_work_pool_two_part_lifecycle_and_close_drain", func(t *testing.T) {
		budget, err := newStorageBudget(2, 4)
		require.NoError(t, err)
		p := newStoragePipeline(1, budget, nil)
		closed := false
		defer func() {
			if !closed {
				p.close()
			}
		}()

		g := &slot{id: 1, storagePipeline: p}

		// Two-part lifecycle (append + apply): must NOT recycle on append completion alone.
		w := p.acquireWork()
		require.NotNil(t, w)
		lease, ok := budget.reserveIntoWithReason(&w.inlineLease, g, 4096, storageAppendPart|storageApplyPart, nil)
		require.True(t, ok)
		w.slot = g
		w.lease = lease
		w.hasAppend = true
		w.hasApply = true
		w.armParts(storageAppendPart | storageApplyPart)

		w.completePart(storageAppendPart)
		p.workPoolMu.Lock()
		require.Empty(t, p.workFree, "storageWork must not recycle while apply part is still pending")
		p.workPoolMu.Unlock()

		// Completing the final part recycles and zeroes storageWork cleanly.
		w.completePart(storageApplyPart)
		p.workPoolMu.Lock()
		require.Len(t, p.workFree, 1)
		recycled := p.workFree[0]
		p.workPoolMu.Unlock()
		require.Same(t, w, recycled)
		require.Nil(t, recycled.slot)
		require.Nil(t, recycled.lease)
		require.False(t, recycled.hasAppend)
		require.False(t, recycled.hasApply)

		// Re-acquiring returns the pooled instance and duplicate retire is a safe no-op.
		w2 := p.acquireWork()
		require.Same(t, w, w2)
		lease2, ok := budget.reserveIntoWithReason(&w2.inlineLease, g, 4096, storageAppendPart, nil)
		require.True(t, ok)
		w2.slot = g
		w2.lease = lease2
		w2.armParts(storageAppendPart)
		w2.retire()
		w2.retire() // duplicate retire must not double-put
		p.workPoolMu.Lock()
		require.Len(t, p.workFree, 1)
		p.workPoolMu.Unlock()

		// Close drains the pool and rejects any late release.
		p.close()
		closed = true
		p.workPoolMu.Lock()
		require.Empty(t, p.workFree)
		require.True(t, p.workPoolClosed)
		p.workPoolMu.Unlock()

		p.releaseWork(&storageWork{})
		p.workPoolMu.Lock()
		require.Empty(t, p.workFree)
		p.workPoolMu.Unlock()
	})

	t.Run("widened_inline_resp_and_entries_sliced_across_append_and_apply", func(t *testing.T) {
		var w storageWork
		appendMsg := raftpb.Message{
			Type: raftpb.MsgStorageAppend,
			Entries: []raftpb.Entry{
				{Index: 1, Term: 2, Data: []byte("e1")},
				{Index: 2, Term: 2, Data: []byte("e2")},
			},
			Responses: []raftpb.Message{
				{Type: raftpb.MsgStorageAppendResp, To: 1, Index: 2},
				{Type: raftpb.MsgApp, To: 2, Index: 2},
			},
		}
		applyMsg := raftpb.Message{
			Type: raftpb.MsgStorageApply,
			Entries: []raftpb.Entry{
				{Index: 1, Term: 2, Data: []byte("e1")},
			},
			Responses: []raftpb.Message{
				{Type: raftpb.MsgStorageApplyResp, To: 1, Index: 1},
			},
		}
		w.append = appendMsg
		w.hasAppend = true
		w.apply = applyMsg
		w.hasApply = true

		w.cloneMessagesIntoInline()

		require.Len(t, w.append.Entries, 2)
		require.Len(t, w.append.Responses, 2)
		require.Len(t, w.apply.Entries, 1)
		require.Len(t, w.apply.Responses, 1)
		// Verify append and apply slices do not alias each other.
		require.NotSame(t, &w.append.Entries[0], &w.apply.Entries[0])
		require.NotSame(t, &w.append.Responses[0], &w.apply.Responses[0])
		// Verify slices live inside w's inline arrays.
		require.Same(t, &w.inlineEntries[0], &w.append.Entries[0])
		require.Same(t, &w.inlineEntries[2], &w.apply.Entries[0])
		require.Same(t, &w.inlineResp[0], &w.append.Responses[0])
		require.Same(t, &w.inlineResp[2], &w.apply.Responses[0])
	})

	t.Run("encode_checkpoint_proof_byte_exact_vs_json_marshal", func(t *testing.T) {
		var d1, d2, d3 [32]byte
		for i := range d1 {
			d1[i] = byte(i)
			d2[i] = byte(255 - i)
			d3[i] = byte(i*7 + 3)
		}
		cases := []RecoveryCheckpoint{
			{
				LiveEpoch:          999, // json:"-" must be omitted
				Version:            1,
				ClusterID:          "three-node-mixed-send",
				NodeID:             1,
				SlotID:             12,
				OwnershipDigest:    d1,
				SnapshotIndex:      0,
				SnapshotTerm:       0,
				SnapshotDigest:     [32]byte{},
				AppliedIndex:       42,
				AppliedTerm:        3,
				ConfigAppliedIndex: 1,
				ConfState: raftpb.ConfState{
					Voters: []uint64{1, 2, 3},
				},
				LogDigest: d3,
			},
			{
				Version:            1,
				ClusterID:          "cluster-with-<special>&\"chars\"\\中文",
				NodeID:             7,
				SlotID:             256,
				OwnershipDigest:    d2,
				SnapshotIndex:      100,
				SnapshotTerm:       5,
				SnapshotDigest:     d1,
				AppliedIndex:       150,
				AppliedTerm:        6,
				ConfigAppliedIndex: 120,
				ConfState: raftpb.ConfState{
					Voters:         []uint64{1, 2, 3},
					Learners:       []uint64{4},
					VotersOutgoing: []uint64{1, 2},
					LearnersNext:   []uint64{5, 6},
					AutoLeave:      true,
				},
				LogDigest: d2,
			},
			{
				Version:   1,
				ClusterID: "",
				NodeID:    2,
				SlotID:    3,
				ConfState: raftpb.ConfState{},
			},
		}
		for i, tc := range cases {
			want, err := json.Marshal(tc)
			require.NoError(t, err, "case %d", i)
			got, err := encodeCheckpointProof(tc)
			require.NoError(t, err, "case %d", i)
			require.True(t, bytes.Equal(want, got), "case %d mismatch:\nwant=%s\ngot =%s", i, string(want), string(got))

			if tc.AppliedIndex > 0 {
				decoded, ok := decodeCheckpointProof(got)
				require.True(t, ok, "case %d decode failed", i)
				expected := tc
				expected.LiveEpoch = 0
				require.Equal(t, expected, decoded, "case %d roundtrip mismatch", i)
			}
		}

		// Verify normal ASCII ClusterID encodes with only 1 allocation (the output byte slice).
		allocs := testing.AllocsPerRun(100, func() {
			b, err := encodeCheckpointProof(cases[0])
			if err != nil || len(b) == 0 {
				t.Fatalf("encodeCheckpointProof failed: %v", err)
			}
		})
		require.LessOrEqual(t, allocs, float64(1), "encodeCheckpointProof should allocate at most 1 output buffer")
	})
}
