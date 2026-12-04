package observe

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
)

func TestLoopRunsUntilStopped(t *testing.T) {
	calls := make(chan struct{}, 4)
	loop := NewLoop(5*time.Millisecond, func(context.Context) error {
		calls <- struct{}{}
		return nil
	})
	loop.Start(context.Background())
	select {
	case <-calls:
	case <-time.After(time.Second):
		t.Fatal("loop did not run")
	}
	loop.Stop()
	count := len(calls)
	time.Sleep(20 * time.Millisecond)
	if len(calls) != count {
		t.Fatal("loop continued after Stop")
	}
}

func TestLoopRetriesFailedExecutionBeforeIntervalAndResetsOnSuccess(t *testing.T) {
	var attempts atomic.Int32
	recovered := make(chan time.Time, 1)
	afterRecovery := make(chan time.Time, 1)
	loop := NewLoop(500*time.Millisecond, func(context.Context) error {
		n := attempts.Add(1)
		switch {
		case n <= 2:
			return errors.New("transient failure")
		case n == 3:
			recovered <- time.Now()
			return nil
		default:
			select {
			case afterRecovery <- time.Now():
			default:
			}
			return nil
		}
	})
	started := time.Now()
	loop.Start(context.Background())
	defer loop.Stop()

	var recoveredAt time.Time
	select {
	case recoveredAt = <-recovered:
	case <-time.After(1100 * time.Millisecond):
		t.Fatalf("loop did not retry transient failures faster than 500ms interval (attempts=%d)", attempts.Load())
	}
	// Initial wait is 500ms, then two retries with 100ms + 200ms backoff should recover in ~800ms,
	// well before the 1500ms required if every failure waited the full 500ms interval.
	if elapsed := recoveredAt.Sub(started); elapsed > 1050*time.Millisecond {
		t.Fatalf("recovery elapsed = %s, want faster retry backoff than full interval", elapsed)
	}
	select {
	case nextAt := <-afterRecovery:
		if gap := nextAt.Sub(recoveredAt); gap < 350*time.Millisecond {
			t.Fatalf("post-recovery interval = %s, want reset back to steady 500ms interval", gap)
		}
	case <-time.After(time.Second):
		t.Fatal("loop did not resume steady interval after recovery")
	}
}

func TestReporterCallsController(t *testing.T) {
	controller := &fakeController{}
	reporter := NewReporter(ReporterConfig{
		NodeID:                  2,
		Addr:                    "127.0.0.1:1002",
		Controller:              controller,
		RuntimeReady:            func() bool { return true },
		ObservedControlRevision: func() uint64 { return 9 },
		ObservedSlotRevision:    func() uint64 { return 12 },
		SlotStatus:              func() []SlotStatus { return []SlotStatus{{SlotID: 1, Leader: 2}} },
	})
	report, err := reporter.ReportNode(context.Background())
	if err != nil {
		t.Fatalf("ReportNode() error = %v", err)
	}
	if err := reporter.ReportSlots(context.Background()); err != nil {
		t.Fatalf("ReportSlots() error = %v", err)
	}
	if controller.node.NodeID != 2 || controller.node.Addr == "" {
		t.Fatalf("node report = %#v, want node 2", controller.node)
	}
	if controller.node.RuntimeReady != true ||
		controller.node.ObservedControlRevision != 9 ||
		controller.node.ObservedSlotRevision != 12 ||
		controller.node.ReportSeq != 1 {
		t.Fatalf("ReportNode() = %#v, want bounded health fields", controller.node)
	}
	if report != controller.node {
		t.Fatalf("ReportNode() returned %#v, want submitted report %#v", report, controller.node)
	}
	if controller.slots.NodeID != 2 || len(controller.slots.Slots) != 1 {
		t.Fatalf("slot report = %#v, want one slot for node 2", controller.slots)
	}
}

func TestReadinessFromSnapshot(t *testing.T) {
	snap := RuntimeSnapshot{ControlReady: true, RoutesReady: true, SlotsReady: true, ChannelsReady: true}
	if !snap.Ready() {
		t.Fatal("Ready() = false, want true")
	}
	snap.ChannelsReady = false
	if snap.Ready() {
		t.Fatal("Ready() = true, want false")
	}
}

type fakeController struct {
	node  control.NodeReport
	slots control.SlotRuntimeReport
}

func (f *fakeController) ReportNode(_ context.Context, report control.NodeReport) error {
	f.node = report
	return nil
}
func (f *fakeController) ReportSlots(_ context.Context, report control.SlotRuntimeReport) error {
	f.slots = report
	return nil
}
