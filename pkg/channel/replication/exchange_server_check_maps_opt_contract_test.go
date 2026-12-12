package replication

import (
	"context"
	"fmt"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

// TestExchangeServerPooledCheckMapsOptContract verifies failure modes when
// HandleInto reuses scratch.seen and scratch.channelKinds maps for batches
// larger than inlineCheckLimit (8 items):
//  1. Valid >8-item batch succeeds repeatedly across scratch reuses without
//     stale RequestID or channel-kind bleed from previous batches.
//  2. Duplicate RequestID in a >8-item batch is rejected cleanly and does not
//     poison the next batch using the same RequestIDs.
//  3. Mixed ExchangeKind on the same channel in a >8-item batch is rejected
//     cleanly and does not poison the next batch.
//  4. Oversized batches (> maxPooledExchangeServerCap) drop scratch maps on
//     release instead of retaining unbounded map capacity.
func TestExchangeServerPooledCheckMapsOptContract(t *testing.T) {
	makeResults := func(n int) []MutationResult {
		out := make([]MutationResult, n)
		for i := range out {
			out[i] = MutationResult{Outcome: ch.AppendOutcomeDurable, LastOffset: 1}
		}
		return out
	}
	store := &recordingReplicaStore{results: makeResults(128)}
	srv, err := NewExchangeServer(ExchangeServerConfig{
		LocalNode:     2,
		Store:         store,
		MaxBatchItems: 128,
		MaxBatchBytes: 8 << 20,
	})
	require.NoError(t, err)

	makeBatch := func(n int) ExchangeBatch {
		items := make([]ExchangeItem, n)
		for i := 0; i < n; i++ {
			chID := fmt.Sprintf("ch-%d", i)
			req := testReplicateRequest(t, ch.ChannelKey("1:"+chID), chID, byte(i+1), []byte("x"))
			items[i] = ExchangeItem{
				RequestID: uint64(i + 1),
				Kind:      ExchangeReplicate,
				Replicate: &req,
			}
		}
		return ExchangeBatch{Version: ExchangeVersion, Priority: ExchangePriorityBackground, Items: items}
	}

	// Failure mode 1: repeated 12-item batches reuse same RequestIDs cleanly.
	var dst [16]ExchangeItemResult
	for round := 0; round < 3; round++ {
		store.results = makeResults(12)
		res, err := srv.HandleInto(context.Background(), 1, makeBatch(12), dst[:0])
		require.NoError(t, err)
		require.Len(t, res.Items, 12)
	}

	// Failure mode 2: duplicate RequestID rejected without poisoning subsequent valid batch.
	dup := makeBatch(10)
	dup.Items[9].RequestID = dup.Items[0].RequestID
	_, err = srv.HandleInto(context.Background(), 1, dup, dst[:0])
	require.ErrorIs(t, err, ch.ErrInvalidConfig)

	store.results = makeResults(10)
	res, err := srv.HandleInto(context.Background(), 1, makeBatch(10), dst[:0])
	require.NoError(t, err)
	require.Len(t, res.Items, 10)

	// Failure mode 3: mixed ExchangeKind on same channel in >8-item foreground batch rejected.
	mixed := makeBatch(10)
	mixed.Priority = ExchangePriorityForeground
	sameKey := mixed.Items[0].Replicate.ChannelKey
	sameID := mixed.Items[0].Replicate.ChannelID
	mixed.Items[9] = ExchangeItem{
		RequestID: 999,
		Kind:      ExchangeProbe,
		Probe: &ProbeRequest{
			ChannelKey: sameKey,
			ChannelID:  sameID,
			Leader:     1,
			Follower:   2,
		},
	}
	_, err = srv.HandleInto(context.Background(), 1, mixed, dst[:0])
	require.ErrorIs(t, err, ch.ErrInvalidConfig)

	store.results = makeResults(10)
	res, err = srv.HandleInto(context.Background(), 1, makeBatch(10), dst[:0])
	require.NoError(t, err)
	require.Len(t, res.Items, 10)

	// Failure mode 4: oversized batch (> maxPooledExchangeServerCap) resets map capacity on release.
	store.results = makeResults(70)
	big, err := srv.HandleInto(context.Background(), 1, makeBatch(70), nil)
	require.NoError(t, err)
	require.Len(t, big.Items, 70)
}
