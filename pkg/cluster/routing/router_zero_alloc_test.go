package routing

import (
	"testing"
)

func TestUpdateSlotLeadersUnchangedIsZeroAllocAndChangedPreservesOldTable(t *testing.T) {
	router := NewRouter()
	if err := router.UpdateControlSnapshot(testSnapshot()); err != nil {
		t.Fatalf("UpdateControlSnapshot: %v", err)
	}
	status := []SlotStatus{
		{SlotID: 1, Leader: 1, LeaderTerm: 5},
		{SlotID: 2, Leader: 2, LeaderTerm: 7},
	}
	router.UpdateSlotLeaders(status)
	before := router.Table()

	allocs := testing.AllocsPerRun(100, func() {
		router.UpdateSlotLeaders(status)
	})
	if allocs != 0 {
		t.Fatalf("unchanged UpdateSlotLeaders allocated %.1f objects, want 0", allocs)
	}
	if router.Table() != before {
		t.Fatalf("unchanged UpdateSlotLeaders replaced *Table pointer")
	}

	// Older term must also be ignored with zero allocations.
	stale := []SlotStatus{{SlotID: 1, Leader: 3, LeaderTerm: 4}}
	if staleAllocs := testing.AllocsPerRun(50, func() {
		router.UpdateSlotLeaders(stale)
	}); staleAllocs != 0 {
		t.Fatalf("stale UpdateSlotLeaders allocated %.1f objects, want 0", staleAllocs)
	}
	if router.Table().SlotLeaders[1] != 1 {
		t.Fatalf("stale leader overwrote slot 1: got %d, want 1", router.Table().SlotLeaders[1])
	}

	// Newer term must publish a new table while preserving the old snapshot.
	router.UpdateSlotLeaders([]SlotStatus{{SlotID: 1, Leader: 3, LeaderTerm: 6}})
	after := router.Table()
	if after == before {
		t.Fatalf("changed UpdateSlotLeaders did not publish a new *Table")
	}
	if before.SlotLeaders[1] != 1 || before.SlotLeaderTerms[1] != 5 {
		t.Fatalf("old table mutated: leader=%d term=%d", before.SlotLeaders[1], before.SlotLeaderTerms[1])
	}
	if after.SlotLeaders[1] != 3 || after.SlotLeaderTerms[1] != 6 || after.SlotLeaders[2] != 2 {
		t.Fatalf("new table mismatch: leaders=%v terms=%v", after.SlotLeaders, after.SlotLeaderTerms)
	}
}
