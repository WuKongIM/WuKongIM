package channels

import (
	"context"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"github.com/stretchr/testify/require"
)

type quorumRoundTripStub struct {
	handler  clusternet.Handler
	handlers map[uint8]clusternet.Handler
}

func (s *quorumRoundTripStub) Register(serviceID uint8, handler clusternet.Handler) {
	if s.handlers == nil {
		s.handlers = make(map[uint8]clusternet.Handler, 2)
	}
	s.handler = handler
	s.handlers[serviceID] = handler
}

func (s *quorumRoundTripStub) handlerFor(serviceID uint8) (clusternet.Handler, error) {
	if h := s.handlers[serviceID]; h != nil {
		return h, nil
	}
	return nil, clusternet.ErrServiceNotFound
}

func (s *quorumRoundTripStub) Call(ctx context.Context, _ uint64, serviceID uint8, payload []byte) ([]byte, error) {
	h, err := s.handlerFor(serviceID)
	if err != nil {
		return nil, err
	}
	return h.HandleRPC(ctx, payload)
}

func (s *quorumRoundTripStub) CallOwned(ctx context.Context, _ uint64, serviceID uint8, payload transport.OwnedBuffer) ([]byte, error) {
	defer payload.Release()
	h, err := s.handlerFor(serviceID)
	if err != nil {
		return nil, err
	}
	return h.HandleRPC(ctx, payload.Bytes())
}

func (s *quorumRoundTripStub) CallOwnedResponse(ctx context.Context, _ uint64, serviceID uint8, payload transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	defer payload.Release()
	h, err := s.handlerFor(serviceID)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	if owned, ok := h.(clusternet.OwnedResponseHandler); ok {
		enc, raw, err := owned.HandleOwnedRPC(ctx, payload.Bytes())
		if err != nil {
			return transport.OwnedBuffer{}, err
		}
		if enc.Valid() {
			return transport.NewOwnedBuffer(enc.PayloadBytes(), func([]byte) { enc.Release() }), nil
		}
		return transport.NewOwnedBuffer(raw, nil), nil
	}
	resp, err := h.HandleRPC(ctx, payload.Bytes())
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	return transport.NewOwnedBuffer(resp, nil), nil
}

type plainQuorumCaller struct {
	handlers map[uint8]clusternet.Handler
	reqs     [][]byte
}

func (c *plainQuorumCaller) Call(ctx context.Context, _ uint64, serviceID uint8, payload []byte) ([]byte, error) {
	// Intentionally retain payload slice to verify pooled request buffers are detached for plain Caller.
	c.reqs = append(c.reqs, payload)
	h := c.handlers[serviceID]
	if h == nil {
		return nil, clusternet.ErrServiceNotFound
	}
	return h.HandleRPC(ctx, payload)
}

type echoQuorumExchangeServer struct{}

func (echoQuorumExchangeServer) Handle(_ context.Context, _ ch.NodeID, batch replication.ExchangeBatch) (replication.ExchangeBatchResult, error) {
	return echoQuorumExchangeServer{}.HandleInto(context.Background(), 0, batch, nil)
}

func (echoQuorumExchangeServer) HandleInto(_ context.Context, _ ch.NodeID, batch replication.ExchangeBatch, dst []replication.ExchangeItemResult) (replication.ExchangeBatchResult, error) {
	var items []replication.ExchangeItemResult
	if cap(dst) >= len(batch.Items) {
		items = dst[:len(batch.Items)]
		clear(items)
	} else {
		items = make([]replication.ExchangeItemResult, len(batch.Items))
	}
	for i, item := range batch.Items {
		items[i] = replication.ExchangeItemResult{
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
		}
	}
	return replication.ExchangeBatchResult{
		Version: replication.ExchangeVersion,
		Items:   items,
	}, nil
}

func sampleQuorumExchangeBatch(count int, seqBase uint64) replication.ExchangeBatch {
	items := make([]replication.ExchangeItem, count)
	now := time.UnixMilli(1700000000000).UnixMilli()
	for i := range items {
		offset := seqBase + uint64(i)
		rec := ch.Record{
			ID:                1000 + offset,
			Index:             offset,
			Epoch:             1,
			FromUID:           "u-sender",
			ClientMsgNo:       "cmn-quorum-opt",
			ServerTimestampMS: now,
			Payload:           []byte("quorum-exchange-payload-bytes"),
			SizeBytes:         len("quorum-exchange-payload-bytes"),
		}
		var prevTerm uint64
		var prevDigest ch.EntryDigest
		if offset > 1 {
			prevTerm = 2
			prevDigest = ch.EntryDigest{1}
		}
		manifest, _, ok := ch.SealProposalManifest(ch.ProposalManifest{
			Version:        ch.ProposalManifestVersion,
			ChannelEpoch:   1,
			LeaderTerm:     2,
			FenceVersion:   1,
			CommandID:      ch.CommandID{byte(offset), byte(offset >> 8), 1},
			BaseOffset:     offset - 1,
			LastOffset:     offset,
			PreviousIndex:  offset - 1,
			PreviousTerm:   prevTerm,
			PreviousDigest: prevDigest,
		}, []ch.Record{rec})
		if !ok {
			panic("SealProposalManifest failed")
		}
		req := replication.ReplicateRequest{
			ChannelKey: ch.ChannelKey("2:group-quorum"),
			ChannelID:  ch.ChannelID{ID: "group-quorum", Type: 2},
			Leader:     1,
			Follower:   2,
			Manifest:   manifest,
			Records:    []ch.Record{rec},
			Committed:  offset - 1,
		}
		items[i] = replication.ExchangeItem{
			RequestID: uint64(i + 1),
			Kind:      replication.ExchangeReplicate,
			Replicate: &req,
		}
	}
	return replication.ExchangeBatch{
		Version:  replication.ExchangeVersion,
		Priority: replication.ExchangePriorityForeground,
		Items:    items,
	}
}

// TestQuorumPeerLinkOwnedAndPlainFallbackContracts verifies exact wire parity
// and buffer non-aliasing across both OwnedResponseCaller/OwnedHandler and
// plain Caller paths.
func TestQuorumPeerLinkOwnedAndPlainFallbackContracts(t *testing.T) {
	t.Parallel()

	stub := &quorumRoundTripStub{}
	RegisterQuorumExchangeHandlerOn(stub, echoQuorumExchangeServer{})

	ownedLink, err := NewQuorumPeerLink(1, stub)
	require.NoError(t, err)

	plainCaller := &plainQuorumCaller{handlers: stub.handlers}
	plainLink, err := NewQuorumPeerLink(1, plainCaller)
	require.NoError(t, err)

	ctx := context.Background()
	dst := make([]replication.ExchangeItemResult, 0, 8)
	for round := range 4 {
		batch := sampleQuorumExchangeBatch(4, uint64(round*10+1))
		gotOwned, err := ownedLink.ExchangeInto(ctx, 2, batch, dst[:0])
		require.NoError(t, err)
		dst = gotOwned.Items

		gotPlain, err := plainLink.ExchangeInto(ctx, 2, batch, nil)
		require.NoError(t, err)
		require.Equal(t, gotPlain, gotOwned)
	}

	// Verify plain Caller's retained request buffers were detached (never clobbered by later rounds).
	require.Len(t, plainCaller.reqs, 4)
	for i := 1; i < len(plainCaller.reqs); i++ {
		require.NotEqual(t, plainCaller.reqs[i-1], plainCaller.reqs[i], "plain Caller retained request frame was overwritten by buffer reuse")
	}
}

func BenchmarkQuorumPeerLinkExchangeOwned4(b *testing.B) {
	stub := &quorumRoundTripStub{}
	RegisterQuorumExchangeHandlerOn(stub, echoQuorumExchangeServer{})
	link, err := NewQuorumPeerLink(1, stub)
	if err != nil {
		b.Fatalf("NewQuorumPeerLink: %v", err)
	}
	ctx := context.Background()
	batch := sampleQuorumExchangeBatch(4, 1)
	dst := make([]replication.ExchangeItemResult, 0, 8)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		res, err := link.ExchangeInto(ctx, 2, batch, dst[:0])
		if err != nil || len(res.Items) != 4 {
			b.Fatalf("ExchangeInto: len=%d err=%v", len(res.Items), err)
		}
		dst = res.Items
	}
}
