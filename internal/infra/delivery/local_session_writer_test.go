package delivery

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	gatewaysession "github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	gatewaytransport "github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func TestLocalSessionWriterClassifiesExactSessionWritesWithoutAckState(t *testing.T) {
	registry := online.NewRegistry(online.RegistryOptions{ShardCount: 1})
	session := &localSessionWriterTestSession{}
	route := registerLocalSessionWriterTestSession(t, registry, 1, "u1", 10, session)
	writer := NewLocalSessionWriter(LocalSessionWriterOptions{Online: registry})
	write := runtimedelivery.LocalSessionWrite{
		Event: channelappendcontract.CommittedEnvelope{
			MessageID: 1, MessageSeq: 2, ChannelID: "room", ChannelType: 2, Payload: []byte("payload"),
		},
		Route: route,
	}

	if result := writer.WriteSession(context.Background(), write); result.Disposition != runtimedelivery.SessionWriteAccepted {
		t.Fatalf("accepted write result = %#v", result)
	}
	if session.writes.Load() != 1 {
		t.Fatalf("session writes = %d, want 1", session.writes.Load())
	}
	packet := session.last.Load()
	if packet == nil || packet.MessageID != 1 || packet.MessageSeq != 2 || string(packet.Payload) != "payload" {
		t.Fatalf("written packet = %#v", packet)
	}

	stale := write
	stale.Route.OwnerSeq++
	if result := writer.WriteSession(context.Background(), stale); result.Disposition != runtimedelivery.SessionWriteDropped {
		t.Fatalf("stale write result = %#v, want dropped", result)
	}
	if session.writes.Load() != 1 {
		t.Fatalf("stale route reached physical session; writes = %d", session.writes.Load())
	}

	session.writeErr = errors.New("temporary")
	if result := writer.WriteSession(context.Background(), write); result.Disposition != runtimedelivery.SessionWriteRetryable {
		t.Fatalf("temporary write result = %#v, want retryable", result)
	}
}

func TestLocalSessionWriterClassifiesMissingRegistryAsRetryable(t *testing.T) {
	result := NewLocalSessionWriter(LocalSessionWriterOptions{}).WriteSession(
		context.Background(),
		runtimedelivery.LocalSessionWrite{},
	)

	if result.Disposition != runtimedelivery.SessionWriteRetryable ||
		!errors.Is(result.Err, runtimedelivery.ErrSessionWriterUnavailable) {
		t.Fatalf("missing registry result = %#v, want retryable unavailable", result)
	}
}

func TestLocalSessionWriterClassifiesPacketBuildAndTerminalWriteFailures(t *testing.T) {
	registry := online.NewRegistry(online.RegistryOptions{ShardCount: 1})
	session := &localSessionWriterTestSession{}
	route := registerLocalSessionWriterTestSession(t, registry, 1, "u1", 10, session)
	writer := NewLocalSessionWriter(LocalSessionWriterOptions{Online: registry})
	write := runtimedelivery.LocalSessionWrite{
		Event: channelappendcontract.CommittedEnvelope{MessageID: uint64(1 << 63)},
		Route: route,
	}

	result := writer.WriteSession(context.Background(), write)
	if result.Disposition != runtimedelivery.SessionWriteDropped || !errors.Is(result.Err, errOnlineDeliveryMessageIDOverflow) {
		t.Fatalf("overflow result = %#v, want terminal packet-build drop", result)
	}
	if session.writes.Load() != 0 {
		t.Fatalf("overflow physical writes = %d, want 0", session.writes.Load())
	}

	write.Event.MessageID = 1
	for _, terminalErr := range []error{gatewaysession.ErrSessionClosed, gatewaytransport.ErrOutboundBytesExceeded} {
		session.writeErr = terminalErr
		result = writer.WriteSession(context.Background(), write)
		if result.Disposition != runtimedelivery.SessionWriteDropped || !errors.Is(result.Err, terminalErr) {
			t.Fatalf("terminal error %v result = %#v, want dropped", terminalErr, result)
		}
	}
}

func TestBuildOnlineDeliveryRecvPacketUsesRecipientPersonView(t *testing.T) {
	payload := []byte("shared")
	event := channelappendcontract.CommittedEnvelope{
		MessageID: 1, MessageSeq: 2, ClientMsgNo: "c1", ChannelType: frame.ChannelTypePerson,
		ChannelID: runtimechannelid.EncodePersonChannel("u1", "u2"), FromUID: "u1", RedDot: true, Payload: payload,
	}

	packet, err := (&LocalSessionWriter{}).buildOnlineDeliveryRecvPacket(event, "u2", 123)
	if err != nil {
		t.Fatalf("buildOnlineDeliveryRecvPacket() error = %v", err)
	}
	if packet.ChannelID != "u1" || packet.Timestamp != 123 || packet.FromUID != "u1" || !packet.RedDot {
		t.Fatalf("recipient packet = %#v", packet)
	}
	if &packet.Payload[0] != &payload[0] {
		t.Fatal("packet construction cloned immutable payload before serialization")
	}
}

type localSessionWriterTestSession struct {
	writeErr error
	writes   atomic.Int64
	last     atomic.Pointer[frame.RecvPacket]
}

func (s *localSessionWriterTestSession) WriteDelivery(value any) error {
	s.writes.Add(1)
	if packet, ok := value.(*frame.RecvPacket); ok {
		retained := *packet
		retained.Payload = append([]byte(nil), packet.Payload...)
		s.last.Store(&retained)
	}
	return s.writeErr
}

func (*localSessionWriterTestSession) CloseSession(string) error { return nil }

func registerLocalSessionWriterTestSession(
	t *testing.T,
	registry *online.Registry,
	ownerNodeID uint64,
	uid string,
	sessionID uint64,
	session online.SessionHandle,
) onlinedelivery.Route {
	t.Helper()
	route := online.OwnerRoute{
		UID: uid, OwnerNodeID: ownerNodeID, OwnerBootID: 7,
		OwnerSeq: sessionID + 100, SessionID: sessionID, ConnectedUnix: 100,
	}
	if err := registry.RegisterPending(online.LocalSession{Route: route, Session: session}); err != nil {
		t.Fatalf("RegisterPending(%d) error = %v", sessionID, err)
	}
	if err := registry.MarkActive(sessionID); err != nil {
		t.Fatalf("MarkActive(%d) error = %v", sessionID, err)
	}
	return onlinedelivery.Route{
		UID: uid, OwnerNodeID: ownerNodeID, OwnerBootID: route.OwnerBootID,
		OwnerSeq: route.OwnerSeq, SessionID: sessionID,
	}
}

func TestCommandRecvPacketUsesSourceChannelAndCommandFlag(t *testing.T) {
	for _, suffix := range []string{"", "__commands"} {
		codec := runtimechannelid.CommandCodec{Suffix: suffix}
		writer := NewLocalSessionWriter(LocalSessionWriterOptions{CommandChannelSuffix: suffix})
		for _, uid := range []string{"____system", "uu1"} {
			peer := "uu1"
			if uid == peer {
				peer = "____system"
			}
			event := channelappendcontract.CommittedEnvelope{MessageID: 1, ChannelType: frame.ChannelTypePerson, ChannelID: codec.ToCommandChannel(runtimechannelid.EncodePersonChannel(uid, peer)), FromUID: "____system", SyncOnce: true}
			packet, err := writer.buildOnlineDeliveryRecvPacket(event, uid, 123)
			if err != nil || packet.ChannelID != peer || !packet.SyncOnce {
				t.Fatalf("person packet=%+v err=%v want peer=%s", packet, err, peer)
			}
		}
		event := channelappendcontract.CommittedEnvelope{MessageID: 1, ChannelType: 2, ChannelID: codec.ToCommandChannel("group"), SyncOnce: true}
		packet, err := writer.buildOnlineDeliveryRecvPacket(event, "uu1", 123)
		if err != nil || packet.ChannelID != "group" || !packet.SyncOnce {
			t.Fatalf("group packet=%+v err=%v", packet, err)
		}
	}
}

func TestBuildOnlineDeliveryRecvPacketPreservesNoPersist(t *testing.T) {
	for _, seq := range []uint64{0, 1} {
		event := channelappendcontract.CommittedEnvelope{MessageID: 1, MessageSeq: seq, ChannelID: "room", ChannelType: frame.ChannelTypeGroup}
		packet, err := (&LocalSessionWriter{}).buildOnlineDeliveryRecvPacket(event, "u2", 123)
		if err != nil {
			t.Fatal(err)
		}
		if packet.NoPersist != (seq == 0) {
			t.Fatalf("seq=%d NoPersist=%v, want %v", seq, packet.NoPersist, seq == 0)
		}
	}
}

func TestLocalSessionWriterPreservesMessageSettingsOnWire(t *testing.T) {
	for _, seq := range []uint64{0, 1} {
		for _, setting := range []frame.Setting{0, frame.SettingReceiptEnabled, frame.SettingReceiptEnabled | frame.SettingTopic, 0xff} {
			t.Run(fmt.Sprintf("seq=%d/setting=%d", seq, setting), func(t *testing.T) {
				registry := online.NewRegistry(online.RegistryOptions{ShardCount: 1})
				session := &localSessionWriterTestSession{}
				route := registerLocalSessionWriterTestSession(t, registry, 1, "receiver", 10, session)
				writer := NewLocalSessionWriter(LocalSessionWriterOptions{Online: registry})
				event := channelappendcontract.CommittedEnvelope{
					MessageID: 1, MessageSeq: seq, ChannelID: "room", ChannelType: frame.ChannelTypeGroup,
					Setting: setting.Uint8(), Expire: 3600, Payload: []byte("receipt probe"),
				}
				if setting.IsSet(frame.SettingTopic) {
					event.Topic = "topic-a"
				}
				result := writer.WriteSession(context.Background(), runtimedelivery.LocalSessionWrite{Event: event, Route: route})
				if result.Disposition != runtimedelivery.SessionWriteAccepted {
					t.Fatalf("write result = %+v", result)
				}
				packet := session.last.Load()
				if packet == nil {
					t.Fatal("no receive packet")
				}
				for _, version := range []uint8{3, frame.LatestVersion} {
					protocol := codec.New()
					wire, err := protocol.EncodeFrame(packet, version)
					if err != nil {
						t.Fatal(err)
					}
					decoded, _, err := protocol.DecodeFrame(wire, version)
					if err != nil {
						t.Fatal(err)
					}
					recv, ok := decoded.(*frame.RecvPacket)
					if !ok {
						t.Fatalf("decoded type = %T", decoded)
					}
					if recv.Setting != setting || recv.Topic != event.Topic || recv.Expire != event.Expire {
						t.Errorf("version=%d received setting/topic/expire = %d/%q/%d, want %d/%q/%d", version, recv.Setting, recv.Topic, recv.Expire, setting, event.Topic, event.Expire)
					}
					if recv.NoPersist != (seq == 0) || string(recv.Payload) != string(event.Payload) {
						t.Fatalf("unexpected receive packet = %+v", recv)
					}
				}
			})
		}
	}
}

func TestLocalSessionWriterPrepareEventGroupPersonThreadAndErrorSemantics(t *testing.T) {
	registry := online.NewRegistry(online.RegistryOptions{ShardCount: 4})
	s1 := &localSessionWriterTestSession{}
	s2 := &localSessionWriterTestSession{}
	r1 := registerLocalSessionWriterTestSession(t, registry, 1, "u1", 10, s1)
	r2 := registerLocalSessionWriterTestSession(t, registry, 1, "u2", 20, s2)
	stale := r2
	stale.OwnerSeq++

	writer := NewLocalSessionWriter(LocalSessionWriterOptions{
		CommandChannelSuffix: "__cmd",
		Online:               registry,
	})
	batcher, ok := any(writer).(runtimedelivery.PreparedSessionWriter)
	if !ok {
		t.Fatal("LocalSessionWriter does not implement PreparedSessionWriter")
	}

	// 1. Group channel with command suffix: every recipient receives the same immutable packet fields.
	pubMeta := []byte{0x03, 0x01, 0x02}
	groupEvent := channelappendcontract.CommittedEnvelope{
		MessageID: 77, MessageSeq: 8, ChannelID: "group-1__cmd", ChannelType: frame.ChannelTypeGroup,
		FromUID: "sender", ClientMsgNo: "c-77", Setting: frame.SettingReceiptEnabled.Uint8(),
		Topic: "news", Expire: 60, RedDot: true, SyncOnce: true, Payload: []byte("group-body"),
		PublicationMetadata: pubMeta,
	}
	preparedGroup := batcher.PrepareEvent(groupEvent)
	if res := preparedGroup.WriteRoute(context.Background(), r1); res.Disposition != runtimedelivery.SessionWriteAccepted {
		t.Fatalf("prepared group write r1 = %#v", res)
	}
	if res := preparedGroup.WriteRoute(context.Background(), r2); res.Disposition != runtimedelivery.SessionWriteAccepted {
		t.Fatalf("prepared group write r2 = %#v", res)
	}
	p1, p2 := s1.last.Load(), s2.last.Load()
	if p1 == nil || p2 == nil || p1.ChannelID != "group-1" || p2.ChannelID != "group-1" || p1.Timestamp != p2.Timestamp || p1.Topic != "news" || !p1.SyncOnce || string(p1.PublicationMetadata) != string(pubMeta) || string(p2.PublicationMetadata) != string(pubMeta) {
		t.Fatalf("prepared group packets mismatch: p1=%#v p2=%#v", p1, p2)
	}

	// 2. Person channel must still project recipient-specific peer ChannelIDs without aliasing.
	personEvent := channelappendcontract.CommittedEnvelope{
		MessageID: 78, MessageSeq: 9, ChannelID: runtimechannelid.EncodePersonChannel("u1", "u2") + "__cmd",
		ChannelType: frame.ChannelTypePerson, FromUID: "u1", Payload: []byte("dm-body"),
	}
	preparedPerson := batcher.PrepareEvent(personEvent)
	if res := preparedPerson.WriteRoute(context.Background(), r1); res.Disposition != runtimedelivery.SessionWriteAccepted {
		t.Fatalf("prepared person write r1 = %#v", res)
	}
	if res := preparedPerson.WriteRoute(context.Background(), r2); res.Disposition != runtimedelivery.SessionWriteAccepted {
		t.Fatalf("prepared person write r2 = %#v", res)
	}
	if got := s1.last.Load().ChannelID; got != "u2" {
		t.Fatalf("person recipient u1 channelID = %q, want u2", got)
	}
	if got := s2.last.Load().ChannelID; got != "u1" {
		t.Fatalf("person recipient u2 channelID = %q, want u1", got)
	}

	// 3. Thread DM channel must project distinct recipient views.
	threadParent := runtimechannelid.EncodePersonChannel("u1", "u2")
	threadEvent := channelappendcontract.CommittedEnvelope{
		MessageID: 79, MessageSeq: 10, ChannelID: "t1/1/" + threadParent + "/999",
		ChannelType: frame.ChannelTypeThread, FromUID: "u1", Payload: []byte("thread-body"),
	}
	preparedThread := batcher.PrepareEvent(threadEvent)
	if res := preparedThread.WriteRoute(context.Background(), r1); res.Disposition != runtimedelivery.SessionWriteAccepted {
		t.Fatalf("prepared thread write r1 = %#v", res)
	}
	if res := preparedThread.WriteRoute(context.Background(), r2); res.Disposition != runtimedelivery.SessionWriteAccepted {
		t.Fatalf("prepared thread write r2 = %#v", res)
	}
	wantT1 := runtimechannelid.ProjectThreadChannelForUser("u1", threadEvent.ChannelID)
	wantT2 := runtimechannelid.ProjectThreadChannelForUser("u2", threadEvent.ChannelID)
	if s1.last.Load().ChannelID != wantT1 || s2.last.Load().ChannelID != wantT2 {
		t.Fatalf("thread projections = (%q, %q), want (%q, %q)", s1.last.Load().ChannelID, s2.last.Load().ChannelID, wantT1, wantT2)
	}

	// 4. Overflow message ID must still drop stale routes with Err=nil and active routes with Err=overflow.
	overflowPrepared := batcher.PrepareEvent(channelappendcontract.CommittedEnvelope{MessageID: uint64(1 << 63), ChannelType: frame.ChannelTypeGroup})
	if res := overflowPrepared.WriteRoute(context.Background(), stale); res.Disposition != runtimedelivery.SessionWriteDropped || res.Err != nil {
		t.Fatalf("stale route with overflow event = %#v, want dropped with nil err", res)
	}
	if res := overflowPrepared.WriteRoute(context.Background(), r1); res.Disposition != runtimedelivery.SessionWriteDropped || !errors.Is(res.Err, errOnlineDeliveryMessageIDOverflow) {
		t.Fatalf("active route with overflow event = %#v, want dropped with overflow err", res)
	}
}
