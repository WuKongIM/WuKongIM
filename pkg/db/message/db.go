package message

import (
	"sync"
	"sync/atomic"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

// MessageDB owns channel-scoped message log storage.
type MessageDB struct {
	// engine is the shared physical message store closed by this domain.
	engine *engine.DB
	// mqttStorage owns bounded replica reservations reconstructed before admission.
	mqttStorage *mqttStorageBudget
	// registry owns canonical entries and database operation admission.
	registry *channelRegistry
	// latestIndex tracks canonical global-index startup readiness.
	latestIndex *latestMessageIndexState
	// idempotencyNegativeFilterSkips counts durable negative point reads avoided
	// across all active and reclaimed channels since this DB opened.
	idempotencyNegativeFilterSkips atomic.Uint64
	// idempotencyPointReads counts possible membership hits verified durably.
	idempotencyPointReads atomic.Uint64
	// sequencedExactFreshAppends counts fresh exact proposals whose allocator
	// proof permits redundant future-key absence reads to be omitted.
	sequencedExactFreshAppends atomic.Uint64
	// durablePredecessorValidations counts exact predecessor checks that fall
	// back to the complete durable proof after a canonical warm-state miss.
	durablePredecessorValidations atomic.Uint64
	// durablePredecessorCacheHits counts fresh exact extensions validated from
	// the committed canonical or warm tail without durable predecessor reads.
	durablePredecessorCacheHits atomic.Uint64
	// ordinaryIndexEpoch fences absence proofs across backup imports, whose
	// raw batches do not write through existing canonical channel entries.
	ordinaryIndexEpoch atomic.Uint64
	// retentionGeneration and retentionWriters fence retention reads across all
	// typed mutations and raw imports without blocking foreground readers.
	retentionGeneration atomic.Uint64
	retentionWriters    atomic.Int64

	// closeOnce ensures the physical engine closes exactly once.
	closeOnce sync.Once
	// closeErr preserves the first physical close result.
	closeErr error
}

// NewDB creates a MessageDB backed by engine.
func NewDB(engine *engine.DB) *MessageDB {
	db := &MessageDB{
		engine:      engine,
		registry:    newChannelRegistry(),
		latestIndex: newLatestMessageIndexState(),
	}
	// Start at epoch 1 so zero always represents an unproven or invalidated state.
	db.ordinaryIndexEpoch.Store(1)
	db.initializeLatestMessageIndex()
	return db
}

// Channel returns a typed handle for one channel log.
func (db *MessageDB) Channel(key ChannelKey, id ChannelID) (*ChannelLog, error) {
	if db == nil || db.registry == nil {
		return nil, dberrors.ErrClosed
	}
	return db.registry.acquire(db, key, id)
}

// Close rejects new work, drains active operations and pins, and closes the backing engine once.
func (db *MessageDB) Close() error {
	return db.closeWithBeforeEngineClose(nil)
}

func (db *MessageDB) closeWithBeforeEngineClose(before func()) error {
	if db == nil {
		return nil
	}
	db.closeOnce.Do(func() {
		if db.registry != nil {
			db.registry.beginClose()
			db.registry.waitForDrain()
			db.registry.detachEntries()
		}
		eng := db.engine
		db.engine = nil
		if before != nil {
			before()
		}
		if eng != nil {
			db.closeErr = eng.Close()
		}
	})
	return db.closeErr
}

func (db *MessageDB) beginUse() error {
	if db == nil || db.registry == nil || !db.registry.beginOperation() {
		return dberrors.ErrClosed
	}
	if db.engine == nil {
		db.registry.endOperation()
		return dberrors.ErrClosed
	}
	return nil
}

func (db *MessageDB) endUse() {
	if db != nil && db.registry != nil {
		db.registry.endOperation()
	}
}
