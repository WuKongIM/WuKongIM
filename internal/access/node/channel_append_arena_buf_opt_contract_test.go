package node

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/stretchr/testify/require"
)

// TestChannelAppendStringArenaPooledBufOptContract enforces Round 23 reusable
// byte scratch buffering on channelAppendStringArena:
//  1. Multi-item channel append frames whose uninterned ClientMsgNo strings
//     exceed 256 bytes (a.total > 256) reuse a.buf across decodes so warm
//     decodeChannelAppendRequestInto incurs <= 1 alloc/op (only the single
//     immutable packed string), eliminating the throwaway []byte allocation.
//  2. Oversized a.buf (> channelAppendStringArenaMaxBytes) is dropped on release
//     so single burst frames cannot retain unbounded byte slices in sync.Pool.
func TestChannelAppendStringArenaPooledBufOptContract(t *testing.T) {
	items := make([]channelAppendItem, 12)
	for i := range items {
		items[i] = channelAppendItem{
			Timeout: 5 * time.Second,
			Command: channelappend.SendCommand{
				FromUID:     "u-arena-opt",
				DeviceID:    "dev-arena-opt",
				ChannelID:   "g-arena-opt",
				ChannelKey:  "2:g-arena-opt",
				ChannelType: 2,
				// 36 bytes * 12 = 432 bytes > 256-byte stack buffer threshold.
				ClientMsgNo: "msg-00000000-1111-2222-3333-" + strconv.Itoa(10000000+i),
				Origin:      channelappend.SendOriginClient,
			},
		}
	}
	req := channelAppendRequest{
		Target: channelappend.AuthorityTarget{
			ChannelID:    channelappend.ChannelID{ID: "g-arena-opt", Type: 2},
			ChannelKey:   "2:g-arena-opt",
			LeaderNodeID: 1,
			Epoch:        3,
			LeaderEpoch:  2,
		},
		Items: items,
	}
	wire, err := encodeChannelAppendRequest(req)
	require.NoError(t, err)

	itemsBuf := make([]channelAppendItem, len(items))
	// Warm up 2-hit string interning and arena pool.
	for i := 0; i < 6; i++ {
		decoded, err := decodeChannelAppendRequestIntoWithPool(wire, itemsBuf, true)
		require.NoError(t, err)
		require.Len(t, decoded.Items, len(items))
		for j := range decoded.Items {
			require.Equal(t, items[j].Command.ClientMsgNo, decoded.Items[j].Command.ClientMsgNo)
		}
		releaseDecodedChannelAppendPayloadLeases(decoded.Items)
	}

	allocs := testing.AllocsPerRun(100, func() {
		decoded, err := decodeChannelAppendRequestIntoWithPool(wire, itemsBuf, true)
		if err != nil {
			t.Fatal(err)
		}
		releaseDecodedChannelAppendPayloadLeases(decoded.Items)
	})
	require.LessOrEqual(t, allocs, 1.0, "warm multi-item channel append decode (>256B strings) must allocate <= 1 object/op (packed string only), got %.1f", allocs)

	// Verify oversized arena.buf is dropped on release.
	arena := borrowChannelAppendStringArena()
	arena.buf = make([]byte, 0, 16<<10)
	arena.patches = append(arena.patches, channelAppendStringPatch{})
	huge := strings.Repeat("x", 8<<10)
	require.Greater(t, len(huge), 4096)
	releaseChannelAppendStringArena(arena)
	require.Nil(t, arena.buf, "oversized channelAppendStringArena.buf must be dropped on release")
}
