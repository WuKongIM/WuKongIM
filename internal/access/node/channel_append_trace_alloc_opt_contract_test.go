//go:build !race

package node

import (
	"context"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
)

type nopSendTraceValueSink struct{}

func (nopSendTraceValueSink) RecordSendTrace(sendtrace.Event) {}

func (nopSendTraceValueSink) RecordSendTraceWithRPCReference(sendtrace.Event, sendtrace.RPCReference, bool) {
}

// TestHotspot14ChannelAppendTraceContextPoolOptContract locks in zero-allocation
// trace-context wrapping overhead when sendtrace is enabled on the steady-state
// single-item ForwardSendOne and HandleChannelAppendRPCOwned hot paths.
func TestHotspot14ChannelAppendTraceContextPoolOptContract(t *testing.T) {
	target := channelappend.AuthorityTarget{
		ChannelID:    channelappend.ChannelID{ID: "ch-trace-alloc", Type: 2},
		ChannelKey:   "2:ch-trace-alloc",
		LeaderNodeID: 2,
	}
	item := channelappend.SendBatchItem{
		Command: channelappend.SendCommand{
			FromUID:     "u1",
			ClientMsgNo: "cm-trace-alloc",
			ChannelID:   "ch-trace-alloc",
			ChannelType: 2,
			ChannelKey:  "2:ch-trace-alloc",
			Payload:     []byte("hi"),
			TraceID:     "trace-alloc-1",
		},
		Deadline: time.Now().Add(time.Minute),
	}

	auth := &spySingleAuthorityChannelAppend{}
	adapter := NewChannelAppendAdapter(ChannelAppendOptions{ChannelAppend: auth})
	rpcNode := &spyForwardRPCNode{}
	client := NewClient(rpcNode)

	reqBytes, err := encodeChannelAppendRequest(channelAppendRequest{
		Target: target,
		Items:  []channelAppendItem{{Command: item.Command, Timeout: time.Minute}},
	})
	if err != nil {
		t.Fatalf("encodeChannelAppendRequest: %v", err)
	}

	// Measure baseline with sendtrace disabled.
	restoreOff := sendtrace.SetSink(nil)
	for i := 0; i < 8; i++ {
		_ = client.ForwardSendOne(context.Background(), target, item)
		resp, _, err := adapter.HandleChannelAppendRPCOwned(context.Background(), reqBytes)
		if err != nil {
			t.Fatalf("warmup HandleChannelAppendRPCOwned: %v", err)
		}
		resp.Release()
	}
	fwdOff := testing.AllocsPerRun(200, func() {
		if r := client.ForwardSendOne(context.Background(), target, item); r.Err != nil {
			t.Fatalf("ForwardSendOne: %v", r.Err)
		}
	})
	srvOff := testing.AllocsPerRun(200, func() {
		resp, _, err := adapter.HandleChannelAppendRPCOwned(context.Background(), reqBytes)
		if err != nil {
			t.Fatalf("HandleChannelAppendRPCOwned: %v", err)
		}
		resp.Release()
	})
	restoreOff()

	// Measure with sendtrace enabled (value sink avoids Event/RPCReference clone).
	restoreOn := sendtrace.SetSink(nopSendTraceValueSink{})
	defer restoreOn()
	for i := 0; i < 8; i++ {
		_ = client.ForwardSendOne(context.Background(), target, item)
		resp, _, err := adapter.HandleChannelAppendRPCOwned(context.Background(), reqBytes)
		if err != nil {
			t.Fatalf("warmup traced HandleChannelAppendRPCOwned: %v", err)
		}
		resp.Release()
	}
	fwdOn := testing.AllocsPerRun(200, func() {
		if r := client.ForwardSendOne(context.Background(), target, item); r.Err != nil {
			t.Fatalf("ForwardSendOne traced: %v", r.Err)
		}
	})
	srvOn := testing.AllocsPerRun(200, func() {
		resp, _, err := adapter.HandleChannelAppendRPCOwned(context.Background(), reqBytes)
		if err != nil {
			t.Fatalf("HandleChannelAppendRPCOwned traced: %v", err)
		}
		resp.Release()
	})

	if fwdOn > fwdOff {
		t.Fatalf("ForwardSendOne with sendtrace enabled added %.1f allocs/op (on=%.1f off=%.1f), want 0 extra", fwdOn-fwdOff, fwdOn, fwdOff)
	}
	if srvOn > srvOff {
		t.Fatalf("HandleChannelAppendRPCOwned with sendtrace enabled added %.1f allocs/op (on=%.1f off=%.1f), want 0 extra", srvOn-srvOff, srvOn, srvOff)
	}
}
