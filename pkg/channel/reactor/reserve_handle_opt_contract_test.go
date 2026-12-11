package reactor

import (
	"sync"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/stretchr/testify/require"
)

func (r *Reactor) hasAppendReservation(key ch.ChannelKey) bool {
	r.submitMu.Lock()
	defer r.submitMu.Unlock()
	return r.appendReservations[key] > 0
}

func TestReserveAppendHandleOptContract(t *testing.T) {
	group, err := NewGroup(Config{LocalNode: 1, Store: store.NewMemoryFactory(), ReactorCount: 4})
	require.NoError(t, err)
	t.Cleanup(func() { _ = group.Close() })

	key := ch.ChannelKey("1:reserve-handle-opt")

	t.Run("zero_value_and_idempotent_release", func(t *testing.T) {
		var zero AppendReservation
		zero.Release()
		zero.Release()

		h, err := group.ReserveAppendHandle(key)
		require.NoError(t, err)
		require.True(t, group.shardForKey(key).hasAppendReservation(key))

		h.Release()
		require.False(t, group.shardForKey(key).hasAppendReservation(key))

		// Repeated release must never underflow or panic.
		h.Release()
		require.False(t, group.shardForKey(key).hasAppendReservation(key))
	})

	t.Run("nested_and_concurrent_reservations_refcount_cleanly", func(t *testing.T) {
		h1, err := group.ReserveAppendHandle(key)
		require.NoError(t, err)
		h2, err := group.ReserveAppendHandle(key)
		require.NoError(t, err)

		h1.Release()
		require.True(t, group.shardForKey(key).hasAppendReservation(key))
		h2.Release()
		require.False(t, group.shardForKey(key).hasAppendReservation(key))

		var wg sync.WaitGroup
		for range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 200 {
					h, rErr := group.ReserveAppendHandle(key)
					require.NoError(t, rErr)
					h.Release()
					h.Release()
				}
			}()
		}
		wg.Wait()
		require.False(t, group.shardForKey(key).hasAppendReservation(key))
	})

	t.Run("legacy_closure_wrapper_remains_idempotent", func(t *testing.T) {
		rel, err := group.ReserveAppend(key)
		require.NoError(t, err)
		require.True(t, group.shardForKey(key).hasAppendReservation(key))
		rel()
		require.False(t, group.shardForKey(key).hasAppendReservation(key))
		rel()
		require.False(t, group.shardForKey(key).hasAppendReservation(key))
	})
}

func BenchmarkReserveAppendHandle(b *testing.B) {
	group, err := NewGroup(Config{LocalNode: 1, Store: store.NewMemoryFactory(), ReactorCount: 4})
	require.NoError(b, err)
	b.Cleanup(func() { _ = group.Close() })

	key := ch.ChannelKey("1:reserve-bench")

	b.Run("handle", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			h, rErr := group.ReserveAppendHandle(key)
			if rErr != nil {
				b.Fatal(rErr)
			}
			h.Release()
		}
	})

	b.Run("legacy_closure", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			rel, rErr := group.ReserveAppend(key)
			if rErr != nil {
				b.Fatal(rErr)
			}
			rel()
		}
	})
}
