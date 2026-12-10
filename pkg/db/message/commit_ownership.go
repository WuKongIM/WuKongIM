package message

import (
	"cmp"
	"slices"
	"sync"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

type commitStorageReservation struct {
	entry   *channelEntry
	charges []mqttStorageCharge
	bytes   uint64
}

// commitOwnership owns canonical locks and background pins after commit admission begins.
type commitOwnership struct {
	// once makes terminal lock and pin release idempotent.
	once sync.Once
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
	// pins keep canonical entries alive until commit terminalization.
	pins []*channelEntry
	// appendLocks are transferred from preparation to the commit finalizer.
	appendLocks []*channelEntry
	// checkpointLocks are optional locks transferred with apply requests.
	checkpointLocks []*channelEntry
	// mutations and reservations stay owned until commit Build/Publish complete.
	mutations    []preparedCommitMutation
	reservations []commitStorageReservation
}

func newSingleCommitOwnership(registry *channelRegistry, entry *channelEntry, checkpointLocked bool) (*commitOwnership, error) {
	ownership := &commitOwnership{
		registry: registry,
	}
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
	ownership := &commitOwnership{
		registry:        registry,
		appendLocks:     appendLocks,
		checkpointLocks: checkpointLocks,
	}
	if registry == nil {
		ownership.finalize()
		return nil, dberrors.ErrClosed
	}
	if len(pinEntries) <= len(ownership.singlePin) {
		ownership.pins = ownership.singlePin[:0]
	} else {
		ownership.pins = make([]*channelEntry, 0, len(pinEntries))
	}
	for _, entry := range pinEntries {
		if err := registry.retainPin(entry); err != nil {
			ownership.finalize()
			return nil, err
		}
		ownership.pins = append(ownership.pins, entry)
	}
	return ownership, nil
}

func (o *commitOwnership) buildRows(batch *engine.Batch) error {
	for i := range o.mutations {
		mutation := &o.mutations[i]
		var checkpoint *Checkpoint
		if mutation.hasCheckpoint {
			checkpoint = &mutation.checkpoint
		}
		if err := mutation.entry.stageCommitRows(batch, mutation.rows, checkpoint, mutation.point, mutation.proposals, mutation.entries, ^uint64(0)); err != nil {
			return err
		}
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
	}
	return nil
}

func (o *commitOwnership) finalize() {
	if o == nil {
		return
	}
	o.once.Do(func() {
		for i := len(o.checkpointLocks) - 1; i >= 0; i-- {
			o.checkpointLocks[i].checkpointMu.Unlock()
		}
		for i := len(o.appendLocks) - 1; i >= 0; i-- {
			o.appendLocks[i].appendMu.Unlock()
		}
		for i := len(o.pins) - 1; i >= 0; i-- {
			o.registry.releasePin(o.pins[i])
		}
		o.mutations = nil
		o.reservations = nil
		o.singleMutation[0] = preparedCommitMutation{}
	})
}

func preparedCommitEntries(prepared []preparedCommitRows) (appendEntries, checkpointEntries []*channelEntry, duplicate bool) {
	if len(prepared) == 1 {
		item := &prepared[0]
		if item.store == nil || item.store.log == nil || item.store.log.channelEntry == nil {
			return nil, nil, true
		}
		entry := item.store.log.channelEntry
		entries := []*channelEntry{entry}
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
		appendEntries = make([]*channelEntry, len(prepared))
		if checkpointCount > 0 {
			checkpointEntries = make([]*channelEntry, 0, checkpointCount)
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
