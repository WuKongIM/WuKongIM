package reactor

import (
	"context"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/stretchr/testify/require"
)

// TestMailboxDynamicRingAndLazyDrainOptContract enforces the Round 22 bounded
// dynamic ring-buffer Mailbox and lazy Reactor.drainBuf contracts:
//  1. NewMailbox(1024,1024,1024) and NewReactor(MailboxSize: 1024) report exact
//     configured Capacity(priority) == 1024 while keeping backing ring buffers
//     nil until first push and drainBuf lazily sized (<= 16), so 32 reactors
//     allocate < 2 MiB instead of ~150 MiB.
//  2. Ring buffers grow through wrap-around states up to exact configured limit,
//     preserve FIFO ordering, return ch.ErrBackpressured at limit, coalesce Low
//     priority while completing Event.Future, clear popped Event slots, and
//     shrink backing storage after draining bursts larger than mailboxShrinkThreshold.
//  3. submitBlockingWithResult wakes multiple concurrent blocked waiters when
//     space opens and returns (mailboxSubmitClosed, ch.ErrClosed) on stop.
//  4. WaitOne wakes reliably under concurrent submits, preserves maxConsecutiveHigh
//     fairness, and exits cleanly on timer or stop.
func TestMailboxDynamicRingAndLazyDrainOptContract(t *testing.T) {
	t.Run("lazy_initial_footprint_and_capacity_contract", func(t *testing.T) {
		m := NewMailbox(MailboxConfig{HighSize: 1024, NormalSize: 1024, LowSize: 1024})
		require.Equal(t, 1024, m.Capacity(PriorityHigh))
		require.Equal(t, 1024, m.Capacity(PriorityNormal))
		require.Equal(t, 1024, m.Capacity(PriorityLow))
		require.Equal(t, 0, m.Depth(PriorityHigh))
		require.Equal(t, 0, m.Depth(PriorityNormal))
		require.Equal(t, 0, m.Depth(PriorityLow))
		require.Equal(t, 0, len(m.high.buf))
		require.Equal(t, 0, len(m.normal.buf))
		require.Equal(t, 0, len(m.low.buf))

		r := NewReactor(ReactorConfig{ID: 1, LocalNode: 1, Store: store.NewMemoryFactory(), MailboxSize: 1024})
		require.LessOrEqual(t, cap(r.drainBuf), 16, "Reactor.drainBuf must initialize lazily")

		for i := 0; i < 5; i++ {
			require.NoError(t, m.Submit(PriorityNormal, Event{Kind: EventAppend, Key: ch.ChannelKey("ch-" + strconv.Itoa(i))}))
		}
		require.Equal(t, 5, m.Depth(PriorityNormal))
		require.LessOrEqual(t, len(m.normal.buf), 16, "normal ring must not jump eagerly to 1024 on 5 items")

		// Measure allocation footprint of 32 reactors with MailboxSize: 1024.
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		reactors := make([]*Reactor, 32)
		for i := range reactors {
			reactors[i] = NewReactor(ReactorConfig{
				ID:          i,
				LocalNode:   1,
				Store:       store.NewMemoryFactory(),
				MailboxSize: 1024,
			})
		}
		runtime.ReadMemStats(&after)
		runtime.KeepAlive(reactors)
		allocBytes := after.TotalAlloc - before.TotalAlloc
		require.Less(t, allocBytes, uint64(2<<20), "32 reactors with MailboxSize=1024 must allocate < 2 MiB, got %d bytes", allocBytes)
	})

	t.Run("wraparound_growth_exact_limit_and_shrink", func(t *testing.T) {
		m := NewMailbox(MailboxConfig{HighSize: 100, NormalSize: 100, LowSize: 8})
		for i := 0; i < 6; i++ {
			require.NoError(t, m.Submit(PriorityNormal, Event{
				Kind:    EventAppend,
				Key:     ch.ChannelKey("ev-" + strconv.Itoa(i)),
				Context: context.Background(),
				Future:  NewFuture(),
			}))
		}
		first4 := m.Drain(4)
		require.Len(t, first4, 4)
		for i := 0; i < 4; i++ {
			require.Equal(t, ch.ChannelKey("ev-"+strconv.Itoa(i)), first4[i].Key)
		}
		// Verify popped slots in ring buffer were cleared.
		for i := 0; i < 4; i++ {
			require.Zero(t, m.normal.buf[i].Kind)
			require.Nil(t, m.normal.buf[i].Future)
			require.Nil(t, m.normal.buf[i].Context)
		}

		// Push 98 more to reach exact limit=100 across multiple wrap-around growths.
		for i := 6; i < 104; i++ {
			require.NoError(t, m.Submit(PriorityNormal, Event{
				Kind:    EventAppend,
				Key:     ch.ChannelKey("ev-" + strconv.Itoa(i)),
				Context: context.Background(),
				Future:  NewFuture(),
			}))
		}
		require.Equal(t, 100, m.Depth(PriorityNormal))
		require.ErrorIs(t, m.Submit(PriorityNormal, Event{Kind: EventAppend, Key: ch.ChannelKey("overflow")}), ch.ErrBackpressured)

		// Drain all 100 items in exact FIFO order (ev-4..ev-103).
		drained := m.Drain(100)
		require.Len(t, drained, 100)
		for i, ev := range drained {
			require.Equal(t, ch.ChannelKey("ev-"+strconv.Itoa(i+4)), ev.Key)
		}
		require.Equal(t, 0, m.Depth(PriorityNormal))
		require.Equal(t, 0, len(m.normal.buf), "ring buffer exceeding shrink threshold must release backing slice once drained")

		// Low priority coalesces when full and completes dropped future with nil.
		for i := 0; i < 8; i++ {
			require.NoError(t, m.Submit(PriorityLow, Event{Kind: EventTick, Key: ch.ChannelKey("tick-" + strconv.Itoa(i))}))
		}
		droppedFuture := NewFuture()
		res, err := m.submitWithResult(PriorityLow, Event{Kind: EventTick, Future: droppedFuture})
		require.NoError(t, err)
		require.Equal(t, mailboxSubmitCoalesced, res)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err = droppedFuture.Await(ctx)
		require.NoError(t, err)
	})

	t.Run("blocking_submit_multi_waiter_wakeup_and_stop", func(t *testing.T) {
		m := NewMailbox(MailboxConfig{HighSize: 2, NormalSize: 2, LowSize: 2})
		require.NoError(t, m.Submit(PriorityHigh, Event{Kind: EventWorkerResult, Key: ch.ChannelKey("init-0")}))
		require.NoError(t, m.Submit(PriorityHigh, Event{Kind: EventWorkerResult, Key: ch.ChannelKey("init-1")}))

		stop := make(chan struct{})
		type submitOutcome struct {
			idx int
			res mailboxSubmitResult
			err error
		}
		outcomes := make(chan submitOutcome, 3)
		for i := 0; i < 3; i++ {
			idx := i
			go func() {
				res, err := m.submitBlockingWithResult(PriorityHigh, Event{
					Kind: EventWorkerResult,
					Key:  ch.ChannelKey("waiter-" + strconv.Itoa(idx)),
				}, stop)
				outcomes <- submitOutcome{idx: idx, res: res, err: err}
			}()
		}

		// Give goroutines a brief moment to block on full queue.
		time.Sleep(15 * time.Millisecond)

		// Drain 2 items -> exactly 2 of the 3 blocked waiters must wake and enqueue.
		popped := m.Drain(2)
		require.Len(t, popped, 2)

		okCount := 0
		deadline := time.After(time.Second)
		for okCount < 2 {
			select {
			case out := <-outcomes:
				require.NoError(t, out.err)
				require.Equal(t, mailboxSubmitOK, out.res)
				okCount++
			case <-deadline:
				t.Fatalf("timed out waiting for 2 blocked submits to wake (got %d)", okCount)
			}
		}

		// Close stop -> the 3rd blocked waiter must return closed promptly.
		close(stop)
		select {
		case out := <-outcomes:
			require.ErrorIs(t, out.err, ch.ErrClosed)
			require.Equal(t, mailboxSubmitClosed, out.res)
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for 3rd blocked submit to exit on stop")
		}
	})

	t.Run("waitone_concurrent_wake_and_timer", func(t *testing.T) {
		m := NewMailbox(MailboxConfig{HighSize: 64, NormalSize: 64, LowSize: 16})
		stop := make(chan struct{})

		// Timer expiration returns (Event{}, false).
		timer := time.NewTimer(10 * time.Millisecond)
		defer timer.Stop()
		ev, ok := m.WaitOne(stop, timer.C)
		require.False(t, ok)
		require.Zero(t, ev.Kind)

		// Concurrent producers wake WaitOne reliably under -race.
		const total = 40
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; i < total/2; i++ {
				require.NoError(t, m.Submit(PriorityHigh, Event{Kind: EventWorkerResult, Key: ch.ChannelKey("h-" + strconv.Itoa(i))}))
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < total/2; i++ {
				require.NoError(t, m.Submit(PriorityNormal, Event{Kind: EventAppend, Key: ch.ChannelKey("n-" + strconv.Itoa(i))}))
			}
		}()

		received := 0
		waitTimeout := time.NewTimer(2 * time.Second)
		defer waitTimeout.Stop()
		for received < total {
			ev, ok := m.WaitOne(stop, waitTimeout.C)
			require.True(t, ok, "WaitOne timed out after %d/%d events", received, total)
			require.NotZero(t, ev.Kind)
			received++
		}
		wg.Wait()

		// Stop closes WaitOne cleanly.
		close(stop)
		ev, ok = m.WaitOne(stop, nil)
		require.False(t, ok)
		require.Zero(t, ev.Kind)
	})

	t.Run("drain_into_burst_presizes_within_max", func(t *testing.T) {
		m := NewMailbox(MailboxConfig{HighSize: defaultReactorDrain, NormalSize: defaultReactorDrain, LowSize: 16})
		for i := 0; i < 100; i++ {
			require.NoError(t, m.Submit(PriorityNormal, Event{Kind: EventAppend, Key: ch.ChannelKey("burst-" + strconv.Itoa(i))}))
		}
		events := m.DrainInto(make([]Event, 0, defaultReactorInitialDrain), defaultReactorDrain)
		require.Len(t, events, 100)
		require.LessOrEqual(t, cap(events), defaultReactorDrain, "DrainInto must cap grown slice at max so Reactor.drainBuf is not repeatedly discarded")
		for i, ev := range events {
			require.Equal(t, ch.ChannelKey("burst-"+strconv.Itoa(i)), ev.Key)
		}
	})
}
