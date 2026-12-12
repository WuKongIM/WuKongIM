package machine

import (
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

func TestProposeAppendBatchIntoScratchOptContract(t *testing.T) {
	newLeaderState := func(replicas []ch.NodeID) *ChannelState {
		st := NewChannelState(ch.ChannelKey("k-scratch"), 1, 1)
		st.ID = ch.ChannelID{ID: "ch-scratch", Type: 1}
		st.Role = ch.RoleLeader
		st.Status = ch.StatusActive
		st.CommitReady = true
		st.Generation = 1
		st.Epoch = 2
		st.LeaderEpoch = 3
		st.Replicas = replicas
		st.ISR = replicas
		st.MinISR = 1
		if len(replicas) > 1 {
			st.MinISR = len(replicas)/2 + 1
		}
		return st
	}

	t.Run("reuse_across_quorum_commits_and_reset_clears_references", func(t *testing.T) {
		st := newLeaderState([]ch.NodeID{1, 2, 3})
		var scratch SingleWaiterScratch
		var repliesBuf [1]Reply

		for i := uint64(1); i <= 5; i++ {
			payload := []byte("msg-payload")
			dec := st.ProposeAppendBatchInto(AppendBatchCommand{
				BatchOpID: ch.OpID(100 + i),
				Waiters: []AppendBatchWaiter{{
					OpID:                      ch.OpID(i),
					CommitMode:                ch.CommitModeQuorum,
					OmitResultPayload:         true,
					Records:                   []ch.Record{{ID: i, Payload: payload}},
					PayloadsImmutable:         true,
					ServerAllocatedMessageIDs: true,
				}},
			}, &scratch)
			require.NoError(t, dec.Err)
			require.Len(t, dec.Tasks, 1)
			require.Equal(t, i, dec.Tasks[0].StoreAppend.Records[0].ID)

			done := st.ApplyQuorumCommittedInto(QuorumCommittedResult{
				Fence: dec.Tasks[0].Fence,
				First: i,
				Last:  i,
				HW:    i,
			}, repliesBuf[:0])
			require.Len(t, done.Replies, 1)
			require.NoError(t, done.Replies[0].Err)
			require.Equal(t, ch.OpID(i), done.Replies[0].OpID)
			require.Equal(t, i, done.Replies[0].Append.MessageSeq)
			require.Nil(t, st.InflightAppend)
			require.Empty(t, st.PendingAppends)

			scratch.Reset()
		}
	})

	t.Run("mutable_payload_still_cloned_with_scratch", func(t *testing.T) {
		st := newLeaderState([]ch.NodeID{1})
		var scratch SingleWaiterScratch

		payload := []byte("original-payload")
		meta := []byte("original-meta")
		dec := st.ProposeAppendBatchInto(AppendBatchCommand{
			BatchOpID: 10,
			Waiters: []AppendBatchWaiter{{
				OpID:              1,
				CommitMode:        ch.CommitModeQuorum,
				Records:           []ch.Record{{ID: 1, Payload: payload, PublicationMetadata: meta}},
				PayloadsImmutable: false,
			}},
		}, &scratch)
		require.NoError(t, dec.Err)
		payload[0] = 'X'
		meta[0] = 'Y'
		require.Equal(t, []byte("original-payload"), dec.Tasks[0].StoreAppend.Records[0].Payload)
		require.Equal(t, []byte("original-meta"), dec.Tasks[0].StoreAppend.Records[0].PublicationMetadata)
	})

	t.Run("fallback_to_heap_when_prior_pending_waiter_still_open", func(t *testing.T) {
		// 3 replicas in non-quorum ApplyAppendStored mode: after local store
		// completes, waiter 1 remains in PendingAppends awaiting follower ACK.
		// Proposing waiter 2 with the same scratch MUST NOT overwrite waiter 1.
		st := newLeaderState([]ch.NodeID{1, 2, 3})
		var scratch SingleWaiterScratch

		dec1 := st.ProposeAppendBatchInto(AppendBatchCommand{
			BatchOpID: 100,
			Waiters: []AppendBatchWaiter{{
				OpID:              1,
				CommitMode:        ch.CommitModeQuorum,
				Records:           []ch.Record{{ID: 11, Payload: []byte("first")}},
				PayloadsImmutable: true,
			}},
		}, &scratch)
		require.NoError(t, dec1.Err)

		// Local store finishes, InflightAppend becomes nil, but waiter 1 stays pending (HW=0 < 1).
		stored1 := st.ApplyAppendStored(AppendStoredResult{
			Fence:      dec1.Tasks[0].Fence,
			BaseOffset: 1,
			LastOffset: 1,
		})
		require.Empty(t, stored1.Replies)
		require.Nil(t, st.InflightAppend)
		require.Len(t, st.PendingAppends, 1)

		// Propose waiter 2 passing the SAME scratch: must allocate separately so waiter 1 stays intact.
		dec2 := st.ProposeAppendBatchInto(AppendBatchCommand{
			BatchOpID: 200,
			Waiters: []AppendBatchWaiter{{
				OpID:              2,
				CommitMode:        ch.CommitModeQuorum,
				Records:           []ch.Record{{ID: 22, Payload: []byte("second")}},
				PayloadsImmutable: true,
			}},
		}, &scratch)
		require.NoError(t, dec2.Err)
		require.Equal(t, uint64(11), st.PendingAppends[1].Records[0].ID)
		require.Equal(t, []byte("first"), st.PendingAppends[1].Records[0].Payload)
		require.Equal(t, uint64(22), st.PendingAppends[2].Records[0].ID)

		stored2 := st.ApplyAppendStored(AppendStoredResult{
			Fence:      dec2.Tasks[0].Fence,
			BaseOffset: 2,
			LastOffset: 2,
		})
		require.Empty(t, stored2.Replies)

		acked := st.ApplyFollowerAck(FollowerAck{Follower: 2, MatchOffset: 2})
		require.Len(t, acked.Replies, 2)
		require.Equal(t, ch.OpID(1), acked.Replies[0].OpID)
		require.Equal(t, uint64(11), acked.Replies[0].Append.MessageID)
		require.Equal(t, []byte("first"), acked.Replies[0].Append.Message.Payload)
		require.Equal(t, ch.OpID(2), acked.Replies[1].OpID)
		require.Equal(t, uint64(22), acked.Replies[1].Append.MessageID)
		require.Equal(t, []byte("second"), acked.Replies[1].Append.Message.Payload)
	})

	t.Run("abort_and_error_paths_preserve_clean_state", func(t *testing.T) {
		st := newLeaderState([]ch.NodeID{1})
		var scratch SingleWaiterScratch

		dec := st.ProposeAppendBatchInto(AppendBatchCommand{
			BatchOpID: 50,
			Waiters: []AppendBatchWaiter{{
				OpID:              5,
				CommitMode:        ch.CommitModeQuorum,
				Records:           []ch.Record{{ID: 55, Payload: []byte("aborted")}},
				PayloadsImmutable: true,
			}},
		}, &scratch)
		require.NoError(t, dec.Err)

		// Second proposal while inflight must fail with ErrNotReady without corrupting scratch.
		busy := st.ProposeAppendBatchInto(AppendBatchCommand{
			BatchOpID: 51,
			Waiters: []AppendBatchWaiter{{
				OpID:              6,
				CommitMode:        ch.CommitModeQuorum,
				Records:           []ch.Record{{ID: 66, Payload: []byte("busy")}},
				PayloadsImmutable: true,
			}},
		}, &scratch)
		require.ErrorIs(t, busy.Err, ch.ErrNotReady)
		require.Equal(t, ch.OpID(50), st.InflightAppend.OpID)
		require.Equal(t, uint64(55), st.InflightAppend.Records[0].ID)

		st.AbortAppendBatchProposal(50)
		require.Nil(t, st.InflightAppend)
		require.Empty(t, st.PendingAppends)
		scratch.Reset()

		// Subsequent proposal succeeds cleanly.
		next := st.ProposeAppendBatchInto(AppendBatchCommand{
			BatchOpID: 52,
			Waiters: []AppendBatchWaiter{{
				OpID:              7,
				CommitMode:        ch.CommitModeQuorum,
				Records:           []ch.Record{{ID: 77, Payload: []byte("ok")}},
				PayloadsImmutable: true,
			}},
		}, &scratch)
		require.NoError(t, next.Err)
		require.Equal(t, uint64(77), next.Tasks[0].StoreAppend.Records[0].ID)
	})
}
