package message

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/stretchr/testify/require"
)

type promiseCheckpointCommitObserver struct {
	mu       sync.Mutex
	batches  []CommitCoordinatorBatchEvent
	lanes    map[string]int
	requests atomic.Int64
}

func (o *promiseCheckpointCommitObserver) SetCommitCoordinatorQueueDepth(int) {}

func (o *promiseCheckpointCommitObserver) ObserveCommitCoordinatorBatch(event CommitCoordinatorBatchEvent) {
	o.mu.Lock()
	o.batches = append(o.batches, event)
	o.mu.Unlock()
	o.requests.Add(int64(event.Requests))
}

func (o *promiseCheckpointCommitObserver) ObserveCommitCoordinatorRequest(event CommitCoordinatorRequestEvent) {
	o.mu.Lock()
	if o.lanes == nil {
		o.lanes = make(map[string]int)
	}
	o.lanes[event.Lane]++
	o.mu.Unlock()
}

func (o *promiseCheckpointCommitObserver) assertClosedLanes(t *testing.T) {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	for lane := range o.lanes {
		switch lane {
		case commitLaneLeaderAppend, commitLaneReplicaForeground, commitLaneReplicaTrailing, commitLaneFollowerApply, commitLaneMessageAppend:
		default:
			t.Fatalf("unexpected non-canonical commit lane %q (breaks storage-metrics-summary.awk closed lane accounting)", lane)
		}
	}
}

func (o *promiseCheckpointCommitObserver) snapshot() []CommitCoordinatorBatchEvent {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]CommitCoordinatorBatchEvent, len(o.batches))
	copy(out, o.batches)
	return out
}

func (o *promiseCheckpointCommitObserver) reset() {
	o.mu.Lock()
	o.batches = nil
	clear(o.lanes)
	o.mu.Unlock()
	o.requests.Store(0)
}

// TestPromiseAndCheckpointCommitterCoalescingOptContract defines all failure
// modes for routing PromiseAuthority, PromiseAuthorityBatch, and single-item
// StoreCheckpointHWMonotonic through Engine.committer before implementation:
//  1. Concurrent ChannelStore.PromiseAuthority calls MUST flow through
//     Engine.committer and coalesce into shared physical batches (never
//     bypassing committer with parallel direct batch.Commit(true) calls).
//  2. PromiseAuthorityBatch MUST flow through Engine.committer, preserving
//     input-order duplicate evaluation, ErrStaleAuthority rejection, zero-commit
//     idempotent repeat short-circuit, durability across reopen, and zero
//     leaked active entries or background pins.
//  3. Single-item ChannelStore.StoreCheckpointHWMonotonic MUST flow through
//     Engine.committer (coalescing concurrent checkpoints, skipping no-op
//     hw <= current.HW, and surviving reopen).
//  4. Pre-canceled contexts write nothing and release locks cleanly; fallback
//     when ChannelStore.engine == nil still commits durably cleanly.
func TestPromiseAndCheckpointCommitterCoalescingOptContract(t *testing.T) {
	t.Run("promise_authority_routes_through_committer_and_coalesces", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "msgdb")
		eng, err := Open(dir)
		require.NoError(t, err)
		obs := &promiseCheckpointCommitObserver{}
		eng.ConfigureCommitCoordinator(CommitCoordinatorConfig{
			FlushWindow: 15 * time.Millisecond,
			QueueSize:   256,
			MaxRequests: 64,
			Observer:    obs,
		})

		const n = 12
		stores := make([]*ChannelStore, n)
		for i := 0; i < n; i++ {
			id := channel.ChannelID{ID: fmt.Sprintf("promise-single-%02d", i), Type: 1}
			st, err := eng.ForChannel(channel.ChannelKey(fmt.Sprintf("1:%s", id.ID)), id)
			require.NoError(t, err)
			stores[i] = st
		}

		// Launch n concurrent single-channel PromiseAuthority calls; they must
		// all enter Engine.committer and share far fewer than n physical batches.
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, n)
		promise := AuthorityPromise{ChannelEpoch: 1, LeaderTerm: 3, FenceVersion: 2}
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				errs[idx] = stores[idx].PromiseAuthority(context.Background(), promise)
			}(i)
		}
		close(start)
		wg.Wait()
		for i := 0; i < n; i++ {
			require.NoError(t, errs[i], "PromiseAuthority[%d] failed", i)
		}

		batches := obs.snapshot()
		obs.assertClosedLanes(t)
		require.NotEmpty(t, batches, "PromiseAuthority must route through Engine.committer")
		require.Equal(t, int64(n), obs.requests.Load(), "every fresh PromiseAuthority must be observed by Engine.committer")
		require.LessOrEqual(t, len(batches), 4, "concurrent PromiseAuthority calls must coalesce in Engine.committer (got %d batches)", len(batches))

		// Equal repeat must short-circuit without submitting to committer.
		obs.reset()
		for i := 0; i < n; i++ {
			require.NoError(t, stores[i].PromiseAuthority(context.Background(), promise))
		}
		require.Empty(t, obs.snapshot(), "idempotent equal PromiseAuthority must not submit to committer")

		// Stale lower promise must fail with ErrStaleAuthority without submitting.
		stale := AuthorityPromise{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1}
		require.ErrorIs(t, stores[0].PromiseAuthority(context.Background(), stale), channel.ErrStaleAuthority)
		require.Empty(t, obs.snapshot(), "stale PromiseAuthority must not submit to committer")

		// Pre-canceled context writes nothing and leaves locks unlocked.
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		higher := AuthorityPromise{ChannelEpoch: 1, LeaderTerm: 4, FenceVersion: 1}
		require.ErrorIs(t, stores[0].PromiseAuthority(canceledCtx, higher), context.Canceled)
		got, found, err := stores[0].AuthorityPromise(context.Background())
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, promise, got, "canceled PromiseAuthority must not persist higher promise")

		for _, st := range stores {
			require.NoError(t, st.Close())
		}
		metrics := eng.ChannelEntryMetricsSnapshot()
		require.Zero(t, metrics.ActiveEntries)
		require.Zero(t, metrics.OutstandingLeases)
		require.Zero(t, metrics.BackgroundPins)
		require.NoError(t, eng.Close())

		// Reopen and verify all persisted promises survived durable sync.
		reopened, err := Open(dir)
		require.NoError(t, err)
		defer reopened.Close()
		for i := 0; i < n; i++ {
			id := channel.ChannelID{ID: fmt.Sprintf("promise-single-%02d", i), Type: 1}
			st, err := reopened.ForChannel(channel.ChannelKey(fmt.Sprintf("1:%s", id.ID)), id)
			require.NoError(t, err)
			got, found, err := st.AuthorityPromise(context.Background())
			require.NoError(t, err)
			require.True(t, found)
			require.Equal(t, promise, got)
			require.NoError(t, st.Close())
		}
	})

	t.Run("promise_authority_batch_routes_through_committer_and_preserves_semantics", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "msgdb")
		eng, err := Open(dir)
		require.NoError(t, err)
		obs := &promiseCheckpointCommitObserver{}
		eng.ConfigureCommitCoordinator(CommitCoordinatorConfig{
			FlushWindow: 15 * time.Millisecond,
			QueueSize:   256,
			MaxRequests: 64,
			Observer:    obs,
		})

		s0, err := eng.ForChannel("1:batch-p0", channel.ChannelID{ID: "batch-p0", Type: 1})
		require.NoError(t, err)
		s1, err := eng.ForChannel("1:batch-p1", channel.ChannelID{ID: "batch-p1", Type: 1})
		require.NoError(t, err)
		defer s0.Close()
		defer s1.Close()

		pHigh := AuthorityPromise{ChannelEpoch: 1, LeaderTerm: 5, FenceVersion: 1}
		pLow := AuthorityPromise{ChannelEpoch: 1, LeaderTerm: 4, FenceVersion: 1}
		errs := PromiseAuthorityBatch(context.Background(), []AuthorityPromiseBatchItem{
			{Store: s0, Promise: pHigh},
			{Store: s0, Promise: pLow},
			{Store: s1, Promise: pHigh},
		})
		require.Len(t, errs, 3)
		require.NoError(t, errs[0])
		require.ErrorIs(t, errs[1], channel.ErrStaleAuthority)
		require.NoError(t, errs[2])

		batches := obs.snapshot()
		obs.assertClosedLanes(t)
		require.Len(t, batches, 1, "PromiseAuthorityBatch must route through Engine.committer as one logical request")
		require.Equal(t, int64(1), obs.requests.Load())

		// Equal repeat produces zero committer submissions.
		obs.reset()
		errs = PromiseAuthorityBatch(context.Background(), []AuthorityPromiseBatchItem{
			{Store: s0, Promise: pHigh},
			{Store: s1, Promise: pHigh},
		})
		require.NoError(t, errs[0])
		require.NoError(t, errs[1])
		require.Empty(t, obs.snapshot())

		require.NoError(t, s0.Close())
		require.NoError(t, s1.Close())
		metrics := eng.ChannelEntryMetricsSnapshot()
		require.Zero(t, metrics.ActiveEntries)
		require.Zero(t, metrics.OutstandingLeases)
		require.Zero(t, metrics.BackgroundPins)
		require.NoError(t, eng.Close())
	})

	t.Run("single_store_checkpoint_hw_monotonic_routes_through_committer_and_coalesces", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "msgdb")
		eng, err := Open(dir)
		require.NoError(t, err)
		obs := &promiseCheckpointCommitObserver{}
		eng.ConfigureCommitCoordinator(CommitCoordinatorConfig{
			FlushWindow: 15 * time.Millisecond,
			QueueSize:   256,
			MaxRequests: 64,
			Observer:    obs,
		})

		const n = 10
		stores := make([]*ChannelStore, n)
		for i := 0; i < n; i++ {
			id := channel.ChannelID{ID: fmt.Sprintf("cp-single-%02d", i), Type: 1}
			st, err := eng.ForChannel(channel.ChannelKey(fmt.Sprintf("1:%s", id.ID)), id)
			require.NoError(t, err)
			stores[i] = st
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				errs[idx] = stores[idx].StoreCheckpointHWMonotonic(context.Background(), uint64(idx+10))
			}(i)
		}
		close(start)
		wg.Wait()
		for i := 0; i < n; i++ {
			require.NoError(t, errs[i])
		}

		batches := obs.snapshot()
		obs.assertClosedLanes(t)
		require.NotEmpty(t, batches, "StoreCheckpointHWMonotonic must route through Engine.committer")
		require.Equal(t, int64(n), obs.requests.Load())
		require.LessOrEqual(t, len(batches), 4, "concurrent StoreCheckpointHWMonotonic calls must coalesce (got %d batches)", len(batches))

		// Monotonic no-op (hw <= current.HW) must not submit to committer.
		obs.reset()
		require.NoError(t, stores[0].StoreCheckpointHWMonotonic(context.Background(), 10))
		require.NoError(t, stores[0].StoreCheckpointHWMonotonic(context.Background(), 5))
		require.Empty(t, obs.snapshot())

		for _, st := range stores {
			require.NoError(t, st.Close())
		}
		require.NoError(t, eng.Close())

		// Reopen and verify checkpoints persisted.
		reopened, err := Open(dir)
		require.NoError(t, err)
		defer reopened.Close()
		for i := 0; i < n; i++ {
			id := channel.ChannelID{ID: fmt.Sprintf("cp-single-%02d", i), Type: 1}
			st, err := reopened.ForChannel(channel.ChannelKey(fmt.Sprintf("1:%s", id.ID)), id)
			require.NoError(t, err)
			cp, err := st.LoadCheckpoint()
			require.NoError(t, err)
			require.Equal(t, uint64(i+10), cp.HW)
			require.NoError(t, st.Close())
		}
	})

	t.Run("nil_committer_fallback_still_commits_durably", func(t *testing.T) {
		eng, err := engine.Open(filepath.Join(t.TempDir(), "rawdb"), engine.Options{DisableSync: true})
		require.NoError(t, err)
		mdb := NewDB(eng)
		defer mdb.Close()

		owner := &Engine{db: mdb, engine: eng}
		log, err := mdb.Channel("1:raw-ch", ChannelID{ID: "raw-ch", Type: 1})
		require.NoError(t, err)
		st := &ChannelStore{engine: owner, log: log, key: "1:raw-ch", id: channel.ChannelID{ID: "raw-ch", Type: 1}}
		defer st.Close()

		p := AuthorityPromise{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1}
		require.NoError(t, st.PromiseAuthority(context.Background(), p))
		got, ok, err := st.AuthorityPromise(context.Background())
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, p, got)

		require.NoError(t, st.StoreCheckpointHWMonotonic(context.Background(), 42))
		cp, err := st.LoadCheckpoint()
		require.NoError(t, err)
		require.Equal(t, uint64(42), cp.HW)
	})
}
