package store

import (
	"context"
	"fmt"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

func makeLeaderBatchTestItems(t testing.TB, prefix string, n int, class AppendClass) []AppendLeaderBatchItem {
	t.Helper()
	items := make([]AppendLeaderBatchItem, n)
	for i := 0; i < n; i++ {
		chID := fmt.Sprintf("%s-%03d", prefix, i)
		rec := ch.Record{
			ID:                uint64(class)*100000 + uint64(i+1),
			Epoch:             1,
			ClientMsgNo:       fmt.Sprintf("c-%s-%d", prefix, i),
			FromUID:           "u1",
			ServerTimestampMS: 1,
			Payload:           []byte("leader-bg-payload"),
			SizeBytes:         len("leader-bg-payload"),
		}
		manifest, _, ok := ch.SealProposalManifest(ch.ProposalManifest{
			Version:      ch.ProposalManifestVersion,
			ChannelEpoch: 1,
			LeaderTerm:   1,
			FenceVersion: 1,
			CommandID:    ch.CommandID{byte(class), byte(i + 1), 1},
			BaseOffset:   0,
			LastOffset:   1,
		}, []ch.Record{rec})
		require.True(t, ok)
		items[i] = AppendLeaderBatchItem{
			ChannelKey: ch.ChannelKey("2:" + chID),
			ChannelID:  ch.ChannelID{ID: chID, Type: 2},
			Request: AppendLeaderRequest{
				Records:            []ch.Record{rec},
				Class:              class,
				Committed:          1,
				ExactBaseOffset:    true,
				ExpectedBaseOffset: 0,
				Proposal:           manifest,
			},
		}
	}
	return items
}

// TestLeaderBatchBgScratchIsolationOptContract verifies Round 21 Layer-4
// foreground/background scratch isolation in MessageDBFactory.AppendLeaderBatchInto:
//  1. 128-item AppendClassTrailing batch recycles into bgLeaderBatchScratchFree
//     (<= maxPooledLeaderBatchBgFree) without populating foreground
//     leaderBatchScratchFree.
//  2. Subsequent 8-item AppendClassLeaderQuorum batch recycles into
//     leaderBatchScratchFree without inheriting 128-item background capacities.
//  3. Close() drains both leaderBatchScratchFree and bgLeaderBatchScratchFree.
func TestLeaderBatchBgScratchIsolationOptContract(t *testing.T) {
	factory := NewMessageDBFactory(t.TempDir())
	defer factory.Close()

	bgItems := makeLeaderBatchTestItems(t, "lbbg", 128, AppendClassTrailing)
	var bgDst [128]AppendLeaderBatchResult
	bgRes := factory.AppendLeaderBatchInto(context.Background(), bgItems, bgDst[:0])
	require.Len(t, bgRes, 128)
	for i := range bgRes {
		require.NoError(t, bgRes[i].Err)
		require.Equal(t, AppendOutcomeDurable, bgRes[i].Outcome)
	}

	factory.leaderBatchScratchMu.Lock()
	fgFree := len(factory.leaderBatchScratchFree)
	bgFree := len(factory.bgLeaderBatchScratchFree)
	var bgPtr *appendLeaderBatchScratch
	if bgFree > 0 {
		bgPtr = factory.bgLeaderBatchScratchFree[bgFree-1]
	}
	factory.leaderBatchScratchMu.Unlock()
	require.Equal(t, 0, fgFree, "trailing AppendLeaderBatchInto must not populate foreground freelist")
	require.Equal(t, 1, bgFree)
	require.GreaterOrEqual(t, cap(bgPtr.keyItems), 128)

	fgItems := makeLeaderBatchTestItems(t, "lbfg", 8, AppendClassLeaderQuorum)
	var fgDst [16]AppendLeaderBatchResult
	fgRes := factory.AppendLeaderBatchInto(context.Background(), fgItems, fgDst[:0])
	require.Len(t, fgRes, 8)
	for i := range fgRes {
		require.NoError(t, fgRes[i].Err)
		require.Equal(t, AppendOutcomeDurable, fgRes[i].Outcome)
	}

	factory.leaderBatchScratchMu.Lock()
	fgFreeAfter := len(factory.leaderBatchScratchFree)
	bgFreeAfter := len(factory.bgLeaderBatchScratchFree)
	var fgPtr *appendLeaderBatchScratch
	if fgFreeAfter > 0 {
		fgPtr = factory.leaderBatchScratchFree[fgFreeAfter-1]
	}
	factory.leaderBatchScratchMu.Unlock()
	require.Equal(t, 1, fgFreeAfter)
	require.Equal(t, 1, bgFreeAfter)
	require.NotSame(t, bgPtr, fgPtr)
	require.Less(t, cap(fgPtr.keyItems), 128, "foreground scratch must not inherit 128-item background capacity")

	for i := 0; i < maxPooledLeaderBatchBgFree+4; i++ {
		factory.releaseAppendLeaderBatchScratchFor(true, &appendLeaderBatchScratch{})
	}
	factory.leaderBatchScratchMu.Lock()
	require.Equal(t, maxPooledLeaderBatchBgFree, len(factory.bgLeaderBatchScratchFree))
	factory.leaderBatchScratchMu.Unlock()

	require.NoError(t, factory.Close())
	factory.leaderBatchScratchMu.Lock()
	require.Nil(t, factory.leaderBatchScratchFree)
	require.Nil(t, factory.bgLeaderBatchScratchFree)
	factory.leaderBatchScratchMu.Unlock()
}
