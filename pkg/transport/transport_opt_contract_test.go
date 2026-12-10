package transport

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type staticTestDiscovery struct {
	addr string
}

func (d staticTestDiscovery) Resolve(NodeID) (string, error) { return d.addr, nil }

type countingTestObserver struct {
	clientRPCs atomic.Int64
}

func (o *countingTestObserver) ObserveTransport(ev Event) {
	if ev.Name == "client_rpc" {
		o.clientRPCs.Add(1)
	}
}

func TestTransportServerLockFreeDispatchResponderLifecycleAndClientStopRace(t *testing.T) {
	srv, err := NewServer(ServerConfig{NodeID: 1})
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	defer srv.Stop()

	// Service 1: normal echo (tests fast-table serviceID < 256).
	if err := srv.Handle(1, func(ctx context.Context, payload []byte) ([]byte, error) {
		return append([]byte("ok:"), payload...), nil
	}, ServiceOptions{Concurrency: 8, QueueSize: 64, MaxQueueBytes: 1 << 20}); err != nil {
		t.Fatalf("Handle(1) error = %v", err)
	}
	// Service 2: returns handler error.
	if err := srv.Handle(2, func(ctx context.Context, payload []byte) ([]byte, error) {
		return nil, errors.New("boom")
	}, ServiceOptions{Concurrency: 4, QueueSize: 32, MaxQueueBytes: 1 << 20}); err != nil {
		t.Fatalf("Handle(2) error = %v", err)
	}
	// Service 3: panics inside handler (responder & Finish must still run safely).
	if err := srv.Handle(3, func(ctx context.Context, payload []byte) ([]byte, error) {
		panic("handler panic")
	}, ServiceOptions{Concurrency: 4, QueueSize: 32, MaxQueueBytes: 1 << 20}); err != nil {
		t.Fatalf("Handle(3) error = %v", err)
	}
	// Service 300: outside fast 256 table, tests map fallback parity.
	if err := srv.Handle(300, func(ctx context.Context, payload []byte) ([]byte, error) {
		return append([]byte("hi300:"), payload...), nil
	}, ServiceOptions{Concurrency: 4, QueueSize: 32, MaxQueueBytes: 1 << 20}); err != nil {
		t.Fatalf("Handle(300) error = %v", err)
	}
	// Service 4: inspects ctx.Done() and ctx.Err() on cancel-running handler.
	entered := make(chan struct{}, 1)
	canceled := make(chan error, 1)
	if err := srv.Handle(4, func(ctx context.Context, payload []byte) ([]byte, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-ctx.Done()
		canceled <- ctx.Err()
		return nil, ctx.Err()
	}, ServiceOptions{Concurrency: 4, QueueSize: 32, MaxQueueBytes: 1 << 20, CancelRunning: true}); err != nil {
		t.Fatalf("Handle(4) error = %v", err)
	}

	if err := srv.ListenAndServe("127.0.0.1:0"); err != nil {
		t.Fatalf("ListenAndServe() error = %v", err)
	}

	obs := &countingTestObserver{}
	client, err := NewClient(ClientConfig{
		NodeID:         2,
		Discovery:      staticTestDiscovery{addr: srv.Addr()},
		PoolSize:       4,
		RequestBudgets: true,
		Observer:       obs,
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	ctx := context.Background()
	// Verify fast-table (<256), fallback (>=256), missing service, error, and panic paths.
	got, err := client.Call(ctx, 1, 0, PriorityRPC, 1, []byte("ping"))
	if err != nil || !bytes.Equal(got, []byte("ok:ping")) {
		t.Fatalf("Call(1) = (%q, %v), want (ok:ping, nil)", got, err)
	}
	got300, err := client.Call(ctx, 1, 0, PriorityRPC, 300, []byte("x"))
	if err != nil || !bytes.Equal(got300, []byte("hi300:x")) {
		t.Fatalf("Call(300) = (%q, %v), want (hi300:x, nil)", got300, err)
	}
	if _, err := client.Call(ctx, 1, 0, PriorityRPC, 2, []byte("err")); err == nil {
		t.Fatal("Call(2) error = nil, want remote error")
	}
	if _, err := client.Call(ctx, 1, 0, PriorityRPC, 3, []byte("panic")); err == nil {
		t.Fatal("Call(3) error = nil, want panic error")
	}
	if _, err := client.Call(ctx, 1, 0, PriorityRPC, 99, []byte("missing")); err == nil {
		t.Fatal("Call(99) error = nil, want service not found")
	}

	// Verify caller cancellation propagates to handler's lazy ctx.Done().
	cancelCtx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, callErr := client.Call(cancelCtx, 1, 0, PriorityRPC, 4, []byte("wait"))
		errCh <- callErr
	}()
	<-entered
	cancel()
	if callErr := <-errCh; callErr == nil {
		t.Fatal("canceled Call(4) returned nil")
	}
	select {
	case hErr := <-canceled:
		if !errors.Is(hErr, context.Canceled) {
			t.Fatalf("handler ctx.Err() = %v, want context.Canceled", hErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not observe cancellation on lazy Done()")
	}

	// Verify concurrent Client.Call racing with StopContext is completely race-free.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				callCtx, stopCall := context.WithTimeout(context.Background(), time.Second)
				_, _ = client.Call(callCtx, 1, uint64(id), PriorityRPC, 1, []byte("race"))
				stopCall()
			}
		}(g)
	}
	time.Sleep(5 * time.Millisecond)
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	if err := client.StopContext(stopCtx); err != nil {
		t.Fatalf("StopContext() error = %v", err)
	}
	wg.Wait()
	if obs.clientRPCs.Load() == 0 {
		t.Fatal("expected client_rpc observer events")
	}
}
