package channels

import (
	"context"
	"fmt"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/stretchr/testify/require"
)

type countingPersistedFactory struct {
	*channelstore.MessageDBFactory
	channelStoreCalls int
}

func (f *countingPersistedFactory) ChannelStore(key ch.ChannelKey, id ch.ChannelID) (channelstore.ChannelStore, error) {
	f.channelStoreCalls++
	return f.MessageDBFactory.ChannelStore(key, id)
}

func TestReadPersistedConversationHeadsUsesFastPathAfterWarmupWithParity(t *testing.T) {
	ctx := context.Background()
	baseFactory := channelstore.NewMessageDBFactory(t.TempDir())
	t.Cleanup(func() { require.NoError(t, baseFactory.Close()) })
	factory := &countingPersistedFactory{MessageDBFactory: baseFactory}

	ids := []ch.ChannelID{
		{ID: "empty-conv", Type: 2},
		{ID: "ordinary-conv", Type: 2},
		{ID: "synconce-conv", Type: 2},
		{ID: "thread-conv", Type: 13},
	}
	metas := make([]ch.Meta, len(ids))
	for i, id := range ids {
		metas[i] = ch.Meta{
			ID: id, Leader: 1, Epoch: 1, LeaderEpoch: 1, MinISR: 1, Status: ch.StatusActive,
		}
	}

	// Seed channels directly on baseFactory so counting starts at 0.
	seed := func(id ch.ChannelID, recs []ch.Record) {
		s, err := baseFactory.ChannelStore(ch.ChannelKeyForID(id), id)
		require.NoError(t, err)
		_, err = s.AppendLeader(ctx, channelstore.AppendLeaderRequest{Records: recs})
		require.NoError(t, err)
		require.NoError(t, s.Close())
	}
	seed(ids[1], []ch.Record{
		{ID: 11, FromUID: "u1", ClientMsgNo: "c1", Payload: []byte("m1")},
		{ID: 12, FromUID: "u2", ClientMsgNo: "c2", Payload: []byte("m2")},
	})
	seed(ids[2], []ch.Record{
		{ID: 21, FromUID: "u1", ClientMsgNo: "s1", Payload: []byte("ord")},
		{ID: 22, FromUID: "sys", ClientMsgNo: "s2", SyncOnce: true, Payload: []byte("sync")},
	})
	seed(ids[3], []ch.Record{
		{ID: 31, FromUID: "u1", ClientMsgNo: "t1", Payload: []byte("reply")},
	})

	svc, err := NewService(Config{LocalNode: 1, Runtime: &fakeRuntime{}, Store: factory})
	require.NoError(t, err)

	keepOne := uint64(1)
	badges := []ConversationBadgeQuery{
		{},
		{AfterSeq: 0, KeepUnread: &keepOne},
		{AfterSeq: 0},
		{},
	}

	// Pass 1 (cold): warms cache via ChannelStore fallback.
	cold, err := svc.ReadPersistedConversationHeadsResolved(ctx, ids, "u1", metas, badges...)
	require.NoError(t, err)
	require.Len(t, cold, len(ids))
	require.Equal(t, len(ids), factory.channelStoreCalls, "cold pass should warm all channels through ChannelStore")

	// Pass 2 (warm): ordinary, empty, and thread channels hit PersistedHeadReader (0 ChannelStore calls);
	// only the SyncOnce channel falls back to ChannelStore.
	factory.channelStoreCalls = 0
	warm, err := svc.ReadPersistedConversationHeadsResolved(ctx, ids, "u1", metas, badges...)
	require.NoError(t, err)
	require.Equal(t, 1, factory.channelStoreCalls, "only SyncOnce channel should fall back to ChannelStore on warm pass")
	require.Equal(t, cold, warm, "warm fast-path results must match cold fallback bit-for-bit")
}

func TestReadPersistedMessagesUsesFastPathAfterWarmupWithParity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	seedFactory := channelstore.NewMessageDBFactory(dir)

	ids := []ch.ChannelID{
		{ID: "empty-sync-conv", Type: 2},
		{ID: "reverse-sync-conv", Type: 2},
		{ID: "forward-sync-conv", Type: 2},
		{ID: "synconce-sync-conv", Type: 2},
	}
	seed := func(id ch.ChannelID, recs []ch.Record) {
		s, err := seedFactory.ChannelStore(ch.ChannelKeyForID(id), id)
		require.NoError(t, err)
		_, err = s.AppendLeader(ctx, channelstore.AppendLeaderRequest{Records: recs})
		require.NoError(t, err)
		require.NoError(t, s.Close())
	}
	seed(ids[1], []ch.Record{
		{ID: 101, FromUID: "u1", ClientMsgNo: "r1", Payload: []byte("m1")},
		{ID: 102, FromUID: "u1", ClientMsgNo: "r2", Payload: []byte("m2")},
		{ID: 103, FromUID: "u2", ClientMsgNo: "r3", Payload: []byte("m3")},
	})
	seed(ids[2], []ch.Record{
		{ID: 201, FromUID: "u1", ClientMsgNo: "f1", Payload: []byte("f1")},
		{ID: 202, FromUID: "u1", ClientMsgNo: "f2", Payload: []byte("f2")},
		{ID: 203, FromUID: "u1", ClientMsgNo: "f3", Payload: []byte("f3")},
	})
	seed(ids[3], []ch.Record{
		{ID: 301, FromUID: "u1", ClientMsgNo: "s1", Payload: []byte("ord")},
		{ID: 302, FromUID: "sys", ClientMsgNo: "s2", SyncOnce: true, Payload: []byte("sync")},
	})
	require.NoError(t, seedFactory.Close())

	// Reopen cold so Pass 1 warms every channel via ChannelStore fallback.
	baseFactory := channelstore.NewMessageDBFactory(dir)
	t.Cleanup(func() { require.NoError(t, baseFactory.Close()) })
	factory := &countingPersistedFactory{MessageDBFactory: baseFactory}

	svc, err := NewService(Config{LocalNode: 1, Runtime: &fakeRuntime{}, Store: factory})
	require.NoError(t, err)

	reqs := []CommittedReadRequest{
		{
			CommittedRead: CommittedRead{
				ChannelID: ids[0],
				Request:   channelstore.ReadCommittedRequest{FromSeq: 10, Limit: 5, MaxBytes: 1 << 20, Reverse: true},
			},
		},
		{
			CommittedRead: CommittedRead{
				ChannelID: ids[1],
				Request:   channelstore.ReadCommittedRequest{FromSeq: 10, Limit: 2, MaxBytes: 1 << 20, Reverse: true},
			},
		},
		{
			CommittedRead: CommittedRead{
				ChannelID: ids[2],
				Request:   channelstore.ReadCommittedRequest{FromSeq: 1, MinSeq: 2, MaxSeq: 3, Limit: 5, MaxBytes: 1 << 20, Reverse: false},
			},
			RetentionThroughSeq: 1,
		},
		{
			CommittedRead: CommittedRead{
				ChannelID: ids[3],
				Request:   channelstore.ReadCommittedRequest{FromSeq: 10, Limit: 5, MaxBytes: 1 << 20, Reverse: true},
			},
		},
	}

	// Pass 1 (cold): all channels start cold -> warms all channels via ChannelStore fallback.
	cold := svc.readSelectedMessageBatch(ctx, reqs, true)
	require.Len(t, cold, len(reqs))
	require.Equal(t, len(reqs), factory.channelStoreCalls, "cold pass should warm all channels through ChannelStore")

	// Pass 2 (warm): every channel (including empty and SyncOnce) hits batched persisted scan (0 ChannelStore calls).
	factory.channelStoreCalls = 0
	warm := svc.readSelectedMessageBatch(ctx, reqs, true)
	require.Equal(t, 0, factory.channelStoreCalls, "warm pass should serve all channels via batched persisted reader")
	require.Equal(t, cold, warm, "warm batched persisted scan must match cold fallback bit-for-bit")
}

func BenchmarkReadPersistedConversationHeads100(b *testing.B) {
	ctx := context.Background()
	factory := channelstore.NewMessageDBFactory(b.TempDir())
	b.Cleanup(func() { _ = factory.Close() })

	const count = 100
	ids := make([]ch.ChannelID, count)
	metas := make([]ch.Meta, count)
	for i := 0; i < count; i++ {
		id := ch.ChannelID{ID: fmt.Sprintf("conversation-qps-cohort-0-channel-%03d", i), Type: 2}
		ids[i] = id
		metas[i] = ch.Meta{ID: id, Leader: 1, Epoch: 1, LeaderEpoch: 1, MinISR: 1, Status: ch.StatusActive}
		s, err := factory.ChannelStore(ch.ChannelKeyForID(id), id)
		if err != nil {
			b.Fatal(err)
		}
		_, err = s.AppendLeader(ctx, channelstore.AppendLeaderRequest{Records: []ch.Record{
			{ID: uint64(i*2 + 1), FromUID: "u1", ClientMsgNo: fmt.Sprintf("a-%d", i), Payload: []byte(`{"type":1,"content":"hello"}`)},
			{ID: uint64(i*2 + 2), FromUID: "u2", ClientMsgNo: fmt.Sprintf("b-%d", i), Payload: []byte(`{"type":1,"content":"latest conversation preview body"}`)},
		}})
		if err != nil {
			b.Fatal(err)
		}
		_ = s.Close()
	}

	svc, err := NewService(Config{LocalNode: 1, Runtime: &fakeRuntime{}, Store: factory})
	if err != nil {
		b.Fatal(err)
	}
	// Warm once.
	if _, err := svc.ReadPersistedConversationHeadsResolved(ctx, ids, "u1", metas); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := svc.ReadPersistedConversationHeadsResolved(ctx, ids, "u1", metas)
		if err != nil || len(res) != count {
			b.Fatalf("ReadPersistedConversationHeadsResolved() = (%d, %v)", len(res), err)
		}
	}
}
