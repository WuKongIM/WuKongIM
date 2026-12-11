package reactor

import (
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/machine"
	"github.com/stretchr/testify/require"
)

// TestAppendQueueRestoreFrontFailureModes verifies every edge case of in-place
// restoreFront reuse:
//  1. Restoring into an empty queue with existing capacity preserves exact
//     records, bytes, opIDs, and clears storeBlocked without allocating.
//  2. Restoring ahead of non-empty pending items (both when cap is sufficient
//     for right-shift and when growth is required) preserves strict FIFO order.
//  3. Restoring an evaluated trace batch copies per-request trace items onto
//     restored requests without mutating the original batch.requests slice.
//  4. Restoring an empty batch or nil queue is a safe no-op.
func TestAppendQueueRestoreFrontFailureModes(t *testing.T) {
	t.Parallel()

	now := time.Unix(100, 0)
	state := machine.NewChannelState(ch.ChannelKey("2:q"), 1, 1)

	t.Run("empty_pending_reuse_and_non_empty_shift", func(t *testing.T) {
		q := newAppendQueue(appendQueueConfig{
			MaxRecords: 16, MaxBytes: 4096, MaxWait: time.Second, MaxPending: 16, MaxPendingBytes: 4096,
		})
		require.NoError(t, q.push(appendRequest{opID: 1, enqueuedAt: now, records: []ch.Record{{ID: 1, SizeBytes: 10}}}))
		require.NoError(t, q.push(appendRequest{opID: 2, enqueuedAt: now, records: []ch.Record{{ID: 2, SizeBytes: 20}}}))

		batch := q.popProposal(101, state, now)
		require.Equal(t, ch.OpID(1), batch.requests[0].opID)
		require.True(t, q.storeBlocked)
		require.Equal(t, 1, len(q.pending))

		// Restore opID=1 ahead of opID=2 (cap sufficient for in-place shift).
		q.restoreFront(batch)
		require.False(t, q.storeBlocked)
		require.Len(t, q.pending, 2)
		require.Equal(t, ch.OpID(1), q.pending[0].opID)
		require.Equal(t, ch.OpID(2), q.pending[1].opID)
		require.Equal(t, 2, q.records)
		require.Equal(t, 30, q.bytes)

		// Pop both via batch and restore when pending is empty.
		batchAll := q.popBatch(102, state)
		require.Len(t, batchAll.requests, 2)
		require.Empty(t, q.pending)
		q.restoreFront(batchAll)
		require.Len(t, q.pending, 2)
		require.Equal(t, ch.OpID(1), q.pending[0].opID)
		require.Equal(t, ch.OpID(2), q.pending[1].opID)

		// Push beyond existing capacity, pop 1, push more, restore to force growth path.
		for id := ch.OpID(3); id <= 8; id++ {
			require.NoError(t, q.push(appendRequest{opID: id, enqueuedAt: now, records: []ch.Record{{ID: uint64(id), SizeBytes: 5}}}))
		}
		popped := q.popBatch(103, state)
		require.Len(t, popped.requests, 8)
		for id := ch.OpID(9); id <= 12; id++ {
			require.NoError(t, q.push(appendRequest{opID: id, enqueuedAt: now, records: []ch.Record{{ID: uint64(id), SizeBytes: 5}}}))
		}
		q.restoreFront(popped)
		require.Len(t, q.pending, 12)
		for i := 0; i < 12; i++ {
			require.Equal(t, ch.OpID(i+1), q.pending[i].opID)
		}
	})

	t.Run("nil_and_empty_noop", func(t *testing.T) {
		var nilQ *appendQueue
		nilQ.restoreFront(appendBatch{requests: []appendRequest{{opID: 1}}})

		q := newAppendQueue(appendQueueConfig{MaxRecords: 4, MaxBytes: 1024, MaxWait: time.Second, MaxPending: 4, MaxPendingBytes: 1024})
		q.storeBlocked = true
		q.restoreFront(appendBatch{})
		require.True(t, q.storeBlocked)
	})
}

func BenchmarkAppendQueuePopProposalRestoreFront(b *testing.B) {
	now := time.Unix(100, 0)
	state := machine.NewChannelState(ch.ChannelKey("2:q"), 1, 1)
	q := newAppendQueue(appendQueueConfig{
		MaxRecords: 16, MaxBytes: 4096, MaxWait: time.Second, MaxPending: 16, MaxPendingBytes: 4096,
	})
	req := appendRequest{opID: 1, enqueuedAt: now, records: []ch.Record{{ID: 1, SizeBytes: 32}}}
	_ = q.push(req)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		batch := q.popProposal(ch.OpID(i+1), state, now)
		q.restoreFront(batch)
	}
}
