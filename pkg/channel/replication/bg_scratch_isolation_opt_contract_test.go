package replication

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/stretchr/testify/require"
)

// TestPeerBatcherBgScratchIsolationOptContract verifies Round 20 isolated
// background scratch pooling on peerBatcher:
//  1. Background trailing drains recycle peerDrainScratch structs into isolated
//     bgScratchFree (capped at maxPooledBgScratchFree) without populating
//     foreground scratchFree.
//  2. Subsequent foreground urgent drains borrow and recycle via scratchFree
//     without inheriting background bgScratchFree entries.
//  3. drainAccepted() clears both scratchFree and bgScratchFree on shutdown.
//  4. Default NewRuntime + Close leaves zero leaked timers/goroutines under
//     testing/synctest.
func TestPeerBatcherBgScratchIsolationOptContract(t *testing.T) {
	t.Run("isolated_background_scratch_freelist_and_cleanup", func(t *testing.T) {
		link := &gatedRecordingPeerLink{}
		b, cleanup := newAsyncTestPeerBatcher(t, link, func(cfg *peerBatcherConfig) {
			cfg.MaxBatchItems = MaxExchangeBatchItems
			cfg.MaxQueuedItems = 1024
			cfg.MaxTargetQueuedItems = 512
		})

		const total = 16
		var wg sync.WaitGroup
		wg.Add(total)
		for i := 0; i < total; i++ {
			key := ch.ChannelKey(fmt.Sprintf("1:bg-iso-%d", i))
			req := testReplicateRequest(t, key, string(key), byte(i+1), []byte("bg"))
			require.NoError(t, b.submitDeferred(context.Background(), 2, req, func(res ReplicateResult, err error) {
				defer wg.Done()
				require.NoError(t, err)
				require.Equal(t, ReplicateDurable, res.Status)
			}))
		}
		require.NoError(t, b.flushDeferred())
		wg.Wait()

		b.scratchMu.Lock()
		fgFree := len(b.scratchFree)
		bgFree := len(b.bgScratchFree)
		var bgPtr *peerDrainScratch
		if bgFree > 0 {
			bgPtr = b.bgScratchFree[bgFree-1]
		}
		b.scratchMu.Unlock()
		require.Equal(t, 0, fgFree, "background drains must not populate foreground scratchFree")
		require.GreaterOrEqual(t, bgFree, 1, "background drains must recycle into isolated bgScratchFree")
		require.LessOrEqual(t, bgFree, maxPooledBgScratchFree)

		// A subsequent foreground urgent drain must recycle into scratchFree
		// without borrowing or consuming the background scratch entry.
		fgDone := make(chan struct{})
		fgKey := ch.ChannelKey("1:fg-iso-0")
		fgReq := testReplicateRequest(t, fgKey, string(fgKey), 99, []byte("fg"))
		require.NoError(t, b.submit(context.Background(), 2, fgReq, func(res ReplicateResult, err error) {
			defer close(fgDone)
			require.NoError(t, err)
			require.Equal(t, ReplicateDurable, res.Status)
		}))
		<-fgDone

		b.scratchMu.Lock()
		fgAfterUrgent := len(b.scratchFree)
		bgAfterUrgent := len(b.bgScratchFree)
		var fgPtr *peerDrainScratch
		if fgAfterUrgent > 0 {
			fgPtr = b.scratchFree[fgAfterUrgent-1]
		}
		b.scratchMu.Unlock()
		require.GreaterOrEqual(t, fgAfterUrgent, 1, "foreground urgent drain must recycle into scratchFree")
		require.Equal(t, bgFree, bgAfterUrgent, "foreground urgent drain must not consume bgScratchFree")
		require.NotSame(t, bgPtr, fgPtr, "foreground scratchFree must stay isolated from background scratch entries")

		cleanup()

		b.scratchMu.Lock()
		fgAfter := len(b.scratchFree)
		bgAfter := len(b.bgScratchFree)
		b.scratchMu.Unlock()
		require.Equal(t, 0, fgAfter)
		require.Equal(t, 0, bgAfter)
	})

	t.Run("runtime_synctest_zero_leaks", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			store, err := NewStoreAdapter(StoreAdapterConfig{
				Factory:       channelstore.NewMemoryFactory(),
				MaxBatchItems: MaxExchangeBatchItems,
				MaxBatchBytes: MaxExchangeBatchBytes,
			})
			require.NoError(t, err)
			rt, err := NewRuntime(RuntimeConfig{
				LocalNode: 1, Store: store, Link: &gatedRecordingPeerLink{}, Goroutines: goruntimeregistry.New(),
			})
			require.NoError(t, err)
			require.NoError(t, rt.Close(context.Background()))
		})
	})
}
