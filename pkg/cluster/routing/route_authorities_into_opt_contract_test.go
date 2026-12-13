package routing

import (
	"errors"
	"strconv"
	"testing"
)

func TestRouterRouteAuthoritiesPartialIntoZeroAllocAndStaleSlotClear(t *testing.T) {
	r := NewRouter()
	if err := r.UpdateControlSnapshot(testSnapshot()); err != nil {
		t.Fatalf("UpdateControlSnapshot() error = %v", err)
	}
	r.UpdateSlotLeaders([]SlotStatus{{SlotID: 1, Leader: 1, LeaderTerm: 9}})

	ledKey := keyForHashSlot(t, 0, 4)
	unledKey := keyForHashSlot(t, 3, 4)

	// Failure mode 1: stale Err and stale Authority in reused dst MUST be overwritten cleanly.
	dst := []AuthorityRouteResult{
		{Authority: AuthorityRoute{HashSlot: 99, LeaderNodeID: 99}, Err: errors.New("stale-err")},
		{Authority: AuthorityRoute{HashSlot: 88, LeaderNodeID: 88}, Err: nil},
	}
	got, err := r.RouteAuthoritiesPartialInto([]string{ledKey, unledKey}, dst[:0])
	if err != nil {
		t.Fatalf("RouteAuthoritiesPartialInto() err = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}
	if got[0].Err != nil || got[0].Authority.HashSlot != 0 || got[0].Authority.LeaderNodeID != 1 || got[0].Authority.LeaderTerm != 9 {
		t.Fatalf("got[0] = %#v, want stale error cleared and led route", got[0])
	}
	if !errors.Is(got[1].Err, ErrNoSlotLeader) || got[1].Authority != (AuthorityRoute{}) {
		t.Fatalf("got[1] = %#v, want stale authority zeroed and ErrNoSlotLeader", got[1])
	}

	// Failure mode 2: empty keys with non-nil dst returns empty prefix without error.
	emptyGot, err := r.RouteAuthoritiesPartialInto(nil, got)
	if err != nil || len(emptyGot) != 0 {
		t.Fatalf("empty keys = (%d, %v), want (0, nil)", len(emptyGot), err)
	}

	// Failure mode 3: nil table returns ErrRouteNotReady.
	var nilTable *Table
	if _, err := nilTable.RouteAuthoritiesPartialInto([]string{ledKey}, dst[:0]); !errors.Is(err, ErrRouteNotReady) {
		t.Fatalf("nil table err = %v, want ErrRouteNotReady", err)
	}

	// Failure mode 4: undersized dst grows cleanly without panic.
	r.UpdateSlotLeaders([]SlotStatus{{SlotID: 1, Leader: 1, LeaderTerm: 9}, {SlotID: 2, Leader: 2, LeaderTerm: 4}})
	keys := make([]string, 64)
	for i := range keys {
		keys[i] = "into-user-" + strconv.Itoa(i)
	}
	grown, err := r.RouteAuthoritiesPartialInto(keys, make([]AuthorityRouteResult, 0, 2))
	if err != nil || len(grown) != len(keys) {
		t.Fatalf("grown = (%d, %v), want (%d, nil)", len(grown), err, len(keys))
	}

	// Steady-state reuse with sufficient capacity MUST allocate 0.
	buf := make([]AuthorityRouteResult, 0, len(keys))
	allocs := testing.AllocsPerRun(200, func() {
		var rerr error
		buf, rerr = r.RouteAuthoritiesPartialInto(keys, buf[:0])
		if rerr != nil || len(buf) != len(keys) {
			t.Fatalf("RouteAuthoritiesPartialInto() = (%d, %v)", len(buf), rerr)
		}
	})
	if allocs != 0 {
		t.Fatalf("RouteAuthoritiesPartialInto() allocs/op = %.1f, want 0", allocs)
	}
}
