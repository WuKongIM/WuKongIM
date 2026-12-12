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

// TestDurableProgressInlineOptContract verifies failure modes for inline
// 4-voter storage on durableProgress:
//  1. 1..4 voters record monotonically with zero map allocations and exact snapshots.
//  2. Spilling to >4 voters preserves every existing inline voter's Durable/Committed
//     marks and rejects stale-authority updates.
//  3. reset() clears both inline slots and any spilled map without leaking old proofs.
func TestDurableProgressInlineOptContract(t *testing.T) {
	auth1 := AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1}
	auth2 := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1}

	var p durableProgress
	p.reset(auth1)

	allocs := testing.AllocsPerRun(200, func() {
		p.record(auth1, 1, 10, 8)
		p.record(auth1, 2, 10, 9)
		p.record(auth1, 3, 10, 7)
		p.record(auth1, 4, 12, 10)
	})
	require.Equal(t, float64(0), allocs)

	// Monotonicity: smaller values must never regress watermarks; stale auth ignored.
	p.record(auth1, 1, 5, 2)
	p.record(auth2, 1, 999, 999)
	gotAuth, durable := p.snapshot()
	require.Equal(t, auth1, gotAuth)
	require.Equal(t, map[ch.NodeID]uint64{1: 10, 2: 10, 3: 10, 4: 12}, durable)
	_, all := p.snapshotAll()
	require.Equal(t, VoterProgress{Durable: 10, Committed: 8}, all[1])
	require.Equal(t, VoterProgress{Durable: 12, Committed: 10}, all[4])

	// Spill to 5th and 6th voter must preserve voters 1..4 accurately.
	p.record(auth1, 5, 15, 14)
	p.record(auth1, 6, 16, 15)
	p.record(auth1, 2, 20, 18)
	_, allSpilled := p.snapshotAll()
	require.Len(t, allSpilled, 6)
	require.Equal(t, VoterProgress{Durable: 10, Committed: 8}, allSpilled[1])
	require.Equal(t, VoterProgress{Durable: 20, Committed: 18}, allSpilled[2])
	require.Equal(t, VoterProgress{Durable: 15, Committed: 14}, allSpilled[5])
	require.Equal(t, VoterProgress{Durable: 16, Committed: 15}, allSpilled[6])

	// Reset must clear both inline and spilled state cleanly.
	p.reset(auth2)
	gotAuth2, durable2 := p.snapshot()
	require.Equal(t, auth2, gotAuth2)
	require.Empty(t, durable2)
	p.record(auth1, 1, 100, 100)
	_, durableAfterStale := p.snapshot()
	require.Empty(t, durableAfterStale)
}

// TestOwnerTimeoutCancelNotifyOptContract verifies failure modes for zero-alloc
// InstallCancelNotify / DetachCancelNotify on ownerTimeoutContext:
//  1. Normal install + detach invokes zero wakes and allocates no Done() channel.
//  2. cancel(), owner cancellation, and timeout expiry fire the installed notify
//     callback promptly and publish exact Canceled / DeadlineExceeded errors.
//  3. Already-terminated contexts return (installed=false, alreadyDone=true).
//  4. Concurrent second installer returns (installed=false, alreadyDone=false)
//     so callers safely fall back to Done().
//  5. Concurrent cancel / expire / detach / Done() passes under -race and synctest.
func TestOwnerTimeoutCancelNotifyOptContract(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ownerCtx, cancelOwner := context.WithCancel(context.Background())
		pool := newOwnerTimeoutPool(ownerCtx, 8)
		defer func() {
			cancelOwner()
			pool.close()
		}()

		// 1. Normal install + detach allocates no Done() channel and fires no wake.
		var woke atomic.Int32
		wake := func() { woke.Add(1) }
		c1 := pool.acquire(time.Second)
		installed, alreadyDone := c1.InstallCancelNotify(wake)
		require.True(t, installed)
		require.False(t, alreadyDone)
		require.Nil(t, c1.done)

		// Second concurrent installer gets (false, false) and falls back cleanly.
		inst2, done2 := c1.InstallCancelNotify(wake)
		require.False(t, inst2)
		require.False(t, done2)

		c1.DetachCancelNotify()
		c1.cancel()
		require.EqualValues(t, 0, woke.Load())

		// 2. Already canceled context returns (false, true).
		inst3, done3 := c1.InstallCancelNotify(wake)
		require.False(t, inst3)
		require.True(t, done3)

		// 3. Timeout expiry wakes notify and sets DeadlineExceeded.
		cExp := pool.acquire(5 * time.Millisecond)
		expCh := make(chan struct{}, 1)
		instExp, doneExp := cExp.InstallCancelNotify(func() {
			select {
			case expCh <- struct{}{}:
			default:
			}
		})
		require.True(t, instExp)
		require.False(t, doneExp)
		<-expCh
		require.ErrorIs(t, cExp.Err(), context.DeadlineExceeded)
		cExp.DetachCancelNotify()
		cExp.cancel()

		// 4. Owner cancellation wakes installed notify with context.Canceled.
		cOwner := pool.acquire(time.Minute)
		ownerWake := make(chan struct{}, 1)
		instOw, doneOw := cOwner.InstallCancelNotify(func() {
			select {
			case ownerWake <- struct{}{}:
			default:
			}
		})
		require.True(t, instOw)
		require.False(t, doneOw)
		cancelOwner()
		<-ownerWake
		require.ErrorIs(t, cOwner.Err(), context.Canceled)
		cOwner.DetachCancelNotify()
		cOwner.cancel()
	})

	t.Run("concurrent_detach_vs_cancel_and_done_race_free", func(t *testing.T) {
		pool := newOwnerTimeoutPool(context.Background(), 16)
		defer pool.close()

		var wg sync.WaitGroup
		for i := 0; i < 200; i++ {
			c := pool.acquire(50 * time.Millisecond)
			wg.Add(3)
			go func() {
				defer wg.Done()
				if ok, _ := c.InstallCancelNotify(func() {}); ok {
					c.DetachCancelNotify()
				}
			}()
			go func() {
				defer wg.Done()
				c.cancel()
			}()
			go func() {
				defer wg.Done()
				<-c.Done()
			}()
			wg.Wait()
		}
	})
}
