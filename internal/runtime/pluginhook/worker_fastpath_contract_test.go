package pluginhook

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/pluginevents"
	"github.com/stretchr/testify/require"
)

type probedPluginUsecase struct {
	hasPersistAfter atomic.Bool
	hasReceive      atomic.Bool

	mu             sync.Mutex
	persistEvents  []pluginevents.PersistAfterCommitted
	receiveEvents  []pluginevents.ReceiveOffline
	receiveBatches []pluginevents.ReceiveOfflineBatch
	persistDone    chan struct{}
	receiveDone    chan struct{}
}

func (u *probedPluginUsecase) HasPersistAfterCandidates() bool {
	return u.hasPersistAfter.Load()
}

func (u *probedPluginUsecase) HasReceiveCandidates() bool {
	return u.hasReceive.Load()
}

func (u *probedPluginUsecase) PersistAfterCommitted(_ context.Context, event pluginevents.PersistAfterCommitted) error {
	u.mu.Lock()
	u.persistEvents = append(u.persistEvents, event)
	u.mu.Unlock()
	if u.persistDone != nil {
		select {
		case u.persistDone <- struct{}{}:
		default:
		}
	}
	return nil
}

func (u *probedPluginUsecase) ReceiveOffline(_ context.Context, event pluginevents.ReceiveOffline) error {
	u.mu.Lock()
	u.receiveEvents = append(u.receiveEvents, event)
	u.mu.Unlock()
	if u.receiveDone != nil {
		select {
		case u.receiveDone <- struct{}{}:
		default:
		}
	}
	return nil
}

func (u *probedPluginUsecase) ReceiveOfflineBatchWithTimeout(_ context.Context, event pluginevents.ReceiveOfflineBatch, _ time.Duration) error {
	u.mu.Lock()
	u.receiveBatches = append(u.receiveBatches, event)
	u.mu.Unlock()
	if u.receiveDone != nil {
		select {
		case u.receiveDone <- struct{}{}:
		default:
		}
	}
	return nil
}

type atomicCountingObserver struct {
	persistAccepted atomic.Int64
	persistClosed   atomic.Int64
	persistInvokeOK atomic.Int64
	receiveAccepted atomic.Int64
	receiveClosed   atomic.Int64
	receiveInvokeOK atomic.Int64
}

func (o *atomicCountingObserver) ObservePersistAfterEnqueue(result string, _ time.Duration) {
	switch result {
	case enqueueResultAccepted:
		o.persistAccepted.Add(1)
	case enqueueResultClosed:
		o.persistClosed.Add(1)
	}
}

func (o *atomicCountingObserver) ObservePersistAfterInvoke(result string, _ time.Duration) {
	if result == invokeResultOK {
		o.persistInvokeOK.Add(1)
	}
}

func (o *atomicCountingObserver) ObserveReceiveEnqueue(result string, _ time.Duration) {
	switch result {
	case enqueueResultAccepted:
		o.receiveAccepted.Add(1)
	case enqueueResultClosed:
		o.receiveClosed.Add(1)
	}
}

func (o *atomicCountingObserver) ObserveReceiveInvoke(result string, _ time.Duration) {
	if result == invokeResultOK {
		o.receiveInvokeOK.Add(1)
	}
}

func TestWorkerNoCandidateFastPathRespectsStateAndHotReloadFlip(t *testing.T) {
	usecase := &probedPluginUsecase{
		persistDone: make(chan struct{}, 2),
		receiveDone: make(chan struct{}, 2),
	}
	obs := &atomicCountingObserver{}
	worker := NewWorker(Options{
		Usecase:        usecase,
		ReceiveUsecase: usecase,
		QueueSize:      4,
		Workers:        1,
		Timeout:        time.Second,
		Observer:       obs,
	})

	// Failure mode 1: before Start (closed), fast path MUST report closed and NEVER accepted/ok.
	worker.EnqueuePersistAfter(context.Background(), pluginevents.PersistAfterCommitted{
		MessageID: 1,
		Payload:   []byte("before-start"),
	})
	worker.EnqueueReceiveBatch(context.Background(), pluginevents.ReceiveOfflineBatch{
		MessageID: 2,
		UIDs:      []string{"u1"},
		Payload:   []byte("before-start"),
	})
	require.Equal(t, int64(1), obs.persistClosed.Load())
	require.Equal(t, int64(0), obs.persistAccepted.Load())
	require.Equal(t, int64(0), obs.persistInvokeOK.Load())
	require.Equal(t, int64(1), obs.receiveClosed.Load())
	require.Equal(t, int64(0), obs.receiveAccepted.Load())
	require.Equal(t, int64(0), obs.receiveInvokeOK.Load())

	require.NoError(t, worker.Start(context.Background()))
	defer worker.Stop(context.Background())

	// Failure mode 2: when open and no candidates exist, fast path skips clone/queue/invoke
	// with zero allocations while preserving accepted+ok metric counts.
	persistEvent := pluginevents.PersistAfterCommitted{
		MessageID:         10,
		Payload:           []byte("payload-bytes-for-fast-path"),
		MessageScopedUIDs: []string{"u1", "u2"},
	}
	receiveBatch := pluginevents.ReceiveOfflineBatch{
		MessageID:         11,
		UIDs:              []string{"u1", "u2", "u3"},
		Payload:           []byte("payload-bytes-for-fast-path"),
		MessageScopedUIDs: []string{"u1"},
	}

	allocsPersist := testing.AllocsPerRun(200, func() {
		worker.EnqueuePersistAfter(context.Background(), persistEvent)
	})
	require.Zero(t, allocsPersist, "PersistAfter no-candidate fast path must allocate 0")

	allocsReceive := testing.AllocsPerRun(200, func() {
		worker.EnqueueReceiveBatch(context.Background(), receiveBatch)
	})
	require.Zero(t, allocsReceive, "ReceiveBatch no-candidate fast path must allocate 0")

	require.Equal(t, int64(201), obs.persistAccepted.Load()) // 1 warmup + 200 measured
	require.Equal(t, int64(201), obs.persistInvokeOK.Load())
	require.Equal(t, int64(201), obs.receiveAccepted.Load())
	require.Equal(t, int64(201), obs.receiveInvokeOK.Load())

	usecase.mu.Lock()
	require.Empty(t, usecase.persistEvents)
	require.Empty(t, usecase.receiveBatches)
	usecase.mu.Unlock()

	// Failure mode 3: hot-reload flips candidates true -> must immediately clone & invoke asynchronously.
	usecase.hasPersistAfter.Store(true)
	usecase.hasReceive.Store(true)

	livePayload := []byte("hello-live")
	liveUIDs := []string{"u9"}
	worker.EnqueuePersistAfter(context.Background(), pluginevents.PersistAfterCommitted{
		MessageID: 20,
		Payload:   livePayload,
	})
	livePayload[0] = 'X'

	select {
	case <-usecase.persistDone:
	case <-time.After(time.Second):
		t.Fatal("PersistAfter was not invoked after candidate flip")
	}

	batchPayload := []byte("batch-live")
	worker.EnqueueReceiveBatch(context.Background(), pluginevents.ReceiveOfflineBatch{
		MessageID: 21,
		UIDs:      liveUIDs,
		Payload:   batchPayload,
	})
	liveUIDs[0] = "mutated"
	batchPayload[0] = 'Z'

	select {
	case <-usecase.receiveDone:
	case <-time.After(time.Second):
		t.Fatal("ReceiveBatch was not invoked after candidate flip")
	}

	usecase.mu.Lock()
	require.Len(t, usecase.persistEvents, 1)
	require.Equal(t, []byte("hello-live"), usecase.persistEvents[0].Payload)
	require.Len(t, usecase.receiveBatches, 1)
	require.Equal(t, []byte("batch-live"), usecase.receiveBatches[0].Payload)
	require.Equal(t, []string{"u9"}, usecase.receiveBatches[0].UIDs)
	usecase.mu.Unlock()

	// Failure mode 4: after Stop, fast path with no candidates MUST report closed again.
	usecase.hasPersistAfter.Store(false)
	usecase.hasReceive.Store(false)
	require.NoError(t, worker.Stop(context.Background()))

	worker.EnqueuePersistAfter(context.Background(), persistEvent)
	worker.EnqueueReceiveBatch(context.Background(), receiveBatch)
	require.Equal(t, int64(2), obs.persistClosed.Load())
	require.Equal(t, int64(2), obs.receiveClosed.Load())
}

func BenchmarkWorkerFastPathNoCandidates(b *testing.B) {
	usecase := &probedPluginUsecase{}
	obs := &atomicCountingObserver{}
	worker := NewWorker(Options{
		Usecase:        usecase,
		ReceiveUsecase: usecase,
		QueueSize:      1024,
		Workers:        1,
		Timeout:        time.Second,
		Observer:       obs,
	})
	if err := worker.Start(context.Background()); err != nil {
		b.Fatal(err)
	}
	defer worker.Stop(context.Background())

	persistEvent := pluginevents.PersistAfterCommitted{
		MessageID:         1,
		Payload:           make([]byte, 512),
		MessageScopedUIDs: []string{"u1", "u2"},
	}
	receiveBatch := pluginevents.ReceiveOfflineBatch{
		MessageID: 2,
		UIDs:      []string{"u1", "u2", "u3", "u4"},
		Payload:   make([]byte, 512),
	}

	b.Run("PersistAfter", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			worker.EnqueuePersistAfter(context.Background(), persistEvent)
		}
	})
	b.Run("ReceiveBatch", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			worker.EnqueueReceiveBatch(context.Background(), receiveBatch)
		}
	})
}
