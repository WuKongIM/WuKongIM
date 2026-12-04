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

func TestDeactivateCommandCapturesGatewayCloseReasonAndKickDetails(t *testing.T) {
	t.Run("plain gateway close reason", func(t *testing.T) {
		sess := session.New(session.Config{ID: 51})
		sess.SetValue(coregateway.SessionValueUID, "u1")
		cmd := deactivateCommandFromContext(&coregateway.Context{
			Session:     sess,
			CloseReason: coregateway.CloseReasonIdleTimeout,
		})
		if cmd.UID != "u1" || cmd.SessionID != 51 || cmd.CloseReason != "idle_timeout" || cmd.ReasonCode != 0 || cmd.Reason != "" {
			t.Fatalf("cmd = %+v, want idle_timeout with zero kick detail", cmd)
		}
	})

	t.Run("kick detail survives peer_closed race", func(t *testing.T) {
		sess := session.New(session.Config{
			ID: 52,
			WriteFrameFn: func(frame.Frame, session.OutboundMeta) error {
				return nil
			},
		})
		sess.SetValue(coregateway.SessionValueUID, "u2")
		ctx := &coregateway.Context{
			Session:        sess,
			CloseSessionFn: func(coregateway.CloseReason, error) {},
		}
		if err := (gatewayPresenceSession{ctx: ctx}).KickSession(130, "security logout"); err != nil {
			t.Fatalf("KickSession() error = %v", err)
		}
		// Simulate client FIN arriving before CloseSession reached core state.close.
		cmd := deactivateCommandFromContext(&coregateway.Context{
			Session:     sess,
			CloseReason: coregateway.CloseReasonPeerClosed,
		})
		if cmd.CloseReason != "kicked" || cmd.ReasonCode != 130 || cmd.Reason != "security logout" {
			t.Fatalf("cmd = %+v, want kicked/130/security logout", cmd)
		}
	})

	t.Run("default kick reason code resolves to ReasonConnectKick", func(t *testing.T) {
		sess := session.New(session.Config{
			ID:           53,
			WriteFrameFn: func(frame.Frame, session.OutboundMeta) error { return nil },
		})
		sess.SetValue(coregateway.SessionValueUID, "u3")
		ctx := &coregateway.Context{
			Session:        sess,
			CloseSessionFn: func(coregateway.CloseReason, error) {},
		}
		if err := (gatewayPresenceSession{ctx: ctx}).KickSession(0, "presence_conflict"); err != nil {
			t.Fatalf("KickSession() error = %v", err)
		}
		cmd := deactivateCommandFromContext(&coregateway.Context{
			Session:     sess,
			CloseReason: coregateway.CloseReasonPolicyViolation,
		})
		if cmd.CloseReason != "kicked" || cmd.ReasonCode != uint8(frame.ReasonConnectKick) || cmd.Reason != "presence_conflict" {
			t.Fatalf("cmd = %+v, want kicked/%d/presence_conflict", cmd, frame.ReasonConnectKick)
		}
	})

	t.Run("silent same-device replacement records replaced", func(t *testing.T) {
		sess := session.New(session.Config{ID: 54})
		sess.SetValue(coregateway.SessionValueUID, "u4")
		ctx := &coregateway.Context{
			Session:        sess,
			CloseSessionFn: func(coregateway.CloseReason, error) {},
		}
		if err := (gatewayPresenceSession{ctx: ctx}).CloseSession("presence_conflict"); err != nil {
			t.Fatalf("CloseSession() error = %v", err)
		}
		cmd := deactivateCommandFromContext(&coregateway.Context{
			Session:     sess,
			CloseReason: coregateway.CloseReasonPolicyViolation,
		})
		if cmd.CloseReason != "replaced" || cmd.ReasonCode != 0 || cmd.Reason != "presence_conflict" {
			t.Fatalf("cmd = %+v, want replaced/0/presence_conflict", cmd)
		}
	})
}
