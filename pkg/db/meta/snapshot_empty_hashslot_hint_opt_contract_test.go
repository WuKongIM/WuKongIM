package meta

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSnapshotEmptyHashSlotHintOptContract defines all failure modes for
// distinguishing observed-empty hash slots from unobserved cold hash slots in
// MetaDB.slotSnapshotSizeHints before implementation:
//  1. A physical Slot owning 22 hash slots where some hash slots are empty (0
//     rows) and others are populated MUST record observed-empty hints (nonzero
//     encoded value) on the first export so subsequent exports do NOT stay
//     permanently in hasColdHints=true mode.
//  2. Re-exporting that warm Slot via ExportWithPrefixInto into a caller buffer
//     sized slightly above actual snapshot bytes MUST reuse the exact backing
//     array without triggering refinedColdCap slice growth/discard.
//  3. Truly cold hints (Store(0)) still produce byte-for-byte identical
//     snapshots and populate observed hints cleanly.
func TestSnapshotEmptyHashSlotHintOptContract(t *testing.T) {
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	hashSlots := make([]uint16, 22)
	for i := range hashSlots {
		hashSlots[i] = uint16(i)
	}

	// Leave hash slots 0 and 21 empty; populate hash slots 1..20 with ~4 KB each,
	// with slot 1 heavier so old refinedColdCap would overestimate >1.5x if cold.
	wb := db.NewWriteBatch()
	for hs := uint16(1); hs <= 20; hs++ {
		rows := 30
		if hs == 1 {
			rows = 80
		}
		for i := range rows {
			require.NoError(t, wb.UpsertChannel(hs, Channel{
				ChannelID:   fmt.Sprintf("empty-hint-hs%02d-chan-%04d-padding-payload", hs, i),
				ChannelType: 2,
				SendBan:     int64(i % 2),
			}))
		}
	}
	require.NoError(t, wb.Commit())
	wb.Close()

	const prefixLen = 17
	// First export observes all 22 hash slots (including empty slots 0 and 21).
	first, err := db.ExportHashSlotSnapshotWithPrefix(ctx, hashSlots, prefixLen)
	require.NoError(t, err)

	// Observed-empty hash slots MUST store a non-zero encoded hint so they are
	// not indistinguishable from unobserved cold slots (0).
	require.Greater(t, db.meta.slotSnapshotSizeHints[0].Load(), int64(0), "observed-empty hash slot 0 must not stay 0 (cold)")
	require.Greater(t, db.meta.slotSnapshotSizeHints[21].Load(), int64(0), "observed-empty hash slot 21 must not stay 0 (cold)")

	pinned, err := db.PinHashSlotSnapshot(ctx, hashSlots)
	require.NoError(t, err)
	defer func() { _ = pinned.Close() }()

	// Caller buffer sized slightly above actual snapshot bytes (well below what
	// refinedColdCap would project from heavy slot 1: ~80 rows * 21 * 1.5).
	dst := make([]byte, 0, len(first.Data)+512)
	fullDst := dst[:cap(dst)]
	second, err := pinned.ExportWithPrefixInto(ctx, prefixLen, dst[:0])
	require.NoError(t, err)
	require.Equal(t, first.Stats, second.Stats)
	require.True(t, bytes.Equal(first.Data, second.Data))
	require.Same(t, &fullDst[0], &second.Data[0], "warm slot with empty hash slots must reuse dst without refinedColdCap reallocation")

	// Resetting all hints to 0 simulates a genuinely cold Slot and must still
	// produce an identical snapshot and re-populate observed hints.
	for _, hs := range hashSlots {
		db.meta.slotSnapshotSizeHints[hs].Store(0)
	}
	cold, err := pinned.ExportWithPrefixInto(ctx, prefixLen, nil)
	require.NoError(t, err)
	require.True(t, bytes.Equal(first.Data, cold.Data))
	require.Greater(t, db.meta.slotSnapshotSizeHints[0].Load(), int64(0))
}
