package channelappend

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	"github.com/stretchr/testify/require"
)

// TestLargeRecipientPlanBackingAndFutureWaitOneOptContract verifies every
// failure mode for:
//  1. Two-tier recipientPlanBacking pooling for large groups (1,025..16,384
//     recipients, e.g. 2,048 / 4,096 / 8,192 across multi-plan 512-recipient
//     batches) with ReleasingDeliveryEnqueuer: exact recipient preservation,
//     capacity-limited subslices, concurrent out-of-order & double Release(),
//     mid-batch enqueue rejection, >16,384 overflow bypass, non-releasing
//     enqueuer isolation, and 0-alloc GC survival across runtime.GC().
//  2. Zero-Done-channel Future.WaitOne cancel notification via InstallCancelNotify
//     / DetachCancelNotify: normal completion never calls Done(), mid-flight
//     cancel wakes promptly without Done(), already-canceled returns immediately,
//     rejected InstallCancelNotify falls back to Done(), and pooled waiters
//     never leak stale signals across subsequent WaitOne calls under -race.
func TestLargeRecipientPlanBackingAndFutureWaitOneOptContract(t *testing.T) {
	ev := CommittedEnvelope{
		MessageID:   901,
		MessageSeq:  42,
		ChannelID:   "g-large-pool",
		ChannelType: 2,
		FromUID:     "u0",
		Payload:     []byte("large-group-msg"),
	}

	t.Run("large_group_multiplan_out_of_order_release_and_error", func(t *testing.T) {
		for _, count := range []int{2048, 4096, 8192} {
			recs := make([]Recipient, count)
			for i := range recs {
				recs[i] = Recipient{UID: fmt.Sprintf("lg-%05d", i)}
			}
			enq := &releasingTestEnqueuer{deferRelease: true}
			ports := commitPorts{
				recipientAuthorityResolver: writePathOptAuthorityResolver{slots: 16},
				deliveryEnqueuer:           enq,
				recipientBatchSize:         512,
			}
			_, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, recs, ports)
			require.NoError(t, err)
			wantPlans := (count + 511) / 512
			require.Len(t, enq.held, wantPlans)
			seen := 0
			for _, plan := range enq.held {
				require.NotNil(t, plan.Releaser)
				seen += plan.RecipientCount()
			}
			require.Equal(t, count, seen)

			var wg sync.WaitGroup
			for i := len(enq.held) - 1; i >= 0; i-- {
				p := enq.held[i]
				wg.Add(1)
				go func() {
					defer wg.Done()
					p.Release()
					p.Release() // idempotent
				}()
			}
			wg.Wait()
		}

		// Mid-batch enqueue failure on 4096 recipients keeps accepted plans intact.
		recs4096 := make([]Recipient, 4096)
		for i := range recs4096 {
			recs4096[i] = Recipient{UID: fmt.Sprintf("err-%05d", i)}
		}
		enqErr := &releasingTestEnqueuer{deferRelease: true, failOnCall: 3}
		portsErr := commitPorts{
			recipientAuthorityResolver: writePathOptAuthorityResolver{slots: 16},
			deliveryEnqueuer:           enqErr,
			recipientBatchSize:         512,
		}
		_, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, recs4096, portsErr)
		require.Error(t, err)
		require.Len(t, enqErr.held, 2)
		for _, p := range enqErr.held {
			for _, tb := range p.Targets {
				for _, r := range tb.Recipients {
					require.NotEmpty(t, r.UID)
				}
			}
			p.Release()
		}

		// Overflow > 16,384 bypasses large tier cleanly without panic or pool retention.
		overflow := make([]Recipient, 17000)
		for i := range overflow {
			overflow[i] = Recipient{UID: fmt.Sprintf("ov-%05d", i)}
		}
		enqOv := &releasingTestEnqueuer{}
		portsOv := commitPorts{
			recipientAuthorityResolver: writePathOptAuthorityResolver{slots: 16},
			deliveryEnqueuer:           enqOv,
			recipientBatchSize:         512,
		}
		_, err = dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, overflow, portsOv)
		require.NoError(t, err)

		// Non-releasing retaining enqueuer receives Releaser==nil with zero aliasing.
		retaining := &retainingNonReleasingEnqueuer{}
		portsRetain := commitPorts{
			recipientAuthorityResolver: writePathOptAuthorityResolver{slots: 8},
			deliveryEnqueuer:           retaining,
			recipientBatchSize:         512,
		}
		recs2048A := make([]Recipient, 2048)
		recs2048B := make([]Recipient, 2048)
		for i := range recs2048A {
			recs2048A[i] = Recipient{UID: fmt.Sprintf("ret-a-%04d", i)}
			recs2048B[i] = Recipient{UID: fmt.Sprintf("ret-b-%04d", i)}
		}
		_, err = dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, recs2048A, portsRetain)
		require.NoError(t, err)
		_, err = dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, recs2048B, portsRetain)
		require.NoError(t, err)
		require.Len(t, retaining.plans, 8)
		for i := 0; i < 4; i++ {
			require.Nil(t, retaining.plans[i].Releaser)
			require.Equal(t, byte('a'), retaining.plans[i].Targets[0].Recipients[0].UID[4])
		}
	})

	t.Run("large_group_zero_alloc_across_gc", func(t *testing.T) {
		if raceEnabled {
			t.Skip("sync.Pool / race instrumentation distorts alloc counts under -race")
		}
		ports := commitPorts{
			recipientAuthorityResolver: writePathOptAuthorityResolver{slots: 16},
			deliveryEnqueuer:           nopReleasingTestEnqueuer{},
			recipientBatchSize:         512,
		}
		for _, count := range []int{4096, 8192} {
			recs := make([]Recipient, count)
			for i := range recs {
				recs[i] = Recipient{UID: fmt.Sprintf("gc-%05d", i)}
			}
			// Warm up both recipientDispatchScratch large tier and recipientPlanBacking large tier.
			for i := 0; i < 4; i++ {
				_, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, recs, ports)
				require.NoError(t, err)
			}
			// Force GC twice to verify the large-tier backing survives GC.
			runtime.GC()
			runtime.GC()
			allocs := testing.AllocsPerRun(50, func() {
				if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, recs, ports); err != nil {
					t.Fatalf("dispatch(%d) error: %v", count, err)
				}
			})
			require.Zero(t, allocs, "large-group (%d recipients) dispatch with releasing enqueuer must stay 0 allocs across GC", count)
		}
	})

	t.Run("future_wait_one_cancel_notify_failure_modes", func(t *testing.T) {
		// 1. Normal completion uses InstallCancelNotify -> DetachCancelNotify without Done().
		strict := newStrictFutureCancelNotifyCtx()
		f := newFuture(1)
		go func() {
			time.Sleep(2 * time.Millisecond)
			f.completeItem(0, SendBatchItemResult{Result: SendResult{MessageID: 11, MessageSeq: 1, Reason: ReasonSuccess}})
		}()
		res, err := f.WaitOne(strict)
		require.NoError(t, err)
		require.Equal(t, uint64(11), res.Result.MessageID)
		require.Zero(t, strict.doneCalls.Load(), "WaitOne must not touch ctx.Done() when InstallCancelNotify succeeds")
		require.Equal(t, int32(1), strict.installCalls.Load())
		require.Equal(t, int32(1), strict.detachCalls.Load())

		// 2. Mid-flight cancel wakes WaitOne promptly without touching Done().
		strictCancel := newStrictFutureCancelNotifyCtx()
		fCancel := newFuture(1)
		go func() {
			time.Sleep(2 * time.Millisecond)
			strictCancel.cancel(context.DeadlineExceeded)
		}()
		_, err = fCancel.WaitOne(strictCancel)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Zero(t, strictCancel.doneCalls.Load())
		require.Equal(t, int32(1), strictCancel.detachCalls.Load())

		// 3. Already-canceled context returns immediately without Done().
		strictAlready := newStrictFutureCancelNotifyCtx()
		strictAlready.cancel(context.Canceled)
		fAlready := newFuture(1)
		_, err = fAlready.WaitOne(strictAlready)
		require.ErrorIs(t, err, context.Canceled)
		require.Zero(t, strictAlready.doneCalls.Load())

		// 4. Rejected InstallCancelNotify (false, false) falls back cleanly to Done().
		fallbackParent, fallbackCancel := context.WithCancel(context.Background())
		rejectCtx := &rejectFutureCancelNotifyCtx{Context: fallbackParent}
		fFallback := newFuture(1)
		go func() {
			time.Sleep(2 * time.Millisecond)
			fallbackCancel()
		}()
		_, err = fFallback.WaitOne(rejectCtx)
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, int32(1), rejectCtx.installCalls.Load())

		// 5. Concurrent WaitOne + complete + cancel stress under -race (no stale waiter signals).
		var wg sync.WaitGroup
		for i := 0; i < 32; i++ {
			idx := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				for round := 0; round < 10; round++ {
					ctx := newStrictFutureCancelNotifyCtx()
					fut := newFuture(1)
					if (idx+round)%2 == 0 {
						go func() {
							fut.completeItem(0, SendBatchItemResult{Result: SendResult{MessageID: uint64(round + 1), Reason: ReasonSuccess}})
						}()
						go func() {
							ctx.cancel(context.Canceled)
						}()
						_, _ = fut.WaitOne(ctx)
					} else {
						go func() {
							fut.completeItem(0, SendBatchItemResult{Result: SendResult{MessageID: uint64(round + 1), Reason: ReasonSuccess}})
						}()
						got, werr := fut.WaitOne(ctx)
						require.NoError(t, werr)
						require.Equal(t, ReasonSuccess, got.Result.Reason)
					}
					require.Zero(t, ctx.doneCalls.Load())
				}
			}()
		}
		wg.Wait()
	})
}

type strictFutureCancelNotifyCtx struct {
	mu           sync.Mutex
	err          error
	notify       func()
	doneCalls    atomic.Int32
	installCalls atomic.Int32
	detachCalls  atomic.Int32
}

func newStrictFutureCancelNotifyCtx() *strictFutureCancelNotifyCtx {
	return &strictFutureCancelNotifyCtx{}
}

func (c *strictFutureCancelNotifyCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *strictFutureCancelNotifyCtx) Value(any) any               { return nil }
func (c *strictFutureCancelNotifyCtx) Done() <-chan struct{} {
	c.doneCalls.Add(1)
	ch := make(chan struct{})
	close(ch)
	return ch
}
func (c *strictFutureCancelNotifyCtx) Err() error {
	c.mu.Lock()
	err := c.err
	c.mu.Unlock()
	return err
}
func (c *strictFutureCancelNotifyCtx) InstallCancelNotify(notify func()) (bool, bool) {
	c.installCalls.Add(1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return false, true
	}
	if c.notify != nil {
		c.mu.Unlock()
		return false, false
	}
	c.notify = notify
	c.mu.Unlock()
	return true, false
}
func (c *strictFutureCancelNotifyCtx) DetachCancelNotify() {
	c.detachCalls.Add(1)
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}
func (c *strictFutureCancelNotifyCtx) cancel(err error) {
	if err == nil {
		err = errors.New("canceled")
	}
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	fn := c.notify
	c.notify = nil
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

type rejectFutureCancelNotifyCtx struct {
	context.Context
	installCalls atomic.Int32
}

func (c *rejectFutureCancelNotifyCtx) InstallCancelNotify(func()) (bool, bool) {
	c.installCalls.Add(1)
	return false, false
}

func (c *rejectFutureCancelNotifyCtx) DetachCancelNotify() {}

func BenchmarkDispatchLargeGroupWithReleasingEnqueuer(b *testing.B) {
	ev := CommittedEnvelope{
		MessageID:   88,
		MessageSeq:  8,
		ChannelID:   "g-large-bench",
		ChannelType: 2,
		FromUID:     "u0",
		Payload:     []byte("group-msg"),
	}
	ports := commitPorts{
		recipientAuthorityResolver: writePathOptAuthorityResolver{slots: 16},
		deliveryEnqueuer:           nopReleasingTestEnqueuer{},
		recipientBatchSize:         512,
	}
	for _, n := range []int{2048, 4096, 8192} {
		recs := make([]Recipient, n)
		for i := range recs {
			recs[i] = Recipient{UID: fmt.Sprintf("u-%05d", i)}
		}
		b.Run(fmt.Sprintf("recipients=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, recs, ports); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
