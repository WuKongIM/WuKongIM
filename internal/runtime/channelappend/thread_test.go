package channelappend

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/stretchr/testify/require"
)

func mustEncodeThreadForTest(t *testing.T, parentID string, parentType uint8, rootID uint64) string {
	t.Helper()
	id, err := runtimechannelid.EncodeThreadChannel(runtimechannelid.ThreadChannel{
		ParentChannelID: parentID, ParentChannelType: parentType, RootMessageID: rootID,
	})
	require.NoError(t, err)
	return id
}

func TestThreadPreRouteAndPrepareGuardNoPersistAndSyncOnce(t *testing.T) {
	codec := runtimechannelid.CommandCodec{}
	groupThread := mustEncodeThreadForTest(t, "g1", 2, 100)
	canonicalDM := runtimechannelid.EncodePersonChannel("alice", "bob")
	dmThreadInputBob := mustEncodeThreadForTest(t, "bob", 1, 200)
	dmThreadCanonical := mustEncodeThreadForTest(t, canonicalDM, 1, 200)

	// 1. Reject SyncOnce & CMD suffix on ChannelTypeThread.
	_, res, done := preRouteChannel(SendCommand{
		FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, SyncOnce: true, Payload: []byte("x"),
	}, codec)
	require.True(t, done)
	require.ErrorIs(t, res.Err, ErrInvalidCommand)

	_, res, done = preRouteChannel(SendCommand{
		FromUID: "alice", ChannelID: codec.ToCommandChannel(groupThread), ChannelType: channelTypeThread, Payload: []byte("x"),
	}, codec)
	require.True(t, done)
	require.ErrorIs(t, res.Err, ErrInvalidCommand)

	// 2. Persistent group thread routes to Thread ChannelID/Type.
	routeCh, _, done := preRouteChannel(SendCommand{
		FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, Payload: []byte("reply"),
	}, codec)
	require.False(t, done)
	require.Equal(t, ChannelID{ID: groupThread, Type: channelTypeThread}, routeCh)

	// 3. NoPersist group thread routes to Parent ChannelID/Type (prevents phantom RuntimeMeta),
	// and preparedCommandMatchesTarget accepts parent target ONLY for NoPersist thread.
	routeCh, _, done = preRouteChannel(SendCommand{
		FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, NoPersist: true, Payload: []byte("typing"),
	}, codec)
	require.False(t, done)
	require.Equal(t, ChannelID{ID: "g1", Type: 2}, routeCh)

	nopersistCmd := SendCommand{FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, NoPersist: true, Payload: []byte("typing")}
	require.True(t, preparedCommandMatchesTarget(AuthorityTarget{ChannelID: ChannelID{ID: "g1", Type: 2}}, nopersistCmd))
	require.False(t, preparedCommandMatchesTarget(AuthorityTarget{ChannelID: ChannelID{ID: "g1", Type: 2}}, SendCommand{
		FromUID: "alice", ChannelID: groupThread, ChannelType: channelTypeThread, NoPersist: false, Payload: []byte("persist"),
	}))

	// 4. DM NoPersist thread normalizes parent before routing & matches canonical parent target.
	routeCh, _, done = preRouteChannel(SendCommand{
		FromUID: "alice", ChannelID: dmThreadInputBob, ChannelType: channelTypeThread, NormalizePersonChannel: true, NoPersist: true, Payload: []byte("typing"),
	}, codec)
	require.False(t, done)
	require.Equal(t, ChannelID{ID: canonicalDM, Type: channelTypePerson}, routeCh)

	prepCmd, _, done := prepareValidatedCommand(context.Background(), SendCommand{
		FromUID: "alice", ChannelID: dmThreadInputBob, ChannelType: channelTypeThread, NormalizePersonChannel: true, NoPersist: true, Payload: []byte("typing"),
	}, preparePorts{commandChannels: codec}, true)
	require.False(t, done)
	require.Equal(t, dmThreadCanonical, prepCmd.ChannelID)
	require.True(t, preparedCommandMatchesTarget(AuthorityTarget{ChannelID: ChannelID{ID: canonicalDM, Type: channelTypePerson}}, prepCmd))
	require.False(t, preparedCommandMatchesTarget(AuthorityTarget{ChannelID: ChannelID{ID: "g1", Type: 2}, Epoch: 1}, SendCommand{
		ChannelID: groupThread, ChannelType: channelTypeThread, PersonDirectoryFence: metadb.PersonDirectoryAppendFence{ChannelEpoch: 1},
	}))

	// 5. Unsorted DM parent under !NormalizePersonChannel matches canonical route in both preRouteChannel and prepareValidatedCommand.
	nonCanonicalDM := "alice@bob"
	if canonicalDM == nonCanonicalDM {
		nonCanonicalDM = "bob@alice"
	}
	unsortedThread := mustEncodeThreadForTest(t, nonCanonicalDM, 1, 200)
	unsortedCmd := SendCommand{FromUID: "alice", ChannelID: unsortedThread, ChannelType: channelTypeThread, NormalizePersonChannel: false, Payload: []byte("persist")}
	routeCh, _, done = preRouteChannel(unsortedCmd, codec)
	require.False(t, done)
	require.Equal(t, ChannelID{ID: dmThreadCanonical, Type: channelTypeThread}, routeCh)

	prepUnsorted, _, done := prepareValidatedCommand(context.Background(), unsortedCmd, preparePorts{commandChannels: codec}, false)
	require.False(t, done)
	require.Equal(t, dmThreadCanonical, prepUnsorted.ChannelID)
	require.True(t, preparedCommandMatchesTarget(AuthorityTarget{ChannelID: routeCh}, prepUnsorted))

	nopersistUnsorted := unsortedCmd
	nopersistUnsorted.NoPersist = true
	npRouteCh, _, done := preRouteChannel(nopersistUnsorted, codec)
	require.False(t, done)
	require.Equal(t, ChannelID{ID: canonicalDM, Type: channelTypePerson}, npRouteCh)
	require.True(t, preparedCommandMatchesTarget(AuthorityTarget{ChannelID: npRouteCh}, nopersistUnsorted))

	// 6. Custom CommandCodec suffix on parent channel ID is rejected cleanly.
	customCodec := runtimechannelid.CommandCodec{Suffix: "_altcmd"}
	customParentThread := mustEncodeThreadForTest(t, "g1_altcmd", 2, 100)
	_, res, done = preRouteChannel(SendCommand{FromUID: "alice", ChannelID: customParentThread, ChannelType: channelTypeThread, Payload: []byte("x")}, customCodec)
	require.True(t, done)
	require.ErrorIs(t, res.Err, ErrInvalidCommand)

	_, prepRes, done := prepareValidatedCommand(context.Background(), SendCommand{FromUID: "alice", ChannelID: customParentThread, ChannelType: channelTypeThread, Payload: []byte("x")}, preparePorts{commandChannels: customCodec}, true)
	require.True(t, done)
	require.ErrorIs(t, prepRes.err, ErrInvalidCommand)
}

type threadSubscriberSpy struct {
	*recordingSubscriberSourceForRecipientTest
	requests []SubscriberPageRequest
}

func (s *threadSubscriberSpy) NextSubscriberPage(ctx context.Context, req SubscriberPageRequest) (SubscriberPage, error) {
	s.requests = append(s.requests, req)
	return s.recordingSubscriberSourceForRecipientTest.NextSubscriberPage(ctx, req)
}

func TestThreadRecipientDispatchUnwrapsParentWithoutReusingSnapshot(t *testing.T) {
	canonicalDM := runtimechannelid.EncodePersonChannel("alice", "bob")
	dmThread := mustEncodeThreadForTest(t, canonicalDM, 1, 200)
	groupThread := mustEncodeThreadForTest(t, "g1", 2, 100)

	// 1. DM thread delivers to [alice, bob].
	enqueuer := &recordingRecipientEnqueuerForRecipientTest{}
	_, err := dispatchRecipientsForTarget(context.Background(), onlinedelivery.ModeTransient, AuthorityTarget{ChannelID: ChannelID{ID: canonicalDM, Type: 1}}, CommittedEnvelope{
		MessageID:   10,
		MessageSeq:  0,
		ChannelID:   dmThread,
		ChannelType: channelTypeThread,
	}, subscriberCache{}, commitPorts{
		recipientAuthorityResolver: staticRecipientAuthorityResolverForRecipientTest{nodeID: 7},
		deliveryEnqueuer:           enqueuer,
		recipientBatchSize:         16,
	})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"alice", "bob"}, enqueuer.allUIDs())

	// 2. Group thread scans parent group subscriber pages (never thread ID) and skips stale target snapshot cache.
	subSource := &threadSubscriberSpy{
		recordingSubscriberSourceForRecipientTest: &recordingSubscriberSourceForRecipientTest{
			pages: []SubscriberPage{{Recipients: []Recipient{{UID: "alice"}, {UID: "charlie"}}, Done: true}},
		},
	}
	enqueuer2 := &recordingRecipientEnqueuerForRecipientTest{}
	staleCache := subscriberCache{
		ready:           true,
		mutationVersion: 1,
		recipients:      []Recipient{{UID: "stale-only"}},
	}
	target := AuthorityTarget{ChannelID: ChannelID{ID: groupThread, Type: channelTypeThread}, Epoch: 1, LeaderEpoch: 1, RouteGeneration: 1}
	res, err := dispatchRecipientsForTarget(context.Background(), onlinedelivery.ModeDurable, target, CommittedEnvelope{
		MessageID:   11,
		MessageSeq:  1,
		ChannelID:   groupThread,
		ChannelType: channelTypeThread,
	}, staleCache, commitPorts{
		subscribers:                subSource,
		recipientAuthorityResolver: staticRecipientAuthorityResolverForRecipientTest{nodeID: 7},
		deliveryEnqueuer:           enqueuer2,
		recipientBatchSize:         16,
		subscriberPageSize:         16,
	})
	require.NoError(t, err)
	require.Equal(t, 1, subSource.calls)
	require.Equal(t, ChannelID{ID: "g1", Type: 2}, subSource.requests[0].ChannelID)
	require.ElementsMatch(t, []string{"alice", "charlie"}, enqueuer2.allUIDs())
	_ = res
}
