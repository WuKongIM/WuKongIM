package cluster

import (
	"context"
	"slices"
	"time"

	channelwrapper "github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/observe"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/tasks"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

const (
	defaultTaskReconcileIdleInterval = time.Second
	maxTaskReconcileIdleInterval     = 5 * time.Second
	minHealthReportTimeout           = 10 * time.Millisecond
	healthReportInitialRetryDelay    = 100 * time.Millisecond
	// healthReportRenewalAttempts reserves repeated Controller write opportunities within one lease TTL.
	healthReportRenewalAttempts = 3
)

type controlWatchWakeSource interface {
	WatchWake() <-chan struct{}
}

type controlLocalTasksChecker interface {
	HasLocalTasks(context.Context) (bool, error)
}

type controlSnapshotWithoutPresenceSource interface {
	LocalSnapshotWithoutPresence(context.Context) (control.Snapshot, error)
}

type controlSnapshotPresenceReuseSource interface {
	LocalSnapshotIfPresenceUnchanged(context.Context, uint64) (control.Snapshot, uint64, bool, error)
}

func (n *Node) startWatchLoop() {
	if n == nil || n.control == nil || n.watchCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	n.watchCancel = cancel
	if wakeSource, ok := n.control.(controlWatchWakeSource); ok {
		wake := wakeSource.WatchWake()
		n.watchWG.Add(1)
		goruntimeregistry.SafeGo(n.cfg.Goroutines, goruntimeregistry.TaskClusterNodeControlWatch, func() {
			defer n.watchWG.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case _, ok := <-wake:
					if !ok {
						return
					}
					_ = n.refreshControlSnapshot(ctx)
				}
			}
		})
		return
	}
	watch := n.control.Watch()
	n.watchWG.Add(1)
	goruntimeregistry.SafeGo(n.cfg.Goroutines, goruntimeregistry.TaskClusterNodeControlWatch, func() {
		defer n.watchWG.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-watch:
				if !ok {
					return
				}
				// Watch events are wakeups: task reconciliation can outlast many
				// Controller commits, so queued payloads may already be obsolete.
				_ = n.refreshControlSnapshot(ctx)
			}
		}
	})
}

func (n *Node) stopWatchLoop() {
	if n == nil || n.watchCancel == nil {
		return
	}
	n.watchCancel()
	n.watchWG.Wait()
	n.watchCancel = nil
}

func (n *Node) startHealthReportLoop() {
	if n == nil || n.control == nil || n.healthReportCancel != nil {
		return
	}
	reporter := observe.NewReporter(observe.ReporterConfig{
		NodeID:                  n.cfg.NodeID,
		Addr:                    n.cfg.ListenAddr,
		Controller:              n.control,
		RuntimeReady:            n.runtimeReadyForHealthReport,
		ObservedControlRevision: n.observedControlRevision,
		ObservedSlotRevision:    n.observedSlotRevision,
		SlotStatus:              n.localSlotStatuses,
	})
	n.healthReporter = reporter
	ctx, cancel := context.WithCancel(context.Background())
	n.healthReportCancel = cancel
	n.healthReportWG.Add(1)
	goruntimeregistry.SafeGo(n.cfg.Goroutines, goruntimeregistry.TaskClusterHealthReport, func() {
		defer n.healthReportWG.Done()
		if !n.reportInitialNodeHealth(ctx, reporter) {
			return
		}
		loop := observe.NewLoop(n.cfg.HealthReport.Interval, func(ctx context.Context) error {
			return n.reportNodeHealth(ctx, reporter)
		})
		loop.Start(ctx)
		<-ctx.Done()
		loop.Stop()
	})
}

// reportInitialNodeHealth retries a failed startup report with bounded backoff
// capped at HealthReport.Interval so restarted nodes publish RuntimeReady soon
// after Controller leader election instead of waiting an entire steady interval.
func (n *Node) reportInitialNodeHealth(ctx context.Context, reporter *observe.Reporter) bool {
	maxInterval := n.cfg.HealthReport.Interval
	if maxInterval <= 0 {
		maxInterval = time.Second
	}
	var retryDelay time.Duration
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		if err := n.reportNodeHealth(ctx, reporter); err == nil {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		if retryDelay <= 0 {
			retryDelay = min(healthReportInitialRetryDelay, maxInterval)
		} else if retryDelay >= maxInterval/2 {
			retryDelay = maxInterval
		} else {
			retryDelay *= 2
		}
		if timer == nil {
			timer = time.NewTimer(retryDelay)
		} else {
			timer.Reset(retryDelay)
		}
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
		}
	}
}

func (n *Node) stopHealthReportLoop(ctx context.Context) {
	if n == nil || n.healthReportCancel == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reporter := n.healthReporter
	n.healthReportCancel()
	n.healthReportWG.Wait()
	_ = n.reportNodeHealth(ctx, reporter)
	n.healthReportCancel = nil
	n.healthReporter = nil
}

func (n *Node) reportNodeHealth(ctx context.Context, reporter *observe.Reporter) error {
	if reporter == nil {
		return nil
	}
	attemptStartedAt := time.Now()
	reportCtx, cancel := context.WithTimeout(ctx, healthReportTimeout(n.cfg.HealthReport.Interval, n.cfg.HealthReport.TTL))
	defer cancel()
	report, err := reporter.ReportNode(reportCtx)
	if err != nil {
		return err
	}
	if n.channelDataPlaneLease != nil && report.RuntimeReady {
		n.channelDataPlaneLease.MarkVisible(attemptStartedAt)
	}
	// Preserve the health budget and skip competing restore/snapshot ownership.
	// Capacity maintenance has its own bounded context and no additional goroutine.
	if n.controlApplyMu.TryLock() {
		if !n.stopping.Load() && !n.maintenance.Load() && n.defaultChannelStore != nil {
			capacityCtx, done := context.WithTimeout(ctx, min(2*time.Second, healthReportTimeout(n.cfg.HealthReport.Interval, n.cfg.HealthReport.TTL)/3))
			_ = n.defaultChannelStore.MaintainMQTTStorage(capacityCtx)
			done()
		}
		n.controlApplyMu.Unlock()
	}
	return nil
}

// healthReportTimeout reserves one scheduling interval and three bounded renewal attempts within a positive lease TTL.
func healthReportTimeout(interval, ttl time.Duration) time.Duration {
	timeout := interval
	if ttl > interval {
		renewalWindow := (ttl - interval) / healthReportRenewalAttempts
		if renewalWindow > timeout {
			timeout = renewalWindow
		}
	}
	if timeout < minHealthReportTimeout {
		timeout = minHealthReportTimeout
	}
	if ttl > 0 && timeout > ttl {
		timeout = ttl
	}
	return timeout
}

func (n *Node) runtimeReadyForHealthReport() bool {
	if n == nil || !n.started.Load() || n.stopping.Load() ||
		n.maintenance.Load() {
		return false
	}
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.snapshot.RoutesReady && n.snapshot.SlotsReady && n.snapshot.ChannelsReady
}

func (n *Node) observedControlRevision() uint64 {
	if n == nil {
		return 0
	}
	n.mu.RLock()
	revision := n.controlSnapshot.Revision
	n.mu.RUnlock()
	return revision
}

func (n *Node) observedSlotRevision() uint64 {
	if n == nil || n.defaultSlotRuntime == nil {
		return 0
	}
	var revision uint64
	for _, slotID := range n.defaultSlotRuntime.Slots() {
		status, err := n.defaultSlotRuntime.Status(slotID)
		if err != nil {
			continue
		}
		revision = max(revision, status.ConfigAppliedIndex, status.AppliedIndex, status.CommitIndex)
	}
	return revision
}

func (n *Node) localSlotStatuses() []observe.SlotStatus {
	if n == nil || n.defaultSlotRuntime == nil {
		return nil
	}
	slotIDs := n.defaultSlotRuntime.Slots()
	statuses := make([]observe.SlotStatus, 0, len(slotIDs))
	for _, slotID := range slotIDs {
		status, err := n.defaultSlotRuntime.Status(slotID)
		if err != nil {
			continue
		}
		statuses = append(statuses, observe.SlotStatus{SlotID: uint32(slotID), Leader: uint64(status.LeaderID)})
	}
	return statuses
}

func (n *Node) startTaskReconcileLoop() {
	if n == nil || n.control == nil || n.tasks == nil || n.taskReconcileCancel != nil {
		return
	}
	fastInterval := n.taskReconcileFastInterval()
	idleInterval := taskReconcileIdleInterval(fastInterval)
	n.mu.Lock()
	if n.taskReconcileWake == nil {
		n.taskReconcileWake = make(chan struct{}, 1)
	}
	wake := n.taskReconcileWake
	n.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	n.taskReconcileCancel = cancel
	n.taskReconcileWG.Add(1)
	goruntimeregistry.SafeGo(n.cfg.Goroutines, goruntimeregistry.TaskClusterTaskReconcile, func() {
		defer n.taskReconcileWG.Done()
		timer := time.NewTimer(n.nextTaskReconcileInterval(fastInterval, idleInterval))
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
			case <-timer.C:
			}
			timer.Stop()
			nextInterval := idleInterval
			if checker, ok := n.control.(controlLocalTasksChecker); ok {
				hasTasks, err := checker.HasLocalTasks(ctx)
				if err != nil {
					n.recordTaskReconcileError("snapshot", err)
					if n.hasCachedControlTasks() {
						nextInterval = fastInterval
					}
					timer.Reset(nextInterval)
					continue
				}
				if !hasTasks {
					n.clearTaskReconcileError()
					timer.Reset(nextInterval)
					continue
				}
			}
			snapshot, err := n.control.LocalSnapshot(ctx)
			if err != nil {
				n.recordTaskReconcileError("snapshot", err)
				if n.hasCachedControlTasks() {
					nextInterval = fastInterval
				}
				timer.Reset(nextInterval)
				continue
			}
			if len(snapshot.Tasks) != 0 {
				nextInterval = fastInterval
			} else {
				n.clearTaskReconcileError()
				timer.Reset(nextInterval)
				continue
			}
			if err := n.reconcileTasks(ctx, snapshot); err != nil {
				n.recordTaskReconcileError("reconcile", err)
			} else {
				n.clearTaskReconcileError()
			}
			timer.Reset(nextInterval)
		}
	})
}

// requestTaskReconcile wakes the existing owner; the owner reads current
// Controller state after it finishes any executing task, never a queued payload.
func (n *Node) requestTaskReconcile() {
	if n == nil || n.stopping.Load() {
		return
	}
	n.mu.RLock()
	wake := n.taskReconcileWake
	n.mu.RUnlock()
	select {
	case wake <- struct{}{}:
	default:
	}
}

func (n *Node) taskReconcileFastInterval() time.Duration {
	interval := n.cfg.Slots.TickInterval * 5
	if interval <= 0 {
		return 100 * time.Millisecond
	}
	return interval
}

func taskReconcileIdleInterval(fast time.Duration) time.Duration {
	interval := fast * 20
	if interval < defaultTaskReconcileIdleInterval {
		return defaultTaskReconcileIdleInterval
	}
	if interval > maxTaskReconcileIdleInterval {
		return maxTaskReconcileIdleInterval
	}
	return interval
}

func (n *Node) nextTaskReconcileInterval(fast, idle time.Duration) time.Duration {
	if n.hasCachedControlTasks() {
		return fast
	}
	return idle
}

func (n *Node) hasCachedControlTasks() bool {
	if n == nil {
		return false
	}
	n.mu.RLock()
	defer n.mu.RUnlock()
	return len(n.controlSnapshot.Tasks) > 0
}

func (n *Node) stopTaskReconcileLoop() {
	if n == nil || n.taskReconcileCancel == nil {
		return
	}
	n.taskReconcileCancel()
	n.taskReconcileWG.Wait()
	n.taskReconcileCancel = nil
}

func (n *Node) startPreferredLeaderReconcileLoop() {
	if n == nil || n.control == nil || n.preferredLeaderReconciler == nil || n.preferredLeaderCancel != nil {
		return
	}
	interval := n.preferredLeaderInterval
	if interval <= 0 {
		interval = taskReconcileIdleInterval(n.taskReconcileFastInterval())
	}
	ctx, cancel := context.WithCancel(context.Background())
	n.preferredLeaderCancel = cancel
	n.preferredLeaderWG.Add(1)
	goruntimeregistry.SafeGo(n.cfg.Goroutines, goruntimeregistry.TaskClusterPreferredLeader, func() {
		defer n.preferredLeaderWG.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				var (
					snapshot control.Snapshot
					err      error
				)
				if n.defaultPreferredLeaderReconciler {
					if fast, ok := n.control.(controlSnapshotWithoutPresenceSource); ok {
						snapshot, err = fast.LocalSnapshotWithoutPresence(ctx)
					} else {
						snapshot, err = n.control.LocalSnapshot(ctx)
					}
				} else {
					snapshot, err = n.control.LocalSnapshot(ctx)
				}
				if err != nil {
					continue
				}
				_ = n.preferredLeaderReconciler.Reconcile(ctx, snapshot)
			}
		}
	})
}

func (n *Node) stopPreferredLeaderReconcileLoop() {
	if n == nil {
		return
	}
	n.invalidatePreferredLeaderIntent()
	if n.preferredLeaderCancel == nil {
		return
	}
	n.preferredLeaderCancel()
	n.preferredLeaderWG.Wait()
	n.preferredLeaderCancel = nil
}

func (n *Node) beginPreferredLeaderIntentApply() {
	if n == nil {
		return
	}
	n.preferredLeaderIntentMu.Lock()
	generation := n.preferredLeaderIntentGeneration
	n.preferredLeaderIntentGeneration = nil
	n.preferredLeaderIntentMu.Unlock()
	if generation != nil {
		generation.invalidate()
	}
}

var closedPreferredLeaderIntentChan = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

func preferredLeaderSlotsEqual(a, b []control.SlotAssignment) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].SlotID != b[i].SlotID ||
			a[i].ConfigEpoch != b[i].ConfigEpoch ||
			a[i].PreferredLeader != b[i].PreferredLeader ||
			!slices.Equal(a[i].DesiredPeers, b[i].DesiredPeers) {
			return false
		}
	}
	return true
}

func clonePreferredLeaderSlots(src []control.SlotAssignment) []control.SlotAssignment {
	if len(src) == 0 {
		return nil
	}
	slots := make([]control.SlotAssignment, len(src))
	totalPeers := 0
	for i := range src {
		totalPeers += len(src[i].DesiredPeers)
	}
	var peersSlab []uint64
	if totalPeers > 0 {
		peersSlab = make([]uint64, totalPeers)
	}
	off := 0
	for i, assignment := range src {
		var peers []uint64
		if len(assignment.DesiredPeers) > 0 {
			n := copy(peersSlab[off:], assignment.DesiredPeers)
			peers = peersSlab[off : off+n : off+n]
			off += n
		}
		slots[i] = control.SlotAssignment{
			SlotID:          assignment.SlotID,
			DesiredPeers:    peers,
			ConfigEpoch:     assignment.ConfigEpoch,
			PreferredLeader: assignment.PreferredLeader,
		}
	}
	return slots
}

func (n *Node) publishPreferredLeaderIntent(snapshot control.Snapshot) {
	if n == nil {
		return
	}
	n.preferredLeaderIntentMu.Lock()
	if n.stopping.Load() {
		n.preferredLeaderIntentMu.Unlock()
		return
	}
	previous := n.preferredLeaderIntentGeneration
	var slots []control.SlotAssignment
	if len(snapshot.Slots) > 0 {
		if previous != nil && preferredLeaderSlotsEqual(previous.slots, snapshot.Slots) {
			slots = previous.slots
		} else {
			slots = clonePreferredLeaderSlots(snapshot.Slots)
		}
	}
	generation := &preferredLeaderIntentGeneration{
		current:  true,
		revision: snapshot.Revision,
		hasTasks: len(snapshot.Tasks) != 0,
		slots:    slots,
	}
	n.preferredLeaderIntentGeneration = generation
	n.preferredLeaderIntentMu.Unlock()
	if previous != nil {
		previous.invalidate()
	}
}

func (n *Node) invalidatePreferredLeaderIntent() {
	n.beginPreferredLeaderIntentApply()
}

func (n *Node) preferredLeaderIntentGuard(intent tasks.PreferredLeaderIntent) (multiraft.PreferredLeaderTransferGuard, bool) {
	if n == nil {
		return nil, false
	}
	n.preferredLeaderIntentMu.Lock()
	generation := n.preferredLeaderIntentGeneration
	n.preferredLeaderIntentMu.Unlock()
	if generation == nil || !generation.matches(intent) {
		return nil, false
	}
	return generation, true
}

func newPreferredLeaderIntentGeneration(snapshot control.Snapshot) *preferredLeaderIntentGeneration {
	return &preferredLeaderIntentGeneration{
		current:  true,
		revision: snapshot.Revision,
		hasTasks: len(snapshot.Tasks) != 0,
		slots:    clonePreferredLeaderSlots(snapshot.Slots),
	}
}

func (g *preferredLeaderIntentGeneration) Context() context.Context {
	if g == nil {
		return nil
	}
	return g
}

func (g *preferredLeaderIntentGeneration) Deadline() (time.Time, bool) {
	return time.Time{}, false
}

func (g *preferredLeaderIntentGeneration) Value(any) any {
	return nil
}

func (g *preferredLeaderIntentGeneration) Done() <-chan struct{} {
	if g == nil {
		return closedPreferredLeaderIntentChan
	}
	g.mu.Lock()
	if !g.current {
		g.mu.Unlock()
		return closedPreferredLeaderIntentChan
	}
	if g.done == nil {
		g.done = make(chan struct{})
	}
	ch := g.done
	g.mu.Unlock()
	return ch
}

func (g *preferredLeaderIntentGeneration) Err() error {
	if g == nil {
		return context.Canceled
	}
	g.mu.Lock()
	cur := g.current
	g.mu.Unlock()
	if !cur {
		return context.Canceled
	}
	return nil
}

func (g *preferredLeaderIntentGeneration) ExecuteIfCurrent(action func()) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.current {
		return false
	}
	if action != nil {
		action()
	}
	return true
}

func (g *preferredLeaderIntentGeneration) matches(intent tasks.PreferredLeaderIntent) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.current {
		return false
	}
	if g.revision != intent.Revision || g.hasTasks {
		return false
	}
	for _, assignment := range g.slots {
		if assignment.SlotID != intent.SlotID {
			continue
		}
		current := assignment.ConfigEpoch == intent.ConfigEpoch &&
			assignment.PreferredLeader == intent.PreferredLeader &&
			slices.Equal(assignment.DesiredPeers, intent.DesiredPeers)
		return current
	}
	return false
}

func (g *preferredLeaderIntentGeneration) invalidate() {
	if g == nil {
		return
	}
	g.mu.Lock()
	if g.current {
		g.current = false
		if g.done != nil {
			close(g.done)
		}
	}
	g.mu.Unlock()
}

func (n *Node) startChannelTickLoop() {
	if n == nil {
		return
	}
	n.channelTickMu.Lock()
	defer n.channelTickMu.Unlock()
	if n.channels == nil || n.channelTickCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	n.channelTickCancel = cancel
	n.channelTickWG.Add(1)
	goruntimeregistry.SafeGo(n.cfg.Goroutines, goruntimeregistry.TaskClusterChannelTick, func() {
		defer n.channelTickWG.Done()
		ticker := time.NewTicker(n.cfg.Channel.TickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = n.channels.Tick(ctx)
			}
		}
	})
}

func (n *Node) stopChannelTickLoop() {
	if n == nil {
		return
	}
	n.channelTickMu.Lock()
	defer n.channelTickMu.Unlock()
	if n.channelTickCancel == nil {
		return
	}
	n.channelTickCancel()
	n.channelTickWG.Wait()
	n.channelTickCancel = nil
}

func (n *Node) startChannelRetentionGCLoop() {
	if n == nil {
		return
	}
	n.channelRetentionMu.Lock()
	defer n.channelRetentionMu.Unlock()
	if n.channelRetentionCancel != nil {
		return
	}
	if !n.cfg.ChannelRetention.PhysicalGCEnabled && n.cfg.ChannelRetention.MaxAge <= 0 {
		return
	}
	if n.channels == nil || n.defaultChannelStore == nil || n.defaultSlotMetaDB == nil {
		return
	}
	if n.cfg.ChannelRetention.MaxAge > 0 && !n.cfg.ChannelRetention.PhysicalGCEnabled {
		if logger := namedLogger(n.cfg.Logger, "channel_retention"); logger != nil {
			logger.Warn("automatic message retention is advancing logical boundaries while physical GC is disabled",
				wklog.Event("pkg.cluster.channel_retention.physical_gc_disabled"),
				wklog.Duration("max_age", n.cfg.ChannelRetention.MaxAge),
				wklog.String("hint", "set channel.message_retention_physical_gc_enable=true to delete expired messages from disk"),
			)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	n.channelRetentionCancel = cancel
	n.channelRetentionWG.Add(1)
	goruntimeregistry.SafeGo(n.cfg.Goroutines, goruntimeregistry.TaskClusterChannelRetention, func() {
		defer n.channelRetentionWG.Done()
		ticker := time.NewTicker(n.cfg.ChannelRetention.ScanInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = n.RunChannelRetentionGCOnce(ctx)
			}
		}
	})
}

func (n *Node) stopChannelRetentionGCLoop() {
	if n == nil {
		return
	}
	n.channelRetentionMu.Lock()
	defer n.channelRetentionMu.Unlock()
	if n.channelRetentionCancel == nil {
		return
	}
	n.channelRetentionCancel()
	n.channelRetentionWG.Wait()
	n.channelRetentionCancel = nil
}

func (n *Node) startChannelMigrationLoop() {
	if n == nil {
		return
	}
	n.channelMigrationMu.Lock()
	defer n.channelMigrationMu.Unlock()
	if n.channelMigrationCancel != nil || !n.cfg.ChannelMigration.Enabled {
		return
	}
	store := n.ChannelMigrationStore()
	if n.channels == nil || store == nil {
		return
	}
	interval := n.cfg.ChannelMigration.ScanInterval
	if interval <= 0 {
		return
	}
	metaReader := defaultChannelRuntimeMetaStore{node: n}
	var migrationObserver channelwrapper.MigrationObserver
	if observer, ok := n.cfg.Channel.Observer.(channelwrapper.MigrationObserver); ok {
		migrationObserver = observer
	}
	var repairObserver channelwrapper.RepairObserver
	if observer, ok := n.cfg.Channel.Observer.(channelwrapper.RepairObserver); ok {
		repairObserver = observer
	}
	executor := channelwrapper.NewMigrationExecutor(channelwrapper.MigrationExecutorConfig{
		LocalNode: n.cfg.NodeID,
		Source:    n,
		Store:     store,
		Runtime:   n,
		Meta:      metaReader,
		Observer:  migrationObserver,
		TaskLimit: n.cfg.ChannelMigration.TaskLimit,
		// Complete ready tasks at the scanner admission rate without sleeping between durable phases.
		FailoverPhaseLimit: 8,
	})
	scanner := channelwrapper.NewRepairScanner(channelwrapper.RepairScannerConfig{
		Enabled:         true,
		PageLimit:       n.cfg.ChannelMigration.ScanLimit,
		MaxPagesPerTick: n.cfg.ChannelMigration.MaxPagesPerTick,
		MaxTasksPerTick: n.cfg.ChannelMigration.MaxTasksPerTick,
		TickInterval:    interval,
		Observer:        repairObserver,
	}, n, store)
	diagnostics := channelMigrationDiagnostics{logger: namedLogger(n.cfg.Logger, "channel_migration")}

	ctx, cancel := context.WithCancel(context.Background())
	n.channelMigrationCancel = cancel
	n.channelMigrationWG.Add(1)
	goruntimeregistry.SafeGo(n.cfg.Goroutines, goruntimeregistry.TaskClusterChannelMigration, func() {
		defer n.channelMigrationWG.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				executorErr := executor.RunOnce(ctx)
				result, scannerErr := scanner.RunOnce(ctx)
				if ctx.Err() == nil {
					diagnostics.report(time.Now(), result, executorErr, scannerErr)
				}
			}
		}
	})
}

func (n *Node) stopChannelMigrationLoop() {
	if n == nil {
		return
	}
	n.channelMigrationMu.Lock()
	defer n.channelMigrationMu.Unlock()
	if n.channelMigrationCancel == nil {
		return
	}
	n.channelMigrationCancel()
	n.channelMigrationWG.Wait()
	n.channelMigrationCancel = nil
}
