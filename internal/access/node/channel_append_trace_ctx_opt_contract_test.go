package node

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

type spyNodeLocalTimerCtx struct {
	context.Context
	installed atomic.Int32
	detached  atomic.Int32
}

func (s *spyNodeLocalTimerCtx) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	s.installed.Add(1)
	return s.Context.Done(), true, false
}

func (s *spyNodeLocalTimerCtx) DetachLocalTimerNotify() {
	s.detached.Add(1)
}

type nodeLocalTimerNotifyIface interface {
	InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool)
	DetachLocalTimerNotify()
}

type spyForwardRPCNode struct {
	sawLocalTimerNotify atomic.Bool
	sawDone             atomic.Bool
}

func (n *spyForwardRPCNode) CallRPC(ctx context.Context, _ uint64, _ uint8, _ []byte) ([]byte, error) {
	if ltn, ok := ctx.(nodeLocalTimerNotifyIface); ok {
		_, inst, _ := ltn.InstallLocalTimerNotify(func() {})
		if inst {
			n.sawLocalTimerNotify.Store(true)
			ltn.DetachLocalTimerNotify()
		}
	}
	return encodeChannelAppendResponse(channelAppendResponse{
		Status: rpcStatusOK,
		Results: []channelappend.SendBatchItemResult{{
			Result: channelappend.SendResult{MessageID: 1, MessageSeq: 1, Reason: channelappend.ReasonSuccess},
		}},
	})
}

func (n *spyForwardRPCNode) CallRPCOwnedBuffer(ctx context.Context, _ uint64, _ uint8, req transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	req.Release()
	if ltn, ok := ctx.(nodeLocalTimerNotifyIface); ok {
		_, inst, _ := ltn.InstallLocalTimerNotify(func() {})
		if inst {
			n.sawLocalTimerNotify.Store(true)
			ltn.DetachLocalTimerNotify()
		}
	}
	raw, err := encodeChannelAppendResponse(channelAppendResponse{
		Status: rpcStatusOK,
		Results: []channelappend.SendBatchItemResult{{
			Result: channelappend.SendResult{MessageID: 1, MessageSeq: 1, Reason: channelappend.ReasonSuccess},
		}},
	})
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	return transport.NewOwnedBuffer(raw, nil), nil
}

type spySingleAuthorityChannelAppend struct {
	sawLocalTimerNotify atomic.Bool
	sawRef              atomic.Bool
}

func (s *spySingleAuthorityChannelAppend) SubmitForAuthority(context.Context, channelappend.AuthorityTarget, []channelappend.SendBatchItem) []channelappend.SendBatchItemResult {
	return nil
}

func (s *spySingleAuthorityChannelAppend) SubmitOneForAuthority(ctx context.Context, _ channelappend.AuthorityTarget, _ channelappend.SendBatchItem) channelappend.SendBatchItemResult {
	if ref, ok := sendtrace.AppendRPCReferenceValueFrom(ctx); ok && ref.State != "" {
		s.sawRef.Store(true)
	}
	if ltn, ok := ctx.(nodeLocalTimerNotifyIface); ok {
		_, inst, _ := ltn.InstallLocalTimerNotify(func() {})
		if inst {
			s.sawLocalTimerNotify.Store(true)
			ltn.DetachLocalTimerNotify()
		}
	}
	return channelappend.SendBatchItemResult{
		Result: channelappend.SendResult{MessageID: 10, MessageSeq: 2, Reason: channelappend.ReasonSuccess},
	}
}

type nopSendTraceSink struct{}

func (nopSendTraceSink) RecordSendTrace(sendtrace.Event) {}

// TestChannelAppendTraceContextPreservesLocalTimerNotifyOptContract verifies
// that enabling sendtrace never hides InstallLocalTimerNotify from downstream
// transport RPC calls (ForwardSendOne) or local authority SubmitOneForAuthority
// (executeChannelAppendRPCInto).
func TestChannelAppendTraceContextPreservesLocalTimerNotifyOptContract(t *testing.T) {
	restoreSink := sendtrace.SetSink(nopSendTraceSink{})
	t.Cleanup(restoreSink)

	target := channelappend.AuthorityTarget{
		ChannelID:    channelappend.ChannelID{ID: "ch-trace-ctx", Type: 2},
		ChannelKey:   "2:ch-trace-ctx",
		LeaderNodeID: 2,
	}
	item := channelappend.SendBatchItem{
		Command: channelappend.SendCommand{
			FromUID:     "u1",
			ClientMsgNo: "cm-1",
			ChannelID:   "ch-trace-ctx",
			ChannelType: 2,
			ChannelKey:  "2:ch-trace-ctx",
			Payload:     []byte("hi"),
			TraceID:     "trace-1",
		},
		Deadline: time.Now().Add(time.Minute),
	}

	// 1. ForwardSendOne preserves InstallLocalTimerNotify through rpctrace.WithTerminalCapture.
	rpcNode := &spyForwardRPCNode{}
	client := NewClient(rpcNode)
	fwdCtx := &spyNodeLocalTimerCtx{Context: context.Background()}
	res := client.ForwardSendOne(fwdCtx, target, item)
	if res.Err != nil {
		t.Fatalf("ForwardSendOne err = %v", res.Err)
	}
	if !rpcNode.sawLocalTimerNotify.Load() || fwdCtx.installed.Load() != 1 || fwdCtx.detached.Load() != 1 {
		t.Fatalf("ForwardSendOne lost localTimerNotify: saw=%v inst=%d det=%d",
			rpcNode.sawLocalTimerNotify.Load(), fwdCtx.installed.Load(), fwdCtx.detached.Load())
	}

	// 2. executeChannelAppendRPCInto preserves InstallLocalTimerNotify through sendtrace.WithAppendRPCReference.
	auth := &spySingleAuthorityChannelAppend{}
	adapter := NewChannelAppendAdapter(ChannelAppendOptions{ChannelAppend: auth})
	reqBytes, err := encodeChannelAppendRequest(channelAppendRequest{
		Target: target,
		Items:  []channelAppendItem{{Command: item.Command, Timeout: time.Minute}},
	})
	if err != nil {
		t.Fatalf("encodeChannelAppendRequest: %v", err)
	}
	srvCtx := &spyNodeLocalTimerCtx{Context: context.Background()}
	if _, err := adapter.HandleChannelAppendRPC(srvCtx, reqBytes); err != nil {
		t.Fatalf("HandleChannelAppendRPC err = %v", err)
	}
	if !auth.sawRef.Load() {
		t.Fatal("expected AppendRPCReference on authority context")
	}
	if !auth.sawLocalTimerNotify.Load() || srvCtx.installed.Load() != 1 || srvCtx.detached.Load() != 1 {
		t.Fatalf("executeChannelAppendRPCInto lost localTimerNotify: saw=%v inst=%d det=%d",
			auth.sawLocalTimerNotify.Load(), srvCtx.installed.Load(), srvCtx.detached.Load())
	}
}
