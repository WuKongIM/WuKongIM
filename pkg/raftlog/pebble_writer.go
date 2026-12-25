package raftlog

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/cockroachdb/pebble/v2"
	raft "go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

type writeOpKind uint8

const (
	writeOpCustom writeOpKind = iota
	writeOpSave
	writeOpMarkApplied
	writeOpMarkConfigApplied
)

const (
	maxWriteWorkerMarshalBufCap    = 256 << 10
	maxRetainedRaftWriteBatchBytes = 256 << 10
)

type writeRequest struct {
	scope           Scope
	kind            writeOpKind
	op              writeOp
	save            saveOp
	inlineHardState raftpb.HardState
	markIndex       uint64
	done            chan error
	pooled          bool
}

var writeRequestPool = sync.Pool{
	New: func() any {
		return &writeRequest{
			done:   make(chan error, 1),
			pooled: true,
		}
	},
}

func acquireWriteRequest() *writeRequest {
	req := writeRequestPool.Get().(*writeRequest)
	req.scope = Scope{}
	req.kind = writeOpCustom
	req.op = nil
	req.save = saveOp{}
	req.inlineHardState = raftpb.HardState{}
	req.markIndex = 0
	req.pooled = true
	return req
}

func releaseWriteRequest(req *writeRequest) {
	if req == nil || !req.pooled {
		return
	}
	req.scope = Scope{}
	req.kind = writeOpCustom
	req.op = nil
	req.save = saveOp{}
	req.inlineHardState = raftpb.HardState{}
	req.markIndex = 0
	writeRequestPool.Put(req)
}

type writeWorkerScratch struct {
	reqs       []*writeRequest
	stateCache map[Scope]*scopeWriteState
	stateBuf   []scopeWriteState
	marshalBuf []byte
	// store avoids per-request pebbleStore heap escapes caused by the
	// interface dispatch in the custom writeOp fallback branch.
	store pebbleStore
	// batch is a single-worker reusable Pebble write batch reset after healthy
	// commits within maxRetainedRaftWriteBatchBytes and disposed on any error,
	// panic, oversized flush, or worker exit.
	batch *pebble.Batch
}

func (s *writeWorkerScratch) closeBatch() {
	if s == nil || s.batch == nil {
		return
	}
	_ = s.batch.Close()
	s.batch = nil
}

var errDBClosing = errors.New("raftstorage: db closing")

var errWriteNotEnqueued = errors.New("raftstorage: write request not enqueued")

// writeNotEnqueuedError preserves the user-visible cause while classifying pre-worker failures.
type writeNotEnqueuedError struct {
	cause error
}

func (e writeNotEnqueuedError) Error() string {
	return e.cause.Error()
}

func (e writeNotEnqueuedError) Unwrap() error {
	return e.cause
}

func (e writeNotEnqueuedError) Is(target error) bool {
	return target == errWriteNotEnqueued
}

type writeOp interface {
	apply(batch *pebble.Batch, state *scopeWriteState, store *pebbleStore) error
}

// persistentWriteState is the worker-safe form of a raft write request.
type persistentWriteState struct {
	// HardState is the optional raft hard state to persist.
	HardState *raftpb.HardState
	// Entries are log entries retained after snapshot compaction filtering.
	Entries []raftpb.Entry
	// Snapshot is metadata-only snapshot state; payload bytes are never carried here.
	Snapshot *raftpb.SnapshotMetadata
	// SnapshotManifest is the final external payload manifest written to Pebble.
	SnapshotManifest *SnapshotManifest
}

type saveOp struct {
	state                persistentWriteState
	allowSnapshotReplace bool
	minAppliedIndex      uint64
}

type markAppliedOp struct {
	index uint64
}

type markConfigAppliedOp struct {
	index uint64
}

type scopeWriteState struct {
	hardState        raftpb.HardState
	snapshot         raftpb.Snapshot
	snapshotManifest *SnapshotManifest
	// entries contains only the active Raft tail after the recovery snapshot.
	entries []raftpb.Entry
	meta    logMeta

	// confStateValid, confStateSnapIndex, confStateCommit, and maxConfChangeIndex
	// track when meta.ConfState is provably unchanged across normal tail appends
	// so steady-state saves avoid replaying ConfChange entries from scratch.
	confStateValid     bool
	confStateSnapIndex uint64
	confStateCommit    uint64
	maxConfChangeIndex uint64
}

func (db *DB) submitWrite(req *writeRequest) error {
	db.mu.Lock()
	if db.closing {
		db.mu.Unlock()
		return writeNotEnqueuedError{cause: errDBClosing}
	}
	db.writeCh <- req
	db.mu.Unlock()
	return <-req.done
}

func (db *DB) runWriteWorker() {
	defer db.workerWG.Done()
	timer := time.NewTimer(db.options.WriteBatchMaxWait)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()

	scratch := writeWorkerScratch{
		reqs:       make([]*writeRequest, 0, min(db.options.WriteBatchMaxItems, 32)),
		stateCache: make(map[Scope]*scopeWriteState, 16),
		stateBuf:   make([]scopeWriteState, 0, 16),
		marshalBuf: make([]byte, 0, 4096),
	}
	defer scratch.closeBatch()

	var lastFlushFinishedAt time.Time
	lastBatchLen := 0

	for {
		req, ok := <-db.writeCh
		if !ok {
			return
		}

		wait := db.writeBatchWaitFor(time.Now(), lastFlushFinishedAt, lastBatchLen)
		timer.Reset(wait)
		reqs, closed, timerFired := collectWriteRequestsInto(scratch.reqs[:0], req, db.writeCh, db.options.WriteBatchMaxItems, timer.C)
		scratch.reqs = reqs
		if !timerFired && !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		batchLen := len(reqs)
		err := db.flushWriteRequestsWithScratch(reqs, &scratch)
		if db.options.AdaptiveBurstWriteBatchMaxWait > db.options.WriteBatchMaxWait {
			lastBatchLen = batchLen
			lastFlushFinishedAt = time.Now()
		}
		for i, req := range reqs {
			reqs[i] = nil
			done := req.done
			pooled := req.pooled
			done <- err
			if !pooled {
				close(done)
			}
		}
		if cap(scratch.reqs) > maxWriteBatchItems {
			scratch.reqs = nil
		} else {
			scratch.reqs = reqs[:0]
		}
		if closed {
			return
		}
	}
}

// writeBatchWaitFor selects the widened adaptive burst window only during
// genuine multi-Slot concurrency (a prior multi-item flush or queued siblings
// arriving within AdaptiveBurstIdleWindow). Idle and single-Slot sequential
// traffic always stay on the base WriteBatchMaxWait.
func (db *DB) writeBatchWaitFor(now time.Time, lastFlushFinishedAt time.Time, lastBatchLen int) time.Duration {
	base := db.options.WriteBatchMaxWait
	burst := db.options.AdaptiveBurstWriteBatchMaxWait
	if burst > base &&
		!lastFlushFinishedAt.IsZero() &&
		now.Sub(lastFlushFinishedAt) <= db.options.AdaptiveBurstIdleWindow &&
		(lastBatchLen >= 2 || len(db.writeCh) > 0) {
		return burst
	}
	return base
}

// collectWriteRequests waits for a bounded cross-scope write batch. The timer
// starts when the first request is dequeued, so an idle database never pays the
// batching delay and a busy database cannot grow a batch without bound.
func collectWriteRequests(first *writeRequest, requests <-chan *writeRequest, maxItems int, deadline <-chan time.Time) (batch []*writeRequest, closed bool, timerFired bool) {
	return collectWriteRequestsInto(nil, first, requests, maxItems, deadline)
}

func collectWriteRequestsInto(dst []*writeRequest, first *writeRequest, requests <-chan *writeRequest, maxItems int, deadline <-chan time.Time) (batch []*writeRequest, closed bool, timerFired bool) {
	batch = append(dst[:0], first)
	for len(batch) < maxItems {
		select {
		case next, ok := <-requests:
			if !ok {
				return batch, true, false
			}
			batch = append(batch, next)
		case <-deadline:
			for len(batch) < maxItems {
				select {
				case next, ok := <-requests:
					if !ok {
						return batch, true, true
					}
					batch = append(batch, next)
				default:
					return batch, false, true
				}
			}
			return batch, false, true
		}
	}
	return batch, false, false
}

func (db *DB) flushWriteRequests(reqs []*writeRequest) error {
	scratch := writeWorkerScratch{
		stateCache: make(map[Scope]*scopeWriteState, len(reqs)),
		stateBuf:   make([]scopeWriteState, 0, len(reqs)),
	}
	defer scratch.closeBatch()
	return db.flushWriteRequestsWithScratch(reqs, &scratch)
}

func (db *DB) flushWriteRequestsWithScratch(reqs []*writeRequest, scratch *writeWorkerScratch) error {
	batch := scratch.batch
	if batch == nil {
		batch = db.db.NewBatch()
		scratch.batch = batch
	} else {
		batch.Reset()
	}
	reusable := false
	defer func() {
		if reusable && len(batch.Repr()) <= maxRetainedRaftWriteBatchBytes {
			batch.Reset()
			return
		}
		scratch.closeBatch()
	}()

	if scratch.stateCache == nil {
		scratch.stateCache = make(map[Scope]*scopeWriteState, len(reqs))
	} else {
		clear(scratch.stateCache)
	}
	if cap(scratch.stateBuf) < len(reqs) {
		scratch.stateBuf = make([]scopeWriteState, 0, len(reqs))
	} else {
		scratch.stateBuf = scratch.stateBuf[:0]
	}
	defer func() {
		scratch.store = pebbleStore{}
		clear(scratch.stateCache)
		clear(scratch.stateBuf)
		if cap(scratch.stateBuf) > maxWriteBatchItems {
			scratch.stateBuf = nil
		} else {
			scratch.stateBuf = scratch.stateBuf[:0]
		}
	}()

	committed := false
	defer func() {
		if !committed {
			db.clearFailedWriteCacheTails(scratch.stateCache)
		}
	}()
	for _, req := range reqs {
		state, err := db.loadScopeWriteStateInto(scratch, req.scope)
		if err != nil {
			return err
		}
		scratch.store = pebbleStore{db: db, scope: req.scope}
		switch req.kind {
		case writeOpSave:
			if err := req.save.applyWithScratch(batch, state, &scratch.store, &scratch.marshalBuf); err != nil {
				return err
			}
		case writeOpMarkApplied:
			if err := (markAppliedOp{index: req.markIndex}).applyWithScratch(batch, state, &scratch.store, &scratch.marshalBuf); err != nil {
				return err
			}
		case writeOpMarkConfigApplied:
			if err := (markConfigAppliedOp{index: req.markIndex}).apply(batch, state, &scratch.store); err != nil {
				return err
			}
		default:
			if req.op != nil {
				if err := req.op.apply(batch, state, &scratch.store); err != nil {
					return err
				}
			}
		}
	}

	if db.writeCommitTestHook != nil {
		if err := db.writeCommitTestHook(); err != nil {
			return err
		}
	}
	if err := batch.Commit(pebble.Sync); err != nil {
		return err
	}
	db.syncEpoch.Add(1)
	for scope, state := range scratch.stateCache {
		// Snapshot, SnapshotManifest, and meta.ConfState are copy-on-write
		// immutable inside the single write worker, so publishing the committed
		// state value requires no deep clone.
		db.stateCache[scope] = *state
	}
	committed = true
	reusable = true
	return nil
}

// clearFailedWriteCacheTails releases configuration-change payloads that a
// failed pure append may have written beyond a committed cache slice's visible
// length. Clearing hidden capacity cannot change the committed entry sequence.
func (db *DB) clearFailedWriteCacheTails(states map[Scope]*scopeWriteState) {
	for scope := range states {
		cached, ok := db.stateCache[scope]
		if !ok || len(cached.entries) == cap(cached.entries) {
			continue
		}
		clear(cached.entries[len(cached.entries):cap(cached.entries)])
	}
}

func (db *DB) loadScopeWriteStateInto(scratch *writeWorkerScratch, scope Scope) (*scopeWriteState, error) {
	if state, ok := scratch.stateCache[scope]; ok {
		return state, nil
	}

	if cached, ok := db.stateCache[scope]; ok {
		// Tail replacements copy the visible entries before mutation, while pure
		// appends may reuse capacity beyond the committed slice length. Because
		// scratch.stateBuf is pre-sized to len(reqs) before the batch loop, this
		// append never reallocates and pointers stay valid for the batch.
		idx := len(scratch.stateBuf)
		scratch.stateBuf = append(scratch.stateBuf, cached)
		state := &scratch.stateBuf[idx]
		scratch.stateCache[scope] = state
		return state, nil
	}

	store := pebbleStore{db: db, scope: scope}
	view, err := store.loadSnapshotMetaView(context.Background())
	if err != nil {
		return nil, err
	}
	meta := view.meta
	manifest := view.manifest
	hasManifest := view.hasManifest
	hardState, err := store.loadHardState()
	if err != nil {
		return nil, err
	}
	activeFirst := uint64(0)
	if hasManifest && manifest.Index < math.MaxUint64 {
		activeFirst = manifest.Index + 1
	}
	entries, err := store.loadEntries(activeFirst, 0)
	if err != nil {
		return nil, err
	}
	compactCachedEntryPayloads(entries)

	loaded := scopeWriteState{
		hardState:          hardState,
		entries:            entries,
		meta:               meta,
		maxConfChangeIndex: maxConfChangeEntryIndex(entries),
	}
	if hasManifest {
		loaded.snapshot = snapshotFromManifest(manifest)
		loaded.snapshotManifest = cloneSnapshotManifestPtr(&manifest)
	}
	if !view.hasMeta {
		if err := updateLogMeta(&loaded.meta, loaded.snapshot, loaded.entries, loaded.hardState.Commit); err != nil {
			return nil, err
		}
		loaded.confStateValid = true
		loaded.confStateSnapIndex = loaded.snapshot.Metadata.Index
		loaded.confStateCommit = loaded.hardState.Commit
	}
	idx := len(scratch.stateBuf)
	scratch.stateBuf = append(scratch.stateBuf, loaded)
	state := &scratch.stateBuf[idx]
	scratch.stateCache[scope] = state
	return state, nil
}

func maxConfChangeEntryIndex(entries []raftpb.Entry) uint64 {
	var maxIndex uint64
	for i := range entries {
		t := entries[i].Type
		if (t == raftpb.EntryConfChange || t == raftpb.EntryConfChangeV2) && entries[i].Index > maxIndex {
			maxIndex = entries[i].Index
		}
	}
	return maxIndex
}

func cloneScopeWriteState(state scopeWriteState, cloneEntries bool) scopeWriteState {
	cloned := scopeWriteState{
		hardState:        state.hardState,
		snapshot:         cloneSnapshot(state.snapshot),
		snapshotManifest: cloneSnapshotManifestPtr(state.snapshotManifest),
		meta:             state.meta,
	}
	cloned.meta.ConfState = cloneConfState(state.meta.ConfState)
	if cloneEntries {
		cloned.entries = make([]raftpb.Entry, 0, len(state.entries))
		for _, entry := range state.entries {
			cloned.entries = append(cloned.entries, cloneEntry(entry))
		}
	} else {
		cloned.entries = state.entries
	}
	return cloned
}

func (op saveOp) apply(batch *pebble.Batch, state *scopeWriteState, store *pebbleStore) error {
	return op.applyWithScratch(batch, state, store, nil)
}

func (op saveOp) applyWithScratch(batch *pebble.Batch, state *scopeWriteState, store *pebbleStore, marshalBuf *[]byte) error {
	scope := store.scope
	st := op.state
	hs := state.hardState
	persistHardState := false
	if st.HardState != nil {
		hs = *st.HardState
		persistHardState = true
	} else if st.Snapshot != nil {
		persistHardState = true
	}

	snapshotIndex := uint64(0)
	if st.Snapshot != nil {
		if st.SnapshotManifest == nil {
			return errors.New("raftstorage: snapshot save missing manifest")
		}
		if st.Snapshot.Index < state.snapshot.Metadata.Index {
			return raft.ErrSnapOutOfDate
		}
		if st.Snapshot.Index == state.snapshot.Metadata.Index &&
			state.snapshotManifest != nil &&
			!snapshotManifestEquivalent(*state.snapshotManifest, *st.SnapshotManifest) &&
			(!op.allowSnapshotReplace ||
				st.Snapshot.Index != state.meta.AppliedIndex) {
			return errors.New("raftstorage: same-index snapshot manifest mismatch")
		}
		encoded, err := encodeSnapshotManifest(scope, *st.SnapshotManifest)
		if err != nil {
			return err
		}
		snapKey := encodeMetaKeyFixed(scope, recordTypeSnapshot)
		if err := batch.Set(snapKey[:], encoded, nil); err != nil {
			return err
		}
		deleteStart := encodeEntryPrefix(scope)
		if state.meta.FirstIndex > 0 {
			deleteStart = encodeEntryKey(scope, state.meta.FirstIndex)
		}
		if state.meta.FirstIndex == 0 || state.meta.FirstIndex <= st.Snapshot.Index {
			deleteEnd := encodeEntryPrefixEnd(scope)
			if st.Snapshot.Index < math.MaxUint64 {
				deleteEnd = encodeEntryKey(scope, st.Snapshot.Index+1)
			}
			if err := batch.DeleteRange(deleteStart, deleteEnd, nil); err != nil {
				return err
			}
		}
		if st.Snapshot.Index < math.MaxUint64 {
			state.meta.FirstIndex = st.Snapshot.Index + 1
		} else {
			state.meta.FirstIndex = math.MaxUint64
		}
		if hs.Commit < st.Snapshot.Index {
			hs.Commit = st.Snapshot.Index
		}
		state.snapshot = raftpb.Snapshot{Metadata: cloneSnapshotMetadata(*st.Snapshot)}
		state.snapshotManifest = cloneSnapshotManifestPtr(st.SnapshotManifest)
		state.entries = trimCachedEntriesAfterSnapshot(state.entries, st.Snapshot.Index)
		state.confStateValid = false
		state.maxConfChangeIndex = maxConfChangeEntryIndex(state.entries)
		snapshotIndex = st.Snapshot.Index
	}

	entries := st.Entries
	if snapshotIndex > 0 {
		entries = filterEntriesAfterSnapshot(entries, snapshotIndex)
	}
	if len(entries) > 0 {
		first := entries[0].Index
		prevLastIndex := state.meta.LastIndex
		if state.meta.LastIndex < state.meta.FirstIndex || first < state.meta.FirstIndex {
			state.meta.FirstIndex = first
		}
		// A pure tail append cannot hide any existing entry. Avoiding a suffix
		// tombstone here is important because many overlapping range deletions
		// make Pebble's memtable fragmentation use quadratic transient memory.
		truncated := first <= prevLastIndex
		if truncated {
			startKey := encodeEntryKeyFixed(scope, first)
			if err := batch.DeleteRange(startKey[:], encodeEntryPrefixEnd(scope), nil); err != nil {
				return err
			}
		}
		hasIncomingConfChange := false
		var incomingMaxConfChange uint64
		for i := range entries {
			entry := &entries[i]
			if entry.Type == raftpb.EntryConfChange || entry.Type == raftpb.EntryConfChangeV2 {
				hasIncomingConfChange = true
				if entry.Index > incomingMaxConfChange {
					incomingMaxConfChange = entry.Index
				}
			}
			data, err := marshalEntryInto(entry, marshalBuf)
			if err != nil {
				return err
			}
			entryKey := encodeEntryKeyFixed(scope, entry.Index)
			if err := batch.Set(entryKey[:], data, nil); err != nil {
				return err
			}
		}
		state.entries = replaceCachedEntriesFromIndex(state.entries, first, entries)
		if truncated {
			state.confStateValid = false
			state.maxConfChangeIndex = maxConfChangeEntryIndex(state.entries)
		} else if hasIncomingConfChange {
			state.confStateValid = false
			if incomingMaxConfChange > state.maxConfChangeIndex {
				state.maxConfChangeIndex = incomingMaxConfChange
			}
		}
	}

	if persistHardState {
		var hsStack [64]byte
		hsSize := hs.Size()
		var hsData []byte
		if hsSize <= len(hsStack) {
			n, err := hs.MarshalToSizedBuffer(hsStack[:hsSize])
			if err != nil {
				return err
			}
			hsData = hsStack[hsSize-n : hsSize]
		} else {
			var err error
			hsData, err = hs.Marshal()
			if err != nil {
				return err
			}
		}
		hsKey := encodeMetaKeyFixed(scope, recordTypeHardState)
		if err := batch.Set(hsKey[:], hsData, nil); err != nil {
			return err
		}
	}

	if op.minAppliedIndex > state.meta.AppliedIndex {
		var value [appliedIndexSize]byte
		binary.BigEndian.PutUint64(value[:], op.minAppliedIndex)
		key := encodeMetaKeyFixed(scope, recordTypeAppliedIndex)
		if err := batch.Set(key[:], value[:], nil); err != nil {
			return err
		}
		state.meta.AppliedIndex = op.minAppliedIndex
	}

	state.hardState = hs
	if err := updateScopeWriteMeta(state); err != nil {
		return err
	}
	return store.setMetaInto(batch, state.meta, marshalBuf)
}

func marshalEntryInto(entry *raftpb.Entry, scratch *[]byte) ([]byte, error) {
	size := entry.Size()
	if scratch == nil {
		return entry.Marshal()
	}
	buf := *scratch
	if cap(buf) >= size {
		buf = buf[:size]
	} else {
		buf = make([]byte, size)
	}
	n, err := entry.MarshalToSizedBuffer(buf)
	if err != nil {
		return nil, err
	}
	if cap(buf) <= maxWriteWorkerMarshalBufCap {
		*scratch = buf[:0]
	}
	return buf[size-n : size], nil
}

func updateScopeWriteMeta(state *scopeWriteState) error {
	if state == nil {
		return nil
	}
	state.meta.SnapshotIndex = state.snapshot.Metadata.Index
	state.meta.SnapshotTerm = state.snapshot.Metadata.Term
	canReuseConfState := state.confStateValid &&
		state.confStateSnapIndex == state.snapshot.Metadata.Index &&
		(state.hardState.Commit == state.confStateCommit ||
			(state.hardState.Commit > state.confStateCommit && state.maxConfChangeIndex <= state.confStateCommit))
	if canReuseConfState {
		state.confStateCommit = state.hardState.Commit
	} else {
		confState, err := deriveConfState(
			state.snapshot, state.entries, state.hardState.Commit,
		)
		if err != nil {
			return err
		}
		state.meta.ConfState = cloneConfState(confState)
		state.confStateValid = true
		state.confStateSnapIndex = state.snapshot.Metadata.Index
		state.confStateCommit = state.hardState.Commit
	}
	last := state.snapshot.Metadata.Index
	if len(state.entries) > 0 && state.entries[len(state.entries)-1].Index > last {
		last = state.entries[len(state.entries)-1].Index
	}
	state.meta.LastIndex = last
	if state.meta.FirstIndex == 0 {
		switch {
		case len(state.entries) > 0:
			state.meta.FirstIndex = state.entries[0].Index
		case !raft.IsEmptySnap(state.snapshot) && last < math.MaxUint64:
			state.meta.FirstIndex = last + 1
		default:
			state.meta.FirstIndex = 1
		}
	}
	if state.meta.LastIndex < state.meta.FirstIndex &&
		state.meta.LastIndex < math.MaxUint64 {
		state.meta.FirstIndex = state.meta.LastIndex + 1
	}
	return nil
}

// cloneCachedEntry keeps only the entry bytes needed to derive committed
// membership state. Normal Raft command payloads remain durable in Pebble and
// must not be retained by the writer's long-lived metadata cache.
func cloneCachedEntry(entry raftpb.Entry) raftpb.Entry {
	cached := entry
	cached.Data = nil
	switch entry.Type {
	case raftpb.EntryConfChange, raftpb.EntryConfChangeV2:
		if len(entry.Data) > 0 {
			cached.Data = append([]byte(nil), entry.Data...)
		}
	default:
		cached.Data = nil
	}
	return cached
}

// compactCachedEntryPayloads releases normal command payloads loaded from
// Pebble while retaining configuration changes required by deriveConfState.
func compactCachedEntryPayloads(entries []raftpb.Entry) {
	for i := range entries {
		if entries[i].Type != raftpb.EntryConfChange && entries[i].Type != raftpb.EntryConfChangeV2 {
			entries[i].Data = nil
		}
	}
}

// replaceCachedEntriesFromIndex updates the writer metadata cache without
// retaining normal command payloads. Tail replacements copy the retained
// prefix so a failed write cannot mutate the committed cache; pure appends keep
// the capacity-reuse fast path because they do not change its visible entries.
func replaceCachedEntriesFromIndex(existing []raftpb.Entry, first uint64, incoming []raftpb.Entry) []raftpb.Entry {
	cut := len(existing)
	for i, entry := range existing {
		if entry.Index >= first {
			cut = i
			break
		}
	}
	result := existing
	if cut < len(existing) {
		result = make([]raftpb.Entry, cut, cut+len(incoming))
		copy(result, existing[:cut])
	}
	for _, entry := range incoming {
		result = append(result, cloneCachedEntry(entry))
	}
	return result
}

// trimCachedEntriesAfterSnapshot removes compacted metadata-cache entries and
// preserves only configuration payloads above the snapshot index.
func trimCachedEntriesAfterSnapshot(existing []raftpb.Entry, snapshotIndex uint64) []raftpb.Entry {
	result := make([]raftpb.Entry, 0, len(existing))
	for _, entry := range existing {
		if entry.Index <= snapshotIndex {
			continue
		}
		result = append(result, cloneCachedEntry(entry))
	}
	return result
}

func (op markAppliedOp) apply(batch *pebble.Batch, state *scopeWriteState, store *pebbleStore) error {
	return op.applyWithScratch(batch, state, store, nil)
}

func (op markAppliedOp) applyWithScratch(batch *pebble.Batch, state *scopeWriteState, store *pebbleStore, marshalBuf *[]byte) error {
	scope := store.scope
	var value [appliedIndexSize]byte
	binary.BigEndian.PutUint64(value[:], op.index)
	key := encodeMetaKeyFixed(scope, recordTypeAppliedIndex)
	if err := batch.Set(key[:], value[:], nil); err != nil {
		return err
	}

	state.meta.AppliedIndex = op.index
	return store.setMetaInto(batch, state.meta, marshalBuf)
}

func (op markConfigAppliedOp) apply(batch *pebble.Batch, state *scopeWriteState, store *pebbleStore) error {
	_ = state
	var value [appliedIndexSize]byte
	binary.BigEndian.PutUint64(value[:], op.index)
	key := encodeMetaKeyFixed(store.scope, recordTypeConfigIndex)
	return batch.Set(key[:], value[:], nil)
}

func withoutSnapshotData(st multiraft.PersistentState) persistentWriteState {
	out := persistentWriteState{}
	if st.HardState != nil {
		hs := *st.HardState
		out.HardState = &hs
	}
	if len(st.Entries) > 0 {
		out.Entries = make([]raftpb.Entry, 0, len(st.Entries))
		for _, entry := range st.Entries {
			out.Entries = append(out.Entries, cloneEntry(entry))
		}
	}
	if st.Snapshot != nil {
		metadata := cloneSnapshotMetadata(st.Snapshot.Metadata)
		out.Snapshot = &metadata
	}
	return out
}

func filterEntriesAfterSnapshot(entries []raftpb.Entry, snapshotIndex uint64) []raftpb.Entry {
	if len(entries) == 0 {
		return nil
	}
	retained := make([]raftpb.Entry, 0, len(entries))
	for _, entry := range entries {
		if entry.Index <= snapshotIndex {
			continue
		}
		retained = append(retained, cloneEntry(entry))
	}
	return retained
}

func snapshotManifestEquivalent(a, b SnapshotManifest) bool {
	return a.Index == b.Index &&
		a.Term == b.Term &&
		a.TotalSize == b.TotalSize &&
		bytes.Equal(a.WholeChecksum, b.WholeChecksum) &&
		confStateEqual(a.ConfState, b.ConfState)
}

func cloneSnapshotMetadata(metadata raftpb.SnapshotMetadata) raftpb.SnapshotMetadata {
	metadata.ConfState = cloneConfState(metadata.ConfState)
	return metadata
}

func cloneSnapshotManifestPtr(manifest *SnapshotManifest) *SnapshotManifest {
	if manifest == nil {
		return nil
	}
	cloned := *manifest
	cloned.ConfState = cloneConfState(manifest.ConfState)
	cloned.WholeChecksum = append([]byte(nil), manifest.WholeChecksum...)
	if len(manifest.ChunkChecksums) > 0 {
		cloned.ChunkChecksums = make([][]byte, len(manifest.ChunkChecksums))
		for i := range manifest.ChunkChecksums {
			cloned.ChunkChecksums[i] = append([]byte(nil), manifest.ChunkChecksums[i]...)
		}
	}
	return &cloned
}
