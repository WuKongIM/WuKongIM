package delivery

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type optContractTypedOnlySession struct {
	typedCalls    atomic.Int32
	fallbackCalls atomic.Int32
	mu            sync.Mutex
	captured      []frame.RecvPacket
	record        bool
}

func (s *optContractTypedOnlySession) CloseSession(string) error { return nil }
func (s *optContractTypedOnlySession) CanReuseRecvPacket() bool  { return true }
func (s *optContractTypedOnlySession) WriteDelivery(payload any) error {
	s.fallbackCalls.Add(1)
	pkt, ok := payload.(*frame.RecvPacket)
	if !ok {
		return errors.New("unexpected payload")
	}
	return s.WriteRecvPacket(pkt)
}
func (s *optContractTypedOnlySession) WriteRecvPacket(pkt *frame.RecvPacket) error {
	s.typedCalls.Add(1)
	if s.record {
		cp := *pkt
		cp.Payload = append([]byte(nil), pkt.Payload...)
		cp.PublicationMetadata = append([]byte(nil), pkt.PublicationMetadata...)
		s.mu.Lock()
		s.captured = append(s.captured, cp)
		s.mu.Unlock()
	}
	return nil
}

// TestLocalSessionWriterBorrowedAndPooledPrepareContract defines all failure modes
// for LocalSessionWriter.SupportsBorrowedPayload(), pooled preparedOnlineDeliveryWriter
// with Release(), and typed WriteRecvPacket dispatch on shared group packets:
//  1. LocalSessionWriter implements BorrowedPayloadSessionWriter (SupportsBorrowedPayload()==true)
//     and PrepareEvent returns a ReleasablePreparedEventSessionWriter.
//  2. Shared-packet (ChannelTypeGroup) and per-recipient (ChannelTypePerson/Thread)
//     writes through CanReuseRecvPacket()==true sessions dispatch via typed
//     WriteRecvPacket (never WriteDelivery) and allocate 0 B/op across
//     PrepareEvent + WriteRoute + Release.
//  3. Retaining sessions (CanReuseRecvPacket()==false) ALWAYS receive detached
//     *frame.RecvPacket copies with cloned Payload and PublicationMetadata
//     (preserving nil vs non-nil empty slice) across BOTH WriteSession and
//     PrepareEvent+WriteRoute, so mutating input payload buffers and calling
//     Release() + reusing pooled writers NEVER corrupts retained packets.
//  4. Double Release() and Release() on nil-writer PrepareEvent are safe no-ops.
//  5. Concurrent -race stress mixing typed and retaining sessions while overwriting
//     caller payload buffers after each call.
func TestLocalSessionWriterBorrowedAndPooledPrepareContract(t *testing.T) {
	now := func() time.Time { return time.Unix(1700000456, 0) }

	t.Run("capability_typed_dispatch_and_zero_alloc", func(t *testing.T) {
		reg := online.NewRegistry(online.RegistryOptions{})
		s1 := &optContractTypedOnlySession{record: true}
		s2 := &optContractTypedOnlySession{record: true}
		r1 := registerOptContractSession(t, reg, "u1", 101, s1)
		r2 := registerOptContractSession(t, reg, "u2", 102, s2)
		writer := NewLocalSessionWriter(LocalSessionWriterOptions{
			Online: reg,
			Now:    now,
		})

		var bp runtimedelivery.BorrowedPayloadSessionWriter = writer
		if !bp.SupportsBorrowedPayload() {
			t.Fatalf("LocalSessionWriter.SupportsBorrowedPayload() = false, want true")
		}
		var nilWriter *LocalSessionWriter
		if nilWriter.SupportsBorrowedPayload() {
			t.Fatalf("nil LocalSessionWriter.SupportsBorrowedPayload() = true, want false")
		}

		event := channelappendcontract.CommittedEnvelope{
			MessageID:   7001,
			MessageSeq:  42,
			ChannelID:   "group-hot",
			ChannelType: frame.ChannelTypeGroup,
			FromUID:     "u0",
			ClientMsgNo: "cmn-7001",
			RedDot:      true,
			Payload:     []byte("group-payload-bytes"),
		}
		prepared := writer.PrepareEvent(event)
		releasable, ok := prepared.(runtimedelivery.ReleasablePreparedEventSessionWriter)
		if !ok {
			t.Fatalf("PrepareEvent did not return ReleasablePreparedEventSessionWriter")
		}
		if res := prepared.WriteRoute(context.Background(), r1); res.Disposition != runtimedelivery.SessionWriteAccepted {
			t.Fatalf("WriteRoute(r1) = %+v", res)
		}
		if res := prepared.WriteRoute(context.Background(), r2); res.Disposition != runtimedelivery.SessionWriteAccepted {
			t.Fatalf("WriteRoute(r2) = %+v", res)
		}
		releasable.Release()
		// Double release must be a safe no-op.
		releasable.Release()

		if s1.typedCalls.Load() != 1 || s1.fallbackCalls.Load() != 0 {
			t.Fatalf("s1 typed=%d fallback=%d, want typed=1 fallback=0", s1.typedCalls.Load(), s1.fallbackCalls.Load())
		}
		if s2.typedCalls.Load() != 1 || s2.fallbackCalls.Load() != 0 {
			t.Fatalf("s2 typed=%d fallback=%d, want typed=1 fallback=0", s2.typedCalls.Load(), s2.fallbackCalls.Load())
		}
		if !bytes.Equal(s1.captured[0].Payload, event.Payload) || s1.captured[0].ChannelID != "group-hot" {
			t.Fatalf("captured mismatch: %+v", s1.captured[0])
		}

		// Nil writer PrepareEvent + Release safety.
		nilPrepared := nilWriter.PrepareEvent(event)
		if res := nilPrepared.WriteRoute(context.Background(), r1); res.Disposition != runtimedelivery.SessionWriteRetryable {
			t.Fatalf("nil writer WriteRoute = %+v, want retryable", res)
		}
		if rel, ok := nilPrepared.(runtimedelivery.ReleasablePreparedEventSessionWriter); ok {
			rel.Release()
		}

		// Zero allocs for PrepareEvent + WriteRoute + Release across shared group & person channels.
		if !raceEnabled {
			s1.record = false
			s2.record = false
			allocsGroup := testing.AllocsPerRun(100, func() {
				pw := writer.PrepareEvent(event)
				pw.WriteRoute(context.Background(), r1)
				pw.WriteRoute(context.Background(), r2)
				pw.(runtimedelivery.ReleasablePreparedEventSessionWriter).Release()
			})
			if allocsGroup != 0 {
				t.Fatalf("PrepareEvent+WriteRoute+Release (group) allocs = %.1f, want 0", allocsGroup)
			}

			personEvent := event
			personEvent.ChannelID = runtimechannelid.EncodePersonChannel("u1", "u2")
			personEvent.ChannelType = frame.ChannelTypePerson
			allocsPerson := testing.AllocsPerRun(100, func() {
				pw := writer.PrepareEvent(personEvent)
				pw.WriteRoute(context.Background(), r1)
				pw.WriteRoute(context.Background(), r2)
				pw.(runtimedelivery.ReleasablePreparedEventSessionWriter).Release()
			})
			if allocsPerson != 0 {
				t.Fatalf("PrepareEvent+WriteRoute+Release (person) allocs = %.1f, want 0", allocsPerson)
			}
		}
	})

	t.Run("retaining_session_clones_borrowed_payload_and_detaches_packet", func(t *testing.T) {
		reg := online.NewRegistry(online.RegistryOptions{})
		retaining := &optContractRetainingDeliverySession{}
		route := registerOptContractSession(t, reg, "bob", 201, retaining)
		writer := NewLocalSessionWriter(LocalSessionWriterOptions{
			Online: reg,
			Now:    now,
		})

		// 1. Group sharedPacket path via PrepareEvent + Release.
		payload1 := []byte("first-group-payload")
		meta1 := []byte{1, 2, 3, 4}
		event1 := channelappendcontract.CommittedEnvelope{
			MessageID:           8001,
			MessageSeq:          1,
			ChannelID:           "grp-1",
			ChannelType:         frame.ChannelTypeGroup,
			FromUID:             "alice",
			Payload:             payload1,
			PublicationMetadata: meta1,
		}
		pw1 := writer.PrepareEvent(event1)
		if res := pw1.WriteRoute(context.Background(), route); res.Disposition != runtimedelivery.SessionWriteAccepted {
			t.Fatalf("WriteRoute(1) = %+v", res)
		}
		pw1.(runtimedelivery.ReleasablePreparedEventSessionWriter).Release()
		// Overwrite caller buffers AND reuse pooled writer with different message.
		for i := range payload1 {
			payload1[i] = 'X'
		}
		for i := range meta1 {
			meta1[i] = 0xFF
		}

		// 2. Person path via PrepareEvent + Release (with nil vs empty slice preservation).
		payload2 := []byte("second-person-payload")
		event2 := channelappendcontract.CommittedEnvelope{
			MessageID:           8002,
			MessageSeq:          2,
			ChannelID:           runtimechannelid.EncodePersonChannel("alice", "bob"),
			ChannelType:         frame.ChannelTypePerson,
			FromUID:             "alice",
			Payload:             payload2,
			PublicationMetadata: nil,
		}
		pw2 := writer.PrepareEvent(event2)
		if res := pw2.WriteRoute(context.Background(), route); res.Disposition != runtimedelivery.SessionWriteAccepted {
			t.Fatalf("WriteRoute(2) = %+v", res)
		}
		pw2.(runtimedelivery.ReleasablePreparedEventSessionWriter).Release()
		for i := range payload2 {
			payload2[i] = 'Y'
		}

		// 3. Single-route WriteSession path with retaining session.
		payload3 := []byte("third-single-payload")
		event3 := channelappendcontract.CommittedEnvelope{
			MessageID:   8003,
			MessageSeq:  3,
			ChannelID:   "grp-3",
			ChannelType: frame.ChannelTypeGroup,
			FromUID:     "alice",
			Payload:     payload3,
		}
		if res := writer.WriteSession(context.Background(), runtimedelivery.LocalSessionWrite{Event: event3, Route: route}); res.Disposition != runtimedelivery.SessionWriteAccepted {
			t.Fatalf("WriteSession(3) = %+v", res)
		}
		for i := range payload3 {
			payload3[i] = 'Z'
		}

		if len(retaining.retained) != 3 {
			t.Fatalf("retained = %d, want 3", len(retaining.retained))
		}
		if retaining.retained[0].MessageID != 8001 || string(retaining.retained[0].Payload) != "first-group-payload" || !bytes.Equal(retaining.retained[0].PublicationMetadata, []byte{1, 2, 3, 4}) {
			t.Fatalf("retained[0] corrupted: %+v", retaining.retained[0])
		}
		if retaining.retained[1].MessageID != 8002 || retaining.retained[1].ChannelID != "alice" || string(retaining.retained[1].Payload) != "second-person-payload" || retaining.retained[1].PublicationMetadata != nil {
			t.Fatalf("retained[1] corrupted: %+v", retaining.retained[1])
		}
		if retaining.retained[2].MessageID != 8003 || string(retaining.retained[2].Payload) != "third-single-payload" {
			t.Fatalf("retained[2] corrupted: %+v", retaining.retained[2])
		}
		if retaining.retained[0] == retaining.retained[1] || retaining.retained[0] == retaining.retained[2] {
			t.Fatalf("retained packets aliased the same *frame.RecvPacket pointer")
		}
	})

	t.Run("concurrent_mixed_sessions_stress", func(t *testing.T) {
		reg := online.NewRegistry(online.RegistryOptions{})
		typedSess := &optContractTypedOnlySession{}
		retainingSess := &optContractRetainingDeliverySession{}
		rTyped := registerOptContractSession(t, reg, "u-typed", 301, typedSess)
		rRetain := registerOptContractSession(t, reg, "u-retain", 302, retainingSess)
		writer := NewLocalSessionWriter(LocalSessionWriterOptions{Online: reg, Now: now})

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				buf := make([]byte, 32)
				for iter := 0; iter < 50; iter++ {
					for k := range buf {
						buf[k] = byte('a' + (id+iter)%26)
					}
					ev := channelappendcontract.CommittedEnvelope{
						MessageID:   uint64(id*1000 + iter + 1),
						MessageSeq:  uint64(iter + 1),
						ChannelID:   "grp-stress",
						ChannelType: frame.ChannelTypeGroup,
						FromUID:     "sender",
						Payload:     buf,
					}
					pw := writer.PrepareEvent(ev)
					pw.WriteRoute(context.Background(), rTyped)
					pw.WriteRoute(context.Background(), rRetain)
					pw.(runtimedelivery.ReleasablePreparedEventSessionWriter).Release()
					// Overwrite caller buffer immediately after release.
					for k := range buf {
						buf[k] = 0x55
					}
				}
			}(g)
		}
		wg.Wait()
		retainingSess.mu.Lock()
		defer retainingSess.mu.Unlock()
		if len(retainingSess.retained) != 400 {
			t.Fatalf("retained len = %d, want 400", len(retainingSess.retained))
		}
		for i, pkt := range retainingSess.retained {
			if len(pkt.Payload) != 32 || pkt.Payload[0] == 0x55 {
				t.Fatalf("retained[%d] payload corrupted: %x", i, pkt.Payload)
			}
		}
	})
}

func BenchmarkLocalSessionWriterPreparedGroupBatch(b *testing.B) {
	reg := online.NewRegistry(online.RegistryOptions{})
	routes := make([]onlinedelivery.Route, 8)
	for i := range routes {
		routes[i] = registerOptContractSession(b, reg, "u-bench", uint64(100+i), &optContractTypedOnlySession{})
	}
	writer := NewLocalSessionWriter(LocalSessionWriterOptions{
		Online: reg,
		Now:    func() time.Time { return time.Unix(1700000456, 0) },
	})
	event := channelappendcontract.CommittedEnvelope{
		MessageID:   9001,
		MessageSeq:  1,
		ChannelID:   "grp-bench",
		ChannelType: frame.ChannelTypeGroup,
		FromUID:     "u0",
		ClientMsgNo: "cmn-bench",
		RedDot:      true,
		Payload:     []byte("benchmark-group-payload-64-bytes-012345678901234567890123456789"),
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pw := writer.PrepareEvent(event)
		for _, r := range routes {
			if res := pw.WriteRoute(ctx, r); res.Disposition != runtimedelivery.SessionWriteAccepted {
				b.Fatalf("WriteRoute=%+v", res)
			}
		}
		pw.(runtimedelivery.ReleasablePreparedEventSessionWriter).Release()
	}
}
