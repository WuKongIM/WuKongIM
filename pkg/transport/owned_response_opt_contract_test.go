package transport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// TestTransportLargeAndBoundaryRPCResponseContracts verifies byte-exact
// round-trip across empty, slab-boundary, large, and oversized responses,
// error propagation, cancellation/late-response cleanup, and concurrent reuse.
func TestTransportLargeAndBoundaryRPCResponseContracts(t *testing.T) {
	srv, err := NewServer(ServerConfig{NodeID: 1})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Stop()

	sizes := []int{0, 1, 127, 511, 512, 4095, 4096, 65535, 65536, 131071, 131072, 262144, 524288, 1048575, 1048576, 1200000}
	payloads := make(map[int][]byte, len(sizes))
	for _, sz := range sizes {
		buf := make([]byte, sz)
		for i := range buf {
			buf[i] = byte((i*31 + sz) & 0xff)
		}
		payloads[sz] = buf
	}

	if err := srv.Handle(10, func(ctx context.Context, req []byte) ([]byte, error) {
		var idx int
		if _, scanErr := fmt.Sscanf(string(req), "%d", &idx); scanErr != nil || idx < 0 || idx >= len(sizes) {
			return nil, errors.New("bad size index")
		}
		return payloads[sizes[idx]], nil
	}, ServiceOptions{Concurrency: 16, QueueSize: 128, MaxQueueBytes: 32 << 20}); err != nil {
		t.Fatalf("Handle(10): %v", err)
	}

	releaseSlow := make(chan struct{})
	slowEntered := make(chan struct{}, 1)
	if err := srv.Handle(11, func(ctx context.Context, req []byte) ([]byte, error) {
		select {
		case slowEntered <- struct{}{}:
		default:
		}
		<-releaseSlow
		return payloads[262144], nil
	}, ServiceOptions{Concurrency: 4, QueueSize: 32, MaxQueueBytes: 8 << 20}); err != nil {
		t.Fatalf("Handle(11): %v", err)
	}

	if err := srv.Handle(12, func(ctx context.Context, req []byte) ([]byte, error) {
		switch string(req) {
		case "busy":
			return nil, ErrBusy
		case "timeout":
			return nil, ErrTimeout
		case "canceled":
			return nil, ErrCanceled
		default:
			return nil, errors.New("generic-err")
		}
	}, ServiceOptions{Concurrency: 4, QueueSize: 32, MaxQueueBytes: 1 << 20}); err != nil {
		t.Fatalf("Handle(12): %v", err)
	}

	if err := srv.ListenAndServe("127.0.0.1:0"); err != nil {
		t.Fatalf("ListenAndServe: %v", err)
	}

	client, err := NewClient(ClientConfig{
		NodeID:         2,
		Discovery:      staticTestDiscovery{addr: srv.Addr()},
		PoolSize:       2,
		RequestBudgets: true,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Stop()

	ctx := context.Background()
	for i, sz := range sizes {
		got, callErr := client.Call(ctx, 1, 0, PriorityRPC, 10, []byte(fmt.Sprintf("%d", i)))
		if callErr != nil {
			t.Fatalf("Call(size=%d): %v", sz, callErr)
		}
		if !bytes.Equal(got, payloads[sz]) {
			t.Fatalf("Call(size=%d): len=%d mismatch", sz, len(got))
		}
	}

	// Error status preservation.
	for _, kind := range []string{"busy", "timeout", "canceled", "generic"} {
		_, callErr := client.Call(ctx, 1, 0, PriorityRPC, 12, []byte(kind))
		if callErr == nil {
			t.Fatalf("Call(err=%s) = nil, want error", kind)
		}
	}

	// Caller timeout before late 256 KiB response must not leak or corrupt subsequent calls.
	shortCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	_, slowErr := client.Call(shortCtx, 1, 0, PriorityRPC, 11, []byte("slow"))
	if slowErr == nil {
		t.Fatal("expected timeout on slow RPC")
	}
	<-slowEntered
	close(releaseSlow)
	// Give late response a moment to arrive and be discarded cleanly.
	time.Sleep(25 * time.Millisecond)

	// Concurrent mixed-size stress on shared connections.
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for iter := 0; iter < 20; iter++ {
				idx := (id*7 + iter) % len(sizes)
				sz := sizes[idx]
				got, callErr := client.Call(ctx, 1, uint64(id%2), PriorityRPC, 10, []byte(fmt.Sprintf("%d", idx)))
				if callErr != nil {
					errCh <- fmt.Errorf("size=%d: %w", sz, callErr)
					return
				}
				if !bytes.Equal(got, payloads[sz]) {
					errCh <- fmt.Errorf("size=%d mismatch len=%d", sz, len(got))
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}
}

func BenchmarkTransportLargeRPCResponse200KiB(b *testing.B) {
	srv, err := NewServer(ServerConfig{NodeID: 1})
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Stop()

	body := bytes.Repeat([]byte("a"), 200<<10)
	if err := srv.Handle(1, func(ctx context.Context, req []byte) ([]byte, error) {
		out := make([]byte, len(body))
		copy(out, body)
		return out, nil
	}, ServiceOptions{Concurrency: 8, QueueSize: 64, MaxQueueBytes: 16 << 20}); err != nil {
		b.Fatal(err)
	}
	if err := srv.ListenAndServe("127.0.0.1:0"); err != nil {
		b.Fatal(err)
	}
	client, err := NewClient(ClientConfig{
		NodeID:         2,
		Discovery:      staticTestDiscovery{addr: srv.Addr()},
		PoolSize:       2,
		RequestBudgets: true,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer client.Stop()

	ctx := context.Background()
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := client.CallOwned(ctx, 1, 0, PriorityRPC, 1, NewOwnedBuffer([]byte("req"), nil))
		if err != nil || len(got) != len(body) {
			b.Fatalf("CallOwned: len=%d err=%v", len(got), err)
		}
	}
}

func TestTransportHandleOwnedAndCallOwnedResponseContracts(t *testing.T) {
	srv, err := NewServer(ServerConfig{NodeID: 1})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Stop()

	sizes := []int{0, 1, 511, 512, 65536, 200 << 10, 1048576, 1200000}
	payloads := make(map[int][]byte, len(sizes))
	for _, sz := range sizes {
		buf := make([]byte, sz)
		for i := range buf {
			buf[i] = byte((i*17 + sz) & 0xff)
		}
		payloads[sz] = buf
	}

	if err := srv.HandleOwned(20, func(ctx context.Context, req []byte) (EncodedRPCResponse, []byte, error) {
		switch string(req) {
		case "err":
			return EncodedRPCResponse{}, nil, ErrBusy
		case "overflow":
			// Borrow too-small slab so TryFinalize fails and falls back cleanly.
			rb, dst := AcquireRPCResponseBuffer(4)
			dst = append(dst, []byte("exceeds-four-bytes")...)
			if enc, ok := rb.TryFinalize(dst); ok {
				return enc, nil, nil
			}
			return EncodedRPCResponse{}, dst, nil
		}
		var idx int
		if _, scanErr := fmt.Sscanf(string(req), "%d", &idx); scanErr != nil || idx < 0 || idx >= len(sizes) {
			return EncodedRPCResponse{}, nil, errors.New("bad index")
		}
		want := payloads[sizes[idx]]
		rb, dst := AcquireRPCResponseBuffer(len(want))
		dst = append(dst, want...)
		if enc, ok := rb.TryFinalize(dst); ok {
			return enc, nil, nil
		}
		return EncodedRPCResponse{}, dst, nil
	}, ServiceOptions{Concurrency: 16, QueueSize: 128, MaxQueueBytes: 32 << 20}); err != nil {
		t.Fatalf("HandleOwned(20): %v", err)
	}

	releaseSlow := make(chan struct{})
	slowEntered := make(chan struct{}, 1)
	if err := srv.HandleOwned(21, func(ctx context.Context, req []byte) (EncodedRPCResponse, []byte, error) {
		select {
		case slowEntered <- struct{}{}:
		default:
		}
		<-releaseSlow
		want := payloads[200<<10]
		rb, dst := AcquireRPCResponseBuffer(len(want))
		dst = append(dst, want...)
		enc, _ := rb.TryFinalize(dst)
		return enc, nil, nil
	}, ServiceOptions{Concurrency: 4, QueueSize: 32, MaxQueueBytes: 8 << 20}); err != nil {
		t.Fatalf("HandleOwned(21): %v", err)
	}

	if err := srv.ListenAndServe("127.0.0.1:0"); err != nil {
		t.Fatalf("ListenAndServe: %v", err)
	}
	client, err := NewClient(ClientConfig{
		NodeID:         2,
		Discovery:      staticTestDiscovery{addr: srv.Addr()},
		PoolSize:       2,
		RequestBudgets: true,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Stop()

	ctx := context.Background()
	for i, sz := range sizes {
		resp, callErr := client.CallOwnedResponse(ctx, 1, 0, PriorityRPC, 20, NewOwnedBuffer([]byte(fmt.Sprintf("%d", i)), nil))
		if callErr != nil {
			t.Fatalf("CallOwnedResponse(size=%d): %v", sz, callErr)
		}
		if !bytes.Equal(resp.Bytes(), payloads[sz]) {
			resp.Release()
			t.Fatalf("CallOwnedResponse(size=%d): len=%d mismatch", sz, resp.Len())
		}
		resp.Release()
		resp.Release() // idempotent double release
	}

	// Overflow fallback path.
	over, err := client.CallOwnedResponse(ctx, 1, 0, PriorityRPC, 20, NewOwnedBuffer([]byte("overflow"), nil))
	if err != nil || string(over.Bytes()) != "exceeds-four-bytes" {
		over.Release()
		t.Fatalf("overflow = (%q, %v)", over.Bytes(), err)
	}
	over.Release()

	// Remote error path.
	if resp, err := client.CallOwnedResponse(ctx, 1, 0, PriorityRPC, 20, NewOwnedBuffer([]byte("err"), nil)); err == nil {
		resp.Release()
		t.Fatal("expected error")
	}

	// Timeout before late response releases pooled slab cleanly.
	shortCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if resp, err := client.CallOwnedResponse(shortCtx, 1, 0, PriorityRPC, 21, NewOwnedBuffer([]byte("slow"), nil)); err == nil {
		resp.Release()
		t.Fatal("expected timeout")
	}
	<-slowEntered
	close(releaseSlow)
	time.Sleep(25 * time.Millisecond)

	// Concurrent CallOwnedResponse stress under -race.
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for iter := 0; iter < 20; iter++ {
				idx := (id*5 + iter) % len(sizes)
				sz := sizes[idx]
				resp, callErr := client.CallOwnedResponse(ctx, 1, uint64(id%2), PriorityRPC, 20, NewOwnedBuffer([]byte(fmt.Sprintf("%d", idx)), nil))
				if callErr != nil {
					errCh <- callErr
					return
				}
				ok := bytes.Equal(resp.Bytes(), payloads[sz])
				resp.Release()
				if !ok {
					errCh <- fmt.Errorf("size=%d mismatch", sz)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}
}

func BenchmarkTransportLargeRPCResponse200KiBOwned(b *testing.B) {
	srv, err := NewServer(ServerConfig{NodeID: 1})
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Stop()

	body := bytes.Repeat([]byte("a"), 200<<10)
	if err := srv.HandleOwned(1, func(ctx context.Context, req []byte) (EncodedRPCResponse, []byte, error) {
		rb, dst := AcquireRPCResponseBuffer(len(body))
		dst = append(dst, body...)
		enc, _ := rb.TryFinalize(dst)
		return enc, nil, nil
	}, ServiceOptions{Concurrency: 8, QueueSize: 64, MaxQueueBytes: 16 << 20}); err != nil {
		b.Fatal(err)
	}
	if err := srv.ListenAndServe("127.0.0.1:0"); err != nil {
		b.Fatal(err)
	}
	client, err := NewClient(ClientConfig{
		NodeID:         2,
		Discovery:      staticTestDiscovery{addr: srv.Addr()},
		PoolSize:       2,
		RequestBudgets: true,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer client.Stop()

	ctx := context.Background()
	reqBytes := []byte("req")
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := client.CallOwnedResponse(ctx, 1, 0, PriorityRPC, 1, NewOwnedBuffer(reqBytes, nil))
		if err != nil || got.Len() != len(body) {
			b.Fatalf("CallOwnedResponse: len=%d err=%v", got.Len(), err)
		}
		got.Release()
	}
}
