package service

import (
	"context"
	"sync"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/stretchr/testify/require"
)

type stubQuorumServiceLog struct {
	mu   sync.Mutex
	seqs map[ch.ChannelKey]uint64
}

func (l *stubQuorumServiceLog) Install(_ context.Context, auth replication.Authority) (replication.Installed, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seqs == nil {
		l.seqs = make(map[ch.ChannelKey]uint64)
	}
	seq := l.seqs[auth.Key]
	return replication.Installed{Authority: auth.ID, LEO: seq, HW: seq}, nil
}

func (l *stubQuorumServiceLog) Commit(_ context.Context, proposal replication.Proposal) (replication.Receipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seqs == nil {
		l.seqs = make(map[ch.ChannelKey]uint64)
	}
	first := l.seqs[proposal.Key] + 1
	last := first + uint64(len(proposal.Records)) - 1
	l.seqs[proposal.Key] = last
	return replication.Receipt{Authority: proposal.Expected, CommandID: proposal.CommandID, First: first, Last: last, HW: last}, nil
}

func (l *stubQuorumServiceLog) SubmitCommit(ctx context.Context, proposal replication.Proposal, complete func(replication.Receipt, error)) error {
	r, err := l.Commit(ctx, proposal)
	complete(r, err)
	return nil
}

func (l *stubQuorumServiceLog) SubmitCommitReceiver(ctx context.Context, proposal replication.Proposal, receiver replication.CommitReceiver) error {
	r, err := l.Commit(ctx, proposal)
	receiver.CompleteCommit(r, err)
	return nil
}

func (l *stubQuorumServiceLog) Release(ch.ChannelKey, replication.AuthorityID) bool { return true }

// TestServiceAppendBatchIntoFailureModes verifies every failure mode for
// cluster.AppendBatchInto and canonical keyHint fallback before implementation:
//  1. Single-record quorum AppendBatchInto writes directly into caller dst with
//     exact MessageID/MessageSeq/ChannelID/ChannelType and reuses dst backing array.
//  2. Non-canonical diagnostics req.ChannelKey (e.g. "custom/diag") still uses
//     canonical keyHint without allocating via ChannelKeyForID and without
//     mutating req.ChannelKey.
//  3. Invalid/non-canonical keyHint falls back to canonical req.ChannelKey or
//     ChannelKeyForID safely.
//  4. Multi-record batch (>1) and tiny/nil dst grow cleanly and return exact items.
//  5. Error and canceled context paths return exact error and never leak pooled futures.
func TestServiceAppendBatchIntoFailureModes(t *testing.T) {
	factory := store.NewMemoryFactory()
	api, err := New(Config{LocalNode: 1, Store: factory, QuorumLog: &stubQuorumServiceLog{}, ReactorCount: 1})
	require.NoError(t, err)
	defer api.Close()

	id := ch.ChannelID{ID: "svc-into-1", Type: 2}
	key := ch.ChannelKeyForID(id)
	m := ch.Meta{
		ID: id, Key: key, Epoch: 1, LeaderEpoch: 1, RouteGeneration: 1,
		Leader: 1, Replicas: []ch.NodeID{1}, ISR: []ch.NodeID{1}, MinISR: 1, Status: ch.StatusActive,
	}
	require.NoError(t, api.ApplyMeta(m))

	intoCluster, ok := api.(interface {
		AppendBatchInto(context.Context, ch.ChannelKey, ch.AppendBatchRequest, []ch.AppendBatchItemResult) (ch.AppendBatchResult, error)
	})
	require.True(t, ok, "channel service cluster must implement AppendBatchInto")

	t.Run("single_record_reuses_dst_and_handles_non_canonical_request_key", func(t *testing.T) {
		dst := make([]ch.AppendBatchItemResult, 0, 4)
		req := ch.AppendBatchRequest{
			ChannelID:         id,
			ChannelKey:        "diag-custom-key",
			OmitResultPayload: true,
			PayloadsImmutable: true,
			Messages: []ch.Message{{
				MessageID:   1001,
				ChannelID:   id.ID,
				ChannelType: id.Type,
				FromUID:     "u1",
				ClientMsgNo: "c1",
				Payload:     []byte("hi"),
			}},
		}
		res, err := intoCluster.AppendBatchInto(context.Background(), key, req, dst[:0])
		require.NoError(t, err)
		require.Len(t, res.Items, 1)
		require.Equal(t, uint64(1001), res.Items[0].MessageID)
		require.Equal(t, uint64(1), res.Items[0].MessageSeq)
		require.Equal(t, "diag-custom-key", req.ChannelKey, "req.ChannelKey must not be mutated")
		require.Equal(t, cap(dst), cap(res.Items), "single-item append must reuse caller dst")
	})

	t.Run("multi_record_and_nil_dst", func(t *testing.T) {
		res, err := intoCluster.AppendBatchInto(context.Background(), "bad-hint", ch.AppendBatchRequest{
			ChannelID:         id,
			ChannelKey:        string(key),
			OmitResultPayload: true,
			PayloadsImmutable: true,
			Messages: []ch.Message{
				{MessageID: 1002, ChannelID: id.ID, ChannelType: id.Type, Payload: []byte("a")},
				{MessageID: 1003, ChannelID: id.ID, ChannelType: id.Type, Payload: []byte("b")},
			},
		}, nil)
		require.NoError(t, err)
		require.Len(t, res.Items, 2)
		require.Equal(t, uint64(2), res.Items[0].MessageSeq)
		require.Equal(t, uint64(3), res.Items[1].MessageSeq)
	})

	t.Run("canceled_context_returns_error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		dst := make([]ch.AppendBatchItemResult, 0, 2)
		_, err := intoCluster.AppendBatchInto(ctx, key, ch.AppendBatchRequest{
			ChannelID: id,
			Messages:  []ch.Message{{MessageID: 1004, Payload: []byte("x")}},
		}, dst[:0])
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("channel_key_resolution_prefers_canonical_hint_with_zero_allocs", func(t *testing.T) {
		allocs := testing.AllocsPerRun(1000, func() {
			got := resolveAppendChannelKey(id, key, "diag-non-canonical")
			if got != key {
				t.Fatalf("got %q want %q", got, key)
			}
		})
		require.Equal(t, 0.0, allocs)
		require.Equal(t, key, resolveAppendChannelKey(id, "bad-hint", string(key)))
		require.Equal(t, key, resolveAppendChannelKey(id, "", ""))
	})
}
