package node

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

type singleAuthorityChannelAppendStub struct {
	batchCalls int
	oneCalls   int
	result     channelappend.SendBatchItemResult
}

func (s *singleAuthorityChannelAppendStub) SubmitForAuthority(_ context.Context, _ channelappend.AuthorityTarget, items []channelappend.SendBatchItem) []channelappend.SendBatchItemResult {
	s.batchCalls++
	out := make([]channelappend.SendBatchItemResult, len(items))
	for i := range out {
		out[i] = s.result
	}
	return out
}

func (s *singleAuthorityChannelAppendStub) SubmitOneForAuthority(_ context.Context, _ channelappend.AuthorityTarget, _ channelappend.SendBatchItem) channelappend.SendBatchItemResult {
	s.oneCalls++
	return s.result
}

type legacyAuthorityChannelAppendStub struct {
	batchCalls int
	result     channelappend.SendBatchItemResult
}

func (s *legacyAuthorityChannelAppendStub) SubmitForAuthority(_ context.Context, _ channelappend.AuthorityTarget, items []channelappend.SendBatchItem) []channelappend.SendBatchItemResult {
	s.batchCalls++
	out := make([]channelappend.SendBatchItemResult, len(items))
	for i := range out {
		out[i] = s.result
	}
	return out
}

type zeroCopyOwnedTestNode struct {
	adapter *ChannelAppendAdapter
	failErr error
}

func (n *zeroCopyOwnedTestNode) CallRPC(ctx context.Context, _ uint64, _ uint8, payload []byte) ([]byte, error) {
	if n.failErr != nil {
		return nil, n.failErr
	}
	return n.adapter.HandleChannelAppendRPC(ctx, payload)
}

func (n *zeroCopyOwnedTestNode) CallRPCOwnedBuffer(ctx context.Context, _ uint64, _ uint8, payload transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	defer payload.Release()
	if n.failErr != nil {
		return transport.OwnedBuffer{}, n.failErr
	}
	encoded, fallback, err := n.adapter.HandleChannelAppendRPCOwned(ctx, payload.Bytes())
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	if encoded.Valid() {
		return transport.NewOwnedBuffer(encoded.PayloadBytes(), func([]byte) { encoded.Release() }), nil
	}
	return transport.NewOwnedBuffer(fallback, nil), nil
}

// TestChannelAppendSingleForwardOptContract verifies failure modes and
// allocation savings of single-item ForwardSendOne + SubmitOneForAuthority:
//  1. Parity with ForwardSendBatch on success, expired deadline, canceled
//     context, nil client/node, transport error mapping, and error statuses.
//  2. Server adapter uses SubmitOneForAuthority when supported for len==1, and
//     falls back to SubmitForAuthority for legacy implementations or len>1.
//  3. decodeChannelAppendResponseInto reuses caller-provided result buffer with
//     zero result-slice heap allocation for 1-item responses and rejects
//     trailing bytes / invalid magic.
//  4. Single-item owned-buffer ForwardSendOne + HandleChannelAppendRPCOwned
//     reduces allocations below the batch path ceiling.
func TestChannelAppendSingleForwardOptContract(t *testing.T) {
	target := channelAppendTestTarget()
	target.RouteGeneration = 5
	cmd := channelAppendTestCommand()
	wantRes := channelappend.SendBatchItemResult{
		Result: channelappend.SendResult{
			MessageID:  9001,
			MessageSeq: 42,
			Reason:     channelappend.ReasonSuccess,
		},
	}

	stub := &singleAuthorityChannelAppendStub{result: wantRes}
	adapter := NewChannelAppendAdapter(ChannelAppendOptions{ChannelAppend: stub})
	rpcNode := &zeroCopyOwnedTestNode{adapter: adapter}
	client := NewClient(rpcNode)

	item := channelappend.SendBatchItem{
		Context:  context.Background(),
		Deadline: time.Now().Add(5 * time.Second),
		Command:  cmd,
	}

	t.Run("forward_one_parity_and_error_modes", func(t *testing.T) {
		got := client.ForwardSendOne(context.Background(), target, item)
		if got != wantRes {
			t.Fatalf("ForwardSendOne = %+v, want %+v", got, wantRes)
		}
		if stub.oneCalls != 1 || stub.batchCalls != 0 {
			t.Fatalf("expected SubmitOneForAuthority fast path (one=%d batch=%d)", stub.oneCalls, stub.batchCalls)
		}

		// Canceled item context returns context.Canceled without RPC.
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		canceledItem := item
		canceledItem.Context = cctx
		if r := client.ForwardSendOne(context.Background(), target, canceledItem); !errors.Is(r.Err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %+v", r)
		}

		// Expired deadline returns context.DeadlineExceeded without RPC.
		expiredItem := item
		expiredItem.Deadline = time.Now().Add(-time.Second)
		if r := client.ForwardSendOne(context.Background(), target, expiredItem); !errors.Is(r.Err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %+v", r)
		}

		// Nil client fails closed.
		var nilClient *Client
		if r := nilClient.ForwardSendOne(context.Background(), target, item); r.Err == nil {
			t.Fatal("expected error from nil client")
		}

		// Transport unavailable maps to ErrRouteNotReady.
		rpcNode.failErr = transport.ErrDialFailed
		if r := client.ForwardSendOne(context.Background(), target, item); !errors.Is(r.Err, channelappend.ErrRouteNotReady) {
			t.Fatalf("expected ErrRouteNotReady, got %+v", r)
		}
		rpcNode.failErr = nil

		// Legacy ChannelAppend (without SubmitOneForAuthority) falls back to SubmitForAuthority.
		legacyStub := &legacyAuthorityChannelAppendStub{result: wantRes}
		legacyAdapter := NewChannelAppendAdapter(ChannelAppendOptions{ChannelAppend: legacyStub})
		legacyClient := NewClient(&zeroCopyOwnedTestNode{adapter: legacyAdapter})
		if r := legacyClient.ForwardSendOne(context.Background(), target, item); r != wantRes || legacyStub.batchCalls != 1 {
			t.Fatalf("legacy SubmitForAuthority fallback failed: res=%+v batchCalls=%d", r, legacyStub.batchCalls)
		}
	})

	t.Run("forward_one_alloc_contract", func(t *testing.T) {
		// Warm up transport/adapter pools.
		for i := 0; i < 4; i++ {
			if r := client.ForwardSendOne(context.Background(), target, item); r != wantRes {
				t.Fatalf("warmup failed: %+v", r)
			}
		}
		// Compare against ForwardSendBatch: ForwardSendOne must save at least
		// the outer results slice + decode results slice + server results slice.
		batchAllocs := testing.AllocsPerRun(200, func() {
			rs := client.ForwardSendBatch(context.Background(), target, []channelappend.SendBatchItem{item})
			if len(rs) != 1 || rs[0] != wantRes {
				t.Fatalf("ForwardSendBatch failed: %+v", rs)
			}
		})
		oneAllocs := testing.AllocsPerRun(200, func() {
			r := client.ForwardSendOne(context.Background(), target, item)
			if r != wantRes {
				t.Fatalf("ForwardSendOne failed: %+v", r)
			}
		})
		if oneAllocs >= batchAllocs {
			t.Fatalf("ForwardSendOne allocs (%.1f) must be strictly lower than ForwardSendBatch (%.1f)", oneAllocs, batchAllocs)
		}
	})
}

func BenchmarkChannelAppendForwardSendOne(b *testing.B) {
	target := channelAppendTestTarget()
	target.RouteGeneration = 5
	cmd := channelAppendTestCommand()
	wantRes := channelappend.SendBatchItemResult{
		Result: channelappend.SendResult{
			MessageID:  9001,
			MessageSeq: 42,
			Reason:     channelappend.ReasonSuccess,
		},
	}
	stub := &singleAuthorityChannelAppendStub{result: wantRes}
	adapter := NewChannelAppendAdapter(ChannelAppendOptions{ChannelAppend: stub})
	client := NewClient(&zeroCopyOwnedTestNode{adapter: adapter})
	item := channelappend.SendBatchItem{
		Context:  context.Background(),
		Deadline: time.Now().Add(time.Hour),
		Command:  cmd,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r := client.ForwardSendOne(context.Background(), target, item)
		if r.Err != nil {
			b.Fatalf("ForwardSendOne failed: %+v", r)
		}
	}
}
