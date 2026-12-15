package controller

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	controllerraft "github.com/WuKongIM/WuKongIM/pkg/controller/raft"
	"github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

func (r *Runtime) startRefreshLoop() {
	if r.refreshCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.refreshCancel = cancel
	r.refreshWG.Add(1)
	goroutine.SafeGo(r.cfg.Goroutines, goroutine.TaskControllerRefresh, func() {
		defer r.refreshWG.Done()
		interval := r.cfg.TickInterval * 5
		if interval <= 0 {
			interval = 100 * time.Millisecond
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = r.controlTick(ctx)
			}
		}
	})
}

// controlTick keeps bootstrap progress and local watcher state moving without bypassing Raft semantics.
func (r *Runtime) controlTick(ctx context.Context) error {
	if r.syncClient != nil {
		return r.syncTick(ctx)
	}
	if r.sm == nil || r.server == nil {
		return nil
	}
	meta := r.sm.Metadata()
	if meta.Revision == 0 {
		if r.cfg.AllowBootstrap && r.isLocalLeader() {
			if err := r.raftService().Propose(ctx, r.initCommand()); err != nil && !errors.Is(err, controllerraft.ErrNotLeader) {
				return err
			}
		}
		return nil
	}
	if meta.SlotCount < int(r.cfg.InitialSlotCount) {
		if r.isLocalLeader() {
			if err := r.server.TickPlanner(ctx); err != nil && !errors.Is(err, controllerraft.ErrNotLeader) {
				return err
			}
		}
		return nil
	}
	return r.publishIfChangedMeta(ctx, meta.Revision, meta.Checksum)
}

func (r *Runtime) syncTick(ctx context.Context) error {
	if r.server == nil {
		return nil
	}
	if err := r.server.SyncOnce(ctx); err != nil {
		return err
	}
	st := r.server.LocalState()
	r.mu.RLock()
	currentRevision := r.state.Revision
	currentChecksum := r.state.Checksum
	r.mu.RUnlock()
	if currentRevision == st.Revision && currentChecksum == st.Checksum {
		return nil
	}
	return r.publishState(st)
}

func (r *Runtime) publishIfChanged(ctx context.Context, revision uint64) error {
	return r.publishIfChangedMeta(ctx, revision, r.sm.Metadata().Checksum)
}

func (r *Runtime) publishIfChangedMeta(ctx context.Context, revision uint64, checksum string) error {
	r.mu.RLock()
	currentRevision := r.state.Revision
	currentChecksum := r.state.Checksum
	r.mu.RUnlock()
	if currentRevision == revision && currentChecksum == checksum {
		return nil
	}
	return r.publishFromState(ctx)
}

func (r *Runtime) publishFromState(ctx context.Context) error {
	r.mu.RLock()
	lastSMSeq := r.smPresenceSeq
	prevRTSeq := r.presenceSeq
	prevPresence := r.state.Presence
	r.mu.RUnlock()

	st, smSeq, smHSSeq, reused := r.sm.SnapshotForRuntimeSeqs(ctx, lastSMSeq)
	if reused {
		// r.state.Presence is exclusively owned by Runtime and never mutated in place.
		st.Presence = prevPresence
		if err := st.Validate(); err != nil {
			return err
		}
		r.mu.Lock()
		if r.smPresenceSeq == smSeq && r.presenceSeq == prevRTSeq {
			if r.smHashSlotsSeq == 0 || smHSSeq != r.smHashSlotsSeq {
				r.hashSlotsSeq++
				r.smHashSlotsSeq = smHSSeq
			}
			r.state = st
			r.signalWatchWake()
			if r.shouldPublishStateEvents() {
				publishLatestStateEvent(r.watch, st)
			}
			r.mu.Unlock()
			return nil
		}
		r.mu.Unlock()
		// A concurrent non-health publication raced; fall back to a full snapshot.
		st, smSeq, smHSSeq, _ = r.sm.SnapshotForRuntimeSeqs(ctx, 0)
	}
	if err := st.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	r.presenceSeq++
	r.smPresenceSeq = smSeq
	if r.smHashSlotsSeq == 0 || smHSSeq != r.smHashSlotsSeq {
		r.hashSlotsSeq++
		r.smHashSlotsSeq = smHSSeq
	}
	r.state = st
	r.signalWatchWake()
	if r.shouldPublishStateEvents() {
		publishLatestStateEvent(r.watch, st)
	}
	r.mu.Unlock()
	return nil
}

func (r *Runtime) publishState(st ClusterState) error {
	if err := st.Validate(); err != nil {
		return err
	}
	return r.publishOwnedState(st.Clone())
}

func (r *Runtime) publishOwnedState(owned ClusterState) error {
	if err := owned.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	r.presenceSeq++
	r.smPresenceSeq = 0
	if r.hashSlotsSeq == 0 || !equalHashSlotTable(r.state.HashSlots, owned.HashSlots) {
		r.hashSlotsSeq++
	}
	r.smHashSlotsSeq = 0
	r.state = owned
	r.signalWatchWake()
	if r.shouldPublishStateEvents() {
		publishLatestStateEvent(r.watch, owned)
	}
	r.mu.Unlock()
	return nil
}

func equalHashSlotTable(a, b HashSlotTable) bool {
	return a.Version == b.Version &&
		a.SlotCount == b.SlotCount &&
		slices.Equal(a.Ranges, b.Ranges)
}

func (r *Runtime) shouldPublishStateEvents() bool {
	return !r.wakeWatchObserved.Load() || r.watchObserved.Load()
}

func (r *Runtime) signalWatchWake() {
	if r.watchWake == nil {
		return
	}
	select {
	case r.watchWake <- struct{}{}:
	default:
	}
}

func publishLatestStateEvent(ch chan StateEvent, st ClusterState) {
	if ch == nil {
		return
	}
	// gofail: var wkControllerStateEventDrop string
	// if gofailDropControllerStateEvent(wkControllerStateEventDrop, st.Revision) { return }
	event := StateEvent{State: st.Clone()}
	select {
	case ch <- event:
		return
	default:
	}
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- event:
	default:
	}
}

func gofailDropControllerStateEvent(raw string, revision uint64) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	if raw == "all" {
		return true
	}
	target, value, ok := strings.Cut(raw, ":")
	if !ok || strings.TrimSpace(target) != "revision" {
		return false
	}
	want, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
	return err == nil && want == revision
}
