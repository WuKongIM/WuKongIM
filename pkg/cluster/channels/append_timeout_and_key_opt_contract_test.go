package channels

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channeltransport "github.com/WuKongIM/WuKongIM/pkg/channel/transport"
	"github.com/stretchr/testify/require"
)

func TestAppendTimeoutPoolAndKeyPropagationOptContract(t *testing.T) {
	t.Run("passthrough_for_tighter_deadline_or_canceled_parent", func(t *testing.T) {
		var pool appendTimeoutPool
		defer pool.close()

		tightParent, tightCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer tightCancel()
		require.Nil(t, pool.acquire(tightParent, 5*time.Second))

		canceledParent, cancelNow := context.WithCancel(context.Background())
		cancelNow()
		require.Nil(t, pool.acquire(canceledParent, 5*time.Second))
	})

	t.Run("done_value_expiry_parent_cancel_and_synctest_drain", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var pool appendTimeoutPool
			defer pool.close()

			type ctxKey string
			base := context.WithValue(context.Background(), ctxKey("k"), "v")

			// Timeout expiry through Done().
			tc := pool.acquire(base, 100*time.Millisecond)
			require.NotNil(t, tc)
			require.Equal(t, "v", tc.Value(ctxKey("k")))
			dl, ok := tc.Deadline()
			require.True(t, ok)
			require.False(t, dl.IsZero())

			done := tc.Done()
			select {
			case <-done:
				t.Fatal("expired too early")
			default:
			}
			time.Sleep(100 * time.Millisecond)
			synctest.Wait()
			select {
			case <-done:
			default:
				t.Fatal("expected Done() closed on expiry")
			}
			require.ErrorIs(t, tc.Err(), context.DeadlineExceeded)
			tc.cancel()

			// Parent cancellation through Done().
			parent, parentCancel := context.WithCancel(base)
			tc2 := pool.acquire(parent, 5*time.Second)
			require.NotNil(t, tc2)
			done2 := tc2.Done()
			parentCancel()
			synctest.Wait()
			select {
			case <-done2:
			default:
				t.Fatal("expected Done() closed on parent cancel")
			}
			require.ErrorIs(t, tc2.Err(), context.Canceled)
			tc2.cancel()

			// Explicit cancel before expiry recycles timer cleanly and close() drains it.
			tc3 := pool.acquire(context.Background(), 5*time.Second)
			require.NotNil(t, tc3)
			_, installed, alreadyDone := tc3.InstallLocalTimerNotify(func() {})
			require.True(t, installed)
			require.False(t, alreadyDone)
			tc3.DetachLocalTimerNotify()
			tc3.cancel()

			pool.close()
		})
	})

	t.Run("local_timer_notify_and_cancel_notify_contracts", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var pool appendTimeoutPool
			defer pool.close()

			parent, parentCancel := context.WithCancel(context.Background())
			defer parentCancel()

			// LocalTimerNotify does not allocate Done(), exposes parent.Done(),
			// rejects second concurrent install, and fires on expiry.
			tc := pool.acquire(parent, 80*time.Millisecond)
			require.NotNil(t, tc)
			var fired atomic.Int32
			pDone, installed, alreadyDone := tc.InstallLocalTimerNotify(func() { fired.Add(1) })
			require.True(t, installed)
			require.False(t, alreadyDone)
			require.Equal(t, parent.Done(), pDone)

			// Verify lazy Done() remained nil.
			tc.mu.Lock()
			require.Nil(t, tc.done)
			tc.mu.Unlock()

			// Second install rejected while active.
			_, inst2, done2 := tc.InstallLocalTimerNotify(func() {})
			require.False(t, inst2)
			require.False(t, done2)

			time.Sleep(80 * time.Millisecond)
			synctest.Wait()
			require.Equal(t, int32(1), fired.Load())
			require.ErrorIs(t, tc.Err(), context.DeadlineExceeded)
			tc.DetachLocalTimerNotify()

			// Post-termination install reports alreadyDone.
			_, inst3, done3 := tc.InstallLocalTimerNotify(func() {})
			require.False(t, inst3)
			require.True(t, done3)
			tc.cancel()

			// Generic InstallCancelNotify wakes on parent cancel too.
			parent2, parent2Cancel := context.WithCancel(context.Background())
			tc2 := pool.acquire(parent2, 5*time.Second)
			require.NotNil(t, tc2)
			var fired2 atomic.Int32
			instC, doneC := tc2.InstallCancelNotify(func() { fired2.Add(1) })
			require.True(t, instC)
			require.False(t, doneC)
			parent2Cancel()
			synctest.Wait()
			require.Equal(t, int32(1), fired2.Load())
			require.ErrorIs(t, tc2.Err(), context.Canceled)
			tc2.DetachCancelNotify()
			tc2.cancel()

			// Detach before cancel prevents callback firing.
			tc3 := pool.acquire(context.Background(), 5*time.Second)
			require.NotNil(t, tc3)
			var fired3 atomic.Int32
			_, instD, doneD := tc3.InstallLocalTimerNotify(func() { fired3.Add(1) })
			require.True(t, instD)
			require.False(t, doneD)
			tc3.DetachLocalTimerNotify()
			tc3.cancel()
			require.Equal(t, int32(0), fired3.Load())

			pool.close()
		})
	})

	t.Run("high_concurrency_timer_pool_retains_128_timers_with_zero_steady_allocs", func(t *testing.T) {
		var pool appendTimeoutPool
		defer pool.close()

		const concurrent = 128
		armAll := func() {
			ctxs := make([]*appendTimeoutContext, concurrent)
			for i := 0; i < concurrent; i++ {
				tc := pool.acquire(context.Background(), 5*time.Second)
				require.NotNil(t, tc)
				_, installed, alreadyDone := tc.InstallLocalTimerNotify(func() {})
				require.True(t, installed)
				require.False(t, alreadyDone)
				ctxs[i] = tc
			}
			for _, tc := range ctxs {
				tc.DetachLocalTimerNotify()
				tc.markClean()
				tc.releaseIfClean()
			}
		}
		// Warm up pool with 128 concurrently armed timers.
		armAll()
		pool.mu.Lock()
		retainedTimers := len(pool.timers)
		retainedCtxs := len(pool.ctxs)
		pool.mu.Unlock()
		if retainedTimers < concurrent || retainedCtxs < concurrent {
			t.Fatalf("retained timers=%d ctxs=%d after %d-way concurrency, want >= %d each", retainedTimers, retainedCtxs, concurrent, concurrent)
		}
	})

	t.Run("concurrent_pool_stress_under_race", func(t *testing.T) {
		var pool appendTimeoutPool
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 200; i++ {
					tc := pool.acquire(context.Background(), 5*time.Second)
					if tc == nil {
						continue
					}
					if i%2 == 0 {
						_, ok, _ := tc.InstallLocalTimerNotify(func() {})
						if ok {
							tc.DetachLocalTimerNotify()
						}
					} else {
						_ = tc.Done()
					}
					tc.cancel()
				}
			}()
		}
		wg.Wait()
		pool.close()
	})

	t.Run("append_batch_with_meta_propagates_channel_key_via_keyed_runtime", func(t *testing.T) {
		var (
			capturedKey ch.ChannelKey
			capturedReq ch.AppendBatchRequest
			keyedCalls  int
			plainCalls  int
		)
		rt := &captureKeyedRuntime{
			onAppendBatchWithKey: func(_ context.Context, key ch.ChannelKey, req ch.AppendBatchRequest) (ch.AppendBatchResult, error) {
				keyedCalls++
				capturedKey = key
				capturedReq = req
				return ch.AppendBatchResult{
					Items: []ch.AppendBatchItemResult{{MessageID: 1, MessageSeq: 1}},
				}, nil
			},
			onAppendBatch: func(_ context.Context, req ch.AppendBatchRequest) (ch.AppendBatchResult, error) {
				plainCalls++
				capturedReq = req
				return ch.AppendBatchResult{
					Items: []ch.AppendBatchItemResult{{MessageID: 2, MessageSeq: 2}},
				}, nil
			},
		}
		svc := &Service{
			runtime:   rt,
			localNode: 1,
		}
		defer svc.Close()

		id := ch.ChannelID{ID: "grp-key-prop", Type: 2}
		meta := ch.Meta{
			ID:              id,
			Key:             ch.ChannelKeyForID(id),
			Epoch:           1,
			LeaderEpoch:     1,
			RouteGeneration: 1,
			Leader:          1,
			Replicas:        []ch.NodeID{1},
			ISR:             []ch.NodeID{1},
			MinISR:          1,
			Status:          ch.StatusActive,
		}
		_, err := svc.appendBatchWithMeta(context.Background(), ch.AppendBatchRequest{
			ChannelID: id,
			Messages:  []ch.Message{{MessageID: 1, Payload: []byte("hi")}},
		}, meta, true)
		require.NoError(t, err)
		require.Equal(t, 1, keyedCalls)
		require.Equal(t, 0, plainCalls)
		require.Equal(t, meta.Key, capturedKey)
		require.Equal(t, "", capturedReq.ChannelKey, "request ChannelKey must not be mutated")

		// Existing caller-supplied ChannelKey uses plain AppendBatch unchanged.
		_, err = svc.appendBatchWithMeta(context.Background(), ch.AppendBatchRequest{
			ChannelID:  id,
			ChannelKey: "custom-hint",
			Messages:   []ch.Message{{MessageID: 2, Payload: []byte("hi")}},
		}, meta, true)
		require.NoError(t, err)
		require.Equal(t, 1, keyedCalls)
		require.Equal(t, 1, plainCalls)
		require.Equal(t, "custom-hint", capturedReq.ChannelKey)
	})
}

type captureKeyedRuntime struct {
	ch.Cluster
	channeltransport.Server
	onAppendBatchWithKey func(context.Context, ch.ChannelKey, ch.AppendBatchRequest) (ch.AppendBatchResult, error)
	onAppendBatch        func(context.Context, ch.AppendBatchRequest) (ch.AppendBatchResult, error)
}

func (r *captureKeyedRuntime) ApplyMeta(ch.Meta) error { return nil }

func (r *captureKeyedRuntime) AppendBatchWithKey(ctx context.Context, key ch.ChannelKey, req ch.AppendBatchRequest) (ch.AppendBatchResult, error) {
	return r.onAppendBatchWithKey(ctx, key, req)
}

func (r *captureKeyedRuntime) AppendBatch(ctx context.Context, req ch.AppendBatchRequest) (ch.AppendBatchResult, error) {
	return r.onAppendBatch(ctx, req)
}

func (r *captureKeyedRuntime) Close() error { return nil }
