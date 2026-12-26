package channels

import (
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/stretchr/testify/require"
)

// TestQuorumTransportBgScratchCapOptContract ensures follower RPC background
// decode/response scratch pooling retains at least 16 concurrent background
// batches without overflowing or polluting foreground free slots.
func TestQuorumTransportBgScratchCapOptContract(t *testing.T) {
	require.GreaterOrEqual(t, maxPooledQuorumExchangeBgFree, 16)

	var pool quorumExchangeScratchPool
	held := make([]*quorumExchangeHandlerScratch, 16)
	for i := range held {
		held[i] = pool.borrowFor(replication.ExchangePriorityBackground)
	}
	for _, sc := range held {
		pool.releaseFor(replication.ExchangePriorityBackground, sc)
	}
	pool.mu.Lock()
	bgLen := len(pool.bgFree)
	fgLen := len(pool.free)
	pool.mu.Unlock()
	require.Equal(t, 16, bgLen)
	require.Equal(t, 0, fgLen)
}
