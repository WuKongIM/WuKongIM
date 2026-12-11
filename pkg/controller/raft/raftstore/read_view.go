package raftstore

import (
	raft "go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

// storageReadView is immutable after publication. Payloads belong to the
// writer's already-cloned immutable records; entries has cap == len so writer
// tail appends never overwrite published indices and truncations detach COW.
type storageReadView struct {
	// hardState and appliedIndex describe the last successful durable cut.
	hardState    raftpb.HardState
	appliedIndex uint64
	// confState owns all four slices, independently of mutable writer metadata.
	confState raftpb.ConfState
	// snapshot borrows immutable writer-owned snapshot data and metadata.
	snapshot raftpb.Snapshot
	// entries is an immutable capacity-bounded prefix view of the uncompacted suffix.
	entries []raftpb.Entry
	// entriesSorted reports whether entries has strictly ascending Raft indexes.
	entriesSorted bool
}

var emptyStorageReadView storageReadView

// publishReadViewLocked runs during construction or after successful physical
// persistence under mu. Tail appends publish a capacity-bounded slice view of
// s.entries (O(1), copy-on-write on truncation/compaction) and unchanged
// ConfState views are reused directly.
func (s *Store) publishReadViewLocked() {
	previous := s.readState.Load()
	var entries []raftpb.Entry
	entriesSorted := s.entriesSorted
	if !s.entriesDirty && previous != nil {
		entries = previous.entries
		entriesSorted = previous.entriesSorted
	} else if len(s.entries) > 0 {
		entries = s.entries[:len(s.entries):len(s.entries)]
		s.entriesShared = true
	}
	var confState raftpb.ConfState
	if !s.confStateDirty && previous != nil {
		confState = previous.confState
	} else {
		confState = cloneConfState(s.meta.ConfState)
		s.confStateDirty = false
	}
	s.readState.Store(&storageReadView{
		hardState:     s.meta.HardState,
		appliedIndex:  s.meta.AppliedIndex,
		confState:     confState,
		snapshot:      s.snapshot,
		entries:       entries,
		entriesSorted: entriesSorted,
	})
	s.entriesDirty = false
}

func (s *Store) currentReadView() *storageReadView {
	if view := s.readState.Load(); view != nil {
		return view
	}
	return &emptyStorageReadView
}

// AppliedIndex returns the durable local applied Raft index.
func (s *Store) AppliedIndex() uint64 {
	view := s.currentReadView()
	return view.appliedIndex
}

// InitialState returns the durable Raft hard state and latest known conf state.
func (s *Store) InitialState() (raftpb.HardState, raftpb.ConfState, error) {
	view := s.currentReadView()
	return view.hardState, cloneConfState(view.confState), nil
}

// Entries returns a range of Raft log entries.
func (s *Store) Entries(lo, hi, maxSize uint64) ([]raftpb.Entry, error) {
	view := s.currentReadView()
	if lo <= view.snapshot.Metadata.Index {
		return nil, raft.ErrCompacted
	}
	if hi <= lo {
		return nil, nil
	}
	if view.entriesSorted {
		start := findEntryIndex(view.entries, lo)
		if start < 0 {
			return nil, raft.ErrUnavailable
		}
		limit := min(hi-lo, uint64(len(view.entries)-start))
		out := make([]raftpb.Entry, 0, limit)
		var size uint64
		for _, entry := range view.entries[start:] {
			if entry.Index >= hi {
				break
			}
			if maxSize > 0 && len(out) > 0 && size+uint64(entry.Size()) > maxSize {
				break
			}
			size += uint64(entry.Size())
			out = append(out, cloneEntry(entry))
		}
		return out, nil
	}
	out := make([]raftpb.Entry, 0, hi-lo)
	var size uint64
	for _, entry := range view.entries {
		if entry.Index < lo {
			continue
		}
		if entry.Index >= hi {
			break
		}
		if maxSize > 0 && len(out) > 0 && size+uint64(entry.Size()) > maxSize {
			break
		}
		size += uint64(entry.Size())
		out = append(out, cloneEntry(entry))
	}
	if len(out) == 0 && hi > lo {
		return nil, raft.ErrUnavailable
	}
	if out[0].Index != lo {
		return nil, raft.ErrUnavailable
	}
	return out, nil
}

// Term returns the term for a Raft log index.
func (s *Store) Term(index uint64) (uint64, error) {
	view := s.currentReadView()
	if index == view.snapshot.Metadata.Index {
		return view.snapshot.Metadata.Term, nil
	}
	if index < view.snapshot.Metadata.Index {
		return 0, raft.ErrCompacted
	}
	if view.entriesSorted {
		if pos := findEntryIndex(view.entries, index); pos >= 0 {
			return view.entries[pos].Term, nil
		}
		return 0, raft.ErrUnavailable
	}
	for _, entry := range view.entries {
		if entry.Index == index {
			return entry.Term, nil
		}
	}
	return 0, raft.ErrUnavailable
}

// findEntryIndex locates index in a strictly ascending entry slice in O(1) for
// contiguous Raft logs and O(log N) when gaps exist.
func findEntryIndex(entries []raftpb.Entry, index uint64) int {
	n := len(entries)
	if n == 0 {
		return -1
	}
	first := entries[0].Index
	if index < first || index > entries[n-1].Index {
		return -1
	}
	if off := index - first; off < uint64(n) && entries[off].Index == index {
		return int(off)
	}
	lo, hi := 0, n-1
	for lo <= hi {
		mid := int(uint(lo+hi) >> 1)
		midIdx := entries[mid].Index
		if midIdx == index {
			return mid
		}
		if midIdx < index {
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return -1
}

// FirstIndex returns the first available log index after the snapshot.
func (s *Store) FirstIndex() (uint64, error) {
	view := s.currentReadView()
	if view.snapshot.Metadata.Index > 0 {
		return view.snapshot.Metadata.Index + 1, nil
	}
	if len(view.entries) > 0 {
		return view.entries[0].Index, nil
	}
	return 1, nil
}

// LastIndex returns the last available log index or snapshot index.
func (s *Store) LastIndex() (uint64, error) {
	view := s.currentReadView()
	if len(view.entries) > 0 {
		return view.entries[len(view.entries)-1].Index, nil
	}
	return view.snapshot.Metadata.Index, nil
}

// Snapshot returns the latest durable snapshot.
func (s *Store) Snapshot() (raftpb.Snapshot, error) {
	view := s.currentReadView()
	return cloneSnapshot(view.snapshot), nil
}
