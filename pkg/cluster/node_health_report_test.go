package cluster

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/observe"
)

func TestRuntimeReadyForHealthReportFalseWhileStopping(t *testing.T) {
	node := &Node{snapshot: Snapshot{RoutesReady: true, SlotsReady: true, ChannelsReady: true}}
	node.started.Store(true)
	node.stopping.Store(true)

	if node.runtimeReadyForHealthReport() {
		t.Fatal("runtimeReadyForHealthReport() = true, want false while stopping")
	}
}

func TestHealthReportLoopUsesBoundedReportContext(t *testing.T) {
	controller := newBlockingHealthReportController()
	node := &Node{
		cfg: Config{
			NodeID:     1,
			ListenAddr: "127.0.0.1:7001",
			HealthReport: HealthReportConfig{
				Interval: 20 * time.Millisecond,
				TTL:      200 * time.Millisecond,
			},
		},
		control: controller,
		snapshot: Snapshot{
			RoutesReady:   true,
			SlotsReady:    true,
			ChannelsReady: true,
		},
	}
	node.started.Store(true)
	node.startHealthReportLoop()
	t.Cleanup(func() { node.stopHealthReportLoop(context.Background()) })

	select {
	case <-controller.done:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("ReportNode context did not finish before Stop; want bounded per-report timeout")
	}
	if err := controller.lastErr(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ReportNode ctx err = %v, want context deadline exceeded", err)
	}
}

func TestReportNodeHealthAllowsLatencyBeyondIntervalWithinLeaseBudget(t *testing.T) {
	controller := newRecordingHealthReportController()
	controller.delay = 50 * time.Millisecond
	node := &Node{
		cfg: Config{
			NodeID:     1,
			ListenAddr: "127.0.0.1:7001",
			HealthReport: HealthReportConfig{
				Interval: 20 * time.Millisecond,
				TTL:      400 * time.Millisecond,
			},
		},
		channelDataPlaneLease: newChannelDataPlaneLeaseGuard(time.Now, time.Second),
		snapshot: Snapshot{
			RoutesReady:   true,
			SlotsReady:    true,
			ChannelsReady: true,
		},
	}
	node.started.Store(true)
	reporter := observe.NewReporter(observe.ReporterConfig{
		NodeID:       node.cfg.NodeID,
		Addr:         node.cfg.ListenAddr,
		Controller:   controller,
		RuntimeReady: node.runtimeReadyForHealthReport,
	})

	err := node.reportNodeHealth(context.Background(), reporter)

	if err != nil {
		t.Fatalf("reportNodeHealth() error = %v, want nil", err)
	}
	visibleAt := node.channelDataPlaneLease.snapshot().lastVisibleAt
	if visibleAt.IsZero() {
		t.Fatal("lease lastVisibleAt is zero after successful delayed health report")
	}
	if reportStartedAt := controller.lastReportStartedAt(); visibleAt.After(reportStartedAt) {
		t.Fatalf("lease lastVisibleAt = %s, want no later than report start %s", visibleAt, reportStartedAt)
	}
	if reports := controller.reportsSnapshot(); len(reports) != 1 || !reports[0].RuntimeReady {
		t.Fatalf("reports = %#v, want one ready report", reports)
	}
}

func TestHealthReportTimeoutUsesTTLBackedRenewalBudget(t *testing.T) {
	for _, tc := range []struct {
		name     string
		interval time.Duration
		ttl      time.Duration
		want     time.Duration
	}{
		{name: "dynamic lifecycle", interval: 500 * time.Millisecond, ttl: 30 * time.Second, want: (30*time.Second - 500*time.Millisecond) / 3},
		{name: "defaults", interval: 5 * time.Second, ttl: 30 * time.Second, want: (30*time.Second - 5*time.Second) / 3},
		{name: "one interval", interval: time.Second, ttl: time.Second, want: time.Second},
		{name: "two intervals", interval: time.Second, ttl: 2 * time.Second, want: time.Second},
		{name: "defensive ttl below interval", interval: time.Second, ttl: 500 * time.Millisecond, want: 500 * time.Millisecond},
		{name: "tiny positive ttl", interval: time.Second, ttl: time.Nanosecond, want: time.Nanosecond},
		{name: "zero values", want: minHealthReportTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := healthReportTimeout(tc.interval, tc.ttl); got != tc.want {
				t.Fatalf("healthReportTimeout(%s, %s) = %s, want %s", tc.interval, tc.ttl, got, tc.want)
			}
		})
	}
}

func TestStopHealthReportLoopFinalReportHonorsStopContext(t *testing.T) {
	controller := newBlockingNotReadyHealthReportController()
	node := &Node{
		cfg: Config{
			NodeID:     1,
			ListenAddr: "127.0.0.1:7001",
			HealthReport: HealthReportConfig{
				Interval: 20 * time.Millisecond,
				TTL:      200 * time.Millisecond,
			},
		},
		control: controller,
		snapshot: Snapshot{
			RoutesReady:   true,
			SlotsReady:    true,
			ChannelsReady: true,
		},
	}
	node.started.Store(true)
	node.healthReporter = observe.NewReporter(observe.ReporterConfig{
		NodeID:       node.cfg.NodeID,
		Addr:         node.cfg.ListenAddr,
		Controller:   controller,
		RuntimeReady: node.runtimeReadyForHealthReport,
	})
	_, node.healthReportCancel = context.WithCancel(context.Background())

	stopCtx, cancelStop := context.WithCancel(context.Background())
	stopDone := make(chan error, 1)
	go func() {
		stopDone <- node.Stop(stopCtx)
	}()

	select {
	case <-controller.reportStarted:
	case <-time.After(time.Second):
		t.Fatal("final not-ready health report did not start")
	}
	cancelStop()

	select {
	case err := <-controller.reportDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("final health report ctx error = %v, want context canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("final not-ready health report did not honor Stop cancellation")
	}
	select {
	case <-stopDone:
	case <-time.After(time.Second):
		t.Fatal("Node.Stop did not return after final health report cancellation")
	}
}

func TestStopHealthReportLoopReportsNotReadyAfterStopping(t *testing.T) {
	controller := newRecordingHealthReportController()
	node := &Node{
		cfg: Config{
			NodeID:     1,
			ListenAddr: "127.0.0.1:7001",
			HealthReport: HealthReportConfig{
				Interval: time.Hour,
				TTL:      50 * time.Millisecond,
			},
		},
		control:               controller,
		channelDataPlaneLease: newChannelDataPlaneLeaseGuard(time.Now, time.Hour),
		snapshot: Snapshot{
			RoutesReady:   true,
			SlotsReady:    true,
			ChannelsReady: true,
		},
	}
	node.started.Store(true)
	node.startHealthReportLoop()
	t.Cleanup(func() { node.stopHealthReportLoop(context.Background()) })

	initial := controller.waitForReport(t)
	if !initial.RuntimeReady {
		t.Fatalf("initial RuntimeReady = false, want true")
	}
	// Controller receipt precedes the reporting caller's lease publication.
	// Join that caller before capturing the baseline for the final stop report.
	node.healthReportCancel()
	node.healthReportWG.Wait()
	visibleBeforeStop := node.channelDataPlaneLease.snapshot().lastVisibleAt
	if visibleBeforeStop.IsZero() {
		t.Fatal("channel data-plane lease lastVisibleAt is zero after ready health report")
	}
	node.stopping.Store(true)
	node.stopHealthReportLoop(context.Background())

	reports := controller.reportsSnapshot()
	if len(reports) < 2 {
		t.Fatalf("health reports = %#v, want final not-ready report after stopping", reports)
	}
	final := reports[len(reports)-1]
	if final.RuntimeReady {
		t.Fatalf("final RuntimeReady = true, want false after stopping; reports=%#v", reports)
	}
	visibleAfterStop := node.channelDataPlaneLease.snapshot().lastVisibleAt
	if !visibleAfterStop.Equal(visibleBeforeStop) {
		t.Fatalf("channel data-plane lease refreshed during not-ready stop report: before=%s after=%s", visibleBeforeStop, visibleAfterStop)
	}
}

func TestReportNodeHealthDoesNotRefreshLeaseWhenReportFails(t *testing.T) {
	reportErr := errors.New("report failed")
	controller := &failingHealthReportController{err: reportErr}
	node := &Node{
		cfg: Config{
			NodeID:     1,
			ListenAddr: "127.0.0.1:7001",
			HealthReport: HealthReportConfig{
				Interval: time.Second,
				TTL:      time.Second,
			},
		},
		channelDataPlaneLease: newChannelDataPlaneLeaseGuard(time.Now, time.Hour),
		snapshot: Snapshot{
			RoutesReady:   true,
			SlotsReady:    true,
			ChannelsReady: true,
		},
	}
	node.started.Store(true)
	reporter := observe.NewReporter(observe.ReporterConfig{
		NodeID:       node.cfg.NodeID,
		Addr:         node.cfg.ListenAddr,
		Controller:   controller,
		RuntimeReady: node.runtimeReadyForHealthReport,
	})

	err := node.reportNodeHealth(context.Background(), reporter)

	if !errors.Is(err, reportErr) {
		t.Fatalf("reportNodeHealth() error = %v, want %v", err, reportErr)
	}
	if got := node.channelDataPlaneLease.snapshot().lastVisibleAt; !got.IsZero() {
		t.Fatalf("lease lastVisibleAt = %s, want zero after failed report", got)
	}
	if len(controller.reports) != 1 || !controller.reports[0].RuntimeReady {
		t.Fatalf("reports = %#v, want one ready report attempt", controller.reports)
	}
}

func TestStartHealthReportLoopRetriesInitialFailureBeforeSteadyInterval(t *testing.T) {
	controller := newFlakyHealthReportController(2, errors.New("controller leader not elected"))
	node := &Node{
		cfg: Config{
			NodeID:     1,
			ListenAddr: "127.0.0.1:7001",
			HealthReport: HealthReportConfig{
				Interval: time.Hour,
				TTL:      2 * time.Hour,
			},
		},
		control:               controller,
		channelDataPlaneLease: newChannelDataPlaneLeaseGuard(time.Now, time.Hour),
		snapshot: Snapshot{
			RoutesReady:   true,
			SlotsReady:    true,
			ChannelsReady: true,
		},
	}
	node.started.Store(true)
	node.startHealthReportLoop()
	t.Cleanup(func() { node.stopHealthReportLoop(context.Background()) })

	select {
	case report := <-controller.succeeded:
		if !report.RuntimeReady {
			t.Fatalf("recovered report RuntimeReady = false, want true")
		}
	case <-time.After(time.Second):
		t.Fatalf("health report loop did not retry initial failure before steady interval (attempts=%d)", controller.attemptCount())
	}
	if attempts := controller.attemptCount(); attempts < 3 {
		t.Fatalf("attempts = %d, want >= 3 after two initial failures", attempts)
	}
	// Join the initial reporter goroutine before checking lease publication, or poll briefly.
	deadline := time.Now().Add(200 * time.Millisecond)
	for node.channelDataPlaneLease.snapshot().lastVisibleAt.IsZero() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := node.channelDataPlaneLease.snapshot().lastVisibleAt; got.IsZero() {
		t.Fatal("channel data-plane lease lastVisibleAt is zero after retried ready report succeeded")
	}
}

func TestStartHealthReportLoopStopCancelsRetryWait(t *testing.T) {
	controller := newFlakyHealthReportController(100, errors.New("controller unavailable"))
	node := &Node{
		cfg: Config{
			NodeID:     1,
			ListenAddr: "127.0.0.1:7001",
			HealthReport: HealthReportConfig{
				Interval: time.Hour,
				TTL:      2 * time.Hour,
			},
		},
		control: controller,
		snapshot: Snapshot{
			RoutesReady:   true,
			SlotsReady:    true,
			ChannelsReady: true,
		},
	}
	node.started.Store(true)
	node.startHealthReportLoop()

	select {
	case <-controller.firstAttempt:
	case <-time.After(time.Second):
		t.Fatal("initial health report attempt did not start")
	}

	node.stopping.Store(true)
	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		node.stopHealthReportLoop(context.Background())
	}()

	select {
	case <-stopDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("stopHealthReportLoop blocked on health-report retry backoff")
	}
	reports := controller.reportsSnapshot()
	if len(reports) == 0 || reports[len(reports)-1].RuntimeReady {
		t.Fatalf("final stop report RuntimeReady = true (reports=%#v), want false", reports)
	}
}

type blockingHealthReportController struct {
	done chan struct{}

	mu  sync.Mutex
	err error
}

func newBlockingHealthReportController() *blockingHealthReportController {
	return &blockingHealthReportController{done: make(chan struct{})}
}

func (c *blockingHealthReportController) Start(context.Context) error { return nil }

func (c *blockingHealthReportController) Stop(context.Context) error { return nil }

func (c *blockingHealthReportController) LocalSnapshot(context.Context) (control.Snapshot, error) {
	return control.Snapshot{}, nil
}

func (c *blockingHealthReportController) LeaderID() uint64 { return 0 }

func (c *blockingHealthReportController) ReportNode(ctx context.Context, _ control.NodeReport) error {
	<-ctx.Done()
	c.mu.Lock()
	c.err = ctx.Err()
	c.mu.Unlock()
	select {
	case <-c.done:
	default:
		close(c.done)
	}
	return ctx.Err()
}

func (c *blockingHealthReportController) ReportSlots(context.Context, control.SlotRuntimeReport) error {
	return nil
}

func (c *blockingHealthReportController) CompleteTask(context.Context, control.TaskResult) error {
	return nil
}

func (c *blockingHealthReportController) FailTask(context.Context, control.TaskResult) error {
	return nil
}

func (c *blockingHealthReportController) ReportTaskProgress(context.Context, control.TaskProgress) error {
	return nil
}

func (c *blockingHealthReportController) AdvanceSlotReplicaMovePhase(context.Context, control.SlotReplicaMovePhaseAdvance) error {
	return nil
}

func (c *blockingHealthReportController) CommitSlotReplicaMove(context.Context, control.SlotReplicaMoveCommit) error {
	return nil
}

func (c *blockingHealthReportController) RequestSlotLeaderTransfer(context.Context, control.SlotLeaderTransferRequest) (control.SlotLeaderTransferResult, error) {
	return control.SlotLeaderTransferResult{}, nil
}

func (c *blockingHealthReportController) RequestSlotReplicaMove(context.Context, control.SlotReplicaMoveRequest) (control.SlotReplicaMoveResult, error) {
	return control.SlotReplicaMoveResult{}, nil
}

func (c *blockingHealthReportController) Watch() <-chan control.SnapshotEvent {
	return nil
}

func (c *blockingHealthReportController) lastErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

type recordingHealthReportController struct {
	reports chan control.NodeReport
	delay   time.Duration

	mu            sync.Mutex
	stored        []control.NodeReport
	reportStarted time.Time
}

func newRecordingHealthReportController() *recordingHealthReportController {
	return &recordingHealthReportController{reports: make(chan control.NodeReport, 8)}
}

func (c *recordingHealthReportController) Start(context.Context) error { return nil }

func (c *recordingHealthReportController) Stop(context.Context) error { return nil }

func (c *recordingHealthReportController) LocalSnapshot(context.Context) (control.Snapshot, error) {
	return control.Snapshot{}, nil
}

func (c *recordingHealthReportController) LeaderID() uint64 { return 0 }

func (c *recordingHealthReportController) ReportNode(ctx context.Context, report control.NodeReport) error {
	c.mu.Lock()
	c.reportStarted = time.Now()
	c.mu.Unlock()
	if c.delay > 0 {
		timer := time.NewTimer(c.delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	c.stored = append(c.stored, report)
	c.mu.Unlock()
	select {
	case c.reports <- report:
	default:
	}
	return nil
}

func (c *recordingHealthReportController) ReportSlots(context.Context, control.SlotRuntimeReport) error {
	return nil
}

func (c *recordingHealthReportController) CompleteTask(context.Context, control.TaskResult) error {
	return nil
}

func (c *recordingHealthReportController) FailTask(context.Context, control.TaskResult) error {
	return nil
}

func (c *recordingHealthReportController) ReportTaskProgress(context.Context, control.TaskProgress) error {
	return nil
}

func (c *recordingHealthReportController) AdvanceSlotReplicaMovePhase(context.Context, control.SlotReplicaMovePhaseAdvance) error {
	return nil
}

func (c *recordingHealthReportController) CommitSlotReplicaMove(context.Context, control.SlotReplicaMoveCommit) error {
	return nil
}

func (c *recordingHealthReportController) RequestSlotLeaderTransfer(context.Context, control.SlotLeaderTransferRequest) (control.SlotLeaderTransferResult, error) {
	return control.SlotLeaderTransferResult{}, nil
}

func (c *recordingHealthReportController) RequestSlotReplicaMove(context.Context, control.SlotReplicaMoveRequest) (control.SlotReplicaMoveResult, error) {
	return control.SlotReplicaMoveResult{}, nil
}

func (c *recordingHealthReportController) Watch() <-chan control.SnapshotEvent {
	return nil
}

func (c *recordingHealthReportController) waitForReport(t *testing.T) control.NodeReport {
	t.Helper()
	select {
	case report := <-c.reports:
		return report
	case <-time.After(250 * time.Millisecond):
		t.Fatal("timed out waiting for health report")
		return control.NodeReport{}
	}
}

func (c *recordingHealthReportController) reportsSnapshot() []control.NodeReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]control.NodeReport(nil), c.stored...)
}

func (c *recordingHealthReportController) lastReportStartedAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reportStarted
}

type blockingNotReadyHealthReportController struct {
	*recordingHealthReportController
	reportStarted chan struct{}
	reportDone    chan error
}

func newBlockingNotReadyHealthReportController() *blockingNotReadyHealthReportController {
	return &blockingNotReadyHealthReportController{
		recordingHealthReportController: newRecordingHealthReportController(),
		reportStarted:                   make(chan struct{}),
		reportDone:                      make(chan error, 1),
	}
}

func (c *blockingNotReadyHealthReportController) ReportNode(ctx context.Context, report control.NodeReport) error {
	if report.RuntimeReady {
		return c.recordingHealthReportController.ReportNode(ctx, report)
	}
	close(c.reportStarted)
	<-ctx.Done()
	err := ctx.Err()
	c.reportDone <- err
	return err
}

type failingHealthReportController struct {
	err     error
	reports []control.NodeReport
}

func (c *failingHealthReportController) ReportNode(_ context.Context, report control.NodeReport) error {
	c.reports = append(c.reports, report)
	return c.err
}

func (c *failingHealthReportController) ReportSlots(context.Context, control.SlotRuntimeReport) error {
	return nil
}

type flakyHealthReportController struct {
	*recordingHealthReportController
	failFirst    int
	failErr      error
	firstAttempt chan struct{}
	succeeded    chan control.NodeReport

	attemptMu sync.Mutex
	attempts  int
}

func newFlakyHealthReportController(failFirst int, err error) *flakyHealthReportController {
	return &flakyHealthReportController{
		recordingHealthReportController: newRecordingHealthReportController(),
		failFirst:                       failFirst,
		failErr:                         err,
		firstAttempt:                    make(chan struct{}),
		succeeded:                       make(chan control.NodeReport, 4),
	}
}

func (c *flakyHealthReportController) ReportNode(ctx context.Context, report control.NodeReport) error {
	c.attemptMu.Lock()
	c.attempts++
	attempt := c.attempts
	if attempt == 1 {
		close(c.firstAttempt)
	}
	c.attemptMu.Unlock()
	_ = c.recordingHealthReportController.ReportNode(ctx, report)
	if report.RuntimeReady && attempt <= c.failFirst {
		return c.failErr
	}
	if report.RuntimeReady {
		select {
		case c.succeeded <- report:
		default:
		}
	}
	return nil
}

func (c *flakyHealthReportController) attemptCount() int {
	c.attemptMu.Lock()
	defer c.attemptMu.Unlock()
	return c.attempts
}
