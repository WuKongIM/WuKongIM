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
