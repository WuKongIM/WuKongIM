package machine

import (
	"errors"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

func TestApplyQuorumCommittedIntoScratchParityAndFailureModes(t *testing.T) {
	newLeaderState := func() *ChannelState {
		s := NewChannelState("2:ch-1", 1, 1)
		s.ID = ch.ChannelID{ID: "ch-1", Type: 2}
		s.Epoch = 1
		s.LeaderEpoch = 1
		s.Role = ch.RoleLeader
		s.Status = ch.StatusActive
		s.Leader = 1
		s.Replicas = []ch.NodeID{1, 2, 3}
		s.ISR = []ch.NodeID{1, 2, 3}
		s.MinISR = 2
		s.CommitReady = true
		return s
	}

	t.Run("reuses scratch slice on success and isolates consecutive commits", func(t *testing.T) {
		s := newLeaderState()
		scratch := make([]Reply, 0, 4)

		for seq := uint64(1); seq <= 3; seq++ {
			opID := ch.OpID(seq)
			prop := s.ProposeAppendBatch(AppendBatchCommand{
				BatchOpID: opID,
				Waiters: []AppendBatchWaiter{{
					OpID:              opID,
					CommitMode:        ch.CommitModeQuorum,
					PayloadsImmutable: true,
					Records: []ch.Record{{
						ID:                100 + seq,
						Payload:           []byte("msg"),
						SizeBytes:         3,
						ServerTimestampMS: 1000,
					}},
				}},
			})
			if prop.Err != nil || len(prop.Tasks) != 1 {
				t.Fatalf("ProposeAppendBatch(%d) = %+v", seq, prop)
			}
			dec := s.ApplyQuorumCommittedInto(QuorumCommittedResult{
				Fence: prop.Tasks[0].Fence,
				First: seq,
				Last:  seq,
				HW:    seq,
			}, scratch[:0])
			if len(dec.Replies) != 1 || dec.Replies[0].OpID != opID || dec.Replies[0].Err != nil || dec.Replies[0].Append.MessageSeq != seq {
				t.Fatalf("ApplyQuorumCommittedInto(%d) = %+v", seq, dec.Replies)
			}
			if cap(dec.Replies) != cap(scratch) {
				t.Fatalf("expected scratch reuse cap=%d, got %d", cap(scratch), cap(dec.Replies))
			}
			clear(dec.Replies)
			scratch = dec.Replies[:0]
		}
	})

	t.Run("reuses scratch on error and spills when smaller than waiter count", func(t *testing.T) {
		s := newLeaderState()
		prop := s.ProposeAppendBatch(AppendBatchCommand{
			BatchOpID: 50,
			Waiters: []AppendBatchWaiter{
				{OpID: 51, CommitMode: ch.CommitModeQuorum, PayloadsImmutable: true, Records: []ch.Record{{ID: 1, SizeBytes: 1}}},
				{OpID: 52, CommitMode: ch.CommitModeQuorum, PayloadsImmutable: true, Records: []ch.Record{{ID: 2, SizeBytes: 1}}},
			},
		})
		if prop.Err != nil {
			t.Fatalf("ProposeAppendBatch error = %v", prop.Err)
		}
		boom := errors.New("quorum failed")
		tiny := make([]Reply, 0, 1)
		dec := s.ApplyQuorumCommittedInto(QuorumCommittedResult{
			Fence: prop.Tasks[0].Fence,
			Err:   boom,
		}, tiny)
		if len(dec.Replies) != 2 || !errors.Is(dec.Replies[0].Err, boom) || !errors.Is(dec.Replies[1].Err, boom) {
			t.Fatalf("error spill replies = %+v", dec.Replies)
		}
	})

	t.Run("stale fence ignores commit and returns empty decision", func(t *testing.T) {
		s := newLeaderState()
		scratch := make([]Reply, 0, 2)
		dec := s.ApplyQuorumCommittedInto(QuorumCommittedResult{
			Fence: ch.Fence{ChannelKey: s.Key, Generation: 999, Epoch: 1, LeaderEpoch: 1, OpID: 1},
			First: 1, Last: 1, HW: 1,
		}, scratch)
		if len(dec.Replies) != 0 {
			t.Fatalf("stale fence produced replies: %+v", dec.Replies)
		}
	})
}
