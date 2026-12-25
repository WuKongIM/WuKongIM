package replication

import (
	"context"
	"fmt"
	"runtime"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

// TestLocalDurabilityPool256AndLazyRepairWorkersOptContract verifies the Round 25
// replication runtime contracts:
//  1. runtimeLocalDurability.runBatch reuses an instance-scoped GC-surviving
//     scratch freelist up to MaxExchangeBatchItems (256) with power-of-2 growth,
//     achieving 0 allocs/op on 96-item batches across runtime.GC() (fixing the
//     old maxPooledLocalDurabilityCap=64 + sync.Pool mismatch).
//  2. NewRuntime spawns 0 idle follower-repair worker goroutines at startup when
//     no follower repair debt has been recorded, scales repair workers on demand
//     up to RepairWorkers when RecordFollowerRepair admits work, and drains
//     cleanly on Close.
//  3. Scratch floor capacities start at >= 16 items so warm ramp-up skips tiny
//     2->4->8->16 reallocation ladders.
func TestLocalDurabilityPool256AndLazyRepairWorkersOptContract(t *testing.T) {
	t.Run("local_durability_run_batch_96_zero_alloc_across_gc", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		rt := &Runtime{ctx: ctx, cancel: cancel}
		timers := newOwnerTimeoutPool(ctx, 8)
		defer timers.close()
		local := &runtimeLocalDurability{
			runtime: rt,
			store:   zeroAllocSyncIntoStore{},
			timeout: time.Second,
			timers:  timers,
		}

		const n = 96
		items := make([]localDurabilityItem, n)
		proposals := make([]durableProposal, n)
		for i := 0; i < n; i++ {
			chID := fmt.Sprintf("ld-%d", i)
			mut := makeContractMutation("2:"+chID, chID, uint64(i+1), 1, 1, AuthorityID{
				ChannelEpoch: 1,
				LeaderTerm:   1,
				FenceVersion: 1,
			})
			proposals[i] = durableProposal{
				channelKey: mut.ChannelKey,
				channelID:  mut.ChannelID,
				manifest:   mut.Manifest,
				records:    mut.Records,
				last:       1,
				committed:  1,
				writer:     mut.Writer,
			}
			items[i] = localDurabilityItem{
				proposal:    &proposals[i],
				submittedAt: time.Now(),
				complete:    func(durabilityCompletion) {},
			}
		}

		if err := local.runBatch(ctx, items); err != nil {
			t.Fatalf("warmup runBatch: %v", err)
		}
		runtime.GC()

		if !raceEnabled {
			allocs := testing.AllocsPerRun(50, func() {
				if err := local.runBatch(ctx, items); err != nil {
					t.Fatalf("runBatch: %v", err)
				}
			})
			if allocs != 0 {
				t.Fatalf("runtimeLocalDurability.runBatch(96 items) after GC allocated %.2f objects/op, want 0", allocs)
			}
		}
	})

	t.Run("new_runtime_spawns_zero_idle_repair_workers_and_scales_on_demand", func(t *testing.T) {
		reg := goruntimeregistry.New()
		store, err := NewStoreAdapter(StoreAdapterConfig{
			Factory:       channelstore.NewMemoryFactory(),
			MaxBatchItems: MaxExchangeBatchItems,
			MaxBatchBytes: MaxExchangeBatchBytes,
		})
		if err != nil {
			t.Fatalf("NewStoreAdapter: %v", err)
		}
		rt, err := NewRuntime(RuntimeConfig{
			LocalNode:             1,
			Store:                 store,
			Link:                  noopBatchLink{},
			Goroutines:            reg,
			LocalWorkers:          4,
			PeerWorkers:           4,
			PeerTargetFlight:      2,
			RepairWorkers:         8,
			MaxVoters:             3,
			MaxChannels:           64,
			MaxRetainedCommands:   64,
			BatchItems:            64,
			BatchBytes:            256 << 10,
			QueueItems:            256,
			QueueBytes:            2 << 20,
			TargetItems:           128,
			TargetBytes:           1 << 20,
			RecoveryPageBytes:     64 << 10,
			ExchangeTimeout:       time.Second,
			LocalTimeout:          time.Second,
			ReplicaHedgeDelay:     10 * time.Millisecond,
			TrailingFlushInterval: 50 * time.Millisecond,
			RecoveryTimeout:       time.Second,
			CloseTimeout:          2 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		defer func() {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = rt.Close(closeCtx)
		}()

		snap := reg.Snapshot()
		if got := rt.repairs.workers.Load(); got != 0 {
			t.Fatalf("idle NewRuntime spawned %d repair workers, want 0", got)
		}
		if got := snap.ManagedTotal; got > 5 {
			t.Fatalf("idle NewRuntime spawned %d managed goroutines (want <= 5 pool/flusher housekeepers, 0 idle repair workers)", got)
		}

		// Record follower repair debt and verify on-demand worker spawning completes repair.
		key := ch.ChannelKey("2:repair-lazy")
		id := ch.ChannelID{ID: "repair-lazy", Type: 2}
		authID := AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1}
		mut := makeContractMutation(string(key), id.ID, 1, 1, 1, authID)
		res := store.Sync(context.Background(), []Mutation{mut})
		if len(res) != 1 || res[0].Err != nil {
			t.Fatalf("seed leader store: %+v", res)
		}
		rt.repairs.InstallAuthority(Authority{
			Key:         key,
			ChannelID:   id,
			ID:          authID,
			Leader:      1,
			Voters:      []ch.NodeID{1, 2},
			WriteQuorum: 1,
		})
		rt.repairs.RecordFollowerRepair(followerRepair{
			channelKey: key,
			channelID:  id,
			leader:     1,
			follower:   2,
			needFrom:   1,
			manifest:   mut.Manifest,
			committed:  1,
			writer:     authID,
		})

		deadline := time.Now().Add(2 * time.Second)
		for rt.repairs.pendingCount() > 0 && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
		if got := rt.repairs.pendingCount(); got != 0 {
			t.Fatalf("on-demand repair worker did not drain pending repair: pending=%d", got)
		}

		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := rt.Close(closeCtx); err != nil {
			t.Fatalf("Runtime.Close: %v", err)
		}
		if got := reg.Snapshot().ManagedTotal; got != 0 {
			t.Fatalf("after Runtime.Close, ManagedTotal = %d, want 0", got)
		}
	})

	t.Run("scratch_floor_capacities_skip_tiny_reallocation_ladders", func(t *testing.T) {
		if got := nextPooledDrainCap(1); got < 16 {
			t.Fatalf("nextPooledDrainCap(1) = %d, want >= 16", got)
		}
		if got := nextPooledResultCap(1); got < 16 {
			t.Fatalf("nextPooledResultCap(1) = %d, want >= 16", got)
		}
	})
}
