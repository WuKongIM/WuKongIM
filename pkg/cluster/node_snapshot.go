package cluster

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
	controller "github.com/WuKongIM/WuKongIM/pkg/controller"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

func (n *Node) initialControlSnapshot(ctx context.Context) (control.Snapshot, error) {
	snapshot, err := n.control.LocalSnapshot(ctx)
	if err != nil {
		return control.Snapshot{}, err
	}
	if err := snapshot.Validate(); err == nil {
		return snapshot, nil
	} else if !emptyControlSnapshot(snapshot) {
		return control.Snapshot{}, err
	}

	if wakeSource, ok := n.control.(controlWatchWakeSource); ok {
		wake := wakeSource.WatchWake()
		for {
			select {
			case <-ctx.Done():
				return control.Snapshot{}, ctx.Err()
			case _, ok := <-wake:
				if !ok {
					return control.Snapshot{}, ErrNotStarted
				}
				next, err := n.control.LocalSnapshot(ctx)
				if err != nil {
					return control.Snapshot{}, err
				}
				if err := next.Validate(); err == nil {
					return next, nil
				} else if !emptyControlSnapshot(next) {
					return control.Snapshot{}, err
				}
			}
		}
	}

	watch := n.control.Watch()
	for {
		select {
		case <-ctx.Done():
			return control.Snapshot{}, ctx.Err()
		case event, ok := <-watch:
			if !ok {
				return control.Snapshot{}, ErrNotStarted
			}
			if err := event.Snapshot.Validate(); err == nil {
				return event.Snapshot.Clone(), nil
			} else if !emptyControlSnapshot(event.Snapshot) {
				return control.Snapshot{}, err
			}
		}
	}
}

func emptyControlSnapshot(snapshot control.Snapshot) bool {
	return snapshot.Revision == 0 &&
		snapshot.ControllerID == 0 &&
		len(snapshot.Nodes) == 0 &&
		len(snapshot.Slots) == 0 &&
		snapshot.HashSlots.Count == 0 &&
		len(snapshot.HashSlots.Ranges) == 0 &&
		len(snapshot.Tasks) == 0
}

type readOnlyControlSnapshotObserver interface {
	ReadOnlyControlSnapshotObserver() bool
}

func (n *Node) applySnapshot(ctx context.Context, snapshot control.Snapshot) error {
	return n.applySnapshotWithOwnership(ctx, snapshot, false, 0)
}

func (n *Node) applyOwnedSnapshot(ctx context.Context, snapshot control.Snapshot) error {
	return n.applySnapshotWithOwnership(ctx, snapshot, true, 0)
}

func (n *Node) applyOwnedSnapshotWithPresenceSeq(ctx context.Context, snapshot control.Snapshot, presenceSeq uint64) error {
	return n.applySnapshotWithOwnership(ctx, snapshot, true, presenceSeq)
}

// applyOwnedSnapshotReusingPresence attaches the Node's already-owned detached
// Presence and PresenceRosterCurrent when controlPresenceSeq still matches seq
// under controlApplyMu. It returns (false, nil) if controlPresenceSeq changed
// concurrently so the caller can fall back to a full LocalSnapshot.
func (n *Node) applyOwnedSnapshotReusingPresence(ctx context.Context, snapshot control.Snapshot, seq uint64) (bool, error) {
	n.controlApplyMu.Lock()
	defer n.controlApplyMu.Unlock()
	n.mu.RLock()
	matched := seq != 0 && n.controlPresenceSeq == seq
	prevPresence := n.controlSnapshot.Presence
	prevRosterCurrent := n.controlSnapshot.PresenceRosterCurrent
	n.mu.RUnlock()
	if !matched {
		return false, nil
	}
	snapshot.Presence = prevPresence
	snapshot.PresenceRosterCurrent = prevRosterCurrent
	if err := snapshot.Validate(); err != nil {
		return true, err
	}
	return true, n.applySnapshotLocked(ctx, snapshot, true, seq)
}

func (n *Node) applySnapshotWithOwnership(ctx context.Context, snapshot control.Snapshot, owned bool, presenceSeq uint64) error {
	n.controlApplyMu.Lock()
	defer n.controlApplyMu.Unlock()
	return n.applySnapshotLocked(ctx, snapshot, owned, presenceSeq)
}

func (n *Node) applySnapshotLocked(ctx context.Context, snapshot control.Snapshot, owned bool, presenceSeq uint64) error {
	n.mu.RLock()
	// n.controlApplyMu serializes all replacements of n.controlSnapshot, and
	// n.controlSnapshot is replaced wholesale without in-place mutation.
	previous := n.controlSnapshot
	// A failed initial task may leave its committed publication visible while
	// Start rolls back runtimes. A new startup must reconcile recreated Slots
	// and retry synchronous setup even when the Controller revision is unchanged.
	firstSnapshot := !n.started.Load() || emptyControlSnapshot(previous)
	n.mu.RUnlock()
	// Watches and readiness probes may capture snapshots before waiting for
	// this lock. Never replay an older generation after a newer one has been
	// fully applied, including its maintenance fence and task progress.
	// Equal revisions still refresh Controller leadership and node health.
	if snapshot.Revision < previous.Revision {
		return nil
	}
	// Publish restore maintenance before slower placement reconciliation so no
	// business write races an archive installation.
	n.setMaintenance(snapshot.Maintenance)
	n.publishPresenceSnapshot(snapshot)
	// Cancel the previously published placement generation before applying any
	// newer Controller state. Strict Slot-worker requests use this cancellation
	// as their nonblocking fence against an apply-in-progress stale intent.
	n.beginPreferredLeaderIntentApply()

	changes := snapshotChanges(previous, snapshot)
	if n.router != nil && (firstSnapshot || changes.slots || changes.hashSlots) {
		if err := n.updateRouteAuthorityTable(func() error {
			return n.router.UpdateControlSnapshot(snapshot)
		}); err != nil {
			return err
		}
	}
	if n.discovery != nil && (firstSnapshot || changes.nodes) {
		n.discovery.Update(n.discoveryNodesForSnapshot(snapshot.Nodes))
	}
	if n.slots != nil && (firstSnapshot || changes.slots) {
		if err := n.slots.Reconcile(ctx, snapshot); err != nil {
			return err
		}
	}
	// Placement candidates carry the accepted control revision even when the
	// node set is unchanged, because foreground routes advance on every applied
	// snapshot and must never be combined with an older candidate generation.
	n.channelDataNodes.UpdateAtRevision(snapshot.Revision, activeDataNodeIDs(snapshot.Nodes))
	if n.router != nil {
		_ = n.updateRouteAuthorityTable(func() error {
			n.router.AdvanceRevision(snapshot.Revision)
			return nil
		})
	}
	slotsReady := true
	if n.defaultSlots && n.defaultSlotRuntime != nil {
		slotIDs, localAssignedSlotIDs := defaultSlotReadinessInputs(snapshot.Slots, n.cfg.NodeID)
		statuses := defaultSlotStatuses(n.defaultSlotRuntime, slotIDs)
		slotsReady = localAssignedSlotsReady(localAssignedSlotIDs, statuses)
	}
	n.mu.Lock()
	ready := !n.stopping.Load()
	if owned {
		n.controlSnapshot = snapshot
		n.controlPresenceSeq = presenceSeq
	} else {
		n.controlSnapshot = snapshot.Clone()
		n.controlPresenceSeq = 0
	}
	storedSnapshot := n.controlSnapshot
	n.observeChannelPromiseActivation(snapshot.ChannelAuthorityPromiseActive)
	if firstSnapshot || changes.nodes {
		members := make([]uint64, 0, len(snapshot.Nodes))
		for _, node := range snapshot.Nodes {
			if controlNodeJoinState(node.JoinState) == control.NodeJoinStateRemoved {
				continue
			}
			for _, role := range node.Roles {
				if role == control.RoleData {
					members = append(members, node.NodeID)
					break
				}
			}
		}
		slices.Sort(members)
		n.mqttStorageMemberIDs = members
	}
	n.snapshot = Snapshot{
		NodeID:         n.cfg.NodeID,
		ControllerLead: snapshot.ControllerID,
		StateRevision:  snapshot.Revision,
		RoutesReady:    ready && n.router != nil && n.router.Table() != nil,
		SlotsReady:     ready && slotsReady,
		ChannelsReady:  ready && n.channels != nil,
		SlotCount:      uint32(len(snapshot.Slots)),
		HashSlotCount:  snapshot.HashSlots.Count,
	}
	n.mu.Unlock()
	n.publishPreferredLeaderIntent(snapshot)
	if observer := n.cfg.Control.SnapshotObserver; observer != nil {
		if ro, ok := observer.(readOnlyControlSnapshotObserver); ok && ro.ReadOnlyControlSnapshotObserver() {
			observer.ObserveControlSnapshot(storedSnapshot)
		} else {
			observer.ObserveControlSnapshot(storedSnapshot.Clone())
		}
	}
	// Task progress writes can wait on Controller Raft or another reconciliation.
	// Publish reconciled routes, Slot readiness and committed health first so
	// those side effects cannot hide current placement eligibility from readers.
	if n.tasks != nil && (firstSnapshot || changes.tasks || changes.slots) {
		if n.started.Load() {
			n.requestTaskReconcile()
		} else {
			// Initial startup still verifies synchronous task setup before the
			// background owner and foreground admission exist.
			if err := n.reconcileTasks(ctx, snapshot); err != nil {
				return err
			}
		}
	}
	return nil
}

func (n *Node) refreshControlSnapshot(ctx context.Context) error {
	if n == nil || n.control == nil {
		return nil
	}
	if fast, ok := n.control.(controlSnapshotPresenceReuseSource); ok {
		n.mu.RLock()
		lastSeq := n.controlPresenceSeq
		n.mu.RUnlock()
		snapshot, seq, reused, err := fast.LocalSnapshotIfPresenceUnchanged(ctx, lastSeq)
		if err != nil {
			return err
		}
		if emptyControlSnapshot(snapshot) {
			return nil
		}
		if reused {
			matched, err := n.applyOwnedSnapshotReusingPresence(ctx, snapshot, seq)
			if matched {
				return err
			}
			// controlPresenceSeq changed concurrently; fall through to a full LocalSnapshot.
		} else {
			if err := snapshot.Validate(); err != nil {
				return err
			}
			return n.applyOwnedSnapshotWithPresenceSeq(ctx, snapshot, seq)
		}
	}
	snapshot, err := n.control.LocalSnapshot(ctx)
	if err != nil {
		return err
	}
	if emptyControlSnapshot(snapshot) {
		return nil
	}
	if err := snapshot.Validate(); err != nil {
		return err
	}
	return n.applyOwnedSnapshot(ctx, snapshot)
}

func (n *Node) reconcileTasks(ctx context.Context, snapshot control.Snapshot) error {
	if n == nil || n.tasks == nil {
		return nil
	}
	n.taskReconcileMu.Lock()
	defer n.taskReconcileMu.Unlock()
	err := n.tasks.Reconcile(ctx, snapshot)
	if retryableTaskReconcileError(err) {
		return nil
	}
	return err
}

func (n *Node) recordTaskReconcileError(phase string, err error) {
	if n == nil || err == nil {
		return
	}
	n.mu.Lock()
	n.snapshot.LastTaskReconcileError = fmt.Sprintf("%s: %v", phase, err)
	n.mu.Unlock()
}

func (n *Node) clearTaskReconcileError() {
	if n == nil {
		return
	}
	n.mu.Lock()
	n.snapshot.LastTaskReconcileError = ""
	n.mu.Unlock()
}

func retryableTaskReconcileError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, controller.ErrNotLeader) || errors.Is(err, controller.ErrNotStarted) {
		return true
	}
	var remoteErr transport.RemoteError
	if errors.As(err, &remoteErr) {
		return strings.Contains(remoteErr.Message, controller.ErrNotLeader.Error()) ||
			strings.Contains(remoteErr.Message, controller.ErrNotStarted.Error())
	}
	return false
}

type routeAuthorityKey struct {
	slotID       uint32
	leaderNodeID uint64
	leaderTerm   uint64
	configEpoch  uint64
	revision     uint64
}

func routeAuthorityFromTable(table *routing.Table, hashSlot uint16) (routeAuthorityKey, bool) {
	if table == nil || int(hashSlot) >= len(table.HashToSlot) {
		return routeAuthorityKey{}, false
	}
	slotID := table.HashToSlot[int(hashSlot)]
	if slotID == 0 {
		return routeAuthorityKey{}, false
	}
	return routeAuthorityKey{slotID: slotID, leaderNodeID: table.SlotLeaders[slotID], leaderTerm: table.SlotLeaderTerms[slotID], configEpoch: table.SlotConfigEpochs[slotID], revision: table.Revision}, true
}

func activeDataNodeIDs(nodes []control.Node) []uint64 {
	out := make([]uint64, 0, len(nodes))
	for _, node := range nodes {
		if !control.NodeSchedulableForPlacement(node) {
			continue
		}
		out = append(out, node.NodeID)
	}
	slices.Sort(out)
	return out
}

func controlNodeJoinState(state control.NodeJoinState) control.NodeJoinState {
	if state == "" {
		return control.NodeJoinStateActive
	}
	return state
}

func discoveryNodes(nodes []control.Node) []clusternet.NodeAddress {
	out := make([]clusternet.NodeAddress, 0, len(nodes))
	for _, node := range nodes {
		out = append(out, clusternet.NodeAddress{NodeID: node.NodeID, Addr: node.Addr})
	}
	return out
}

func (n *Node) discoveryNodesForSnapshot(nodes []control.Node) []clusternet.NodeAddress {
	out := discoveryNodes(nodes)
	if n != nil && n.cfg.seedJoinMode() {
		out = append(out, seedJoinDiscoveryNodes(n.cfg.Join.Seeds)...)
	}
	return out
}

func controlVoterNodes(voters []ControlVoter) []clusternet.NodeAddress {
	out := make([]clusternet.NodeAddress, 0, len(voters))
	for _, voter := range voters {
		out = append(out, clusternet.NodeAddress{NodeID: voter.NodeID, Addr: voter.Addr})
	}
	return out
}

func seedJoinDiscoveryNodes(seeds []string) []clusternet.NodeAddress {
	peers := seedJoinRuntimePeers(seeds)
	out := make([]clusternet.NodeAddress, 0, len(peers))
	for _, peer := range peers {
		out = append(out, clusternet.NodeAddress{NodeID: peer.NodeID, Addr: peer.Addr})
	}
	return out
}

func runtimeVoters(voters []ControlVoter) []control.RuntimeVoter {
	out := make([]control.RuntimeVoter, 0, len(voters))
	for _, voter := range voters {
		out = append(out, control.RuntimeVoter{NodeID: voter.NodeID, Addr: voter.Addr})
	}
	return out
}

func seedJoinRuntimePeers(seeds []string) []control.RuntimeVoter {
	out := make([]control.RuntimeVoter, 0, len(seeds))
	seen := make(map[string]struct{}, len(seeds))
	for _, seed := range seeds {
		addr := strings.TrimSpace(seed)
		if addr == "" {
			continue
		}
		if _, ok := seen[addr]; ok {
			continue
		}
		seen[addr] = struct{}{}
		out = append(out, control.RuntimeVoter{NodeID: seedJoinPeerNodeID(len(out)), Addr: addr})
	}
	return out
}

func seedJoinPeerNodeID(index int) uint64 {
	return ^uint64(0) - uint64(index)
}

func (n *Node) markChannelsReady(ready bool) {
	if n == nil {
		return
	}
	n.mu.Lock()
	n.snapshot.NodeID = n.cfg.NodeID
	n.snapshot.ChannelsReady = ready
	n.mu.Unlock()
}

func convertRoute(route routing.Route, err error) (Route, error) {
	if err != nil {
		return Route{}, mapRouteError(err)
	}
	// Router lookup methods already return a freshly cloned Peers slice.
	return Route{HashSlot: route.HashSlot, SlotID: route.SlotID, Leader: route.Leader, LeaderTerm: route.LeaderTerm, ConfigEpoch: route.ConfigEpoch, PreferredLeader: route.PreferredLeader, Peers: route.Peers, Revision: route.Revision}, nil
}

func mapRouteError(err error) error {
	switch {
	case errors.Is(err, routing.ErrRouteNotReady):
		return fmt.Errorf("%w: %w", ErrRouteNotReady, err)
	case errors.Is(err, routing.ErrNoSlotLeader):
		return fmt.Errorf("%w: %w", ErrNoSlotLeader, err)
	case errors.Is(err, routing.ErrRouteMismatch):
		return fmt.Errorf("%w: %w", ErrRouteNotReady, err)
	default:
		return err
	}
}

func (n *Node) ensureForeground() error {
	if n == nil {
		return ErrNotStarted
	}
	if n.stopping.Load() {
		return ErrStopping
	}
	if !n.started.Load() {
		return ErrNotStarted
	}
	if n.maintenance.Load() {
		return ErrMaintenance
	}
	return nil
}

func (n *Node) enterWriteAdmission() error {
	if n == nil {
		return ErrNotStarted
	}
	n.maintenanceAdmissionMu.RLock()
	if n.maintenance.Load() {
		n.maintenanceAdmissionMu.RUnlock()
		return ErrMaintenance
	}
	return nil
}

func (n *Node) leaveWriteAdmission() {
	n.maintenanceAdmissionMu.RUnlock()
}

func (n *Node) acquireWriteAdmission() (func(), error) {
	if err := n.enterWriteAdmission(); err != nil {
		return nil, err
	}
	if fn := n.releaseWriteAdmissionFn; fn != nil {
		return fn, nil
	}
	return n.maintenanceAdmissionMu.RUnlock, nil
}

func (n *Node) setMaintenance(enabled bool) {
	if n == nil {
		return
	}
	changed := n.maintenance.Load() != enabled
	if !changed {
		return
	}
	if enabled && n.cfg.MaintenanceObserver != nil {
		// Close app entries and drain already-admitted work before the cluster
		// fence rejects the internal writes required by that drain.
		n.cfg.MaintenanceObserver.RestoreMaintenanceChanged(true)
	}
	n.maintenanceAdmissionMu.Lock()
	n.maintenance.Store(enabled)
	n.invalidateWriteProbeProof()
	n.channelDataPlaneLease.setMaintenance(enabled)
	n.maintenanceAdmissionMu.Unlock()
	if !enabled && n.cfg.MaintenanceObserver != nil {
		n.cfg.MaintenanceObserver.RestoreMaintenanceChanged(false)
	}
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}
