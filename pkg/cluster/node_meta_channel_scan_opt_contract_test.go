package cluster

import (
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	"github.com/stretchr/testify/require"
)

// TestHashSlotsOfPhysicalSlotOptContract verifies failure modes for pre-sized
// hashSlotsOfPhysicalSlot:
//  1. Empty table or unmatched slotID returns empty non-nil slice.
//  2. Out-of-order ranges for a physical slot return exact ascending hash slots.
//  3. Single-slot range and reversed/invalid (From > To) ranges never panic.
//  4. Standard 64-slot physical range allocates at most 1 slice.
func TestHashSlotsOfPhysicalSlotOptContract(t *testing.T) {
	empty := hashSlotsOfPhysicalSlot(control.HashSlotTable{}, 7)
	require.Empty(t, empty)

	table := control.HashSlotTable{
		Ranges: []control.HashSlotRange{
			{From: 10, To: 12, SlotID: 2},
			{From: 5, To: 5, SlotID: 2},
			{From: 0, To: 4, SlotID: 1},
			{From: 20, To: 18, SlotID: 2}, // malformed From > To must not panic
			{From: 6, To: 8, SlotID: 2},
		},
	}
	require.Equal(t, []uint16{5, 6, 7, 8, 10, 11, 12}, hashSlotsOfPhysicalSlot(table, 2))
	require.Equal(t, []uint16{0, 1, 2, 3, 4}, hashSlotsOfPhysicalSlot(table, 1))

	wideTable := control.HashSlotTable{
		Ranges: []control.HashSlotRange{
			{From: 0, To: 63, SlotID: 1},
			{From: 64, To: 127, SlotID: 2},
		},
	}
	allocs := testing.AllocsPerRun(500, func() {
		got := hashSlotsOfPhysicalSlot(wideTable, 1)
		if len(got) != 64 {
			t.Fatalf("len=%d", len(got))
		}
	})
	require.LessOrEqual(t, allocs, 1.0, "pre-sized hashSlotsOfPhysicalSlot must allocate at most 1 slice")
}
