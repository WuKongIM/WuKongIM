package message

import (
	"context"
	"encoding/binary"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
)

const retentionStateVersion byte = 1

// LoadRetentionState loads durable local retention progress.
func (l *ChannelLog) LoadRetentionState(ctx context.Context) (RetentionState, bool, error) {
	if err := l.beginUse(); err != nil {
		return RetentionState{}, false, err
	}
	defer l.endUse()
	return l.loadRetentionState(ctx)
}

func (l *ChannelLog) loadRetentionState(ctx context.Context) (RetentionState, bool, error) {
	if err := ctx.Err(); err != nil {
		return RetentionState{}, false, err
	}
	if l.db.engine.IsClosed() {
		return RetentionState{}, false, dberrors.ErrClosed
	}
	generation, cacheable := l.db.retentionReadGeneration()
	if cached := l.retentionRead.Load(); cacheable && cached != nil && cached.generation == generation {
		return cached.state, cached.present, nil
	}
	keyBuf := borrowKeyScratch()
	defer releaseKeyScratch(keyBuf)
	retentionKey := appendMessageSystemKey(keyBuf[:0], l.key, messageSystemIDRetention)
	var state RetentionState
	ok, err := l.db.engine.View(retentionKey, func(value []byte) error {
		var decodeErr error
		state, decodeErr = decodeRetentionState(value)
		return decodeErr
	})
	if err != nil {
		return RetentionState{}, false, err
	}
	if current, idle := l.db.retentionReadGeneration(); cacheable && idle && current == generation {
		l.retentionRead.Store(&retentionReadState{generation: generation, state: state, present: ok})
	}
	return state, ok, nil
}

// StoreRetentionState stores durable local retention progress.
func (l *ChannelLog) StoreRetentionState(ctx context.Context, state RetentionState) error {
	if err := l.beginUse(); err != nil {
		return err
	}
	defer l.endUse()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateRetentionState(state); err != nil {
		return err
	}
	finishMutation := l.db.beginRetentionMutation()
	defer finishMutation()
	batch := l.db.engine.NewBatch()
	defer batch.Close()
	if err := batch.Set(encodeRetentionStateKey(l.key), encodeRetentionState(state)); err != nil {
		return err
	}
	if err := l.stageCatalog(batch); err != nil {
		return err
	}
	return batch.Commit(true)
}

// TrimPrefixThrough physically deletes message rows at or below throughSeq.
func (l *ChannelLog) TrimPrefixThrough(ctx context.Context, throughSeq uint64) (RetentionTrimResult, error) {
	if err := l.beginUse(); err != nil {
		return RetentionTrimResult{}, err
	}
	defer l.endUse()
	return l.trimPrefixThroughLimit(ctx, throughSeq, RetentionTrimOptions{}, true)
}

// TrimPrefixThroughLimit physically deletes a bounded message prefix at or below throughSeq.
func (l *ChannelLog) TrimPrefixThroughLimit(ctx context.Context, throughSeq uint64, opts RetentionTrimOptions) (RetentionTrimResult, error) {
	if err := l.beginUse(); err != nil {
		return RetentionTrimResult{}, err
	}
	defer l.endUse()
	return l.trimPrefixThroughLimit(ctx, throughSeq, opts, true)
}

func (l *ChannelLog) trimPrefixThroughLimit(ctx context.Context, throughSeq uint64, opts RetentionTrimOptions, adoptBoundary bool) (RetentionTrimResult, error) {
	if err := ctx.Err(); err != nil {
		return RetentionTrimResult{}, err
	}
	if throughSeq == 0 {
		return RetentionTrimResult{}, nil
	}
	finishMutation := l.db.beginRetentionMutation()
	defer finishMutation()

	l.appendMu.Lock()
	defer l.appendMu.Unlock()
	l.checkpointMu.Lock()
	defer l.checkpointMu.Unlock()

	leo, err := l.loadLEOLocked(ctx)
	if err != nil {
		return RetentionTrimResult{}, err
	}
	state, ok, err := l.loadRetentionState(ctx)
	if err != nil {
		return RetentionTrimResult{}, err
	}
	if !ok {
		state = RetentionState{}
	}
	if !adoptBoundary && throughSeq > state.LocalRetentionThroughSeq {
		return RetentionTrimResult{}, dberrors.ErrCorruptState
	}
	requestedThrough := throughSeq
	activation, err := readMQTTActivationEvidence(l.db.engine, l.key)
	if err != nil {
		return RetentionTrimResult{}, err
	}
	if activation.present && !activation.sourcePresent {
		if state.PhysicalRetentionThroughSeq > activation.manifest.BaseOffset {
			return RetentionTrimResult{}, dberrors.ErrCorruptState
		}
		throughSeq = min(throughSeq, activation.manifest.BaseOffset)
	}
	protection, protected, err := l.channelEntry.loadMQTTSourceState(ctx)
	if err != nil {
		return RetentionTrimResult{}, err
	}
	if protected {
		if state.PhysicalRetentionThroughSeq > protection.CopiedThrough {
			return RetentionTrimResult{}, dberrors.ErrCorruptState
		}
		throughSeq = min(throughSeq, protection.CopiedThrough)
	}

	startSeq := state.PhysicalRetentionThroughSeq + 1
	if startSeq == 0 {
		return RetentionTrimResult{}, dberrors.ErrCorruptState
	}

	readOpts := ReadOptions{MaxBytes: opts.MaxBytes}
	if opts.MaxMessages > 0 {
		readOpts.Limit = opts.MaxMessages + 1
	}
	var rows []messageRow
	// A zero protected boundary means no rows are eligible. readRows uses zero
	// as an unbounded upper limit, so never pass that sentinel to a trim scan.
	if throughSeq >= startSeq {
		rows, err = l.readRows(ctx, startSeq, throughSeq, readOpts)
		if err != nil {
			return RetentionTrimResult{}, err
		}
	}
	deleteRows := rows
	result := RetentionTrimResult{}
	if opts.MaxMessages > 0 && len(deleteRows) > opts.MaxMessages {
		result.More = true
		deleteRows = deleteRows[:opts.MaxMessages]
	}
	if opts.MaxBytes > 0 && len(deleteRows) > 0 && deleteRows[len(deleteRows)-1].MessageSeq < throughSeq {
		result.More = true
	}

	next := state
	if adoptBoundary && requestedThrough > next.LocalRetentionThroughSeq {
		next.LocalRetentionThroughSeq = requestedThrough
	}
	if adoptBoundary && requestedThrough > next.RetainedMaxSeq {
		next.RetainedMaxSeq = requestedThrough
	}
	if leo > next.RetainedMaxSeq {
		next.RetainedMaxSeq = leo
	}

	batch := l.db.engine.NewBatch()
	defer batch.Close()
	for _, row := range deleteRows {
		msg := messageFromRow(row)
		if err := l.stageMessageDeletion(batch, msg, true); err != nil {
			return RetentionTrimResult{}, err
		}
		result.DeletedThroughSeq = msg.MessageSeq
		result.Deleted++
	}
	if !result.More && throughSeq > next.PhysicalRetentionThroughSeq {
		// readRows exhausted the complete requested range, so absence across a
		// sparse or empty suffix is durable physical-erasure evidence too.
		next.PhysicalRetentionThroughSeq = throughSeq
	} else if result.DeletedThroughSeq > next.PhysicalRetentionThroughSeq {
		next.PhysicalRetentionThroughSeq = result.DeletedThroughSeq
	}
	if err := validateRetentionState(next); err != nil {
		return RetentionTrimResult{}, err
	}
	if err := batch.Set(encodeRetentionStateKey(l.key), encodeRetentionState(next)); err != nil {
		return RetentionTrimResult{}, err
	}
	if err := l.stageCatalog(batch); err != nil {
		return RetentionTrimResult{}, err
	}
	if err := batch.Commit(true); err != nil {
		return RetentionTrimResult{}, err
	}
	nextLEO := maxUint64(leo, next.RetainedMaxSeq)
	l.leo.Store(nextLEO)
	l.loaded.Store(true)
	if nextLEO != leo {
		l.clearDurableProposalTailLocked()
	}
	return result, nil
}

func encodeRetentionState(state RetentionState) []byte {
	value := make([]byte, 0, 25)
	value = append(value, retentionStateVersion)
	value = binary.BigEndian.AppendUint64(value, state.LocalRetentionThroughSeq)
	value = binary.BigEndian.AppendUint64(value, state.PhysicalRetentionThroughSeq)
	value = binary.BigEndian.AppendUint64(value, state.RetainedMaxSeq)
	return value
}

func decodeRetentionState(value []byte) (RetentionState, error) {
	if len(value) != 25 || value[0] != retentionStateVersion {
		return RetentionState{}, dberrors.ErrCorruptValue
	}
	state := RetentionState{
		LocalRetentionThroughSeq:    binary.BigEndian.Uint64(value[1:9]),
		PhysicalRetentionThroughSeq: binary.BigEndian.Uint64(value[9:17]),
		RetainedMaxSeq:              binary.BigEndian.Uint64(value[17:25]),
	}
	if err := validateRetentionState(state); err != nil {
		return RetentionState{}, err
	}
	return state, nil
}

func validateRetentionState(state RetentionState) error {
	if state.LocalRetentionThroughSeq == 0 && state.RetainedMaxSeq > 0 {
		return dberrors.ErrCorruptValue
	}
	if state.PhysicalRetentionThroughSeq > state.LocalRetentionThroughSeq {
		return dberrors.ErrCorruptValue
	}
	if state.LocalRetentionThroughSeq > 0 && state.RetainedMaxSeq < state.LocalRetentionThroughSeq {
		return dberrors.ErrCorruptValue
	}
	return nil
}
