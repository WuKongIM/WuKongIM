package cluster

import (
	"context"
	"errors"
	"testing"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	slotproxy "github.com/WuKongIM/WuKongIM/pkg/slot/proxy"
)

type fakePullMetadataBatchNode struct {
	ChannelMetadataNode
	facts []slotproxy.PermissionMetadataReadResult
}

func (f *fakePullMetadataBatchNode) ReadPermissionMetadataBatchAuthoritative(_ context.Context, reads []slotproxy.PermissionMetadataRead) []slotproxy.PermissionMetadataReadResult {
	if f.facts != nil {
		return f.facts
	}
	out := make([]slotproxy.PermissionMetadataReadResult, len(reads))
	for i, r := range reads {
		out[i] = slotproxy.PermissionMetadataReadResult{
			Found:   true,
			Channel: metadb.Channel{ChannelID: r.ChannelID, ChannelType: r.ChannelType},
		}
	}
	return out
}

func TestSyncMetadataBatchLeaseIsolationContracts(t *testing.T) {
	t.Run("GetUserChannelMemberships preserves aligned sparse duplicate and error semantics under lease", func(t *testing.T) {
		node := &fakeBatchMembershipNode{
			rows: []metadb.UserChannelMembership{
				{UID: "u1", ChannelID: "ch-a", ChannelType: 2, JoinSeq: 5},
				{UID: "u1", ChannelID: "ch-c", ChannelType: 2, JoinSeq: 9},
			},
		}
		store := &MessageMembershipStore{node: node}
		ids := []messageusecase.ChannelID{
			{ID: "ch-a", Type: 2},
			{ID: "ch-missing", Type: 2},
			{ID: "ch-c", Type: 2},
			{ID: "ch-a", Type: 2},
		}

		lease, ctx := readpool.WithContext(context.Background())
		got, err := store.GetUserChannelMemberships(ctx, "u1", ids)
		if err != nil {
			t.Fatalf("GetUserChannelMemberships: %v", err)
		}
		if len(got) != 4 || !got[0].Found || got[1].Found || !got[2].Found || !got[3].Found {
			t.Fatalf("unexpected sparse/dup results: %+v", got)
		}
		if got[0].Membership.JoinSeq != 5 || got[2].Membership.JoinSeq != 9 || got[3].Membership.JoinSeq != 5 {
			t.Fatalf("unexpected JoinSeq: %+v", got)
		}
		lease.Release()

		// Next request reuses cleared pooled slices without leaking prior rows.
		node.rows = []metadb.UserChannelMembership{
			{UID: "u2", ChannelID: "ch-x", ChannelType: 1, JoinSeq: 42},
		}
		lease2, ctx2 := readpool.WithContext(context.Background())
		got2, err := store.GetUserChannelMemberships(ctx2, "u2", []messageusecase.ChannelID{{ID: "ch-x", Type: 1}})
		if err != nil {
			t.Fatalf("second GetUserChannelMemberships: %v", err)
		}
		if len(got2) != 1 || !got2[0].Found || got2[0].Membership.UID != "u2" || got2[0].Membership.JoinSeq != 42 {
			t.Fatalf("unexpected second results: %+v", got2)
		}
		lease2.Release()
	})

	t.Run("GetChannelsForMessagePull preserves not-found error and identity mismatch under lease", func(t *testing.T) {
		node := &fakePullMetadataBatchNode{
			facts: []slotproxy.PermissionMetadataReadResult{
				{Found: true, Channel: metadb.Channel{ChannelID: "ch-1", ChannelType: 2}},
				{Found: false},
			},
		}
		store := &ChannelMetadataStore{node: node}
		lease, ctx := readpool.WithContext(context.Background())
		got, err := store.GetChannelsForMessagePull(ctx, []messageusecase.ChannelID{
			{ID: "ch-1", Type: 2},
			{ID: "ch-2", Type: 2},
		})
		if err != nil {
			t.Fatalf("GetChannelsForMessagePull: %v", err)
		}
		if len(got) != 2 || got[0].Err != nil || got[0].Channel.ChannelID != "ch-1" || !errors.Is(got[1].Err, metadb.ErrNotFound) {
			t.Fatalf("unexpected channel pull results: %+v", got)
		}
		lease.Release()

		// Identity mismatch must still fail closed under lease.
		node.facts = []slotproxy.PermissionMetadataReadResult{
			{Found: true, Channel: metadb.Channel{ChannelID: "wrong-ch", ChannelType: 2}},
		}
		lease2, ctx2 := readpool.WithContext(context.Background())
		defer lease2.Release()
		if _, err := store.GetChannelsForMessagePull(ctx2, []messageusecase.ChannelID{{ID: "ch-1", Type: 2}}); err == nil {
			t.Fatal("expected identity mismatch error")
		}
	})
}
