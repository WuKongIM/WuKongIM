package cluster

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/stretchr/testify/require"
)

type barrierPresenceNode struct {
	*optContractMultiLeaderNode
	barrierGate chan struct{}
	arrived     atomic.Int32
	expected    int32
}

func (n *barrierPresenceNode) CallRPC(ctx context.Context, nodeID uint64, svc uint8, payload []byte) ([]byte, error) {
	if n.barrierGate != nil {
		if n.arrived.Add(1) == n.expected {
			close(n.barrierGate)
		}
		select {
		case <-n.barrierGate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return n.optContractMultiLeaderNode.CallRPC(ctx, nodeID, svc, payload)
}

// TestPresenceAuthorityBucketPoolOptContract defines all failure modes for
// optimizing PresenceAuthorityClient.runBoundedPresenceLeaderBuckets before
// implementation:
//  1. Local + 1 remote leader (leaderCount==2, remoteCount==1) executes inline
//     without spawning any worker goroutine while preserving exact result
//     alignment.
//  2. Multiple remote leaders (e.g. local + 2 remote) execute remote RPCs in
//     true parallel (proven with a synchronization barrier that deadlocks if
//     serialized), recover panics per leader without poisoning siblings, and
//     reuse warm pooled workers across steady-state bursts.
//  3. Pooled workers exit cleanly on idle timeout under testing/synctest and
//     on explicit Close() with zero leaked goroutines or races.
func TestPresenceAuthorityBucketPoolOptContract(t *testing.T) {
	t.Run("local_plus_one_remote_executes_inline_without_worker_spawn", func(t *testing.T) {
		client, _, groups := setupThreeNodePresenceClient(t, 2, 1)
		defer client.Close()

		res, _ := client.EndpointsByTargetsInto(context.Background(), groups, nil, nil)
		require.Len(t, res, 2)
		for i := range res {
			require.NoError(t, res[i].Err, "group %d", i)
			require.Len(t, res[i].Routes, 2, "group %d routes", i)
		}
		require.Equal(t, int64(0), client.bucketWorkerSpawns.Load(),
			"1 local + 1 remote leader must execute inline without spawning workers")
	})

	t.Run("multi_remote_runs_in_parallel_reuses_workers_and_recovers_panics", func(t *testing.T) {
		baseClient, baseNode, groups := setupThreeNodePresenceClient(t, 3, 1)
		// Wrap node with a 2-party synchronization barrier proving remote leaders
		// 2 and 3 execute concurrently.
		bNode := &barrierPresenceNode{
			optContractMultiLeaderNode: baseNode,
			barrierGate:                make(chan struct{}),
			expected:                   2,
		}
		client := NewPresenceAuthorityClient(bNode, baseClient.local)
		defer client.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		res, _ := client.EndpointsByTargetsInto(ctx, groups, nil, nil)
		require.Len(t, res, 3)
		for i := range res {
			require.NoError(t, res[i].Err, "group %d", i)
			require.Len(t, res[i].Routes, 2, "group %d routes", i)
		}

		// Subsequent steady-state bursts reuse bounded warm workers.
		bNode.barrierGate = nil
		var wg sync.WaitGroup
		for w := 0; w < 4; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var rBuf []presence.EndpointLookupResult
				var rtBuf []presence.Route
				for iter := 0; iter < 25; iter++ {
					rBuf, rtBuf = client.EndpointsByTargetsInto(ctx, groups, rBuf[:0], rtBuf[:0])
					if len(rBuf) != 3 || rBuf[0].Err != nil || rBuf[1].Err != nil || rBuf[2].Err != nil {
						t.Errorf("unexpected lookup result: %+v", rBuf)
						return
					}
				}
			}()
		}
		wg.Wait()
		require.LessOrEqual(t, client.bucketWorkerSpawns.Load(), int64(maxPresenceBucketPoolWorkers),
			"steady-state multi-remote fan-out must reuse bounded warm workers instead of spawning per call")

		// Panic in one remote leader must be isolated and leave worker pool healthy.
		baseNode.panicNode = 3
		panicRes, _ := client.EndpointsByTargetsInto(ctx, groups, nil, nil)
		require.NoError(t, panicRes[0].Err)
		require.NoError(t, panicRes[1].Err)
		require.Error(t, panicRes[2].Err)

		baseNode.panicNode = 0
		afterRes, _ := client.EndpointsByTargetsInto(ctx, groups, nil, nil)
		require.NoError(t, afterRes[2].Err)
	})

	t.Run("idle_workers_expire_cleanly_without_close_under_synctest", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// Deliberately do NOT call client.Close() to prove idle workers expire cleanly.
			client, _, groups := setupThreeNodePresenceClient(t, 3, 1)
			// Pass only the 2 remote groups (leaders 2 and 3).
			remoteOnly := groups[1:3]
			res, _ := client.EndpointsByTargetsInto(context.Background(), remoteOnly, nil, nil)
			require.Len(t, res, 2)
			require.NoError(t, res[0].Err)
			require.NoError(t, res[1].Err)
			require.Greater(t, client.bucketWorkerSpawns.Load(), int64(0), "expected warm worker spawn for 2 remote leaders")

			// Advance synthetic clock beyond idle TTL; all warm workers must exit cleanly
			// so synctest.Test completes with zero leaked goroutines.
			time.Sleep(presenceBucketWorkerIdleTTL + time.Second)
			synctest.Wait()
			require.Equal(t, int32(0), client.bucketWorkerActive.Load(),
				fmt.Sprintf("expected all idle workers to exit after %v", presenceBucketWorkerIdleTTL))
		})
	})
}
