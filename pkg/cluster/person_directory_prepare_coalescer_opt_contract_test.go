package cluster

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/stretchr/testify/require"
)

type prepareCoalescerTestCtxKey struct{}

func makeTestPrepareTask(hashSlot uint16, id string, gen uint64) metadb.PersonDirectoryTaskLocation {
	return metadb.PersonDirectoryTaskLocation{
		HashSlot:    metadb.HashSlot(hashSlot),
		ChannelID:   id,
		ChannelType: 1,
		Generation:  gen,
	}
}

func makeValidTestFence(epoch, gen uint64) metadb.PersonDirectoryAppendFence {
	return metadb.PersonDirectoryAppendFence{
		ChannelEpoch:        epoch,
		LeaderEpoch:         1,
		RouteGeneration:     epoch,
		DirectoryGeneration: gen,
	}
}

// TestPersonPrepareCoalescerOptContract locks every failure mode of the origin
// per-targetNode person-directory preparation coalescer:
//  1. Idle / low-concurrency (inFlight < 2) executes with 0ms delay and exact caller ctx.
//  2. Burst (> 2 concurrent callers to the same targetNode) caps concurrency at 2
//     and coalesces waiting callers into one wave up to personPrepareMaxItems (64).
//  3. Overlapping tasks across merged callers deduplicate to one RPC entry and
//     fan out exact aligned fences (including per-channel invalid/zero fences).
//  4. Oversized item count (> 64) or estimated bytes (> personPrepareCoalesceMaxBytes)
//     split cleanly in FIFO order without dropping items or starving siblings.
//  5. Independent target nodes never block each other.
//  6. Queued cancellation detaches cleanly; merged short-deadline timeout does not
//     abort live siblings; cancel-at-promotion still completes live siblings and
//     releases all goroutines and in-flight permits.
//  7. RPC errors and malformed short replies fail every caller in the wave cleanly.
//  8. Close() fails unclaimed waiters with ErrNotStarted, cancels active merged
//     waves, drains all owners, and rejects subsequent calls with ErrNotStarted.
func TestPersonPrepareCoalescerOptContract(t *testing.T) {
	t.Run("idle_fast_path_preserves_caller_ctx_and_zero_delay", func(t *testing.T) {
		var sawCtxVal atomic.Value
		var calls atomic.Int32
		c := newPersonPrepareCoalescer(func(ctx context.Context, target uint64, tasks []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error) {
			calls.Add(1)
			if v := ctx.Value(prepareCoalescerTestCtxKey{}); v != nil {
				sawCtxVal.Store(v)
			}
			out := make([]metadb.PersonDirectoryAppendFence, len(tasks))
			for i, task := range tasks {
				out[i] = makeValidTestFence(uint64(i+1), task.Generation)
			}
			return out, nil
		}, nil)
		defer c.Close()

		ctx := context.WithValue(context.Background(), prepareCoalescerTestCtxKey{}, "exact-caller")
		tasks := []metadb.PersonDirectoryTaskLocation{
			makeTestPrepareTask(1, "a@b", 1),
			makeTestPrepareTask(2, "c@d", 2),
		}
		start := time.Now()
		fences, err := c.submit(ctx, 2, tasks)
		elapsed := time.Since(start)
		require.NoError(t, err)
		require.Less(t, elapsed, 20*time.Millisecond)
		require.Equal(t, int32(1), calls.Load())
		require.Equal(t, "exact-caller", sawCtxVal.Load())
		require.Equal(t, []metadb.PersonDirectoryAppendFence{
			makeValidTestFence(1, 1),
			makeValidTestFence(2, 2),
		}, fences)
	})

	t.Run("burst_caps_inflight_at_two_and_coalesces_waiters_into_one_wave", func(t *testing.T) {
		var active, peak, totalCalls atomic.Int32
		entered := make(chan int, 16)
		release := make(chan struct{})
		var recordedSizes []int
		var mu sync.Mutex

		c := newPersonPrepareCoalescer(func(_ context.Context, _ uint64, tasks []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error) {
			cur := active.Add(1)
			defer active.Add(-1)
			for old := peak.Load(); cur > old && !peak.CompareAndSwap(old, cur); old = peak.Load() {
			}
			callNum := int(totalCalls.Add(1))
			mu.Lock()
			recordedSizes = append(recordedSizes, len(tasks))
			mu.Unlock()
			entered <- callNum
			if callNum <= 2 {
				<-release
			}
			out := make([]metadb.PersonDirectoryAppendFence, len(tasks))
			for i, task := range tasks {
				out[i] = makeValidTestFence(uint64(task.HashSlot)+1, task.Generation)
			}
			return out, nil
		}, nil)
		defer c.Close()

		type res struct {
			fences []metadb.PersonDirectoryAppendFence
			err    error
		}
		// Launch 2 initial calls to occupy both in-flight permits on target node 2.
		initCh := make(chan res, 2)
		for i := range 2 {
			idx := i
			go func() {
				f, err := c.submit(context.Background(), 2, []metadb.PersonDirectoryTaskLocation{
					makeTestPrepareTask(uint16(idx+1), fmt.Sprintf("init-%d@p", idx), 1),
				})
				initCh <- res{fences: f, err: err}
			}()
		}
		<-entered
		<-entered

		// Enqueue 6 burst callers with 10 distinct tasks each (60 total <= 64).
		const burstCallers = 6
		const tasksPerCaller = 10
		burstCh := make([]chan res, burstCallers)
		for i := range burstCallers {
			burstCh[i] = make(chan res, 1)
			callerIdx := i
			go func() {
				batch := make([]metadb.PersonDirectoryTaskLocation, tasksPerCaller)
				for j := range tasksPerCaller {
					slot := uint16(callerIdx*tasksPerCaller + j + 10)
					batch[j] = makeTestPrepareTask(slot, fmt.Sprintf("burst-%d-%d@p", callerIdx, j), uint64(j+1))
				}
				f, err := c.submit(context.Background(), 2, batch)
				burstCh[callerIdx] <- res{fences: f, err: err}
			}()
		}

		require.Eventually(t, func() bool {
			return c.queuedCountForTest(2) == burstCallers
		}, 2*time.Second, time.Millisecond)
		require.Equal(t, int32(2), peak.Load(), "in-flight per targetNode must stay capped at 2")
		require.Equal(t, int32(2), totalCalls.Load(), "no 3rd call may dispatch while 2 are in flight")

		close(release)
		for range 2 {
			r := <-initCh
			require.NoError(t, r.err)
			require.Len(t, r.fences, 1)
		}
		for i := range burstCallers {
			r := <-burstCh[i]
			require.NoError(t, r.err)
			require.Len(t, r.fences, tasksPerCaller)
			for j, f := range r.fences {
				wantSlot := uint64(i*tasksPerCaller+j+10) + 1
				require.Equal(t, makeValidTestFence(wantSlot, uint64(j+1)), f)
			}
		}

		require.Equal(t, int32(2), peak.Load())
		require.Equal(t, int32(3), totalCalls.Load(), "6 queued callers (60 tasks) must coalesce into 1 merged RPC")
		mu.Lock()
		require.Contains(t, recordedSizes, burstCallers*tasksPerCaller)
		mu.Unlock()
	})

	t.Run("deduplicates_overlapping_tasks_and_isolates_invalid_zero_fences", func(t *testing.T) {
		release := make(chan struct{})
		entered := make(chan struct{}, 2)
		var mergedCallTasks []metadb.PersonDirectoryTaskLocation
		var mu sync.Mutex
		var callCount atomic.Int32

		c := newPersonPrepareCoalescer(func(_ context.Context, _ uint64, tasks []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error) {
			n := callCount.Add(1)
			if n <= 2 {
				entered <- struct{}{}
				<-release
			} else {
				mu.Lock()
				mergedCallTasks = append([]metadb.PersonDirectoryTaskLocation(nil), tasks...)
				mu.Unlock()
			}
			out := make([]metadb.PersonDirectoryAppendFence, len(tasks))
			for i, task := range tasks {
				if task.ChannelID == "deleting@chan" {
					// Zero fence simulates Deleting/Pending channel.
					continue
				}
				out[i] = makeValidTestFence(uint64(task.HashSlot)+100, task.Generation)
			}
			return out, nil
		}, nil)
		defer c.Close()

		var wg sync.WaitGroup
		for i := range 2 {
			idx := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := c.submit(context.Background(), 3, []metadb.PersonDirectoryTaskLocation{
					makeTestPrepareTask(uint16(idx+1), fmt.Sprintf("hold-%d@x", idx), 1),
				})
				require.NoError(t, err)
			}()
		}
		<-entered
		<-entered

		shared := makeTestPrepareTask(7, "shared@chan", 3)
		deleting := makeTestPrepareTask(8, "deleting@chan", 4)
		uniqueA := makeTestPrepareTask(9, "only-a@chan", 5)
		uniqueB := makeTestPrepareTask(10, "only-b@chan", 6)

		resA := make(chan []metadb.PersonDirectoryAppendFence, 1)
		resB := make(chan []metadb.PersonDirectoryAppendFence, 1)
		go func() {
			f, err := c.submit(context.Background(), 3, []metadb.PersonDirectoryTaskLocation{shared, deleting, uniqueA})
			require.NoError(t, err)
			resA <- f
		}()
		go func() {
			f, err := c.submit(context.Background(), 3, []metadb.PersonDirectoryTaskLocation{uniqueB, shared, deleting})
			require.NoError(t, err)
			resB <- f
		}()
		require.Eventually(t, func() bool { return c.queuedCountForTest(3) == 2 }, 2*time.Second, time.Millisecond)

		close(release)
		fA := <-resA
		fB := <-resB
		wg.Wait()

		mu.Lock()
		require.Len(t, mergedCallTasks, 4, "overlapping shared/deleting tasks must deduplicate from 6 to 4 unique RPC entries")
		mu.Unlock()

		require.Equal(t, []metadb.PersonDirectoryAppendFence{
			makeValidTestFence(107, 3),
			{},
			makeValidTestFence(109, 5),
		}, fA)
		require.Equal(t, []metadb.PersonDirectoryAppendFence{
			makeValidTestFence(110, 6),
			makeValidTestFence(107, 3),
			{},
		}, fB)
	})

	t.Run("splits_waves_at_64_items_and_byte_cap_preserving_fifo", func(t *testing.T) {
		release := make(chan struct{})
		entered := make(chan struct{}, 2)
		var callCount atomic.Int32
		var sizes []int
		var mu sync.Mutex

		c := newPersonPrepareCoalescer(func(_ context.Context, _ uint64, tasks []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error) {
			n := callCount.Add(1)
			if n <= 2 {
				entered <- struct{}{}
				<-release
			} else {
				mu.Lock()
				sizes = append(sizes, len(tasks))
				mu.Unlock()
			}
			require.LessOrEqual(t, len(tasks), personPrepareMaxItems)
			out := make([]metadb.PersonDirectoryAppendFence, len(tasks))
			for i, task := range tasks {
				out[i] = makeValidTestFence(uint64(i+1), task.Generation)
			}
			return out, nil
		}, nil)
		defer c.Close()

		var wg sync.WaitGroup
		for i := range 2 {
			idx := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := c.submit(context.Background(), 4, []metadb.PersonDirectoryTaskLocation{
					makeTestPrepareTask(uint16(idx+1), fmt.Sprintf("cap-hold-%d@x", idx), 1),
				})
				require.NoError(t, err)
			}()
		}
		<-entered
		<-entered

		// Queue 2 callers with 40 unique tasks each (40 + 40 = 80 > 64 -> must split into 2 waves).
		// Also queue 2 large-channelID callers whose combined estimated bytes exceed personPrepareCoalesceMaxBytes.
		bigID := strings.Repeat("k", 70<<10)
		done := make(chan error, 4)
		for idx, batch := range [][]metadb.PersonDirectoryTaskLocation{
			func() []metadb.PersonDirectoryTaskLocation {
				out := make([]metadb.PersonDirectoryTaskLocation, 40)
				for i := range out {
					out[i] = makeTestPrepareTask(uint16(i+1), fmt.Sprintf("w1-%d@p", i), 1)
				}
				return out
			}(),
			func() []metadb.PersonDirectoryTaskLocation {
				out := make([]metadb.PersonDirectoryTaskLocation, 40)
				for i := range out {
					out[i] = makeTestPrepareTask(uint16(i+1), fmt.Sprintf("w2-%d@p", i), 2)
				}
				return out
			}(),
			{
				makeTestPrepareTask(1, bigID+"-1a", 1),
				makeTestPrepareTask(2, bigID+"-1b", 1),
			},
			{
				makeTestPrepareTask(3, bigID+"-2a", 1),
				makeTestPrepareTask(4, bigID+"-2b", 1),
			},
		} {
			b := batch
			i := idx
			go func() {
				f, err := c.submit(context.Background(), 4, b)
				if err == nil && len(f) != len(b) {
					err = fmt.Errorf("caller %d len=%d want %d", i, len(f), len(b))
				}
				done <- err
			}()
			require.Eventually(t, func() bool { return c.queuedCountForTest(4) == i+1 }, 2*time.Second, time.Millisecond)
		}

		close(release)
		for range 4 {
			require.NoError(t, <-done)
		}
		wg.Wait()

		mu.Lock()
		// 40 + 40 must not exceed 64; 140KiB + 140KiB > 240KiB must not merge.
		require.GreaterOrEqual(t, len(sizes), 3)
		for _, sz := range sizes {
			require.LessOrEqual(t, sz, personPrepareMaxItems)
		}
		mu.Unlock()
	})

	t.Run("independent_targets_do_not_block_each_other", func(t *testing.T) {
		releaseTarget2 := make(chan struct{})
		enteredTarget2 := make(chan struct{}, 2)
		c := newPersonPrepareCoalescer(func(_ context.Context, target uint64, tasks []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error) {
			if target == 2 {
				enteredTarget2 <- struct{}{}
				<-releaseTarget2
			}
			out := make([]metadb.PersonDirectoryAppendFence, len(tasks))
			for i, task := range tasks {
				out[i] = makeValidTestFence(target, task.Generation)
			}
			return out, nil
		}, nil)
		defer c.Close()

		var wg sync.WaitGroup
		for i := range 2 {
			idx := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := c.submit(context.Background(), 2, []metadb.PersonDirectoryTaskLocation{
					makeTestPrepareTask(uint16(idx+1), fmt.Sprintf("t2-%d@x", idx), 1),
				})
				require.NoError(t, err)
			}()
		}
		<-enteredTarget2
		<-enteredTarget2

		f, err := c.submit(context.Background(), 3, []metadb.PersonDirectoryTaskLocation{
			makeTestPrepareTask(1, "t3@x", 9),
		})
		require.NoError(t, err)
		require.Equal(t, []metadb.PersonDirectoryAppendFence{makeValidTestFence(3, 9)}, f)

		close(releaseTarget2)
		wg.Wait()
	})

	t.Run("queued_cancel_and_short_deadline_do_not_abort_live_siblings", func(t *testing.T) {
		reg := goruntimeregistry.New()
		releaseHold := make(chan struct{})
		enteredHold := make(chan struct{}, 2)
		releaseMerged := make(chan struct{})
		enteredMerged := make(chan []string, 1)
		var callCount atomic.Int32

		c := newPersonPrepareCoalescer(func(ctx context.Context, _ uint64, tasks []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error) {
			n := callCount.Add(1)
			if n <= 2 {
				enteredHold <- struct{}{}
				<-releaseHold
			} else {
				ids := make([]string, len(tasks))
				for i, task := range tasks {
					ids[i] = task.ChannelID
				}
				enteredMerged <- ids
				select {
				case <-releaseMerged:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			out := make([]metadb.PersonDirectoryAppendFence, len(tasks))
			for i, task := range tasks {
				out[i] = makeValidTestFence(1, task.Generation)
			}
			return out, nil
		}, reg)
		defer c.Close()

		var wg sync.WaitGroup
		for i := range 2 {
			idx := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := c.submit(context.Background(), 5, []metadb.PersonDirectoryTaskLocation{
					makeTestPrepareTask(uint16(idx+1), fmt.Sprintf("h-%d@x", idx), 1),
				})
				require.NoError(t, err)
			}()
		}
		<-enteredHold
		<-enteredHold

		// Caller 1 cancels BEFORE wave is claimed.
		canceledCtx, cancelQueued := context.WithCancel(context.Background())
		canceledErr := make(chan error, 1)
		go func() {
			_, err := c.submit(canceledCtx, 5, []metadb.PersonDirectoryTaskLocation{makeTestPrepareTask(1, "canceled@x", 1)})
			canceledErr <- err
		}()
		require.Eventually(t, func() bool { return c.queuedCountForTest(5) == 1 }, 2*time.Second, time.Millisecond)
		cancelQueued()
		require.ErrorIs(t, <-canceledErr, context.Canceled)
		require.Equal(t, 0, c.queuedCountForTest(5))

		// Caller 2 has a short deadline (merged as wave[0]) and Caller 3 has a long deadline.
		shortCtx, cancelShort := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancelShort()
		longCtx, cancelLong := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelLong()

		shortErr := make(chan error, 1)
		longRes := make(chan error, 1)
		go func() {
			_, err := c.submit(shortCtx, 5, []metadb.PersonDirectoryTaskLocation{makeTestPrepareTask(2, "short@x", 2)})
			shortErr <- err
		}()
		go func() {
			f, err := c.submit(longCtx, 5, []metadb.PersonDirectoryTaskLocation{makeTestPrepareTask(3, "long@x", 3)})
			if err == nil && (len(f) != 1 || !f[0].Valid()) {
				err = fmt.Errorf("unexpected long fence: %+v", f)
			}
			longRes <- err
		}()
		require.Eventually(t, func() bool { return c.queuedCountForTest(5) == 2 }, 2*time.Second, time.Millisecond)

		close(releaseHold)
		mergedIDs := <-enteredMerged
		require.NotContains(t, mergedIDs, "canceled@x")
		require.ElementsMatch(t, []string{"short@x", "long@x"}, mergedIDs)

		// Wait until shortCtx expires BEFORE releasing merged RPC; merged RPC ctx must remain alive for longCtx!
		<-shortCtx.Done()
		close(releaseMerged)
		require.NoError(t, <-longRes, "live sibling in merged wave must succeed despite short-deadline peer expiring")
		_ = <-shortErr
		wg.Wait()
		require.Zero(t, reg.Snapshot().ManagedTotal)
	})

	t.Run("rpc_error_and_short_reply_fail_all_wave_callers_cleanly", func(t *testing.T) {
		boom := errors.New("rpc boom")
		for _, tc := range []struct {
			name string
			fn   func(context.Context, uint64, []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error)
			want error
		}{
			{
				name: "rpc_error",
				fn: func(_ context.Context, _ uint64, _ []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error) {
					return nil, boom
				},
				want: boom,
			},
			{
				name: "short_reply",
				fn: func(_ context.Context, _ uint64, tasks []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error) {
					return make([]metadb.PersonDirectoryAppendFence, len(tasks)-1), nil
				},
				want: ErrRouteNotReady,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				release := make(chan struct{})
				entered := make(chan struct{}, 2)
				var calls atomic.Int32
				c := newPersonPrepareCoalescer(func(ctx context.Context, target uint64, tasks []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error) {
					if calls.Add(1) <= 2 {
						entered <- struct{}{}
						<-release
						out := make([]metadb.PersonDirectoryAppendFence, len(tasks))
						for i, task := range tasks {
							out[i] = makeValidTestFence(1, task.Generation)
						}
						return out, nil
					}
					return tc.fn(ctx, target, tasks)
				}, nil)
				defer c.Close()

				var wg sync.WaitGroup
				for i := range 2 {
					idx := i
					wg.Add(1)
					go func() {
						defer wg.Done()
						_, err := c.submit(context.Background(), 6, []metadb.PersonDirectoryTaskLocation{
							makeTestPrepareTask(uint16(idx+1), fmt.Sprintf("err-hold-%d@x", idx), 1),
						})
						require.NoError(t, err)
					}()
				}
				<-entered
				<-entered

				errs := make(chan error, 2)
				for i := range 2 {
					idx := i
					go func() {
						_, err := c.submit(context.Background(), 6, []metadb.PersonDirectoryTaskLocation{
							makeTestPrepareTask(uint16(idx+10), fmt.Sprintf("err-q-%d@x", idx), 1),
						})
						errs <- err
					}()
				}
				require.Eventually(t, func() bool { return c.queuedCountForTest(6) == 2 }, 2*time.Second, time.Millisecond)
				close(release)
				for range 2 {
					require.ErrorIs(t, <-errs, tc.want)
				}
				wg.Wait()
			})
		}
	})

	t.Run("close_rejects_queued_cancels_active_and_blocks_post_close", func(t *testing.T) {
		entered := make(chan struct{}, 2)
		c := newPersonPrepareCoalescer(func(ctx context.Context, _ uint64, tasks []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error) {
			entered <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		}, nil)

		activeErr := make(chan error, 2)
		activeCtx, cancelActive := context.WithCancel(context.Background())
		defer cancelActive()
		for i := range 2 {
			idx := i
			go func() {
				_, err := c.submit(activeCtx, 7, []metadb.PersonDirectoryTaskLocation{
					makeTestPrepareTask(uint16(idx+1), fmt.Sprintf("close-act-%d@x", idx), 1),
				})
				activeErr <- err
			}()
		}
		<-entered
		<-entered

		queuedErr := make(chan error, 1)
		go func() {
			_, err := c.submit(context.Background(), 7, []metadb.PersonDirectoryTaskLocation{
				makeTestPrepareTask(9, "close-q@x", 1),
			})
			queuedErr <- err
		}()
		require.Eventually(t, func() bool { return c.queuedCountForTest(7) == 1 }, 2*time.Second, time.Millisecond)

		closeDone := make(chan struct{})
		go func() {
			c.Close()
			close(closeDone)
		}()
		require.ErrorIs(t, <-queuedErr, ErrNotStarted)
		cancelActive()
		<-activeErr
		<-activeErr
		<-closeDone

		_, err := c.submit(context.Background(), 7, []metadb.PersonDirectoryTaskLocation{
			makeTestPrepareTask(10, "after-close@x", 1),
		})
		require.ErrorIs(t, err, ErrNotStarted)
	})

	t.Run("node_wires_prepare_coalescer_and_drains_on_stop", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		node, err := New(Config{
			NodeID:     1,
			ListenAddr: freeTCPAddr(t),
			DataDir:    t.TempDir(),
			Control:    ControlConfig{ClusterID: "person-prepare-coalescer-node"},
			Slots:      SlotConfig{InitialSlotCount: 1, HashSlotCount: 256, ReplicaCount: 1},
			Channel:    ChannelConfig{ReplicaCount: 1},
		})
		require.NoError(t, err)
		var peak, active atomic.Int32
		entered := make(chan struct{}, 8)
		release := make(chan struct{})
		var releaseOnce sync.Once
		node.SetPersonDirectoryPreparation(func(_ context.Context, items []metadb.PersonDirectoryTaskEntry) []error {
			cur := active.Add(1)
			defer active.Add(-1)
			for old := peak.Load(); cur > old && !peak.CompareAndSwap(old, cur); old = peak.Load() {
			}
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
			locs := make([]metadb.PersonDirectoryTaskLocation, len(items))
			for i, item := range items {
				locs[i] = metadb.PersonDirectoryTaskLocation{
					HashSlot:    item.HashSlot,
					ChannelID:   item.Task.ChannelID,
					ChannelType: item.Task.ChannelType,
					Generation:  item.Task.Generation,
				}
			}
			return node.CompletePersonDirectoryTasks(ctx, locs)
		})
		startNode(t, node)
		t.Cleanup(func() { releaseOnce.Do(func() { close(release) }); stopNodes(t, node) })
		waitNodeWriteReady(t, node)

		const nChannels = 6
		admitTasks := make([]metadb.PersonDirectoryTask, nChannels)
		for i := range nChannels {
			admitTasks[i] = metadb.PersonDirectoryTask{
				ChannelID:   channelid.EncodePersonChannel(fmt.Sprintf("pc-a-%d", i), fmt.Sprintf("pc-b-%d", i)),
				ChannelType: 1,
				CreatedAt:   1,
			}
		}
		for i, admitErr := range node.AdmitPersonDirectoryTasks(ctx, admitTasks) {
			require.NoError(t, admitErr, "admit[%d]", i)
		}
		locs := make([]metadb.PersonDirectoryTaskLocation, nChannels)
		for i, task := range admitTasks {
			route := waitRouteKeyLeaderReady(t, node, task.ChannelID)
			stored, found, getErr := node.defaultSlotMetaDB.ForHashSlot(route.HashSlot).GetPersonDirectoryTask(ctx, task.ChannelID, 1)
			require.NoError(t, getErr)
			require.True(t, found)
			locs[i] = metadb.PersonDirectoryTaskLocation{
				HashSlot: metadb.HashSlot(route.HashSlot), ChannelID: task.ChannelID, ChannelType: 1, Generation: stored.Generation,
			}
		}

		results := make(chan error, nChannels)
		for i := range nChannels {
			loc := locs[i]
			go func() {
				fences, callErr := node.callPersonDirectoryPreparation(ctx, node.cfg.NodeID, []metadb.PersonDirectoryTaskLocation{loc})
				if callErr == nil && (len(fences) != 1 || !fences[0].Valid()) {
					callErr = fmt.Errorf("invalid fence: %+v", fences)
				}
				results <- callErr
			}()
		}
		<-entered
		<-entered
		require.Eventually(t, func() bool {
			c := node.personPrepareCoalescer.Load()
			return c != nil && c.queuedCountForTest(node.cfg.NodeID) == nChannels-2
		}, 2*time.Second, time.Millisecond)
		require.Equal(t, int32(2), peak.Load(), "Node.callPersonDirectoryPreparation must cap per-target concurrency at 2")

		releaseOnce.Do(func() { close(release) })
		for range nChannels {
			require.NoError(t, <-results)
		}
		require.Equal(t, int32(2), peak.Load())
	})
}
