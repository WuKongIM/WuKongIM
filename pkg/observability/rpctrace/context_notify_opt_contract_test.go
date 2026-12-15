package rpctrace

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type spyRPCNotifyContext struct {
	context.Context
	localInstalls  atomic.Int32
	localDetaches  atomic.Int32
	tokenInstalls  atomic.Int32
	tokenDetaches  atomic.Int32
	cancelInstalls atomic.Int32
	cancelDetaches atomic.Int32
	lastToken      atomic.Uint64
}

func (s *spyRPCNotifyContext) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	s.localInstalls.Add(1)
	return s.Context.Done(), true, false
}

func (s *spyRPCNotifyContext) DetachLocalTimerNotify() {
	s.localDetaches.Add(1)
}

func (s *spyRPCNotifyContext) InstallLocalTimerNotifyToken(notify func()) (<-chan struct{}, uint64, bool, bool) {
	s.tokenInstalls.Add(1)
	tok := uint64(s.tokenInstalls.Load())
	return s.Context.Done(), tok, true, false
}

func (s *spyRPCNotifyContext) DetachLocalTimerNotifyToken(token uint64) {
	s.tokenDetaches.Add(1)
	s.lastToken.Store(token)
}

func (s *spyRPCNotifyContext) InstallCancelNotify(notify func()) (bool, bool) {
	s.cancelInstalls.Add(1)
	return true, false
}

func (s *spyRPCNotifyContext) DetachCancelNotify() {
	s.cancelDetaches.Add(1)
}

type rpcLocalTimerNotifyIface interface {
	InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool)
	DetachLocalTimerNotify()
}

type rpcLocalTimerTokenNotifyIface interface {
	InstallLocalTimerNotifyToken(notify func()) (<-chan struct{}, uint64, bool, bool)
	DetachLocalTimerNotifyToken(token uint64)
}

type rpcCancelNotifyIface interface {
	InstallCancelNotify(notify func()) (bool, bool)
	DetachCancelNotify()
}

type nopAppendPhaseObserver struct{}

func (nopAppendPhaseObserver) BeginAppendPhase(Stage) AppendPhaseEnd { return nil }

// TestRPCTraceContextNotifyForwardingOptContract defines all failure modes for
// value-only rpctrace context wrappers before implementation:
//  1. WithTerminalCapture, WithPassiveTerminalCapture, With, and
//     WithAppendPhaseObserver all preserve Value/Deadline/Err/Done AND forward
//     InstallLocalTimerNotify, InstallLocalTimerNotifyToken, and
//     InstallCancelNotify through arbitrarily nested value wrappers.
//  2. Any intermediate context.WithCancel or context.WithTimeout cleanly stops
//     forwarding so inner cancellation/deadlines are never bypassed.
//  3. WithTerminalCapture and WithPassiveTerminalCapture allocate 1 combined
//     struct instead of 2 separate heap allocations (&TerminalCapture + valueCtx).
func TestRPCTraceContextNotifyForwardingOptContract(t *testing.T) {
	pCtx, pCancel := context.WithCancel(context.Background())
	defer pCancel()
	spy := &spyRPCNotifyContext{Context: pCtx}

	// 1. Nested wrappers: With -> WithTerminalCapture -> WithAppendPhaseObserver -> spy.
	ctx1, activeCap := WithTerminalCapture(spy)
	require.Same(t, activeCap, TerminalCaptureFrom(ctx1))
	require.True(t, activeCap.RequestsSample())

	ctx2, passiveCap := WithPassiveTerminalCapture(ctx1)
	require.Same(t, passiveCap, TerminalCaptureFrom(ctx2))
	require.True(t, passiveCap.RequestsSample())

	tr := &Trace{side: SideClient, serviceID: 7}
	ctx3 := With(ctx2, tr)
	require.Same(t, tr, From(ctx3))
	require.Same(t, passiveCap, TerminalCaptureFrom(ctx3))

	obs := nopAppendPhaseObserver{}
	ctx4 := WithAppendPhaseObserver(ctx3, obs)
	require.Equal(t, obs, AppendPhaseObserverFrom(ctx4))
	require.Same(t, tr, From(ctx4))

	ltn, ok := ctx4.(rpcLocalTimerNotifyIface)
	require.True(t, ok, "nested rpctrace contexts must preserve localTimerNotify")
	pd, inst, done := ltn.InstallLocalTimerNotify(func() {})
	require.True(t, inst)
	require.False(t, done)
	require.Equal(t, pCtx.Done(), pd)
	ltn.DetachLocalTimerNotify()
	require.Equal(t, int32(1), spy.localInstalls.Load())
	require.Equal(t, int32(1), spy.localDetaches.Load())

	tokIface, ok := ctx4.(rpcLocalTimerTokenNotifyIface)
	require.True(t, ok, "nested rpctrace contexts must preserve localTimerTokenNotify")
	pd, tok, inst, done := tokIface.InstallLocalTimerNotifyToken(func() {})
	require.True(t, inst)
	require.False(t, done)
	require.Equal(t, uint64(1), tok)
	require.Equal(t, pCtx.Done(), pd)
	tokIface.DetachLocalTimerNotifyToken(tok)
	require.Equal(t, int32(1), spy.tokenInstalls.Load())
	require.Equal(t, int32(1), spy.tokenDetaches.Load())
	require.Equal(t, tok, spy.lastToken.Load())

	cn, ok := ctx4.(rpcCancelNotifyIface)
	require.True(t, ok, "nested rpctrace contexts must preserve cancelNotify")
	cInst, cDone := cn.InstallCancelNotify(func() {})
	require.True(t, cInst)
	require.False(t, cDone)
	cn.DetachCancelNotify()
	require.Equal(t, int32(1), spy.cancelInstalls.Load())
	require.Equal(t, int32(1), spy.cancelDetaches.Load())

	// Publication through passive capture still propagates to active capture.
	passiveCap.RecorderDisabled()
	require.Equal(t, TerminalTraceRecorderDisabled, passiveCap.Snapshot().State)
	require.Equal(t, TerminalTraceRecorderDisabled, activeCap.Snapshot().State)

	// 2. Intermediate WithCancel blocks forwarding cleanly.
	innerCtx, innerCancel := context.WithTimeout(spy, time.Minute)
	defer innerCancel()
	afterCancel, _ := WithTerminalCapture(innerCtx)
	afterCancel = With(afterCancel, tr)
	if ltn2, ok := afterCancel.(rpcLocalTimerNotifyIface); ok {
		_, inst, done := ltn2.InstallLocalTimerNotify(func() {})
		require.False(t, inst)
		require.False(t, done)
	}
	if tok2, ok := afterCancel.(rpcLocalTimerTokenNotifyIface); ok {
		_, _, inst, done := tok2.InstallLocalTimerNotifyToken(func() {})
		require.False(t, inst)
		require.False(t, done)
	}
	if cn2, ok := afterCancel.(rpcCancelNotifyIface); ok {
		inst, done := cn2.InstallCancelNotify(func() {})
		require.False(t, inst)
		require.False(t, done)
	}
	require.Equal(t, int32(1), spy.localInstalls.Load())
	require.Equal(t, int32(1), spy.tokenInstalls.Load())
	require.Equal(t, int32(1), spy.cancelInstalls.Load())

	// 3. Combined allocation contract: WithTerminalCapture and WithPassiveTerminalCapture <= 1 alloc.
	activeAllocs := testing.AllocsPerRun(50, func() {
		c, capVal := WithTerminalCapture(spy)
		if c == nil || capVal == nil {
			t.Fatal("nil")
		}
	})
	require.LessOrEqual(t, activeAllocs, 1.0, "WithTerminalCapture must allocate at most 1 combined struct")

	passiveAllocs := testing.AllocsPerRun(50, func() {
		c, capVal := WithPassiveTerminalCapture(spy)
		if c == nil || capVal == nil {
			t.Fatal("nil")
		}
	})
	require.LessOrEqual(t, passiveAllocs, 1.0, "WithPassiveTerminalCapture must allocate at most 1 combined struct")
}

func BenchmarkWithTerminalCapture(b *testing.B) {
	base := context.Background()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ctx, capVal := WithTerminalCapture(base)
		if TerminalCaptureFrom(ctx) != capVal {
			b.Fatal("mismatch")
		}
	}
}
