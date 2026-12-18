package message

import (
	"sync"
	"sync/atomic"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
)

// Keep the complete append frontier for the expected multi-node hot working
// set while retaining a strict database-wide memory bound.
const defaultChannelWarmCacheEntries = 32 * 1024

// Bound retained encoded bytes as well as entry count for long channel keys.
const defaultChannelWarmKeyBytes = 16 << 20

// Bound retained scalable idempotency filter backing bytes across warm channels.
const defaultChannelWarmFilterBytes = 64 << 20

// Cap idle recycled warm-list nodes so churn stays allocation-free while
// released warm memory remains tightly bounded.
const maxWarmFreeEntries = 256

// Cap idle recycled non-log-exposed channelEntry structs under registry.mu.
const maxEntryFree = 256

// channelWarmState is the bounded, lease-independent append state retained
// after a canonical entry reaches zero references. It never retains a usable
// ChannelLog or a database operation admission.
type channelWarmState struct {
	// appendKeyCache is immutable and bound to this exact key/identity pair.
	appendKeyCache              *appendKeyCache
	key                         ChannelKey
	id                          ChannelID
	leo                         uint64
	loaded                      bool
	idempotencyMembership       idempotencyMembershipFilter
	idempotencyMembershipLoaded bool
	durableProposalTail         *durableProposalTail
	authorityPromise            authorityPromiseCache
	checkpointCache             checkpointCache
	mqttActivationAbsentGen     uint64
	mqttSourceAbsentGen         uint64
	mqttStoragePrepAbsentGen    uint64
	ordinaryIndexProofEpoch     uint64
	retentionRead               *retentionReadState
}

type channelWarmCacheEntry struct {
	key   ChannelKey
	state channelWarmState
	prev  *channelWarmCacheEntry
	next  *channelWarmCacheEntry
}

// channelWarmList is an intrusive doubly-linked LRU list for warm cache entries.
type channelWarmList struct {
	head   *channelWarmCacheEntry
	tail   *channelWarmCacheEntry
	length int
}

func (l *channelWarmList) Len() int {
	return l.length
}

func (l *channelWarmList) front() *channelWarmCacheEntry {
	return l.head
}

func (l *channelWarmList) init() {
	l.head = nil
	l.tail = nil
	l.length = 0
}

func (l *channelWarmList) pushBack(node *channelWarmCacheEntry) {
	node.prev = l.tail
	node.next = nil
	if l.tail != nil {
		l.tail.next = node
	} else {
		l.head = node
	}
	l.tail = node
	l.length++
}

func (l *channelWarmList) remove(node *channelWarmCacheEntry) {
	if node.prev != nil {
		node.prev.next = node.next
	} else {
		l.head = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	} else {
		l.tail = node.prev
	}
	node.prev = nil
	node.next = nil
	l.length--
}

func (l *channelWarmList) moveToBack(node *channelWarmCacheEntry) {
	if node == l.tail {
		return
	}
	l.remove(node)
	l.pushBack(node)
}

// channelRegistry owns one canonical mutable entry per active channel key.
type channelRegistry struct {
	// mu protects the entry map, reference counters, and close condition.
	mu sync.Mutex
	// cond wakes database close when active operations or pins drain.
	cond *sync.Cond
	// closed is the mutex-protected terminal admission state.
	closed bool
	// closing provides a lock-free fast rejection path for new operations.
	closing atomic.Bool
	// entries contains the one canonical mutable entry for each active key.
	entries map[ChannelKey]*channelEntry
	// warmEntries retains bounded append state without retaining a live lease.
	warmEntries map[ChannelKey]*channelWarmCacheEntry
	// warmOrder orders retained state from least to most recently used/reclaimed.
	warmOrder channelWarmList
	// warmFree recycles detached warm cache nodes under mu to avoid heap churn.
	warmFree      *channelWarmCacheEntry
	warmFreeCount int
	// entryFree recycles non-log-exposed channelEntry structs under mu so
	// StoreAppendBatchByKeyInto warm-hit acquisitions avoid per-call allocations.
	entryFree      *channelEntry
	entryFreeCount int
	// maxWarmEntries bounds retained state independently from channel count.
	maxWarmEntries int
	// warmKeyBytes counts encoded key backing arrays in the warm cache only.
	warmKeyBytes int
	// maxWarmKeyBytes bounds extra key retention independently of key length.
	maxWarmKeyBytes int
	// warmFilterBytes counts retained idempotency filter backing arrays in the warm cache only.
	warmFilterBytes int
	// maxWarmFilterBytes bounds retained scalable filter memory across warm channels.
	maxWarmFilterBytes int

	// activeOps counts database operations admitted before close.
	activeOps atomic.Int64

	// outstandingLeases counts caller-owned channel lease references.
	outstandingLeases uint64
	// backgroundPins counts commit-owned canonical entry references.
	backgroundPins uint64
	// acquireTotal counts successful lease acquisitions.
	acquireTotal uint64
	// releaseTotal counts terminal lease releases.
	releaseTotal uint64
	// reclaimTotal counts canonical entries removed at zero references.
	reclaimTotal uint64
}

type channelRegistrySnapshot struct {
	// activeEntries is the number of currently canonicalized channel keys.
	activeEntries int
	// outstandingLeases is the current caller-owned lease count.
	outstandingLeases uint64
	// backgroundPins is the current commit-owned pin count.
	backgroundPins uint64
	// acquireTotal is the cumulative successful acquisition count.
	acquireTotal uint64
	// releaseTotal is the cumulative terminal release count.
	releaseTotal uint64
	// reclaimTotal is the cumulative canonical reclaim count.
	reclaimTotal uint64
}

func newChannelRegistry() *channelRegistry {
	r := &channelRegistry{
		entries:            make(map[ChannelKey]*channelEntry),
		warmEntries:        make(map[ChannelKey]*channelWarmCacheEntry),
		maxWarmEntries:     defaultChannelWarmCacheEntries,
		maxWarmKeyBytes:    defaultChannelWarmKeyBytes,
		maxWarmFilterBytes: defaultChannelWarmFilterBytes,
	}
	r.cond = sync.NewCond(&r.mu)
	return r
}

func (r *channelRegistry) acquire(db *MessageDB, key ChannelKey, id ChannelID) (*ChannelLog, error) {
	entry, err := r.acquireEntryWithMode(db, key, id, true)
	if err != nil {
		return nil, err
	}
	lease := &ChannelLog{channelEntry: entry, registry: r}
	lease.useCond.L = &lease.useMu
	return lease, nil
}

// acquireEntry acquires one counted reference to the canonical channelEntry for
// (key, id) without allocating a standalone ChannelLog lease wrapper. Callers
// must pair every successful call with releaseLease(entry).
func (r *channelRegistry) acquireEntry(db *MessageDB, key ChannelKey, id ChannelID) (*channelEntry, error) {
	return r.acquireEntryWithMode(db, key, id, false)
}

func (r *channelRegistry) acquireEntryWithMode(db *MessageDB, key ChannelKey, id ChannelID, exposeToLog bool) (*channelEntry, error) {
	if r == nil || db == nil || key == "" {
		return nil, dberrors.ErrInvalidArgument
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.closing.Load() || db.engine == nil {
		return nil, dberrors.ErrClosed
	}
	entry := r.entries[key]
	if entry != nil {
		if entry.id != id {
			return nil, dberrors.ErrConflict
		}
		if exposeToLog {
			entry.exposedToLog = true
		}
	} else {
		warm, ok := r.takeWarmStateLocked(key, id)
		entry = r.allocEntryLocked(db, key, id, exposeToLog)
		if ok {
			entry.appendKeyCache = warm.appendKeyCache
			entry.leo.Store(warm.leo)
			entry.loaded.Store(warm.loaded)
			entry.idempotencyMembership = warm.idempotencyMembership
			entry.idempotencyMembershipLoaded = warm.idempotencyMembershipLoaded
			entry.durableProposalTail = warm.durableProposalTail
			entry.authorityPromise = warm.authorityPromise
			entry.checkpointCache = warm.checkpointCache
			entry.mqttActivationAbsentGen.Store(warm.mqttActivationAbsentGen)
			entry.mqttSourceAbsentGen.Store(warm.mqttSourceAbsentGen)
			entry.mqttStoragePrepAbsentGen.Store(warm.mqttStoragePrepAbsentGen)
			entry.ordinaryIndexProofEpoch.Store(warm.ordinaryIndexProofEpoch)
			entry.retentionRead.Store(warm.retentionRead)
		}
		if entry.appendKeyCache == nil {
			entry.appendKeyCache = newAppendKeyCache(key, id)
		}
		r.entries[key] = entry
	}
	entry.refs++
	r.outstandingLeases++
	r.acquireTotal++
	return entry, nil
}

func (r *channelRegistry) allocEntryLocked(db *MessageDB, key ChannelKey, id ChannelID, exposeToLog bool) *channelEntry {
	if !exposeToLog && r.entryFree != nil {
		entry := r.entryFree
		r.entryFree = entry.freeNext
		r.entryFreeCount--
		entry.freeNext = nil
		entry.db = db
		entry.key = key
		entry.id = id
		entry.exposedToLog = false
		return entry
	}
	return &channelEntry{db: db, key: key, id: id, exposedToLog: exposeToLog}
}

func (r *channelRegistry) freeEntryLocked(entry *channelEntry) {
	if entry == nil || entry.exposedToLog || r.closed || r.closing.Load() || r.entryFreeCount >= maxEntryFree {
		return
	}
	entry.db = nil
	entry.key = ""
	entry.id = ChannelID{}
	entry.appendKeyCache = nil
	entry.idempotencyMembership = idempotencyMembershipFilter{}
	entry.idempotencyMembershipLoaded = false
	entry.durableProposalTail = nil
	entry.authorityPromise = authorityPromiseCache{}
	entry.checkpointCache = checkpointCache{}
	entry.mqttActivationAbsentGen.Store(0)
	entry.mqttSourceAbsentGen.Store(0)
	entry.mqttStoragePrepAbsentGen.Store(0)
	entry.ordinaryIndexProofEpoch.Store(0)
	entry.retentionRead.Store(nil)
	entry.leo.Store(0)
	entry.loaded.Store(false)
	entry.detached.Store(false)
	entry.refs = 0
	entry.exposedToLog = false
	entry.freeNext = r.entryFree
	r.entryFree = entry
	r.entryFreeCount++
}

func (r *channelRegistry) releaseLease(entry *channelEntry) {
	if r == nil || entry == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry.refs == 0 {
		return
	}
	entry.refs--
	if r.outstandingLeases > 0 {
		r.outstandingLeases--
	}
	r.releaseTotal++
	r.reclaimLocked(entry)
}

func (r *channelRegistry) retainPin(entry *channelEntry) error {
	if r == nil || entry == nil {
		return dberrors.ErrClosed
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.closing.Load() || entry.detached.Load() || r.entries[entry.key] != entry {
		return dberrors.ErrClosed
	}
	entry.refs++
	r.backgroundPins++
	return nil
}

func (r *channelRegistry) releasePin(entry *channelEntry) {
	if r == nil || entry == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry.refs == 0 || r.backgroundPins == 0 {
		return
	}
	entry.refs--
	r.backgroundPins--
	r.reclaimLocked(entry)
	if r.backgroundPins == 0 {
		r.cond.Broadcast()
	}
}

func (r *channelRegistry) reclaimLocked(entry *channelEntry) {
	if entry.refs != 0 || r.entries[entry.key] != entry {
		return
	}
	delete(r.entries, entry.key)
	r.retainWarmLocked(entry)
	r.reclaimTotal++
	if !entry.exposedToLog && !r.closed && !r.closing.Load() && r.entryFreeCount < maxEntryFree {
		r.freeEntryLocked(entry)
		return
	}
	entry.detached.Store(true)
}

func (r *channelRegistry) takeWarmLocked(key ChannelKey, id ChannelID) (*channelWarmState, error) {
	state, ok := r.takeWarmStateLocked(key, id)
	if !ok {
		return nil, nil
	}
	return &state, nil
}

func (r *channelRegistry) takeWarmStateLocked(key ChannelKey, id ChannelID) (channelWarmState, bool) {
	cached := r.warmEntries[key]
	if cached == nil {
		return channelWarmState{}, false
	}
	if cached.state.id != id {
		// A key reused with another durable identity must not inherit append
		// state from the previous zero-reference generation.
		r.removeWarmLocked(cached)
		return channelWarmState{}, false
	}
	state := cached.state
	r.removeWarmLocked(cached)
	return state, true
}

func (r *channelRegistry) allocWarmNodeLocked() *channelWarmCacheEntry {
	if node := r.warmFree; node != nil {
		r.warmFree = node.next
		r.warmFreeCount--
		node.next = nil
		return node
	}
	return &channelWarmCacheEntry{}
}

func (r *channelRegistry) freeWarmNodeLocked(node *channelWarmCacheEntry) {
	if node == nil {
		return
	}
	// Clear references before recycling or dropping so retired state is GC-eligible.
	*node = channelWarmCacheEntry{}
	if r.warmFreeCount >= maxWarmFreeEntries {
		return
	}
	node.next = r.warmFree
	r.warmFree = node
	r.warmFreeCount++
}

func (r *channelRegistry) retainWarmLocked(entry *channelEntry) {
	if r.maxWarmEntries <= 0 {
		return
	}
	if existing := r.warmEntries[entry.key]; existing != nil {
		r.removeWarmLocked(existing)
	}
	node := r.allocWarmNodeLocked()
	node.key = entry.key
	node.state = channelWarmState{
		appendKeyCache:              entry.appendKeyCache,
		key:                         entry.key,
		id:                          entry.id,
		leo:                         entry.leo.Load(),
		loaded:                      entry.loaded.Load(),
		idempotencyMembership:       entry.idempotencyMembership,
		idempotencyMembershipLoaded: entry.idempotencyMembershipLoaded,
		durableProposalTail:         entry.durableProposalTail,
		authorityPromise:            entry.authorityPromise,
		checkpointCache:             entry.checkpointCache,
		mqttActivationAbsentGen:     entry.mqttActivationAbsentGen.Load(),
		mqttSourceAbsentGen:         entry.mqttSourceAbsentGen.Load(),
		mqttStoragePrepAbsentGen:    entry.mqttStoragePrepAbsentGen.Load(),
		ordinaryIndexProofEpoch:     entry.ordinaryIndexProofEpoch.Load(),
		retentionRead:               entry.retentionRead.Load(),
	}
	entry.idempotencyMembership = idempotencyMembershipFilter{}
	entry.idempotencyMembershipLoaded = false
	entry.durableProposalTail = nil
	r.warmOrder.pushBack(node)
	r.warmEntries[entry.key] = node
	r.warmKeyBytes += node.state.appendKeyCache.retainedBytes()
	r.warmFilterBytes += node.state.idempotencyMembership.retainedBytes()
	for len(r.warmEntries) > r.maxWarmEntries || r.warmKeyBytes > r.maxWarmKeyBytes || r.warmFilterBytes > r.maxWarmFilterBytes {
		oldest := r.warmOrder.front()
		if oldest == nil {
			break
		}
		r.removeWarmLocked(oldest)
	}
}

// removeWarmLocked keeps byte accounting aligned with identity replacement,
// acquisition, explicit invalidation and LRU eviction under the registry lock.
func (r *channelRegistry) removeWarmLocked(node *channelWarmCacheEntry) {
	r.warmKeyBytes -= node.state.appendKeyCache.retainedBytes()
	r.warmFilterBytes -= node.state.idempotencyMembership.retainedBytes()
	delete(r.warmEntries, node.key)
	r.warmOrder.remove(node)
	r.freeWarmNodeLocked(node)
}

func (r *channelRegistry) invalidateWarm(key ChannelKey) {
	if r == nil || key == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	node := r.warmEntries[key]
	if node == nil {
		return
	}
	r.removeWarmLocked(node)
}

// isMQTTProtectionAbsent reports whether key is currently tracked in the active
// or warm registry with both MQTT activation (system ID 13) and MQTT source
// (system ID 12) proved absent at generation without acquiring a lease.
func (r *channelRegistry) isMQTTProtectionAbsent(key ChannelKey, generation uint64) bool {
	if r == nil || key == "" {
		return false
	}
	want := generation + 1
	r.mu.Lock()
	if entry := r.entries[key]; entry != nil {
		absent := entry.mqttActivationAbsentGen.Load() == want && entry.mqttSourceAbsentGen.Load() == want
		r.mu.Unlock()
		return absent
	}
	if node := r.warmEntries[key]; node != nil {
		absent := node.state.mqttActivationAbsentGen == want && node.state.mqttSourceAbsentGen == want
		r.mu.Unlock()
		return absent
	}
	r.mu.Unlock()
	return false
}

// markMQTTProtectionAbsentIfTracked records activation and source absence for
// an already-tracked active or warm channel without creating a new entry or
// acquiring a lease.
func (r *channelRegistry) markMQTTProtectionAbsentIfTracked(key ChannelKey, generation uint64) {
	if r == nil || key == "" {
		return
	}
	want := generation + 1
	r.mu.Lock()
	if entry := r.entries[key]; entry != nil {
		entry.mqttActivationAbsentGen.Store(want)
		entry.mqttSourceAbsentGen.Store(want)
	} else if node := r.warmEntries[key]; node != nil {
		node.state.mqttActivationAbsentGen = want
		node.state.mqttSourceAbsentGen = want
	}
	r.mu.Unlock()
}

func (r *channelRegistry) beginClose() {
	if r == nil {
		return
	}
	r.closing.Store(true)
	r.mu.Lock()
	r.closed = true
	r.cond.Broadcast()
	r.mu.Unlock()
}

func (r *channelRegistry) beginOperation() bool {
	if r == nil || r.closing.Load() {
		return false
	}
	r.activeOps.Add(1)
	if r.closing.Load() {
		r.endOperation()
		return false
	}
	return true
}

func (r *channelRegistry) endOperation() {
	if r == nil {
		return
	}
	if r.activeOps.Add(-1) == 0 && r.closing.Load() {
		r.mu.Lock()
		r.cond.Broadcast()
		r.mu.Unlock()
	}
}

func (r *channelRegistry) waitForDrain() {
	if r == nil {
		return
	}
	r.mu.Lock()
	for r.activeOps.Load() != 0 || r.backgroundPins != 0 {
		r.cond.Wait()
	}
	r.mu.Unlock()
}

func (r *channelRegistry) detachEntries() {
	if r == nil {
		return
	}
	r.mu.Lock()
	for _, entry := range r.entries {
		entry.detached.Store(true)
	}
	r.entries = make(map[ChannelKey]*channelEntry)
	r.warmEntries = make(map[ChannelKey]*channelWarmCacheEntry)
	r.warmOrder.init()
	r.warmFree = nil
	r.warmFreeCount = 0
	r.entryFree = nil
	r.entryFreeCount = 0
	r.warmKeyBytes = 0
	r.warmFilterBytes = 0
	r.mu.Unlock()
}

func (r *channelRegistry) snapshot() channelRegistrySnapshot {
	if r == nil {
		return channelRegistrySnapshot{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return channelRegistrySnapshot{
		activeEntries:     len(r.entries),
		outstandingLeases: r.outstandingLeases,
		backgroundPins:    r.backgroundPins,
		acquireTotal:      r.acquireTotal,
		releaseTotal:      r.releaseTotal,
		reclaimTotal:      r.reclaimTotal,
	}
}

func (r *channelRegistry) activeEntry(key ChannelKey) *channelEntry {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[key]
}
