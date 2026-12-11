package machine

import (
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

func TestProposeAppendBatchFailureModesAndMultiWaiterParity(t *testing.T) {
	t.Run("rejects_empty_records_duplicate_opid_and_pending_collision", func(t *testing.T) {
		for _, count := range []int{2, 8, 12} {
			state := leaderState(t, 1, []ch.NodeID{1}, []ch.NodeID{1}, 1)
			waiters := make([]AppendBatchWaiter, count)
			for i := range waiters {
				waiters[i] = AppendBatchWaiter{
					OpID:              ch.OpID(i + 1),
					PayloadsImmutable: true,
					Records:           []ch.Record{{ID: uint64(i + 10), Payload: []byte("p"), SizeBytes: 1}},
				}
			}
			// Duplicate OpID inside batch must fail with ErrInvalidConfig without mutating state.
			waiters[count-1].OpID = waiters[0].OpID
			dec := state.ProposeAppendBatch(AppendBatchCommand{BatchOpID: 99, Waiters: waiters})
			require.ErrorIs(t, dec.Err, ch.ErrInvalidConfig)
			require.Nil(t, state.InflightAppend)
			require.Empty(t, state.PendingAppends)

			// Empty records must fail with ErrInvalidConfig.
			waiters[count-1].OpID = ch.OpID(count)
			waiters[count-1].Records = nil
			dec = state.ProposeAppendBatch(AppendBatchCommand{BatchOpID: 100, Waiters: waiters})
			require.ErrorIs(t, dec.Err, ch.ErrInvalidConfig)
			require.Nil(t, state.InflightAppend)
		}

		// Collision with already-pending OpID must fail with ErrNotReady.
		state := leaderState(t, 1, []ch.NodeID{1, 2, 3}, []ch.NodeID{1, 2, 3}, 2)
		dec1 := state.ProposeAppendBatch(AppendBatchCommand{
			BatchOpID: 1,
			Waiters: []AppendBatchWaiter{{
				OpID:              7,
				CommitMode:        ch.CommitModeQuorum,
				PayloadsImmutable: true,
				Records:           []ch.Record{{ID: 1, Payload: []byte("a"), SizeBytes: 1}},
			}},
		})
		require.NoError(t, dec1.Err)
		dec1 = state.ApplyAppendStored(AppendStoredResult{Fence: dec1.Tasks[0].Fence, BaseOffset: 1, LastOffset: 1})
		require.NoError(t, dec1.Err)
		// OpID 7 is still waiting for quorum in PendingAppends.
		dec2 := state.ProposeAppendBatch(AppendBatchCommand{
			BatchOpID: 2,
			Waiters: []AppendBatchWaiter{{
				OpID:              7,
				PayloadsImmutable: true,
				Records:           []ch.Record{{ID: 2, Payload: []byte("b"), SizeBytes: 1}},
			}},
		})
		require.ErrorIs(t, dec2.Err, ch.ErrNotReady)
	})

	t.Run("multi_waiter_batch_preserves_order_and_cancellation", func(t *testing.T) {
		for _, count := range []int{1, 4, 10} {
			state := leaderState(t, 1, []ch.NodeID{1}, []ch.NodeID{1}, 1)
			waiters := make([]AppendBatchWaiter, count)
			for i := range waiters {
				waiters[i] = AppendBatchWaiter{
					OpID:                      ch.OpID(i + 1),
					CommitMode:                ch.CommitModeQuorum,
					OmitResultPayload:         true,
					PayloadsImmutable:         true,
					ServerAllocatedMessageIDs: true,
					Records:                   []ch.Record{{ID: uint64(i + 100), Payload: []byte("msg"), SizeBytes: 3}},
				}
			}
			dec := state.ProposeAppendBatch(AppendBatchCommand{BatchOpID: 500, Waiters: waiters})
			require.NoError(t, dec.Err)
			require.Len(t, dec.Tasks, 1)
			require.Len(t, dec.Tasks[0].StoreAppend.Records, count)
			if count > 2 {
				require.True(t, state.CancelAppendWaiter(ch.OpID(2)))
			}
			stored := state.ApplyAppendStored(AppendStoredResult{
				Fence:      dec.Tasks[0].Fence,
				BaseOffset: 1,
				LastOffset: uint64(count),
			})
			require.NoError(t, stored.Err)
			wantReplies := count
			if count > 2 {
				wantReplies = count - 1
			}
			require.Len(t, stored.Replies, wantReplies)
			require.Equal(t, uint64(count), state.LEO)
			require.Equal(t, uint64(count), state.HW)
		}
	})
}

func BenchmarkProposeAppendBatchSingleWaiter(b *testing.B) {
	state := NewChannelState(ch.ChannelKey("1:bench"), ch.NodeID(1), 1)
	dec := state.ApplyMeta(ch.Meta{
		Key:         state.Key,
		ID:          ch.ChannelID{ID: "bench", Type: 1},
		Epoch:       1,
		LeaderEpoch: 1,
		Leader:      1,
		Replicas:    []ch.NodeID{1},
		ISR:         []ch.NodeID{1},
		MinISR:      1,
		Status:      ch.StatusActive,
	})
	if dec.Err != nil {
		b.Fatalf("ApplyMeta: %v", dec.Err)
	}
	payload := []byte("benchmark-payload-bytes")
	records := []ch.Record{{ID: 1, Payload: payload, SizeBytes: len(payload)}}
	waiters := []AppendBatchWaiter{{
		OpID:                      1,
		CommitMode:                ch.CommitModeQuorum,
		OmitResultPayload:         true,
		PayloadsImmutable:         true,
		ServerAllocatedMessageIDs: true,
		Records:                   records,
	}}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		opID := ch.OpID(i + 1)
		waiters[0].OpID = opID
		records[0].ID = uint64(i + 1)
		dec := state.ProposeAppendBatch(AppendBatchCommand{BatchOpID: opID, Waiters: waiters})
		if dec.Err != nil {
			b.Fatalf("ProposeAppendBatch: %v", dec.Err)
		}
		seq := uint64(i + 1)
		stored := state.ApplyAppendStored(AppendStoredResult{
			Fence:      dec.Tasks[0].Fence,
			BaseOffset: seq,
			LastOffset: seq,
		})
		if stored.Err != nil {
			b.Fatalf("ApplyAppendStored: %v", stored.Err)
		}
	}
}
