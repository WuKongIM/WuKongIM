package message

import (
	"cmp"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

const (
	// Align commitOwnership mutation/entry slice caps with maxPooledAppendBatchSlab
	// (256) so coalesced 65..256-item quorum writes avoid per-commit reallocations.
	maxPooledCommitMutations   = 256
	maxPooledAppendBatchSlab   = 256
	maxPooledAppendEntrySlices = 256
	// Bound GC-surviving append freelists above peak concurrent local+peer workers.
	maxPooledAppendFreelist   = 256
	maxPooledAppendBgFreelist = 16
	minPooledAppendSlabCap    = 8
)

func nextPooledAppendSlabCap(want, maxCap int) int {
	if want > maxCap {
		return want
	}
	n := minPooledAppendSlabCap
	for n < want {
		n *= 2
	}
	if n > maxCap {
		return maxCap
	}
	return n
}

type appendBatchSlab struct {
	trailing          bool
	rows              []messageRow
	proposals         []durableProposalRecord
	entries           []quorumlog.EntryIdentity
	preparedRows      []preparedCommitRows
	appendEntries     []*channelEntry
	checkpointEntries []*channelEntry
}

type appendBatchEntryPair struct {
	entry *channelEntry
	index int
	pos   int
}

type appendBatchEntrySpan struct {
	entry          *channelEntry
	start          int
	end            int
	needCheckpoint bool
}

type appendBatchPendingResult struct {
	index          int
	successOutcome quorumlog.AppendOutcome
}

// appendBatchScratch pools temporary working slices and maps owned strictly
// during one synchronous StoreAppendBatchInto call (never retained past return).
type appendBatchScratch struct {
	trailing          bool
	activeStoreList   []*ChannelStore
	activeStoreSet    map[*ChannelStore]struct{}
	groupIndexes      []int
	pairs             []appendBatchEntryPair
	spans             []appendBatchEntrySpan
	entries           []*channelEntry
	checkpointEntries []*channelEntry
	lockedFlags       []bool
	lockedCPFlags     []bool
	pendingResults    []appendBatchPendingResult
	stagedCommands    map[quorumlog.CommandID]durableProposalRecord
	stagedLast        map[uint64]durableProposalRecord
	stagedEntries     map[uint64]quorumlog.EntryIdentity
}

var (
	singleExactAppendPool sync.Pool

	commitOwnershipFreeMu    sync.Mutex
	commitOwnershipFree      []*commitOwnership
	appendBatchSlabFreeMu    sync.Mutex
	appendBatchSlabFree      []*appendBatchSlab
	bgAppendBatchSlabFree    []*appendBatchSlab
	appendBatchScratchMu     sync.Mutex
	appendBatchScratchFree   []*appendBatchScratch
	bgAppendBatchScratchFree []*appendBatchScratch
)

func acquireAppendBatchScratch() *appendBatchScratch {
	return acquireAppendBatchScratchFor(false)
}

func acquireAppendBatchScratchFor(trailing bool) *appendBatchScratch {
	appendBatchScratchMu.Lock()
	if trailing {
		if n := len(bgAppendBatchScratchFree); n > 0 {
			s := bgAppendBatchScratchFree[n-1]
			bgAppendBatchScratchFree[n-1] = nil
			bgAppendBatchScratchFree = bgAppendBatchScratchFree[:n-1]
			appendBatchScratchMu.Unlock()
			s.trailing = true
			return s
		}
		appendBatchScratchMu.Unlock()
		return &appendBatchScratch{trailing: true}
	}
	if n := len(appendBatchScratchFree); n > 0 {
		s := appendBatchScratchFree[n-1]
		appendBatchScratchFree[n-1] = nil
		appendBatchScratchFree = appendBatchScratchFree[:n-1]
		appendBatchScratchMu.Unlock()
		s.trailing = false
		return s
	}
	appendBatchScratchMu.Unlock()
	return &appendBatchScratch{}
}

func (s *appendBatchScratch) resetOwnerSlices() {
	if s == nil {
		return
	}
	if cap(s.pairs) > maxPooledAppendBatchSlab {
		s.pairs = nil
	} else {
		clear(s.pairs)
		s.pairs = s.pairs[:0]
	}
	if cap(s.spans) > maxPooledAppendBatchSlab {
		s.spans = nil
	} else {
		clear(s.spans)
		s.spans = s.spans[:0]
	}
	if cap(s.entries) > maxPooledAppendEntrySlices {
		s.entries = nil
	} else {
		clear(s.entries)
		s.entries = s.entries[:0]
	}
	if cap(s.checkpointEntries) > maxPooledAppendEntrySlices {
		s.checkpointEntries = nil
	} else {
		clear(s.checkpointEntries)
		s.checkpointEntries = s.checkpointEntries[:0]
	}
	if cap(s.lockedFlags) > maxPooledAppendEntrySlices {
		s.lockedFlags = nil
	} else {
		s.lockedFlags = s.lockedFlags[:0]
	}
	if cap(s.lockedCPFlags) > maxPooledAppendEntrySlices {
		s.lockedCPFlags = nil
	} else {
		s.lockedCPFlags = s.lockedCPFlags[:0]
	}
	if cap(s.pendingResults) > maxPooledAppendBatchSlab {
		s.pendingResults = nil
	} else {
		s.pendingResults = s.pendingResults[:0]
	}
}

func releaseAppendBatchScratch(s *appendBatchScratch) {
	if s == nil {
		return
	}
	if cap(s.activeStoreList) > maxPooledAppendBatchSlab {
		s.activeStoreList = nil
	} else {
		clear(s.activeStoreList)
		s.activeStoreList = s.activeStoreList[:0]
	}
	if s.activeStoreSet != nil {
		if len(s.activeStoreSet) > maxPooledAppendBatchSlab {
			s.activeStoreSet = nil
		} else {
			clear(s.activeStoreSet)
		}
	}
	if cap(s.groupIndexes) > maxPooledAppendBatchSlab {
		s.groupIndexes = nil
	} else {
		s.groupIndexes = s.groupIndexes[:0]
	}
	s.resetOwnerSlices()
	if s.stagedCommands != nil {
		if len(s.stagedCommands) > maxPooledAppendBatchSlab {
			s.stagedCommands = nil
		} else {
			clear(s.stagedCommands)
		}
	}
	if s.stagedLast != nil {
		if len(s.stagedLast) > maxPooledAppendBatchSlab {
			s.stagedLast = nil
		} else {
			clear(s.stagedLast)
		}
	}
	if s.stagedEntries != nil {
		if len(s.stagedEntries) > maxPooledAppendBatchSlab {
			s.stagedEntries = nil
		} else {
			clear(s.stagedEntries)
		}
	}
	appendBatchScratchMu.Lock()
	if s.trailing {
		if len(bgAppendBatchScratchFree) < maxPooledAppendBgFreelist {
			bgAppendBatchScratchFree = append(bgAppendBatchScratchFree, s)
		}
	} else if len(appendBatchScratchFree) < maxPooledAppendFreelist {
		appendBatchScratchFree = append(appendBatchScratchFree, s)
	}
	appendBatchScratchMu.Unlock()
}

func acquireSingleExactAppendBuf() *singleExactAppendBuf {
	if raw := singleExactAppendPool.Get(); raw != nil {
		return raw.(*singleExactAppendBuf)
	}
	return new(singleExactAppendBuf)
}

func releaseSingleExactAppendBuf(buf *singleExactAppendBuf) {
	if buf == nil {
		return
	}
	*buf = singleExactAppendBuf{}
	singleExactAppendPool.Put(buf)
}

func acquireAppendBatchSlab(totalRecords, proposalCap, spanCap int) *appendBatchSlab {
	return acquireAppendBatchSlabFor(false, totalRecords, proposalCap, spanCap)
}

func acquireAppendBatchSlabFor(trailing bool, totalRecords, proposalCap, spanCap int) *appendBatchSlab {
	var slab *appendBatchSlab
	appendBatchSlabFreeMu.Lock()
	if trailing {
		if n := len(bgAppendBatchSlabFree); n > 0 {
			slab = bgAppendBatchSlabFree[n-1]
			bgAppendBatchSlabFree[n-1] = nil
			bgAppendBatchSlabFree = bgAppendBatchSlabFree[:n-1]
		}
	} else if n := len(appendBatchSlabFree); n > 0 {
		slab = appendBatchSlabFree[n-1]
		appendBatchSlabFree[n-1] = nil
		appendBatchSlabFree = appendBatchSlabFree[:n-1]
	}
	appendBatchSlabFreeMu.Unlock()
	if slab == nil {
		slab = &appendBatchSlab{}
	}
	slab.trailing = trailing
	if totalRecords > 0 {
		if cap(slab.rows) < totalRecords {
			slab.rows = make([]messageRow, 0, nextPooledAppendSlabCap(totalRecords, maxPooledAppendBatchSlab))
		} else {
			slab.rows = slab.rows[:0]
		}
		if cap(slab.proposals) < proposalCap {
			slab.proposals = make([]durableProposalRecord, 0, nextPooledAppendSlabCap(proposalCap, maxPooledAppendBatchSlab))
		} else {
			slab.proposals = slab.proposals[:0]
		}
		if cap(slab.entries) < totalRecords {
			slab.entries = make([]quorumlog.EntryIdentity, 0, nextPooledAppendSlabCap(totalRecords, maxPooledAppendBatchSlab))
		} else {
			slab.entries = slab.entries[:0]
		}
	} else {
		slab.rows = slab.rows[:0]
		slab.proposals = slab.proposals[:0]
		slab.entries = slab.entries[:0]
	}
	if cap(slab.preparedRows) < spanCap {
		slab.preparedRows = make([]preparedCommitRows, 0, nextPooledAppendSlabCap(spanCap, maxPooledAppendBatchSlab))
	} else {
		slab.preparedRows = slab.preparedRows[:0]
	}
	slab.appendEntries = slab.appendEntries[:0]
	slab.checkpointEntries = slab.checkpointEntries[:0]
	return slab
}

func releaseAppendBatchSlab(slab *appendBatchSlab) {
	if slab == nil {
		return
	}
	if cap(slab.rows) > maxPooledAppendBatchSlab {
		slab.rows = nil
	} else {
		clear(slab.rows)
		slab.rows = slab.rows[:0]
	}
	if cap(slab.proposals) > maxPooledAppendBatchSlab {
		slab.proposals = nil
	} else {
		clear(slab.proposals)
		slab.proposals = slab.proposals[:0]
	}
	if cap(slab.entries) > maxPooledAppendBatchSlab {
		slab.entries = nil
	} else {
		clear(slab.entries)
		slab.entries = slab.entries[:0]
	}
	if cap(slab.preparedRows) > maxPooledAppendBatchSlab {
		slab.preparedRows = nil
	} else {
		clear(slab.preparedRows)
		slab.preparedRows = slab.preparedRows[:0]
	}
	if cap(slab.appendEntries) > maxPooledAppendEntrySlices {
		slab.appendEntries = nil
	} else {
		clear(slab.appendEntries)
		slab.appendEntries = slab.appendEntries[:0]
	}
	if cap(slab.checkpointEntries) > maxPooledAppendEntrySlices {
		slab.checkpointEntries = nil
	} else {
		clear(slab.checkpointEntries)
		slab.checkpointEntries = slab.checkpointEntries[:0]
	}
	appendBatchSlabFreeMu.Lock()
	if slab.trailing {
		if len(bgAppendBatchSlabFree) < maxPooledAppendBgFreelist {
			bgAppendBatchSlabFree = append(bgAppendBatchSlabFree, slab)
		}
	} else if len(appendBatchSlabFree) < maxPooledAppendFreelist {
		appendBatchSlabFree = append(appendBatchSlabFree, slab)
	}
	appendBatchSlabFreeMu.Unlock()
}

type commitStorageReservation struct {
	entry   *channelEntry
	charges []mqttStorageCharge
	bytes   uint64
}

// commitOwnership owns canonical locks, background pins, and prepared row slabs
// after commit admission begins. Instances are pooled and recycled once their
// single terminal finalize() runs (including after caller cancellation).
type commitOwnership struct {
	// finalized makes terminal lock, pin, and slab release strictly once-only.
	finalized atomic.Bool
	// Cached method closures avoid per-commit closure allocations.
	buildFn    func(*engine.Batch) error
	publishFn  func() error
	finalizeFn func()
	// registry owns every background pin in pins.
	registry *channelRegistry
	// singlePin avoids a separate pins slice allocation for single-channel commits.
	singlePin [1]*channelEntry
	// singleAppendLock avoids a separate appendLocks slice allocation for single-channel commits.
	singleAppendLock [1]*channelEntry
	// singleCheckpointLock avoids a separate checkpointLocks slice allocation for single-channel commits.
	singleCheckpointLock [1]*channelEntry
	// singleMutation avoids a separate mutations slice allocation for single-channel commits.
	singleMutation [1]preparedCommitMutation
	// pinsBuf and mutationsBuf retain bounded backing storage across pooled commits.
	pinsBuf      []*channelEntry
	mutationsBuf []preparedCommitMutation
	// pins keep canonical entries alive until commit terminalization.
	pins []*channelEntry
	// appendLocks are transferred from preparation to the commit finalizer.
	appendLocks []*channelEntry
	// checkpointLocks are optional locks transferred with apply requests.
	checkpointLocks []*channelEntry
	// mutations and reservations stay owned until commit Build/Publish complete.
	mutations    []preparedCommitMutation
	reservations []commitStorageReservation
	// singleBuf and batchSlab are returned to their pools only after finalize runs.
	singleBuf *singleExactAppendBuf
	batchSlab *appendBatchSlab
	// mqttMutationFinishes releases any database-wide MQTT absence fences
	// acquired during buildRows once the physical commit completes or aborts.
	mqttMutationFinishes []func()
}

func (o *commitOwnership) addMQTTMutationFinish(finish func()) {
	if o == nil || finish == nil {
		return
	}
	o.mqttMutationFinishes = append(o.mqttMutationFinishes, finish)
}

func acquireCommitOwnership() *commitOwnership {
	commitOwnershipFreeMu.Lock()
	if n := len(commitOwnershipFree); n > 0 {
		o := commitOwnershipFree[n-1]
		commitOwnershipFree[n-1] = nil
		commitOwnershipFree = commitOwnershipFree[:n-1]
		commitOwnershipFreeMu.Unlock()
		o.finalized.Store(false)
		return o
	}
	commitOwnershipFreeMu.Unlock()
	o := &commitOwnership{}
	o.buildFn = o.buildRows
	o.publishFn = o.publishRows
	o.finalizeFn = o.finalize
	return o
}

func newSingleCommitOwnership(registry *channelRegistry, entry *channelEntry, checkpointLocked bool) (*commitOwnership, error) {
	ownership := acquireCommitOwnership()
	ownership.registry = registry
	ownership.singleAppendLock[0] = entry
	ownership.appendLocks = ownership.singleAppendLock[:]
	if checkpointLocked {
		ownership.singleCheckpointLock[0] = entry
		ownership.checkpointLocks = ownership.singleCheckpointLock[:]
	}
	if registry == nil {
		ownership.finalize()
		return nil, dberrors.ErrClosed
	}
	if err := registry.retainPin(entry); err != nil {
		ownership.finalize()
		return nil, err
	}
	ownership.singlePin[0] = entry
	ownership.pins = ownership.singlePin[:]
	return ownership, nil
}

func newCommitOwnership(registry *channelRegistry, appendLocks, checkpointLocks []*channelEntry) (*commitOwnership, error) {
	return newCommitOwnershipWithPins(registry, appendLocks, appendLocks, checkpointLocks)
}

func newCheckpointCommitOwnership(registry *channelRegistry, checkpointLocks []*channelEntry) (*commitOwnership, error) {
	return newCommitOwnershipWithPins(registry, checkpointLocks, nil, checkpointLocks)
}

func newCommitOwnershipWithPins(registry *channelRegistry, pinEntries, appendLocks, checkpointLocks []*channelEntry) (*commitOwnership, error) {
	ownership := acquireCommitOwnership()
	ownership.registry = registry
	ownership.appendLocks = appendLocks
	ownership.checkpointLocks = checkpointLocks
	if registry == nil {
		ownership.finalize()
		return nil, dberrors.ErrClosed
	}
	if len(pinEntries) <= len(ownership.singlePin) {
		ownership.pins = ownership.singlePin[:0]
	} else if cap(ownership.pinsBuf) >= len(pinEntries) {
		ownership.pins = ownership.pinsBuf[:0]
	} else {
		ownership.pinsBuf = make([]*channelEntry, 0, nextPooledAppendSlabCap(len(pinEntries), maxPooledCommitMutations))
		ownership.pins = ownership.pinsBuf
	}
	for _, entry := range pinEntries {
		if err := registry.retainPin(entry); err != nil {
			ownership.finalize()
			return nil, err
		}
		ownership.pins = append(ownership.pins, entry)
	}
	if len(pinEntries) > len(ownership.singlePin) {
		ownership.pinsBuf = ownership.pins
	}
	return ownership, nil
}

func (o *commitOwnership) buildRows(batch *engine.Batch) error {
	for i := range o.mutations {
		mutation := &o.mutations[i]
		var checkpoint *Checkpoint
		if mutation.hasCheckpoint {
			checkpoint = &mutation.checkpoint
			mutation.entry.invalidateCheckpointLocked()
		}
		finishMQTT, err := mutation.entry.stageCommitRows(batch, mutation.rows, checkpoint, mutation.point, mutation.proposals, mutation.entries, ^uint64(0))
		if err != nil {
			return err
		}
		o.addMQTTMutationFinish(finishMQTT)
		if err := mutation.entry.stageMQTTStorageConsumption(batch, mutation.proposals); err != nil {
			return err
		}
		if mutation.promise != nil {
			if err := mutation.entry.stageAuthorityPromise(batch, *mutation.promise); err != nil {
				return err
			}
		}
	}
	for _, r := range o.reservations {
		if err := stageMQTTStorageCharges(batch, r.entry.key, r.charges); err != nil {
			return err
		}
	}
	return nil
}

func (o *commitOwnership) publishRows() error {
	for i := range o.mutations {
		mutation := &o.mutations[i]
		mutation.entry.publishCommittedRows(mutation.rows, mutation.nextLEO, mutation.proposals, mutation.entries)
		if mutation.promise != nil {
			mutation.entry.publishAuthorityPromiseLocked(*mutation.promise)
		}
		if mutation.hasCheckpoint {
			mutation.entry.publishCheckpointLocked(mutation.checkpoint)
		}
	}
	return nil
}

func (o *commitOwnership) finalize() {
	if o == nil {
		return
	}
	if !o.finalized.CompareAndSwap(false, true) {
		return
	}
	for i := len(o.mqttMutationFinishes) - 1; i >= 0; i-- {
		if o.mqttMutationFinishes[i] != nil {
			o.mqttMutationFinishes[i]()
		}
	}
	clear(o.mqttMutationFinishes)
	o.mqttMutationFinishes = nil
	for i := len(o.checkpointLocks) - 1; i >= 0; i-- {
		o.checkpointLocks[i].checkpointMu.Unlock()
	}
	for i := len(o.appendLocks) - 1; i >= 0; i-- {
		o.appendLocks[i].appendMu.Unlock()
	}
	for i := len(o.pins) - 1; i >= 0; i-- {
		o.registry.releasePin(o.pins[i])
	}
	singleBuf := o.singleBuf
	batchSlab := o.batchSlab
	o.singleBuf = nil
	o.batchSlab = nil
	clear(o.mutations)
	o.mutations = nil
	if cap(o.mutationsBuf) > maxPooledCommitMutations {
		o.mutationsBuf = nil
	} else if len(o.mutationsBuf) > 0 {
		clear(o.mutationsBuf)
		o.mutationsBuf = o.mutationsBuf[:0]
	}
	if cap(o.pinsBuf) > maxPooledCommitMutations {
		o.pinsBuf = nil
	} else if len(o.pinsBuf) > 0 {
		clear(o.pinsBuf)
		o.pinsBuf = o.pinsBuf[:0]
	}
	o.pins = nil
	o.appendLocks = nil
	o.checkpointLocks = nil
	o.reservations = nil
	o.registry = nil
	o.singlePin[0] = nil
	o.singleAppendLock[0] = nil
	o.singleCheckpointLock[0] = nil
	o.singleMutation[0] = preparedCommitMutation{}
	releaseSingleExactAppendBuf(singleBuf)
	releaseAppendBatchSlab(batchSlab)
	commitOwnershipFreeMu.Lock()
	if len(commitOwnershipFree) < maxPooledAppendFreelist {
		commitOwnershipFree = append(commitOwnershipFree, o)
	}
	commitOwnershipFreeMu.Unlock()
}

func preparedCommitEntries(prepared []preparedCommitRows) (appendEntries, checkpointEntries []*channelEntry, duplicate bool) {
	return preparedCommitEntriesInto(prepared, nil, nil)
}

func preparedCommitEntriesInto(prepared []preparedCommitRows, appendDst, checkpointDst []*channelEntry) (appendEntries, checkpointEntries []*channelEntry, duplicate bool) {
	if len(prepared) == 1 {
		item := &prepared[0]
		if item.store == nil || item.store.log == nil || item.store.log.channelEntry == nil {
			return nil, nil, true
		}
		entry := item.store.log.channelEntry
		entries := append(appendDst[:0], entry)
		if item.checkpointLocked || item.hasCheckpoint {
			return entries, entries, false
		}
		return entries, nil, false
	}
	// Fast path: callers like storeAppendBatchOwner already emit entries in
	// strictly increasing key order, avoiding dedup maps and re-sorting.
	sortedUnique := true
	checkpointCount := 0
	var prevKey ChannelKey
	for i := range prepared {
		item := &prepared[i]
		if item.store == nil || item.store.log == nil || item.store.log.channelEntry == nil {
			sortedUnique = false
			break
		}
		entry := item.store.log.channelEntry
		if i > 0 && entry.key <= prevKey {
			sortedUnique = false
			break
		}
		prevKey = entry.key
		if item.checkpointLocked || item.hasCheckpoint {
			checkpointCount++
		}
	}
	if sortedUnique {
		if cap(appendDst) >= len(prepared) {
			appendEntries = appendDst[:len(prepared)]
		} else {
			appendEntries = make([]*channelEntry, len(prepared))
		}
		if checkpointCount > 0 {
			if cap(checkpointDst) >= checkpointCount {
				checkpointEntries = checkpointDst[:0]
			} else {
				checkpointEntries = make([]*channelEntry, 0, checkpointCount)
			}
		}
		for i := range prepared {
			item := &prepared[i]
			entry := item.store.log.channelEntry
			appendEntries[i] = entry
			if item.checkpointLocked || item.hasCheckpoint {
				checkpointEntries = append(checkpointEntries, entry)
			}
		}
		return appendEntries, checkpointEntries, false
	}
	if len(prepared) <= 16 {
		appendEntries = make([]*channelEntry, 0, len(prepared))
		for i := range prepared {
			item := &prepared[i]
			if item.store == nil || item.store.log == nil || item.store.log.channelEntry == nil {
				duplicate = true
				continue
			}
			entry := item.store.log.channelEntry
			if slices.Contains(appendEntries, entry) {
				duplicate = true
			} else {
				appendEntries = append(appendEntries, entry)
			}
			if item.checkpointLocked || item.hasCheckpoint {
				if !slices.Contains(checkpointEntries, entry) {
					checkpointEntries = append(checkpointEntries, entry)
				}
			}
		}
		slices.SortFunc(appendEntries, func(a, b *channelEntry) int { return cmp.Compare(a.key, b.key) })
		slices.SortFunc(checkpointEntries, func(a, b *channelEntry) int { return cmp.Compare(a.key, b.key) })
		return appendEntries, checkpointEntries, duplicate
	}
	seenAppend := make(map[*channelEntry]struct{}, len(prepared))
	seenCheckpoint := make(map[*channelEntry]struct{}, len(prepared))
	appendEntries = make([]*channelEntry, 0, len(prepared))
	for i := range prepared {
		item := &prepared[i]
		if item.store == nil || item.store.log == nil || item.store.log.channelEntry == nil {
			duplicate = true
			continue
		}
		entry := item.store.log.channelEntry
		if _, ok := seenAppend[entry]; ok {
			duplicate = true
		} else {
			seenAppend[entry] = struct{}{}
			appendEntries = append(appendEntries, entry)
		}
		if item.checkpointLocked || item.hasCheckpoint {
			if _, ok := seenCheckpoint[entry]; !ok {
				seenCheckpoint[entry] = struct{}{}
				checkpointEntries = append(checkpointEntries, entry)
			}
		}
	}
	slices.SortFunc(appendEntries, func(a, b *channelEntry) int { return cmp.Compare(a.key, b.key) })
	slices.SortFunc(checkpointEntries, func(a, b *channelEntry) int { return cmp.Compare(a.key, b.key) })
	return appendEntries, checkpointEntries, duplicate
}

func unlockCommitEntries(appendEntries, checkpointEntries []*channelEntry) {
	for i := len(checkpointEntries) - 1; i >= 0; i-- {
		checkpointEntries[i].checkpointMu.Unlock()
	}
	for i := len(appendEntries) - 1; i >= 0; i-- {
		appendEntries[i].appendMu.Unlock()
	}
}
