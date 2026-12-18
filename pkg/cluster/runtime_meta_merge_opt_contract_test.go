package cluster

import (
	"context"
	"fmt"
	"sort"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

// TestRuntimeMetaSlotMergeOptContract defines all failure modes for replacing
// limit=1 container/heap merging in scanChannelRuntimeMetaSlotPage with a
// typed min-heap and adaptive chunked ListChannelRuntimeMetaPageInto prefetch:
//  1. Exact lexicographical (len-first, then ID, then ChannelType) merge order
//     across 16 hash slots including empty slots, skewed slots, and pagination.
//  2. Exact cursor and done=true/false semantics for limit=1, limit=7, limit=64.
//  3. Canceled context fails closed without partial corruption.
//  4. Scanning a 64-row page across 16 hash slots reduces allocations sharply vs
//     the old limit=1 + container/heap boxing path (which allocated ~600+ allocs/page).
func TestRuntimeMetaSlotMergeOptContract(t *testing.T) {
	ctx := context.Background()
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// Populate 16 hash slots owned by physical slot 1:
	// - slots 0, 15 empty
	// - slot 3 heavy (40 channels)
	// - slots 1..14 mixed (5..8 channels each), total ~120 channels with long IDs.
	var expected []metadb.ChannelRuntimeMeta
	wb := db.NewWriteBatch()
	for hs := uint16(0); hs < 16; hs++ {
		if hs == 0 || hs == 15 {
			continue
		}
		count := 6
		if hs == 3 {
			count = 40
		}
		for i := 0; i < count; i++ {
			id := fmt.Sprintf("cl-u-%04d-slot%02d@cl-u-%04d-peer%02d", i*17+int(hs), hs, i+500, hs)
			m := metadb.ChannelRuntimeMeta{
				ChannelID:       id,
				ChannelType:     1,
				ChannelEpoch:    1,
				LeaderEpoch:     1,
				RouteGeneration: 1,
				Replicas:        []uint64{1, 2, 3},
				ISR:             []uint64{1, 2, 3},
				Leader:          1,
				MinISR:          2,
				Status:          1,
			}
			require.NoError(t, wb.UpsertChannelRuntimeMeta(hs, m))
			expected = append(expected, m)
		}
	}
	require.NoError(t, wb.Commit())
	sort.Slice(expected, func(i, j int) bool {
		return channelRuntimeMetaLess(expected[i], expected[j])
	})

	node := &Node{
		defaultSlotMetaDB: db,
		controlSnapshot: control.Snapshot{
			HashSlots: control.HashSlotTable{
				Ranges: []control.HashSlotRange{
					{From: 0, To: 15, SlotID: 1},
				},
			},
		},
	}
	node.started.Store(true)

	// Failure mode 1 & 2: Exact order, cursor, and done parity across limit=1, 7, 64, 500.
	for _, pageLimit := range []int{1, 7, 64, 500} {
		var collected []metadb.ChannelRuntimeMeta
		var cur metadb.ChannelRuntimeMetaCursor
		for {
			page, next, done, perr := node.ListRepairScannerRuntimeMetaPage(ctx, 1, cur, pageLimit)
			require.NoError(t, perr)
			for _, item := range page {
				collected = append(collected, item.Meta)
			}
			cur = next
			if done {
				break
			}
		}
		require.Len(t, collected, len(expected), "pageLimit=%d", pageLimit)
		for i := range expected {
			require.Equal(t, expected[i].ChannelID, collected[i].ChannelID, "pageLimit=%d idx=%d", pageLimit, i)
			require.Equal(t, expected[i].ChannelType, collected[i].ChannelType, "pageLimit=%d idx=%d", pageLimit, i)
		}
	}

	// Failure mode 3: Canceled context fails closed.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, _, _, err = node.ListRepairScannerRuntimeMetaPage(canceledCtx, 1, metadb.ChannelRuntimeMetaCursor{}, 16)
	require.ErrorIs(t, err, context.Canceled)

	// Failure mode 4: Allocation budget for 64-row merge page across 16 hash slots.
	// Old limit=1 + container/heap path did ~80+ Pebble scans and ~700+ allocs/page.
	if !raceEnabled {
		// Warm iterator/scratch pools.
		_, _, _, err = node.ListRepairScannerRuntimeMetaPage(ctx, 1, metadb.ChannelRuntimeMetaCursor{}, 64)
		require.NoError(t, err)
		allocs := testing.AllocsPerRun(20, func() {
			page, _, done, serr := node.ListRepairScannerRuntimeMetaPage(ctx, 1, metadb.ChannelRuntimeMetaCursor{}, 64)
			if serr != nil || done || len(page) != 64 {
				t.Fatalf("unexpected page: len=%d done=%v err=%v", len(page), done, serr)
			}
		})
		// Each decoded ChannelRuntimeMeta allocates ~2-3 objects (ChannelID string + Replicas/ISR slab),
		// so 64 rows + stream buffers + 16 slot seeds should stay well under 360 allocs/page
		// (vs ~700+ allocs/page before optimization).
		if allocs > 360 {
			t.Fatalf("ListRepairScannerRuntimeMetaPage(limit=64, 16 slots) allocs = %.1f/op, want <= 360", allocs)
		}
	}
}
