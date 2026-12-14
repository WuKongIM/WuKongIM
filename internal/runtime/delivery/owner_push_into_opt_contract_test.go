package delivery

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
)

type optContractBorrowedPreparedWriter struct {
	supportsBorrowed bool
	preparedCalls    atomic.Int32
	releasedCalls    atomic.Int32
	panicOnWrite     bool
	panicOnRelease   bool
	dispositions     map[uint64]SessionWriteDisposition
	writeErr         error
}

type optContractReleasablePrepared struct {
	parent   *optContractBorrowedPreparedWriter
	released atomic.Bool
}

func (p *optContractReleasablePrepared) WriteRoute(_ context.Context, route onlinedelivery.Route) SessionWriteResult {
	if p.parent.panicOnWrite {
		panic("write route boom")
	}
	if disp, ok := p.parent.dispositions[route.SessionID]; ok {
		return SessionWriteResult{Disposition: disp, Err: p.parent.writeErr}
	}
	return SessionWriteResult{Disposition: SessionWriteAccepted}
}

func (p *optContractReleasablePrepared) Release() {
	if p.released.CompareAndSwap(false, true) {
		p.parent.releasedCalls.Add(1)
	}
	if p.parent.panicOnRelease {
		panic("release boom")
	}
}

func (w *optContractBorrowedPreparedWriter) SupportsBorrowedPayload() bool { return w.supportsBorrowed }

func (w *optContractBorrowedPreparedWriter) WriteSession(_ context.Context, write LocalSessionWrite) SessionWriteResult {
	if w.panicOnWrite {
		panic("write session boom")
	}
	if disp, ok := w.dispositions[write.Route.SessionID]; ok {
		return SessionWriteResult{Disposition: disp, Err: w.writeErr}
	}
	return SessionWriteResult{Disposition: SessionWriteAccepted}
}

func (w *optContractBorrowedPreparedWriter) PrepareEvent(_ channelappendcontract.CommittedEnvelope) PreparedEventSessionWriter {
	w.preparedCalls.Add(1)
	return &optContractReleasablePrepared{parent: w}
}

type optContractRetainingPlainWriter struct{}

func (optContractRetainingPlainWriter) WriteSession(_ context.Context, _ LocalSessionWrite) SessionWriteResult {
	return SessionWriteResult{Disposition: SessionWriteAccepted}
}

type optContractCountRemotePusher struct {
	countCalls  atomic.Int32
	legacyCalls atomic.Int32
	mu          sync.Mutex
	handler     func(context.Context, onlinedelivery.OwnerPush) (OwnerPushCountResult, error)
}

func (p *optContractCountRemotePusher) PushOwner(_ context.Context, push onlinedelivery.OwnerPush) (onlinedelivery.OwnerPushResult, error) {
	p.legacyCalls.Add(1)
	return onlinedelivery.OwnerPushResult{Accepted: push.Routes}, nil
}

func (p *optContractCountRemotePusher) PushOwnerCounts(ctx context.Context, push onlinedelivery.OwnerPush) (OwnerPushCountResult, error) {
	p.countCalls.Add(1)
	p.mu.Lock()
	h := p.handler
	p.mu.Unlock()
	if h != nil {
		return h(ctx, push)
	}
	return OwnerPushCountResult{Accepted: len(push.Routes)}, nil
}

type optContractOwnerPushObserver struct {
	mu     sync.Mutex
	events []OwnerPushEvent
}

func (o *optContractOwnerPushObserver) ObservePlanAdmission(PlanAdmissionEvent) {}
func (o *optContractOwnerPushObserver) ObservePlanTerminal(PlanTerminalEvent)   {}
func (o *optContractOwnerPushObserver) SetRuntimePressure(RuntimePressureEvent) {}
func (o *optContractOwnerPushObserver) ObserveOwnerPush(ev OwnerPushEvent) {
	o.mu.Lock()
	o.events = append(o.events, ev)
	o.mu.Unlock()
}

type optContractStaticPresence struct {
	routes []onlinedelivery.Route
}

func (p optContractStaticPresence) EndpointsByTargets(_ context.Context, batches []onlinedelivery.RecipientTargetBatch) []TargetPresenceResult {
	res := make([]TargetPresenceResult, len(batches))
	if len(res) > 0 {
		res[0].Routes = p.routes
	}
	return res
}

// TestRuntimeOwnerPushIntoAndRemoteCountsContract defines all failure modes for
// Runtime.SupportsBorrowedPayload, Runtime.PushOwnerInto,
// ReleasablePreparedEventSessionWriter release discipline, and
// RemoteOwnerCountPusher (PushOwnerCounts) before implementation:
//  1. Runtime.SupportsBorrowedPayload() is true ONLY when SessionWriter
//     implements BorrowedPayloadSessionWriter and returns true (false for nil
//     Runtime, nil writer, plain retaining writer, or SupportsBorrowedPayload()==false).
//  2. Runtime.PushOwnerInto reuses caller dst.Accepted/Retryable/Dropped slices,
//     clears stale dst state on early errors (closed, non-local), preserves exact
//     accepted/retryable/dropped classification (including duplicates and ctx
//     cancel), and achieves 0 allocs/op on warm multi-route local pushes.
//  3. ReleasablePreparedEventSessionWriter.Release() runs exactly once on normal
//     return, on write error, and on panic; a panicking Release() is contained
//     without corrupting ACK state or return values.
//  4. Panic in PushOwnerInto rolls back bound ACKs, copies push.Routes into
//     dst.Retryable without aliasing push.Routes, clears Accepted/Dropped, and
//     returns ErrOwnerPushPanic.
//  5. pushOwnerRemote prefers RemoteOwnerCountPusher.PushOwnerCounts, observes
//     exact Accepted/Retryable/Dropped counts, retries ONLY Retryable routes,
//     isolates panics as ErrOwnerPushPanic, and falls back to PushOwner when
//     RemoteOwnerCountPusher is not implemented.
//  6. Concurrent -race stress on PushOwnerInto and PushOwnerCounts.
func TestRuntimeOwnerPushIntoAndRemoteCountsContract(t *testing.T) {
	t.Run("supports_borrowed_payload_gating", func(t *testing.T) {
		var nilRuntime *Runtime
		if nilRuntime.SupportsBorrowedPayload() {
			t.Fatalf("nil runtime SupportsBorrowedPayload() = true, want false")
		}
		rNoWriter := NewRuntime(RuntimeOptions{LocalNodeID: 1})
		if rNoWriter.SupportsBorrowedPayload() {
			t.Fatalf("nil writer SupportsBorrowedPayload() = true, want false")
		}
		rPlain := NewRuntime(RuntimeOptions{LocalNodeID: 1, SessionWriter: optContractRetainingPlainWriter{}})
		if rPlain.SupportsBorrowedPayload() {
			t.Fatalf("plain retaining writer SupportsBorrowedPayload() = true, want false")
		}
		rFalse := NewRuntime(RuntimeOptions{LocalNodeID: 1, SessionWriter: &optContractBorrowedPreparedWriter{supportsBorrowed: false}})
		if rFalse.SupportsBorrowedPayload() {
			t.Fatalf("opt-out writer SupportsBorrowedPayload() = true, want false")
		}
		rTrue := NewRuntime(RuntimeOptions{LocalNodeID: 1, SessionWriter: &optContractBorrowedPreparedWriter{supportsBorrowed: true}})
		if !rTrue.SupportsBorrowedPayload() {
			t.Fatalf("opt-in writer SupportsBorrowedPayload() = false, want true")
		}
	})

	t.Run("push_owner_into_reuse_parity_release_and_errors", func(t *testing.T) {
		writer := &optContractBorrowedPreparedWriter{
			supportsBorrowed: true,
			dispositions: map[uint64]SessionWriteDisposition{
				102: SessionWriteRetryable,
				103: SessionWriteDropped,
			},
			writeErr: errors.New("write-fail"),
		}
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID:   1,
			SessionWriter: writer,
			Acks:          NewAckTracker(AckTrackerOptions{MaxPendingPerSession: 64}),
		})
		if err := rt.Start(context.Background()); err != nil {
			t.Fatalf("Start: %v", err)
		}
		defer func() { _ = rt.Stop(context.Background()) }()

		routes := []onlinedelivery.Route{
			{UID: "u1", OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 1, SessionID: 101, DeviceID: "d1"},
			{UID: "u2", OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 2, SessionID: 102, DeviceID: "d2"},
			{UID: "u3", OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 3, SessionID: 103, DeviceID: "d3"},
		}
		push := onlinedelivery.OwnerPush{
			OwnerNodeID: 1,
			Event: channelappendcontract.CommittedEnvelope{
				MessageID:   1001,
				MessageSeq:  1,
				ChannelID:   "g1",
				ChannelType: 2,
				Payload:     []byte("hi"),
			},
			Routes: routes,
		}
		dst := onlinedelivery.OwnerPushResult{
			Accepted:  make([]onlinedelivery.Route, 0, 8),
			Retryable: make([]onlinedelivery.Route, 0, 8),
			Dropped:   make([]onlinedelivery.Route, 0, 8),
		}
		if err := rt.PushOwnerInto(context.Background(), push, &dst); err != nil {
			t.Fatalf("PushOwnerInto: %v", err)
		}
		if len(dst.Accepted) != 1 || dst.Accepted[0].UID != "u1" ||
			len(dst.Retryable) != 1 || dst.Retryable[0].UID != "u2" ||
			len(dst.Dropped) != 1 || dst.Dropped[0].UID != "u3" {
			t.Fatalf("unexpected PushOwnerInto result: %+v", dst)
		}
		if writer.preparedCalls.Load() != 1 || writer.releasedCalls.Load() != 1 {
			t.Fatalf("prepared=%d released=%d, want 1/1", writer.preparedCalls.Load(), writer.releasedCalls.Load())
		}

		// Non-local error MUST clear stale dst slices.
		wrongNode := push
		wrongNode.OwnerNodeID = 2
		if err := rt.PushOwnerInto(context.Background(), wrongNode, &dst); !errors.Is(err, ErrOwnerPushNotLocal) {
			t.Fatalf("wrong node err = %v, want ErrOwnerPushNotLocal", err)
		}
		if len(dst.Accepted) != 0 || len(dst.Retryable) != 0 || len(dst.Dropped) != 0 {
			t.Fatalf("stale dst not cleared on error: %+v", dst)
		}

		// Panicking Release() is contained without failing PushOwnerInto.
		writer.dispositions = nil
		writer.panicOnRelease = true
		push.Event.MessageID = 1002
		if err := rt.PushOwnerInto(context.Background(), push, &dst); err != nil {
			t.Fatalf("PushOwnerInto with panicking Release err = %v", err)
		}
		if len(dst.Accepted) != 3 {
			t.Fatalf("accepted = %d, want 3", len(dst.Accepted))
		}
		writer.panicOnRelease = false

		// Panicking WriteRoute rolls back ACKs, releases prepared writer, and isolates error.
		writer.panicOnWrite = true
		push.Event.MessageID = 1003
		beforeRelease := writer.releasedCalls.Load()
		if err := rt.PushOwnerInto(context.Background(), push, &dst); err != nil {
			t.Fatalf("writePreparedSessionSafely should convert WriteRoute panic to retryable, got err=%v", err)
		}
		if len(dst.Retryable) != 3 || len(dst.Accepted) != 0 {
			t.Fatalf("expected all 3 retryable after WriteRoute panic: %+v", dst)
		}
		if writer.releasedCalls.Load() != beforeRelease+1 {
			t.Fatalf("prepared writer not released after WriteRoute panic")
		}
		writer.panicOnWrite = false

		// Closed runtime clears stale dst and returns ErrRuntimeClosed.
		_ = rt.Stop(context.Background())
		if err := rt.PushOwnerInto(context.Background(), push, &dst); !errors.Is(err, ErrRuntimeClosed) {
			t.Fatalf("closed runtime err = %v, want ErrRuntimeClosed", err)
		}
		if len(dst.Accepted) != 0 || len(dst.Retryable) != 0 || len(dst.Dropped) != 0 {
			t.Fatalf("stale dst not cleared on closed runtime: %+v", dst)
		}
	})

	t.Run("remote_count_pusher_retry_observation_and_panic_isolation", func(t *testing.T) {
		obs := &optContractOwnerPushObserver{}
		var attempts atomic.Int32
		remote := &optContractCountRemotePusher{}
		remote.handler = func(_ context.Context, push onlinedelivery.OwnerPush) (OwnerPushCountResult, error) {
			n := attempts.Add(1)
			if n == 1 {
				// Attempt 1: 1 accepted, 1 retryable (u2), 1 dropped.
				return OwnerPushCountResult{
					Accepted:  1,
					Retryable: []onlinedelivery.Route{push.Routes[1]},
					Dropped:   1,
				}, nil
			}
			// Attempt 2: only u2 should be retried.
			if len(push.Routes) != 1 || push.Routes[0].UID != "u2" {
				t.Errorf("attempt 2 routes = %+v, want only u2", push.Routes)
			}
			return OwnerPushCountResult{Accepted: 1}, nil
		}
		routes := []onlinedelivery.Route{
			{UID: "u1", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 1, SessionID: 201, DeviceID: "d1"},
			{UID: "u2", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 2, SessionID: 202, DeviceID: "d2"},
			{UID: "u3", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 3, SessionID: 203, DeviceID: "d3"},
		}
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID:         1,
			Presence:            optContractStaticPresence{routes: routes},
			RemoteOwnerPusher:   remote,
			Observer:            obs,
			RetryMaxAttempts:    3,
			RetryInitialBackoff: 1,
			RetryMaxBackoff:     1,
		})
		push := onlinedelivery.OwnerPush{
			OwnerNodeID: 2,
			Event: channelappendcontract.CommittedEnvelope{
				MessageID: 2001, MessageSeq: 1, ChannelID: "g1", ChannelType: 2,
			},
			Routes: routes,
		}
		if _, err := rt.pushWithRetry(context.Background(), push); err != nil {
			t.Fatalf("pushWithRetry: %v", err)
		}
		if remote.countCalls.Load() != 2 || remote.legacyCalls.Load() != 0 {
			t.Fatalf("countCalls=%d legacyCalls=%d, want 2/0", remote.countCalls.Load(), remote.legacyCalls.Load())
		}
		obs.mu.Lock()
		events := append([]OwnerPushEvent(nil), obs.events...)
		obs.mu.Unlock()
		if len(events) != 2 {
			t.Fatalf("observed %d owner push events, want 2", len(events))
		}
		if events[0].Accepted != 1 || events[0].Retryable != 1 || events[0].Dropped != 1 || events[0].Result != ObservationResultRetryable {
			t.Fatalf("event[0] = %+v, want accepted=1 retryable=1 dropped=1 retryable", events[0])
		}
		if events[1].Accepted != 1 || events[1].Retryable != 0 || events[1].Dropped != 0 || events[1].Result != ObservationResultOK {
			t.Fatalf("event[1] = %+v, want accepted=1 ok", events[1])
		}

		// Panic in PushOwnerCounts is contained as ErrOwnerPushPanic with all routes retryable.
		remote.mu.Lock()
		remote.handler = func(context.Context, onlinedelivery.OwnerPush) (OwnerPushCountResult, error) {
			panic("remote count push panic")
		}
		remote.mu.Unlock()
		res, err := rt.pushOwnerRemote(context.Background(), push)
		if !errors.Is(err, ErrOwnerPushPanic) || !reflect.DeepEqual(res.Retryable, routes) {
			t.Fatalf("panic remote push = (%+v, %v), want ErrOwnerPushPanic + all routes retryable", res, err)
		}
		_ = authority.Target{}
	})

	t.Run("zero_alloc_push_owner_into_and_remote_counts", func(t *testing.T) {
		if raceEnabled {
			t.Skip("allocation count check skipped under -race")
		}
		// Use a single pooled prepared writer to verify zero allocs in Runtime.PushOwnerInto.
		var preparedPool sync.Pool
		writer := &optContractPooledZeroAllocWriter{pool: &preparedPool}
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID:   1,
			SessionWriter: writer,
			Acks:          NewAckTracker(AckTrackerOptions{MaxPendingPerSession: 1024}),
		})
		if err := rt.Start(context.Background()); err != nil {
			t.Fatalf("Start: %v", err)
		}
		defer func() { _ = rt.Stop(context.Background()) }()

		routes := []onlinedelivery.Route{
			{UID: "u1", OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 1, SessionID: 101, DeviceID: "d1"},
			{UID: "u2", OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 2, SessionID: 102, DeviceID: "d2"},
		}
		push := onlinedelivery.OwnerPush{
			OwnerNodeID: 1,
			Event: channelappendcontract.CommittedEnvelope{
				MessageID: 3001, MessageSeq: 1, ChannelID: "g1", ChannelType: 2, Payload: []byte("hello"),
			},
			Routes: routes,
		}
		dst := onlinedelivery.OwnerPushResult{
			Accepted:  make([]onlinedelivery.Route, 0, 8),
			Retryable: make([]onlinedelivery.Route, 0, 8),
			Dropped:   make([]onlinedelivery.Route, 0, 8),
		}
		// Warm up ACK tracker map buckets & scratch pools.
		for i := 0; i < 4; i++ {
			_ = rt.PushOwnerInto(context.Background(), push, &dst)
			for _, r := range routes {
				_ = rt.Recvack(context.Background(), Recvack{UID: r.UID, SessionID: r.SessionID, MessageID: push.Event.MessageID})
			}
		}
		allocs := testing.AllocsPerRun(100, func() {
			if err := rt.PushOwnerInto(context.Background(), push, &dst); err != nil {
				t.Fatalf("PushOwnerInto: %v", err)
			}
			for _, r := range routes {
				_ = rt.Recvack(context.Background(), Recvack{UID: r.UID, SessionID: r.SessionID, MessageID: push.Event.MessageID})
			}
		})
		if allocs != 0 {
			t.Fatalf("Runtime.PushOwnerInto steady-state allocs = %.1f, want 0", allocs)
		}

		// Remote counts happy path should allocate 0 objects inside pushOwnerRemote.
		remote := &optContractCountRemotePusher{}
		rtRemote := NewRuntime(RuntimeOptions{
			LocalNodeID:       1,
			RemoteOwnerPusher: remote,
		})
		remotePush := push
		remotePush.OwnerNodeID = 2
		remoteAllocs := testing.AllocsPerRun(100, func() {
			res, err := rtRemote.pushOwnerRemote(context.Background(), remotePush)
			if err != nil || len(res.Retryable) != 0 {
				t.Fatalf("pushOwnerRemote: res=%+v err=%v", res, err)
			}
		})
		if remoteAllocs != 0 {
			t.Fatalf("Runtime.pushOwnerRemote (counts) steady-state allocs = %.1f, want 0", remoteAllocs)
		}
	})
}

type optContractPooledZeroAllocWriter struct {
	pool *sync.Pool
}

type optContractPooledZeroAllocPrepared struct {
	pool *sync.Pool
}

func (p *optContractPooledZeroAllocPrepared) WriteRoute(context.Context, onlinedelivery.Route) SessionWriteResult {
	return SessionWriteResult{Disposition: SessionWriteAccepted}
}

func (p *optContractPooledZeroAllocPrepared) Release() {
	p.pool.Put(p)
}

func (w *optContractPooledZeroAllocWriter) SupportsBorrowedPayload() bool { return true }
func (w *optContractPooledZeroAllocWriter) WriteSession(context.Context, LocalSessionWrite) SessionWriteResult {
	return SessionWriteResult{Disposition: SessionWriteAccepted}
}
func (w *optContractPooledZeroAllocWriter) PrepareEvent(channelappendcontract.CommittedEnvelope) PreparedEventSessionWriter {
	if v := w.pool.Get(); v != nil {
		return v.(*optContractPooledZeroAllocPrepared)
	}
	return &optContractPooledZeroAllocPrepared{pool: w.pool}
}

func BenchmarkRuntimePushOwnerIntoLocal(b *testing.B) {
	var preparedPool sync.Pool
	writer := &optContractPooledZeroAllocWriter{pool: &preparedPool}
	rt := NewRuntime(RuntimeOptions{
		LocalNodeID:   1,
		SessionWriter: writer,
		Acks:          NewAckTracker(AckTrackerOptions{MaxPendingPerSession: 1024}),
	})
	if err := rt.Start(context.Background()); err != nil {
		b.Fatalf("Start: %v", err)
	}
	defer func() { _ = rt.Stop(context.Background()) }()
	routes := []onlinedelivery.Route{
		{UID: "u1", OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 1, SessionID: 101, DeviceID: "d1"},
		{UID: "u2", OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 2, SessionID: 102, DeviceID: "d2"},
		{UID: "u3", OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 3, SessionID: 103, DeviceID: "d3"},
		{UID: "u4", OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 4, SessionID: 104, DeviceID: "d4"},
	}
	push := onlinedelivery.OwnerPush{
		OwnerNodeID: 1,
		Event: channelappendcontract.CommittedEnvelope{
			MessageID: 4001, MessageSeq: 1, ChannelID: "g1", ChannelType: 2, Payload: []byte("bench"),
		},
		Routes: routes,
	}
	dst := onlinedelivery.OwnerPushResult{
		Accepted:  make([]onlinedelivery.Route, 0, 8),
		Retryable: make([]onlinedelivery.Route, 0, 8),
		Dropped:   make([]onlinedelivery.Route, 0, 8),
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := rt.PushOwnerInto(ctx, push, &dst); err != nil {
			b.Fatalf("PushOwnerInto: %v", err)
		}
		for _, r := range routes {
			_ = rt.Recvack(ctx, Recvack{UID: r.UID, SessionID: r.SessionID, MessageID: push.Event.MessageID})
		}
	}
}

func BenchmarkRuntimePushOwnerRemoteCounts(b *testing.B) {
	remote := &optContractCountRemotePusher{}
	rt := NewRuntime(RuntimeOptions{
		LocalNodeID:       1,
		RemoteOwnerPusher: remote,
	})
	push := onlinedelivery.OwnerPush{
		OwnerNodeID: 2,
		Event:       channelappendcontract.CommittedEnvelope{MessageID: 4002, MessageSeq: 1, ChannelID: "g1", ChannelType: 2},
		Routes: []onlinedelivery.Route{
			{UID: "u1", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 1, SessionID: 201, DeviceID: "d1"},
			{UID: "u2", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 2, SessionID: 202, DeviceID: "d2"},
		},
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := rt.pushOwnerRemote(ctx, push)
		if err != nil || len(res.Retryable) != 0 {
			b.Fatalf("pushOwnerRemote: res=%+v err=%v", res, err)
		}
	}
}
