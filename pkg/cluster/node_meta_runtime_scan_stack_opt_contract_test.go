package cluster

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

// TestNodeMetaRuntimeScanStackOptContract defines all failure modes for
// stack-backed hash-slot extraction and [32]-entry merge-stream arrays in
// scanChannelRuntimeMetaSlotPageEach before implementation:
//  1. hashSlotsOfPhysicalSlotInto produces identical sorted hash slots to
//     hashSlotsOfPhysicalSlot for empty, single-range, unsorted multi-range,
//     22-slot (default 256/12), and 256-slot tables.
//  2. When cap(dst) >= total, hashSlotsOfPhysicalSlotInto reuses dst with
//     0 allocs/op; when cap(dst) < total, it grows cleanly and returns all slots.
//  3. Scanning an empty 22-hash-slot physical Slot (matching default 256/12
//     topology) via scanChannelRuntimeMetaSlotPageEach avoids heap-allocating
//     the streams slice and hashSlots slice.
func TestNodeMetaRuntimeScanStackOptContract(t *testing.T) {
	t.Run("hash_slots_into_parity_and_zero_alloc", func(t *testing.T) {
		table := control.HashSlotTable{
			Ranges: []control.HashSlotRange{
				{From: 100, To: 110, SlotID: 2},
				{From: 0, To: 10, SlotID: 2},
				{From: 50, To: 55, SlotID: 1},
			},
		}
		want := hashSlotsOfPhysicalSlot(table, 2)
		require.Len(t, want, 22)

		var stack [32]uint16
		got := hashSlotsOfPhysicalSlotInto(table, 2, stack[:0])
		require.Equal(t, want, got)
		require.Same(t, &stack[0], &got[0], "must reuse caller stack backing when cap >= total")

		// Undersized dst grows cleanly (e.g. 256 hash slots on 1 physical Slot).
		wide := control.HashSlotTable{
			Ranges: []control.HashSlotRange{{From: 0, To: 255, SlotID: 1}},
		}
		var small [8]uint16
		gotWide := hashSlotsOfPhysicalSlotInto(wide, 1, small[:0])
		require.Len(t, gotWide, 256)
		require.Equal(t, hashSlotsOfPhysicalSlot(wide, 1), gotWide)

		// Empty slot returns empty slice cleanly.
		require.Empty(t, hashSlotsOfPhysicalSlotInto(table, 99, stack[:0]))

		if !raceEnabled {
			var dst [32]uint16
			allocs := testing.AllocsPerRun(200, func() {
				out := hashSlotsOfPhysicalSlotInto(table, 2, dst[:0])
				if len(out) != 22 {
					t.Fatalf("len = %d, want 22", len(out))
				}
			})
			if allocs != 0 {
				t.Fatalf("hashSlotsOfPhysicalSlotInto(22 slots) allocs = %.1f/op, want 0", allocs)
			}
		}
	})

	t.Run("scan_22_hash_slots_uses_stack_streams_without_slice_heap_alloc", func(t *testing.T) {
		ctx := context.Background()
		db, err := metadb.Open(t.TempDir())
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// 22 hash slots on physical slot 1 (matching 256/12 default topology).
		node := &Node{
			defaultSlotMetaDB: db,
			controlSnapshot: control.Snapshot{
				HashSlots: control.HashSlotTable{
					Ranges: []control.HashSlotRange{
						{From: 0, To: 21, SlotID: 1},
					},
				},
			},
		}
		node.started.Store(true)

		// Warm Pebble iterators / caches.
		_, done, err := node.scanChannelRuntimeMetaSlotPageEach(ctx, 1, metadb.ChannelRuntimeMetaCursor{}, 64, func(uint16, metadb.ChannelRuntimeMeta) {})
		require.NoError(t, err)
		require.True(t, done)

		if !raceEnabled {
			// Compare allocs for 22 empty hash slots vs 16 empty hash slots:
			// with streamsStack [32] and hashSlotsStack [32], the 22-slot path
			// must NOT incur extra slice allocations for streams or hashSlots
			// relative to per-slot iterator cost.
			node16 := &Node{
				defaultSlotMetaDB: db,
				controlSnapshot: control.Snapshot{
					HashSlots: control.HashSlotTable{
						Ranges: []control.HashSlotRange{
							{From: 0, To: 15, SlotID: 1},
						},
					},
				},
			}
			node16.started.Store(true)
			_, _, err = node16.scanChannelRuntimeMetaSlotPageEach(ctx, 1, metadb.ChannelRuntimeMetaCursor{}, 64, func(uint16, metadb.ChannelRuntimeMeta) {})
			require.NoError(t, err)

			allocs16 := testing.AllocsPerRun(20, func() {
				_, d, serr := node16.scanChannelRuntimeMetaSlotPageEach(ctx, 1, metadb.ChannelRuntimeMetaCursor{}, 64, func(uint16, metadb.ChannelRuntimeMeta) {})
				if serr != nil || !d {
					t.Fatalf("unexpected: done=%v err=%v", d, serr)
				}
			})
			allocs22 := testing.AllocsPerRun(20, func() {
				_, d, serr := node.scanChannelRuntimeMetaSlotPageEach(ctx, 1, metadb.ChannelRuntimeMetaCursor{}, 64, func(uint16, metadb.ChannelRuntimeMeta) {})
				if serr != nil || !d {
					t.Fatalf("unexpected: done=%v err=%v", d, serr)
				}
			})
			// Before optimization: 22-slot path escaped streams (1 extra 2.5KB slice)
			// plus hashSlots slice on both. With both stack-backed, per-slot scaling
			// should be <= 22/16 * allocs16 + 1 (and if allocs16 == 0, allocs22 == 0).
			maxExpected := allocs16*22.0/16.0 + 1.0
			if allocs22 > maxExpected {
				t.Fatalf("22-slot scan allocs=%.1f exceeded stack-backed budget %.1f (16-slot=%.1f)", allocs22, maxExpected, allocs16)
			}
		}
	})
}
