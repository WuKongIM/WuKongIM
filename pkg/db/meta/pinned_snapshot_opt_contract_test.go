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

// TestPinnedHashSlotSnapshotOptContract defines all failure modes for
// point-in-time pinned hash-slot snapshot export before implementation:
//  1. PinHashSlotSnapshot captures an immutable point-in-time view without
//     holding hash-slot write locks: subsequent writes to the same hash slots
//     succeed immediately while pinned and never leak into ExportWithPrefix.
//  2. Negative prefixLen is rejected with ErrInvalidArgument.
//  3. ExportWithPrefix produces byte-for-byte identical WKDB payload + CRC32
//     and Stats to ExportHashSlotSnapshotWithPrefix, with leading zero prefix.
//  4. Close is idempotent, and ExportWithPrefix after Close fails closed with
//     ErrClosed.
func TestPinnedHashSlotSnapshotOptContract(t *testing.T) {
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	hashSlots := []uint16{3, 7}

	// Seed initial rows before pinning.
	wb := db.NewWriteBatch()
	for i := range 10 {
		require.NoError(t, wb.UpsertChannel(hashSlots[i%len(hashSlots)], Channel{
			ChannelID:   fmt.Sprintf("pinned-init-%02d", i),
			ChannelType: 2,
			SendBan:     1,
		}))
	}
	require.NoError(t, wb.Commit())
	wb.Close()

	baseline, err := db.ExportHashSlotSnapshotWithPrefix(ctx, hashSlots, 17)
	require.NoError(t, err)

	pinned, err := db.PinHashSlotSnapshot(ctx, hashSlots)
	require.NoError(t, err)
	defer func() { _ = pinned.Close() }()

	// 1. Concurrent write to the SAME hash slots succeeds immediately without
	// blocking on hash-slot locks, and must NOT leak into pinned export.
	wbAfter := db.NewWriteBatch()
	require.NoError(t, wbAfter.UpsertChannel(hashSlots[0], Channel{
		ChannelID:   "post-pin-channel",
		ChannelType: 2,
		SendBan:     0,
	}))
	require.NoError(t, wbAfter.UpsertChannel(hashSlots[1], Channel{
		ChannelID:   "pinned-init-01",
		ChannelType: 2,
		SendBan:     0, // Mutated after pin.
	}))
	require.NoError(t, wbAfter.Commit())
	wbAfter.Close()

	// 2. Negative prefixLen fails closed.
	_, err = pinned.ExportWithPrefix(ctx, -1)
	require.True(t, errors.Is(err, dberrors.ErrInvalidArgument), "negative prefixLen err = %v", err)

	// 3. ExportWithPrefix matches pre-mutation baseline byte-for-byte.
	got, err := pinned.ExportWithPrefix(ctx, 17)
	require.NoError(t, err)
	require.Equal(t, baseline.HashSlots, got.HashSlots)
	require.Equal(t, baseline.Stats, got.Stats)
	require.True(t, bytes.Equal(baseline.Data, got.Data), "pinned export leaked post-pin mutations or differed from baseline")

	// Import into fresh DB and verify post-pin row is absent and initial value preserved.
	dst, err := Open(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = dst.Close() }()
	require.NoError(t, dst.ImportHashSlotSnapshot(ctx, SlotSnapshot{
		HashSlots: got.HashSlots,
		Data:      got.Data[17:],
		Stats:     got.Stats,
	}))
	_, err = dst.ForHashSlot(hashSlots[0]).GetChannel(ctx, "post-pin-channel", 2)
	require.True(t, errors.Is(err, ErrNotFound), "post-pin row must not appear in pinned snapshot, err=%v", err)
	ch1, err := dst.ForHashSlot(hashSlots[1]).GetChannel(ctx, "pinned-init-01", 2)
	require.NoError(t, err)
	require.EqualValues(t, 1, ch1.SendBan, "pinned snapshot must preserve pre-pin SendBan=1")

	// 4. Close is idempotent and subsequent ExportWithPrefix fails closed.
	require.NoError(t, pinned.Close())
	require.NoError(t, pinned.Close())
	_, err = pinned.ExportWithPrefix(ctx, 0)
	require.True(t, errors.Is(err, dberrors.ErrClosed), "ExportWithPrefix after Close err = %v, want ErrClosed", err)
}
