package meta

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"math"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

type snapshotReadView interface {
	NewIter(span engine.Span, opts engine.IterOptions) (*engine.Iter, error)
}

type slotSnapshotStream struct {
	reader io.ReadCloser
	cancel context.CancelFunc
	// done closes after the producer releases its pinned view and pipe writer.
	done <-chan struct{}
}

type prefixedSnapshotStream struct {
	reader io.Reader
	closer io.Closer
}

func (s *prefixedSnapshotStream) Read(buffer []byte) (int, error) { return s.reader.Read(buffer) }
func (s *prefixedSnapshotStream) Close() error                    { return s.closer.Close() }

func (s *slotSnapshotStream) Read(buffer []byte) (int, error) { return s.reader.Read(buffer) }

func (s *slotSnapshotStream) Close() error {
	s.cancel()
	err := s.reader.Close()
	// Unblock a pending pipe write before joining the view's sole owner.
	<-s.done
	return err
}

var slotSnapshotMagic = [4]byte{'W', 'K', 'D', 'B'}

const slotSnapshotVersion uint16 = 1

// SlotSnapshot is a portable hash-slot metadata snapshot.
type SlotSnapshot struct {
	// HashSlots lists the hash slots included in Data.
	HashSlots []uint16
	// Data is the encoded key/value payload.
	Data []byte
	// Stats summarizes the encoded payload.
	Stats SnapshotStats
}

// SnapshotStats summarizes encoded snapshot entries.
type SnapshotStats struct {
	// EntryCount is the number of key/value entries in the snapshot.
	EntryCount int
	// Bytes is the encoded snapshot size.
	Bytes int
}

// BackupSnapshotStats summarizes a pinned semantic metadata stream.
type BackupSnapshotStats struct {
	// EntryCount is the exact number of key/value records encoded in the stream.
	EntryCount uint64
}

type snapshotEntry struct {
	Key   []byte
	Value []byte
}

type decodedSlotSnapshot struct {
	HashSlots []uint16
	Entries   []snapshotEntry
	Stats     SnapshotStats
}

type slotSnapshotMeta struct {
	HashSlots []uint16
	Stats     SnapshotStats
}

const maxSlotSnapshotPreallocBytes = 64 << 20

// PinnedHashSlotSnapshot holds a point-in-time engine snapshot for a
// normalized set of hash slots so callers can materialize the portable WKDB
// snapshot payload without holding hash-slot write locks or blocking writes.
// Callers must always call Close to release the pinned engine snapshot.
type PinnedHashSlotSnapshot struct {
	db        *MetaDB
	hashSlots []HashSlot
	view      *engine.Snapshot
	closed    bool
}

// PinHashSlotSnapshot captures a point-in-time engine snapshot for hashSlots.
// Hash-slot locks are held only for the duration of pinning the engine view
// and released immediately before returning.
func (db *MetaDB) PinHashSlotSnapshot(ctx context.Context, hashSlots []uint16) (*PinnedHashSlotSnapshot, error) {
	normalized, err := normalizeSnapshotHashSlots(hashSlots)
	if err != nil {
		return nil, err
	}
	if err := checkSnapshotDB(ctx, db); err != nil {
		return nil, err
	}
	unlock := db.lockHashSlots(normalized)
	view, err := db.engine.NewSnapshot()
	unlock()
	if err != nil {
		return nil, err
	}
	return &PinnedHashSlotSnapshot{
		db:        db,
		hashSlots: normalized,
		view:      view,
	}, nil
}

// ExportWithPrefix materializes all row, index, and system data from the pinned
// view with prefixLen leading zero bytes reserved in Data[0:prefixLen].
// The portable WKDB payload and its CRC32 cover strictly Data[prefixLen:], and
// Stats.Bytes reports len(Data)-prefixLen so callers can stamp an outer header
// in-place without copying the full snapshot payload a second time.
func (p *PinnedHashSlotSnapshot) ExportWithPrefix(ctx context.Context, prefixLen int) (SlotSnapshot, error) {
	return p.ExportWithPrefixInto(ctx, prefixLen, nil)
}

// ExportWithPrefixInto materializes all row, index, and system data from the
// pinned view into caller-supplied dst when cap(dst) is sufficient (zeroing
// Data[0:prefixLen] before writing the WKDB header and payload). When dst is
// nil or too small, a fresh slice is allocated.
func (p *PinnedHashSlotSnapshot) ExportWithPrefixInto(ctx context.Context, prefixLen int, dst []byte) (SlotSnapshot, error) {
	if prefixLen < 0 {
		return SlotSnapshot{}, dberrors.ErrInvalidArgument
	}
	if p == nil || p.closed || p.view == nil || p.db == nil {
		return SlotSnapshot{}, dberrors.ErrClosed
	}
	if err := contextErr(ctx); err != nil {
		return SlotSnapshot{}, err
	}
	return p.db.exportHashSlotSnapshotInto(ctx, p.view, p.hashSlots, prefixLen, dst)
}

// Close releases the underlying pinned engine snapshot. It is idempotent.
func (p *PinnedHashSlotSnapshot) Close() error {
	if p == nil || p.closed {
		return nil
	}
	p.closed = true
	if p.view == nil {
		return nil
	}
	err := p.view.Close()
	p.view = nil
	return err
}

// ExportHashSlotSnapshot exports all row, index, and system data for hashSlots.
func (db *MetaDB) ExportHashSlotSnapshot(ctx context.Context, hashSlots []uint16) (SlotSnapshot, error) {
	return db.ExportHashSlotSnapshotWithPrefix(ctx, hashSlots, 0)
}

// ExportHashSlotSnapshotWithPrefix exports all row, index, and system data for
// hashSlots with prefixLen leading zero bytes reserved in Data[0:prefixLen].
// The portable WKDB payload and its CRC32 cover strictly Data[prefixLen:], and
// Stats.Bytes reports len(Data)-prefixLen so callers can stamp an outer header
// in-place without copying the full snapshot payload a second time.
func (db *MetaDB) ExportHashSlotSnapshotWithPrefix(ctx context.Context, hashSlots []uint16, prefixLen int) (SlotSnapshot, error) {
	return db.ExportHashSlotSnapshotWithPrefixInto(ctx, hashSlots, prefixLen, nil)
}

// ExportHashSlotSnapshotWithPrefixInto exports all row, index, and system data
// for hashSlots into caller-supplied dst when cap(dst) is sufficient, reserving
// prefixLen zeroed leading bytes in Data[0:prefixLen].
func (db *MetaDB) ExportHashSlotSnapshotWithPrefixInto(ctx context.Context, hashSlots []uint16, prefixLen int, dst []byte) (SlotSnapshot, error) {
	if prefixLen < 0 {
		return SlotSnapshot{}, dberrors.ErrInvalidArgument
	}
	normalized, err := normalizeSnapshotHashSlots(hashSlots)
	if err != nil {
		return SlotSnapshot{}, err
	}
	if err := checkSnapshotDB(ctx, db); err != nil {
		return SlotSnapshot{}, err
	}
	unlock := db.lockHashSlots(normalized)
	defer unlock()
	return db.exportHashSlotSnapshotInto(ctx, nil, normalized, prefixLen, dst)
}

func (db *MetaDB) exportHashSlotSnapshotInto(ctx context.Context, view *engine.Snapshot, normalized []HashSlot, prefixLen int, dst []byte) (SlotSnapshot, error) {
	hasColdHints := false
	for _, hashSlot := range normalized {
		if int(hashSlot) >= len(db.slotSnapshotSizeHints) || db.slotSnapshotSizeHints[hashSlot].Load() == 0 {
			hasColdHints = true
			break
		}
	}
	reuseCap, freshCap := db.estimateSlotSnapshotPayloadCaps(normalized)
	data, countPos := beginSlotSnapshotPayloadWithPrefixInto(normalized, prefixLen, reuseCap+prefixLen, freshCap+prefixLen, dst)
	entryCount := 0
	refinedColdCap := false
	nonEmptySlots := int64(0)
	totalSlotBytes := int64(0)
	for idx, hashSlot := range normalized {
		slotStart := len(data)
		for _, span := range hashSlotAllDataSpans(hashSlot) {
			var (
				iter *engine.Iter
				err  error
			)
			if view != nil {
				iter, err = view.NewIter(engine.Span{Start: span.Start, End: span.End}, engine.IterOptions{})
			} else {
				iter, err = db.engine.NewIter(engine.Span{Start: span.Start, End: span.End}, engine.IterOptions{})
			}
			if err != nil {
				return SlotSnapshot{}, err
			}
			for ok := iter.First(); ok; ok = iter.Next() {
				if err := contextErr(ctx); err != nil {
					_ = iter.Close()
					return SlotSnapshot{}, err
				}
				value, err := iter.ValueView()
				if err != nil {
					_ = iter.Close()
					return SlotSnapshot{}, err
				}
				data = appendSlotSnapshotEntry(data, iter.KeyView(), value)
				entryCount++
			}
			if err := iter.Error(); err != nil {
				_ = iter.Close()
				return SlotSnapshot{}, err
			}
			if err := iter.Close(); err != nil {
				return SlotSnapshot{}, err
			}
		}
		slotBytes := int64(len(data) - slotStart)
		if int(hashSlot) < len(db.slotSnapshotSizeHints) {
			// Encode observed byte count as slotBytes+1 so observed-empty slots (1)
			// remain distinct from unobserved cold slots (0).
			db.slotSnapshotSizeHints[hashSlot].Store(slotBytes + 1)
		}
		if slotBytes > 0 {
			db.recordSlotSnapshotAvgBytes(slotBytes)
			nonEmptySlots++
			totalSlotBytes += slotBytes
			// When exporting a cold multi-hashSlot physical Slot (unobserved hints),
			// refine buffer capacity using observed hints for already-known slots
			// and the rolling estimate only for remaining unobserved slots,
			// preventing chained multi-MiB slice doublings without overshooting.
			if hasColdHints && idx+1 < len(normalized) {
				avgBytes := totalSlotBytes / nonEmptySlots
				estPerSlot := max(avgBytes, slotBytes)
				if !refinedColdCap || int64(len(data))+estPerSlot+64 > int64(cap(data)) {
					var remainingBytes int64
					for _, remSlot := range normalized[idx+1:] {
						if int(remSlot) < len(db.slotSnapshotSizeHints) {
							if raw := db.slotSnapshotSizeHints[remSlot].Load(); raw > 0 {
								remainingBytes += raw - 1
								continue
							}
						}
						remainingBytes += estPerSlot
					}
					var headroom int64
					if !refinedColdCap {
						headroom = remainingBytes / 2
					} else {
						headroom = remainingBytes / 4
					}
					refinedColdCap = true
					projected := int64(len(data)) + remainingBytes + headroom + 64
					if projected > maxSlotSnapshotPreallocBytes+int64(prefixLen) {
						projected = maxSlotSnapshotPreallocBytes + int64(prefixLen)
					}
					if int(projected) > cap(data) {
						grown := make([]byte, len(data), int(projected))
						copy(grown, data)
						data = grown
					}
				}
			}
		}
	}
	data, stats := finishSlotSnapshotPayloadWithPrefix(data, prefixLen, countPos, entryCount)
	return SlotSnapshot{HashSlots: uint16HashSlots(normalized), Data: data, Stats: stats}, nil
}

const coldHashSlotSnapshotInitialBytes int64 = 4096

func (db *MetaDB) recordSlotSnapshotAvgBytes(slotBytes int64) {
	if db == nil || slotBytes <= 0 {
		return
	}
	for {
		prev := db.slotSnapshotAvgBytes.Load()
		var next int64
		if prev <= 0 {
			next = slotBytes
		} else {
			next = (prev*3 + slotBytes) / 4
			if next <= 0 {
				next = slotBytes
			}
		}
		if db.slotSnapshotAvgBytes.CompareAndSwap(prev, next) {
			return
		}
	}
}

func (db *MetaDB) estimateSlotSnapshotPayloadCap(hashSlots []HashSlot) int {
	_, fresh := db.estimateSlotSnapshotPayloadCaps(hashSlots)
	return fresh
}

// estimateSlotSnapshotPayloadCaps returns both the unpadded hinted capacity
// required to reuse a caller-supplied dst buffer and the +25% headroom capacity
// used when allocating a fresh snapshot buffer.
func (db *MetaDB) estimateSlotSnapshotPayloadCaps(hashSlots []HashSlot) (reuseCap, freshCap int) {
	headerAndTrailer := 4 + 2 + 2 + len(hashSlots)*2 + 8 + 4
	fallbackAvg := db.slotSnapshotAvgBytes.Load()
	if fallbackAvg <= 0 {
		fallbackAvg = coldHashSlotSnapshotInitialBytes
	}
	var hinted int64
	for _, hashSlot := range hashSlots {
		var n int64
		if int(hashSlot) < len(db.slotSnapshotSizeHints) {
			if raw := db.slotSnapshotSizeHints[hashSlot].Load(); raw > 0 {
				n = raw - 1
			} else {
				n = fallbackAvg
			}
		} else {
			n = fallbackAvg
		}
		hinted += n
		if hinted >= maxSlotSnapshotPreallocBytes {
			return maxSlotSnapshotPreallocBytes, maxSlotSnapshotPreallocBytes
		}
	}
	if hinted <= 0 {
		base := max(32, headerAndTrailer)
		return base, base
	}
	reuseTotal := int64(headerAndTrailer) + hinted + 64
	if reuseTotal > maxSlotSnapshotPreallocBytes {
		reuseTotal = maxSlotSnapshotPreallocBytes
	}
	// Add 25% headroom (+64 B) for fresh allocations so growing metadata Slots
	// avoid multi-MiB slice doublings between compactions while staying capped.
	freshTotal := reuseTotal + (hinted >> 2)
	if freshTotal > maxSlotSnapshotPreallocBytes {
		freshTotal = maxSlotSnapshotPreallocBytes
	}
	return int(reuseTotal), int(freshTotal)
}

// OpenHashSlotSnapshot opens the existing portable snapshot format from a pinned, streaming read view.
func (db *MetaDB) OpenHashSlotSnapshot(ctx context.Context, hashSlots []uint16) (io.ReadCloser, error) {
	return db.openHashSlotSnapshot(ctx, hashSlots, false)
}

// OpenBackupHashSlotSnapshot opens a portable pinned snapshot containing only
// business-authoritative and recovery-critical metadata. Runtime ownership and
// migration workflow rows are intentionally excluded.
func (db *MetaDB) OpenBackupHashSlotSnapshot(ctx context.Context, hashSlots []uint16) (io.ReadCloser, error) {
	return db.openHashSlotSnapshot(ctx, hashSlots, true)
}

// InspectBackupHashSlotSnapshotHeader reads only the portable header and
// returns a replacement reader that still yields the complete original stream.
func InspectBackupHashSlotSnapshotHeader(reader io.ReadCloser) (io.ReadCloser, BackupSnapshotStats, error) {
	if reader == nil {
		return nil, BackupSnapshotStats{}, dberrors.ErrInvalidArgument
	}
	var prefix bytes.Buffer
	teed := io.TeeReader(reader, &prefix)
	var magic [4]byte
	if _, err := io.ReadFull(teed, magic[:]); err != nil || magic != slotSnapshotMagic {
		_ = reader.Close()
		return nil, BackupSnapshotStats{}, dberrors.ErrCorruptValue
	}
	version, err := readSlotStreamUint16(teed)
	if err != nil || version != slotSnapshotVersion {
		_ = reader.Close()
		return nil, BackupSnapshotStats{}, dberrors.ErrCorruptValue
	}
	hashSlotCount, err := readSlotStreamUint16(teed)
	if err != nil || hashSlotCount == 0 {
		_ = reader.Close()
		return nil, BackupSnapshotStats{}, dberrors.ErrCorruptValue
	}
	for index := uint16(0); index < hashSlotCount; index++ {
		if _, err := readSlotStreamUint16(teed); err != nil {
			_ = reader.Close()
			return nil, BackupSnapshotStats{}, dberrors.ErrCorruptValue
		}
	}
	entryCount, err := readSlotStreamUint64(teed)
	if err != nil || entryCount > math.MaxInt {
		_ = reader.Close()
		return nil, BackupSnapshotStats{}, dberrors.ErrCorruptValue
	}
	wrapped := &prefixedSnapshotStream{reader: io.MultiReader(bytes.NewReader(prefix.Bytes()), reader), closer: reader}
	return wrapped, BackupSnapshotStats{EntryCount: entryCount}, nil
}

// HasBackupBusinessData reports whether any recovery-authoritative table row
// exists in the selected hash slots. Runtime ownership and migration workflow
// rows are intentionally ignored because an empty restore target may bootstrap
// those local coordination records before recovery planning.
func (db *MetaDB) HasBackupBusinessData(ctx context.Context, hashSlots []uint16) (bool, error) {
	normalized, err := normalizeSnapshotHashSlots(hashSlots)
	if err != nil {
		return false, err
	}
	if err := checkSnapshotDB(ctx, db); err != nil {
		return false, err
	}
	view, err := db.engine.NewSnapshot()
	if err != nil {
		return false, err
	}
	defer view.Close()
	for _, hashSlot := range normalized {
		for _, table := range defaultMetaRegistry.tables() {
			if table.ID == TableIDChannelRuntimeMeta || table.ID == TableIDChannelMigration || table.ID == TableIDHashSlotMigration {
				continue
			}
			span := prefixSpan(encodeRowPrefix(hashSlot, table.ID))
			iter, err := view.NewIter(engine.Span{Start: span.Start, End: span.End}, engine.IterOptions{})
			if err != nil {
				return false, err
			}
			present := iter.First()
			iterErr := iter.Error()
			closeErr := iter.Close()
			if iterErr != nil {
				return false, iterErr
			}
			if closeErr != nil {
				return false, closeErr
			}
			if present {
				return true, nil
			}
		}
	}
	return false, nil
}

func (db *MetaDB) openHashSlotSnapshot(ctx context.Context, hashSlots []uint16, backupOnly bool) (io.ReadCloser, error) {
	normalized, err := normalizeSnapshotHashSlots(hashSlots)
	if err != nil {
		return nil, err
	}
	if err := checkSnapshotDB(ctx, db); err != nil {
		return nil, err
	}
	view, err := db.engine.NewSnapshot()
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	streamContext, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	done := make(chan struct{})
	goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskDatabaseBackupStream, func() {
		// Deferred cleanup also covers a panic recovered by the task registry.
		// A terminal read must never precede release of the pinned view.
		streamErr := io.ErrUnexpectedEOF
		defer close(done)
		defer func() { _ = writer.CloseWithError(streamErr) }()
		defer view.Close()
		streamErr = writeHashSlotSnapshotStream(streamContext, writer, view, normalized, backupOnly)
	})
	return &slotSnapshotStream{reader: reader, cancel: cancel, done: done}, nil
}

func writeHashSlotSnapshotStream(ctx context.Context, writer io.Writer, view snapshotReadView, hashSlots []HashSlot, backupOnly bool) error {
	entryCount, err := countSnapshotEntries(ctx, view, hashSlots, backupOnly)
	if err != nil {
		return err
	}
	checksum := crc32.NewIEEE()
	payload := io.MultiWriter(writer, checksum)
	header := make([]byte, 0, 4+2+2+len(hashSlots)*2+8)
	header = append(header, slotSnapshotMagic[:]...)
	header = binary.BigEndian.AppendUint16(header, slotSnapshotVersion)
	header = binary.BigEndian.AppendUint16(header, uint16(len(hashSlots)))
	for _, hashSlot := range hashSlots {
		header = binary.BigEndian.AppendUint16(header, uint16(hashSlot))
	}
	header = binary.BigEndian.AppendUint64(header, entryCount)
	if _, err := payload.Write(header); err != nil {
		return err
	}
	if err := visitSnapshotEntries(ctx, view, hashSlots, backupOnly, func(key, value []byte) error {
		lengths := make([]byte, 0, binary.MaxVarintLen64*2)
		lengths = binary.AppendUvarint(lengths, uint64(len(key)))
		lengths = binary.AppendUvarint(lengths, uint64(len(value)))
		if _, err := payload.Write(lengths); err != nil {
			return err
		}
		if _, err := payload.Write(key); err != nil {
			return err
		}
		_, err := payload.Write(value)
		return err
	}); err != nil {
		return err
	}
	trailer := make([]byte, 4)
	binary.BigEndian.PutUint32(trailer, checksum.Sum32())
	_, err = writer.Write(trailer)
	return err
}

func countSnapshotEntries(ctx context.Context, view snapshotReadView, hashSlots []HashSlot, backupOnly bool) (uint64, error) {
	var count uint64
	err := visitSnapshotEntries(ctx, view, hashSlots, backupOnly, func(_, _ []byte) error {
		if count == math.MaxInt {
			return dberrors.ErrInvalidArgument
		}
		count++
		return nil
	})
	return count, err
}

func visitSnapshotEntries(ctx context.Context, view snapshotReadView, hashSlots []HashSlot, backupOnly bool, visit func(key, value []byte) error) error {
	for _, hashSlot := range hashSlots {
		spans := hashSlotAllDataSpans(hashSlot)
		if backupOnly {
			spans = hashSlotBackupDataSpans(hashSlot)
		}
		for _, span := range spans {
			iter, err := view.NewIter(engine.Span{Start: span.Start, End: span.End}, engine.IterOptions{})
			if err != nil {
				return err
			}
			for ok := iter.First(); ok; ok = iter.Next() {
				if err := contextErr(ctx); err != nil {
					_ = iter.Close()
					return err
				}
				value, err := iter.Value()
				if err != nil {
					_ = iter.Close()
					return err
				}
				if err := visit(iter.Key(), value); err != nil {
					_ = iter.Close()
					return err
				}
			}
			if err := iter.Error(); err != nil {
				_ = iter.Close()
				return err
			}
			if err := iter.Close(); err != nil {
				return err
			}
		}
	}
	return nil
}

func hashSlotBackupDataSpans(hashSlot HashSlot) []Span {
	tables := defaultMetaRegistry.tables()
	spans := make([]Span, 0, len(tables)*2+1)
	for _, table := range tables {
		if table.ID == TableIDChannelRuntimeMeta || table.ID == TableIDChannelMigration || table.ID == TableIDHashSlotMigration {
			continue
		}
		spans = append(spans, prefixSpan(encodeRowPrefix(hashSlot, table.ID)))
		for _, index := range table.Indexes {
			spans = append(spans, prefixSpan(encodeIndexPrefix(hashSlot, table.ID, index.ID)))
		}
	}
	spans = append(spans, hashSlotSystemSpan(hashSlot))
	return spans
}

// ImportHashSlotSnapshot replaces hash-slot data with snap.
func (db *MetaDB) ImportHashSlotSnapshot(ctx context.Context, snap SlotSnapshot) error {
	return db.importHashSlotSnapshot(ctx, snap, false)
}

// ImportHashSlotSnapshotPreservingMigrationMeta imports while preserving local migration metadata.
func (db *MetaDB) ImportHashSlotSnapshotPreservingMigrationMeta(ctx context.Context, snap SlotSnapshot) error {
	return db.importHashSlotSnapshot(ctx, snap, true)
}

// DeleteHashSlotData removes all metadata for one hash slot.
func (db *MetaDB) DeleteHashSlotData(ctx context.Context, hashSlot uint16) error {
	return db.deleteHashSlotData(ctx, hashSlot, nil)
}

// deleteLegacySlotData atomically removes a legacy one-to-one physical Slot's
// hash-slot data and its state-machine applied watermark.
func (db *MetaDB) deleteLegacySlotData(ctx context.Context, slotID uint64) error {
	return db.deleteHashSlotData(ctx, uint16(slotID), encodeSlotAppliedIndexKey(slotID))
}

func (db *MetaDB) deleteHashSlotData(ctx context.Context, hashSlot uint16, slotAppliedKey []byte) error {
	if err := checkSnapshotDB(ctx, db); err != nil {
		return err
	}
	slot := HashSlot(hashSlot)
	unlock := db.lockHashSlots([]HashSlot{slot})
	defer unlock()
	finishMsgUpdateImport := db.beginMessageUpdateImport([]HashSlot{slot})
	defer finishMsgUpdateImport()

	batch := db.engine.NewBatch()
	defer batch.Close()
	for _, span := range hashSlotAllDataSpans(slot) {
		if err := batch.DeleteRange(engine.Span{Start: span.Start, End: span.End}); err != nil {
			return err
		}
	}
	if len(slotAppliedKey) != 0 {
		if err := batch.Delete(slotAppliedKey); err != nil {
			return err
		}
	}
	if err := batch.Commit(true); err != nil {
		return err
	}
	db.clearChannelCache()
	return nil
}

func (db *MetaDB) importHashSlotSnapshot(ctx context.Context, snap SlotSnapshot, preserveMigrationMeta bool) error {
	if err := checkSnapshotDB(ctx, db); err != nil {
		return err
	}
	normalized, err := normalizeSnapshotHashSlots(snap.HashSlots)
	if err != nil {
		return err
	}
	decoded, body, err := parseSlotSnapshotPayload(snap.Data)
	if err != nil {
		return err
	}
	if !equalUint16HashSlots(decoded.HashSlots, snap.HashSlots) || !equalUint16HashSlots(decoded.HashSlots, uint16HashSlots(normalized)) {
		return dberrors.ErrInvalidArgument
	}
	unlock := db.lockHashSlots(normalized)
	defer unlock()
	finishMsgUpdateImport := db.beginMessageUpdateImport(normalized)
	defer finishMsgUpdateImport()

	batch := db.engine.NewBatch()
	defer batch.Close()
	for _, hashSlot := range normalized {
		for _, span := range hashSlotSnapshotReplaceSpans(hashSlot, preserveMigrationMeta) {
			if err := batch.DeleteRange(engine.Span{Start: span.Start, End: span.End}); err != nil {
				return err
			}
		}
	}
	legacy := &snapshotFormat1{}
	if err := visitParsedSlotSnapshotPayload(decoded, body, func(key, value []byte) error {
		if err := contextErr(ctx); err != nil {
			return err
		}
		return db.stageSlotSnapshotEntry(batch, snapshotEntry{Key: key, Value: value}, normalized, preserveMigrationMeta, legacy)
	}); err != nil {
		return err
	}
	if err := batch.Commit(true); err != nil {
		return err
	}
	db.clearChannelCache()
	return nil
}

func checkSnapshotDB(ctx context.Context, db *MetaDB) error {
	if err := contextErr(ctx); err != nil {
		return err
	}
	if db == nil || db.engine == nil {
		return dberrors.ErrClosed
	}
	return nil
}

func contextErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func normalizeSnapshotHashSlots(hashSlots []uint16) ([]HashSlot, error) {
	if len(hashSlots) == 0 {
		return nil, dberrors.ErrInvalidArgument
	}
	slots := make([]HashSlot, 0, len(hashSlots))
	for _, hashSlot := range hashSlots {
		slots = append(slots, HashSlot(hashSlot))
	}
	return orderedHashSlots(slots), nil
}

func uint16HashSlots(hashSlots []HashSlot) []uint16 {
	out := make([]uint16, 0, len(hashSlots))
	for _, hashSlot := range hashSlots {
		out = append(out, uint16(hashSlot))
	}
	return out
}

func equalUint16HashSlots(a, b []uint16) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func hashSlotSnapshotReplaceSpans(hashSlot HashSlot, preserveMigrationMeta bool) []Span {
	if !preserveMigrationMeta {
		return hashSlotAllDataSpans(hashSlot)
	}
	tables := defaultMetaRegistry.rowTablesForSnapshot(true)
	spans := make([]Span, 0, len(tables)+2)
	for _, table := range tables {
		spans = append(spans, prefixSpan(encodeRowPrefix(hashSlot, table.ID)))
	}
	spans = append(spans, hashSlotIndexSpan(hashSlot), hashSlotSystemSpan(hashSlot))
	return spans
}

func hashSlotAllDataSpans(hashSlot HashSlot) []Span {
	return []Span{
		hashSlotRowSpan(hashSlot),
		hashSlotIndexSpan(hashSlot),
		hashSlotSystemSpan(hashSlot),
	}
}

func (db *MetaDB) stageSlotSnapshotEntry(batch *engine.Batch, entry snapshotEntry, hashSlots []HashSlot, preserveMigrationMeta bool, legacy *snapshotFormat1) error {
	if !snapshotEntryInHashSlots(entry.Key, hashSlots) {
		return dberrors.ErrInvalidArgument
	}
	if preserveMigrationMeta && isHashSlotMigrationSnapshotKey(entry.Key, hashSlots) {
		if _, ok, err := db.get(entry.Key); err != nil || ok {
			return err
		}
	}
	return legacy.stage(batch, entry.Key, entry.Value)
}

func snapshotEntryInHashSlots(key []byte, hashSlots []HashSlot) bool {
	// Row, index, and system spans are exact five-byte prefixes: metadata
	// domain, hash-slot partition, uint16 slot, and space. Decode that common
	// prefix once instead of allocating all candidate spans for every row.
	// This intentionally validates namespace ownership only, not row schemas.
	if len(key) < 5 || key[0] != byte(keycodec.DomainMeta) || key[1] != byte(keycodec.PartitionHashSlot) {
		return false
	}
	switch keycodec.Space(key[4]) {
	case keycodec.SpaceRow, keycodec.SpaceIndex, keycodec.SpaceSystem:
	default:
		return false
	}
	owner := HashSlot(binary.BigEndian.Uint16(key[2:4]))
	for _, hashSlot := range hashSlots {
		if owner == hashSlot {
			return true
		}
	}
	return false
}

func isHashSlotMigrationSnapshotKey(key []byte, hashSlots []HashSlot) bool {
	for _, hashSlot := range hashSlots {
		if bytesHasPrefix(key, encodeHashSlotMigrationRowPrefix(hashSlot)) {
			return true
		}
	}
	return false
}

func bytesInSpan(key []byte, span Span) bool {
	return bytesCompare(key, span.Start) >= 0 && bytesCompare(key, span.End) < 0
}

func bytesHasPrefix(key, prefix []byte) bool {
	return len(key) >= len(prefix) && bytesCompare(key[:len(prefix)], prefix) == 0
}

func bytesCompare(a, b []byte) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	default:
		return 0
	}
}

func beginSlotSnapshotPayload(hashSlots []HashSlot) ([]byte, int) {
	return beginSlotSnapshotPayloadWithCap(hashSlots, 32)
}

func beginSlotSnapshotPayloadWithCap(hashSlots []HashSlot, prealloc int) ([]byte, int) {
	return beginSlotSnapshotPayloadWithPrefixAndCap(hashSlots, 0, prealloc)
}

func beginSlotSnapshotPayloadWithPrefixAndCap(hashSlots []HashSlot, prefixLen int, prealloc int) ([]byte, int) {
	return beginSlotSnapshotPayloadWithPrefixInto(hashSlots, prefixLen, prealloc, prealloc, nil)
}

func beginSlotSnapshotPayloadWithPrefixInto(hashSlots []HashSlot, prefixLen int, reuseMinCap int, freshPrealloc int, dst []byte) ([]byte, int) {
	minCap := prefixLen + 4 + 2 + 2 + len(hashSlots)*2 + 8 + 4
	if reuseMinCap < minCap {
		reuseMinCap = minCap
	}
	if freshPrealloc < minCap {
		freshPrealloc = minCap
	}
	var data []byte
	if cap(dst) >= reuseMinCap {
		data = dst[:prefixLen]
		clear(data)
	} else {
		data = make([]byte, prefixLen, freshPrealloc)
	}
	data = append(data, slotSnapshotMagic[:]...)
	data = binary.BigEndian.AppendUint16(data, slotSnapshotVersion)
	data = binary.BigEndian.AppendUint16(data, uint16(len(hashSlots)))
	for _, hashSlot := range hashSlots {
		data = binary.BigEndian.AppendUint16(data, uint16(hashSlot))
	}
	countPos := len(data)
	data = binary.BigEndian.AppendUint64(data, 0)
	return data, countPos
}

func appendSlotSnapshotEntry(data []byte, key, value []byte) []byte {
	data = binary.AppendUvarint(data, uint64(len(key)))
	data = binary.AppendUvarint(data, uint64(len(value)))
	data = append(data, key...)
	return append(data, value...)
}

func finishSlotSnapshotPayload(data []byte, countPos int, entryCount int) ([]byte, SnapshotStats) {
	return finishSlotSnapshotPayloadWithPrefix(data, 0, countPos, entryCount)
}

func finishSlotSnapshotPayloadWithPrefix(data []byte, prefixLen int, countPos int, entryCount int) ([]byte, SnapshotStats) {
	binary.BigEndian.PutUint64(data[countPos:countPos+8], uint64(entryCount))
	sum := crc32.ChecksumIEEE(data[prefixLen:])
	data = binary.BigEndian.AppendUint32(data, sum)
	return data, SnapshotStats{EntryCount: entryCount, Bytes: len(data) - prefixLen}
}

func decodeSlotSnapshotPayload(data []byte) (decodedSlotSnapshot, error) {
	meta, body, err := parseSlotSnapshotPayload(data)
	if err != nil {
		return decodedSlotSnapshot{}, err
	}
	entries := make([]snapshotEntry, 0, meta.Stats.EntryCount)
	if err := visitParsedSlotSnapshotPayload(meta, body, func(key, value []byte) error {
		entries = append(entries, snapshotEntry{Key: append([]byte(nil), key...), Value: append([]byte(nil), value...)})
		return nil
	}); err != nil {
		return decodedSlotSnapshot{}, err
	}
	return decodedSlotSnapshot{HashSlots: append([]uint16(nil), meta.HashSlots...), Entries: entries, Stats: meta.Stats}, nil
}

func parseSlotSnapshotPayload(data []byte) (slotSnapshotMeta, []byte, error) {
	const minHeaderSize = 4 + 2 + 2 + 8 + 4
	if len(data) < minHeaderSize {
		return slotSnapshotMeta{}, nil, dberrors.ErrCorruptValue
	}
	body := data[:len(data)-4]
	want := binary.BigEndian.Uint32(data[len(data)-4:])
	if got := crc32.ChecksumIEEE(body); got != want {
		return slotSnapshotMeta{}, nil, dberrors.ErrChecksumMismatch
	}
	if string(body[:len(slotSnapshotMagic)]) != string(slotSnapshotMagic[:]) {
		return slotSnapshotMeta{}, nil, dberrors.ErrCorruptValue
	}
	body = body[len(slotSnapshotMagic):]
	version := binary.BigEndian.Uint16(body[:2])
	if version != slotSnapshotVersion {
		return slotSnapshotMeta{}, nil, fmt.Errorf("%w: unknown snapshot version %d", dberrors.ErrCorruptValue, version)
	}
	body = body[2:]
	hashSlotCount := int(binary.BigEndian.Uint16(body[:2]))
	body = body[2:]
	if len(body) < hashSlotCount*2+8 {
		return slotSnapshotMeta{}, nil, dberrors.ErrCorruptValue
	}
	hashSlots := make([]uint16, hashSlotCount)
	for i := 0; i < hashSlotCount; i++ {
		hashSlots[i] = binary.BigEndian.Uint16(body[:2])
		body = body[2:]
	}
	entryCount := binary.BigEndian.Uint64(body[:8])
	body = body[8:]
	return slotSnapshotMeta{HashSlots: hashSlots, Stats: SnapshotStats{EntryCount: int(entryCount), Bytes: len(data)}}, body, nil
}

func visitSlotSnapshotPayload(data []byte, fn func(key, value []byte) error) (slotSnapshotMeta, error) {
	meta, body, err := parseSlotSnapshotPayload(data)
	if err != nil {
		return slotSnapshotMeta{}, err
	}
	if err := visitParsedSlotSnapshotPayload(meta, body, fn); err != nil {
		return slotSnapshotMeta{}, err
	}
	return meta, nil
}

func visitParsedSlotSnapshotPayload(meta slotSnapshotMeta, body []byte, fn func(key, value []byte) error) error {
	for i := 0; i < meta.Stats.EntryCount; i++ {
		keyLen, n := binary.Uvarint(body)
		if n <= 0 {
			return dberrors.ErrCorruptValue
		}
		body = body[n:]
		valueLen, n := binary.Uvarint(body)
		if n <= 0 {
			return dberrors.ErrCorruptValue
		}
		body = body[n:]
		if uint64(len(body)) < keyLen+valueLen {
			return dberrors.ErrCorruptValue
		}
		keyEnd := int(keyLen)
		valueEnd := keyEnd + int(valueLen)
		if err := fn(body[:keyEnd], body[keyEnd:valueEnd]); err != nil {
			return err
		}
		body = body[valueEnd:]
	}
	if len(body) != 0 {
		return dberrors.ErrCorruptValue
	}
	return nil
}

func encodeSlotSnapshotPayload(hashSlots []uint16, entries []snapshotEntry) ([]byte, SnapshotStats) {
	normalized, err := normalizeSnapshotHashSlots(hashSlots)
	if err != nil {
		return nil, SnapshotStats{}
	}
	data, countPos := beginSlotSnapshotPayload(normalized)
	for _, entry := range entries {
		data = appendSlotSnapshotEntry(data, entry.Key, entry.Value)
	}
	return finishSlotSnapshotPayload(data, countPos, len(entries))
}
