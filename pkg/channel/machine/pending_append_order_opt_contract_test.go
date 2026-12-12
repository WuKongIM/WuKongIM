package machine

import (
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

// TestPendingAppendOrderInlineOptContract verifies failure modes for inline
// PendingAppendOrder storage on ChannelState:
//  1. 1-2 pending appends incur zero heap allocations on append/remove cycles.
//  2. Spilling >2 pending appends preserves exact FIFO order and supports
//     arbitrary cancellation/removal at head, middle, and tail.
//  3. Zero-initialized ChannelState (nil PendingAppendOrder) falls back to the
//     inline backing array cleanly on first append.
func TestPendingAppendOrderInlineOptContract(t *testing.T) {
	t.Run("zero_alloc_within_inline_capacity", func(t *testing.T) {
		s := NewChannelState("1:c1", 1, 1)
		// Warm once and verify repeated 1-2 op cycles allocate 0.
		s.appendPendingAppendOrder(1)
		s.removePendingAppendOrder([]ch.OpID{1})
		allocs := testing.AllocsPerRun(200, func() {
			s.appendPendingAppendOrder(10)
			s.appendPendingAppendOrder(20)
			s.removePendingAppendOrder([]ch.OpID{10})
			s.removePendingAppendOrder([]ch.OpID{20})
		})
		require.Equal(t, float64(0), allocs)
		require.Empty(t, s.PendingAppendOrder)
	})

	t.Run("spill_order_and_partial_removal", func(t *testing.T) {
		s := &ChannelState{PendingAppends: make(map[ch.OpID]*AppendWaiter)}
		for _, id := range []ch.OpID{1, 2, 3, 4, 5, 2} {
			s.appendPendingAppendOrder(id)
		}
		require.Equal(t, []ch.OpID{1, 2, 3, 4, 5}, s.PendingAppendOrder)
		s.removePendingAppendOrder([]ch.OpID{3, 1})
		require.Equal(t, []ch.OpID{2, 4, 5}, s.PendingAppendOrder)
		s.removePendingAppendOrder([]ch.OpID{5})
		require.Equal(t, []ch.OpID{2, 4}, s.PendingAppendOrder)
		s.removePendingAppendOrder([]ch.OpID{2, 4})
		require.Empty(t, s.PendingAppendOrder)
	})
}
