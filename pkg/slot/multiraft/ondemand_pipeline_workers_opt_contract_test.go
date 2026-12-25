package multiraft_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

func ondemandProposalPayload(data string) []byte {
	buf := make([]byte, 10+len(data))
	binary.BigEndian.PutUint16(buf[:2], 0)
	binary.BigEndian.PutUint64(buf[2:10], 1781754611123)
	copy(buf[10:], data)
	return buf
}

func taskSnapFor(reg *goroutine.Registry, id goroutine.TaskID) goroutine.TaskSnapshot {
	snap := reg.Snapshot()
	for _, mod := range snap.Modules {
		for _, task := range mod.Tasks {
			if task.Task == id {
				return task
			}
		}
	}
	return goroutine.TaskSnapshot{}
}

// TestOnDemandPipelineWorkersOptContract defines all failure modes for bounded
// on-demand worker spawning across multiraft scheduler, storagePipeline, and
// applyPipeline:
//  1. Starting Runtime with Workers=20 and 0 open Slots spawns 0 apply workers
//     and at most 1 baseline scheduler worker (instead of 20+20+20 = 60 idle
//     goroutines).
//  2. Opening and driving 3 concurrent Slots with Workers=20 scales workers on
//     demand proportionally to actual active Slots (never eagerly spawning 60
//     goroutines) while committing, applying, and serving ReadBarriers cleanly.
//  3. Runtime.Close() joins all dynamically spawned workers cleanly to 0.
func TestOnDemandPipelineWorkersOptContract(t *testing.T) {
	reg := goroutine.New()
	rt, err := multiraft.New(multiraft.Options{
		NodeID:       1,
		TickInterval: 5 * time.Millisecond,
		Workers:      20,
		Transport:    &fakeTransport{},
		Goroutines:   reg,
		Raft: multiraft.RaftOptions{
			ElectionTick:  3,
			HeartbeatTick: 1,
		},
	})
	require.NoError(t, err)
	closed := false
	defer func() {
		if !closed {
			_ = rt.Close()
		}
	}()

	// 1. Zero open Slots: 0 apply workers and <= 1 baseline raft worker.
	applyIdle := taskSnapFor(reg, goroutine.TaskSlotRaftApplyWorker)
	workerIdle := taskSnapFor(reg, goroutine.TaskSlotRaftWorker)
	require.Equal(t, int64(0), applyIdle.Active,
		"idle Runtime with 0 Slots must spawn 0 TaskSlotRaftApplyWorker goroutines")
	require.LessOrEqual(t, workerIdle.Active, int64(1),
		"idle Runtime with 0 Slots must spawn at most 1 baseline TaskSlotRaftWorker goroutine")

	// 2. Bootstrap 3 single-voter Slots, elect leader, and drive concurrent proposals.
	slotIDs := []multiraft.SlotID{1, 2, 3}
	for _, id := range slotIDs {
		require.NoError(t, rt.BootstrapSlot(context.Background(), multiraft.BootstrapSlotRequest{
			Slot:   newSlotOptions(id),
			Voters: []multiraft.NodeID{1},
		}))
	}

	deadline := time.Now().Add(3 * time.Second)
	for _, id := range slotIDs {
		for {
			st, serr := rt.Status(id)
			require.NoError(t, serr)
			if st.Role == multiraft.RoleLeader {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("slot %d did not become leader", id)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	var wg sync.WaitGroup
	for _, id := range slotIDs {
		slotID := id
		for j := 0; j < 8; j++ {
			idx := j
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				fut, perr := rt.Propose(ctx, slotID, ondemandProposalPayload(fmt.Sprintf("cmd-%d-%d", slotID, idx)))
				require.NoError(t, perr)
				_, werr := fut.Wait(ctx)
				require.NoError(t, werr)
			}()
		}
	}
	wg.Wait()

	for _, id := range slotIDs {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		rerr := rt.ReadBarrier(ctx, id)
		cancel()
		require.NoError(t, rerr)
	}

	applyBusy := taskSnapFor(reg, goroutine.TaskSlotRaftApplyWorker)
	workerBusy := taskSnapFor(reg, goroutine.TaskSlotRaftWorker)
	require.LessOrEqual(t, applyBusy.Peak, int64(3),
		"3 active Slots with Workers=20 must spawn at most 3 apply workers")
	require.LessOrEqual(t, workerBusy.Peak, int64(9),
		"3 active Slots with Workers=20 must spawn at most 9 raft/storage workers (not 40)")

	// 3. Clean shutdown joins every spawned worker back to 0.
	require.NoError(t, rt.Close())
	closed = true
	require.Equal(t, int64(0), taskSnapFor(reg, goroutine.TaskSlotRaftApplyWorker).Active)
	require.Equal(t, int64(0), taskSnapFor(reg, goroutine.TaskSlotRaftWorker).Active)
	require.Equal(t, int64(0), taskSnapFor(reg, goroutine.TaskSlotRaftTicker).Active)
}
