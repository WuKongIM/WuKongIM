package gateway

import (
	"errors"
	"testing"

	coregateway "github.com/WuKongIM/WuKongIM/pkg/gateway"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

// TestGatewayPresenceSessionWriteRecvPacketContract verifies the typed
// WriteRecvPacket fast path on gatewayPresenceSession: nil packet rejection,
// nil session ErrSessionClosed, synchronous delegation to WriteFrame with
// exact parity, and 0 extra allocations.
func TestGatewayPresenceSessionWriteRecvPacketContract(t *testing.T) {
	var calls int
	var lastMsgID int64
	sess := session.New(session.Config{
		ID:                     1,
		SynchronousFrameEncode: true,
		WriteFrameFn: func(f frame.Frame, _ session.OutboundMeta) error {
			recv, ok := f.(*frame.RecvPacket)
			if !ok {
				return errors.New("not a recv packet")
			}
			calls++
			lastMsgID = recv.MessageID
			return nil
		},
	})
	handle := gatewayPresenceSession{ctx: &coregateway.Context{Session: sess}}
	if !handle.CanReuseRecvPacket() {
		t.Fatal("SynchronousFrameEncode=true session reported CanReuseRecvPacket() = false")
	}
	defaultSess := session.New(session.Config{ID: 2})
	if (gatewayPresenceSession{ctx: &coregateway.Context{Session: defaultSess}}).CanReuseRecvPacket() {
		t.Fatal("default session reported CanReuseRecvPacket() = true")
	}
	if err := handle.WriteRecvPacket(nil); err == nil {
		t.Fatal("nil packet accepted")
	}
	if err := (gatewayPresenceSession{}).WriteRecvPacket(&frame.RecvPacket{}); !errors.Is(err, session.ErrSessionClosed) {
		t.Fatalf("nil session err = %v, want ErrSessionClosed", err)
	}
	pkt := &frame.RecvPacket{MessageID: 777}
	if err := handle.WriteRecvPacket(pkt); err != nil {
		t.Fatalf("WriteRecvPacket() = %v", err)
	}
	if calls != 1 || lastMsgID != 777 {
		t.Fatalf("calls=%d lastMsgID=%d, want 1/777", calls, lastMsgID)
	}
	allocs := testing.AllocsPerRun(200, func() {
		if err := handle.WriteRecvPacket(pkt); err != nil {
			t.Fatalf("warm WriteRecvPacket() = %v", err)
		}
	})
	if allocs != 0 {
		t.Fatalf("WriteRecvPacket allocs = %.1f, want 0", allocs)
	}
}
