package reactor

import (
	"fmt"
	"math/rand"
	"sort"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

// TestDueSchedulerTypedHeapOptContract defines all failure modes for replacing
// container/heap on dueScheduler with a concrete typed binary min-heap:
//  1. Ordering (due time, kind, key, version), update-in-place via push
//     (moving earlier and later), middle-element remove, nextWait, and Len()
//     match a reference sorted oracle across randomized operations.
//  2. Steady-state push + popDue and push (update-in-place) + remove run at
//     0 allocs/op without container/heap interface boxing of dueItem.
func TestDueSchedulerTypedHeapOptContract(t *testing.T) {
	t.Run("randomized_parity_against_sorted_oracle", func(t *testing.T) {
		var s dueScheduler
		oracle := make(map[dueSlot]dueItem)
		base := time.Unix(1700000000, 0).UTC()
		rng := rand.New(rand.NewSource(42))

		keys := make([]ch.ChannelKey, 32)
		for i := range keys {
			keys[i] = ch.ChannelKey(fmt.Sprintf("2:grp-%03d", i))
		}
		kinds := []dueKind{
			dueAppendFlush,
			dueReplication,
			dueLifecycle,
			duePendingMeta,
			dueLoadedMetaRefresh,
			dueColdActivation,
		}

		oracleSorted := func() []dueItem {
			out := make([]dueItem, 0, len(oracle))
			for _, it := range oracle {
				out = append(out, it)
			}
			sort.Slice(out, func(i, j int) bool {
				a, b := out[i], out[j]
				if !a.due.Equal(b.due) {
					return a.due.Before(b.due)
				}
				if a.kind != b.kind {
					return a.kind < b.kind
				}
				if a.key != b.key {
					return a.key < b.key
				}
				return a.version < b.version
			})
			return out
		}

		for step := range 500 {
			switch rng.Intn(4) {
			case 0, 1: // push (insert or update-in-place)
				item := dueItem{
					key:     keys[rng.Intn(len(keys))],
					kind:    kinds[rng.Intn(len(kinds))],
					due:     base.Add(time.Duration(rng.Intn(20)) * time.Millisecond),
					version: uint64(step + 1),
				}
				s.push(item)
				oracle[dueSlot{kind: item.kind, key: item.key}] = item
			case 2: // remove
				k := keys[rng.Intn(len(keys))]
				kd := kinds[rng.Intn(len(kinds))]
				slot := dueSlot{kind: kd, key: k}
				_, wantOK := oracle[slot]
				delete(oracle, slot)
				gotOK := s.remove(kd, k)
				require.Equal(t, wantOK, gotOK, "step=%d", step)
			case 3: // popDue at cutoff
				cutoff := base.Add(time.Duration(rng.Intn(25)) * time.Millisecond)
				sorted := oracleSorted()
				got, gotOK := s.popDue(cutoff)
				if len(sorted) == 0 || cutoff.Before(sorted[0].due) {
					require.False(t, gotOK, "step=%d", step)
				} else {
					require.True(t, gotOK, "step=%d", step)
					want := sorted[0]
					require.Equal(t, want.key, got.key)
					require.Equal(t, want.kind, got.kind)
					require.True(t, want.due.Equal(got.due))
					require.Equal(t, want.version, got.version)
					delete(oracle, dueSlot{kind: want.kind, key: want.key})
				}
			}

			require.Equal(t, len(oracle), s.Len(), "step=%d", step)
			require.Equal(t, len(oracle), len(s.slots), "step=%d", step)
			for idx, it := range s.items {
				require.Equal(t, idx, it.index, "step=%d item index mismatch", step)
				require.Equal(t, idx, s.slots[dueSlot{kind: it.kind, key: it.key}], "step=%d slot map mismatch", step)
			}
			sorted := oracleSorted()
			if len(sorted) == 0 {
				require.Equal(t, time.Hour, s.nextWait(base))
			} else {
				wantWait := sorted[0].due.Sub(base)
				if wantWait < 0 {
					wantWait = 0
				}
				require.Equal(t, wantWait, s.nextWait(base))
			}
		}

		// Drain remaining items and verify exact sorted order.
		farFuture := base.Add(time.Hour)
		for _, want := range oracleSorted() {
			got, ok := s.popDue(farFuture)
			require.True(t, ok)
			require.Equal(t, want.key, got.key)
			require.Equal(t, want.kind, got.kind)
			require.True(t, want.due.Equal(got.due))
			require.Equal(t, want.version, got.version)
		}
		require.Equal(t, 0, s.Len())
	})

	t.Run("zero_alloc_steady_state_push_pop_remove", func(t *testing.T) {
		if raceEnabled {
			t.Skip("alloc count check disabled under -race")
		}
		var s dueScheduler
		base := time.Unix(1700000000, 0).UTC()
		keys := []ch.ChannelKey{"2:g-1", "2:g-2", "2:g-3", "2:g-4"}
		// Warm slice and slot map capacity.
		for i, k := range keys {
			s.push(dueItem{key: k, kind: dueAppendFlush, due: base.Add(time.Duration(i+1) * time.Millisecond), version: 1})
		}
		for range keys {
			_, _ = s.popDue(base.Add(time.Second))
		}

		far := base.Add(time.Second)
		allocs := testing.AllocsPerRun(200, func() {
			s.push(dueItem{key: keys[0], kind: dueAppendFlush, due: base.Add(3 * time.Millisecond), version: 1})
			s.push(dueItem{key: keys[1], kind: dueReplication, due: base.Add(1 * time.Millisecond), version: 2})
			s.push(dueItem{key: keys[0], kind: dueAppendFlush, due: base.Add(2 * time.Millisecond), version: 3})
			if !s.remove(dueAppendFlush, keys[0]) {
				t.Fatal("remove failed")
			}
			if _, ok := s.popDue(far); !ok {
				t.Fatal("popDue failed")
			}
		})
		if allocs != 0 {
			t.Fatalf("dueScheduler steady push/update/remove/popDue allocs = %.1f/op, want 0", allocs)
		}
	})
}
