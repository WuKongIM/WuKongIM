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

// TestPinnedHashSlotSnapshotExportWithPrefixIntoOptContract defines all failure
// modes for caller-buffer reuse in PinnedHashSlotSnapshot.ExportWithPrefixInto
// and MetaDB.ExportHashSlotSnapshotWithPrefixInto before implementation:
//  1. Negative prefixLen fails closed with ErrInvalidArgument; nil/closed
//     PinnedHashSlotSnapshot fails closed with ErrClosed.
//  2. Output payload, leading prefix zeroing (even when dst[:prefixLen] holds
//     dirty non-zero bytes), CRC32, HashSlots, and Stats match ExportWithPrefix
//     byte-for-byte for nil, undersized, and pre-sized dst buffers.
//  3. When cap(dst) is sufficient, ExportWithPrefixInto reuses dst's backing
//     array directly (&got.Data[0] == &dst[:cap(dst)][0]) and avoids allocating
//     a fresh snapshot payload slice across repeated exports.
func TestPinnedHashSlotSnapshotExportWithPrefixIntoOptContract(t *testing.T) {
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	hashSlots := []uint16{2, 9, 17}

	wb := db.NewWriteBatch()
	for i := range 24 {
		require.NoError(t, wb.UpsertChannel(hashSlots[i%len(hashSlots)], Channel{
			ChannelID:   fmt.Sprintf("reuse-chan-%03d", i),
			ChannelType: 2,
			SendBan:     int64(i % 2),
		}))
	}
	require.NoError(t, wb.Commit())
	wb.Close()

	const prefixLen = 17
	baseline, err := db.ExportHashSlotSnapshotWithPrefix(ctx, hashSlots, prefixLen)
	require.NoError(t, err)
	require.Greater(t, len(baseline.Data), prefixLen)

	pinned, err := db.PinHashSlotSnapshot(ctx, hashSlots)
	require.NoError(t, err)
	defer func() { _ = pinned.Close() }()

	// 1. Negative prefixLen rejected on both MetaDB and PinnedHashSlotSnapshot.
	_, err = pinned.ExportWithPrefixInto(ctx, -1, nil)
	require.True(t, errors.Is(err, dberrors.ErrInvalidArgument), "pinned negative prefixLen err = %v", err)
	_, err = db.ExportHashSlotSnapshotWithPrefixInto(ctx, hashSlots, -1, nil)
	require.True(t, errors.Is(err, dberrors.ErrInvalidArgument), "db negative prefixLen err = %v", err)

	// 2a. nil dst and undersized dst produce byte-for-byte identical snapshot.
	gotNil, err := pinned.ExportWithPrefixInto(ctx, prefixLen, nil)
	require.NoError(t, err)
	require.Equal(t, baseline.HashSlots, gotNil.HashSlots)
	require.Equal(t, baseline.Stats, gotNil.Stats)
	require.True(t, bytes.Equal(baseline.Data, gotNil.Data))

	tiny := make([]byte, 8)
	gotTiny, err := db.ExportHashSlotSnapshotWithPrefixInto(ctx, hashSlots, prefixLen, tiny)
	require.NoError(t, err)
	require.Equal(t, baseline.Stats, gotTiny.Stats)
	require.True(t, bytes.Equal(baseline.Data, gotTiny.Data))

	// 2b. Pre-sized dst with dirty non-zero bytes MUST be reused in place and
	// MUST zero Data[:prefixLen] cleanly.
	dst := make([]byte, 0, len(baseline.Data)+4096)
	fullDst := dst[:cap(dst)]
	for i := range fullDst {
		fullDst[i] = 0xA5
	}
	gotReused, err := pinned.ExportWithPrefixInto(ctx, prefixLen, dst[:0])
	require.NoError(t, err)
	require.Equal(t, baseline.Stats, gotReused.Stats)
	require.True(t, bytes.Equal(baseline.Data, gotReused.Data), "reused buffer output must match baseline byte-for-byte including zeroed prefix")
	require.Same(t, &fullDst[0], &gotReused.Data[0], "ExportWithPrefixInto must reuse caller-supplied dst backing array")

	gotDBReused, err := db.ExportHashSlotSnapshotWithPrefixInto(ctx, hashSlots, prefixLen, gotReused.Data[:0])
	require.NoError(t, err)
	require.True(t, bytes.Equal(baseline.Data, gotDBReused.Data))
	require.Same(t, &fullDst[0], &gotDBReused.Data[0], "MetaDB.ExportHashSlotSnapshotWithPrefixInto must reuse dst backing array")

	// 2c. A warm caller buffer above actual size + 64 but below the +25% fresh
	// headroom pad MUST still be reused in place without discarding.
	tightDst := make([]byte, 0, len(baseline.Data)+128)
	tightFull := tightDst[:cap(tightDst)]
	gotTight, err := pinned.ExportWithPrefixInto(ctx, prefixLen, tightDst[:0])
	require.NoError(t, err)
	require.True(t, bytes.Equal(baseline.Data, gotTight.Data))
	require.Same(t, &tightFull[0], &gotTight.Data[0], "warm dst below +25%% fresh headroom pad must still be reused")

	// 3. Repeated exports into dst avoid reallocating the multi-KB payload buffer.
	if !raceEnabled {
		// Warm size hints.
		_, err = pinned.ExportWithPrefixInto(ctx, prefixLen, dst[:0])
		require.NoError(t, err)

		var reusedBuf = dst[:0]
		reusedAllocs := testing.AllocsPerRun(20, func() {
			s, serr := pinned.ExportWithPrefixInto(ctx, prefixLen, reusedBuf)
			if serr != nil {
				t.Fatalf("ExportWithPrefixInto: %v", serr)
			}
			if &s.Data[0] != &fullDst[0] {
				t.Fatalf("backing array changed on repeated ExportWithPrefixInto")
			}
			reusedBuf = s.Data[:0]
		})
		freshAllocs := testing.AllocsPerRun(20, func() {
			if _, serr := pinned.ExportWithPrefix(ctx, prefixLen); serr != nil {
				t.Fatalf("ExportWithPrefix: %v", serr)
			}
		})
		if reusedAllocs >= freshAllocs {
			t.Fatalf("ExportWithPrefixInto allocs=%.1f must be strictly less than fresh ExportWithPrefix allocs=%.1f", reusedAllocs, freshAllocs)
		}
	}

	// 4. Closed handle fails closed.
	require.NoError(t, pinned.Close())
	_, err = pinned.ExportWithPrefixInto(ctx, prefixLen, dst[:0])
	require.True(t, errors.Is(err, dberrors.ErrClosed), "ExportWithPrefixInto after Close err = %v", err)
}
