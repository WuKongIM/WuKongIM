package meta

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestMetaBatchRecoveryAndLazyTableRowsOptContract defines Round 20 contracts
// for pooled recovery checkpoint staging/apply and lazy batchCommitState.tableRows:
//  1. Realistic ~700B recovery proofs isolate caller slice mutations after
//     SetSlotRecoveryCheckpointAt staging and commit exact bytes.
//  2. Oversized proofs (> 4 KiB) fall back cleanly to heap without panicking
//     or retaining oversized buffers in metaBatchBufs after Close().
//  3. Multiple recovery checkpoint ops in one Batch preserve exact per-op proofs.
//  4. Lazy batchCommitState.tableRows preserves full read-your-own-writes
//     visibility for tableRow-mutating batches while staying nil for batches
//     that never touch tableRows.
//  5. Warm SetSlotRecoveryCheckpointAt + applyRecoveryCheckpointOp eliminates
//     proof clone, escaped stackVal, and value slice heap allocations.
func TestMetaBatchRecoveryAndLazyTableRowsOptContract(t *testing.T) {
	openSealed := func(t *testing.T) (string, *DB, *MetaDB) {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "meta")
		db, err := Open(dir)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		mdb := db.MetaDB()
		require.NoError(t, mdb.EnableRecoveryCheckpoints())
		return dir, db, mdb
	}

	t.Run("caller_mutation_isolation_and_multi_op_proofs", func(t *testing.T) {
		dir, db, mdb := openSealed(t)
		ctx := context.Background()

		proof1 := bytes.Repeat([]byte("A"), 700)
		proof2 := bytes.Repeat([]byte("B"), 720)
		want1 := bytes.Clone(proof1)
		want2 := bytes.Clone(proof2)

		b := mdb.NewBatch()
		require.NoError(t, b.SetSlotRecoveryCheckpoint(1, 10, proof1))
		require.NoError(t, b.SetSlotRecoveryCheckpoint(2, 20, proof2))
		// Mutate caller buffers after staging; Batch must own isolated copies.
		for i := range proof1 {
			proof1[i] = 'X'
		}
		for i := range proof2 {
			proof2[i] = 'Y'
		}
		require.NoError(t, b.Commit(ctx))
		require.Nil(t, b.commitState.tableRows, "recovery-only commit must not allocate tableRows map")
		require.NoError(t, b.Close())

		require.NoError(t, db.Close())
		reopened, err := Open(dir)
		require.NoError(t, err)
		t.Cleanup(func() { _ = reopened.Close() })
		rmdb := reopened.MetaDB()
		require.NoError(t, rmdb.EnableRecoveryCheckpoints())

		idx1, got1, ok1, err := rmdb.SlotRecoveryCheckpoint(ctx, 1)
		require.NoError(t, err)
		require.True(t, ok1)
		require.Equal(t, uint64(10), idx1)
		require.Equal(t, want1, got1)

		idx2, got2, ok2, err := rmdb.SlotRecoveryCheckpoint(ctx, 2)
		require.NoError(t, err)
		require.True(t, ok2)
		require.Equal(t, uint64(20), idx2)
		require.Equal(t, want2, got2)
	})

	t.Run("oversized_proof_fallback_does_not_retain_oversized_pool_buf", func(t *testing.T) {
		_, _, mdb := openSealed(t)
		ctx := context.Background()

		largeProof := bytes.Repeat([]byte("Z"), 8<<10)
		b := mdb.NewBatch()
		require.NoError(t, b.SetSlotRecoveryCheckpoint(3, 30, largeProof))
		require.NoError(t, b.Commit(ctx))
		require.NoError(t, b.Close())

		bufs := mdb.borrowBatchBufs()
		require.LessOrEqual(t, cap(bufs.recoveryProofBuf), maxPooledMetaBatchRecoveryProof)
		mdb.releaseBatchBufs(bufs)
	})

	t.Run("lazy_tableRows_preserves_read_your_own_writes", func(t *testing.T) {
		_, _, mdb := openSealed(t)
		ctx := context.Background()
		hs := HashSlot(7)

		b := mdb.NewBatch()
		require.NoError(t, b.UpsertUser(hs, User{UID: "u1", Token: "tok1"}))
		require.NoError(t, b.UpsertUser(hs, User{UID: "u1", Token: "tok2"}))
		require.NoError(t, b.Commit(ctx))
		require.NotNil(t, b.commitState.tableRows, "tableRow-mutating commit must lazily initialize tableRows")
		require.NoError(t, b.Close())

		got, ok, err := mdb.HashSlot(hs).GetUser(ctx, "u1")
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "tok2", got.Token)
	})

	t.Run("valueSlab_prefix_isolation_on_applyRecoveryCheckpointOp", func(t *testing.T) {
		_, _, mdb := openSealed(t)
		proof := bytes.Repeat([]byte("Q"), 700)
		b := mdb.NewBatch()
		defer b.Close()
		require.NoError(t, b.SetSlotRecoveryCheckpointAt(9, 55, proof, mdb.RecoveryEpoch()))
		eb := mdb.engine.NewBatch()
		defer eb.Close()

		state := b.ensureCommitState()
		state.keyScratch1 = b.pooledBufs.keyScratch1[:0]
		state.valueSlab = append(b.pooledBufs.valueSlab[:0], "prior-overlay-bytes"...)
		priorView := state.valueSlab[:len("prior-overlay-bytes")]

		require.NoError(t, applyRecoveryCheckpointOp(mdb, state, eb, &b.recoveryOps[0], b.recoveryProofBuf))
		require.Equal(t, "prior-overlay-bytes", string(priorView),
			"applyRecoveryCheckpointOp must not overwrite earlier valueSlab slices")
		require.Equal(t, len("prior-overlay-bytes"), len(state.valueSlab))
	})

	t.Run("warm_recovery_checkpoint_staging_and_apply_zero_allocs", func(t *testing.T) {
		_, _, mdb := openSealed(t)
		proof := bytes.Repeat([]byte("P"), 700)
		epoch := mdb.RecoveryEpoch()

		for i := 0; i < 4; i++ {
			b := mdb.NewBatch()
			require.NoError(t, b.SetSlotRecoveryCheckpointAt(1, uint64(i+1), proof, epoch))
			eb := mdb.engine.NewBatch()
			state := b.ensureCommitState()
			if b.pooledBufs != nil {
				state.keyScratch1 = b.pooledBufs.keyScratch1[:0]
				state.valueSlab = b.pooledBufs.valueSlab[:0]
			}
			require.NoError(t, applyRecoveryCheckpointOp(mdb, state, eb, &b.recoveryOps[0], b.recoveryProofBuf))
			require.NoError(t, eb.Close())
			require.NoError(t, b.Close())
		}

		b := mdb.NewBatch()
		defer b.Close()
		eb := mdb.engine.NewBatch()
		defer eb.Close()
		state := b.ensureCommitState()
		state.keyScratch1 = b.pooledBufs.keyScratch1[:0]
		state.valueSlab = b.pooledBufs.valueSlab[:0]
		require.NoError(t, b.SetSlotRecoveryCheckpointAt(1, 100, proof, epoch))
		require.NoError(t, applyRecoveryCheckpointOp(mdb, state, eb, &b.recoveryOps[0], b.recoveryProofBuf))
		require.NoError(t, eb.Reset())

		allocs := testing.AllocsPerRun(50, func() {
			b.ops = b.ops[:0]
			b.slotAppliedOps = b.slotAppliedOps[:0]
			b.recoveryOps = b.recoveryOps[:0]
			b.recoveryProofBuf = b.recoveryProofBuf[:0]
			if err := b.SetSlotRecoveryCheckpointAt(1, 101, proof, epoch); err != nil {
				t.Fatalf("SetSlotRecoveryCheckpointAt error: %v", err)
			}
			if err := applyRecoveryCheckpointOp(mdb, state, eb, &b.recoveryOps[0], b.recoveryProofBuf); err != nil {
				t.Fatalf("applyRecoveryCheckpointOp error: %v", err)
			}
			if err := eb.Reset(); err != nil {
				t.Fatalf("eb.Reset error: %v", err)
			}
		})
		require.Equal(t, 0.0, allocs, "warm 700B recovery checkpoint staging+apply should allocate 0 objects, got %.2f", allocs)
	})
}
