package online

import (
	"sync"
	"sync/atomic"
)

const (
	defaultShardCount   = 32
	fastHashSlotBuckets = 256
)

// Registry stores owner-local gateway session routes in sharded indexes.
type Registry struct {
	shards         []registryShard
	nextDrainShard atomic.Uint64
	// dirtyCount tracks the total number of dirty session IDs across all shards
	// so idle DrainTouched ticks return without locking shards or allocating.
	dirtyCount atomic.Int64
	// fastSlots caches the standard 256 hash slots without sync.Map boxing.
	fastSlots [fastHashSlotBuckets]atomic.Pointer[ownerSlot]
	// slots retains overflow hash slots (>= 256) when custom slot counts are used.
	slots      sync.Map
	pageBudget slotPageBudget
}

type registryShard struct {
	mu        sync.RWMutex
	bySession map[uint64]LocalSession
	// activeByUID supports bounded reconstruction without scanning every session.
	activeByUID map[string]map[uint64]struct{}
	dirtyIDs    map[uint64]struct{}
	dirtyOrder  []uint64
	dirtyHead   int
}

// NewRegistry creates an owner-local online registry.
func NewRegistry(opts RegistryOptions) *Registry {
	shardCount := opts.ShardCount
	if shardCount <= 0 {
		shardCount = defaultShardCount
	}
	reg := &Registry{
		shards: make([]registryShard, shardCount),
	}
	reg.pageBudget.maxRows = opts.SlotPageMaxRows
	if reg.pageBudget.maxRows <= 0 {
		reg.pageBudget.maxRows = 196608
	}
	reg.pageBudget.maxBytes = opts.SlotPageMaxBytes
	if reg.pageBudget.maxBytes <= 0 {
		reg.pageBudget.maxBytes = 128 << 20
	}
	for i := range reg.shards {
		reg.shards[i].bySession = make(map[uint64]LocalSession)
		reg.shards[i].activeByUID = make(map[string]map[uint64]struct{})
		reg.shards[i].dirtyIDs = make(map[uint64]struct{})
	}
	return reg
}

// RegisterPending indexes a newly accepted session before it is route-active.
func (r *Registry) RegisterPending(session LocalSession) error {
	route := session.Route
	if route.UID == "" || route.SessionID == 0 {
		return ErrInvalidConnection
	}
	if route.LastActivityUnix == 0 {
		route.LastActivityUnix = route.ConnectedUnix
	}
	session.Route = route
	session.State = RouteStatePending

	shard := r.sessionShard(route.SessionID)
	for {
		shard.mu.RLock()
		old, existed := shard.bySession[route.SessionID]
		shard.mu.RUnlock()
		firstID, secondID := route.HashSlot, route.HashSlot
		if existed {
			firstID = min(firstID, old.Route.HashSlot)
			secondID = max(secondID, old.Route.HashSlot)
		}
		first, second := r.slot(firstID), r.slot(secondID)
		first.mu.Lock()
		if second != first {
			second.mu.Lock()
		}
		shard.mu.Lock()
		current, found := shard.bySession[route.SessionID]
		if found && current.Route.HashSlot != firstID && current.Route.HashSlot != secondID {
			shard.mu.Unlock()
			if second != first {
				second.mu.Unlock()
			}
			first.mu.Unlock()
			continue
		}
		if found {
			shard.removeActiveUID(current)
			if current.Route.HashSlot == firstID {
				first.active.Delete(route.SessionID)
			} else {
				second.active.Delete(route.SessionID)
			}
		}
		r.clearDirtyLocked(shard, route.SessionID)
		shard.bySession[route.SessionID] = session
		shard.mu.Unlock()
		if second != first {
			second.mu.Unlock()
		}
		first.mu.Unlock()
		return nil
	}
}

// MarkActive promotes a pending session into the active route index.
func (r *Registry) MarkActive(sessionID uint64) error {
	slot, shard, session, ok := r.lockSessionSlot(sessionID)
	if !ok {
		return ErrConnectionNotFound
	}
	defer slot.mu.Unlock()
	defer shard.mu.Unlock()
	if session.State == RouteStateActive {
		return nil
	}
	if slot.claim.Generation != 0 {
		return ErrStaleActivation
	}
	r.activateLocked(slot, shard, session)
	return nil
}

// MarkClosingAndUnregister removes a session from local indexes and returns a closing copy.
func (r *Registry) MarkClosingAndUnregister(sessionID uint64) (OwnerRoute, bool) {
	slot, shard, session, ok := r.lockSessionSlot(sessionID)
	if !ok {
		return OwnerRoute{}, false
	}
	defer slot.mu.Unlock()
	defer shard.mu.Unlock()
	shard.removeActiveUID(session)
	slot.active.Delete(sessionID)
	delete(shard.bySession, sessionID)
	r.clearDirtyLocked(shard, sessionID)
	session.State = RouteStateClosing
	return session.Route, true
}

// Route returns a copy of the registered route projection by session ID.
func (r *Registry) Route(sessionID uint64) (OwnerRoute, bool) {
	shard := r.sessionShard(sessionID)
	shard.mu.RLock()
	defer shard.mu.RUnlock()

	session, ok := shard.bySession[sessionID]
	if !ok {
		return OwnerRoute{}, false
	}
	return session.Route, true
}

// LocalSession returns the concrete local session record by session ID.
func (r *Registry) LocalSession(sessionID uint64) (LocalSession, bool) {
	shard := r.sessionShard(sessionID)
	shard.mu.RLock()
	defer shard.mu.RUnlock()

	session, ok := shard.bySession[sessionID]
	return session, ok
}

// RangeLocalSessions visits copies of owner-local session records without
// allocating an inventory-sized slice. Returning false stops the traversal.
// The visitor must not mutate this Registry because one shard read lock is held
// while its records are visited.
func (r *Registry) RangeLocalSessions(visit func(LocalSession) bool) {
	if r == nil || visit == nil {
		return
	}
	for i := range r.shards {
		shard := &r.shards[i]
		shard.mu.RLock()
		keepGoing := true
		for _, session := range shard.bySession {
			if !visit(session) {
				keepGoing = false
				break
			}
		}
		shard.mu.RUnlock()
		if !keepGoing {
			return
		}
	}
}

// LocalSessionsByUID returns copies of local sessions currently indexed for uid.
func (r *Registry) LocalSessionsByUID(uid string) []LocalSession {
	if r == nil || uid == "" {
		return nil
	}
	var out []LocalSession
	for i := range r.shards {
		shard := &r.shards[i]
		shard.mu.RLock()
		for _, session := range shard.bySession {
			if session.Route.UID == uid {
				out = append(out, session)
			}
		}
		shard.mu.RUnlock()
	}
	return out
}

// LocalSessions returns copies of all owner-local session records.
func (r *Registry) LocalSessions() []LocalSession {
	if r == nil {
		return nil
	}
	out := make([]LocalSession, 0)
	for i := range r.shards {
		shard := &r.shards[i]
		shard.mu.RLock()
		for _, session := range shard.bySession {
			out = append(out, session)
		}
		shard.mu.RUnlock()
	}
	return out
}

// MarkTouched records owner-observed client activity on an active route.
func (r *Registry) MarkTouched(sessionID uint64, activityUnix int64) (OwnerRoute, bool) {
	shard := r.sessionShard(sessionID)
	shard.mu.RLock()
	sample, ok := shard.bySession[sessionID]
	if !ok || sample.State != RouteStateActive {
		shard.mu.RUnlock()
		return OwnerRoute{}, false
	}
	if activityUnix <= sample.Route.LastActivityUnix {
		if _, dirty := shard.dirtyIDs[sessionID]; dirty {
			shard.mu.RUnlock()
			return sample.Route, true
		}
		shard.mu.RUnlock()

		shard.mu.Lock()
		current, ok := shard.bySession[sessionID]
		if !ok || current.State != RouteStateActive {
			shard.mu.Unlock()
			return OwnerRoute{}, false
		}
		if activityUnix <= current.Route.LastActivityUnix {
			r.markDirtyLocked(shard, sessionID)
			route := current.Route
			shard.mu.Unlock()
			return route, true
		}
		shard.mu.Unlock()
	} else {
		shard.mu.RUnlock()
	}

	slot, shard, session, ok := r.lockSessionSlot(sessionID)
	if !ok {
		return OwnerRoute{}, false
	}
	defer slot.mu.Unlock()
	defer shard.mu.Unlock()
	if session.State != RouteStateActive {
		return OwnerRoute{}, false
	}
	if activityUnix > session.Route.LastActivityUnix {
		session.Route.LastActivityUnix = activityUnix
		shard.bySession[sessionID] = session
		slot.active.ReplaceOrInsert(sessionID, session.Route)
	}
	r.markDirtyLocked(shard, sessionID)
	return session.Route, true
}

// DrainTouched returns up to limit dirty active routes and clears their dirty markers.
func (r *Registry) DrainTouched(limit int) []OwnerRoute {
	if limit <= 0 {
		return nil
	}
	dirty := r.dirtyCount.Load()
	if dirty <= 0 {
		return nil
	}
	capHint := limit
	if dirty < int64(capHint) {
		capHint = int(dirty)
	}
	batch := make([]OwnerRoute, 0, capHint)
	shardCount := len(r.shards)
	start := int(r.nextDrainShard.Add(1)-1) % shardCount
	for offset := 0; offset < shardCount; offset++ {
		if len(batch) == limit {
			break
		}
		shard := &r.shards[(start+offset)%shardCount]
		shard.mu.Lock()
		var removed int64
		batch, removed = shard.drainDirtyLocked(batch, limit-len(batch))
		shard.mu.Unlock()
		if removed > 0 {
			r.dirtyCount.Add(-removed)
		}
	}
	if len(batch) == 0 {
		return nil
	}
	return batch
}

// RequeueTouched marks still-current active routes dirty after a failed authority touch batch.
func (r *Registry) RequeueTouched(routes []OwnerRoute) {
	for _, drained := range routes {
		slot, shard, current, ok := r.lockSessionSlot(drained.SessionID)
		if !ok {
			continue
		}
		if current.State == RouteStateActive && sameRoute(current.Route, drained) {
			if drained.LastActivityUnix > current.Route.LastActivityUnix {
				current.Route.LastActivityUnix = drained.LastActivityUnix
				shard.bySession[current.Route.SessionID] = current
				slot.active.ReplaceOrInsert(current.Route.SessionID, current.Route)
			}
			r.markDirtyLocked(shard, current.Route.SessionID)
		}
		shard.mu.Unlock()
		slot.mu.Unlock()
	}
}

// Snapshot returns aggregate owner-local route counts without exposing sessions.
func (r *Registry) Snapshot() Snapshot {
	if r == nil {
		return Snapshot{}
	}
	var snap Snapshot
	for i := range r.shards {
		shard := &r.shards[i]
		shard.mu.RLock()
		for _, session := range shard.bySession {
			switch session.State {
			case RouteStatePending:
				snap.Pending++
			case RouteStateActive:
				snap.Active++
			}
		}
		snap.TouchedDirty += len(shard.dirtyIDs)
		shard.mu.RUnlock()
	}
	return snap
}

func (r *Registry) sessionShard(sessionID uint64) *registryShard {
	return &r.shards[sessionID%uint64(len(r.shards))]
}

func (r *Registry) markDirtyLocked(s *registryShard, sessionID uint64) {
	if _, ok := s.dirtyIDs[sessionID]; ok {
		return
	}
	s.dirtyIDs[sessionID] = struct{}{}
	s.dirtyOrder = append(s.dirtyOrder, sessionID)
	r.dirtyCount.Add(1)
}

func (r *Registry) clearDirtyLocked(s *registryShard, sessionID uint64) {
	if _, ok := s.dirtyIDs[sessionID]; !ok {
		return
	}
	delete(s.dirtyIDs, sessionID)
	r.dirtyCount.Add(-1)
}

func (s *registryShard) drainDirtyLocked(batch []OwnerRoute, remaining int) ([]OwnerRoute, int64) {
	if remaining <= 0 || s.dirtyHead >= len(s.dirtyOrder) {
		return batch, 0
	}
	var removed int64
	for s.dirtyHead < len(s.dirtyOrder) && remaining > 0 {
		sessionID := s.dirtyOrder[s.dirtyHead]
		s.dirtyOrder[s.dirtyHead] = 0
		s.dirtyHead++
		if _, dirty := s.dirtyIDs[sessionID]; !dirty {
			continue
		}
		delete(s.dirtyIDs, sessionID)
		removed++
		session, ok := s.bySession[sessionID]
		if ok && session.State == RouteStateActive {
			batch = append(batch, session.Route)
			remaining--
		}
	}
	if s.dirtyHead >= len(s.dirtyOrder) {
		s.dirtyOrder = s.dirtyOrder[:0]
		s.dirtyHead = 0
	} else if s.dirtyHead > 64 && s.dirtyHead*2 >= len(s.dirtyOrder) {
		n := copy(s.dirtyOrder, s.dirtyOrder[s.dirtyHead:])
		clear(s.dirtyOrder[n:])
		s.dirtyOrder = s.dirtyOrder[:n]
		s.dirtyHead = 0
	}
	return batch, removed
}

func sameRoute(a, b OwnerRoute) bool {
	return a.UID == b.UID &&
		a.SessionID == b.SessionID &&
		a.OwnerNodeID == b.OwnerNodeID &&
		a.OwnerBootID == b.OwnerBootID &&
		a.OwnerSeq == b.OwnerSeq
}

// EnableMessageUpdates records capability only for the authenticated active
// session. It is removed automatically when the session unregisters.
func (r *Registry) EnableMessageUpdates(uid string, sessionID uint64, enabled bool) error {
	if r == nil {
		return ErrConnectionNotFound
	}
	shard := r.sessionShard(sessionID)
	shard.mu.Lock()
	defer shard.mu.Unlock()
	session, ok := shard.bySession[sessionID]
	if !ok || session.Route.UID != uid || session.State != RouteStateActive {
		return ErrConnectionNotFound
	}
	session.MessageUpdates = enabled
	shard.bySession[sessionID] = session
	return nil
}
