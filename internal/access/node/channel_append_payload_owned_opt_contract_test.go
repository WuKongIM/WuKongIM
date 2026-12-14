package node

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/stretchr/testify/require"
)

type captureSingleChannelAppend struct {
	got channelappend.SendCommand
}

func (c *captureSingleChannelAppend) SubmitForAuthority(_ context.Context, _ channelappend.AuthorityTarget, items []channelappend.SendBatchItem) []channelappend.SendBatchItemResult {
	res := make([]channelappend.SendBatchItemResult, len(items))
	if len(items) > 0 {
		c.got = items[0].Command
	}
	return res
}

func (c *captureSingleChannelAppend) SubmitOneForAuthority(_ context.Context, _ channelappend.AuthorityTarget, item channelappend.SendBatchItem) channelappend.SendBatchItemResult {
	c.got = item.Command
	return channelappend.SendBatchItemResult{
		Result: channelappend.SendResult{MessageID: 1, MessageSeq: 1, Reason: channelappend.ReasonSuccess},
	}
}

// TestHandleChannelAppendRPCPayloadOwnedOptContract verifies that inbound
// channel append RPC handling marks forwarded commands PayloadOwned=true for
// both SubmitForAuthority and SubmitOneForAuthority while keeping the wire
// codec pure and detaching Payload from the raw RPC wire buffer.
func TestHandleChannelAppendRPCPayloadOwnedOptContract(t *testing.T) {
	target := channelappend.AuthorityTarget{
		ChannelID:    channelappend.ChannelID{ID: "ch-owned", Type: 2},
		ChannelKey:   "2:ch-owned",
		LeaderNodeID: 2,
		Epoch:        1,
		LeaderEpoch:  1,
	}
	encoded, err := encodeChannelAppendRequest(channelAppendRequest{
		Target: target,
		Items: []channelAppendItem{{
			Command: channelappend.SendCommand{
				FromUID:     "u-sender",
				ChannelID:   "ch-owned",
				ChannelType: 2,
				ClientMsgNo: "cmn-owned-1",
				Payload:     []byte("forwarded-payload-bytes"),
			},
		}},
	})
	require.NoError(t, err)

	// Pure codec decode preserves wire fields (PayloadOwned stays false).
	decoded, err := decodeChannelAppendRequest(encoded)
	require.NoError(t, err)
	require.Len(t, decoded.Items, 1)
	require.False(t, decoded.Items[0].Command.PayloadOwned)

	// Single-item fast path marks PayloadOwned=true and detaches from wire buffer.
	wireCopy := append([]byte(nil), encoded...)
	singleCapture := &captureSingleChannelAppend{}
	adapter := NewChannelAppendAdapter(ChannelAppendOptions{ChannelAppend: singleCapture})
	_, err = adapter.HandleChannelAppendRPC(context.Background(), wireCopy)
	require.NoError(t, err)
	require.True(t, singleCapture.got.PayloadOwned)
	for i := range wireCopy {
		wireCopy[i] ^= 0xff
	}
	require.Equal(t, "forwarded-payload-bytes", string(singleCapture.got.Payload))

	// Batch path also marks PayloadOwned=true.
	batchLocal := &fakeChannelAppendSubmitter{
		results: []channelappend.SendBatchItemResult{{
			Result: channelappend.SendResult{MessageID: 2, MessageSeq: 2, Reason: channelappend.ReasonSuccess},
		}},
	}
	batchAdapter := NewChannelAppendAdapter(ChannelAppendOptions{ChannelAppend: batchLocal})
	_, err = batchAdapter.HandleChannelAppendRPC(context.Background(), encoded)
	require.NoError(t, err)
	require.Len(t, batchLocal.items, 1)
	require.True(t, batchLocal.items[0].Command.PayloadOwned)
}
