package rpctrace

import (
	"context"
	"strings"
	"sync"
)

// TerminalTraceState distinguishes missing terminal evidence from a wire join.
type TerminalTraceState uint8

const (
	TerminalTraceUnknown TerminalTraceState = iota
	TerminalTraceBound
	TerminalTraceUnbound
	TerminalTraceRecorderDisabled
	TerminalTraceRecorderExhausted
)

// TerminalIdentity retains only one completed client RPC's bounded identity.
type TerminalIdentity struct {
	// State preserves why a join is missing without retaining arbitrary error text.
	State TerminalTraceState
	// TraceID is one bounded recorder-generated identity, never caller payload.
	TraceID string
	// Unbound is true only for a known local-only identity, never missing evidence.
	Unbound bool
}

// String is a closed diagnostic value; missing observations never mean bound.
func (s TerminalTraceState) String() string {
	switch s {
	case TerminalTraceBound:
		return "bound"
	case TerminalTraceUnbound:
		return "unbound"
	case TerminalTraceRecorderDisabled:
		return "recorder_disabled"
	case TerminalTraceRecorderExhausted:
		return "recorder_exhausted"
	default:
		return "unknown"
	}
}

// Valid rejects identities that cannot be emitted by the bounded recorder.
func (i TerminalIdentity) Valid() bool {
	switch i.State {
	case TerminalTraceUnknown, TerminalTraceRecorderDisabled, TerminalTraceRecorderExhausted:
		return i.TraceID == "" && !i.Unbound
	case TerminalTraceBound, TerminalTraceUnbound:
		if i.Unbound != (i.State == TerminalTraceUnbound) {
			return false
		}
		id := i.TraceID
		if i.Unbound {
			if !strings.HasPrefix(id, "local/") {
				return false
			}
			id = strings.TrimPrefix(id, "local/")
		}
		token, request, found := strings.Cut(id, "/")
		return found && len(token) == 32 && len(request) > 0 && len(request) <= 16 && terminalHex(token) && terminalHex(request)
	default:
		return false
	}
}

func terminalHex(s string) bool {
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// TerminalCapture is one exact Call's observation, never a sample registry.
// It is single-use: the first terminal publication wins, including missing evidence.
type TerminalCapture struct {
	// passive observes existing sampling without requesting an additional sample.
	passive bool
	// active preserves one pre-existing explicit request; never a context or chain.
	active   *TerminalCapture
	mu       sync.Mutex
	identity TerminalIdentity
}

// RequestsSample preserves explicit active capture without promoting passive observers.
func (c *TerminalCapture) RequestsSample() bool {
	return c != nil && (!c.passive || c.active != nil)
}

type terminalCaptureKey struct{}

type terminalCaptureContext struct {
	notifyForwardingContext
	capture TerminalCapture
}

func (c *terminalCaptureContext) Value(key any) any {
	if key == (terminalCaptureKey{}) {
		return &c.capture
	}
	return c.Context.Value(key)
}

// WithTerminalCapture requests fixed terminal metadata without creating a recorder.
func WithTerminalCapture(ctx context.Context) (context.Context, *TerminalCapture) {
	if ctx == nil {
		ctx = context.Background()
	}
	wrapped := &terminalCaptureContext{
		notifyForwardingContext: notifyForwardingContext{Context: ctx},
	}
	return wrapped, &wrapped.capture
}

var terminalCaptureContextPool = sync.Pool{
	New: func() any {
		return new(terminalCaptureContext)
	},
}

// TerminalCaptureScope owns a pooled terminalCaptureContext for one synchronous
// client RPC call. Callers MUST invoke Release only after the call completes
// cleanly and no concurrent goroutine can still access the context or capture.
type TerminalCaptureScope struct {
	ctx *terminalCaptureContext
}

// AcquireTerminalCapture borrows a pooled terminalCaptureContext without heap
// allocations in steady state. Callers MUST call Release only on clean
// synchronous completion when no background goroutine retains ctx or capture.
func AcquireTerminalCapture(ctx context.Context) (context.Context, *TerminalCapture, TerminalCaptureScope) {
	if ctx == nil {
		ctx = context.Background()
	}
	wrapped := terminalCaptureContextPool.Get().(*terminalCaptureContext)
	wrapped.Context = ctx
	wrapped.capture.passive = false
	wrapped.capture.active = nil
	wrapped.capture.identity = TerminalIdentity{}
	return wrapped, &wrapped.capture, TerminalCaptureScope{ctx: wrapped}
}

// Release clears and returns the borrowed terminalCaptureContext to the pool.
func (s TerminalCaptureScope) Release() {
	if s.ctx == nil {
		return
	}
	s.ctx.Context = nil
	s.ctx.capture.passive = false
	s.ctx.capture.active = nil
	s.ctx.capture.identity = TerminalIdentity{}
	terminalCaptureContextPool.Put(s.ctx)
}

// WithPassiveTerminalCapture observes only the existing RPC sampling decision.
// A recorder is never constructed or forced; an unsampled call stays unknown.
// It preserves any explicit active request, while retaining a fresh exact-call
// result of its own. Nested passive wrappers flatten to that one active observer.
func WithPassiveTerminalCapture(ctx context.Context) (context.Context, *TerminalCapture) {
	if ctx == nil {
		ctx = context.Background()
	}
	active := TerminalCaptureFrom(ctx)
	if active != nil && active.passive {
		active = active.active
	}
	wrapped := &terminalCaptureContext{
		notifyForwardingContext: notifyForwardingContext{Context: ctx},
		capture:                 TerminalCapture{passive: true, active: active},
	}
	return wrapped, &wrapped.capture
}

// TerminalCaptureFrom returns the exact caller-owned terminal observation.
func TerminalCaptureFrom(ctx context.Context) *TerminalCapture {
	if ctx == nil {
		return nil
	}
	if wrapped, ok := ctx.(*terminalCaptureContext); ok {
		return &wrapped.capture
	}
	c, _ := ctx.Value(terminalCaptureKey{}).(*TerminalCapture)
	return c
}

// Snapshot returns a detached fixed-value observation. A zero value is unknown.
func (c *TerminalCapture) Snapshot() TerminalIdentity {
	if c == nil {
		return TerminalIdentity{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.identity
}

// IdentityFor validates the endpoint and service before exposing fixed identity.
// A finished trace retains its identity; it never retains or revives live work.
func (t *Trace) IdentityFor(side Side, serviceID uint16) TerminalIdentity {
	if t == nil {
		return TerminalIdentity{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.side != side || t.serviceID != serviceID {
		return TerminalIdentity{}
	}
	state := TerminalTraceBound
	if t.unbound {
		state = TerminalTraceUnbound
	}
	identity := TerminalIdentity{State: state, TraceID: t.id, Unbound: t.unbound}
	if !identity.Valid() {
		return TerminalIdentity{}
	}
	return identity
}

// RecorderDisabled records explicit missing evidence without enabling tracing.
func (c *TerminalCapture) RecorderDisabled() {
	c.record(TerminalIdentity{State: TerminalTraceRecorderDisabled})
}

func (c *TerminalCapture) record(identity TerminalIdentity) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.identity.State == TerminalTraceUnknown {
		c.identity = identity
	}
	c.mu.Unlock()
	// The companion is immutable and non-passive; publication never recurses
	// through wrapper chains or holds two capture locks at once.
	if c.active != nil {
		c.active.record(identity)
	}
}
