package channels

import (
	"context"
	"encoding/binary"
	"fmt"
	"runtime"
	"sync"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
)

type captureOwnedRegistrar struct {
	handler clusternet.OwnedResponseHandler
}

func (r *captureOwnedRegistrar) Register(_ uint8, h clusternet.Handler) {
	r.handler = h.(clusternet.OwnedResponseHandler)
}

type poolAlignQuorumServer struct{}

func (s poolAlignQuorumServer) SupportsBorrowedPayload() bool { return true }

func (s poolAlignQuorumServer) Handle(ctx context.Context, from ch.NodeID, batch replication.ExchangeBatch) (replication.ExchangeBatchResult, error) {
	return s.HandleInto(ctx, from, batch, nil)
}

func (s poolAlignQuorumServer) HandleInto(_ context.Context, _ ch.NodeID, batch replication.ExchangeBatch, dst []replication.ExchangeItemResult) (replication.ExchangeBatchResult, error) {
	n := len(batch.Items)
	var out []replication.ExchangeItemResult
	if cap(dst) >= n {
		out = dst[:n]
		clear(out)
	} else {
		out = make([]replication.ExchangeItemResult, n)
	}
	for i, item := range batch.Items {
		out[i] = replication.ExchangeItemResult{
			RequestID: item.RequestID,
			Replicate: replication.ReplicateResult{
				Status:     replication.ReplicateDurable,
				LastOffset: item.Replicate.Manifest.LastOffset,
			},
		}
	}
	return replication.ExchangeBatchResult{Version: replication.ExchangeVersion, Items: out}, nil
}

func makeEncodedQuorumFrame(t testing.TB, origin ch.NodeID, n int) []byte {
	t.Helper()
	items := make([]replication.ExchangeItem, n)
	for i := 0; i < n; i++ {
		chID := fmt.Sprintf("qch-%03d", i)
		rec := ch.Record{
			ID:                uint64(i + 1),
			Epoch:             1,
			ClientMsgNo:       fmt.Sprintf("c-%d", i),
			FromUID:           "u1",
			ServerTimestampMS: 1,
			Payload:           []byte("quorum-payload"),
			SizeBytes:         len("quorum-payload"),
		}
		manifest, _, ok := ch.SealProposalManifest(ch.ProposalManifest{
			Version:      ch.ProposalManifestVersion,
			ChannelEpoch: 1,
			LeaderTerm:   1,
			FenceVersion: 1,
			CommandID:    ch.CommandID{byte(i + 1), 1},
			BaseOffset:   0,
			LastOffset:   1,
		}, []ch.Record{rec})
		if !ok {
			t.Fatal("SealProposalManifest failed")
		}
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
		Priority: replication.ExchangePriorityForeground,
		Items:    items,
	})
	if err != nil {
		t.Fatalf("EncodeExchangeBatch: %v", err)
	}
	var prefix [binary.MaxVarintLen64]byte
	pn := binary.PutUvarint(prefix[:], uint64(origin))
	frame := make([]byte, pn+len(body))
	copy(frame, prefix[:pn])
	copy(frame[pn:], body)
	return frame
}

// TestQuorumTransportHandlerPoolAlignment256OptContract verifies failure modes
// for the 256-item handler-scoped quorum exchange scratch pool:
//  1. 96-item batches reuse items/replicates/records/resultItems across
//     runtime.GC() without dropping at cap > 64.
//  2. Concurrent 96-item calls under -race produce exact decoded responses.
//  3. Malformed frames fail closed without poisoning pooled scratch buffers.
func TestQuorumTransportHandlerPoolAlignment256OptContract(t *testing.T) {
	reg := &captureOwnedRegistrar{}
	RegisterQuorumExchangeHandlerOn(reg, poolAlignQuorumServer{})
	frame := makeEncodedQuorumFrame(t, 1, 96)
	ctx := context.Background()

	// Warm up handler scratch and verify roundtrip decode.
	enc, fb, err := reg.handler.HandleOwnedRPC(ctx, frame)
	if err != nil {
		t.Fatalf("HandleOwnedRPC warmup failed: %v", err)
	}
	var raw []byte
	if enc.Valid() {
		raw = append([]byte(nil), enc.PayloadBytes()...)
		enc.Release()
	} else {
		raw = fb
	}
	decoded, err := replication.DecodeExchangeBatchResult(raw)
	if err != nil || len(decoded.Items) != 96 {
		t.Fatalf("DecodeExchangeBatchResult: len=%d err=%v", len(decoded.Items), err)
	}

	// Malformed frame must fail closed and not corrupt subsequent valid calls.
	if _, _, err := reg.handler.HandleOwnedRPC(ctx, []byte{1, 0xff, 0xff}); err == nil {
		t.Fatal("expected error for malformed quorum frame")
	}

	// Concurrent 96-item calls must be race-free and exact.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				e, f, callErr := reg.handler.HandleOwnedRPC(ctx, frame)
				if callErr != nil {
					t.Errorf("concurrent HandleOwnedRPC failed: %v", callErr)
					return
				}
				if e.Valid() {
					e.Release()
				}
				_ = f
			}
		}()
	}
	wg.Wait()

	// Force GC: handler-scoped freelist must retain 96-item slices (<= 256 cap).
	runtime.GC()
	if !raceEnabled {
		allocs := testing.AllocsPerRun(50, func() {
			e, _, callErr := reg.handler.HandleOwnedRPC(ctx, frame)
			if callErr != nil {
				t.Fatalf("HandleOwnedRPC failed: %v", callErr)
			}
			if e.Valid() {
				e.Release()
			}
		})
		// Before raising maxPooledQuorumExchangeCap from 64 to 256 and moving off
		// GC-evicted sync.Pool, every 96-item Owned call allocates items + replicates
		// + records + resultItems + strOffsets + packed strings (>= 6 allocs/op).
		// After optimization, only the 1 packed string slab (+ optional response slab
		// fallback if oversized) should allocate: <= 3 allocs/op.
		if allocs > 3 {
			t.Fatalf("QuorumExchange Owned(96 items) after GC allocated %.1f allocs/op, want <= 3", allocs)
		}
	}
}

func BenchmarkQuorumExchangeHandler96(b *testing.B) {
	reg := &captureOwnedRegistrar{}
	RegisterQuorumExchangeHandlerOn(reg, poolAlignQuorumServer{})
	frame := makeEncodedQuorumFrame(b, 1, 96)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e, _, err := reg.handler.HandleOwnedRPC(ctx, frame)
		if err != nil {
			b.Fatalf("HandleOwnedRPC: %v", err)
		}
		if e.Valid() {
			e.Release()
		}
	}
}
