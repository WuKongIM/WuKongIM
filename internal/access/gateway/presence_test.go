package gateway

import (
	"errors"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	coregateway "github.com/WuKongIM/WuKongIM/pkg/gateway"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func TestGatewayPresenceSessionKickSessionSealsWithDisconnectBeforeClose(t *testing.T) {
	var events []string
	var written []frame.Frame
	var closeReason coregateway.CloseReason
	var closeErr error

	sess := session.New(session.Config{
		ID: 42,
		WriteFrameFn: func(f frame.Frame, _ session.OutboundMeta) error {
			events = append(events, "write:"+f.GetFrameType().String())
			written = append(written, f)
			return nil
		},
	})
	ctx := &coregateway.Context{
		Session: sess,
		CloseSessionFn: func(reason coregateway.CloseReason, err error) {
			events = append(events, "close")
			closeReason = reason
			closeErr = err
			_ = sess.Close()
		},
	}

	var handle online.SessionHandle = gatewayPresenceSession{ctx: ctx}
	kicker, ok := handle.(online.SessionKicker)
	if !ok {
		t.Fatal("gatewayPresenceSession does not implement online.SessionKicker")
	}
	if err := kicker.KickSession(0, "presence_conflict"); err != nil {
		t.Fatalf("KickSession() error = %v", err)
	}
	if len(events) != 2 || events[0] != "write:DISCONNECT" || events[1] != "close" {
		t.Fatalf("event order = %v, want [write:DISCONNECT close]", events)
	}
	if len(written) != 1 {
		t.Fatalf("written frame count = %d, want 1", len(written))
	}
	pkt, ok := written[0].(*frame.DisconnectPacket)
	if !ok {
		t.Fatalf("written[0] = %T, want *frame.DisconnectPacket", written[0])
	}
	if pkt.ReasonCode != frame.ReasonConnectKick || pkt.Reason != "presence_conflict" {
		t.Fatalf("disconnect = (%v, %q), want (%v, %q)", pkt.ReasonCode, pkt.Reason, frame.ReasonConnectKick, "presence_conflict")
	}
	if closeReason != coregateway.CloseReasonPolicyViolation || closeErr == nil || closeErr.Error() != "presence_conflict" {
		t.Fatalf("close = (%v, %v), want policy violation with reason", closeReason, closeErr)
	}
	if !ctx.OutboundSealed() {
		t.Fatal("OutboundSealed() = false after KickSession")
	}
	if err := sess.WriteFrame(&frame.PongPacket{}); err == nil {
		t.Fatal("WriteFrame() succeeded after KickSession")
	}
}

func TestGatewayPresenceSessionKickSessionCustomCodeAndWriteFailureStillClosesOnce(t *testing.T) {
	writeCalls := 0
	closeCalls := 0
	var gotCode frame.ReasonCode
	var gotReason string

	sess := session.New(session.Config{
		ID: 43,
		WriteFrameFn: func(f frame.Frame, _ session.OutboundMeta) error {
			writeCalls++
			if pkt, ok := f.(*frame.DisconnectPacket); ok {
				gotCode = pkt.ReasonCode
				gotReason = pkt.Reason
			}
			return errors.New("outbound buffer full")
		},
	})
	ctx := &coregateway.Context{
		Session: sess,
		CloseSessionFn: func(coregateway.CloseReason, error) {
			closeCalls++
		},
	}

	kicker := gatewayPresenceSession{ctx: ctx}
	if err := kicker.KickSession(130, "account suspended"); err != nil {
		t.Fatalf("KickSession() with write failure error = %v, want nil (close must still succeed)", err)
	}
	if writeCalls != 1 || closeCalls != 1 {
		t.Fatalf("calls = (write:%d, close:%d), want (1, 1)", writeCalls, closeCalls)
	}
	if gotCode != frame.ReasonCode(130) || gotReason != "account suspended" {
		t.Fatalf("disconnect = (%d, %q), want (130, %q)", gotCode, gotReason, "account suspended")
	}

	// Second kick attempt must not write a duplicate DISCONNECT frame.
	if err := kicker.KickSession(130, "account suspended"); err != nil {
		t.Fatalf("second KickSession() error = %v", err)
	}
	if writeCalls != 1 {
		t.Fatalf("writeCalls after second kick = %d, want 1", writeCalls)
	}
}

func TestGatewayPresenceSessionCloseSessionRemainsSilent(t *testing.T) {
	writeCalls := 0
	closeCalls := 0
	sess := session.New(session.Config{
		ID: 44,
		WriteFrameFn: func(frame.Frame, session.OutboundMeta) error {
			writeCalls++
			return nil
		},
	})
	ctx := &coregateway.Context{
		Session: sess,
		CloseSessionFn: func(coregateway.CloseReason, error) {
			closeCalls++
		},
	}

	if err := (gatewayPresenceSession{ctx: ctx}).CloseSession("presence_conflict"); err != nil {
		t.Fatalf("CloseSession() error = %v", err)
	}
	if writeCalls != 0 || closeCalls != 1 {
		t.Fatalf("calls = (write:%d, close:%d), want (0, 1)", writeCalls, closeCalls)
	}
}
