package diagnostics

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestBoundedIndexSlotReuseOptContract defines all failure modes for
// slot-reusing bounded indexes and zero-alloc numeric / channelSeq keys before
// implementation:
//  1. After reaching maxKeys, boundedIndex.Add with continuously rotating new
//     keys recycles evicted slot backing slices instead of allocating a fresh
//     []uint64 per key (0 allocs/op on steady-state rotating keys).
//  2. FIFO key eviction, per-key FIFO event retention, and Get slice isolation
//     remain strictly intact.
//  3. Store.Record with rotating unique TraceID/ClientMsgNo/ChannelKey +
//     advancing MessageSeq/NodeID/PeerNodeID/SlotID preserves exact Query
//     lookup across all dimensions while avoiding fmt.Sprintf/fmt.Sprint and
//     per-key []uint64 churn.
func TestBoundedIndexSlotReuseOptContract(t *testing.T) {
	t.Run("rotating_new_keys_reuse_evicted_slots_zero_alloc", func(t *testing.T) {
		const (
			maxEvents = 4
			maxKeys   = 16
		)
		idx := newBoundedIndex(maxEvents, maxKeys)
		// Pre-allocate rotating keys so key creation itself is not charged.
		const poolSize = 256
		keys := make([]string, poolSize)
		for i := range keys {
			keys[i] = fmt.Sprintf("trace-%04d", i)
		}
		// Fill every slot to cap=maxEvents once during warmup.
		for i := 0; i < maxKeys; i++ {
			for j := 0; j < maxEvents; j++ {
				idx.Add(keys[i], uint64(i*10+j+1))
			}
		}
		if idx.Len() != maxKeys {
			t.Fatalf("len=%d want %d", idx.Len(), maxKeys)
		}

		// Verify eviction correctness and Get isolation.
		idx.Add(keys[maxKeys], 999)
		if len(idx.Get(keys[0])) != 0 {
			t.Fatalf("evicted oldest key still present: %v", idx.Get(keys[0]))
		}
		got := idx.Get(keys[maxKeys])
		if len(got) != 1 || got[0] != 999 {
			t.Fatalf("inserted key got=%v want [999]", got)
		}
		// Mutating returned slice must not corrupt index storage.
		got[0] = 123456
		if check := idx.Get(keys[maxKeys]); len(check) != 1 || check[0] != 999 {
			t.Fatalf("Get did not isolate backing slice: got=%v", check)
		}

		if !raceEnabled {
			cursor := maxKeys + 1
			var id uint64 = 10000
			allocs := testing.AllocsPerRun(200, func() {
				k := keys[cursor%poolSize]
				cursor++
				id++
				idx.Add(k, id)
				id++
				idx.Add(k, id)
			})
			if allocs != 0 {
				t.Fatalf("boundedIndex.Add(rotating new keys) allocs=%.1f/op, want 0", allocs)
			}
		}
	})

	t.Run("store_record_rotating_events_query_and_alloc_budget", func(t *testing.T) {
		const (
			capEvents = 32
			maxKeys   = 16
			maxPerKey = 4
		)
		store := NewStore(StoreOptions{
			Capacity:        capEvents,
			MaxKeysPerIndex: maxKeys,
			MaxEventsPerKey: maxPerKey,
			Now:             func() time.Time { return time.Unix(1700000000, 0).UTC() },
		})

		const poolSize = 256
		traces := make([]string, poolSize)
		clients := make([]string, poolSize)
		channels := make([]string, poolSize)
		for i := range traces {
			traces[i] = fmt.Sprintf("tr-%04d", i)
			clients[i] = fmt.Sprintf("cm-%04d", i)
			channels[i] = fmt.Sprintf("2:g-%04d", i)
		}
		// Warm up ring and all index slots.
		for i := 0; i < maxKeys*2; i++ {
			store.Record(Event{
				Stage:       Stage("gateway.messages_send"),
				TraceID:     traces[i%poolSize],
				ClientMsgNo: clients[i%poolSize],
				ChannelKey:  channels[i%poolSize],
				MessageSeq:  uint64(i + 1),
				FromUID:     "u-1",
				NodeID:      uint64(i%3 + 1),
				PeerNodeID:  uint64((i+1)%3 + 1),
				SlotID:      uint32(i%8 + 1),
			})
		}

		// Verify lookup by every indexed dimension on the most recent event.
		ctx := context.Background()
		last := maxKeys*2 - 1
		if res := store.Query(ctx, Query{TraceID: traces[last], Limit: 10}); len(res.Events) != 1 || res.Events[0].ClientMsgNo != clients[last] {
			t.Fatalf("Query(TraceID) = %+v", res)
		}
		if res := store.Query(ctx, Query{ClientMsgNo: clients[last], Limit: 10}); len(res.Events) != 1 || res.Events[0].TraceID != traces[last] {
			t.Fatalf("Query(ClientMsgNo) = %+v", res)
		}
		if res := store.Query(ctx, Query{ChannelKey: channels[last], MessageSeq: uint64(last + 1), Limit: 10}); len(res.Events) != 1 || res.Events[0].TraceID != traces[last] {
			t.Fatalf("Query(ChannelKey+MessageSeq) = %+v", res)
		}
		if res := store.Query(ctx, Query{SlotID: uint32(last%8 + 1), Limit: 10}); len(res.Events) == 0 {
			t.Fatalf("Query(SlotID) empty")
		}

		if !raceEnabled {
			cursor := maxKeys * 2
			allocs := testing.AllocsPerRun(200, func() {
				idx := cursor % poolSize
				ev := Event{
					Stage:       Stage("gateway.messages_send"),
					TraceID:     traces[idx],
					ClientMsgNo: clients[idx],
					ChannelKey:  channels[idx],
					MessageSeq:  uint64(cursor + 1),
					FromUID:     "u-1",
					NodeID:      uint64(cursor%3 + 1),
					PeerNodeID:  uint64((cursor+1)%3 + 1),
					SlotID:      uint32(cursor%8 + 1),
				}
				cursor++
				store.Record(ev)
			})
			// Only TraceID detach strings.Clone (1 alloc) is permitted; all 8 bounded
			// index updates + channelSeqKey + NodeID/PeerNodeID/SlotID must be 0 allocs!
			if allocs > 1 {
				t.Fatalf("Store.Record(rotating unique keys) allocs=%.1f/op, want <= 1", allocs)
			}
		}
	})
}
