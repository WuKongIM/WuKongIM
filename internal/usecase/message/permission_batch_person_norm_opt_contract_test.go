package message

import (
	"context"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/stretchr/testify/require"
)

// TestSendPermissionBatchPersonSingleNormalizationOptContract defines all
// failure modes for reusing the already-normalized person channel ID between
// the plan phase and evaluation phase of checkSendPermissionsBatchInto before
// implementation:
//  1. Non-command person send with peerUID and NormalizePersonChannel=true
//     returns the exact canonical person channel ID and person-directory fact
//     while allocating only ONE EncodePersonChannel string (not two!).
//  2. Command-channel person send with NormalizePersonChannel=true still
//     re-applies the command-channel suffix cleanly.
//  3. Invalid person channel IDs (missing peer, foreign pair) still fail with
//     ErrInvalidPersonChannel.
func TestSendPermissionBatchPersonSingleNormalizationOptContract(t *testing.T) {
	canonical := runtimechannelid.EncodePersonChannel("user-alpha", "user-beta")
	stub := &hotPermBatchStub{
		person: metadb.Channel{ChannelID: canonical, ChannelType: int64(channelTypePerson)},
	}
	app := New(Options{
		PermissionStore:        stub,
		PermissionBatchStore:   stub,
		PermissionCacheTTL:     time.Minute,
		PersonWhitelistEnabled: false,
	})

	item := SendBatchItem{
		Context: context.Background(),
		Command: SendCommand{
			FromUID:                "user-alpha",
			ChannelID:              "user-beta",
			ChannelType:            channelTypePerson,
			NormalizePersonChannel: true,
		},
	}

	// 1. Warm auxiliary cache and verify exact canonical ChannelID + PersonDirectoryFact.
	out := app.resolveSingleSendPermission(context.Background(), item)
	require.NoError(t, out.err)
	require.Equal(t, ReasonSuccess, out.reason)
	require.Equal(t, canonical, out.channelID)
	require.True(t, out.hasPersonDirectoryFact)
	require.Equal(t, canonical, out.personDirectoryFactVal.Channel.ChannelID)

	// 2. Command channel person send retains command channel suffix after normalization.
	cmdChannelID := app.commandChannels.ToCommandChannel("user-beta")
	cmdItem := SendBatchItem{
		Context: context.Background(),
		Command: SendCommand{
			FromUID:                "user-alpha",
			ChannelID:              cmdChannelID,
			ChannelType:            channelTypePerson,
			NormalizePersonChannel: true,
		},
	}
	outCmd := app.resolveSingleSendPermission(context.Background(), cmdItem)
	require.NoError(t, outCmd.err)
	require.Equal(t, ReasonSuccess, outCmd.reason)
	require.Equal(t, app.commandChannels.ToCommandChannel(canonical), outCmd.channelID)

	// 3. Invalid foreign pair still fails.
	badItem := SendBatchItem{
		Context: context.Background(),
		Command: SendCommand{
			FromUID:                "user-alpha",
			ChannelID:              "other1@other2",
			ChannelType:            channelTypePerson,
			NormalizePersonChannel: true,
		},
	}
	outBad := app.resolveSingleSendPermission(context.Background(), badItem)
	require.ErrorIs(t, outBad.err, runtimechannelid.ErrInvalidPersonChannel)

	// 4. Steady-state hot person send with peerUID allocates at most 1 (single
	// EncodePersonChannel string) instead of 2 (duplicate normalization in
	// checkSendPermissionsBatchInto + evaluator.checkSendPermission).
	if !raceEnabled {
		allocs := testing.AllocsPerRun(200, func() {
			got := app.resolveSingleSendPermission(context.Background(), item)
			if got.err != nil || got.reason != ReasonSuccess || got.channelID != canonical {
				t.Fatalf("unexpected outcome: %+v", got)
			}
		})
		require.LessOrEqual(t, allocs, 1.0, "person peerUID permission batch must normalize only once (<=1 alloc/op)")
	}
}

func BenchmarkCheckSendPermissionsBatchPersonPeerUID(b *testing.B) {
	canonical := runtimechannelid.EncodePersonChannel("user-alpha", "user-beta")
	stub := &hotPermBatchStub{
		person: metadb.Channel{ChannelID: canonical, ChannelType: int64(channelTypePerson)},
	}
	app := New(Options{
		PermissionStore:        stub,
		PermissionBatchStore:   stub,
		PermissionCacheTTL:     time.Minute,
		PersonWhitelistEnabled: false,
	})
	item := SendBatchItem{
		Context: context.Background(),
		Command: SendCommand{
			FromUID:                "user-alpha",
			ChannelID:              "user-beta",
			ChannelType:            channelTypePerson,
			NormalizePersonChannel: true,
		},
	}
	_ = app.resolveSingleSendPermission(context.Background(), item)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out := app.resolveSingleSendPermission(context.Background(), item)
		if out.err != nil || out.reason != ReasonSuccess {
			b.Fatalf("unexpected: %+v", out)
		}
	}
}
