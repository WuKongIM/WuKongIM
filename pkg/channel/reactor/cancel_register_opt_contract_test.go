package reactor

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/machine"
)

type optContractNoDoneDeadlineCtx struct {
	deadline   time.Time
	doneCalled atomic.Bool
	err        atomic.Pointer[error]
}

func (c *optContractNoDoneDeadlineCtx) Deadline() (time.Time, bool) { return c.deadline, true }
func (c *optContractNoDoneDeadlineCtx) Value(any) any               { return nil }
func (c *optContractNoDoneDeadlineCtx) Err() error {
	if p := c.err.Load(); p != nil {
		return *p
	}
	return nil
}
func (c *optContractNoDoneDeadlineCtx) Done() <-chan struct{} {
	c.doneCalled.Store(true)
	return make(chan struct{})
}

type optContractNoDoneNotifyCtx struct {
	doneCalled atomic.Bool
}

func (c *optContractNoDoneNotifyCtx) Deadline() (time.Time, bool)             { return time.Time{}, false }
func (c *optContractNoDoneNotifyCtx) Value(any) any                           { return nil }
func (c *optContractNoDoneNotifyCtx) Err() error                              { return nil }
func (c *optContractNoDoneNotifyCtx) InstallCancelNotify(func()) (bool, bool) { return true, false }
func (c *optContractNoDoneNotifyCtx) DetachCancelNotify()                     {}
func (c *optContractNoDoneNotifyCtx) Done() <-chan struct{} {
	c.doneCalled.Store(true)
	return make(chan struct{})
}

type optContractNonCancelableCtx struct{}

func (optContractNonCancelableCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (optContractNonCancelableCtx) Done() <-chan struct{}       { return nil }
func (optContractNonCancelableCtx) Err() error                  { return nil }
func (optContractNonCancelableCtx) Value(any) any               { return nil }

// TestReactorRegisterCancelContextAvoidsDoneMaterializationContract defines all
// failure modes for isCancelableContext in registerAppendCancelContext and
// registerCancelChannel before implementation:
//  1. A context with a Deadline() or InstallCancelNotify MUST register without
//     calling ctx.Done(), avoiding lazy Done() channel/timer allocations.
//  2. Non-cancelable contexts (context.Background, context.TODO, custom Done()==nil)
//     MUST NOT register into appendCancelChannels / pullCancelChannels.
//  3. Plain context.WithCancel (no deadline, no notify hook) STILL falls back to
//     Done() != nil and registers cleanly.
func TestReactorRegisterCancelContextAvoidsDoneMaterializationContract(t *testing.T) {
	r := &Reactor{}
	key := ch.ChannelKey("2:g-cancel-opt")
	rc := &runtimeChannel{state: &machine.ChannelState{Key: key}}

	// 1. Deadline context registers without touching Done().
	deadlineCtx := &optContractNoDoneDeadlineCtx{deadline: time.Now().Add(time.Minute)}
	r.registerAppendCancelContext(rc, 1, deadlineCtx)
	if deadlineCtx.doneCalled.Load() {
		t.Fatal("registerAppendCancelContext called Done() on context with Deadline()")
	}
	if rc.appendCancelCount() != 1 || len(r.appendCancelChannels) != 1 {
		t.Fatalf("expected append cancel registered: count=%d channels=%d", rc.appendCancelCount(), len(r.appendCancelChannels))
	}
	r.unregisterAppendCancelContext(rc, 1)

	// 2. Notify context registers in pullCancelChannels without touching Done().
	notifyCtx := &optContractNoDoneNotifyCtx{}
	r.registerPullCancelContext(rc, notifyCtx)
	if notifyCtx.doneCalled.Load() {
		t.Fatal("registerPullCancelContext called Done() on cancelNotifyContext")
	}
	if len(r.pullCancelChannels) != 1 {
		t.Fatalf("expected pullCancelChannels=1, got %d", len(r.pullCancelChannels))
	}
	r.clearPullCancelChannel(rc)

	// 3. Background / TODO / non-cancelable custom context MUST NOT register.
	r.registerAppendCancelContext(rc, 2, context.Background())
	r.registerAppendCancelContext(rc, 3, context.TODO())
	r.registerAppendCancelContext(rc, 4, optContractNonCancelableCtx{})
	if rc.appendCancelCount() != 0 || len(r.appendCancelChannels) != 0 {
		t.Fatalf("non-cancelable contexts registered unexpectedly: count=%d", rc.appendCancelCount())
	}

	// 4. Plain context.WithCancel still registers via Done() != nil fallback.
	cancelCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.registerAppendCancelContext(rc, 5, cancelCtx)
	if rc.appendCancelCount() != 1 {
		t.Fatalf("plain WithCancel did not register")
	}
	r.unregisterAppendCancelContext(rc, 5)
}
