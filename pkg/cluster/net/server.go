package clusternet

import (
	"context"

	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

// Handler handles one typed cluster RPC payload.
type Handler interface {
	// HandleRPC handles payload and returns a response payload.
	HandleRPC(context.Context, []byte) ([]byte, error)
}

// OwnedResponseHandler optionally encodes an OK response directly into a pooled
// transport slab to eliminate the server-side encode allocation and copy.
type OwnedResponseHandler interface {
	Handler
	HandleOwnedRPC(context.Context, []byte) (transport.EncodedRPCResponse, []byte, error)
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(context.Context, []byte) ([]byte, error)

// HandleRPC calls f(ctx, payload).
func (f HandlerFunc) HandleRPC(ctx context.Context, payload []byte) ([]byte, error) {
	return f(ctx, payload)
}

// OwnedHandler adapts a pair of fallback and pooled-response functions to OwnedResponseHandler.
type OwnedHandler struct {
	Fallback func(context.Context, []byte) ([]byte, error)
	Owned    func(context.Context, []byte) (transport.EncodedRPCResponse, []byte, error)
}

// HandleRPC invokes the fallback handler for in-memory or non-transport callers.
func (h OwnedHandler) HandleRPC(ctx context.Context, payload []byte) ([]byte, error) {
	return h.Fallback(ctx, payload)
}

// HandleOwnedRPC invokes the pooled-response handler on TCP transport servers.
func (h OwnedHandler) HandleOwnedRPC(ctx context.Context, payload []byte) (transport.EncodedRPCResponse, []byte, error) {
	return h.Owned(ctx, payload)
}
