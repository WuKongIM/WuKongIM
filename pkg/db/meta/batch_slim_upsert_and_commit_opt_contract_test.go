package meta

import (
	"bytes"
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/stretchr/testify/require"
)

// TestMetaBatchSlim192IndexFreeUpsertAndUncancellableCommitOptContract enforces
// the Round 25 MetaDB Batch contracts:
//  1. reflect.TypeOf(Batch{}).Size() stays <= 192 bytes by housing inline op
//     arrays, inline slot arrays, and rare staging overlay maps inside pooled
//     metaBatchBufs (with automatic fallback when pooledBufs == nil).
//  2. Warm index-free StageUpsert (such as deviceTable.StageUpsert) encodes
//     primary key and value directly into pooled batch staging slab with 0 heap
//     allocations, skips unused disk point-reads during Commit when no later op
//     reads tableRows, and still preserves exact same-batch read-your-own-writes
//     when followed by StageCreate, StageUpdate, or oversized values.
//  3. Batch.Commit skips context.WithoutCancel heap boxing when ctx.Done() == nil
//     (e.g. context.Background() in Slot FSM ApplyBatch) while preserving
//     context values, pre-lock cancellation checks, and post-lock detachment
//     for cancellable contexts.
func TestMetaBatchSlim192IndexFreeUpsertAndUncancellableCommitOptContract(t *testing.T) {
	openDB := func(t *testing.T) *MetaDB {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "meta")
		db, err := Open(dir)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		return db.MetaDB()
	}

	t.Run("batch_struct_size_192_budget", func(t *testing.T) {
		got := reflect.TypeOf(Batch{}).Size()
		require.LessOrEqual(t, got, uintptr(192), "Batch struct size must fit in <= 192-byte size class, got %d", got)
	})

	t.Run("warm_device_stage_upsert_zero_allocs_and_lazy_tableRows", func(t *testing.T) {
		mdb := openDB(t)
		ctx := context.Background()
		hs := HashSlot(11)
		dev := Device{
			UID:         "user-bench-0001",
			DeviceFlag:  1,
			Token:       "token-0001-abcdef0123456789",
			DeviceLevel: 1,
		}

		// Warm up pooled batch buffers.
		for i := 0; i < 4; i++ {
			b := mdb.NewBatch()
			require.NoError(t, deviceTable.StageUpsert(b, hs, dev))
			require.NoError(t, b.Commit(ctx))
			require.NoError(t, b.Close())
		}

		// Measure pure StageUpsert allocation count on a warm pooled Batch.
		b := mdb.NewBatch()
		defer b.Close()
		allocs := testing.AllocsPerRun(50, func() {
			b.resetStagedForReuseTest()
			if err := deviceTable.StageUpsert(b, hs, dev); err != nil {
				t.Fatalf("StageUpsert: %v", err)
			}
		})
		require.Equal(t, 0.0, allocs, "warm deviceTable.StageUpsert must allocate 0 objects, got %.2f", allocs)

		// Single index-free StageUpsert commit must not populate tableRows map.
		b2 := mdb.NewBatch()
		require.NoError(t, deviceTable.StageUpsert(b2, hs, Device{
			UID:         "user-bench-0001",
			DeviceFlag:  1,
			Token:       "token-updated",
			DeviceLevel: 2,
		}))
		require.NoError(t, b2.Commit(ctx))
		require.Nil(t, b2.commitState.tableRows, "pure index-free StageUpsert batch must not allocate tableRows map")
		require.NoError(t, b2.Close())

		got, ok, err := mdb.HashSlot(hs).GetDevice(ctx, "user-bench-0001", 1)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "token-updated", got.Token)
		require.Equal(t, int64(2), got.DeviceLevel)
	})

	t.Run("same_batch_read_your_own_writes_and_oversized_slab_drop", func(t *testing.T) {
		mdb := openDB(t)
		ctx := context.Background()
		hs := HashSlot(12)

		// Failure mode A: StageUpsert followed by StageCreate on same PK in same Batch MUST fail with ErrAlreadyExists.
		bDup := mdb.NewBatch()
		require.NoError(t, deviceTable.StageUpsert(bDup, hs, Device{UID: "u-dup", DeviceFlag: 1, Token: "t1", DeviceLevel: 1}))
		require.NoError(t, deviceTable.StageCreate(bDup, hs, Device{UID: "u-dup", DeviceFlag: 1, Token: "t2", DeviceLevel: 1}))
		require.ErrorIs(t, bDup.Commit(ctx), dberrors.ErrAlreadyExists)
		require.NoError(t, bDup.Close())

		// Failure mode B: StageUpsert followed by StageUpdate on same PK in same Batch MUST see staged existence and overwrite.
		bUpd := mdb.NewBatch()
		require.NoError(t, deviceTable.StageUpsert(bUpd, hs, Device{UID: "u-upd", DeviceFlag: 2, Token: "v1", DeviceLevel: 1}))
		require.NoError(t, deviceTable.StageUpdate(bUpd, hs, Device{UID: "u-upd", DeviceFlag: 2, Token: "v2", DeviceLevel: 3}))
		require.NoError(t, bUpd.Commit(ctx))
		require.NoError(t, bUpd.Close())

		got, ok, err := mdb.HashSlot(hs).GetDevice(ctx, "u-upd", 2)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "v2", got.Token)
		require.Equal(t, int64(3), got.DeviceLevel)

		// Failure mode C: Oversized staged values (> maxPooledMetaBatchValueSlab) commit cleanly and drop oversized slab on Close.
		largeToken := string(bytes.Repeat([]byte("T"), 24<<10))
		bLarge := mdb.NewBatch()
		require.NoError(t, deviceTable.StageUpsert(bLarge, hs, Device{UID: "u-large", DeviceFlag: 9, Token: largeToken, DeviceLevel: 1}))
		require.NoError(t, bLarge.Commit(ctx))
		require.NoError(t, bLarge.Close())

		gotLarge, ok, err := mdb.HashSlot(hs).GetDevice(ctx, "u-large", 9)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, largeToken, gotLarge.Token)

		bufs := mdb.borrowBatchBufs()
		require.LessOrEqual(t, cap(bufs.staging.rawWriteSlab), maxPooledMetaBatchValueSlab)
		mdb.releaseBatchBufs(bufs)

		// Failure mode D: Unpooled &Batch{db: mdb} works for StageUpsert + rare overlays (UpsertChannel, MessageEvent).
		bUnpooled := &Batch{db: mdb}
		require.NoError(t, deviceTable.StageUpsert(bUnpooled, hs, Device{UID: "u-unpooled", DeviceFlag: 1, Token: "tu", DeviceLevel: 1}))
		require.NoError(t, bUnpooled.UpsertChannel(hs, Channel{ChannelID: "ch-unpooled", ChannelType: 2}))
		chRead, chOK, err := bUnpooled.GetChannel(ctx, hs, "ch-unpooled", 2)
		require.NoError(t, err)
		require.True(t, chOK)
		require.Equal(t, "ch-unpooled", chRead.ChannelID)
		require.NoError(t, bUnpooled.Commit(ctx))
		require.NoError(t, bUnpooled.Close())
	})

	t.Run("uncancellable_commit_skips_without_cancel_and_preserves_values", func(t *testing.T) {
		mdb := openDB(t)
		hs := HashSlot(15)

		type traceKey struct{}
		valCtx := context.WithValue(context.Background(), traceKey{}, "trace-42")
		require.Nil(t, valCtx.Done(), "context.WithValue over Background must keep Done() == nil")

		var observedVal any
		bVal := mdb.NewBatch()
		bVal.addOp(hs, func(ctx context.Context, _ *batchCommitState, _ *engine.Batch) error {
			observedVal = ctx.Value(traceKey{})
			return nil
		})
		require.NoError(t, bVal.Commit(valCtx))
		require.NoError(t, bVal.Close())
		require.Equal(t, "trace-42", observedVal)

		// Pre-canceled context must still fail before committing.
		canceledCtx, cancelNow := context.WithCancel(context.Background())
		cancelNow()
		bCanceled := mdb.NewBatch()
		require.NoError(t, deviceTable.StageUpsert(bCanceled, hs, Device{UID: "never", DeviceFlag: 1, Token: "no"}))
		require.ErrorIs(t, bCanceled.Commit(canceledCtx), context.Canceled)
		require.NoError(t, bCanceled.Close())
		_, exists, err := mdb.HashSlot(hs).GetDevice(context.Background(), "never", 1)
		require.NoError(t, err)
		require.False(t, exists)

		// Warm up commit pipeline.
		cancellableBase, baseCancel := context.WithCancel(context.Background())
		defer baseCancel()
		for i := 0; i < 5; i++ {
			b := mdb.NewBatch()
			require.NoError(t, b.SetSlotAppliedIndex(1, uint64(i+1)))
			require.NoError(t, b.Commit(context.Background()))
			require.NoError(t, b.Close())
		}

		var seq uint64 = 100
		allocsBackground := testing.AllocsPerRun(30, func() {
			seq++
			b := mdb.NewBatch()
			_ = b.SetSlotAppliedIndex(1, seq)
			if err := b.Commit(context.Background()); err != nil {
				t.Fatalf("Commit(Background): %v", err)
			}
			_ = b.Close()
		})
		allocsCancellable := testing.AllocsPerRun(30, func() {
			seq++
			b := mdb.NewBatch()
			_ = b.SetSlotAppliedIndex(1, seq)
			if err := b.Commit(cancellableBase); err != nil {
				t.Fatalf("Commit(cancellable): %v", err)
			}
			_ = b.Close()
		})
		require.Less(t, allocsBackground, allocsCancellable,
			"Commit(context.Background()) must avoid WithoutCancel allocation (bg=%.2f vs cancellable=%.2f)",
			allocsBackground, allocsCancellable)
	})
}
