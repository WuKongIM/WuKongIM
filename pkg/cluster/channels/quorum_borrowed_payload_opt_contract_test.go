package channels

import (
	"bytes"
	"context"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/stretchr/testify/require"
)

type retainingQuorumServer struct {
	retained [][]byte
}

func (s *retainingQuorumServer) Handle(_ context.Context, _ ch.NodeID, batch replication.ExchangeBatch) (replication.ExchangeBatchResult, error) {
	return s.HandleInto(context.Background(), 0, batch, nil)
}

func (s *retainingQuorumServer) HandleInto(_ context.Context, _ ch.NodeID, batch replication.ExchangeBatch, dst []replication.ExchangeItemResult) (replication.ExchangeBatchResult, error) {
	items := dst[:0]
	for _, item := range batch.Items {
		for _, rec := range item.Replicate.Records {
			// Deliberately retain decoded payload slice to verify non-borrowed
			// servers receive owned copies isolated from transport buffer reuse.
			s.retained = append(s.retained, rec.Payload)
		}
		items = append(items, replication.ExchangeItemResult{
			RequestID: item.RequestID,
			Replicate: replication.ReplicateResult{
				Status:     replication.ReplicateDurable,
				LastOffset: item.Replicate.Manifest.LastOffset,
				Proof: replication.ReplicateProof{
					ChannelKey: item.Replicate.ChannelKey,
					ChannelID:  item.Replicate.ChannelID,
					Leader:     item.Replicate.Leader,
					Follower:   item.Replicate.Follower,
					Manifest:   item.Replicate.Manifest,
				},
			},
		})
	}
	return replication.ExchangeBatchResult{Version: replication.ExchangeVersion, Items: items}, nil
}

// TestQuorumExchangeHandlerBorrowedPayloadFailureModes verifies:
//  1. A MessageDBFactory-backed ExchangeServer (wrapped in QuorumExchangeGateway)
//     uses borrowed payload decode + pooled record slabs and durably persists
//     exact payloads across consecutive varying-size batches even when the caller
//     overwrites the RPC frame buffer immediately after HandleOwnedRPC returns.
//  2. A server that does NOT advertise SupportsBorrowedPayload receives owned
//     payload copies so overwriting the input frame buffer never mutates retained
//     slices.
func TestQuorumExchangeHandlerBorrowedPayloadFailureModes(t *testing.T) {
	t.Run("messagedb_backed_gateway_persists_exact_payloads_with_buffer_reuse", func(t *testing.T) {
		factory := channelstore.NewMessageDBFactory(t.TempDir())
		t.Cleanup(func() { _ = factory.Close() })
		adapter, err := replication.NewStoreAdapter(replication.StoreAdapterConfig{
			Factory: factory, MaxBatchItems: 32, MaxBatchBytes: 1 << 20,
		})
		require.NoError(t, err)
		srv, err := replication.NewExchangeServer(replication.ExchangeServerConfig{
			LocalNode: 2, Store: adapter, MaxBatchItems: 32, MaxBatchBytes: 1 << 20,
		})
		require.NoError(t, err)
		gw := NewQuorumExchangeGateway(srv)
		require.True(t, gw.supportsBorrowedPayload())

		stub := &quorumRoundTripStub{}
		RegisterQuorumExchangeHandlerOn(stub, gw)
		link, err := NewQuorumPeerLink(1, stub)
		require.NoError(t, err)

		// Send two consecutive batches on the same channel and verify exact stored payloads.
		chID := ch.ChannelID{ID: "borrowed-group-1", Type: 2}
		chKey := ch.ChannelKeyForID(chID)
		var prevTerm uint64
		var prevDigest ch.EntryDigest
		var expectedPayloads [][]byte
		for seq := uint64(1); seq <= 3; seq++ {
			payload := bytes.Repeat([]byte{byte('A' + seq)}, int(24+seq*7))
			expectedPayloads = append(expectedPayloads, bytes.Clone(payload))
			rec := ch.Record{
				ID:                5000 + seq,
				Index:             seq,
				Epoch:             1,
				FromUID:           "u-sender",
				ClientMsgNo:       "cmn-borrowed-" + string(rune('0'+seq)),
				ServerTimestampMS: 1700000000000 + int64(seq),
				Payload:           payload,
				SizeBytes:         len(payload),
			}
			var cmdID ch.CommandID
			cmdID[0] = byte(seq)
			manifest, entries, ok := ch.SealProposalManifest(ch.ProposalManifest{
				Version:        ch.ProposalManifestVersion,
				ChannelEpoch:   1,
				LeaderTerm:     2,
				FenceVersion:   1,
				CommandID:      cmdID,
				BaseOffset:     seq - 1,
				LastOffset:     seq,
				PreviousTerm:   prevTerm,
				PreviousIndex:  seq - 1,
				PreviousDigest: prevDigest,
			}, []ch.Record{rec})
			require.True(t, ok)
			prevTerm = 2
			prevDigest = entries[0].Digest

			req := replication.ReplicateRequest{
				ChannelKey:                chKey,
				ChannelID:                 chID,
				Leader:                    1,
				Follower:                  2,
				Manifest:                  manifest,
				Records:                   []ch.Record{rec},
				Committed:                 seq - 1,
				ServerAllocatedMessageIDs: true,
			}
			res, err := link.ExchangeInto(context.Background(), 2, replication.ExchangeBatch{
				Version:  replication.ExchangeVersion,
				Priority: replication.ExchangePriorityForeground,
				Items: []replication.ExchangeItem{{
					RequestID: seq,
					Kind:      replication.ExchangeReplicate,
					Replicate: &req,
				}},
			}, nil)
			require.NoError(t, err)
			require.Len(t, res.Items, 1)
			require.Equal(t, replication.ReplicateDurable, res.Items[0].Replicate.Status)
		}

		// Read back from durable store and confirm every payload survived intact.
		cs, err := factory.ChannelStore(chKey, chID)
		require.NoError(t, err)
		defer cs.Close()
		loaded, err := cs.ReadLog(context.Background(), channelstore.ReadLogRequest{
			FromOffset: 1,
			MaxOffset:  3,
			MaxBytes:   1 << 20,
		})
		require.NoError(t, err)
		require.Len(t, loaded.Records, 3)
		for i, want := range expectedPayloads {
			require.Equal(t, want, loaded.Records[i].Payload)
		}
	})

	t.Run("non_borrowed_server_receives_owned_copies_when_frame_mutated", func(t *testing.T) {
		srv := &retainingQuorumServer{}
		gw := NewQuorumExchangeGateway(srv)
		require.False(t, gw.supportsBorrowedPayload())

		stub := &quorumRoundTripStub{}
		RegisterQuorumExchangeHandlerOn(stub, gw)
		batch := sampleQuorumExchangeBatch(2, 1)
		encoded, err := replication.EncodeExchangeBatch(batch)
		require.NoError(t, err)
		frame := append([]byte{1}, encoded...)
		want := bytes.Clone(batch.Items[0].Replicate.Records[0].Payload)

		_, err = stub.handler.HandleRPC(context.Background(), frame)
		require.NoError(t, err)
		// Immediately clobber the entire RPC input frame buffer.
		for i := range frame {
			frame[i] = 0xAA
		}
		require.Len(t, srv.retained, 2)
		require.Equal(t, want, srv.retained[0], "non-borrowed server must keep owned payload copy")
	})
}
