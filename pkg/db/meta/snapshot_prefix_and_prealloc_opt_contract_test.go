package meta

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/stretchr/testify/require"
)

// TestExportHashSlotSnapshotWithPrefixOptContract defines all failure modes for
// prefix-reserved slot snapshot export and 25% growth headroom before
// implementation:
//  1. Negative prefixLen is rejected with ErrInvalidArgument.
//  2. prefixLen == 0 matches ExportHashSlotSnapshot byte-for-byte.
//  3. prefixLen > 0 (e.g. 17 for multiraft header) reserves leading zero bytes,
//     places the exact WKDB payload + CRC32 (computed strictly over Data[prefix:])
//     at Data[prefix:], reports Stats.Bytes == len(Data)-prefix, and imports
//     cleanly after arbitrary caller bytes are stamped into Data[:prefix].
//  4. 20% row growth between successive snapshots fits inside the preallocated
//     25% headroom without triggering slice doubling reallocations.
func TestExportHashSlotSnapshotWithPrefixOptContract(t *testing.T) {
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	hashSlots := []uint16{3, 7}
	wb := db.NewWriteBatch()
	for i := range 20 {
		ch := Channel{
			ChannelID:   fmt.Sprintf("snap-ch-%02d", i),
			ChannelType: 2,
			SendBan:     1,
		}
		require.NoError(t, wb.UpsertChannel(hashSlots[i%len(hashSlots)], ch))
	}
	require.NoError(t, wb.Commit())
	wb.Close()

	// 1. Negative prefixLen fails closed.
	_, err = db.ExportHashSlotSnapshotWithPrefix(ctx, hashSlots, -1)
	require.True(t, errors.Is(err, dberrors.ErrInvalidArgument), "negative prefixLen err = %v", err)

	// 2. prefixLen == 0 matches ExportHashSlotSnapshot identically.
	plain, err := db.ExportHashSlotSnapshot(ctx, hashSlots)
	require.NoError(t, err)
	zeroPrefix, err := db.ExportHashSlotSnapshotWithPrefix(ctx, hashSlots, 0)
	require.NoError(t, err)
	require.Equal(t, plain.HashSlots, zeroPrefix.HashSlots)
	require.Equal(t, plain.Stats, zeroPrefix.Stats)
	require.Equal(t, plain.Data, zeroPrefix.Data)

	// 3. prefixLen == 17 reserves leading zero bytes, computes CRC32 only over
	// payload bytes, and allows caller header stamping without corrupting payload.
	const prefixLen = 17
	prefixed, err := db.ExportHashSlotSnapshotWithPrefix(ctx, hashSlots, prefixLen)
	require.NoError(t, err)
	require.Equal(t, plain.HashSlots, prefixed.HashSlots)
	require.Equal(t, plain.Stats, prefixed.Stats)
	require.Equal(t, len(plain.Data)+prefixLen, len(prefixed.Data))
	require.True(t, bytes.Equal(make([]byte, prefixLen), prefixed.Data[:prefixLen]), "leading prefix must be zeroed")
	require.True(t, bytes.Equal(plain.Data, prefixed.Data[prefixLen:]), "prefixed payload must match plain export byte-for-byte")

	// Stamp arbitrary header bytes into prefix and import payload slice into a fresh DB.
	for i := range prefixLen {
		prefixed.Data[i] = byte(0xA0 + i)
	}
	dstDB, err := Open(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = dstDB.Close() }()
	require.NoError(t, dstDB.ImportHashSlotSnapshot(ctx, SlotSnapshot{
		HashSlots: prefixed.HashSlots,
		Data:      prefixed.Data[prefixLen:],
		Stats:     prefixed.Stats,
	}))
	for i := range 20 {
		hs := hashSlots[i%len(hashSlots)]
		got, err := dstDB.ForHashSlot(hs).GetChannel(ctx, fmt.Sprintf("snap-ch-%02d", i), 2)
		require.NoError(t, err)
		require.EqualValues(t, 1, got.SendBan)
	}

	// 4. Add ~20% more rows and verify next prefixed export fits inside the
	// preallocated 25% headroom without slice doubling.
	wb2 := db.NewWriteBatch()
	for i := 20; i < 24; i++ {
		ch := Channel{
			ChannelID:   fmt.Sprintf("snap-ch-%02d", i),
			ChannelType: 2,
			SendBan:     1,
		}
		require.NoError(t, wb2.UpsertChannel(hashSlots[i%len(hashSlots)], ch))
	}
	require.NoError(t, wb2.Commit())
	wb2.Close()

	expectedPrealloc := db.meta.estimateSlotSnapshotPayloadCap([]HashSlot{3, 7}) + prefixLen
	grown, err := db.ExportHashSlotSnapshotWithPrefix(ctx, hashSlots, prefixLen)
	require.NoError(t, err)
	require.LessOrEqual(t, len(grown.Data), expectedPrealloc, "20%% growth should fit inside prealloc cap")
	require.LessOrEqual(t, cap(grown.Data), expectedPrealloc+64, "20%% growth must not trigger slice doubling (len=%d cap=%d prealloc=%d)", len(grown.Data), cap(grown.Data), expectedPrealloc)
}
