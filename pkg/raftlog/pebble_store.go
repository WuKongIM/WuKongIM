package raftlog

import (
	"bytes"
	"context"
	"errors"
	"os"

	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	raft "go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

type pebbleStore struct {
	db    *DB
	scope Scope
}

var _ multiraft.ExternalSnapshotStorage = (*pebbleStore)(nil)
var _ multiraft.AtomicSnapshotAppliedStorage = (*pebbleStore)(nil)
var _ multiraft.NonRetainingSnapshotStorage = (*pebbleStore)(nil)

// DoesNotRetainSnapshotData reports true because pebbleStore synchronously
// writes snapshot payload chunks to disk and strips Snapshot.Data via
// withoutSnapshotData before publishing or returning.
func (s *pebbleStore) DoesNotRetainSnapshotData() bool {
	return true
}

// snapshotSavePlan describes the metadata and external IO needed for a snapshot save.
type snapshotSavePlan struct {
	// Metadata is the incoming snapshot metadata without payload bytes.
	Metadata raftpb.SnapshotMetadata
	// ExistingManifest is set when a same-index snapshot is already durably stored.
	ExistingManifest *SnapshotManifest
	// NeedsExternalWrite is true when payload chunks must be staged externally.
	NeedsExternalWrite bool
}

func (s *pebbleStore) InitialState(ctx context.Context) (multiraft.BootstrapState, error) {
	_ = ctx

	meta, ok, err := s.ensureMeta()
	if err != nil {
		return multiraft.BootstrapState{}, err
	}
	configAppliedIndex, err := s.loadConfigAppliedIndex()
	if err != nil {
		return multiraft.BootstrapState{}, err
	}
	if ok {
		hs, err := s.loadHardState()
		if err != nil {
			return multiraft.BootstrapState{}, err
		}
		return multiraft.BootstrapState{
			HardState:          hs,
			ConfState:          cloneConfState(meta.ConfState),
			AppliedIndex:       meta.AppliedIndex,
			ConfigAppliedIndex: configAppliedIndex,
		}, nil
	}

	hs, err := s.loadHardState()
	if err != nil {
		return multiraft.BootstrapState{}, err
	}
	appliedIndex, err := s.loadAppliedIndex()
	if err != nil {
		return multiraft.BootstrapState{}, err
	}
	entries, err := s.loadEntries(0, 0)
	if err != nil {
		return multiraft.BootstrapState{}, err
	}
	confState, err := deriveConfState(raftpb.Snapshot{}, entries, hs.Commit)
	if err != nil {
		return multiraft.BootstrapState{}, err
	}
	return multiraft.BootstrapState{
		HardState:          hs,
		ConfState:          confState,
		AppliedIndex:       appliedIndex,
		ConfigAppliedIndex: configAppliedIndex,
	}, nil
}

func (s *pebbleStore) Entries(ctx context.Context, lo, hi, maxSize uint64) ([]raftpb.Entry, error) {
	_ = ctx

	entries, err := s.loadEntries(lo, hi)
	if err != nil {
		return nil, err
	}

	var (
		out  []raftpb.Entry
		size uint64
	)
	for _, entry := range entries {
		if maxSize > 0 && len(out) > 0 && size+uint64(entry.Size()) > maxSize {
			break
		}
		size += uint64(entry.Size())
		out = append(out, cloneEntry(entry))
	}
	return out, nil
}

func (s *pebbleStore) Term(ctx context.Context, index uint64) (uint64, error) {
	_ = ctx

	var entry raftpb.Entry
	if err := s.loadProto(encodeEntryKey(s.scope, index), &entry); err != nil {
		return 0, err
	}
	if entry.Index == index {
		return entry.Term, nil
	}

	meta, _, err := s.ensureMeta()
	if err != nil {
		return 0, err
	}
	if meta.SnapshotIndex == index {
		return meta.SnapshotTerm, nil
	}
	return 0, nil
}

func (s *pebbleStore) FirstIndex(ctx context.Context) (uint64, error) {
	_ = ctx

	meta, _, err := s.ensureMeta()
	if err != nil {
		return 0, err
	}
	return meta.FirstIndex, nil
}

func (s *pebbleStore) LastIndex(ctx context.Context) (uint64, error) {
	_ = ctx

	meta, _, err := s.ensureMeta()
	if err != nil {
		return 0, err
	}
	return meta.LastIndex, nil
}

// LogRangeBytes returns Pebble's conservative disk estimate for Raft entries
// in the half-open [lo, hi) interval.
func (s *pebbleStore) LogRangeBytes(ctx context.Context, lo, hi uint64) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if hi <= lo {
		return 0, nil
	}
	return s.db.db.EstimateDiskUsage(encodeEntryKey(s.scope, lo), encodeEntryKey(s.scope, hi))
}

func (s *pebbleStore) Snapshot(ctx context.Context) (raftpb.Snapshot, error) {
	_ = ctx
	return s.loadSnapshot(ctx)
}

func (s *pebbleStore) Save(ctx context.Context, st multiraft.PersistentState) error {
	unlock := s.db.lockScopeMutation(s.scope)
	defer unlock()

	if st.Snapshot == nil {
		req := acquireWriteRequest()
		defer releaseWriteRequest(req)
		req.scope = s.scope
		req.kind = writeOpSave
		if st.HardState != nil {
			req.inlineHardState = *st.HardState
			req.save.state.HardState = &req.inlineHardState
		}
		req.save.state.Entries = st.Entries
		return s.db.submitWrite(req)
	}

	writeState := withoutSnapshotData(st)
	var staged *stagedSnapshot
	plan, err := s.db.planSnapshotSave(ctx, s.scope, *st.Snapshot)
	if err != nil {
		return err
	}
	writeState.Snapshot = &plan.Metadata
	if len(writeState.Entries) > 0 {
		writeState.Entries = filterEntriesAfterSnapshot(writeState.Entries, plan.Metadata.Index)
	}
	if !plan.NeedsExternalWrite {
		writeState.SnapshotManifest = cloneSnapshotManifestPtr(plan.ExistingManifest)
	} else {
		staged, err = s.db.prepareAndWriteSnapshot(ctx, s.scope, *st.Snapshot)
		if err != nil {
			return err
		}
		writeState.SnapshotManifest = cloneSnapshotManifestPtr(&staged.manifest)
	}

	req := acquireWriteRequest()
	defer releaseWriteRequest(req)
	req.scope = s.scope
	req.kind = writeOpSave
	req.save.state = writeState
	if staged == nil {
		return s.db.submitWrite(req)
	}

	err = s.db.publishSnapshotAndCommit(staged, req)
	if err == nil {
		s.db.startSnapshotGC()
	}
	return err
}

// SaveSnapshotWithApplied stages external snapshot chunks without holding the
// per-scope mutation lock, then atomically publishes the snapshot manifest and
// advances AppliedIndex monotonically in one Pebble write batch.
func (s *pebbleStore) SaveSnapshotWithApplied(
	ctx context.Context,
	snapshot raftpb.Snapshot,
	appliedIndex uint64,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	prePlan, err := s.db.planSnapshotSave(ctx, s.scope, snapshot)
	if err != nil {
		return err
	}
	var staged *stagedSnapshot
	if prePlan.NeedsExternalWrite {
		staged, err = s.db.prepareAndWriteSnapshot(ctx, s.scope, snapshot)
		if err != nil {
			return err
		}
	}
	cleanupStagedTmp := func() {
		if staged == nil {
			return
		}
		_ = cleanupStagedTmpPreservingError(staged, nil)
		if staged.tmpRegistered {
			s.db.snapshotLifecycleMu.Lock()
			s.db.removeActiveSnapshotPathLocked(staged.tmpDir)
			staged.tmpRegistered = false
			s.db.snapshotLifecycleMu.Unlock()
		}
		staged = nil
	}
	defer cleanupStagedTmp()

	unlock := s.db.lockScopeMutation(s.scope)
	defer unlock()

	plan, err := s.db.planSnapshotSave(ctx, s.scope, snapshot)
	if err != nil {
		return err
	}
	writeState := withoutSnapshotData(multiraft.PersistentState{Snapshot: &snapshot})
	writeState.Snapshot = &plan.Metadata
	if !plan.NeedsExternalWrite {
		cleanupStagedTmp()
		writeState.SnapshotManifest = cloneSnapshotManifestPtr(plan.ExistingManifest)
	} else {
		if staged == nil {
			staged, err = s.db.prepareAndWriteSnapshot(ctx, s.scope, snapshot)
			if err != nil {
				return err
			}
		}
		writeState.SnapshotManifest = cloneSnapshotManifestPtr(&staged.manifest)
	}

	req := acquireWriteRequest()
	defer releaseWriteRequest(req)
	req.scope = s.scope
	req.kind = writeOpSave
	req.save = saveOp{
		state:           writeState,
		minAppliedIndex: appliedIndex,
	}
	if staged == nil {
		return s.db.submitWrite(req)
	}

	activeStaged := staged
	staged = nil
	err = s.db.publishSnapshotAndCommit(activeStaged, req)
	if err == nil {
		s.db.startSnapshotGC()
	}
	return err
}

// ReplaceSnapshot atomically publishes a different recovery snapshot at the
// exact durable applied boundary. It is intentionally separate from Save so
// ordinary Raft persistence cannot silently rewrite same-index history.
func (s *pebbleStore) ReplaceSnapshot(
	ctx context.Context,
	snapshot raftpb.Snapshot,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	unlock := s.db.lockScopeMutation(s.scope)
	defer unlock()

	view, err := s.loadSnapshotMetaView(ctx)
	if err != nil {
		return err
	}
	if snapshot.Metadata.Index == 0 ||
		snapshot.Metadata.Index != view.meta.AppliedIndex {
		return errors.New(
			"raftstorage: external snapshot must match durable applied index",
		)
	}
	staged, err := s.db.prepareAndWriteSnapshot(ctx, s.scope, snapshot)
	if err != nil {
		return err
	}
	writeState := withoutSnapshotData(multiraft.PersistentState{
		Snapshot: &snapshot,
	})
	writeState.Snapshot = &raftpb.SnapshotMetadata{
		Index: staged.manifest.Index,
		Term:  staged.manifest.Term,
		ConfState: cloneConfState(
			staged.manifest.ConfState,
		),
	}
	writeState.SnapshotManifest = cloneSnapshotManifestPtr(&staged.manifest)
	err = s.db.publishSnapshotAndCommit(staged, &writeRequest{
		scope: s.scope,
		op: saveOp{
			state:                writeState,
			allowSnapshotReplace: true,
		},
		done: make(chan error, 1),
	})
	if err == nil {
		s.db.startSnapshotGC()
	}
	return err
}

func (s *pebbleStore) MarkApplied(ctx context.Context, index uint64) error {
	_ = ctx

	unlock := s.db.lockScopeMutation(s.scope)
	defer unlock()

	req := acquireWriteRequest()
	defer releaseWriteRequest(req)
	req.scope = s.scope
	req.kind = writeOpMarkApplied
	req.markIndex = index
	return s.db.submitWrite(req)
}

func (s *pebbleStore) MarkConfigApplied(ctx context.Context, index uint64) error {
	_ = ctx

	unlock := s.db.lockScopeMutation(s.scope)
	defer unlock()

	req := acquireWriteRequest()
	defer releaseWriteRequest(req)
	req.scope = s.scope
	req.kind = writeOpMarkConfigApplied
	req.markIndex = index
	return s.db.submitWrite(req)
}

// planSnapshotSave validates a snapshot save using only Pebble metadata and manifest bytes.
func (db *DB) planSnapshotSave(ctx context.Context, scope Scope, snap raftpb.Snapshot) (snapshotSavePlan, error) {
	if err := ctx.Err(); err != nil {
		return snapshotSavePlan{}, err
	}
	store := &pebbleStore{db: db, scope: scope}
	view, err := store.loadSnapshotMetaView(ctx)
	if err != nil {
		return snapshotSavePlan{}, err
	}
	manifest := view.manifest

	plan := snapshotSavePlan{Metadata: cloneSnapshotMetadata(snap.Metadata)}
	if !view.hasManifest {
		plan.NeedsExternalWrite = true
		return plan, nil
	}
	if snap.Metadata.Index < manifest.Index {
		return snapshotSavePlan{}, raft.ErrSnapOutOfDate
	}
	if snap.Metadata.Index > manifest.Index {
		plan.NeedsExternalWrite = true
		return plan, nil
	}

	if snap.Metadata.Term != manifest.Term || !confStateEqual(snap.Metadata.ConfState, manifest.ConfState) || uint64(len(snap.Data)) != manifest.TotalSize || !bytes.Equal(snapshotChecksum(snap.Data), manifest.WholeChecksum) {
		return snapshotSavePlan{}, errors.New("raftstorage: same-index snapshot does not match existing manifest")
	}
	plan.ExistingManifest = cloneSnapshotManifestPtr(&manifest)
	return plan, nil
}

func (db *DB) prepareAndWriteSnapshot(ctx context.Context, scope Scope, snap raftpb.Snapshot) (*stagedSnapshot, error) {
	for {
		staged, err := db.snapshotStore.prepare(ctx, scope, snap)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(staged.finalDir); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return nil, err
		}

		unregisterTmp := db.registerActiveSnapshotPath(staged.tmpDir)
		keepTmpActive := false
		defer func() {
			if !keepTmpActive {
				unregisterTmp()
			}
		}()
		err = db.snapshotStore.write(ctx, staged, snap.Data)
		if err != nil {
			return nil, cleanupStagedTmpPreservingError(staged, err)
		}
		staged.tmpRegistered = true
		keepTmpActive = true
		return staged, nil
	}
}

func (db *DB) publishSnapshotAndCommit(staged *stagedSnapshot, req *writeRequest) (retErr error) {
	published := false
	cleanupPublishedOnFailure := false
	db.snapshotLifecycleMu.Lock()
	// Keep both tmpDir and finalDir protected while renaming so concurrent
	// snapshot GC cannot delete either path during the transition, without
	// holding snapshotLifecycleMu across disk fsyncs or Pebble WAL commits.
	db.addActiveSnapshotPathLocked(staged.finalDir)
	db.snapshotLifecycleMu.Unlock()
	unregisterTmp := func() {
		if !staged.tmpRegistered {
			return
		}
		db.snapshotLifecycleMu.Lock()
		db.removeActiveSnapshotPathLocked(staged.tmpDir)
		staged.tmpRegistered = false
		db.snapshotLifecycleMu.Unlock()
	}
	defer func() {
		// Worker failures leave unreferenced final dirs for retry/GC; pre-worker failures are cleaned
		// while finalDir is still protected from concurrent GC.
		if retErr != nil && published && cleanupPublishedOnFailure {
			db.removePublishedSnapshotDir(staged)
		}
		unregisterTmp()
		db.snapshotLifecycleMu.Lock()
		db.removeActiveSnapshotPathLocked(staged.finalDir)
		db.snapshotLifecycleMu.Unlock()
	}()

	if err := db.snapshotStore.publishFinal(staged); err != nil {
		db.removePublishedSnapshotDirIfRenamed(staged)
		return cleanupStagedTmpPreservingError(staged, err)
	}
	unregisterTmp()
	published = true
	cleanupPublishedOnFailure = true
	if db.snapshotAfterPublishTestHook != nil {
		if err := db.snapshotAfterPublishTestHook(staged); err != nil {
			return err
		}
	}
	err := db.submitWrite(req)
	if err == nil || !errors.Is(err, errWriteNotEnqueued) {
		cleanupPublishedOnFailure = false
	}
	return err
}

func (db *DB) removePublishedSnapshotDir(staged *stagedSnapshot) {
	if staged == nil || staged.finalDir == "" {
		return
	}
	_ = os.RemoveAll(staged.finalDir)
}

func (db *DB) removePublishedSnapshotDirIfRenamed(staged *stagedSnapshot) {
	if staged == nil || staged.tmpDir == "" || staged.finalDir == "" {
		return
	}
	if _, err := os.Stat(staged.tmpDir); !os.IsNotExist(err) {
		return
	}
	if _, err := os.Stat(staged.finalDir); err == nil {
		db.removePublishedSnapshotDir(staged)
	}
}

func (db *DB) addActiveSnapshotPathLocked(path string) {
	path = normalizeSnapshotLifecyclePath(path)
	if path == "" {
		return
	}
	if db.activeSnapshotPaths == nil {
		db.activeSnapshotPaths = make(map[string]int)
	}
	db.activeSnapshotPaths[path]++
}

func (db *DB) removeActiveSnapshotPathLocked(path string) {
	path = normalizeSnapshotLifecyclePath(path)
	if path == "" {
		return
	}
	if count := db.activeSnapshotPaths[path]; count <= 1 {
		delete(db.activeSnapshotPaths, path)
	} else {
		db.activeSnapshotPaths[path] = count - 1
	}
}
