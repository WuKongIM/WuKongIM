package meta

import (
	"slices"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

// Shard is a typed metadata handle for one hash slot.
type Shard struct {
	db       *MetaDB
	hashSlot HashSlot
	// readSnapshot is set only on private, request-scoped read handles. It is
	// never installed in the canonical shard registry or returned to callers.
	readSnapshot *engine.Snapshot
}

func (s *Shard) newTableReadIter(span engine.Span, opts engine.IterOptions) (*engine.Iter, error) {
	if s.readSnapshot != nil {
		return s.readSnapshot.NewIter(span, opts)
	}
	return s.db.engine.NewIter(span, opts)
}

func (s *Shard) acquireTableReadIter(start, end []byte) (*engine.Iter, error) {
	if s.readSnapshot != nil {
		return s.readSnapshot.AcquireViewIter(start, end)
	}
	return s.db.engine.AcquireViewIter(start, end)
}

func (s *Shard) viewTableReadIter(span engine.Span, fn func(*engine.Iter) error) error {
	if s.readSnapshot != nil {
		return s.readSnapshot.ViewIter(span.Start, span.End, fn)
	}
	return s.db.engine.ViewIter(span.Start, span.End, fn)
}

// HashSlot returns the shard hash slot.
func (s *Shard) HashSlot() HashSlot {
	if s == nil {
		return 0
	}
	return s.hashSlot
}

func orderedHashSlots(hashSlots []HashSlot) []HashSlot {
	if len(hashSlots) == 0 {
		return nil
	}
	if len(hashSlots) == 1 {
		return []HashSlot{hashSlots[0]}
	}
	ordered := make([]HashSlot, len(hashSlots))
	copy(ordered, hashSlots)
	slices.Sort(ordered)
	return slices.Compact(ordered)
}
