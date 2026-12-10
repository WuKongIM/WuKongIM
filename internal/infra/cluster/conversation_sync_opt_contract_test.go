package cluster

import (
	"context"
	"errors"
	"testing"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	clusterchannels "github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

type fakeBatchMembershipNode struct {
	rows []metadb.UserChannelMembership
	err  error
}

func (f *fakeBatchMembershipNode) GetUserChannelMembership(context.Context, string, string, int64) (metadb.UserChannelMembership, bool, error) {
	return metadb.UserChannelMembership{}, false, nil
}

func (f *fakeBatchMembershipNode) GetUserChannelMemberships(context.Context, string, []metadb.ChannelKey) ([]metadb.UserChannelMembership, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func TestMessageMembershipStoreBatchUniqueDuplicateAndMismatchContracts(t *testing.T) {
	ctx := context.Background()

	// Unique + duplicate + missing keys in one batch.
	node := &fakeBatchMembershipNode{
		rows: []metadb.UserChannelMembership{
			{UID: "u1", ChannelID: "g1", ChannelType: 2, JoinSeq: 5, ReadSeq: 3},
			{UID: "u1", ChannelID: "g3", ChannelType: 2, JoinSeq: 9, ReadSeq: 7},
		},
	}
	store := NewMessageMembershipStore(node)
	ids := []messageusecase.ChannelID{
		{ID: "g1", Type: 2},
		{ID: "g2-missing", Type: 2},
		{ID: "g1", Type: 2}, // duplicate key
		{ID: "g3", Type: 2},
		{ID: "g1", Type: 2}, // third occurrence of g1
	}
	got, err := store.GetUserChannelMemberships(ctx, "u1", ids)
	require.NoError(t, err)
	require.Len(t, got, 5)
	require.True(t, got[0].Found)
	require.Equal(t, uint64(5), got[0].Membership.JoinSeq)
	require.False(t, got[1].Found)
	require.True(t, got[2].Found)
	require.Equal(t, uint64(5), got[2].Membership.JoinSeq)
	require.True(t, got[3].Found)
	require.Equal(t, uint64(9), got[3].Membership.JoinSeq)
	require.True(t, got[4].Found)
	require.Equal(t, uint64(5), got[4].Membership.JoinSeq)

	// Unexpected row must fail closed with ErrSyncBatchResultMismatch.
	node.rows = []metadb.UserChannelMembership{{UID: "u1", ChannelID: "foreign", ChannelType: 2}}
	_, err = store.GetUserChannelMemberships(ctx, "u1", ids[:2])
	require.ErrorIs(t, err, messageusecase.ErrSyncBatchResultMismatch)

	// Wrong UID must fail closed with ErrSyncBatchResultMismatch.
	node.rows = []metadb.UserChannelMembership{{UID: "other-u", ChannelID: "g1", ChannelType: 2}}
	_, err = store.GetUserChannelMemberships(ctx, "u1", ids[:2])
	require.ErrorIs(t, err, messageusecase.ErrSyncBatchResultMismatch)

	// Duplicate returned row for same key must fail closed (both distinct and duplicate ids).
	node.rows = []metadb.UserChannelMembership{
		{UID: "u1", ChannelID: "g1", ChannelType: 2},
		{UID: "u1", ChannelID: "g1", ChannelType: 2},
	}
	_, err = store.GetUserChannelMemberships(ctx, "u1", ids[:2])
	require.ErrorIs(t, err, messageusecase.ErrSyncBatchResultMismatch)
	_, err = store.GetUserChannelMemberships(ctx, "u1", []messageusecase.ChannelID{
		{ID: "g1", Type: 2},
		{ID: "g1", Type: 2},
	})
	require.ErrorIs(t, err, messageusecase.ErrSyncBatchResultMismatch)
}

type fakePersistedReadNode struct {
	batch []clusterchannels.CommittedReadResult
}

func (f *fakePersistedReadNode) ReadChannelPersistedBatch(context.Context, []clusterchannels.CommittedRead) ([]clusterchannels.CommittedReadResult, error) {
	return f.batch, nil
}

func TestPersistedMessageReaderSliceIsolationAcrossBatch(t *testing.T) {
	itemErr := errors.New("item-unavailable")
	node := &fakePersistedReadNode{
		batch: []clusterchannels.CommittedReadResult{
			{Read: channelstore.ReadCommittedResult{
				Messages: []channelruntime.Message{
					{MessageID: 1, MessageSeq: 1, ChannelID: "g1", ChannelType: 2, Payload: []byte("p1")},
					{MessageID: 2, MessageSeq: 2, ChannelID: "g1", ChannelType: 2, Payload: []byte("p2")},
				},
				NextSeq: 0,
			}},
			{Err: itemErr},
			{Read: channelstore.ReadCommittedResult{
				Messages: []channelruntime.Message{
					{MessageID: 3, MessageSeq: 1, ChannelID: "g3", ChannelType: 2, Payload: []byte("p3")},
				},
				NextSeq: 0,
			}},
		},
	}
	reader := NewPersistedMessageReader(node)
	res, err := reader.ReadPersistedMessages(context.Background(), []messageusecase.MessageScanQuery{
		{ChannelID: messageusecase.ChannelID{ID: "g1", Type: 2}, Reverse: true},
		{ChannelID: messageusecase.ChannelID{ID: "g2", Type: 2}, Reverse: true},
		{ChannelID: messageusecase.ChannelID{ID: "g3", Type: 2}, Reverse: true},
	})
	require.NoError(t, err)
	require.Len(t, res, 3)
	require.Len(t, res[0].Messages, 2)
	require.ErrorIs(t, res[1].Err, itemErr)
	require.Len(t, res[2].Messages, 1)

	// Appending to item 0 must never overwrite item 2.
	res[0].Messages = append(res[0].Messages, messageusecase.SyncedMessage{MessageID: 999, ChannelID: "clobber"})
	require.Equal(t, uint64(3), res[2].Messages[0].MessageID)
	require.Equal(t, "g3", res[2].Messages[0].ChannelID)
	require.Equal(t, []byte("p3"), res[2].Messages[0].Payload)
}
