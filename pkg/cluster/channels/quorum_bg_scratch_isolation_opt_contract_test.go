package channels

import (
	"context"
	"encoding/binary"
	"fmt"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/stretchr/testify/require"
)

func makeEncodedQuorumFrameWithPriority(t testing.TB, origin ch.NodeID, n int, priority replication.ExchangePriority) []byte {
	t.Helper()
	items := make([]replication.ExchangeItem, n)
	for i := 0; i < n; i++ {
		chID := fmt.Sprintf("qbg-%d-%03d", priority, i)
		rec := ch.Record{
			ID:                uint64(i + 1),
			Epoch:             1,
			ClientMsgNo:       fmt.Sprintf("c-%d-%d", priority, i),
			FromUID:           "u1",
			ServerTimestampMS: 1,
			Payload:           []byte("quorum-bg-payload"),
			SizeBytes:         len("quorum-bg-payload"),
		}
		manifest, _, ok := ch.SealProposalManifest(ch.ProposalManifest{
			Version:      ch.ProposalManifestVersion,
			ChannelEpoch: 1,
			LeaderTerm:   1,
			FenceVersion: 1,
			CommandID:    ch.CommandID{byte(priority), byte(i + 1), 1},
			BaseOffset:   0,
			LastOffset:   1,
		}, []ch.Record{rec})
		require.True(t, ok)
		req := replication.ReplicateRequest{
			ChannelKey: ch.ChannelKey("2:" + chID),
			ChannelID:  ch.ChannelID{ID: chID, Type: 2},
			Leader:     origin,
			Follower:   2,
			Manifest:   manifest,
			Records:    []ch.Record{rec},
		}
		items[i] = replication.ExchangeItem{
			RequestID: uint64(i + 1),
			Kind:      replication.ExchangeReplicate,
			Replicate: &req,
		}
	}
	body, err := replication.EncodeExchangeBatch(replication.ExchangeBatch{
		Version:  replication.ExchangeVersion,
		Priority: priority,
		Items:    items,
	})
	require.NoError(t, err)
	var prefix [binary.MaxVarintLen64]byte
	pn := binary.PutUvarint(prefix[:], uint64(origin))
	frame := make([]byte, pn+len(body))
	copy(frame, prefix[:pn])
	copy(frame[pn:], body)
	return frame
}

// TestQuorumTransportBgScratchIsolationOptContract verifies Round 21 Layer-1
// foreground/background scratch isolation in RegisterQuorumExchangeHandlerOn:
//  1. PeekExchangeBatchPriority parses foreground/background priorities and
//     fails closed on empty, truncated, wrong-version, and invalid-priority frames.
//  2. Handling a 128-item ExchangePriorityBackground RPC frame recycles into
//     bgFree (bounded <= maxPooledQuorumExchangeBgFree) without populating
//     foreground free.
//  3. A subsequent 8-item ExchangePriorityForeground RPC borrows/recycles from
//     foreground free without inheriting 128-item background slice capacities.
//  4. Malformed frames fail closed without poisoning either freelist.
func TestQuorumTransportBgScratchIsolationOptContract(t *testing.T) {
	t.Run("peek_exchange_batch_priority", func(t *testing.T) {
		fgFrame := makeEncodedQuorumFrameWithPriority(t, 1, 2, replication.ExchangePriorityForeground)
		_, pn := binary.Uvarint(fgFrame)
		p, ok := replication.PeekExchangeBatchPriority(fgFrame[pn:])
		require.True(t, ok)
		require.Equal(t, replication.ExchangePriorityForeground, p)

		bgFrame := makeEncodedQuorumFrameWithPriority(t, 1, 2, replication.ExchangePriorityBackground)
		_, pn = binary.Uvarint(bgFrame)
		p, ok = replication.PeekExchangeBatchPriority(bgFrame[pn:])
		require.True(t, ok)
		require.Equal(t, replication.ExchangePriorityBackground, p)

		// Malformed / edge inputs must fail closed.
		for _, bad := range [][]byte{
			nil,
			{},
			{byte(replication.ExchangeVersion)}, // truncated before priority
			{0, byte(replication.ExchangePriorityForeground)},                  // wrong version
			{byte(replication.ExchangeVersion), 2},                             // invalid priority 2
			{byte(replication.ExchangeVersion), 99},                            // invalid priority 99
			{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, // varint overflow
		} {
			_, ok := replication.PeekExchangeBatchPriority(bad)
			require.False(t, ok, "expected malformed frame %x to fail closed", bad)
		}
	})

	t.Run("scratch_pool_isolates_background_from_foreground", func(t *testing.T) {
		var pool quorumExchangeScratchPool

		bg := pool.borrowFor(replication.ExchangePriorityBackground)
		bg.items = make([]replication.ExchangeItem, 0, 128)
		bg.replicates = make([]replication.ReplicateRequest, 0, 128)
		bg.records = make([]ch.Record, 0, 128)
		bg.resultItems = make([]replication.ExchangeItemResult, 0, 128)
		pool.releaseFor(replication.ExchangePriorityBackground, bg)

		pool.mu.Lock()
		fgLen := len(pool.free)
		bgLen := len(pool.bgFree)
		pool.mu.Unlock()
		require.Equal(t, 0, fgLen, "background release must not populate foreground free")
		require.Equal(t, 1, bgLen)

		// Subsequent foreground borrow must not inherit 128-item background scratch.
		fg := pool.borrowFor(replication.ExchangePriorityForeground)
		require.NotSame(t, bg, fg)
		require.Less(t, cap(fg.items), 128)
		pool.releaseFor(replication.ExchangePriorityForeground, fg)

		// Cap bgFree at maxPooledQuorumExchangeBgFree.
		for i := 0; i < maxPooledQuorumExchangeBgFree+4; i++ {
			pool.releaseFor(replication.ExchangePriorityBackground, &quorumExchangeHandlerScratch{})
		}
		pool.mu.Lock()
		bgBounded := len(pool.bgFree)
		pool.mu.Unlock()
		require.Equal(t, maxPooledQuorumExchangeBgFree, bgBounded)
	})

	t.Run("handler_routes_bg_and_fg_and_rejects_malformed", func(t *testing.T) {
		reg := &captureOwnedRegistrar{}
		RegisterQuorumExchangeHandlerOn(reg, poolAlignQuorumServer{})
		ctx := context.Background()

		bgFrame := makeEncodedQuorumFrameWithPriority(t, 1, 128, replication.ExchangePriorityBackground)
		enc, fb, err := reg.handler.HandleOwnedRPC(ctx, bgFrame)
		require.NoError(t, err)
		var raw []byte
		if enc.Valid() {
			raw = append([]byte(nil), enc.PayloadBytes()...)
			enc.Release()
		} else {
			raw = fb
		}
		decoded, err := replication.DecodeExchangeBatchResult(raw)
		require.NoError(t, err)
		require.Len(t, decoded.Items, 128)

		// Malformed frame must fail closed.
		_, _, err = reg.handler.HandleOwnedRPC(ctx, []byte{1, 0xff, 0xff})
		require.Error(t, err)

		// Subsequent 8-item foreground frame succeeds cleanly.
		fgFrame := makeEncodedQuorumFrameWithPriority(t, 1, 8, replication.ExchangePriorityForeground)
		enc2, fb2, err := reg.handler.HandleOwnedRPC(ctx, fgFrame)
		require.NoError(t, err)
		if enc2.Valid() {
			raw = append([]byte(nil), enc2.PayloadBytes()...)
			enc2.Release()
		} else {
			raw = fb2
		}
		decoded2, err := replication.DecodeExchangeBatchResult(raw)
		require.NoError(t, err)
		require.Len(t, decoded2.Items, 8)
	})
}
