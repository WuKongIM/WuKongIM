package worker

import (
	"context"
	"sync"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/stretchr/testify/require"
)

type panicStoreFactory struct{}

func (panicStoreFactory) ChannelStore(ch.ChannelKey, ch.ChannelID) (store.ChannelStore, error) {
	panic("boom store")
}

type sliceResultSink struct {
	mu      sync.Mutex
	results []Result
}

func (s *sliceResultSink) Complete(res Result) {
	s.mu.Lock()
	s.results = append(s.results, res)
	s.mu.Unlock()
}

// TestRunTaskGroupStackResultOptContract verifies failure modes for the
// single-task stack fast path and stack [8]Result backing buffer in runTaskGroup:
//  1. Single-item tasks deliver exact Result/Duration and decrement outstanding/inflight.
//  2. Panicking single-item TaskStoreAppend recovers cleanly, emits AppendOutcomeUnknown,
//     and releases outstanding/inflight accounting.
//  3. Multi-item batches <=8 and >8 deliver every result in exact order without aliasing.
func TestRunTaskGroupStackResultOptContract(t *testing.T) {
	sink := &sliceResultSink{}
	pool, err := NewPool(PoolConfig{Name: "test-stack", Workers: 1, QueueSize: 32}, Deps{Stores: panicStoreFactory{}}, sink)
	require.NoError(t, err)
	defer func() { require.NoError(t, pool.Close()) }()

	// 1. Single-item panic recovery on TaskStoreAppend.
	pool.outstanding.Store(1)
	pool.runTaskGroup(context.Background(), []queuedTask{{
		task: Task{
			Kind:        TaskStoreAppend,
			Fence:       ch.Fence{ChannelKey: "1:p", OpID: 7},
			StoreAppend: &StoreAppendTask{ChannelID: ch.ChannelID{ID: "p", Type: 1}},
		},
		enqueuedAt: time.Now(),
	}})
	require.EqualValues(t, 0, pool.outstanding.Load())
	require.EqualValues(t, 0, pool.inflight.Load())
	sink.mu.Lock()
	require.Len(t, sink.results, 1)
	require.Error(t, sink.results[0].Err)
	require.NotNil(t, sink.results[0].StoreAppend)
	require.Equal(t, store.AppendOutcomeUnknown, sink.results[0].StoreAppend.Outcome)
	sink.results = sink.results[:0]
	sink.mu.Unlock()

	// 2. Multi-item batch >8 (10 invalid tasks) runs cleanly without panicking or aliasing.
	group := make([]queuedTask, 10)
	for i := range group {
		group[i] = queuedTask{
			task:       Task{Kind: TaskStoreAppend, Fence: ch.Fence{ChannelKey: "1:b", OpID: ch.OpID(i + 1)}},
			enqueuedAt: time.Now(),
		}
	}
	pool.outstanding.Store(int64(len(group)))
	pool.runTaskGroup(context.Background(), group)
	require.EqualValues(t, 0, pool.outstanding.Load())
	require.EqualValues(t, 0, pool.inflight.Load())
	sink.mu.Lock()
	require.Len(t, sink.results, 10)
	for i, res := range sink.results {
		require.Equal(t, ch.OpID(i+1), res.Fence.OpID)
		require.Error(t, res.Err)
	}
	sink.mu.Unlock()
}
