package cmdsync

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCmdSyncRejectsThreadChannelBindAndUnbind(t *testing.T) {
	ctx := context.Background()
	app := New(Options{})
	require.Error(t, app.Bind(ctx, BindCommand{UID: "u1", ChannelID: "t1/2/100/ZzE", ChannelType: channelTypeThread}))
	require.Error(t, app.Unbind(ctx, UnbindCommand{UID: "u1", ChannelID: "t1/2/100/ZzE", ChannelType: channelTypeThread}))
}
