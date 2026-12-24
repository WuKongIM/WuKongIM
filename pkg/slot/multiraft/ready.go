package multiraft

import (
	"context"

	raft "go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

func (s *storageAdapter) load(ctx context.Context) (BootstrapState, raftpb.Snapshot, *loadedMemoryStorage, error) {
	state, err := s.storage.InitialState(ctx)
	if err != nil {
		return BootstrapState{}, raftpb.Snapshot{}, nil, err
	}

	snap, err := s.storage.Snapshot(ctx)
	if err != nil {
		return BootstrapState{}, raftpb.Snapshot{}, nil, err
	}
	return s.loadSnapshot(ctx, state, snap)
}

// loadSnapshot initializes Raft memory from either a full legacy snapshot or
// the metadata of a pinned startup stream.
func (s *storageAdapter) loadSnapshot(ctx context.Context, state BootstrapState, snap raftpb.Snapshot) (BootstrapState, raftpb.Snapshot, *loadedMemoryStorage, error) {
	memory := raft.NewMemoryStorage()

	if !raft.IsEmptySnap(snap) {
		if err := memory.ApplySnapshot(snapshotWithoutData(snap)); err != nil {
			return BootstrapState{}, raftpb.Snapshot{}, nil, err
		}
	}

	first, err := s.storage.FirstIndex(ctx)
	if err != nil {
		return BootstrapState{}, raftpb.Snapshot{}, nil, err
	}
	// Defensively start strictly after the authoritative snapshot even if a
	// storage adapter reports an inconsistent earlier first index.
	if !raft.IsEmptySnap(snap) && first <= snap.Metadata.Index {
		first = snap.Metadata.Index + 1
	}
	last, err := s.storage.LastIndex(ctx)
	if err != nil {
		return BootstrapState{}, raftpb.Snapshot{}, nil, err
	}
	if last >= first && last > 0 {
		entries, err := s.storage.Entries(ctx, first, last+1, maxSizePerMsg(0))
		if err != nil {
			return BootstrapState{}, raftpb.Snapshot{}, nil, err
		}
		if len(entries) > 0 {
			if err := memory.Append(entries); err != nil {
				return BootstrapState{}, raftpb.Snapshot{}, nil, err
			}
		}
	}

	if !raft.IsEmptyHardState(state.HardState) {
		if err := memory.SetHardState(state.HardState); err != nil {
			return BootstrapState{}, raftpb.Snapshot{}, nil, err
		}
	}

	loadedConfState := state.ConfState
	if !raft.IsEmptySnap(snap) {
		loadedConfState = snap.Metadata.ConfState
	}
	return state, snap, newLoadedMemoryStorage(memory, s.storage, loadedConfState), nil
}

func (s *storageAdapter) persistReady(ctx context.Context, ready raft.Ready) error {
	persist, err := s.persistReadyDurable(ctx, ready)
	if err != nil {
		return err
	}
	return s.applyReadyToMemory(persist)
}

func (s *storageAdapter) persistReadyDurable(ctx context.Context, ready raft.Ready) (PersistentState, error) {
	return s.persistReadyDurableInto(ctx, ready, nil)
}

func (s *storageAdapter) persistReadyDurableInto(ctx context.Context, ready raft.Ready, hsBuf *raftpb.HardState) (PersistentState, error) {
	persist := PersistentState{}
	needsSave := false

	if !raft.IsEmptyHardState(ready.HardState) {
		if hsBuf != nil {
			*hsBuf = ready.HardState
			persist.HardState = hsBuf
		} else {
			hs := ready.HardState
			persist.HardState = &hs
		}
		needsSave = true
	}
	if len(ready.Entries) > 0 {
		persist.Entries = append([]raftpb.Entry(nil), ready.Entries...)
		needsSave = true
	}
	if !raft.IsEmptySnap(ready.Snapshot) {
		snap := ready.Snapshot
		persist.Snapshot = &snap
		needsSave = true
	}

	if needsSave {
		if err := s.storage.Save(ctx, persist); err != nil {
			return PersistentState{}, err
		}
	}
	return persist, nil
}

func (s *storageAdapter) applyReadyToMemory(persist PersistentState) error {
	if persist.Snapshot != nil {
		if err := s.memory.ApplySnapshot(*persist.Snapshot); err != nil {
			return err
		}
	}
	if len(persist.Entries) > 0 {
		if err := s.memory.Append(persist.Entries); err != nil {
			return err
		}
	}
	if persist.HardState != nil {
		if err := s.memory.SetHardState(*persist.HardState); err != nil {
			return err
		}
	}
	return nil
}
