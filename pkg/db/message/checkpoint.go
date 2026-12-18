package message

import (
	"context"
	"encoding/binary"
	"fmt"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
)

// checkpointCache retains the durable checkpoint under checkpointMu for
// unprotected (non-MQTT) channels. Valid only while both the database
// retentionGeneration and engine.UntrackedWriteGen match, so restores,
// imports, truncations, MQTT transitions, and direct raw engine writes
// automatically force a fresh Pebble read.
type checkpointCache struct {
	generation   uint64
	untrackedGen uint64
	loaded       bool
	present      bool
	checkpoint   Checkpoint
}

// invalidateCheckpointLocked clears the cached checkpoint. checkpointMu must be held.
func (e *channelEntry) invalidateCheckpointLocked() {
	if e != nil {
		e.checkpointCache = checkpointCache{}
	}
}

// publishCheckpointLocked caches a committed checkpoint under checkpointMu.
func (e *channelEntry) publishCheckpointLocked(checkpoint Checkpoint) {
	if e == nil || e.db == nil || e.db.engine == nil {
		return
	}
	if gen, stable := e.db.retentionReadGeneration(); stable {
		e.checkpointCache = checkpointCache{
			generation:   gen,
			untrackedGen: e.db.engine.UntrackedWriteGen(),
			loaded:       true,
			present:      true,
			checkpoint:   checkpoint,
		}
	} else {
		e.checkpointCache = checkpointCache{}
	}
}

// LoadCheckpoint loads the durable checkpoint for this channel.
func (l *ChannelLog) LoadCheckpoint(ctx context.Context) (Checkpoint, bool, error) {
	if err := l.beginUse(); err != nil {
		return Checkpoint{}, false, err
	}
	defer l.endUse()
	return l.loadCheckpoint(ctx)
}

func (l *ChannelLog) loadCheckpoint(ctx context.Context) (Checkpoint, bool, error) {
	return l.loadCheckpointWithCache(ctx, false)
}

// loadCheckpointLocked loads the durable checkpoint while checkpointMu is held,
// reusing channelEntry.checkpointCache on unprotected channels when both the DB
// retentionGeneration and engine.UntrackedWriteGen match.
func (l *ChannelLog) loadCheckpointLocked(ctx context.Context) (Checkpoint, bool, error) {
	return l.loadCheckpointWithCache(ctx, true)
}

func (l *ChannelLog) loadCheckpointWithCache(ctx context.Context, locked bool) (Checkpoint, bool, error) {
	// Read protection first. Initial activation atomically creates an explicit
	// checkpoint; reversing these reads could pair an earlier absence with a
	// newly installed source and report corruption during a valid activation.
	source, protected, err := l.channelEntry.loadMQTTSourceState(ctx)
	if err != nil {
		return Checkpoint{}, false, err
	}
	if cp, ok, handled, err := l.mqttActivationCheckpoint(ctx, source); handled {
		return cp, ok, err
	}
	var (
		gen        uint64
		stable     bool
		untracked0 uint64
	)
	if locked && !protected {
		gen, stable = l.db.retentionReadGeneration()
		untracked0 = l.db.engine.UntrackedWriteGen()
		if stable && l.checkpointCache.loaded &&
			l.checkpointCache.generation == gen &&
			l.checkpointCache.untrackedGen == untracked0 {
			return l.checkpointCache.checkpoint, l.checkpointCache.present, nil
		}
	}
	var keyBuf [128]byte
	key := l.appendKeyCache.appendSystemPrefix(keyBuf[:0], l.key, messageSystemIDCheckpoint)
	var checkpoint Checkpoint
	ok, err := l.db.engine.View(key, func(value []byte) error {
		var decErr error
		checkpoint, decErr = decodeCheckpoint(value)
		return decErr
	})
	if err != nil {
		return Checkpoint{}, false, err
	}
	if !ok {
		if protected {
			return Checkpoint{}, false, dberrors.ErrCorruptState
		}
		if locked && !protected && stable && l.db.engine.UntrackedWriteGen() == untracked0 {
			l.checkpointCache = checkpointCache{
				generation:   gen,
				untrackedGen: untracked0,
				loaded:       true,
				present:      false,
			}
		}
		return Checkpoint{}, false, nil
	}
	if protected && (validateCheckpoint(checkpoint) != nil || checkpoint.HW < source.CopiedThrough) {
		return Checkpoint{}, false, dberrors.ErrCorruptState
	}
	if locked && !protected && stable && l.db.engine.UntrackedWriteGen() == untracked0 {
		l.checkpointCache = checkpointCache{
			generation:   gen,
			untrackedGen: untracked0,
			loaded:       true,
			present:      true,
			checkpoint:   checkpoint,
		}
	}
	return checkpoint, true, nil
}

// StoreCheckpoint preserves the legacy raw setter for unprotected logs. An
// installed MQTT source requires intact evidence and a non-regressing HW.
func (l *ChannelLog) StoreCheckpoint(ctx context.Context, checkpoint Checkpoint) error {
	if err := l.beginUse(); err != nil {
		return err
	}
	defer l.endUse()
	l.checkpointMu.Lock()
	defer l.checkpointMu.Unlock()
	return l.storeCheckpointLocked(ctx, checkpoint)
}

func (l *ChannelLog) storeCheckpointLocked(ctx context.Context, checkpoint Checkpoint) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateCheckpoint(checkpoint); err != nil {
		return err
	}
	if err := l.channelEntry.validateMQTTSourceTruncation(ctx, checkpoint.HW); err != nil {
		return err
	}
	batch := l.db.engine.NewBatch()
	defer batch.Close()
	finishMQTT, err := l.channelEntry.stageMQTTActivation(batch, &checkpoint, nil, ^uint64(0))
	if err != nil {
		return err
	}
	if finishMQTT != nil {
		defer finishMQTT()
	}
	if err := batch.Set(encodeCheckpointKey(l.key), encodeCheckpoint(checkpoint)); err != nil {
		return err
	}
	if err := l.stageCatalog(batch); err != nil {
		return err
	}
	l.invalidateCheckpointLocked()
	batch.MarkTracked()
	if err := batch.Commit(true); err != nil {
		return err
	}
	l.publishCheckpointLocked(checkpoint)
	return nil
}

// StoreCheckpointMonotonic stores checkpoint after checking durable monotonicity.
func (l *ChannelLog) StoreCheckpointMonotonic(ctx context.Context, checkpoint Checkpoint, visibleHW uint64, leo uint64) error {
	if err := l.beginUse(); err != nil {
		return err
	}
	defer l.endUse()
	l.checkpointMu.Lock()
	defer l.checkpointMu.Unlock()
	if err := l.validateCheckpointMonotonicLocked(ctx, checkpoint, visibleHW, leo); err != nil {
		return err
	}
	return l.storeCheckpointLocked(ctx, checkpoint)
}

func (l *ChannelLog) validateCheckpointMonotonicLocked(ctx context.Context, checkpoint Checkpoint, visibleHW uint64, leo uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateCheckpoint(checkpoint); err != nil {
		return err
	}
	if checkpoint.HW > visibleHW {
		return fmt.Errorf("%w: checkpoint hw %d > visible hw %d", dberrors.ErrCorruptState, checkpoint.HW, visibleHW)
	}
	if checkpoint.HW > leo {
		return fmt.Errorf("%w: checkpoint hw %d > leo %d", dberrors.ErrCorruptState, checkpoint.HW, leo)
	}
	current, ok, err := l.loadCheckpointLocked(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if checkpoint.HW < current.HW {
		return fmt.Errorf("%w: checkpoint hw regression %d < %d", dberrors.ErrCorruptState, checkpoint.HW, current.HW)
	}
	if checkpoint.LogStartOffset < current.LogStartOffset {
		return fmt.Errorf("%w: log start regression %d < %d", dberrors.ErrCorruptState, checkpoint.LogStartOffset, current.LogStartOffset)
	}
	if checkpoint.Epoch < current.Epoch {
		return fmt.Errorf("%w: checkpoint epoch regression %d < %d", dberrors.ErrCorruptState, checkpoint.Epoch, current.Epoch)
	}
	return nil
}

func validateCheckpoint(checkpoint Checkpoint) error {
	if checkpoint.LogStartOffset > checkpoint.HW {
		return dberrors.ErrCorruptState
	}
	return nil
}

func encodeCheckpoint(checkpoint Checkpoint) []byte {
	var buf [24]byte
	putCheckpoint(&buf, checkpoint)
	return append([]byte(nil), buf[:]...)
}

func putCheckpoint(dst *[24]byte, checkpoint Checkpoint) []byte {
	binary.BigEndian.PutUint64(dst[0:8], checkpoint.Epoch)
	binary.BigEndian.PutUint64(dst[8:16], checkpoint.LogStartOffset)
	binary.BigEndian.PutUint64(dst[16:24], checkpoint.HW)
	return dst[:]
}

func decodeCheckpoint(value []byte) (Checkpoint, error) {
	if len(value) != 24 {
		return Checkpoint{}, dberrors.ErrCorruptValue
	}
	return Checkpoint{
		Epoch:          binary.BigEndian.Uint64(value[0:8]),
		LogStartOffset: binary.BigEndian.Uint64(value[8:16]),
		HW:             binary.BigEndian.Uint64(value[16:24]),
	}, nil
}
