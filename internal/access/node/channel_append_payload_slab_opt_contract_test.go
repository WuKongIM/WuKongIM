package node

import (
	"bytes"
	"context"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/stretchr/testify/require"
)

type leaseCapturingChannelAppend struct {
	mu          sync.Mutex
	retain      bool
	notRetained bool
	gotLease    channelappend.PayloadLease
	gotPayload  []byte
	gotOwned    bool
}

func (c *leaseCapturingChannelAppend) SubmitForAuthority(_ context.Context, _ channelappend.AuthorityTarget, items []channelappend.SendBatchItem) []channelappend.SendBatchItemResult {
	out := make([]channelappend.SendBatchItemResult, len(items))
	for i, item := range items {
		out[i] = c.handleOne(item)
	}
	return out
}

func (c *leaseCapturingChannelAppend) SubmitOneForAuthority(_ context.Context, _ channelappend.AuthorityTarget, item channelappend.SendBatchItem) channelappend.SendBatchItemResult {
	return c.handleOne(item)
}

func (c *leaseCapturingChannelAppend) handleOne(item channelappend.SendBatchItem) channelappend.SendBatchItemResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gotLease = item.Command.PayloadLease
	c.gotPayload = item.Command.Payload
	c.gotOwned = item.Command.PayloadOwned
	if c.retain && item.Command.PayloadLease != nil {
		item.Command.PayloadLease.RetainPayload()
	}
	return channelappend.SendBatchItemResult{
		Result:             channelappend.SendResult{MessageID: 101, MessageSeq: 1, Reason: channelappend.ReasonSuccess},
		PayloadNotRetained: c.notRetained,
	}
}

// TestChannelAppendPayloadSlabPoolOptContract verifies all failure modes for
// pooled ChannelAppend RPC payload slabs before implementation:
//  1. AcquireNodePayloadSlab(n) for 1..18432 returns a GC-surviving pooled slice
//     and ref-counted PayloadLease (0 allocs/op across GC); 0 and >18432 return nil lease.
//  2. HandleChannelAppendRPCOwned attaches PayloadOwned=true + non-nil PayloadLease,
//     releases caller ref when authority reports PayloadNotRetained=true, keeps slab
//     pinned while authority holds a retained ref or returns PayloadNotRetained=false.
//  3. Pure decodeChannelAppendRequest leaves PayloadLease == nil.
func TestChannelAppendPayloadSlabPoolOptContract(t *testing.T) {
	sizes := []int{32, 256, 1024, 4096, 16384, 18432}
	for _, sz := range sizes {
		buf, lease := AcquireNodePayloadSlab(sz)
		require.Len(t, buf, sz)
		require.Equal(t, sz, cap(buf))
		require.NotNil(t, lease)
		buf[0] = 0xAB
		buf[sz-1] = 0xCD
		require.True(t, lease.RetainPayload())
		// Release caller ref; retained ref must still pin slab.
		lease.ReleasePayload()
		buf2, lease2 := AcquireNodePayloadSlab(sz)
		require.NotEqual(t, &buf[0], &buf2[0], "size=%d: slab recycled while retained ref live", sz)
		buf2[0] = 0x11
		lease2.ReleasePayload()
		require.Equal(t, byte(0xAB), buf[0], "size=%d: live leased slab corrupted", sz)
		// Release final ref -> slab recycles, RetainPayload fails closed.
		lease.ReleasePayload()
		require.False(t, lease.RetainPayload(), "size=%d: RetainPayload succeeded after recycle", sz)
	}
	bufZero, leaseZero := AcquireNodePayloadSlab(0)
	require.Nil(t, bufZero)
	require.Nil(t, leaseZero)
	bufOver, leaseOver := AcquireNodePayloadSlab(18433)
	require.Nil(t, bufOver)
	require.Nil(t, leaseOver)

	// 0 allocs/op across forced GC for hot sizes.
	for _, sz := range []int{256, 1024, 4096, 16384} {
		b, l := AcquireNodePayloadSlab(sz)
		b[0] = 1
		l.ReleasePayload()
		runtime.GC()
		allocs := testing.AllocsPerRun(50, func() {
			buf, lease := AcquireNodePayloadSlab(sz)
			buf[0] = 2
			lease.ReleasePayload()
		})
		require.Zero(t, allocs, "size=%d: AcquireNodePayloadSlab+ReleasePayload must allocate 0", sz)
	}

	// Build a valid ChannelAppend RPC wire request with 1024-byte payload.
	wantPayload := bytes.Repeat([]byte("node-rpc-payload-"), 64)
	req := channelAppendRequest{
		Target: channelappend.AuthorityTarget{
			ChannelID:   channelappend.ChannelID{ID: "g-lease", Type: 2},
			ChannelKey:  "2:g-lease",
			Epoch:       1,
			LeaderEpoch: 1,
		},
		Items: []channelAppendItem{{
			Command: channelappend.SendCommand{
				FromUID:     "u-sender",
				ChannelID:   "g-lease",
				ChannelKey:  "2:g-lease",
				ChannelType: 2,
				ClientMsgNo: "cmn-rpc-lease-1",
				Payload:     wantPayload,
				Origin:      channelappend.SendOriginClient,
			},
			Timeout: time.Second,
		}},
	}
	wire, err := encodeChannelAppendRequest(req)
	require.NoError(t, err)

	// Pure codec decode must keep PayloadLease == nil.
	pureDecoded, err := decodeChannelAppendRequest(wire)
	require.NoError(t, err)
	require.Nil(t, pureDecoded.Items[0].Command.PayloadLease)
	require.Equal(t, wantPayload, pureDecoded.Items[0].Command.Payload)

	// 1. Authority returns PayloadNotRetained=true without extra retain -> recycled on return.
	cap1 := &leaseCapturingChannelAppend{notRetained: true}
	adapter1 := NewChannelAppendAdapter(ChannelAppendOptions{ChannelAppend: cap1})
	resp1, fallback1, err := adapter1.HandleChannelAppendRPCOwned(context.Background(), wire)
	require.NoError(t, err)
	require.Nil(t, fallback1)
	resp1.Release()
	require.True(t, cap1.gotOwned)
	require.NotNil(t, cap1.gotLease)
	require.False(t, cap1.gotLease.RetainPayload(), "caller ref must be released when PayloadNotRetained=true")

	// 2. Authority retains 1 ref and returns PayloadNotRetained=true -> stays pinned until authority releases.
	cap2 := &leaseCapturingChannelAppend{retain: true, notRetained: true}
	adapter2 := NewChannelAppendAdapter(ChannelAppendOptions{ChannelAppend: cap2})
	resp2, fallback2, err := adapter2.HandleChannelAppendRPCOwned(context.Background(), wire)
	require.NoError(t, err)
	require.Nil(t, fallback2)
	resp2.Release()
	require.NotNil(t, cap2.gotLease)
	require.Equal(t, wantPayload, cap2.gotPayload)
	// Acquiring a fresh slab of same size must not alias cap2.gotPayload.
	fresh, freshLease := AcquireNodePayloadSlab(len(wantPayload))
	require.NotEqual(t, &cap2.gotPayload[0], &fresh[0])
	freshLease.ReleasePayload()
	// Releasing authority's ref now recycles it.
	cap2.gotLease.ReleasePayload()
	require.False(t, cap2.gotLease.RetainPayload())

	// 3. Authority returns PayloadNotRetained=false -> caller ref NOT released (fail-safe).
	cap3 := &leaseCapturingChannelAppend{notRetained: false}
	adapter3 := NewChannelAppendAdapter(ChannelAppendOptions{ChannelAppend: cap3})
	resp3, fallback3, err := adapter3.HandleChannelAppendRPCOwned(context.Background(), wire)
	require.NoError(t, err)
	require.Nil(t, fallback3)
	resp3.Release()
	require.NotNil(t, cap3.gotLease)
	require.True(t, cap3.gotLease.RetainPayload(), "slab must stay pinned when PayloadNotRetained=false")
	cap3.gotLease.ReleasePayload()
}
