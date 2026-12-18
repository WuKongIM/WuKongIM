package message

import (
	"context"
	"sort"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/commit"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
)

// AuthorityPromiseBatchItem binds a promise to one independently owned lease.
type AuthorityPromiseBatchItem struct {
	Store   *ChannelStore
	Promise AuthorityPromise
}

// AuthorityPromiseByKeyItem binds a promise to a channel key/identity pair on
// one Engine without requiring callers to allocate per-item *ChannelStore wrappers.
type AuthorityPromiseByKeyItem struct {
	Key     channel.ChannelKey
	ID      channel.ChannelID
	Promise AuthorityPromise
}

// PromiseAuthorityBatchByKey persists admitted promises directly against
// Engine's canonical channel entries, recycling non-log-exposed entries via
// entryFree and preserving exact input-order duplicate and cancellation rules.
func (e *Engine) PromiseAuthorityBatchByKey(ctx context.Context, items []AuthorityPromiseByKeyItem) []error {
	results := make([]error, len(items))
	if len(items) == 0 {
		return results
	}
	if e == nil {
		for i := range results {
			results[i] = channel.ErrInvalidArgument
		}
		return results
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		for i := range results {
			results[i] = channel.ErrClosed
		}
		return results
	}

	var (
		acquiredStack [8]*channelEntry
		itemEntryBuf  [8]*channelEntry
		indexesStack  [8]int
		promisesStack [8]AuthorityPromise
	)
	acquired := acquiredStack[:0]
	var itemEntries []*channelEntry
	var indexes []int
	var promises []AuthorityPromise
	if len(items) <= len(itemEntryBuf) {
		itemEntries = itemEntryBuf[:len(items)]
		indexes = indexesStack[:0]
		promises = promisesStack[:len(items)]
	} else {
		acquired = make([]*channelEntry, 0, len(items))
		itemEntries = make([]*channelEntry, len(items))
		indexes = make([]int, 0, len(items))
		promises = make([]AuthorityPromise, len(items))
	}
	defer func() {
		for _, entry := range acquired {
			db.registry.releaseLease(entry)
		}
	}()
	for i, item := range items {
		if err := ctxErr(ctx); err != nil {
			results[i] = err
			continue
		}
		if item.Key == "" || item.Promise.IsZero() {
			results[i] = channel.ErrInvalidArgument
			continue
		}
		entry, err := db.registry.acquireEntry(db, ChannelKey(item.Key), ChannelID{ID: item.ID.ID, Type: item.ID.Type})
		if err != nil {
			results[i] = toChannelError(err)
			continue
		}
		acquired = append(acquired, entry)
		itemEntries[i] = entry
		promises[i] = item.Promise
		indexes = append(indexes, i)
	}
	if len(indexes) == 0 {
		return results
	}
	promiseAuthorityBatchEntries(ctx, e, db, itemEntries, promises, indexes, results)
	return results
}

func promiseAuthorityBatchEntries(ctx context.Context, owner *Engine, db *MessageDB, itemEntries []*channelEntry, promises []AuthorityPromise, indexes []int, results []error) {
	var (
		entriesStack   [8]*channelEntry
		stagedEntStack [8]*channelEntry
		stagedValStack [8]AuthorityPromise
		depStack       [8]int
	)
	entries := entriesStack[:0]
	if len(indexes) > len(entriesStack) {
		entries = make([]*channelEntry, 0, len(indexes))
	}
	var seen map[*channelEntry]bool
	if len(indexes) > len(entriesStack) {
		seen = make(map[*channelEntry]bool, len(indexes))
	}
	for _, index := range indexes {
		entry := itemEntries[index]
		if seen != nil {
			if !seen[entry] {
				seen[entry] = true
				entries = append(entries, entry)
			}
		} else {
			dup := false
			for _, existing := range entries {
				if existing == entry {
					dup = true
					break
				}
			}
			if !dup {
				entries = append(entries, entry)
			}
		}
	}
	if len(entries) > 1 {
		if len(entries) <= 16 {
			for i := 1; i < len(entries); i++ {
				e := entries[i]
				j := i - 1
				for j >= 0 && entries[j].key > e.key {
					entries[j+1] = entries[j]
					j--
				}
				entries[j+1] = e
			}
		} else {
			sort.Slice(entries, func(i, j int) bool { return entries[i].key < entries[j].key })
		}
	}
	if err := lockCommitEntriesWithoutHoldAndWait(ctx, entries, nil); err != nil {
		for _, index := range indexes {
			results[index] = err
		}
		return
	}
	defer func() {
		for _, entry := range entries {
			entry.appendMu.Unlock()
		}
	}()

	useLinearChanges := len(entries) <= len(stagedEntStack)
	stagedEnts := stagedEntStack[:0]
	stagedVals := stagedValStack[:0]
	var changes map[*channelEntry]AuthorityPromise
	if !useLinearChanges {
		changes = make(map[*channelEntry]AuthorityPromise, len(entries))
	}
	dependent := depStack[:0]
	if len(indexes) > len(depStack) {
		dependent = make([]int, 0, len(indexes))
	}

	for _, index := range indexes {
		entry := itemEntries[index]
		promise := promises[index]
		if err := ctxErr(ctx); err != nil {
			results[index] = err
			continue
		}
		var (
			current   AuthorityPromise
			stagedPos = -1
			staged    bool
		)
		if useLinearChanges {
			for i, se := range stagedEnts {
				if se == entry {
					current = stagedVals[i]
					stagedPos = i
					staged = true
					break
				}
			}
		} else {
			current, staged = changes[entry]
		}
		present := staged
		if !staged {
			var err error
			current, present, err = entry.loadAuthorityPromiseLocked()
			if err != nil {
				results[index] = toChannelError(err)
				continue
			}
		}
		if present {
			if promise.Compare(current) < 0 {
				if staged {
					durable, exists, err := entry.loadAuthorityPromiseLocked()
					if err != nil {
						results[index] = toChannelError(err)
						continue
					}
					if !exists || promise.Compare(durable) >= 0 {
						// This rejection is valid only if the staged higher promise commits.
						dependent = append(dependent, index)
					}
				}
				results[index] = channel.ErrStaleAuthority
				continue
			}
			if promise == current && !staged {
				continue // This equal promise was already durable before the batch.
			}
		}
		if useLinearChanges {
			if stagedPos >= 0 {
				stagedVals[stagedPos] = promise
			} else {
				stagedEnts = append(stagedEnts, entry)
				stagedVals = append(stagedVals, promise)
			}
		} else {
			changes[entry] = promise
		}
		dependent = append(dependent, index)
	}
	changeCount := len(stagedEnts)
	if !useLinearChanges {
		changeCount = len(changes)
	}
	if changeCount == 0 {
		return
	}
	changedEntries := make([]*channelEntry, 0, changeCount)
	changedPromises := make([]AuthorityPromise, 0, changeCount)
	for _, entry := range entries {
		var (
			promise AuthorityPromise
			ok      bool
		)
		if useLinearChanges {
			for i, se := range stagedEnts {
				if se == entry {
					promise = stagedVals[i]
					ok = true
					break
				}
			}
		} else {
			promise, ok = changes[entry]
		}
		if ok {
			changedEntries = append(changedEntries, entry)
			changedPromises = append(changedPromises, promise)
		}
	}
	if err := commitAuthorityPromises(ctx, owner, db, changedEntries, changedPromises); err != nil {
		for _, index := range dependent {
			results[index] = toChannelError(err)
		}
	}
}

// PromiseAuthorityBatch persists each physical store's admitted promises in one
// synchronous batch. Duplicate Channels are evaluated in input order. Leases
// and append locks remain owned through commit and cache publication, including
// when the caller cancels after physical persistence begins.
func PromiseAuthorityBatch(ctx context.Context, items []AuthorityPromiseBatchItem) []error {
	results := make([]error, len(items))
	groups := make(map[*MessageDB][]int)
	active := make([]*ChannelStore, 0, len(items))
	defer func() {
		for _, store := range active {
			store.endUse()
		}
	}()
	for i, item := range items {
		if err := ctxErr(ctx); err != nil {
			results[i] = err
		} else if item.Promise.IsZero() {
			results[i] = channel.ErrInvalidArgument
		} else if err := item.Store.beginUse(); err != nil {
			results[i] = err
		} else {
			active = append(active, item.Store)
			groups[item.Store.log.db] = append(groups[item.Store.log.db], i)
		}
	}
	for db, indexes := range groups {
		promiseAuthorityBatchOwner(ctx, db, items, indexes, results)
	}
	return results
}

func promiseAuthorityBatchOwner(ctx context.Context, db *MessageDB, items []AuthorityPromiseBatchItem, indexes []int, results []error) {
	entries := make([]*channelEntry, 0, len(indexes))
	seen := make(map[*channelEntry]bool, len(indexes))
	for _, index := range indexes {
		entry := items[index].Store.log.channelEntry
		if !seen[entry] {
			seen[entry] = true
			entries = append(entries, entry)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].key < entries[j].key })
	if err := lockCommitEntriesWithoutHoldAndWait(ctx, entries, nil); err != nil {
		for _, index := range indexes {
			results[index] = err
		}
		return
	}
	defer func() {
		for _, entry := range entries {
			entry.appendMu.Unlock()
		}
	}()
	changes := make(map[*channelEntry]AuthorityPromise, len(entries))
	dependent := make([]int, 0, len(indexes))
	for _, index := range indexes {
		item := items[index]
		entry := item.Store.log.channelEntry
		if err := ctxErr(ctx); err != nil {
			results[index] = err
			continue
		}
		current, staged := changes[entry]
		present := staged
		if !staged {
			var err error
			current, present, err = entry.loadAuthorityPromiseLocked()
			if err != nil {
				results[index] = toChannelError(err)
				continue
			}
		}
		if present {
			if item.Promise.Compare(current) < 0 {
				if staged {
					durable, exists, err := entry.loadAuthorityPromiseLocked()
					if err != nil {
						results[index] = toChannelError(err)
						continue
					}
					if !exists || item.Promise.Compare(durable) >= 0 {
						// This rejection is valid only if the staged higher promise commits.
						dependent = append(dependent, index)
					}
				}
				results[index] = channel.ErrStaleAuthority
				continue
			}
			if item.Promise == current && !staged {
				continue // This equal promise was already durable before the batch.
			}
		}
		changes[entry] = item.Promise
		dependent = append(dependent, index)
	}
	if len(changes) == 0 {
		return
	}
	changedEntries := make([]*channelEntry, 0, len(changes))
	changedPromises := make([]AuthorityPromise, 0, len(changes))
	for _, entry := range entries {
		if promise, ok := changes[entry]; ok {
			changedEntries = append(changedEntries, entry)
			changedPromises = append(changedPromises, promise)
		}
	}
	var owner *Engine
	if len(indexes) > 0 {
		owner = items[indexes[0]].Store.engine
	}
	if err := commitAuthorityPromises(ctx, owner, db, changedEntries, changedPromises); err != nil {
		for _, index := range dependent {
			results[index] = toChannelError(err)
		}
	}
}

func commitSingleAuthorityPromise(ctx context.Context, owner *Engine, entry *channelEntry, promise AuthorityPromise) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	physical, committer, err := resolveCommitTargets(owner, entry.db)
	if err != nil {
		return err
	}
	if committer != nil {
		request := commit.Request{
			Lane:      commit.Lane{Name: commitLaneReplicaForeground, Priority: commit.PriorityHigh},
			Partition: string(entry.key) + ":authority_promise",
			Records:   1,
			Build: func(batch *engine.Batch) error {
				if err := entry.stageAuthorityPromise(batch, promise); err != nil {
					return err
				}
				return entry.stageCatalog(batch)
			},
			Publish: func() error {
				entry.publishAuthorityPromiseLocked(promise)
				return nil
			},
		}
		return committer.Submit(context.WithoutCancel(ctx), request)
	}
	batch := physical.NewBatch()
	defer batch.Close()
	if err := entry.stageAuthorityPromise(batch, promise); err != nil {
		return err
	}
	if err := entry.stageCatalog(batch); err != nil {
		return err
	}
	batch.MarkTracked()
	if err := batch.Commit(true); err != nil {
		return err
	}
	entry.publishAuthorityPromiseLocked(promise)
	return nil
}

// commitAuthorityPromises publishes no cache state until all staged rows are
// durable. Its caller holds every affected append lock and database operation.
// When an Engine commit coordinator is active, admitted promises share physical
// WAL syncs with concurrent message appends instead of contending directly on
// Pebble's commit pipeline.
func commitAuthorityPromises(ctx context.Context, owner *Engine, db *MessageDB, entries []*channelEntry, promises []AuthorityPromise) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	physical, committer, err := resolveCommitTargets(owner, db)
	if err != nil {
		return err
	}
	if committer != nil {
		request := commit.Request{
			Lane:      commit.Lane{Name: commitLaneReplicaForeground, Priority: commit.PriorityHigh},
			Partition: string(entries[0].key) + ":authority_promise",
			Records:   len(entries),
			Build: func(batch *engine.Batch) error {
				for i, entry := range entries {
					if err := entry.stageAuthorityPromise(batch, promises[i]); err != nil {
						return err
					}
					if err := entry.stageCatalog(batch); err != nil {
						return err
					}
				}
				return nil
			},
			Publish: func() error {
				for i, entry := range entries {
					entry.publishAuthorityPromiseLocked(promises[i])
				}
				return nil
			},
		}
		return committer.Submit(context.WithoutCancel(ctx), request)
	}
	batch := physical.NewBatch()
	defer batch.Close()
	for i, entry := range entries {
		if err := entry.stageAuthorityPromise(batch, promises[i]); err != nil {
			return err
		}
		if err := entry.stageCatalog(batch); err != nil {
			return err
		}
	}
	batch.MarkTracked()
	if err := batch.Commit(true); err != nil {
		return err
	}
	for i, entry := range entries {
		entry.publishAuthorityPromiseLocked(promises[i])
	}
	return nil
}

func resolveCommitTargets(owner *Engine, db *MessageDB) (*engine.DB, *commit.Coordinator, error) {
	if owner != nil {
		owner.mu.Lock()
		closing := owner.closing
		physical := owner.engine
		committer := owner.committer
		owner.mu.Unlock()
		if closing || physical == nil {
			return nil, nil, dberrors.ErrClosed
		}
		return physical, committer, nil
	}
	if db == nil || db.engine == nil {
		return nil, nil, dberrors.ErrClosed
	}
	return db.engine, nil, nil
}
