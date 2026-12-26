package store

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestLeaderBatchBgScratchCapOptContract ensures MessageDBFactory retains at
// least 16 concurrent trailing background append scratch buffers without
// overflowing or polluting foreground leaderBatchScratchFree.
func TestLeaderBatchBgScratchCapOptContract(t *testing.T) {
	require.GreaterOrEqual(t, maxPooledLeaderBatchBgFree, 16)

	factory := NewMessageDBFactory(t.TempDir())
	defer factory.Close()

	held := make([]*appendLeaderBatchScratch, 16)
	for i := range held {
		held[i] = factory.borrowAppendLeaderBatchScratchFor(true)
	}
	for _, sc := range held {
		factory.releaseAppendLeaderBatchScratchFor(true, sc)
	}
	factory.leaderBatchScratchMu.Lock()
	bgLen := len(factory.bgLeaderBatchScratchFree)
	fgLen := len(factory.leaderBatchScratchFree)
	factory.leaderBatchScratchMu.Unlock()
	require.Equal(t, 16, bgLen)
	require.Equal(t, 0, fgLen)
}
