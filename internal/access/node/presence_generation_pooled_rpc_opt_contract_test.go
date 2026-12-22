package node

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

type ownedBufferGenerationLoopback struct {
	adapter          *Adapter
	ownedBufferCalls atomic.Int64
	plainCalls       atomic.Int64
	respReleased     atomic.Int64
}

func (n *ownedBufferGenerationLoopback) CallRPC(ctx context.Context, _ uint64, service uint8, body []byte) ([]byte, error) {
	n.plainCalls.Add(1)
	if service == PresenceOwnerRPCServiceID {
		return n.adapter.HandlePresenceOwnerRPC(ctx, body)
	}
	return n.adapter.HandlePresenceAuthorityRPC(ctx, body)
}

func (n *ownedBufferGenerationLoopback) CallRPCOwnedBuffer(ctx context.Context, _ uint64, service uint8, req transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	n.ownedBufferCalls.Add(1)
	defer req.Release()
	var (
		resp []byte
		err  error
	)
	if service == PresenceOwnerRPCServiceID {
		resp, err = n.adapter.HandlePresenceOwnerRPC(ctx, req.Bytes())
	} else {
		resp, err = n.adapter.HandlePresenceAuthorityRPC(ctx, req.Bytes())
	}
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	return transport.NewOwnedBuffer(resp, func([]byte) {
		n.respReleased.Add(1)
	}), nil
}

// TestPresenceGenerationPooledRequestBufferOptContract defines all failure
// modes for pooling generation RPC request buffers via appendGenerationRequest
// and ownedBufferRPCNode.CallRPCOwnedBuffer before implementation:
//  1. appendGenerationRequest matches encodeGenerationRequest byte-for-byte.
//  2. Client.TouchPresenceGeneration uses CallRPCOwnedBuffer (0 plain CallRPC
//     calls) and releases the returned response OwnedBuffer on every call.
//  3. Plain CallRPC-only nodes continue working identically via fallback.
func TestPresenceGenerationPooledRequestBufferOptContract(t *testing.T) {
	claim := wireGeneration()
	route := wireRoute()
	req := generationRequest{
		Op:     generationTouch,
		Claim:  claim,
		Routes: []presence.Route{route},
	}

	wantWire, err := encodeGenerationRequest(req)
	if err != nil {
		t.Fatalf("encodeGenerationRequest: %v", err)
	}
	gotWire, err := appendGenerationRequest(make([]byte, 0, len(wantWire)), req)
	if err != nil {
		t.Fatalf("appendGenerationRequest: %v", err)
	}
	if !bytes.Equal(gotWire, wantWire) {
		t.Fatalf("appendGenerationRequest mismatch: len=%d want len=%d", len(gotWire), len(wantWire))
	}

	port := &generationAuthorityFixture{claim: claim}
	ownedNet := &ownedBufferGenerationLoopback{adapter: New(Options{GenerationAuthority: port})}
	client := NewClient(ownedNet)
	if err := client.TouchPresenceGeneration(context.Background(), claim, []presence.Route{route}); err != nil {
		t.Fatalf("TouchPresenceGeneration (ownedBuffer): %v", err)
	}
	if ownedNet.ownedBufferCalls.Load() != 1 || ownedNet.plainCalls.Load() != 0 {
		t.Fatalf("calls: ownedBuffer=%d plain=%d, want 1 and 0", ownedNet.ownedBufferCalls.Load(), ownedNet.plainCalls.Load())
	}
	if ownedNet.respReleased.Load() != 1 {
		t.Fatalf("response OwnedBuffer releases = %d, want 1", ownedNet.respReleased.Load())
	}

	// Plain CallRPC-only node fallback still works identically.
	plainNet := &generationLoopback{adapter: New(Options{GenerationAuthority: port})}
	plainClient := NewClient(plainNet)
	if err := plainClient.TouchPresenceGeneration(context.Background(), claim, []presence.Route{route}); err != nil {
		t.Fatalf("TouchPresenceGeneration (plain fallback): %v", err)
	}
	if plainNet.calls != 1 {
		t.Fatalf("plain calls = %d, want 1", plainNet.calls)
	}
}
