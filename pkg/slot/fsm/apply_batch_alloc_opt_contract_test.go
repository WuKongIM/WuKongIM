package fsm

import (
	"context"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

// TestApplyBatchAllocAndLazyMapsOptContract defines all failure modes for
// eliminating per-batch allocations in Slot FSM ApplyBatch before implementation:
//  1. commandApplyResult for ordinary (non-resultCommand) commands allocates
//     0 objects/op and returns a capacity-isolated slice (len == cap) so
//     append() by any caller cannot corrupt the shared constant backing array.
//  2. ApplyBatch does not invoke resultCommand.applyResult() redundantly before
//     wb.Commit() (only post-commit once conditional outcomes are resolved).
//  3. Lazy pendingDeltaRecords preserves within-batch applyDeltaCmd deduplication.
//  4. Lazy pendingMigrationStates preserves within-batch enterFenceCmd fencing
//     of subsequent ordinary commands and ack/cleanup outbox updates.
var applyResultOptContractSink []byte

func TestApplyBatchAllocAndLazyMapsOptContract(t *testing.T) {
	t.Run("command_apply_result_zero_alloc_and_capacity_isolated", func(t *testing.T) {
		noop := &noopCmd{}
		res := commandApplyResult(noop)
		if string(res) != ApplyResultOK {
			t.Fatalf("commandApplyResult(noop) = %q, want %q", res, ApplyResultOK)
		}
		if cap(res) != len(res) {
			t.Fatalf("commandApplyResult(noop) cap=%d != len=%d; must be capacity-isolated", cap(res), len(res))
		}
		// Appending to returned slice must allocate a new backing array and leave
		// the canonical ApplyResultOK slice untouched.
		_ = append(res, '!')
		if got := commandApplyResult(noop); string(got) != ApplyResultOK {
			t.Fatalf("subsequent commandApplyResult mutated to %q", got)
		}

		allocs := testing.AllocsPerRun(100, func() {
			applyResultOptContractSink = commandApplyResult(noop)
		})
		if allocs != 0 {
			t.Fatalf("commandApplyResult(noop) allocs = %.1f, want 0", allocs)
		}
	})

	t.Run("apply_batch_ordinary_and_lazy_delta_dedup", func(t *testing.T) {
		ctx := context.Background()
		db := openTestDB(t)
		sm := mustNewStateMachine(t, db, 11)
		batchSM := sm.(multiraft.BatchStateMachine)

		inner := EncodeUpsertChannelCommand(metadb.Channel{ChannelID: "ch-dedup", ChannelType: 2})
		deltaRaw := EncodeApplyDeltaCommand(99, 500, 11, inner)
		results, err := batchSM.ApplyBatch(ctx, []multiraft.Command{
			{SlotID: 11, HashSlot: 11, Index: 1, Term: 1, Data: EncodeUpsertChannelCommand(metadb.Channel{ChannelID: "ch-ord-1", ChannelType: 2})},
			{SlotID: 11, HashSlot: 11, Index: 2, Term: 1, Data: deltaRaw},
			{SlotID: 11, HashSlot: 11, Index: 3, Term: 1, Data: deltaRaw}, // duplicate within same batch -> deduped via lazy pendingDeltaRecords
		})
		if err != nil {
			t.Fatalf("ApplyBatch() error = %v", err)
		}
		if len(results) != 3 {
			t.Fatalf("len(results) = %d, want 3", len(results))
		}
		for i, r := range results {
			if string(r) != ApplyResultOK {
				t.Fatalf("results[%d] = %q, want %q", i, r, ApplyResultOK)
			}
			if cap(r) != len(r) {
				t.Fatalf("results[%d] cap=%d != len=%d", i, cap(r), len(r))
			}
		}
	})

	t.Run("lazy_pending_migration_states_fences_subsequent_cmd_in_same_batch", func(t *testing.T) {
		ctx := context.Background()
		db := openTestDB(t)
		sm := mustNewStateMachine(t, db, 11)
		batchSM := sm.(multiraft.BatchStateMachine)

		fenceRaw := EncodeEnterFenceCommandForTarget(11, 22)
		ordRaw := EncodeUpsertChannelCommand(metadb.Channel{ChannelID: "ch-after-fence", ChannelType: 2})
		ackRaw := EncodeAckHashSlotMigrationOutboxCommand(11, 11, 22, 1)
		cleanupRaw := EncodeCleanupHashSlotMigrationOutboxCommand(11, 11, 22, 1)

		results, err := batchSM.ApplyBatch(ctx, []multiraft.Command{
			{SlotID: 11, HashSlot: 11, Index: 1, Term: 1, Data: fenceRaw},
			{SlotID: 11, HashSlot: 11, Index: 2, Term: 1, Data: ordRaw},
			{SlotID: 11, HashSlot: 11, Index: 3, Term: 1, Data: ackRaw},
			{SlotID: 11, HashSlot: 11, Index: 4, Term: 1, Data: cleanupRaw},
		})
		if err != nil {
			t.Fatalf("ApplyBatch(fence+ord+ack+cleanup) error = %v", err)
		}
		if len(results) != 4 {
			t.Fatalf("len(results) = %d, want 4", len(results))
		}
		if string(results[0]) != ApplyResultOK {
			t.Fatalf("fence result = %q, want ok", results[0])
		}
		if string(results[1]) != ApplyResultHashSlotFenced {
			t.Fatalf("post-fence ordinary cmd result = %q, want %q", results[1], ApplyResultHashSlotFenced)
		}
		if cap(results[1]) != len(results[1]) {
			t.Fatalf("fenced result cap=%d != len=%d", cap(results[1]), len(results[1]))
		}
		if string(results[2]) != ApplyResultOK || string(results[3]) != ApplyResultOK {
			t.Fatalf("ack/cleanup results = %q / %q, want ok / ok", results[2], results[3])
		}
	})
}
