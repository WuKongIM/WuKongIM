package sendtrace

import (
	"context"
	"strconv"
	"strings"
	"sync"

	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
)

// RPCReference is observation-only ownership, never a routing or durability proof.
// Multiple original SENDs may reference one physical RPC without selecting one
// of them as that shared request's parent. Empty/missing references are unknown.
type RPCReference struct {
	State   string `json:"state"`
	TraceID string `json:"trace_id"`
}

// Valid accepts only recorder identities and closed explicit missing states.
func (r RPCReference) Valid() bool {
	switch r.State {
	case "bound", "unbound":
		id := r.TraceID
		if r.State == "unbound" {
			if !strings.HasPrefix(id, "local/") {
				return false
			}
			id = strings.TrimPrefix(id, "local/")
		}
		token, request, found := strings.Cut(id, "/")
		if !found || len(token) != 32 || len(request) < 1 || len(request) > 16 {
			return false
		}
		for _, part := range []string{token, request} {
			for _, c := range part {
				if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
					return false
				}
			}
		}
		value, err := strconv.ParseUint(request, 16, 64)
		return err == nil && value != 0
	case "recorder_disabled", "recorder_exhausted", "local_untraced", "remote_untraced":
		return r.TraceID == ""
	default:
		return false
	}
}

// CloneValid detaches a valid reference; malformed evidence remains absent.
func (r *RPCReference) CloneValid() *RPCReference {
	if r == nil || !r.Valid() {
		return nil
	}
	copy := *r
	return &copy
}

// RPCReferenceValueForTerminal preserves one exact Call's authoritative
// terminal state by value without heap allocation.
func RPCReferenceValueForTerminal(identity rpctrace.TerminalIdentity) (RPCReference, bool) {
	if !identity.Valid() {
		return RPCReference{}, false
	}
	ref := RPCReference{State: identity.State.String(), TraceID: identity.TraceID}
	if !ref.Valid() {
		return RPCReference{}, false
	}
	return ref, true
}

// RPCReferenceForTerminal preserves one exact Call's authoritative terminal state.
func RPCReferenceForTerminal(identity rpctrace.TerminalIdentity) *RPCReference {
	ref, ok := RPCReferenceValueForTerminal(identity)
	if !ok {
		return nil
	}
	return &ref
}

type appendRPCReferenceKey struct{}

type appendRPCReferenceContext struct {
	notifyForwardingContext
	ref RPCReference
}

func (c *appendRPCReferenceContext) Value(key any) any {
	if key == (appendRPCReferenceKey{}) {
		return c.ref
	}
	return c.Context.Value(key)
}

// WithAppendRPCReference declares a trusted local/remote entry without changing
// its cancellation or deadline. Futures extract only the detached fixed value.
func WithAppendRPCReference(ctx context.Context, ref RPCReference) context.Context {
	if !ref.Valid() {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return &appendRPCReferenceContext{
		notifyForwardingContext: notifyForwardingContext{Context: ctx},
		ref:                     ref,
	}
}

var appendRPCReferenceContextPool = sync.Pool{
	New: func() any {
		return new(appendRPCReferenceContext)
	},
}

// AppendRPCReferenceScope owns a pooled appendRPCReferenceContext for one
// synchronous call whose consumers do not retain the wrapped context past
// Release.
type AppendRPCReferenceScope struct {
	ctx *appendRPCReferenceContext
}

// AcquireAppendRPCReference attaches ref to ctx using a pooled context wrapper
// to avoid per-call heap allocations on hot synchronous append paths. Callers
// MUST call Release only after every consumer of the returned context finishes.
func AcquireAppendRPCReference(ctx context.Context, ref RPCReference) (context.Context, AppendRPCReferenceScope) {
	if !ref.Valid() {
		return ctx, AppendRPCReferenceScope{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	wrapped := appendRPCReferenceContextPool.Get().(*appendRPCReferenceContext)
	wrapped.Context = ctx
	wrapped.ref = ref
	return wrapped, AppendRPCReferenceScope{ctx: wrapped}
}

// Release clears and returns the borrowed context wrapper to the pool.
func (s AppendRPCReferenceScope) Release() {
	if s.ctx == nil {
		return
	}
	s.ctx.Context = nil
	s.ctx.ref = RPCReference{}
	appendRPCReferenceContextPool.Put(s.ctx)
}

// AppendRPCReferenceFrom reads an explicit entry declaration; nil is unknown.
func AppendRPCReferenceFrom(ctx context.Context) *RPCReference {
	ref, ok := AppendRPCReferenceValueFrom(ctx)
	if !ok {
		return nil
	}
	return ref.CloneValid()
}

// AppendRPCReferenceValueFrom reads an explicit valid entry declaration by
// value without allocating a heap copy.
func AppendRPCReferenceValueFrom(ctx context.Context) (RPCReference, bool) {
	if ctx == nil {
		return RPCReference{}, false
	}
	if wrapped, ok := ctx.(*appendRPCReferenceContext); ok {
		if !wrapped.ref.Valid() {
			return RPCReference{}, false
		}
		return wrapped.ref, true
	}
	ref, ok := ctx.Value(appendRPCReferenceKey{}).(RPCReference)
	if !ok || !ref.Valid() {
		return RPCReference{}, false
	}
	return ref, true
}
