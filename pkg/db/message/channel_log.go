package message

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
)

// channelEntry owns the canonical mutable state for one active channel.
type channelEntry struct {
	// db owns the physical engine and lifecycle guard used by this entry.
	db *MessageDB
	// key is the durable channel partition key.
	key ChannelKey
	// id is the logical identity required for same-key acquisitions.
	id ChannelID

	// appendKeyCache contains immutable encoded key prefixes for this channel.
	appendKeyCache *appendKeyCache
	// appendMu serializes append frontier mutations for the canonical channel.
	appendMu sync.Mutex
	// idempotencyMembership is a bounded negative filter guarded by appendMu.
	idempotencyMembership idempotencyMembershipFilter
	// idempotencyMembershipLoaded reports that the filter covers every durable
	// idempotency key visible when it was initialized. It is guarded by appendMu.
	idempotencyMembershipLoaded bool
	// durableProposalTail caches the committed exact-append predecessor. It is
	// guarded by appendMu and may only be published after the physical commit.
	// Stored behind a pointer so read-only channels avoid inline hash-struct overhead.
	durableProposalTail *durableProposalTail
	// authorityPromise caches the durable authority promise (system ID 19)
	// under appendMu, fenced by the database mutation generation.
	authorityPromise authorityPromiseCache
	// mqttActivationAbsentGen records retentionGeneration+1 when system ID 13
	// (MQTT activation) was proved absent, or 0 when unknown/present.
	mqttActivationAbsentGen atomic.Uint64
	// mqttSourceAbsentGen records retentionGeneration+1 when system ID 12
	// (MQTT source) was proved absent, or 0 when unknown/present.
	mqttSourceAbsentGen atomic.Uint64
	// mqttStoragePrepAbsentGen records retentionGeneration+1 when system ID 18
	// (MQTT storage preparation ticket) was proved absent, or 0 when unknown/present.
	mqttStoragePrepAbsentGen atomic.Uint64
	// ordinaryIndexProofEpoch stores the ordinaryIndexEpoch at which the
	// durable SyncOnce sparse index was proven empty, or 0 when unproven/non-empty.
	// Writers clear it to 0 before staging SyncOnce rows so concurrent readers
	// loading leo before ordinaryIndexProofEpoch never observe a stale proof.
	ordinaryIndexProofEpoch atomic.Uint64
	// retentionRead holds immutable durable state under the DB mutation generation.
	retentionRead atomic.Pointer[retentionReadState]
	// checkpointMu serializes checkpoint reads followed by writes.
	checkpointMu sync.Mutex
	// checkpointCache retains the durable checkpoint under checkpointMu for
	// unprotected channels, fenced by retentionGeneration and engine.UntrackedWriteGen.
	checkpointCache checkpointCache
	// leo caches the last durable message sequence after it is loaded.
	leo atomic.Uint64
	// loaded reports whether leo has been recovered from durable state.
	loaded atomic.Bool
	// detached rejects use after registry or database reclamation.
	detached atomic.Bool
	// refs counts caller leases and background commit pins under registry.mu.
	refs uint64
	// exposedToLog marks entries attached to any *ChannelLog handle; such
	// entries remain detached forever on reclaim and are never recycled.
	exposedToLog bool
	// freeNext links idle non-log-exposed entries on channelRegistry.entryFree under registry.mu.
	freeNext *channelEntry
}

// ChannelLog is one idempotently closable lease over a canonical channel entry.
type ChannelLog struct {
	// channelEntry is the shared canonical mutable state for this lease.
	*channelEntry
	// registry owns this lease's terminal reference release.
	registry *channelRegistry

	// closeOnce makes lease release idempotent.
	closeOnce sync.Once
	// closed rejects new operations before waiting for admitted operations.
	closed atomic.Bool
	// inflight counts operations admitted on this lease.
	inflight atomic.Int64
	// useMu and useCond coordinate Close with admitted operations.
	useMu   sync.Mutex
	useCond sync.Cond
}

// Close releases this lease after its already-started operations finish.
func (l *ChannelLog) Close() error {
	if l == nil {
		return nil
	}
	l.closeOnce.Do(func() {
		l.closed.Store(true)
		l.useMu.Lock()
		for l.inflight.Load() != 0 {
			l.useCond.Wait()
		}
		l.useMu.Unlock()
		if l.registry != nil {
			l.registry.releaseLease(l.channelEntry)
		}
	})
	return nil
}

func (l *ChannelLog) validateLease() error {
	if l == nil || l.channelEntry == nil || l.registry == nil || l.closed.Load() || l.detached.Load() || l.db == nil {
		return dberrors.ErrClosed
	}
	return nil
}

func (l *ChannelLog) beginUse() error {
	if err := l.validateLease(); err != nil {
		return err
	}
	if err := l.db.beginUse(); err != nil {
		return err
	}
	l.inflight.Add(1)
	if l.closed.Load() || l.detached.Load() {
		l.endLocalUse()
		l.db.endUse()
		return dberrors.ErrClosed
	}
	return nil
}

func (l *ChannelLog) endUse() {
	if l == nil || l.channelEntry == nil {
		return
	}
	l.endLocalUse()
	l.db.endUse()
}

func (l *ChannelLog) endLocalUse() {
	if l.inflight.Add(-1) == 0 && l.closed.Load() {
		l.useMu.Lock()
		l.useCond.Broadcast()
		l.useMu.Unlock()
	}
}

// LEO returns the next append base minus one for this channel log.
func (l *ChannelLog) LEO(ctx context.Context) (uint64, error) {
	if err := l.beginUse(); err != nil {
		return 0, err
	}
	defer l.endUse()
	return l.loadLEO(ctx)
}

func (l *ChannelLog) loadLEO(ctx context.Context) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if l.loaded.Load() {
		return l.leo.Load(), nil
	}
	l.appendMu.Lock()
	defer l.appendMu.Unlock()
	return l.loadLEOLocked(ctx)
}

func (l *ChannelLog) loadLEOLocked(ctx context.Context) (uint64, error) {
	if l.loaded.Load() {
		return l.leo.Load(), nil
	}
	leo, err := l.recoverLEO(ctx)
	if err != nil {
		return 0, err
	}
	l.leo.Store(leo)
	l.loaded.Store(true)
	l.clearDurableProposalTailLocked()
	return leo, nil
}

func (l *ChannelLog) recoverLEO(ctx context.Context) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var prefixBuf [128]byte
	var prefix []byte
	if l.appendKeyCache != nil && len(l.appendKeyCache.rowPrefix) > 0 {
		prefix = l.appendKeyCache.rowPrefix
	} else {
		prefix = appendMessageTableKey(prefixBuf[:0], l.key, keycodec.SpaceRow)
	}
	var endBuf [128]byte
	end := appendPrefixEnd(endBuf[:0], prefix)

	var leo uint64
	if err := l.db.engine.ViewIter(prefix, end, func(iter *engine.Iter) error {
		// Row keys are ordered by ascending (seq, familyID), so stepping
		// backward from Last locates the highest header sequence in O(1).
		for ok := iter.Last(); ok; ok = iter.Prev() {
			if err := ctx.Err(); err != nil {
				return err
			}
			seq, familyID, valid := decodeMessageRowKeyWithPrefix(prefix, iter.KeyView())
			if !valid || familyID != messageHeaderFamilyID {
				continue
			}
			leo = seq
			return nil
		}
		return nil
	}); err != nil {
		return 0, err
	}
	if state, ok, err := l.loadRetentionState(ctx); err != nil {
		return 0, err
	} else if ok && state.RetainedMaxSeq > leo {
		leo = state.RetainedMaxSeq
	}
	return leo, nil
}
