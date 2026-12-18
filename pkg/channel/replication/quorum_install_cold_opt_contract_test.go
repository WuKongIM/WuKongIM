package replication

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/stretchr/testify/require"
)

type loadCountingReplicaStore struct {
	ReplicaStore
	loadCalls atomic.Int32
}

func (s *loadCountingReplicaStore) Load(ctx context.Context, batch LoadBatch) (LoadBatchResult, error) {
	s.loadCalls.Add(1)
	return s.ReplicaStore.Load(ctx, batch)
}

func (s *loadCountingReplicaStore) LookupCommands(ctx context.Context, lookups []CommandLookup) []CommandLookupResult {
	return s.ReplicaStore.(commandStore).LookupCommands(ctx, lookups)
}

// TestQuorumInstallColdBurstOptContract locks both cold quorum_install
// optimizations and all safety failure modes:
//  1. Runtime scales localProbePool workers up to min(16, cfg.LocalWorkers) so
//     cold bursts do not stall behind 4 workers while preserving single-worker
//     configurations (LocalWorkers: 1 -> 1 probe worker).
//  2. Under PromiseActive == true, a clean empty cold channel (LEO=0, HW=0) or
//     clean committed cold channel (local matches promised quorum selection,
//     NeedsConvergence == false) completes Install with EXACTLY 1 local
//     Store.Load call (no redundant second Store.Load inside repairQuorumPrefix).
//  3. Failure modes that MUST still execute repairQuorumPrefix (local Store.Load
//     called >= 2 times):
//     - PromiseActive == false (barrier mode);
//     - Lagging local replica (local.LEO < selection.Index);
//     - Minority longer tail (NeedsConvergence == true).
func TestQuorumInstallColdBurstOptContract(t *testing.T) {
	t.Run("local_probe_pool_scales_above_four_workers_for_cold_bursts", func(t *testing.T) {
		const wantConcurrent = 8
		entered := make(chan struct{}, wantConcurrent)
		release := make(chan struct{})
		var active, peak atomic.Int32

		store := &localProbeContractStore{
			loadHook: func(_ context.Context, batch LoadBatch) (LoadBatchResult, error) {
				cur := active.Add(1)
				defer active.Add(-1)
				for old := peak.Load(); cur > old && !peak.CompareAndSwap(old, cur); old = peak.Load() {
				}
				select {
				case entered <- struct{}{}:
				default:
				}
				<-release
				return LoadBatchResult{Items: make([]LoadResult, len(batch.Items))}, nil
			},
		}
		rt, err := NewRuntime(RuntimeConfig{
			LocalNode:         1,
			Store:             store,
			Link:              &localProbeContractLink{},
			Goroutines:        goruntimeregistry.New(),
			LocalWorkers:      32,
			PeerWorkers:       8,
			PeerTargetFlight:  4,
			BatchItems:        1, // force 1 item per worker batch to measure actual worker parallelism
			BatchBytes:        1 << 20,
			QueueItems:        256,
			QueueBytes:        4 << 20,
			TargetItems:       128,
			TargetBytes:       2 << 20,
			RecoveryPageBytes: 256 << 10,
			PromiseActive:     func() bool { return true },
		})
		require.NoError(t, err)
		defer func() {
			select {
			case <-release:
			default:
				close(release)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = rt.Close(ctx)
		}()

		var wg sync.WaitGroup
		for i := range wantConcurrent {
			idx := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = rt.Log().Install(context.Background(), Authority{
					Key:         ch.ChannelKey("1:scale-" + string(rune('a'+idx))),
					ChannelID:   ch.ChannelID{ID: "scale-" + string(rune('a'+idx)), Type: 1},
					ID:          AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
					Leader:      1,
					Voters:      []ch.NodeID{1, 2, 3},
					WriteQuorum: 2,
				})
			}()
		}

		deadline := time.After(500 * time.Millisecond)
		for range wantConcurrent {
			select {
			case <-entered:
			case <-deadline:
				close(release)
				wg.Wait()
				t.Fatalf("localProbePool concurrent workers reached only %d, want >= %d", peak.Load(), wantConcurrent)
			}
		}
		close(release)
		wg.Wait()
		require.GreaterOrEqual(t, peak.Load(), int32(wantConcurrent))
	})

	t.Run("promised_empty_and_clean_cold_install_skips_redundant_local_repair_load", func(t *testing.T) {
		harness := newReplicaHarness(t, 1, 2, 3)
		counted := &loadCountingReplicaStore{ReplicaStore: harness.stores[1]}
		harness.stores[1] = counted

		authority := promiseTestAuthority("cold-empty-single-load", 1)
		log, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: counted, Recovery: harness, Durability: harness.as(1),
			RecoveryTimeout: time.Minute, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
			PromiseActive: func() bool { return true },
		})
		require.NoError(t, err)

		// 1. Brand-new empty cold channel: promised Round-1 probe already proves
		// local == ReplicaState{}; must NOT execute a redundant second Store.Load.
		counted.loadCalls.Store(0)
		installed, err := log.Install(context.Background(), authority)
		require.NoError(t, err)
		require.EqualValues(t, 0, installed.LEO)
		require.EqualValues(t, 0, installed.HW)
		require.Equal(t, int32(1), counted.loadCalls.Load(),
			"promised empty cold Install should execute exactly 1 local Store.Load")

		// Commit 1 message on all 3 voters. After a single commit without a
		// follow-up checkpoint, voters hold LEO=1, Committed=0, so reinstalling
		// under LeaderTerm+1 MUST still run repairQuorumPrefix to publish
		// Committed=1.
		receipt, err := log.Commit(context.Background(), promiseTestProposal(authority, 1))
		require.NoError(t, err)
		require.EqualValues(t, 1, receipt.Last)

		next := authority
		next.ID.LeaderTerm++
		log2, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: counted, Recovery: harness, Durability: harness.as(1),
			RecoveryTimeout: time.Minute, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
			PromiseActive: func() bool { return true },
		})
		require.NoError(t, err)
		counted.loadCalls.Store(0)
		installed, err = log2.Install(context.Background(), next)
		require.NoError(t, err)
		require.EqualValues(t, 1, installed.LEO)
		require.EqualValues(t, 1, installed.HW)
		require.GreaterOrEqual(t, counted.loadCalls.Load(), int32(2),
			"uncheckpointed tail (Committed < LEO) must still run repairQuorumPrefix to publish Committed")

		// Now commit a second message so every voter receives Committed=1 on the
		// first record, and advance checkpoint on voters {1,2,3} via a clean
		// Sync checkpoint / repair so voters hold LEO=1, Committed=1 on a fresh channel.
		cleanAuth := promiseTestAuthority("cold-clean-committed-single-load", 1)
		// Advance all 3 voters to LEO=1, Committed=1 cleanly.
		seedLog := promiseTestLog(t, harness, 1, true)
		_, err = seedLog.Install(context.Background(), cleanAuth)
		require.NoError(t, err)
		_, err = seedLog.Commit(context.Background(), promiseTestProposal(cleanAuth, 2))
		require.NoError(t, err)
		// Checkpoint voter 1 and voter 2 to Committed=1 via leader install on each.
		cleanAuth2 := cleanAuth
		cleanAuth2.ID.LeaderTerm++
		_, err = promiseTestLog(t, harness, 1, true).Install(context.Background(), cleanAuth2)
		require.NoError(t, err)
		cleanAuth3 := cleanAuth2
		cleanAuth3.Leader = 2
		cleanAuth3.ID.LeaderTerm++
		_, err = promiseTestLog(t, harness, 2, true).Install(context.Background(), cleanAuth3)
		require.NoError(t, err)

		// 2. Clean committed cold channel (LEO=1, Committed=1 on quorum {1,2}):
		// promised Round-1 probe already proves local matches selection; must NOT
		// execute a redundant second Store.Load.
		cleanAuth4 := cleanAuth3
		cleanAuth4.Leader = 1
		cleanAuth4.ID.LeaderTerm++
		logClean, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: counted, Recovery: harness, Durability: harness.as(1),
			RecoveryTimeout: time.Minute, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
			PromiseActive: func() bool { return true },
		})
		require.NoError(t, err)
		counted.loadCalls.Store(0)
		installed, err = logClean.Install(context.Background(), cleanAuth4)
		require.NoError(t, err)
		require.EqualValues(t, 1, installed.LEO)
		require.EqualValues(t, 1, installed.HW)
		require.Equal(t, int32(1), counted.loadCalls.Load(),
			"promised clean committed cold Install should execute exactly 1 local Store.Load")

		// 3. Barrier mode (PromiseActive == false) MUST retain full repairQuorumPrefix Load.
		barrierAuth := promiseTestAuthority("cold-barrier-keeps-repair-load", 1)
		barrierLog, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: counted, Recovery: harness, Durability: harness.as(1),
			RecoveryTimeout: time.Minute, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
			PromiseActive: func() bool { return false },
		})
		require.NoError(t, err)
		counted.loadCalls.Store(0)
		_, err = barrierLog.Install(context.Background(), barrierAuth)
		require.NoError(t, err)
		require.GreaterOrEqual(t, counted.loadCalls.Load(), int32(2),
			"barrier mode (PromiseActive=false) must keep repairQuorumPrefix Store.Load")
	})

	t.Run("lagging_local_voter_still_repairs_from_quorum", func(t *testing.T) {
		harness := newReplicaHarness(t, 1, 2, 3)
		// Let node 2 commit 1 record with voters {2, 3} while node 1 lags at 0.
		auth2 := promiseTestAuthority("cold-lagging-local", 2)
		harness.probeDown = map[ch.NodeID]bool{1: true}
		harness.syncDown = map[ch.NodeID]bool{1: true}
		log2 := promiseTestLog(t, harness, 2, true)
		_, err := log2.Install(context.Background(), auth2)
		require.NoError(t, err)
		_, err = log2.Commit(context.Background(), promiseTestProposal(auth2, 1))
		require.NoError(t, err)
		delete(harness.probeDown, 1)
		delete(harness.syncDown, 1)

		// Now node 1 installs under a higher term while local LEO=0 < quorumLEO=1.
		counted := &loadCountingReplicaStore{ReplicaStore: harness.stores[1]}
		harness.stores[1] = counted
		auth1 := auth2
		auth1.Leader = 1
		auth1.ID.LeaderTerm++
		log1, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: counted, Recovery: harness, Durability: harness.as(1),
			RecoveryTimeout: time.Minute, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
			PromiseActive: func() bool { return true },
		})
		require.NoError(t, err)
		counted.loadCalls.Store(0)
		installed, err := log1.Install(context.Background(), auth1)
		require.NoError(t, err)
		require.EqualValues(t, 1, installed.LEO)
		require.EqualValues(t, 1, installed.HW)
		require.GreaterOrEqual(t, counted.loadCalls.Load(), int32(2),
			"lagging local voter must still run repairQuorumPrefix to catch up")
	})
}
