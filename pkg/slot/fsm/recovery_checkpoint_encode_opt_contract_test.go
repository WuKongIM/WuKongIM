package fsm

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
	"go.etcd.io/raft/v3/raftpb"
)

// TestRecoveryCheckpointAppendBinaryAndStageOptContract enforces the Round 22
// zero-allocation recovery checkpoint encoding and staging contracts:
//  1. RecoveryCheckpoint.AppendBinary produces byte-for-byte identical output
//     to MarshalBinary and encoding/json.Marshal across ASCII and non-ASCII
//     ClusterIDs and ConfState field combinations.
//  2. Warm RecoveryCheckpoint.AppendBinary(dst[:0]) reuses dst with 0 allocs/op.
//  3. stateMachine.stageRecoveryCheckpoint reuses proofEncodeBuf without
//     aliasing multiple checkpoints staged in the same WriteBatch and achieves
//     0 allocs/op on warm ASCII checkpoint staging.
func TestRecoveryCheckpointAppendBinaryAndStageOptContract(t *testing.T) {
	makeDigest := func(seed byte) [32]byte {
		var d [32]byte
		for i := range d {
			d[i] = seed + byte(i)
		}
		return d
	}

	t.Run("append_binary_matches_marshal_and_json", func(t *testing.T) {
		cases := []struct {
			name  string
			proof multiraft.RecoveryCheckpoint
		}{
			{
				name: "ascii_minimal",
				proof: multiraft.RecoveryCheckpoint{
					Version:            1,
					ClusterID:          "wk-prod-cluster-1",
					NodeID:             1,
					SlotID:             7,
					OwnershipDigest:    makeDigest(1),
					AppliedIndex:       42,
					AppliedTerm:        3,
					ConfigAppliedIndex: 5,
					ConfState: raftpb.ConfState{
						Voters: []uint64{1, 2, 3},
					},
					LogDigest: makeDigest(10),
				},
			},
			{
				name: "ascii_full_confstate_and_snapshot",
				proof: multiraft.RecoveryCheckpoint{
					Version:            1,
					ClusterID:          "wk-cluster-full",
					NodeID:             2,
					SlotID:             12,
					OwnershipDigest:    makeDigest(20),
					SnapshotIndex:      100,
					SnapshotTerm:       4,
					SnapshotDigest:     makeDigest(30),
					AppliedIndex:       256,
					AppliedTerm:        5,
					ConfigAppliedIndex: 200,
					ConfState: raftpb.ConfState{
						Voters:         []uint64{1, 2, 3},
						Learners:       []uint64{4},
						VotersOutgoing: []uint64{1, 2, 5},
						LearnersNext:   []uint64{6},
						AutoLeave:      true,
					},
					LogDigest: makeDigest(40),
				},
			},
			{
				name: "non_ascii_fallback",
				proof: multiraft.RecoveryCheckpoint{
					Version:         1,
					ClusterID:       "cluster-中文-\"quoted\"",
					NodeID:          3,
					SlotID:          9,
					OwnershipDigest: makeDigest(50),
					AppliedIndex:    99,
					AppliedTerm:     2,
					ConfState:       raftpb.ConfState{Voters: []uint64{1, 2, 3}},
					LogDigest:       makeDigest(60),
				},
			},
		}

		buf := make([]byte, 0, 1024)
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				wantJSON, err := json.Marshal(tc.proof)
				require.NoError(t, err)
				wantMarshal, err := tc.proof.MarshalBinary()
				require.NoError(t, err)
				require.Equal(t, wantJSON, wantMarshal)

				prefix := []byte("prefix:")
				buf = append(buf[:0], prefix...)
				got, err := tc.proof.AppendBinary(buf)
				require.NoError(t, err)
				require.True(t, bytes.HasPrefix(got, prefix))
				require.Equal(t, wantJSON, got[len(prefix):])
			})
		}
	})

	t.Run("warm_append_binary_zero_allocs", func(t *testing.T) {
		proof := multiraft.RecoveryCheckpoint{
			Version:            1,
			ClusterID:          "wk-bench-cluster",
			NodeID:             1,
			SlotID:             4,
			OwnershipDigest:    makeDigest(7),
			SnapshotIndex:      50,
			SnapshotTerm:       2,
			SnapshotDigest:     makeDigest(9),
			AppliedIndex:       12345,
			AppliedTerm:        6,
			ConfigAppliedIndex: 100,
			ConfState:          raftpb.ConfState{Voters: []uint64{1, 2, 3}},
			LogDigest:          makeDigest(13),
		}
		buf := make([]byte, 0, 1024)
		var err error
		buf, err = proof.AppendBinary(buf[:0])
		require.NoError(t, err)
		backingPtr := &buf[:cap(buf)][0]

		allocs := testing.AllocsPerRun(50, func() {
			buf, err = proof.AppendBinary(buf[:0])
			if err != nil {
				t.Fatalf("AppendBinary error: %v", err)
			}
		})
		require.Equal(t, float64(0), allocs, "warm AppendBinary must allocate 0 objects")
		require.Equal(t, backingPtr, &buf[:cap(buf)][0], "warm AppendBinary must reuse dst backing array")
	})

	t.Run("stage_recovery_checkpoint_isolation_and_zero_allocs", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "meta")
		db, err := metadb.Open(dir)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.MetaDB().EnableRecoveryCheckpoints())

		smRaw, err := NewStateMachineWithHashSlots(db, 5, []uint16{10, 11})
		require.NoError(t, err)
		sm := smRaw.(*stateMachine)
		ownership := sm.recoveryOwnership()
		epoch := db.MetaDB().RecoveryEpoch()

		proof1 := multiraft.RecoveryCheckpoint{
			LiveEpoch:          epoch,
			Version:            1,
			ClusterID:          "wk-stage-test",
			NodeID:             1,
			SlotID:             5,
			OwnershipDigest:    ownership,
			AppliedIndex:       101,
			AppliedTerm:        2,
			ConfigAppliedIndex: 1,
			ConfState:          raftpb.ConfState{Voters: []uint64{1, 2, 3}},
			LogDigest:          makeDigest(101),
		}
		proof2 := proof1
		proof2.AppliedIndex = 102
		proof2.LogDigest = makeDigest(102)

		want2, err := proof2.MarshalBinary()
		require.NoError(t, err)

		// Stage two proofs sequentially into one WriteBatch; the final committed proof must match proof2 exactly.
		wb := db.NewWriteBatch()
		require.NoError(t, sm.stageRecoveryCheckpoint(wb, multiraft.Command{SlotID: 5, Index: 101, Term: 2, Checkpoint: &proof1}))
		require.NoError(t, sm.stageRecoveryCheckpoint(wb, multiraft.Command{SlotID: 5, Index: 102, Term: 2, Checkpoint: &proof2}))
		require.NoError(t, wb.Commit())
		require.NoError(t, wb.Close())
		require.NoError(t, db.Close())

		reopened, err := metadb.Open(dir)
		require.NoError(t, err)
		t.Cleanup(func() { _ = reopened.Close() })
		require.NoError(t, reopened.MetaDB().EnableRecoveryCheckpoints())

		idx, gotProof, ok, err := reopened.MetaDB().SlotRecoveryCheckpoint(context.Background(), 5)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, uint64(102), idx)
		require.Equal(t, want2, gotProof)

		// Warm stageRecoveryCheckpoint must reuse sm.proofEncodeBuf and batch recoveryProofBuf with 0 allocs/op.
		smWarmRaw, err := NewStateMachineWithHashSlots(reopened, 5, []uint16{10, 11})
		require.NoError(t, err)
		sm = smWarmRaw.(*stateMachine)
		proof2.OwnershipDigest = sm.recoveryOwnership()
		proof2.LiveEpoch = reopened.MetaDB().RecoveryEpoch()
		cmd := multiraft.Command{SlotID: 5, Index: 102, Term: 2, Checkpoint: &proof2}
		wbWarm := reopened.NewWriteBatch()
		require.NoError(t, sm.stageRecoveryCheckpoint(wbWarm, cmd))
		require.NoError(t, wbWarm.Close())

		allocs := testing.AllocsPerRun(50, func() {
			b := reopened.NewWriteBatch()
			if err := sm.stageRecoveryCheckpoint(b, cmd); err != nil {
				t.Fatalf("stageRecoveryCheckpoint error: %v", err)
			}
			_ = b.Close()
		})
		baseAllocs := testing.AllocsPerRun(50, func() {
			b := reopened.NewWriteBatch()
			_ = b.Close()
		})
		require.LessOrEqual(t, allocs-baseAllocs, float64(0.5), "stageRecoveryCheckpoint must add 0 allocs/op over NewWriteBatch/Close (got delta %.2f, total %.2f vs base %.2f)", allocs-baseAllocs, allocs, baseAllocs)
	})
}
