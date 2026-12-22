package engine

import (
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/cockroachdb/pebble/v2"
)

type batchCertEntry struct {
	keyBuf [32]byte
	keyLen uint8
	epoch  uint64
}

// Batch stages multiple writes for atomic commit.
type Batch struct {
	batch                *pebble.Batch
	db                   *DB
	preserveCertificates bool
	// inlineCerts holds up to two short recovery certificate keys (<= 32 B)
	// inline to avoid map allocations on single-Slot Raft commits.
	inlineCerts     [2]batchCertEntry
	inlineCertCount uint8
	// certificateEpochs spills additional or >32 B keys; epoch zero removes that proof.
	certificateEpochs      map[string]uint64
	invalidateCertificates bool
	// commitStats belongs to the most recent Commit attempt, before Close.
	commitStats NativeCommitStats
	// tracked indicates the owning domain store (MetaDB / MessageDB) maintains
	// its own caches and witnesses for this batch so Commit does not advance
	// DB.untrackedWriteGen. Unmarked/raw batches fail closed and invalidate all
	// domain caches.
	tracked bool
}

// MarkTracked marks this batch as owned by a domain store that maintains its
// own read-cache and emptiness-witness invalidation fences.
func (b *Batch) MarkTracked() {
	if b != nil {
		b.tracked = true
	}
}

// Set stages a key/value write.
func (b *Batch) Set(key []byte, value []byte) error {
	if b == nil || b.batch == nil {
		return dberrors.ErrClosed
	}
	return b.batch.Set(key, value, nil)
}

// SetDeferred stages a key/value write while allowing the caller to fill Pebble-owned buffers.
func (b *Batch) SetDeferred(keyLen int, valueLen int, fill func(key, value []byte) error) error {
	if b == nil || b.batch == nil {
		return dberrors.ErrClosed
	}
	if keyLen < 0 || valueLen < 0 || fill == nil {
		return dberrors.ErrInvalidArgument
	}
	op := b.batch.SetDeferred(keyLen, valueLen)
	if err := fill(op.Key, op.Value); err != nil {
		return err
	}
	return op.Finish()
}

// Delete stages a point delete.
func (b *Batch) Delete(key []byte) error {
	if b == nil || b.batch == nil {
		return dberrors.ErrClosed
	}
	return b.batch.Delete(key, nil)
}

// DeleteRange stages a range delete over span.
func (b *Batch) DeleteRange(span Span) error {
	if b == nil || b.batch == nil {
		return dberrors.ErrClosed
	}
	if len(span.Start) == 0 || len(span.End) == 0 {
		return dberrors.ErrInvalidArgument
	}
	return b.batch.DeleteRange(span.Start, span.End, nil)
}

// Commit commits the batch, syncing when sync is true.
func (b *Batch) Commit(sync bool) error {
	if b == nil {
		return dberrors.ErrClosed
	}
	b.commitStats = NativeCommitStats{}
	if b.batch == nil {
		return dberrors.ErrClosed
	}
	opts := pebble.NoSync
	if sync && (b.db == nil || !b.db.disableSync) {
		opts = pebble.Sync
	}
	if b.db != nil {
		b.db.writeActive.Add(1)
		b.db.writeEpoch.Add(1)
		if !b.tracked {
			b.db.untrackedWriteGen.Add(1)
		}
		defer func() {
			if !b.tracked {
				b.db.untrackedWriteGen.Add(1)
			}
			b.db.writeEpoch.Add(1)
			b.db.writeActive.Add(-1)
		}()
	}
	var err error
	if b.db != nil && b.db.seal != nil {
		err = b.commitSealed(opts)
	} else {
		err = b.commitNative(opts)
	}
	if opts == pebble.Sync && b.db != nil {
		b.db.syncEpoch.Add(1)
	}
	return err
}

// IsClosed reports whether the batch has already been closed.
func (b *Batch) IsClosed() bool {
	return b == nil || b.batch == nil
}

// Reset clears staged mutations, recovery certificate tracking, and commit stats
// so the caller can reuse the batch for a subsequent commit on the same DB.
func (b *Batch) Reset() error {
	if b == nil || b.batch == nil {
		return dberrors.ErrClosed
	}
	b.batch.Reset()
	b.preserveCertificates = false
	b.inlineCertCount = 0
	if b.certificateEpochs != nil {
		clear(b.certificateEpochs)
		b.certificateEpochs = nil
	}
	b.invalidateCertificates = false
	b.commitStats = NativeCommitStats{}
	b.tracked = false
	return nil
}

// Close releases batch resources.
func (b *Batch) Close() error {
	if b == nil || b.batch == nil {
		return nil
	}
	batch := b.batch
	b.batch = nil
	b.commitStats = NativeCommitStats{}
	return batch.Close()
}
