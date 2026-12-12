package channels

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

// TestChannelMetaApplyShardInlineOptContract verifies all failure modes for the
// inline single-slot + lazy-channel channelMetaApplyShard optimization:
//  1. Uncontended acquire/release incurs zero allocations (no map, no chan).
//  2. Same-Channel contention on the inline slot lazily allocates a wakeup chan,
//     blocks the second caller until release, and respects bounded non-waiting
//     and deadline-expired cancellations without disturbing the active owner.
//  3. Distinct concurrent Channels on one shard spill cleanly to the map,
//     preserve per-Channel mutual exclusion, and reset active map to nil when idle.
//  4. High-concurrency mixed contention passes cleanly under -race.
func TestChannelMetaApplyShardInlineOptContract(t *testing.T) {
	idA := ch.ChannelID{ID: "ch-a", Type: 1}
	idB := ch.ChannelID{ID: "ch-b", Type: 1}
	idC := ch.ChannelID{ID: "ch-c", Type: 2}

	t.Run("uncontended_zero_alloc", func(t *testing.T) {
		var shard channelMetaApplyShard
		allocs := testing.AllocsPerRun(200, func() {
			if !shard.acquire(context.Background(), idA, false, false) {
				t.Fatal("acquire failed")
			}
			shard.release(idA)
		})
		require.Equal(t, float64(0), allocs)
		require.False(t, shard.hasSingle)
		require.Nil(t, shard.singleDone)
		require.Nil(t, shard.active)
	})

	t.Run("same_channel_contention_and_bounded_cancel", func(t *testing.T) {
		var shard channelMetaApplyShard
		require.True(t, shard.acquire(context.Background(), idA, false, false))

		// Bounded non-waiting call yields immediately.
		require.False(t, shard.acquire(context.Background(), idA, true, false))

		// Bounded call with tight deadline fails without stealing ownership.
		shortCtx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
		defer cancel()
		require.False(t, shard.acquire(shortCtx, idA, true, true))

		// Blocking waiter acquires immediately once owner releases.
		acquired := make(chan struct{})
		go func() {
			if shard.acquire(context.Background(), idA, false, false) {
				close(acquired)
				shard.release(idA)
			}
		}()
		time.Sleep(5 * time.Millisecond)
		shard.release(idA)
		select {
		case <-acquired:
		case <-time.After(time.Second):
			t.Fatal("waiter did not wake after inline release")
		}
	})

	t.Run("distinct_channel_spill_and_idle_cleanup", func(t *testing.T) {
		var shard channelMetaApplyShard
		require.True(t, shard.acquire(context.Background(), idA, false, false))
		require.True(t, shard.acquire(context.Background(), idB, false, false))
		require.True(t, shard.acquire(context.Background(), idC, false, false))
		require.NotNil(t, shard.active)

		// Contending on idA (migrated from inline) blocks until idA releases.
		wokeA := make(chan struct{})
		go func() {
			if shard.acquire(context.Background(), idA, false, false) {
				close(wokeA)
				shard.release(idA)
			}
		}()
		time.Sleep(5 * time.Millisecond)
		shard.release(idB)
		select {
		case <-wokeA:
			t.Fatal("releasing idB must not wake idA waiter")
		default:
		}
		shard.release(idA)
		select {
		case <-wokeA:
		case <-time.After(time.Second):
			t.Fatal("releasing idA did not wake waiter")
		}
		shard.release(idC)

		// Once all owners finish, both inline and map state must be clean/nil.
		shard.Lock()
		hasSingle := shard.hasSingle
		activeNil := shard.active == nil
		shard.Unlock()
		require.False(t, hasSingle)
		require.True(t, activeNil)
	})

	t.Run("concurrent_stress_race_free", func(t *testing.T) {
		var shard channelMetaApplyShard
		ids := []ch.ChannelID{idA, idB, idC}
		var activeCount [3]atomic.Int32
		var wg sync.WaitGroup
		for g := 0; g < 16; g++ {
			idx := g % len(ids)
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 80; i++ {
					id := ids[(idx+i)%len(ids)]
					slotIdx := (idx + i) % len(ids)
					require.True(t, shard.acquire(context.Background(), id, false, false))
					require.EqualValues(t, 1, activeCount[slotIdx].Add(1))
					activeCount[slotIdx].Add(-1)
					shard.release(id)
				}
			}()
		}
		wg.Wait()
		shard.Lock()
		require.False(t, shard.hasSingle)
		require.Nil(t, shard.active)
		shard.Unlock()
	})
}
