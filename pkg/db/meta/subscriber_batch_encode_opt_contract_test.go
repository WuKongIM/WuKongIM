package meta

import (
	"context"
	"fmt"
	"math"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/rowcodec"
	"github.com/stretchr/testify/require"
)

// TestHotspot14SubscriberEncodeBatchAndRuntimeDecodeOptContract locks in three
// pkg/db/meta allocation eliminations before implementation:
//  1. encodeSubscriberValueInto encodes incarnation > 1 with 0 allocs/op when
//     dst has sufficient capacity and stays byte-identical to rowcodec.Writer.
//  2. WriteBatch subscriber staging skips subscriberRows overlay allocation
//     whenever no later op in the same batch reads subscriberRows for that
//     same (hashSlot, channelID, channelType) — including production Raft
//     ApplyBatch patterns with trailing SetSlotAppliedIndex or disjoint
//     channels — while preserving exact same-channel overlay visibility.
//  3. decodeChannelRuntimeMetaValue packs Replicas and ISR into a single
//     backing slice (<= 1 alloc/op when WriteFenceToken is empty) with
//     full-slice capacity isolation so append(meta.Replicas, ...) cannot
//     overwrite meta.ISR.
func TestHotspot14SubscriberEncodeBatchAndRuntimeDecodeOptContract(t *testing.T) {
	t.Run("encode_subscriber_value_into_zero_alloc_and_parity", func(t *testing.T) {
		key := appendSubscriberRowKey(nil, 7, "grp-inc", 2, "u-1", subscriberPrimaryFamilyID)
		incarnations := []uint64{0, 1, 2, 3, 127, 128, 16384, 1 << 32, math.MaxUint64}
		dst := make([]byte, 32)
		for _, inc := range incarnations {
			got, err := encodeSubscriberValueInto(dst[:0], key, inc)
			require.NoError(t, err)

			if inc <= 1 {
				require.Nil(t, got)
				continue
			}

			// Reference encoding via rowcodec.Writer.
			var w rowcodec.Writer
			require.NoError(t, w.Uint64(subscriberColumnIncarnation, inc))
			want := rowcodec.Wrap(key, 1, rowcodec.CodecColumns, rowcodec.FlagChecksum, w.Bytes())
			require.Equal(t, want, got, "incarnation=%d", inc)
			require.NoError(t, validateSubscriberValue(key, got))
			decoded, err := decodeSubscriberValue(key, subscriberPrimaryKey("grp-inc", 2, "u-1"), got)
			require.NoError(t, err)
			require.Equal(t, inc, decoded.Incarnation)
		}

		// Zero allocations when caller supplies sufficient dst capacity.
		allocs := testing.AllocsPerRun(200, func() {
			out, err := encodeSubscriberValueInto(dst[:0], key, 424242)
			if err != nil || len(out) == 0 {
				t.Fatalf("unexpected encode result: len=%d err=%v", len(out), err)
			}
		})
		require.Equal(t, 0.0, allocs, "encodeSubscriberValueInto must not escape colBuf to heap")
	})

	t.Run("writebatch_skips_subscriber_overlay_for_raft_trailing_ops_and_disjoint_channels", func(t *testing.T) {
		ctx := context.Background()
		db, err := Open(t.TempDir())
		require.NoError(t, err)
		defer db.Close()

		const hs uint16 = 9
		uids := make([]string, 32)
		for i := range uids {
			uids[i] = fmt.Sprintf("u-%03d", i)
		}

		// 1. Production Raft ApplyBatch shape: AddSubscribers followed by SetSlotAppliedIndex.
		wb1 := db.NewWriteBatch()
		res1, err := wb1.AddSubscribersCounted(hs, "grp-raft-single", 2, uids, 1)
		require.NoError(t, err)
		require.NoError(t, wb1.SetSlotAppliedIndex(uint64(hs), 100))
		require.NoError(t, wb1.Commit())
		require.Nil(t, wb1.batch.commitState.subscriberRows, "AddSubscribers + SetSlotAppliedIndex must not allocate subscriberRows overlay")
		require.NoError(t, wb1.Close())
		require.Equal(t, 32, res1.ChangedCount)

		// 2. Multi-channel Raft ApplyBatch shape: disjoint channels + SetSlotAppliedIndex.
		wb2 := db.NewWriteBatch()
		resA, err := wb2.AddSubscribersCounted(hs, "grp-disjoint-a", 2, uids[:16], 1)
		require.NoError(t, err)
		resB, err := wb2.AddSubscribersCounted(hs, "grp-disjoint-b", 2, uids[16:], 1)
		require.NoError(t, err)
		require.NoError(t, wb2.SetSlotAppliedIndex(uint64(hs), 101))
		require.NoError(t, wb2.Commit())
		require.Nil(t, wb2.batch.commitState.subscriberRows, "disjoint-channel AddSubscribers batch must not allocate subscriberRows overlay")
		require.NoError(t, wb2.Close())
		require.Equal(t, 16, resA.ChangedCount)
		require.Equal(t, 16, resB.ChangedCount)

		// 3. Same-channel multi-op batch with trailing SetSlotAppliedIndex MUST
		// still preserve exact intra-batch overlay visibility.
		wb3 := db.NewWriteBatch()
		add1, err := wb3.AddSubscribersCounted(hs, "grp-same", 2, []string{"u1", "u2", "u3"}, 1)
		require.NoError(t, err)
		add2, err := wb3.AddSubscribersCounted(hs, "grp-same", 2, []string{"u2", "u4"}, 2)
		require.NoError(t, err)
		rem, err := wb3.RemoveSubscribersCounted(hs, "grp-same", 2, []string{"u1", "u4", "u-missing"}, 3)
		require.NoError(t, err)
		require.NoError(t, wb3.SetSlotAppliedIndex(uint64(hs), 102))
		require.NoError(t, wb3.Commit())
		require.NoError(t, wb3.Close())
		require.Equal(t, 3, add1.ChangedCount)
		require.Equal(t, 1, add2.ChangedCount)
		require.Equal(t, 2, rem.ChangedCount)

		shard := db.ForHashSlot(hs)
		ch, err := shard.GetChannel(ctx, "grp-same", 2)
		require.NoError(t, err)
		require.Equal(t, uint64(2), ch.SubscriberCount)

		// 4. Add -> DeleteChannel -> Add on same channel + trailing SetSlotAppliedIndex.
		wb4 := db.NewWriteBatch()
		_, err = wb4.AddSubscribersCounted(hs, "grp-del-readd", 2, []string{"a", "b"}, 1)
		require.NoError(t, err)
		require.NoError(t, wb4.DeleteChannel(hs, "grp-del-readd", 2))
		reAdd, err := wb4.AddSubscribersCounted(hs, "grp-del-readd", 2, []string{"a"}, 2)
		require.NoError(t, err)
		require.NoError(t, wb4.SetSlotAppliedIndex(uint64(hs), 103))
		require.NoError(t, wb4.Commit())
		require.NoError(t, wb4.Close())
		require.Equal(t, 1, reAdd.ChangedCount)
	})

	t.Run("decode_runtime_meta_packs_replicas_and_isr_into_single_alloc", func(t *testing.T) {
		key := encodeChannelRuntimeMetaRowKey(3, "ch-pack", 2, channelRuntimeMetaPrimaryFamilyID)
		want := ChannelRuntimeMeta{
			ChannelEpoch: 3,
			LeaderEpoch:  4,
			Leader:       1,
			MinISR:       2,
			Replicas:     []uint64{1, 2, 3},
			ISR:          []uint64{1, 2, 3},
		}
		raw := encodeChannelRuntimeMetaValue(key, want)

		got, err := decodeChannelRuntimeMetaValue(key, raw)
		require.NoError(t, err)
		require.Equal(t, []uint64{1, 2, 3}, got.Replicas)
		require.Equal(t, []uint64{1, 2, 3}, got.ISR)

		// Appending to Replicas MUST NOT mutate ISR (full-slice capacity isolation).
		extended := append(got.Replicas, 99)
		require.Equal(t, []uint64{1, 2, 3, 99}, extended)
		require.Equal(t, []uint64{1, 2, 3}, got.ISR)

		// Single backing allocation when WriteFenceToken is empty.
		allocs := testing.AllocsPerRun(200, func() {
			m, decErr := decodeChannelRuntimeMetaValue(key, raw)
			if decErr != nil || len(m.Replicas) != 3 || len(m.ISR) != 3 {
				t.Fatalf("unexpected decode result: %+v err=%v", m, decErr)
			}
		})
		require.LessOrEqual(t, allocs, 1.0, "decodeChannelRuntimeMetaValue must pack Replicas+ISR into <= 1 alloc")

		// Corrupt Replicas payload still returns ErrCorruptValue.
		var w rowcodec.Writer
		require.NoError(t, w.RawBytes(runtimeMetaColumnReplicas, []byte{0x02, 0x01})) // claims 2 uint64s, only 1 byte
		corrupt := rowcodec.Wrap(key, runtimeMetaValueVersion, rowcodec.CodecColumns, rowcodec.FlagChecksum, w.Bytes())
		_, err = decodeChannelRuntimeMetaValue(key, corrupt)
		require.ErrorIs(t, err, dberrors.ErrCorruptValue)
	})
}
