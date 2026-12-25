package meta

import (
	"context"
	"encoding/binary"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

// SetSlotAppliedIndex stages the physical Slot applied watermark in the same
// durable batch as its state-machine mutations.
func (b *Batch) SetSlotAppliedIndex(slotID uint64, index uint64) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if slotID == 0 || index == 0 {
		return dberrors.ErrInvalidArgument
	}
	if b.slotAppliedOps == nil {
		b.slotAppliedOps = b.ensureStaging().inlineSlotApplied[:0]
	}
	argIdx := len(b.slotAppliedOps)
	b.slotAppliedOps = append(b.slotAppliedOps, batchSlotAppliedOp{
		slotID: slotID,
		index:  index,
	})
	b.appendOp(metaBatchOp{
		kind:   metaBatchOpSlotAppliedIndex,
		argIdx: argIdx,
	})
	return nil
}

func applySlotAppliedIndexOp(batch *engine.Batch, op *batchSlotAppliedOp) error {
	var keyBuf [17]byte
	var valBuf [8]byte
	key := appendSlotAppliedIndexKey(keyBuf[:0], op.slotID)
	binary.BigEndian.PutUint64(valBuf[:], op.index)
	return batch.Set(key, valBuf[:])
}

// SlotAppliedIndex returns the state-machine watermark for one physical Slot.
func (db *MetaDB) SlotAppliedIndex(_ context.Context, slotID uint64) (uint64, error) {
	if db == nil || db.engine == nil {
		return 0, dberrors.ErrClosed
	}
	if slotID == 0 {
		return 0, dberrors.ErrInvalidArgument
	}
	var keyBuf [17]byte
	pending, err := db.engine.Exists(appendSlotRestorePendingKey(keyBuf[:0], slotID))
	if err != nil {
		return 0, err
	}
	if pending {
		return 0, ErrRestoreIncomplete
	}
	var applied uint64
	found, err := db.engine.View(appendSlotAppliedIndexKey(keyBuf[:0], slotID), func(value []byte) error {
		if len(value) != 8 {
			return dberrors.ErrCorruptValue
		}
		applied = binary.BigEndian.Uint64(value)
		return nil
	})
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, nil
	}
	return applied, nil
}
