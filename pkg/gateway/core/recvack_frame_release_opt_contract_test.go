package core

import (
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type retainingRecvackHandler struct {
	countingAsyncFrameHandler
	retained []*frame.RecvackPacket
}

func (h *retainingRecvackHandler) OnFrame(_ gatewaytypes.Context, f frame.Frame) error {
	if r, ok := f.(*frame.RecvackPacket); ok {
		h.retained = append(h.retained, r)
	}
	return nil
}

type syncRecvackHandler struct {
	countingAsyncFrameHandler
	seenID      atomic.Int64
	releaserPtr *trackingFrameReleaser
	releasedIn  atomic.Int32
}

func (h *syncRecvackHandler) DoesNotRetainRecvack() bool { return true }
func (h *syncRecvackHandler) OnFrame(_ gatewaytypes.Context, f frame.Frame) error {
	if r, ok := f.(*frame.RecvackPacket); ok {
		h.seenID.Store(r.MessageID)
		if h.releaserPtr != nil {
			h.releasedIn.Store(h.releaserPtr.releases.Load())
		}
	}
	return nil
}

// TestRecvackFrameReleaseOptContract verifies fail-safe synchronous RECVACK
// frame recycling in gateway core:
//  1. A FrameHandler that does NOT implement SynchronousRecvackHandler MUST NOT
//     trigger ReleaseFrame() on decoded RecvackPacket frames.
//  2. A FrameHandler implementing SynchronousRecvackHandler (returning true)
//     MUST release the RecvackPacket releaser strictly AFTER OnFrame returns.
func TestRecvackFrameReleaseOptContract(t *testing.T) {
	var _ gatewaytypes.SynchronousRecvackHandler = (*syncRecvackHandler)(nil)

	makeState := func(s *Server) *sessionState {
		st := &sessionState{
			server:   s,
			session:  session.New(session.Config{ID: 1}),
			openDone: make(chan struct{}),
		}
		close(st.openDone)
		return st
	}

	// 1. Default handler (does not opt in) -> MUST NOT release RECVACK frame.
	rel1 := &trackingFrameReleaser{}
	pkt1 := &frame.RecvackPacket{MessageID: 101, MessageSeq: 1}
	h1 := &retainingRecvackHandler{}
	s1 := &Server{dispatcher: newDispatcher(h1)}
	l1 := &listenerRuntime{}
	s1.dispatchInboundFrames(l1, makeState(s1), []frame.Frame{pkt1}, []gatewaytypes.FrameReleaser{rel1})
	if len(h1.retained) != 1 || h1.retained[0].MessageID != 101 {
		t.Fatalf("retaining handler did not receive RECVACK")
	}
	if got := rel1.releases.Load(); got != 0 {
		t.Fatalf("retaining handler releases = %d, want 0 (fail-safe)", got)
	}

	// 2. Opt-in SynchronousRecvackHandler -> releases strictly AFTER OnFrame returns.
	rel2 := &trackingFrameReleaser{}
	pkt2 := &frame.RecvackPacket{MessageID: 202, MessageSeq: 2}
	h2 := &syncRecvackHandler{releaserPtr: rel2}
	s2 := &Server{dispatcher: newDispatcher(h2)}
	l2 := &listenerRuntime{}
	s2.dispatchInboundFrames(l2, makeState(s2), []frame.Frame{pkt2}, []gatewaytypes.FrameReleaser{rel2})
	if h2.seenID.Load() != 202 {
		t.Fatalf("sync handler seenID = %d, want 202", h2.seenID.Load())
	}
	if h2.releasedIn.Load() != 0 {
		t.Fatalf("releaser invoked prematurely during OnFrame: %d", h2.releasedIn.Load())
	}
	if got := rel2.releases.Load(); got != 1 {
		t.Fatalf("sync handler releases = %d, want 1", got)
	}
}
