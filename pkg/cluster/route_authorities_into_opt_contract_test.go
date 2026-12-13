package cluster

import (
	"errors"
	"strconv"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
)

func TestNodeRouteAuthoritiesPartialIntoZeroAllocAndEpochs(t *testing.T) {
	node := &Node{cfg: Config{NodeID: 1}, router: routing.NewRouter(), routeAuthorityEpochs: map[uint16]uint64{}}
	node.started.Store(true)
	snap := nodeControlSnapshot()
	snap.HashSlots.Count = 256
	snap.HashSlots.Ranges[0].To = 255
	if err := node.router.UpdateControlSnapshot(snap); err != nil {
		t.Fatalf("UpdateControlSnapshot() err = %v", err)
	}
	node.router.UpdateSlotLeaders([]routing.SlotStatus{{SlotID: 1, Leader: 1, LeaderTerm: 9}})

	keys := make([]string, 64)
	for i := range keys {
		keys[i] = "node-into-user-" + strconv.Itoa(i)
	}

	want, err := node.RouteAuthoritiesPartial(keys)
	if err != nil {
		t.Fatalf("RouteAuthoritiesPartial() err = %v", err)
	}

	// Pre-fill dst with stale errors to prove every slot is overwritten.
	dst := make([]RouteAuthorityResult, len(keys))
	for i := range dst {
		dst[i].Err = errors.New("stale")
	}
	got, err := node.RouteAuthoritiesPartialInto(keys, dst[:0])
	if err != nil {
		t.Fatalf("RouteAuthoritiesPartialInto() err = %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("len(got) = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Err != nil || got[i].Authority != want[i].Authority {
			t.Fatalf("got[%d] = %#v, want %#v", i, got[i], want[i])
		}
	}

	allocs := testing.AllocsPerRun(200, func() {
		var rerr error
		dst, rerr = node.RouteAuthoritiesPartialInto(keys, dst[:0])
		if rerr != nil || len(dst) != len(keys) {
			t.Fatalf("RouteAuthoritiesPartialInto() = (%d, %v)", len(dst), rerr)
		}
	})
	if allocs != 0 {
		t.Fatalf("Node.RouteAuthoritiesPartialInto() allocs/op = %.1f, want 0", allocs)
	}
}

func BenchmarkRouteAuthoritiesPartialInto64(b *testing.B) {
	node := &Node{cfg: Config{NodeID: 1}, router: routing.NewRouter(), routeAuthorityEpochs: map[uint16]uint64{}}
	node.started.Store(true)
	snap := nodeControlSnapshot()
	snap.HashSlots.Count = 256
	snap.HashSlots.Ranges[0].To = 255
	if err := node.router.UpdateControlSnapshot(snap); err != nil {
		b.Fatal(err)
	}
	node.router.UpdateSlotLeaders([]routing.SlotStatus{{SlotID: 1, Leader: 1, LeaderTerm: 9}})

	keys := make([]string, 64)
	for i := range keys {
		keys[i] = "bench-user-" + strconv.Itoa(i)
	}
	dst := make([]RouteAuthorityResult, 0, len(keys))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var err error
		dst, err = node.RouteAuthoritiesPartialInto(keys, dst[:0])
		if err != nil || len(dst) != len(keys) {
			b.Fatal(err)
		}
	}
}
