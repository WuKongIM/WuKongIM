package channel

import (
	"context"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

type noopChannelStoreForThreadTest struct{ Store }

func TestThreadChannelMutationsRejected(t *testing.T) {
	ctx := context.Background()
	app := New(Options{Store: noopChannelStoreForThreadTest{}})
	const tid = "t1/2/100/ZzE"
	key := ChannelKey{ChannelID: tid, ChannelType: channelTypeThread}

	require.ErrorIs(t, app.UpdateInfo(ctx, Info{ChannelID: tid, ChannelType: channelTypeThread, Disband: true}), metadb.ErrInvalidArgument)
	require.ErrorIs(t, app.CreateMetadata(ctx, Info{ChannelID: tid, ChannelType: channelTypeThread}), metadb.ErrInvalidArgument)
	require.ErrorIs(t, app.PatchMetadataFlags(ctx, key, BusinessFlags{Ban: true}), metadb.ErrInvalidArgument)
	require.ErrorIs(t, app.Delete(ctx, key), metadb.ErrInvalidArgument)
	require.ErrorIs(t, app.AddSubscribers(ctx, SubscriberCommand{ChannelID: tid, ChannelType: channelTypeThread, Subscribers: []string{"u1"}}), metadb.ErrInvalidArgument)
	require.ErrorIs(t, app.RemoveSubscribers(ctx, SubscriberCommand{ChannelID: tid, ChannelType: channelTypeThread, Subscribers: []string{"u1"}}), metadb.ErrInvalidArgument)
	_, err := app.MutateSubscribersCounted(ctx, SubscriberCommand{ChannelID: tid, ChannelType: channelTypeThread, Subscribers: []string{"u1"}}, true)
	require.ErrorIs(t, err, metadb.ErrInvalidArgument)
	require.ErrorIs(t, app.RemoveAllSubscribers(ctx, key), metadb.ErrInvalidArgument)
	require.ErrorIs(t, app.AddAllowlist(ctx, MemberCommand{ChannelKey: key, UIDs: []string{"u1"}}), metadb.ErrInvalidArgument)
	require.ErrorIs(t, app.SetDenylist(ctx, MemberCommand{ChannelKey: key, UIDs: []string{"u1"}}), metadb.ErrInvalidArgument)
	_, err = app.SetSendBan(ctx, key, 1, nil)
	require.ErrorIs(t, err, metadb.ErrInvalidArgument)
	_, err = app.GetSendBan(ctx, key)
	require.ErrorIs(t, err, metadb.ErrInvalidArgument)
}
