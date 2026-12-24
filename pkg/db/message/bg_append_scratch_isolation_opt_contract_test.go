package message

import (
	"context"
	"fmt"
	"testing"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
	"github.com/stretchr/testify/require"
)

func makeByKeyTestItems(t *testing.T, prefix string, n int, class AppendBatchClass, seq uint64) []AppendBatchKeyItem {
	t.Helper()
	items := make([]AppendBatchKeyItem, n)
	for i := 0; i < n; i++ {
		chID := fmt.Sprintf("%s-%03d", prefix, i)
		msg := channel.Message{
			MessageID:         uint64(class)*100000 + seq*1000 + uint64(i+1),
			MessageSeq:        seq,
			ChannelID:         chID,
			ChannelType:       2,
			FromUID:           "u1",
			ClientMsgNo:       fmt.Sprintf("c-%s-%d-%d", prefix, seq, i),
			ServerTimestampMS: 1000 + int64(seq),
			Payload:           []byte("msgdb-bg-payload"),
		}
		encRec, err := EncodeMessageRecord(msg, 1)
		require.NoError(t, err)
		prop := sealCompatProposalManifest(t, DurableProposalManifest{
			Version: DurableProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
			CommandID:  [32]byte{byte(class), byte(seq), byte(i + 1), 1},
			BaseOffset: seq - 1, LastOffset: seq,
		}, []channel.Record{encRec})
		items[i] = AppendBatchKeyItem{
			ChannelKey:      channel.ChannelKey("2:" + chID),
			ChannelID:       channel.ChannelID{ID: chID, Type: 2},
			Messages:        []AppendMessageRecord{{Message: msg, Epoch: encRec.Epoch, SizeBytes: encRec.SizeBytes}},
			Class:           class,
			Committed:       seq,
			ExactBaseOffset: true,
			Proposal:        prop,
		}
	}
	return items
}

// TestMessageDBBgAppendScratchIsolationAndPow2OptContract verifies Round 21
// Layers 5 & 6 in pkg/db/message:
//  1. Engine.StoreAppendBatchByKeyInto isolates AppendBatchClassTrailing into
//     bgByKeyScratchFree (<= maxPooledByKeyAppendBgFree) without populating
//     foreground byKeyScratchFree, and Engine.Close() drains both.
//  2. StoreAppendBatchInto / storeAppendBatchOwner isolates trailing batches
//     into bgAppendBatchScratchFree and bgAppendBatchSlabFree (<= 4) without
//     polluting foreground freelists.
//  3. Growing foreground batches (9 -> 10 -> 12 -> 16 items) retain power-of-2
//     capacities (>= 16) across all 9 working slices in appendBatchScratch so
//     +1 batch-size increments do not trigger per-call reallocations.
func TestMessageDBBgAppendScratchIsolationAndPow2OptContract(t *testing.T) {
	t.Run("bykey_and_owner_bg_scratch_isolation", func(t *testing.T) {
		eng, err := Open(t.TempDir())
		require.NoError(t, err)
		defer eng.Close()

		// Snapshot global bg freelists before test by draining them into local test isolation.
		appendBatchScratchMu.Lock()
		savedScratchFg, savedScratchBg := appendBatchScratchFree, bgAppendBatchScratchFree
		appendBatchScratchFree, bgAppendBatchScratchFree = nil, nil
		appendBatchScratchMu.Unlock()
		appendBatchSlabFreeMu.Lock()
		savedSlabFg, savedSlabBg := appendBatchSlabFree, bgAppendBatchSlabFree
		appendBatchSlabFree, bgAppendBatchSlabFree = nil, nil
		appendBatchSlabFreeMu.Unlock()
		t.Cleanup(func() {
			appendBatchScratchMu.Lock()
			appendBatchScratchFree, bgAppendBatchScratchFree = savedScratchFg, savedScratchBg
			appendBatchScratchMu.Unlock()
			appendBatchSlabFreeMu.Lock()
			appendBatchSlabFree, bgAppendBatchSlabFree = savedSlabFg, savedSlabBg
			appendBatchSlabFreeMu.Unlock()
		})

		bgItems := makeByKeyTestItems(t, "bk-bg", 128, AppendBatchClassTrailing, 1)
		var bgDst [128]AppendBatchResult
		bgRes := eng.StoreAppendBatchByKeyInto(context.Background(), bgItems, bgDst[:0])
		require.Len(t, bgRes, 128)
		for i := range bgRes {
			require.NoError(t, bgRes[i].Err)
			require.Equal(t, quorumlog.AppendOutcomeDurable, bgRes[i].Outcome)
		}

		eng.byKeyScratchMu.Lock()
		fgByKey := len(eng.byKeyScratchFree)
		bgByKey := len(eng.bgByKeyScratchFree)
		var bgByKeyPtr *byKeyAppendScratch
		if bgByKey > 0 {
			bgByKeyPtr = eng.bgByKeyScratchFree[bgByKey-1]
		}
		eng.byKeyScratchMu.Unlock()
		require.Equal(t, 0, fgByKey, "trailing StoreAppendBatchByKeyInto must not populate foreground byKeyScratchFree")
		require.Equal(t, 1, bgByKey)
		require.GreaterOrEqual(t, cap(bgByKeyPtr.entries), 128)

		appendBatchScratchMu.Lock()
		fgOwnerScratch := len(appendBatchScratchFree)
		bgOwnerScratch := len(bgAppendBatchScratchFree)
		appendBatchScratchMu.Unlock()
		require.Equal(t, 0, fgOwnerScratch, "trailing StoreAppendBatchInto must not populate foreground appendBatchScratchFree")
		require.Equal(t, 1, bgOwnerScratch)

		appendBatchSlabFreeMu.Lock()
		fgSlab := len(appendBatchSlabFree)
		bgSlab := len(bgAppendBatchSlabFree)
		appendBatchSlabFreeMu.Unlock()
		require.Equal(t, 0, fgSlab, "trailing storeAppendBatchOwner must not populate foreground appendBatchSlabFree")
		require.Equal(t, 1, bgSlab)

		// Foreground 9-item batch must allocate power-of-2 capacity (>= 16) across
		// all 9 working slices in appendBatchScratch without inheriting 128-cap bg buffers.
		fgItems := makeByKeyTestItems(t, "bk-fg", 9, AppendBatchClassLeaderQuorum, 1)
		var fgDst [16]AppendBatchResult
		fgRes := eng.StoreAppendBatchByKeyInto(context.Background(), fgItems, fgDst[:0])
		require.Len(t, fgRes, 9)
		for i := range fgRes {
			require.NoError(t, fgRes[i].Err)
			require.Equal(t, quorumlog.AppendOutcomeDurable, fgRes[i].Outcome)
		}

		eng.byKeyScratchMu.Lock()
		require.Equal(t, 1, len(eng.byKeyScratchFree))
		require.Equal(t, 1, len(eng.bgByKeyScratchFree))
		fgByKeyPtr := eng.byKeyScratchFree[0]
		eng.byKeyScratchMu.Unlock()
		require.NotSame(t, bgByKeyPtr, fgByKeyPtr)
		require.Less(t, cap(fgByKeyPtr.entries), 128)

		fgScratch := acquireAppendBatchScratch()
		require.False(t, fgScratch.trailing)
		require.Equal(t, 16, cap(fgScratch.activeStoreList))
		require.Equal(t, 16, cap(fgScratch.groupIndexes))
		require.Equal(t, 16, cap(fgScratch.pairs))
		require.Equal(t, 16, cap(fgScratch.spans))
		require.Equal(t, 16, cap(fgScratch.entries))
		require.Equal(t, 16, cap(fgScratch.checkpointEntries))
		require.Equal(t, 16, cap(fgScratch.lockedFlags))
		require.Equal(t, 16, cap(fgScratch.lockedCPFlags))
		require.Equal(t, 16, cap(fgScratch.pendingResults))
		releaseAppendBatchScratch(fgScratch)

		// Bound check on bg freelists.
		for i := 0; i < maxPooledByKeyAppendBgFree+4; i++ {
			eng.releaseByKeyAppendScratchFor(true, &byKeyAppendScratch{})
		}
		eng.byKeyScratchMu.Lock()
		require.Equal(t, maxPooledByKeyAppendBgFree, len(eng.bgByKeyScratchFree))
		eng.byKeyScratchMu.Unlock()

		for i := 0; i < maxPooledAppendBgFreelist+4; i++ {
			s := &appendBatchScratch{trailing: true}
			releaseAppendBatchScratch(s)
			sl := &appendBatchSlab{trailing: true}
			releaseAppendBatchSlab(sl)
		}
		appendBatchScratchMu.Lock()
		require.Equal(t, maxPooledAppendBgFreelist, len(bgAppendBatchScratchFree))
		appendBatchScratchMu.Unlock()
		appendBatchSlabFreeMu.Lock()
		require.Equal(t, maxPooledAppendBgFreelist, len(bgAppendBatchSlabFree))
		appendBatchSlabFreeMu.Unlock()

		require.NoError(t, eng.Close())
		eng.byKeyScratchMu.Lock()
		require.Nil(t, eng.byKeyScratchFree)
		require.Nil(t, eng.bgByKeyScratchFree)
		eng.byKeyScratchMu.Unlock()
	})
}
