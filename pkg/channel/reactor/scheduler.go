package reactor

import (
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// defaultReactorDueDrain bounds maintenance work between mailbox turns.
const defaultReactorDueDrain = 128

type dueKind uint8

const (
	dueAppendFlush dueKind = iota + 1
	dueReplication
	dueLifecycle
	duePendingMeta
	dueLoadedMetaRefresh
	dueColdActivation
)

// dueItem records one scheduled maintenance attempt for a channel.
type dueItem struct {
	key     ch.ChannelKey
	kind    dueKind
	due     time.Time
	version uint64
	index   int
}

type dueSlot struct {
	kind dueKind
	key  ch.ChannelKey
}

// dueScheduler is a concrete typed binary min-heap of channel maintenance work
// ordered by due time without container/heap interface boxing.
type dueScheduler struct {
	items []dueItem
	slots map[dueSlot]int
}

func (s *dueScheduler) push(item dueItem) {
	if item.due.IsZero() {
		item.due = time.Now()
	}
	if s.slots == nil {
		s.slots = make(map[dueSlot]int)
	}
	slot := dueSlot{kind: item.kind, key: item.key}
	if index, ok := s.slots[slot]; ok && index >= 0 && index < len(s.items) {
		item.index = index
		s.items[index] = item
		s.fixAt(index)
		return
	}
	item.index = len(s.items)
	s.items = append(s.items, item)
	s.slots[slot] = item.index
	s.siftUp(item.index)
}

func (s *dueScheduler) popDue(now time.Time) (dueItem, bool) {
	if s == nil || len(s.items) == 0 || now.Before(s.items[0].due) {
		return dueItem{}, false
	}
	return s.removeAt(0), true
}

func (s *dueScheduler) remove(kind dueKind, key ch.ChannelKey) bool {
	if s == nil || s.slots == nil {
		return false
	}
	index, ok := s.slots[dueSlot{kind: kind, key: key}]
	if !ok || index < 0 || index >= len(s.items) {
		return false
	}
	s.removeAt(index)
	return true
}

func (s *dueScheduler) nextWait(now time.Time) time.Duration {
	if s == nil || len(s.items) == 0 {
		return time.Hour
	}
	wait := s.items[0].due.Sub(now)
	if wait < 0 {
		return 0
	}
	return wait
}

func (s dueScheduler) Len() int { return len(s.items) }

func (s *dueScheduler) less(i, j int) bool {
	left := &s.items[i]
	right := &s.items[j]
	if !left.due.Equal(right.due) {
		return left.due.Before(right.due)
	}
	if left.kind != right.kind {
		return left.kind < right.kind
	}
	if left.key != right.key {
		return left.key < right.key
	}
	return left.version < right.version
}

func (s *dueScheduler) swap(i, j int) {
	s.items[i], s.items[j] = s.items[j], s.items[i]
	s.items[i].index = i
	s.items[j].index = j
	if s.slots != nil {
		s.slots[dueSlot{kind: s.items[i].kind, key: s.items[i].key}] = i
		s.slots[dueSlot{kind: s.items[j].kind, key: s.items[j].key}] = j
	}
}

func (s *dueScheduler) siftUp(j int) {
	for {
		i := (j - 1) / 2
		if i == j || !s.less(j, i) {
			break
		}
		s.swap(i, j)
		j = i
	}
}

func (s *dueScheduler) siftDown(i0, n int) bool {
	i := i0
	for {
		j1 := 2*i + 1
		if j1 >= n || j1 < 0 {
			break
		}
		j := j1
		if j2 := j1 + 1; j2 < n && s.less(j2, j1) {
			j = j2
		}
		if !s.less(j, i) {
			break
		}
		s.swap(i, j)
		i = j
	}
	return i > i0
}

func (s *dueScheduler) fixAt(i int) {
	if !s.siftDown(i, len(s.items)) {
		s.siftUp(i)
	}
}

func (s *dueScheduler) removeAt(i int) dueItem {
	n := len(s.items) - 1
	if n != i {
		s.swap(i, n)
		if !s.siftDown(i, n) {
			s.siftUp(i)
		}
	}
	item := s.items[n]
	item.index = -1
	s.items[n] = dueItem{}
	s.items = s.items[:n]
	if s.slots != nil {
		delete(s.slots, dueSlot{kind: item.kind, key: item.key})
	}
	return item
}

func (r *Reactor) processDue(now time.Time) {
	if r == nil {
		return
	}
	for processed := 0; processed < defaultReactorDueDrain; processed++ {
		item, ok := r.due.popDue(now)
		if !ok {
			return
		}
		r.processDueItem(item, now)
	}
}

func (r *Reactor) processDueItem(item dueItem, now time.Time) {
	var started time.Time
	if r != nil && r.cfg.SlowDueThreshold > 0 {
		started = time.Now()
		defer func() { r.observeSlowDue(item.kind, time.Since(started)) }()
	}
	if item.kind == dueLoadedMetaRefresh {
		r.releaseExpiredLoadedMetaRefresh(item.key, item.version, now)
		return
	}
	if item.kind == dueColdActivation {
		r.releaseExpiredColdActivation(item.key, item.version, now)
		return
	}
	rc := r.channels[item.key]
	if rc == nil {
		return
	}
	switch item.kind {
	case dueAppendFlush:
		if item.version != rc.appendFlushDueVersion {
			return
		}
		r.tryFlushAppend(rc, now)
	case dueReplication:
		if item.version != rc.replicationDueVersion {
			return
		}
		r.tickFollowerReplication(rc, now)
	case dueLifecycle:
		if item.version != rc.lifecycleDueVersion {
			return
		}
		r.tickLifecycleController(rc, now)
	case duePendingMeta:
		r.releaseExpiredPendingMeta(item.key, rc, now)
	}
}

func dueKindName(kind dueKind) string {
	switch kind {
	case dueAppendFlush:
		return "dueAppendFlush"
	case dueReplication:
		return "dueReplication"
	case dueLifecycle:
		return "dueLifecycle"
	case duePendingMeta:
		return "duePendingMeta"
	case dueLoadedMetaRefresh:
		return "dueLoadedMetaRefresh"
	case dueColdActivation:
		return "dueColdActivation"
	default:
		return "dueUnknown"
	}
}

func (r *Reactor) scheduleAppendFlushFromState(rc *runtimeChannel) {
	if r == nil || rc == nil || rc.state == nil {
		return
	}
	due, ok := r.nextAppendFlushDue(rc)
	if !ok {
		return
	}
	rc.appendFlushDueVersion++
	r.due.push(dueItem{key: rc.state.Key, kind: dueAppendFlush, due: due, version: rc.appendFlushDueVersion})
}

func (r *Reactor) nextAppendFlushDue(rc *runtimeChannel) (time.Time, bool) {
	if rc == nil || rc.appendInflight != nil || rc.quorumPendingResolving != 0 || len(rc.appendQ.pending) == 0 {
		return time.Time{}, false
	}
	if rc.appendStoreBlocked {
		if rc.appendRetryAt.IsZero() {
			return time.Now(), true
		}
		return rc.appendRetryAt, true
	}
	if rc.appendQ.storeBlocked {
		return time.Time{}, false
	}
	if rc.appendQ.cfg.MaxRecords > 0 && rc.appendQ.records >= rc.appendQ.cfg.MaxRecords {
		return time.Now(), true
	}
	if rc.appendQ.cfg.MaxBytes > 0 && rc.appendQ.bytes >= rc.appendQ.cfg.MaxBytes {
		return time.Now(), true
	}
	if !rc.appendQ.flushDue.IsZero() {
		return rc.appendQ.flushDue, true
	}
	return time.Time{}, false
}

func (r *Reactor) scheduleReplicationFromState(rc *runtimeChannel, now time.Time) {
	if r == nil || r.cfg.QuorumLog != nil || rc == nil || rc.state == nil || rc.state.Role != ch.RoleFollower || rc.state.Status != ch.StatusActive {
		return
	}
	due, ok := r.nextReplicationDue(rc, now)
	if !ok {
		return
	}
	rc.replicationDueVersion++
	r.due.push(dueItem{key: rc.state.Key, kind: dueReplication, due: due, version: rc.replicationDueVersion})
}

func (r *Reactor) nextReplicationDue(rc *runtimeChannel, now time.Time) (time.Time, bool) {
	if r == nil || r.cfg.QuorumLog != nil || rc == nil || rc.state == nil || rc.state.Role != ch.RoleFollower || rc.state.Status != ch.StatusActive {
		return time.Time{}, false
	}
	replication := rc.replication
	if replication.pullInflight || replication.applyOpID != 0 ||
		rc.lifecycle.checkpoint.inflight || rc.lifecycle.stoppedAck.inflight {
		return time.Time{}, false
	}
	if rc.lifecycle.stage == lifecycleFollowerReadyToEvict {
		if !rc.lifecycle.finalCheck.retryAt.IsZero() {
			return rc.lifecycle.finalCheck.retryAt, true
		}
		return now, true
	}
	if rc.lifecycle.followerStop.accepted {
		if rc.lifecycle.stage == lifecycleFollowerCheckpointing {
			if !rc.lifecycle.checkpoint.retryAt.IsZero() {
				return rc.lifecycle.checkpoint.retryAt, true
			}
			return now, true
		}
		if rc.lifecycle.stage == lifecycleFollowerStoppedAcking {
			if !rc.lifecycle.stoppedAck.retryAt.IsZero() {
				return rc.lifecycle.stoppedAck.retryAt, true
			}
			return now, true
		}
		return now, true
	}
	withCommittedCheckpoint := func(due time.Time, ok bool) (time.Time, bool) {
		checkpointDue := rc.committedCheckpointDue
		if rc.committedCheckpointOp != 0 || checkpointDue.IsZero() || rc.state.HW <= rc.state.CheckpointHW {
			return due, ok
		}
		if !ok || due.IsZero() || checkpointDue.Before(due) {
			return checkpointDue, true
		}
		return due, true
	}
	if replication.pendingPull != nil {
		if replication.applyBlocked && !replication.applyRetryAt.IsZero() {
			return withCommittedCheckpoint(replication.applyRetryAt, true)
		}
		return withCommittedCheckpoint(now, true)
	}
	if replication.dirty {
		if !replication.nextPullAt.IsZero() && now.Before(replication.nextPullAt) {
			return withCommittedCheckpoint(replication.nextPullAt, true)
		}
		return withCommittedCheckpoint(now, true)
	}
	if !replication.nextPullAt.IsZero() {
		return withCommittedCheckpoint(replication.nextPullAt, true)
	}
	return withCommittedCheckpoint(time.Time{}, false)
}

func (r *Reactor) scheduleLifecycleFromState(rc *runtimeChannel, now time.Time) {
	if r == nil || rc == nil || rc.state == nil || rc.state.Role != ch.RoleLeader || rc.state.Status != ch.StatusActive {
		return
	}
	due, ok := r.nextLifecycleDue(rc, now)
	if !ok {
		return
	}
	rc.lifecycleDueVersion++
	r.due.push(dueItem{key: rc.state.Key, kind: dueLifecycle, due: due, version: rc.lifecycleDueVersion})
}

func (r *Reactor) schedulePendingMetaDeadline(rc *runtimeChannel) {
	if r == nil || rc == nil || rc.pending == nil || rc.pending.deadline.IsZero() {
		return
	}
	r.due.push(dueItem{key: rc.pending.key, kind: duePendingMeta, due: rc.pending.deadline, version: rc.pending.generation})
}

func (r *Reactor) nextLifecycleDue(rc *runtimeChannel, now time.Time) (time.Time, bool) {
	if rc == nil || rc.state == nil || rc.state.Role != ch.RoleLeader || rc.state.Status != ch.StatusActive {
		return time.Time{}, false
	}
	var due time.Time
	add := func(candidate time.Time) {
		if candidate.IsZero() {
			return
		}
		if due.IsZero() || candidate.Before(due) {
			due = candidate
		}
	}
	if !rc.lifecycle.checkpoint.inflight && !rc.lifecycle.checkpoint.retryAt.IsZero() {
		if now.Before(rc.lifecycle.checkpoint.retryAt) {
			add(rc.lifecycle.checkpoint.retryAt)
		} else {
			rc.lifecycle.checkpoint.retryAt = time.Time{}
		}
	}
	if rc.lifecycle.finalCheck.inflight &&
		!rc.lifecycle.finalCheck.queued &&
		rc.lifecycle.checkpoint.retryAt.IsZero() &&
		rc.state.HW >= rc.state.LEO &&
		r.allFollowersStopped(rc) &&
		!r.hasPendingRuntimeWork(rc) {
		add(now)
	}
	for _, follower := range rc.lifecycle.followers {
		if follower == nil || follower.hint.inflight {
			continue
		}
		add(follower.hint.retryAt)
	}
	idleSince := leaderIdleSince(rc)
	if !idleSince.IsZero() {
		if r.cfg.IdleSlowdownAfter > 0 && now.Before(idleSince.Add(r.cfg.IdleSlowdownAfter)) {
			add(idleSince.Add(r.cfg.IdleSlowdownAfter))
		}
		if now.Before(idleSince.Add(r.cfg.IdleEvictAfter)) {
			add(idleSince.Add(r.cfg.IdleEvictAfter))
		} else if !rc.lifecycle.checkpoint.inflight {
			add(now.Add(r.cfg.IdleEvictCheckInterval))
		}
	}
	if due.IsZero() {
		return time.Time{}, false
	}
	return due, true
}
