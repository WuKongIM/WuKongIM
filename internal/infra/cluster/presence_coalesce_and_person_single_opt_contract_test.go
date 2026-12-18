package cluster

import (
	"context"
	"sync"
	"testing"
	"time"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

type fakeSinglePersonDirNode struct {
	recordingChannelMetadataNode
	fence metadb.PersonDirectoryAppendFence
}

func (n *fakeSinglePersonDirNode) GetChannelMetadataAuthoritative(context.Context, string, int64) (metadb.Channel, error) {
	return metadb.Channel{}, metadb.ErrNotFound
}

func (n *fakeSinglePersonDirNode) CommittedChannelTail(context.Context, string, int64) (uint64, error) {
	return 0, nil
}

func (n *fakeSinglePersonDirNode) AdmitPersonDirectoryTasks(_ context.Context, tasks []metadb.PersonDirectoryTask) []error {
	return make([]error, len(tasks))
}

func (n *fakeSinglePersonDirNode) PreparePersonDirectoryTaskWaves(_ context.Context, tasks []metadb.PersonDirectoryTask, emit func(int, metadb.PersonDirectoryAppendFence, error)) {
	for i := range tasks {
		emit(i, n.fence, nil)
	}
}

// TestPresenceCoalesceChannelReuseAndPersonSingleOptContract defines all failure
// modes before implementation:
//  1. acquirePresenceRemoteCoalesceBatch MUST reuse per-member buffered signal
//     channels across pooled batch lifecycles with 0 allocs/op (no per-batch
//     make(chan struct{}) allocation), while remaining race-free across
//     multi-waiter fanout, early single-waiter cancel, and all-waiter cancel.
//  2. ChannelMetadataStore.AdmitSinglePersonChannelDirectory MUST preserve exact
//     ready-fence fast path, invalid-channel/type rejection, canceled-context
//     rejection, and pending-task admission semantics without reflect.Select,
//     closure boxing, or unnecessary context.WithTimeout when hasFact == true.
func TestPresenceCoalesceChannelReuseAndPersonSingleOptContract(t *testing.T) {
	t.Run("coalesce_batch_reuses_signal_channels_zero_alloc", func(t *testing.T) {
		peer := &presenceRemotePeerCoalescer{leaderNodeID: 2}
		// Warm pool.
		b := acquirePresenceRemoteCoalesceBatch(peer, 2)
		b.refs.Store(1)
		b.releaseRef()

		if !raceEnabled {
			allocs := testing.AllocsPerRun(100, func() {
				batch := acquirePresenceRemoteCoalesceBatch(peer, 2)
				batch.refs.Store(1)
				batch.releaseRef()
			})
			if allocs != 0 {
				t.Fatalf("acquirePresenceRemoteCoalesceBatch + releaseRef allocs = %.1f/op, want 0", allocs)
			}
		}

		// Concurrent multi-waiter + early cancel + reuse correctness under -race.
		baseClient, baseNode, allGroups := setupThreeNodePresenceClient(t, 3, 2)
		client := NewPresenceAuthorityClient(baseNode, baseClient.local)
		defer client.Close()
		client.remoteCoalesceWindow = 2 * time.Millisecond
		client.remoteCoalesceMaxWaiters = 32

		var leader2Groups []presence.EndpointLookupGroup
		for _, g := range allGroups {
			if g.Target.LeaderNodeID == 2 {
				leader2Groups = append(leader2Groups, g)
				break
			}
		}
		require.NotEmpty(t, leader2Groups)

		for wave := 0; wave < 6; wave++ {
			var wg sync.WaitGroup
			for w := 0; w < 8; w++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					ctx := context.Background()
					if idx == 0 {
						var cancel context.CancelFunc
						ctx, cancel = context.WithTimeout(ctx, 100*time.Microsecond)
						defer cancel()
					}
					res, _, err := client.callRemoteEndpointsByTargetsInto(ctx, 2, leader2Groups, len(leader2Groups[0].UIDs), nil, nil)
					if idx == 0 && err != nil {
						return
					}
					require.NoError(t, err)
					require.Len(t, res, 1)
				}(w)
			}
			wg.Wait()
		}
	})

	t.Run("admit_single_person_channel_directory_fast_path", func(t *testing.T) {
		validFence := metadb.PersonDirectoryAppendFence{
			ChannelEpoch:        1,
			LeaderEpoch:         2,
			RouteGeneration:     3,
			DirectoryGeneration: 4,
		}
		node := &fakeSinglePersonDirNode{fence: validFence}
		store := NewChannelMetadataStore(node, NewChannelAppendMetadataCache(), nil)
		defer func() { _ = store.Stop(context.Background()) }()

		ctx := context.Background()

		// 1. Already-ready fact returns immediately with 0 allocs/op.
		readyFact := messageusecase.PersonDirectoryChannelFact{
			Found: true,
			Channel: metadb.Channel{
				ChannelID:                     "u1@u2",
				ChannelType:                   1,
				DirectoryProjectionState:      metadb.DirectoryProjectionReady,
				DirectoryProjectionGeneration: 4,
			},
			PersonDirectoryFence: validFence,
		}
		fence, err := store.AdmitSinglePersonChannelDirectory(ctx, "u1@u2", 1, true, readyFact)
		require.NoError(t, err)
		require.Equal(t, validFence, fence)

		if !raceEnabled {
			allocs := testing.AllocsPerRun(100, func() {
				gotFence, aerr := store.AdmitSinglePersonChannelDirectory(ctx, "u1@u2", 1, true, readyFact)
				if aerr != nil || gotFence != validFence {
					t.Fatalf("unexpected ready result: (%+v, %v)", gotFence, aerr)
				}
			})
			if allocs != 0 {
				t.Fatalf("ready AdmitSinglePersonChannelDirectory allocs = %.1f/op, want 0", allocs)
			}
		}

		// 2. Invalid channel type or canceled context fails closed.
		_, err = store.AdmitSinglePersonChannelDirectory(ctx, "u1@u2", 2, true, readyFact)
		require.ErrorIs(t, err, metadb.ErrInvalidArgument)
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		_, err = store.AdmitSinglePersonChannelDirectory(cctx, "u1@u2", 1, true, readyFact)
		require.ErrorIs(t, err, context.Canceled)

		// 3. Cold missing-channel fact admits through personDirectoryBatcher without reflect.Select.
		coldFact := messageusecase.PersonDirectoryChannelFact{Found: false}
		fence, err = store.AdmitSinglePersonChannelDirectory(ctx, "u3@u4", 1, true, coldFact)
		require.NoError(t, err)
		require.Equal(t, validFence, fence)
	})
}
