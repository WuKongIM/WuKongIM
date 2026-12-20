package cluster

import (
	"context"
	"errors"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// TestChannelAppendClientResolveWithMetadataOptContract verifies that
// ResolveAppendAuthorityWithMetadata skips GetChannelMetadataAuthoritative when
// caller-supplied fresh permission metadata matches the canonical channel while
// preserving all runtime-authority validation and error mapping.
func TestChannelAppendClientResolveWithMetadataOptContract(t *testing.T) {
	channelID := channelappend.ChannelID{ID: "room", Type: 2}
	node := &channelAppendNodeForTest{
		nodeID: 1,
		meta: channelruntime.Meta{
			ID:              channelruntime.ChannelID{ID: channelID.ID, Type: channelID.Type},
			Key:             "2:room",
			Leader:          3,
			Epoch:           11,
			LeaderEpoch:     7,
			RouteGeneration: 23,
			WriteFence:      channelruntime.WriteFence{Token: "m1", Version: 2},
		},
		channel: metadb.Channel{
			ChannelID:                 channelID.ID,
			ChannelType:               int64(channelID.Type),
			Large:                     0,
			SubscriberMutationVersion: 99,
		},
	}
	client := NewChannelAppendClient(node, nil, NewChannelAppendMetadataCache())

	target, err := client.ResolveAppendAuthorityWithMetadata(
		context.Background(),
		channelID,
		channelappend.AuthoritativeChannelMetadata{
			ChannelID:                 channelID,
			Large:                     true,
			SubscriberMutationVersion: 19,
			Valid:                     true,
		},
	)
	if err != nil {
		t.Fatalf("ResolveAppendAuthorityWithMetadata() error = %v", err)
	}
	if node.metadataCalls != 0 {
		t.Fatalf("GetChannelMetadataAuthoritative calls = %d, want 0", node.metadataCalls)
	}
	if !target.Large || target.SubscriberMutationVersion != 19 || target.LeaderNodeID != 3 || target.Epoch != 11 || target.LeaderEpoch != 7 || !target.WriteFenced {
		t.Fatalf("target = %+v, want mapped runtime + metadata", target)
	}

	// Invalid/mismatched metadata falls back to full ResolveAppendAuthority.
	target2, err := client.ResolveAppendAuthorityWithMetadata(
		context.Background(),
		channelID,
		channelappend.AuthoritativeChannelMetadata{ChannelID: channelappend.ChannelID{ID: "other", Type: 2}, Valid: true},
	)
	if err != nil || node.metadataCalls != 1 || target2.SubscriberMutationVersion != 99 {
		t.Fatalf("fallback = (%+v, err=%v, metadataCalls=%d), want fallback to node metadata 99", target2, err, node.metadataCalls)
	}

	// Canceled context fails closed without calling node.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ResolveAppendAuthorityWithMetadata(canceledCtx, channelID, channelappend.AuthoritativeChannelMetadata{ChannelID: channelID, Valid: true}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled err = %v, want context.Canceled", err)
	}
}
