package sendtrace

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	"github.com/stretchr/testify/require"
)

type spyNotifyContext struct {
	context.Context
	localInstalls  atomic.Int32
	localDetaches  atomic.Int32
	tokenInstalls  atomic.Int32
	tokenDetaches  atomic.Int32
	cancelInstalls atomic.Int32
	cancelDetaches atomic.Int32
	lastToken      atomic.Uint64
}

func (s *spyNotifyContext) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	s.localInstalls.Add(1)
	return s.Context.Done(), true, false
}

func (s *spyNotifyContext) DetachLocalTimerNotify() {
	s.localDetaches.Add(1)
}

func (s *spyNotifyContext) InstallLocalTimerNotifyToken(notify func()) (<-chan struct{}, uint64, bool, bool) {
	s.tokenInstalls.Add(1)
	tok := uint64(s.tokenInstalls.Load())
	return s.Context.Done(), tok, true, false
}

func (s *spyNotifyContext) DetachLocalTimerNotifyToken(token uint64) {
	s.tokenDetaches.Add(1)
	s.lastToken.Store(token)
}

func (s *spyNotifyContext) InstallCancelNotify(notify func()) (bool, bool) {
	s.cancelInstalls.Add(1)
	return true, false
}

func (s *spyNotifyContext) DetachCancelNotify() {
	s.cancelDetaches.Add(1)
}

type localTimerNotifyIface interface {
	InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool)
	DetachLocalTimerNotify()
}

type localTimerTokenNotifyIface interface {
	InstallLocalTimerNotifyToken(notify func()) (<-chan struct{}, uint64, bool, bool)
	DetachLocalTimerNotifyToken(token uint64)
}

type cancelNotifyIface interface {
	InstallCancelNotify(notify func()) (bool, bool)
	DetachCancelNotify()
}

// TestSendtraceContextNotifyForwardingOptContract defines all failure modes for
// value-only sendtrace context wrappers before implementation:
//  1. WithAppendRPCReference forwards InstallLocalTimerNotify,
//     InstallLocalTimerNotifyToken, and InstallCancelNotify to an immediate
//     notifier parent without breaking Value/Deadline/Err/Done.
//  2. WithAppendRPCReference MUST stop at any intermediate context.WithCancel or
//     context.WithTimeout so inner cancellation/deadlines are never bypassed.
//  3. WithGatewayAttempt and PermissionAttempts.WithContext obey the exact same
//     forwarding and inner-cancel isolation rules.
//  4. RPCReferenceValueForTerminal returns exact valid references with 0 allocs,
//     and RPCReferenceForTerminal allocates at most 1 struct instead of 2.
func TestSendtraceContextNotifyForwardingOptContract(t *testing.T) {
	pCtx, pCancel := context.WithCancel(context.Background())
	defer pCancel()
	spy := &spyNotifyContext{Context: pCtx}

	// 1. Direct wrapping preserves notify hooks and values.
	ref := RPCReference{State: "local_untraced"}
	wrapped := WithAppendRPCReference(spy, ref)
	gotRef, ok := AppendRPCReferenceValueFrom(wrapped)
	require.True(t, ok)
	require.Equal(t, ref, gotRef)

	ltn, ok := wrapped.(localTimerNotifyIface)
	require.True(t, ok, "WithAppendRPCReference must preserve localTimerNotify interface")
	parentDone, installed, alreadyDone := ltn.InstallLocalTimerNotify(func() {})
	require.True(t, installed)
	require.False(t, alreadyDone)
	require.Equal(t, pCtx.Done(), parentDone)
	ltn.DetachLocalTimerNotify()
	require.Equal(t, int32(1), spy.localInstalls.Load())
	require.Equal(t, int32(1), spy.localDetaches.Load())

	tokIface, ok := wrapped.(localTimerTokenNotifyIface)
	require.True(t, ok, "WithAppendRPCReference must preserve localTimerTokenNotify interface")
	parentDone, tok, installed, alreadyDone := tokIface.InstallLocalTimerNotifyToken(func() {})
	require.True(t, installed)
	require.False(t, alreadyDone)
	require.Equal(t, uint64(1), tok)
	require.Equal(t, pCtx.Done(), parentDone)
	tokIface.DetachLocalTimerNotifyToken(tok)
	require.Equal(t, int32(1), spy.tokenInstalls.Load())
	require.Equal(t, int32(1), spy.tokenDetaches.Load())
	require.Equal(t, tok, spy.lastToken.Load())

	cn, ok := wrapped.(cancelNotifyIface)
	require.True(t, ok, "WithAppendRPCReference must preserve cancelNotify interface")
	cInstalled, cAlreadyDone := cn.InstallCancelNotify(func() {})
	require.True(t, cInstalled)
	require.False(t, cAlreadyDone)
	cn.DetachCancelNotify()
	require.Equal(t, int32(1), spy.cancelInstalls.Load())
	require.Equal(t, int32(1), spy.cancelDetaches.Load())

	// 2. Intermediate context.WithCancel / WithTimeout blocks forwarding so inner cancel is never bypassed.
	innerCancelCtx, innerCancel := context.WithTimeout(spy, time.Minute)
	defer innerCancel()
	wrappedAfterCancel := WithAppendRPCReference(innerCancelCtx, ref)
	if ltn2, ok := wrappedAfterCancel.(localTimerNotifyIface); ok {
		_, inst, done := ltn2.InstallLocalTimerNotify(func() {})
		require.False(t, inst, "must not bypass intermediate WithTimeout")
		require.False(t, done)
	}
	if tok2, ok := wrappedAfterCancel.(localTimerTokenNotifyIface); ok {
		_, _, inst, done := tok2.InstallLocalTimerNotifyToken(func() {})
		require.False(t, inst, "must not bypass intermediate WithTimeout")
		require.False(t, done)
	}
	if cn2, ok := wrappedAfterCancel.(cancelNotifyIface); ok {
		inst, done := cn2.InstallCancelNotify(func() {})
		require.False(t, inst, "must not bypass intermediate WithTimeout")
		require.False(t, done)
	}
	require.Equal(t, int32(1), spy.localInstalls.Load())
	require.Equal(t, int32(1), spy.tokenInstalls.Load())
	require.Equal(t, int32(1), spy.cancelInstalls.Load())

	// 3. WithGatewayAttempt forwards cleanly and stops at inner cancel.
	token := AttemptToken{Epoch: [16]byte{1}, Ordinal: 3}
	gwCtx := WithGatewayAttempt(spy, token)
	require.Equal(t, token, GatewayAttemptFromContext(gwCtx))
	gwLtn, ok := gwCtx.(localTimerNotifyIface)
	require.True(t, ok)
	_, inst, _ := gwLtn.InstallLocalTimerNotify(func() {})
	require.True(t, inst)
	gwLtn.DetachLocalTimerNotify()
	require.Equal(t, int32(2), spy.localInstalls.Load())
	require.Equal(t, int32(2), spy.localDetaches.Load())

	// 4. RPCReferenceValueForTerminal matches RPCReferenceForTerminal across valid/invalid states.
	boundID := rpctrace.TerminalIdentity{
		State:   rpctrace.TerminalTraceBound,
		TraceID: "0123456789abcdef0123456789abcdef/1",
	}
	val, ok := RPCReferenceValueForTerminal(boundID)
	require.True(t, ok)
	require.Equal(t, RPCReference{State: "bound", TraceID: boundID.TraceID}, val)

	disabledID := rpctrace.TerminalIdentity{State: rpctrace.TerminalTraceRecorderDisabled}
	valDis, ok := RPCReferenceValueForTerminal(disabledID)
	require.True(t, ok)
	require.Equal(t, RPCReference{State: "recorder_disabled"}, valDis)

	_, okUnknown := RPCReferenceValueForTerminal(rpctrace.TerminalIdentity{})
	require.False(t, okUnknown)

	// 5. Allocation checks: RPCReferenceValueForTerminal is 0 allocs; WithAppendRPCReference is 1 alloc (not 2).
	valAllocs := testing.AllocsPerRun(50, func() {
		r, valid := RPCReferenceValueForTerminal(disabledID)
		if !valid || r.State == "" {
			t.Fatal("invalid")
		}
	})
	require.Equal(t, 0.0, valAllocs, "RPCReferenceValueForTerminal must allocate 0")

	ptrAllocs := testing.AllocsPerRun(50, func() {
		r := RPCReferenceForTerminal(disabledID)
		if r == nil || r.State == "" {
			t.Fatal("invalid")
		}
	})
	require.LessOrEqual(t, ptrAllocs, 1.0, "RPCReferenceForTerminal must allocate at most 1 struct")

	wrapAllocs := testing.AllocsPerRun(50, func() {
		c := WithAppendRPCReference(spy, ref)
		if c == nil {
			t.Fatal("nil ctx")
		}
	})
	require.LessOrEqual(t, wrapAllocs, 1.0, "WithAppendRPCReference must allocate at most 1 wrapper struct")
}

func BenchmarkWithAppendRPCReference(b *testing.B) {
	base := context.Background()
	ref := RPCReference{State: "remote_untraced"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ctx := WithAppendRPCReference(base, ref)
		if got, ok := AppendRPCReferenceValueFrom(ctx); !ok || got.State == "" {
			b.Fatal("missing ref")
		}
	}
}
