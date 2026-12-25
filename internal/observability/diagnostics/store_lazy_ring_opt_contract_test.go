package diagnostics

import (
	"context"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
	"github.com/stretchr/testify/require"
)

// TestStoreLazyRingAndByIDMapOptContract defines all failure modes for Round 23
// lazy bounded ring and byID map initialization in diagnostics.Store:
//  1. NewStore(Capacity: 50000) must not eagerly allocate the ~22.5 MiB events
//     ring or byID map; initial allocation must be < 64 KiB with nil events/byID,
//     UsageRatio() == 0, and empty Query() returning StatusNotFound.
//  2. Recording a small number of events into a large-capacity Store grows the
//     backing slice lazily in bounded power-of-2 steps (never jumping to 50000),
//     reports exact UsageRatio() against configured Capacity, and preserves
//     chronological Query() results across indexed, stage, and unfiltered paths.
//  3. Reaching and wrapping past configured Capacity caps len/cap(events) and
//     len(byID) at exact Capacity, evicts overwritten IDs and RPC recall entries,
//     and retains the latest Capacity events in chronological order.
//  4. Concurrent Record, Query, and UsageRatio calls across growth and wrap
//     boundaries remain race-free under -race.
func TestStoreLazyRingAndByIDMapOptContract(t *testing.T) {
	const testStageIngress = Stage(sendtrace.StageMessageSendDurable)
	const testStageForward = Stage(sendtrace.StageChannelAppendForward)

	t.Run("lazy_zero_bloat_startup_footprint", func(t *testing.T) {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		store := NewStore(StoreOptions{NodeID: 1, Capacity: defaultCapacity})
		runtime.ReadMemStats(&after)

		require.Equal(t, defaultCapacity, store.capacity)
		require.Nil(t, store.events, "NewStore must not eagerly allocate events slice")
		require.Nil(t, store.byID, "NewStore must not eagerly allocate byID map")
		require.Equal(t, 0.0, store.UsageRatio())

		allocBytes := after.TotalAlloc - before.TotalAlloc
		require.Less(t, allocBytes, uint64(64<<10), "NewStore(50000) must allocate < 64 KiB, got %d bytes", allocBytes)

		res := store.Query(context.Background(), Query{Limit: 10})
		require.Equal(t, StatusNotFound, res.Status)
		require.Empty(t, res.Events)
	})

	t.Run("lazy_power_of_two_growth_and_usage_ratio", func(t *testing.T) {
		base := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
		store := NewStore(StoreOptions{
			NodeID:   1,
			Capacity: defaultCapacity,
			Now:      func() time.Time { return base },
		})

		for i := 0; i < 100; i++ {
			store.Record(Event{
				At:          base.Add(time.Duration(i) * time.Millisecond),
				TraceID:     "tr-" + strconv.Itoa(i),
				ClientMsgNo: "msg-" + strconv.Itoa(i),
				ChannelKey:  "2:ch-lazy",
				FromUID:     "u-lazy",
				Stage:       testStageIngress,
				Result:      ResultOK,
			})
		}

		require.Len(t, store.events, 100)
		require.LessOrEqual(t, cap(store.events), 128, "100 events must not jump backing cap above 128")
		require.InDelta(t, 100.0/float64(defaultCapacity), store.UsageRatio(), 1e-9)

		// Indexed query.
		byTrace := store.Query(context.Background(), Query{TraceID: "tr-42", Limit: 10})
		require.Equal(t, StatusOK, byTrace.Status)
		require.Len(t, byTrace.Events, 1)
		require.Equal(t, "msg-42", byTrace.Events[0].ClientMsgNo)

		// Stage query.
		byStage := store.Query(context.Background(), Query{Stage: testStageIngress, Limit: 5})
		require.Equal(t, StatusOK, byStage.Status)
		require.Len(t, byStage.Events, 5)
		require.Equal(t, "msg-95", byStage.Events[0].ClientMsgNo)
		require.Equal(t, "msg-99", byStage.Events[4].ClientMsgNo)

		// Unfiltered retainedCandidateEventsLocked query.
		unfiltered := store.Query(context.Background(), Query{Limit: 5})
		require.Equal(t, StatusOK, unfiltered.Status)
		require.Len(t, unfiltered.Events, 5)
		require.Equal(t, "msg-95", unfiltered.Events[0].ClientMsgNo)
		require.Equal(t, "msg-99", unfiltered.Events[4].ClientMsgNo)
	})

	t.Run("exact_capacity_wraparound_and_eviction", func(t *testing.T) {
		base := time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC)
		const capLimit = 100
		store := NewStore(StoreOptions{
			NodeID:   2,
			Capacity: capLimit,
			Now:      func() time.Time { return base },
		})

		validRef := sendtrace.RPCReference{
			State:   "bound",
			TraceID: "0123456789abcdef0123456789abcdef/1a",
		}
		for i := 0; i < 260; i++ {
			ref := validRef
			store.Record(Event{
				At:           base.Add(time.Duration(i) * time.Millisecond),
				TraceID:      "wrap-" + strconv.Itoa(i),
				ClientMsgNo:  "wmsg-" + strconv.Itoa(i),
				Stage:        testStageForward,
				Result:       ResultOK,
				RPCReference: &ref,
			})
		}

		require.Len(t, store.events, capLimit)
		require.Equal(t, capLimit, cap(store.events))
		require.Len(t, store.byID, capLimit)
		require.Equal(t, 1.0, store.UsageRatio())

		// Evicted early event must not be returned.
		evicted := store.Query(context.Background(), Query{TraceID: "wrap-10", Limit: 10})
		require.Equal(t, StatusNotFound, evicted.Status)

		// Retained tail [160..259] must all be present in chronological order.
		retained := store.Query(context.Background(), Query{Limit: 200})
		require.Equal(t, StatusOK, retained.Status)
		require.Len(t, retained.Events, capLimit)
		for i := 0; i < capLimit; i++ {
			require.Equal(t, "wrap-"+strconv.Itoa(160+i), retained.Events[i].TraceID)
			require.NotNil(t, retained.Events[i].RPCReference)
			require.Equal(t, validRef, *retained.Events[i].RPCReference)
		}
	})

	t.Run("concurrent_record_query_and_usage_under_race", func(t *testing.T) {
		store := NewStore(StoreOptions{NodeID: 1, Capacity: 96})
		var wg sync.WaitGroup
		for w := 0; w < 4; w++ {
			workerID := w
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 80; i++ {
					store.Record(Event{
						TraceID:    "c-" + strconv.Itoa(workerID) + "-" + strconv.Itoa(i),
						ChannelKey: "2:c",
						Stage:      testStageIngress,
						Result:     ResultOK,
					})
					if i%8 == 0 {
						_ = store.UsageRatio()
						_ = store.Query(context.Background(), Query{Limit: 10})
					}
				}
			}()
		}
		wg.Wait()
		require.Equal(t, 1.0, store.UsageRatio())
	})
}
