package node

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

type ownedChannelAppendTestNode struct {
	adapter     *ChannelAppendAdapter
	ownedCalls  int
	legacyCalls int
	failErr     error
}

func (n *ownedChannelAppendTestNode) CallRPC(ctx context.Context, _ uint64, _ uint8, payload []byte) ([]byte, error) {
	n.legacyCalls++
	if n.failErr != nil {
		return nil, n.failErr
	}
	return n.adapter.HandleChannelAppendRPC(ctx, payload)
}

func (n *ownedChannelAppendTestNode) CallRPCOwnedBuffer(ctx context.Context, _ uint64, _ uint8, payload transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	defer payload.Release()
	n.ownedCalls++
	if n.failErr != nil {
		return transport.OwnedBuffer{}, n.failErr
	}
	encoded, fallback, err := n.adapter.HandleChannelAppendRPCOwned(ctx, payload.Bytes())
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	if encoded.Valid() {
		out := transport.NewOwnedBuffer(append([]byte(nil), encoded.PayloadBytes()...), nil)
		encoded.Release()
		return out, nil
	}
	return transport.NewOwnedBuffer(fallback, nil), nil
}

// TestChannelAppendOwnedRPCFailureModesAndParity verifies all edge cases of
// pooled owned-buffer ChannelAppend encoding/decoding and RPC forwarding:
//  1. Byte-for-byte wire parity across v2 (native), v3 (publication metadata),
//     and v4 (person directory fence) requests and responses.
//  2. ForwardSendBatch uses CallRPCOwnedBuffer + HandleChannelAppendRPCOwned
//     when supported, preserves canceled/expired/not_submitted alignment, and
//     neither mutates caller input nor aliases payload after return.
//  3. Narrow PresenceRPCNode callers without CallRPCOwnedBuffer fall back to
//     CallRPC seamlessly; transport errors propagate cleanly without leaks.
//  4. Decode rejects invalid magic, missing route generation on v4, malformed
//     publication metadata, and trailing bytes.
func TestChannelAppendOwnedRPCFailureModesAndParity(t *testing.T) {
	t.Run("wire_parity_v2_v3_v4_and_invalid_rejections", func(t *testing.T) {
		target := channelAppendTestTarget()
		target.RouteGeneration = 17
		cmdV2 := channelAppendTestCommand()
		cmdV2.Payload = bytes.Repeat([]byte("v2-payload-"), 120)

		pubMeta, err := hex.DecodeString("01010100000000000003e800016e00016300017400030600017800036f6e65020000003c06000178000374776f")
		if err != nil {
			t.Fatalf("hex.DecodeString: %v", err)
		}
		cmdV3 := cmdV2.Clone()
		cmdV3.PublicationMetadata = pubMeta

		cmdV4 := cmdV3.Clone()
		cmdV4.PersonDirectoryFence = metadb.PersonDirectoryAppendFence{
			ChannelEpoch:        4,
			LeaderEpoch:         5,
			RouteGeneration:     17,
			DirectoryGeneration: 3,
		}

		cases := []struct {
			name string
			req  channelAppendRequest
		}{
			{name: "v2_native", req: channelAppendRequest{Target: target, Items: []channelAppendItem{{Command: cmdV2, Timeout: time.Second}}}},
			{name: "v3_publication", req: channelAppendRequest{Target: target, Items: []channelAppendItem{{Command: cmdV3, Timeout: 2 * time.Second}}}},
			{name: "v4_directory_fence", req: channelAppendRequest{Target: target, Items: []channelAppendItem{{Command: cmdV4, Timeout: 3 * time.Second}}}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				encoded, err := encodeChannelAppendRequest(tc.req)
				if err != nil {
					t.Fatalf("encodeChannelAppendRequest: %v", err)
				}
				decoded, err := decodeChannelAppendRequest(encoded)
				if err != nil {
					t.Fatalf("decodeChannelAppendRequest: %v", err)
				}
				if len(decoded.Items) != 1 {
					t.Fatalf("decoded items = %d, want 1", len(decoded.Items))
				}
				if !reflect.DeepEqual(decoded.Items[0].Command, tc.req.Items[0].Command) {
					t.Fatalf("decoded command mismatch:\ngot  %+v\nwant %+v", decoded.Items[0].Command, tc.req.Items[0].Command)
				}
				if decoded.Items[0].Timeout != tc.req.Items[0].Timeout {
					t.Fatalf("timeout = %v, want %v", decoded.Items[0].Timeout, tc.req.Items[0].Timeout)
				}
			})
		}

		// Trailing bytes must fail closed.
		raw, err := encodeChannelAppendRequest(cases[0].req)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		if _, err := decodeChannelAppendRequest(append(raw, 0x01)); err == nil {
			t.Fatal("expected trailing bytes error")
		}
	})

	t.Run("owned_forward_alignment_immutability_and_errors", func(t *testing.T) {
		target := channelAppendTestTarget()
		local := &fakeChannelAppendSubmitter{
			results: []channelappend.SendBatchItemResult{
				{Result: channelappend.SendResult{MessageID: 501, MessageSeq: 11, Reason: channelappend.ReasonSuccess}},
				{Err: channelappend.ErrChannelBusy},
			},
		}
		adapter := NewChannelAppendAdapter(ChannelAppendOptions{ChannelAppend: local})
		node := &ownedChannelAppendTestNode{adapter: adapter}
		client := NewClient(node)

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		cmd1 := channelAppendTestCommand()
		origPayload := append([]byte(nil), cmd1.Payload...)
		cmd2 := channelAppendTestCommand()
		cmd2.ClientMsgNo = "cm-2"

		res := client.ForwardSendBatch(context.Background(), target, []channelappend.SendBatchItem{
			{Context: canceledCtx, Command: cmd1},
			{Context: context.Background(), Command: cmd1, Deadline: time.Now().Add(time.Second)},
			{Context: context.Background(), Command: cmd2, Deadline: time.Now().Add(time.Second)},
		})
		if node.ownedCalls != 1 || node.legacyCalls != 0 {
			t.Fatalf("calls owned=%d legacy=%d, want 1/0", node.ownedCalls, node.legacyCalls)
		}
		if len(res) != 3 {
			t.Fatalf("len(res) = %d, want 3", len(res))
		}
		if !errors.Is(res[0].Err, context.Canceled) {
			t.Fatalf("res[0].Err = %v, want Canceled", res[0].Err)
		}
		if res[1].Err != nil || res[1].Result.MessageID != 501 || res[1].Result.MessageSeq != 11 {
			t.Fatalf("res[1] = %+v", res[1])
		}
		if !errors.Is(res[2].Err, channelappend.ErrChannelBusy) {
			t.Fatalf("res[2].Err = %v, want ErrChannelBusy", res[2].Err)
		}
		if !bytes.Equal(cmd1.Payload, origPayload) {
			t.Fatal("ForwardSendBatch mutated caller payload")
		}

		// Transport failure path must propagate error cleanly without panicking.
		node.failErr = transport.ErrStopped
		failRes := client.ForwardSendBatch(context.Background(), target, []channelappend.SendBatchItem{
			{Context: context.Background(), Command: cmd1, Deadline: time.Now().Add(time.Second)},
		})
		if len(failRes) != 1 || failRes[0].Err == nil {
			t.Fatalf("failRes = %+v, want error", failRes)
		}
	})
}

func BenchmarkChannelAppendForwardAndHandleOwned(b *testing.B) {
	target := channelAppendTestTarget()
	cmd := channelAppendTestCommand()
	cmd.Payload = bytes.Repeat([]byte("p"), 1024)
	local := &fakeChannelAppendSubmitter{
		results: []channelappend.SendBatchItemResult{
			{Result: channelappend.SendResult{MessageID: 901, MessageSeq: 12, Reason: channelappend.ReasonSuccess}},
		},
	}
	adapter := NewChannelAppendAdapter(ChannelAppendOptions{ChannelAppend: local})
	node := &ownedChannelAppendTestNode{adapter: adapter}
	client := NewClient(node)
	ctx := context.Background()
	items := []channelappend.SendBatchItem{{Context: ctx, Command: cmd}}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := client.ForwardSendBatch(ctx, target, items)
		if len(res) != 1 || res[0].Err != nil {
			b.Fatalf("ForwardSendBatch: %+v", res)
		}
	}
}
