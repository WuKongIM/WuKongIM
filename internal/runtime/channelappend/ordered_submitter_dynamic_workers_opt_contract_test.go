package channelappend

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/stretchr/testify/require"
)

// TestOrderedSubmitterDynamicOnDemandWorkersOptContract defines all failure
// modes for Round 23 on-demand worker scaling in OrderedSubmitter:
//  1. NewOrderedSubmitter(Workers: 2048) must spawn 0 eager goroutines, publish
//     PoolCapacity == 2048, allow Pause/Resume when 0 workers have spawned, and
//     Close cleanly without hanging or leaking pool registration when unused.
//  2. Back-to-back submissions across K distinct channels scale live workers on
//     demand to K (never 2048) so all K independent channels execute in parallel
//     even before the first woken worker reacquires s.mu.
//  3. Same-channel FIFO ordering, Pause/Resume across active and idle periods,
//     and Close drain semantics remain intact under -race.
type dynamicTestBatchSenderFunc func([]SendBatchItem) []SendBatchItemResult

func (f dynamicTestBatchSenderFunc) SendBatch(items []SendBatchItem) []SendBatchItemResult {
	return f(items)
}

func TestOrderedSubmitterDynamicOnDemandWorkersOptContract(t *testing.T) {
	findTask := func(reg *goruntimeregistry.Registry) goruntimeregistry.TaskSnapshot {
		for _, mod := range reg.Snapshot().Modules {
			for _, task := range mod.Tasks {
				if task.Task == goruntimeregistry.TaskChannelAppendWorkerPool {
					return task
				}
			}
		}
		return goruntimeregistry.TaskSnapshot{}
	}

	t.Run("zero_eager_workers_unused_pause_resume_and_close", func(t *testing.T) {
		reg := goruntimeregistry.New()
		s, err := NewOrderedSubmitter(OrderedSubmitterOptions{
			Workers:         2048,
			Capacity:        4096,
			PayloadCapacity: 4 << 20,
			Goroutines:      reg,
		}, dynamicTestBatchSenderFunc(func(items []SendBatchItem) []SendBatchItemResult {
			return make([]SendBatchItemResult, len(items))
		}))
		require.NoError(t, err)

		snap := findTask(reg)
		require.Equal(t, int64(0), snap.Active, "NewOrderedSubmitter(2048) must spawn 0 eager goroutines")
		require.Equal(t, int64(2048), snap.PoolCapacity)
		require.Equal(t, int64(4096), snap.QueueCapacity)

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		require.NoError(t, s.Pause(ctx))
		require.NoError(t, s.Resume())
		require.NoError(t, s.Close(ctx))

		afterClose := findTask(reg)
		require.Equal(t, int64(0), afterClose.Active)
		require.Equal(t, int64(0), afterClose.PoolCapacity)
	})

	t.Run("on_demand_parallel_scale_and_fifo_ordering", func(t *testing.T) {
		reg := goruntimeregistry.New()
		const parallelChannels = 6
		entered := make(chan string, parallelChannels)
		release := make(chan struct{})
		var releaseOnce sync.Once
		gate := atomic.Bool{}
		gate.Store(true)

		var mu sync.Mutex
		perChannelSeq := make(map[string][]string)

		s, err := NewOrderedSubmitter(OrderedSubmitterOptions{
			Workers:         2048,
			Capacity:        4096,
			PayloadCapacity: 4 << 20,
			Goroutines:      reg,
		}, dynamicTestBatchSenderFunc(func(items []SendBatchItem) []SendBatchItemResult {
			if gate.Load() {
				entered <- items[0].Command.ChannelID
				<-release
			}
			mu.Lock()
			for _, it := range items {
				perChannelSeq[it.Command.ChannelID] = append(perChannelSeq[it.Command.ChannelID], it.Command.ClientMsgNo)
			}
			mu.Unlock()
			out := make([]SendBatchItemResult, len(items))
			for i := range out {
				out[i] = SendBatchItemResult{Result: SendResult{Reason: ReasonSuccess, MessageID: uint64(i + 1)}}
			}
			return out
		}))
		require.NoError(t, err)
		defer func() {
			releaseOnce.Do(func() { close(release) })
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.Close(ctx)
		}()

		var doneWG sync.WaitGroup
		// Submit 6 independent channels back-to-back.
		for i := 0; i < parallelChannels; i++ {
			chID := "ch-" + strconv.Itoa(i)
			doneWG.Add(1)
			require.NoError(t, s.SubmitOne(SendBatchItem{
				Context: context.Background(),
				Command: SendCommand{
					FromUID:     "u1",
					ChannelID:   chID,
					ChannelType: 2,
					ClientMsgNo: "m-0",
					Payload:     []byte("x"),
				},
			}, func(SendBatchItemResult) {
				doneWG.Done()
			}))
		}

		for i := 0; i < parallelChannels; i++ {
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for parallel worker %d/%d", i+1, parallelChannels)
			}
		}

		snap := findTask(reg)
		require.Equal(t, int64(parallelChannels), snap.Active, "6 concurrent channels must spawn 6 workers, not 2048")
		require.Equal(t, int64(parallelChannels), snap.BusyTasks)

		// Enqueue 5 ordered follow-ups on ch-0 while ch-0 is in flight.
		for seq := 1; seq <= 5; seq++ {
			doneWG.Add(1)
			require.NoError(t, s.SubmitOne(SendBatchItem{
				Context: context.Background(),
				Command: SendCommand{
					FromUID:     "u1",
					ChannelID:   "ch-0",
					ChannelType: 2,
					ClientMsgNo: "m-" + strconv.Itoa(seq),
					Payload:     []byte("x"),
				},
			}, func(SendBatchItemResult) {
				doneWG.Done()
			}))
		}

		gate.Store(false)
		releaseOnce.Do(func() { close(release) })
		doneWG.Wait()

		mu.Lock()
		gotSeq := append([]string(nil), perChannelSeq["ch-0"]...)
		mu.Unlock()
		require.Equal(t, []string{"m-0", "m-1", "m-2", "m-3", "m-4", "m-5"}, gotSeq)

		// Pause -> Resume -> Close must drain and shut down all spawned workers.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		require.NoError(t, s.Pause(ctx))
		require.NoError(t, s.Resume())
		require.NoError(t, s.Close(ctx))

		afterClose := findTask(reg)
		require.Equal(t, int64(0), afterClose.Active)
		require.Equal(t, int64(0), afterClose.PoolCapacity)
	})
}
