package replication

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

// TestCancelHubContextOptContract verifies all failure modes for CancelHubContext
// used by worker.Pool / startDurableRoundInternal:
//  1. Mirrors parent Deadline, Done, Err, and Value accurately.
//  2. Canceling parent cancels every concurrently registered durableRound.
//  3. Normal round completion unlinks cleanly, allows recycling, and allocates 0
//     objects for cancellation registration/unregistration.
//  4. Registering on an already-canceled hub rejects immediately.
//  5. Calling stop() detaches cleanly from parent (synctest-verified zero leaks)
//     and repeated stop() calls are idempotent.
func TestCancelHubContextOptContract(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type ctxKey struct{}
		deadline := time.Now().Add(5 * time.Second)
		parentBase, cancelBase := context.WithDeadline(context.WithValue(context.Background(), ctxKey{}, "val"), deadline)
		defer cancelBase()

		hubCtx, stop := NewCancelHubContext(parentBase)
		defer stop()

		gotDeadline, ok := hubCtx.Deadline()
		require.True(t, ok)
		require.Equal(t, deadline, gotDeadline)
		require.Equal(t, "val", hubCtx.Value(ctxKey{}))
		require.NoError(t, hubCtx.Err())

		// Register multiple concurrent rounds on the same hub and verify parent cancel wakes all.
		const rounds = 4
		var canceled atomic.Int32
		var wg sync.WaitGroup
		wg.Add(rounds)
		for i := 0; i < rounds; i++ {
			disp := &blockingCancelTestDispatcher{}
			err := startDurableRound(hubCtx, 1, []ch.NodeID{1, 2, 3}, 2, durableProposal{
				channelKey: "2:hub-cancel",
				first:      1,
				last:       1,
				manifest:   ch.ProposalManifest{BaseOffset: 0, LastOffset: 1},
			}, disp, nil, func(_ durableRoundResult, err error) {
				defer wg.Done()
				if err == context.Canceled {
					canceled.Add(1)
				}
			})
			require.NoError(t, err)
		}

		cancelBase()
		wg.Wait()
		require.Equal(t, int32(rounds), canceled.Load())
		require.ErrorIs(t, hubCtx.Err(), context.Canceled)

		// Registering after cancellation fails fast before round creation.
		disp := &blockingCancelTestDispatcher{}
		err := startDurableRound(hubCtx, 1, []ch.NodeID{1, 2, 3}, 2, durableProposal{
			channelKey: "2:hub-after-cancel",
			first:      1,
			last:       1,
			manifest:   ch.ProposalManifest{BaseOffset: 0, LastOffset: 1},
		}, disp, nil, func(durableRoundResult, error) {
			t.Fatal("callback must not run when startDurableRound rejects canceled ctx")
		})
		require.ErrorIs(t, err, context.Canceled)

		// Idempotent stop.
		stop()
		stop()
	})
}

func TestCancelHubContextUnregisterAndZeroAlloc(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	hubCtx, stop := NewCancelHubContext(parent)
	defer stop()

	hub, ok := hubCtx.(*cancelHubContext)
	require.True(t, ok)

	r := acquireDurableRound()
	defer recycleDurableRound(r)

	allocs := testing.AllocsPerRun(500, func() {
		require.True(t, hub.registerRound(r))
		require.True(t, hub.unregisterRound(r))
	})
	require.Equal(t, 0.0, allocs, "hub register/unregister must allocate 0 objects")
}

type blockingCancelTestDispatcher struct{}

func (d *blockingCancelTestDispatcher) submitLocal(_ context.Context, _ durableProposal, _ func(durabilityCompletion)) error {
	return nil
}

func (d *blockingCancelTestDispatcher) submitReplica(_ context.Context, _ ch.NodeID, _ durableProposal, _ func(durabilityCompletion)) error {
	return nil
}
