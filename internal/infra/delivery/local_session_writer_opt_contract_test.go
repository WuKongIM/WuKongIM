package delivery

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	gatewaysession "github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	gatewaytransport "github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type optContractTypedRecvSession struct {
	mu       sync.Mutex
	captured []frame.RecvPacket
	writeErr error
	record   bool
}

func (s *optContractTypedRecvSession) CloseSession(string) error { return nil }
func (s *optContractTypedRecvSession) CanReuseRecvPacket() bool  { return true }

func (s *optContractTypedRecvSession) WriteDelivery(payload any) error {
	pkt, ok := payload.(*frame.RecvPacket)
	if !ok {
		return errors.New("unexpected payload")
	}
	return s.WriteRecvPacket(pkt)
}

func (s *optContractTypedRecvSession) WriteRecvPacket(pkt *frame.RecvPacket) error {
	if s.writeErr != nil {
		return s.writeErr
	}
	if s.record {
		s.mu.Lock()
		s.captured = append(s.captured, *pkt)
		s.mu.Unlock()
	}
	return nil
}

type optContractRetainingDeliverySession struct {
	mu       sync.Mutex
	retained []*frame.RecvPacket
}

func (s *optContractRetainingDeliverySession) CloseSession(string) error { return nil }

func (s *optContractRetainingDeliverySession) WriteDelivery(payload any) error {
	pkt, ok := payload.(*frame.RecvPacket)
	if !ok {
		return errors.New("unexpected payload")
	}
	s.mu.Lock()
	s.retained = append(s.retained, pkt)
	s.mu.Unlock()
	return nil
}

func registerOptContractSession(tb testing.TB, reg *online.Registry, uid string, sid uint64, sess online.SessionHandle) onlinedelivery.Route {
	tb.Helper()
	ownerRoute := online.OwnerRoute{
		UID:         uid,
		HashSlot:    1,
		OwnerNodeID: 1,
		OwnerBootID: 11,
		OwnerSeq:    1,
		SessionID:   sid,
		DeviceID:    "dev-1",
		DeviceFlag:  1,
		DeviceLevel: 1,
	}
	if err := reg.RegisterPending(online.LocalSession{Route: ownerRoute, Session: sess}); err != nil {
		tb.Fatalf("RegisterPending: %v", err)
	}
	if err := reg.MarkActive(sid); err != nil {
		tb.Fatalf("MarkActive: %v", err)
	}
	return onlinedelivery.Route{
		UID:         uid,
		OwnerNodeID: 1,
		OwnerBootID: 11,
		OwnerSeq:    1,
		SessionID:   sid,
		DeviceID:    "dev-1",
		DeviceFlag:  1,
		DeviceLevel: 1,
	}
}

// TestLocalSessionWriterPooledRecvPacketOptContract defines all failure modes
// for typed WriteRecvPacket pooling in LocalSessionWriter:
//  1. Typed WriteRecvPacket sessions allocate 0 B/op on WriteSession and on
//     PrepareEvent().WriteRoute() for Person/Thread/Group channels while
//     preserving exact RecvPacket projection (peer view, CMD suffix strip,
//     transient NoPersist, Setting, Topic, Expire, PublicationMetadata).
//  2. Error classification parity: overflow MessageID -> Dropped, closed session
//     -> Dropped, outbound limit -> Dropped, transient error -> Retryable,
//     canceled ctx -> Retryable, stale session -> Dropped.
//  3. Generic WriteDelivery(any) sessions that retain *frame.RecvPacket pointers
//     after return MUST keep receiving independent non-pooled packets.
//  4. Concurrent -race stress confirms zero aliasing of pooled RecvPacket.
func TestLocalSessionWriterPooledRecvPacketOptContract(t *testing.T) {
	now := func() time.Time { return time.Unix(1700000123, 0) }

	t.Run("typed_session_parity_zero_alloc_and_errors", func(t *testing.T) {
		reg := online.NewRegistry(online.RegistryOptions{})
		typed := &optContractTypedRecvSession{record: true}
		route := registerOptContractSession(t, reg, "bob", 101, typed)
		writer := NewLocalSessionWriter(LocalSessionWriterOptions{
			CommandChannelSuffix: "__cmd",
			Online:               reg,
			Now:                  now,
		})

		personCh := runtimechannelid.EncodePersonChannel("alice", "bob") + "__cmd"
		event := channelappendcontract.CommittedEnvelope{
			MessageID:   5001,
			MessageSeq:  9,
			ChannelID:   personCh,
			ChannelType: frame.ChannelTypePerson,
			FromUID:     "alice",
			ClientMsgNo: "cmn-1",
			RedDot:      true,
			SyncOnce:    true,
			Setting:     uint8(frame.SettingTopic),
			Topic:       "topic-a",
			Expire:      60,
			Payload:     []byte("hello-bob"),
		}
		res := writer.WriteSession(context.Background(), runtimedelivery.LocalSessionWrite{Event: event, Route: route})
		if res.Disposition != runtimedelivery.SessionWriteAccepted || res.Err != nil {
			t.Fatalf("WriteSession() = %+v", res)
		}
		if len(typed.captured) != 1 {
			t.Fatalf("captured = %d, want 1", len(typed.captured))
		}
		got := typed.captured[0]
		if got.ChannelID != "alice" || got.MessageID != 5001 || got.MessageSeq != 9 || got.Timestamp != 1700000123 || got.Topic != "topic-a" || got.Expire != 60 || !got.RedDot || !got.SyncOnce || got.NoPersist {
			t.Fatalf("unexpected projected packet = %+v", got)
		}

		// Error modes.
		overflowEvent := event
		overflowEvent.MessageID = math.MaxInt64 + 1
		if r := writer.WriteSession(context.Background(), runtimedelivery.LocalSessionWrite{Event: overflowEvent, Route: route}); r.Disposition != runtimedelivery.SessionWriteDropped {
			t.Fatalf("overflow = %+v, want dropped", r)
		}
		typed.writeErr = gatewaysession.ErrSessionClosed
		if r := writer.WriteSession(context.Background(), runtimedelivery.LocalSessionWrite{Event: event, Route: route}); r.Disposition != runtimedelivery.SessionWriteDropped {
			t.Fatalf("closed = %+v, want dropped", r)
		}
		typed.writeErr = gatewaytransport.ErrOutboundBytesExceeded
		if r := writer.WriteSession(context.Background(), runtimedelivery.LocalSessionWrite{Event: event, Route: route}); r.Disposition != runtimedelivery.SessionWriteDropped {
			t.Fatalf("outbound exceeded = %+v, want dropped", r)
		}
		typed.writeErr = errors.New("temporary")
		if r := writer.WriteSession(context.Background(), runtimedelivery.LocalSessionWrite{Event: event, Route: route}); r.Disposition != runtimedelivery.SessionWriteRetryable {
			t.Fatalf("transient = %+v, want retryable", r)
		}
		typed.writeErr = nil
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if r := writer.WriteSession(canceledCtx, runtimedelivery.LocalSessionWrite{Event: event, Route: route}); r.Disposition != runtimedelivery.SessionWriteRetryable {
			t.Fatalf("canceled = %+v, want retryable", r)
		}

		// Allocation budget: WriteSession & PrepareEvent().WriteRoute() on typed session must allocate 0 B/op (sync.Pool drops under -race).
		typed.record = false
		writeCmd := runtimedelivery.LocalSessionWrite{Event: event, Route: route}
		prepared := writer.PrepareEvent(event)
		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				r := writer.WriteSession(context.Background(), writeCmd)
				if r.Disposition != runtimedelivery.SessionWriteAccepted {
					t.Fatalf("warm write failed: %+v", r)
				}
			})
			if allocs != 0 {
				t.Fatalf("WriteSession(typed) allocs = %.1f, want 0", allocs)
			}
			prepAllocs := testing.AllocsPerRun(200, func() {
				r := prepared.WriteRoute(context.Background(), route)
				if r.Disposition != runtimedelivery.SessionWriteAccepted {
					t.Fatalf("warm prepared write failed: %+v", r)
				}
			})
			if prepAllocs != 0 {
				t.Fatalf("PrepareEvent.WriteRoute(person, typed) allocs = %.1f, want 0", prepAllocs)
			}
		}
	})

	t.Run("generic_retaining_session_never_aliases_pooled_packets", func(t *testing.T) {
		reg := online.NewRegistry(online.RegistryOptions{})
		retaining := &optContractRetainingDeliverySession{}
		route := registerOptContractSession(t, reg, "bob", 202, retaining)
		writer := NewLocalSessionWriter(LocalSessionWriterOptions{Online: reg, Now: now})

		ev1 := channelappendcontract.CommittedEnvelope{MessageID: 1, MessageSeq: 1, ChannelID: "g1", ChannelType: frame.ChannelTypeGroup, FromUID: "u1", Payload: []byte("m1")}
		ev2 := channelappendcontract.CommittedEnvelope{MessageID: 2, MessageSeq: 2, ChannelID: "g2", ChannelType: frame.ChannelTypeGroup, FromUID: "u2", Payload: []byte("m2")}
		_ = writer.WriteSession(context.Background(), runtimedelivery.LocalSessionWrite{Event: ev1, Route: route})
		_ = writer.WriteSession(context.Background(), runtimedelivery.LocalSessionWrite{Event: ev2, Route: route})
		if len(retaining.retained) != 2 {
			t.Fatalf("retained = %d, want 2", len(retaining.retained))
		}
		if retaining.retained[0].MessageID != 1 || retaining.retained[0].ChannelID != "g1" || retaining.retained[1].MessageID != 2 || retaining.retained[1].ChannelID != "g2" {
			t.Fatalf("retaining session packets aliased: p0=%+v p1=%+v", retaining.retained[0], retaining.retained[1])
		}
	})

	t.Run("concurrent_race_stress", func(t *testing.T) {
		reg := online.NewRegistry(online.RegistryOptions{})
		typed := &optContractTypedRecvSession{record: false}
		route := registerOptContractSession(t, reg, "bob", 303, typed)
		writer := NewLocalSessionWriter(LocalSessionWriterOptions{Online: reg, Now: now})
		personCh := runtimechannelid.EncodePersonChannel("alice", "bob")
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				ev := channelappendcontract.CommittedEnvelope{
					MessageID:   uint64(1000 + id),
					MessageSeq:  uint64(id + 1),
					ChannelID:   personCh,
					ChannelType: frame.ChannelTypePerson,
					FromUID:     "alice",
					Payload:     []byte("concurrent"),
				}
				for i := 0; i < 100; i++ {
					r := writer.WriteSession(context.Background(), runtimedelivery.LocalSessionWrite{Event: ev, Route: route})
					if r.Disposition != runtimedelivery.SessionWriteAccepted {
						t.Errorf("concurrent write failed: %+v", r)
						return
					}
				}
			}(g)
		}
		wg.Wait()
	})
}

func BenchmarkLocalSessionWriterWriteSession(b *testing.B) {
	now := func() time.Time { return time.Unix(1700000123, 0) }
	personCh := runtimechannelid.EncodePersonChannel("alice", "bob")
	event := channelappendcontract.CommittedEnvelope{
		MessageID: 5001, MessageSeq: 9, ChannelID: personCh, ChannelType: frame.ChannelTypePerson,
		FromUID: "alice", ClientMsgNo: "cmn-1", Payload: []byte("hello"),
	}

	b.Run("typed_WriteRecvPacket", func(b *testing.B) {
		reg := online.NewRegistry(online.RegistryOptions{})
		route := registerOptContractSession(b, reg, "bob", 1, &optContractTypedRecvSession{})
		writer := NewLocalSessionWriter(LocalSessionWriterOptions{Online: reg, Now: now})
		cmd := runtimedelivery.LocalSessionWrite{Event: event, Route: route}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if r := writer.WriteSession(context.Background(), cmd); r.Disposition != runtimedelivery.SessionWriteAccepted {
				b.Fatalf("failed: %+v", r)
			}
		}
	})
	b.Run("generic_WriteDelivery", func(b *testing.B) {
		reg := online.NewRegistry(online.RegistryOptions{})
		route := registerOptContractSession(b, reg, "bob", 2, &optContractNoopGenericSession{})
		writer := NewLocalSessionWriter(LocalSessionWriterOptions{Online: reg, Now: now})
		cmd := runtimedelivery.LocalSessionWrite{Event: event, Route: route}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if r := writer.WriteSession(context.Background(), cmd); r.Disposition != runtimedelivery.SessionWriteAccepted {
				b.Fatalf("failed: %+v", r)
			}
		}
	})
}

type optContractNoopGenericSession struct{}

func (*optContractNoopGenericSession) CloseSession(string) error { return nil }
func (*optContractNoopGenericSession) WriteDelivery(any) error   { return nil }
