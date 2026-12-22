package meta

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"slices"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/rowcodec"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/schema"
)

const (
	channelRuntimeMetaPrimaryFamilyID uint16 = 0
	channelRuntimeMetaPrimaryIndexID  uint16 = 1

	channelRuntimeMetaColumnChannelID   uint16 = 1
	channelRuntimeMetaColumnChannelType uint16 = 2
	channelRuntimeMetaColumnValue       uint16 = 3

	runtimeMetaColumnChannelEpoch        uint16 = 1
	runtimeMetaColumnLeaderEpoch         uint16 = 2
	runtimeMetaColumnReplicas            uint16 = 3
	runtimeMetaColumnISR                 uint16 = 4
	runtimeMetaColumnLeader              uint16 = 5
	runtimeMetaColumnMinISR              uint16 = 6
	runtimeMetaColumnStatus              uint16 = 7
	runtimeMetaColumnFeatures            uint16 = 8
	runtimeMetaColumnLeaseUntilMS        uint16 = 9
	runtimeMetaColumnRetentionThroughSeq uint16 = 10
	runtimeMetaColumnRetentionUpdatedAt  uint16 = 11
	runtimeMetaColumnWriteFenceToken     uint16 = 12
	runtimeMetaColumnWriteFenceVersion   uint16 = 13
	runtimeMetaColumnWriteFenceReason    uint16 = 14
	runtimeMetaColumnWriteFenceUntilMS   uint16 = 15
	runtimeMetaColumnRouteGeneration     uint16 = 16
	runtimeMetaColumnDirectoryGeneration uint16 = 17
)

const runtimeMetaValueVersion byte = 1

var channelRuntimeMetaTable = registerMetaTable(TableSpec[ChannelRuntimeMeta]{
	ID:   TableIDChannelRuntimeMeta,
	Name: "channel_runtime_meta",
	Columns: []schema.Column{
		{ID: channelRuntimeMetaColumnChannelID, Name: "channel_id", Type: schema.TypeString, Required: true},
		{ID: channelRuntimeMetaColumnChannelType, Name: "channel_type", Type: schema.TypeInt64, Required: true},
		{ID: channelRuntimeMetaColumnValue, Name: "value", Type: schema.TypeBytes},
	},
	Families: []schema.Family{{ID: channelRuntimeMetaPrimaryFamilyID, Name: "primary", Columns: []uint16{channelRuntimeMetaColumnValue}}},
	Primary: PrimarySpec[ChannelRuntimeMeta]{
		IndexID:  channelRuntimeMetaPrimaryIndexID,
		FamilyID: channelRuntimeMetaPrimaryFamilyID,
		Name:     "pk_channel_runtime_meta",
		Columns:  []uint16{channelRuntimeMetaColumnChannelID, channelRuntimeMetaColumnChannelType},
		Layout:   KeyLayout{KeyString, KeyInt64Ordered},
		Key: func(meta ChannelRuntimeMeta) KeyParts {
			return channelRuntimeMetaPrimaryKey(meta.ChannelID, meta.ChannelType)
		},
	},
	Validate: validateChannelRuntimeMeta,
	EncodeValueWithKey: func(primaryKey []byte, meta ChannelRuntimeMeta) ([]byte, error) {
		return encodeChannelRuntimeMetaValue(primaryKey, meta), nil
	},
	DecodeValueWithKey: func(primaryKey []byte, primary KeyParts, value []byte) (ChannelRuntimeMeta, error) {
		meta, err := decodeChannelRuntimeMetaValue(primaryKey, value)
		if err != nil {
			return ChannelRuntimeMeta{}, err
		}
		meta.ChannelID = primary[0].S
		meta.ChannelType = primary[1].I64
		return meta, nil
	},
})

// ChannelRuntimeMetaTable describes the runtime metadata table schema.
var ChannelRuntimeMetaTable = channelRuntimeMetaTable.Schema()

// ChannelRuntimeMeta stores authoritative channel routing and liveness metadata.
type ChannelRuntimeMeta struct {
	ChannelID    string
	ChannelType  int64
	ChannelEpoch uint64
	LeaderEpoch  uint64
	// RouteGeneration is the authoritative version of the channel routing record.
	RouteGeneration uint64
	Replicas        []uint64
	ISR             []uint64
	Leader          uint64
	MinISR          int64
	Status          uint8
	Features        uint64
	LeaseUntilMS    int64
	// RetentionThroughSeq is the highest sequence hidden by authoritative retention.
	RetentionThroughSeq uint64
	// RetentionUpdatedAtMS records the last retention update wall-clock time.
	RetentionUpdatedAtMS int64
	// WriteFenceToken identifies the task currently fencing writes.
	WriteFenceToken string
	// WriteFenceVersion is a monotonic per-channel fence generation.
	WriteFenceVersion uint64
	// WriteFenceReason records why writes are fenced.
	WriteFenceReason uint8
	// WriteFenceUntilMS is the fence lease deadline in milliseconds.
	WriteFenceUntilMS int64
	// DirectoryGeneration is the durable person-directory incarnation fence.
	// It survives business Channel deletion so delayed projection work from an
	// older incarnation cannot complete or overwrite the recreated directory.
	DirectoryGeneration uint64
}

// ChannelRuntimeMetaCreateResult is populated by Batch.Commit.
// Created is meaningful only after Commit returns nil and remains false before Commit.
type ChannelRuntimeMetaCreateResult struct {
	// Created reports whether Commit inserted the row instead of finding it already present.
	Created bool
}

// MonotonicResult describes how a runtime metadata upsert resolved.
type MonotonicResult uint8

const (
	// MonotonicApplied means the candidate was durably written.
	MonotonicApplied MonotonicResult = iota + 1
	// MonotonicIgnoredStale means the candidate was older than the stored value.
	MonotonicIgnoredStale
	// MonotonicConflict means the candidate conflicted with the stored value.
	MonotonicConflict
)

// ChannelRuntimeMetaCursor is a page cursor for runtime metadata scans.
type ChannelRuntimeMetaCursor struct {
	// ChannelID is the last returned channel ID.
	ChannelID string
	// ChannelType is the last returned channel type.
	ChannelType int64
}

// ChannelRetentionAdvance advances only the authoritative retention boundary.
type ChannelRetentionAdvance struct {
	ChannelID            string
	ChannelType          int64
	ExpectedChannelEpoch uint64
	ExpectedLeaderEpoch  uint64
	ExpectedLeader       uint64
	ExpectedLeaseUntilMS int64
	RetentionThroughSeq  uint64
	RetentionUpdatedAtMS int64
}

// UpsertChannelRuntimeMeta stores runtime metadata with monotonic conflict resolution.
func (s *Shard) UpsertChannelRuntimeMeta(ctx context.Context, meta ChannelRuntimeMeta) (MonotonicResult, error) {
	if err := s.check(ctx); err != nil {
		return 0, err
	}
	if err := validateChannelRuntimeMeta(meta); err != nil {
		return 0, err
	}
	unlock := s.lock()
	defer unlock()

	key := encodeChannelRuntimeMetaRowKey(s.hashSlot, meta.ChannelID, meta.ChannelType, channelRuntimeMetaPrimaryFamilyID)
	existing, exists, err := s.getChannelRuntimeMetaByKey(ctx, key, meta.ChannelID, meta.ChannelType)
	if err != nil {
		return 0, err
	}
	if !exists {
		if err := rejectRetiredRuntimeUpsert(&batchCommitState{db: s.db}, s.hashSlot, meta); err != nil {
			return MonotonicConflict, err
		}
	}
	next, result := resolveMonotonicChannelRuntimeMeta(existing, exists, meta)
	if result == MonotonicIgnoredStale {
		return result, nil
	}
	if result == MonotonicConflict {
		return result, dberrors.ErrConflict
	}
	batch := s.db.engine.NewBatch()
	defer batch.Close()
	value, err := channelRuntimeMetaTable.encodeValue(key, next)
	if err != nil {
		return 0, err
	}
	if err := batch.Set(key, value); err != nil {
		return 0, err
	}
	if err := s.db.commitTrackedBatch(batch, true); err != nil {
		return 0, err
	}
	return MonotonicApplied, nil
}

// GetChannelRuntimeMeta returns one runtime metadata row by channel.
func (s *Shard) GetChannelRuntimeMeta(ctx context.Context, channelID string, channelType int64) (ChannelRuntimeMeta, bool, error) {
	return s.getChannelRuntimeMeta(ctx, channelID, channelType, false)
}

// GetChannelRuntimeMetaReadOnly returns one runtime metadata row by channel
// without cloning cached immutable Replicas/ISR slices on cache hits. Callers
// must treat the returned Replicas and ISR slices as strictly read-only.
func (s *Shard) GetChannelRuntimeMetaReadOnly(ctx context.Context, channelID string, channelType int64) (ChannelRuntimeMeta, bool, error) {
	return s.getChannelRuntimeMeta(ctx, channelID, channelType, true)
}

func (s *Shard) getChannelRuntimeMeta(ctx context.Context, channelID string, channelType int64, borrowed bool) (ChannelRuntimeMeta, bool, error) {
	if err := s.check(ctx); err != nil {
		return ChannelRuntimeMeta{}, false, err
	}
	if err := validateKeyString(channelID); err != nil {
		return ChannelRuntimeMeta{}, false, err
	}
	if s.db.engine.IsClosed() {
		return ChannelRuntimeMeta{}, false, dberrors.ErrClosed
	}
	key := runtimeReadKey{hashSlot: s.hashSlot, channelID: channelID, channelType: channelType}
	var (
		m          ChannelRuntimeMeta
		ok         bool
		generation uint64
	)
	if borrowed {
		m, ok, generation = s.db.runtimeCache.getBorrowed(key)
	} else {
		m, ok, generation = s.db.runtimeCache.get(key)
	}
	if ok {
		return m, true, nil
	}
	m, found, err := channelRuntimeMetaTable.Get(ctx, s, channelRuntimeMetaPrimaryKey(channelID, channelType))
	if err == nil && found {
		if borrowed {
			s.db.runtimeCache.putOwned(key, m, generation)
		} else {
			s.db.runtimeCache.put(key, m, generation)
		}
	}
	return m, found, err
}

// DeleteChannelRuntimeMeta removes one runtime row while retaining its authority
// high water atomically. Subsequent recreation requires an explicit create.
func (s *Shard) DeleteChannelRuntimeMeta(ctx context.Context, channelID string, channelType int64) error {
	if err := s.check(ctx); err != nil {
		return err
	}
	batch := s.db.NewBatch()
	defer batch.Close()
	if err := batch.deleteChannelRuntimeMeta(s.hashSlot, channelID, channelType, true); err != nil {
		return err
	}
	return batch.Commit(ctx)
}

// ListChannelRuntimeMetaPage returns runtime metadata in channel ID/type order.
func (s *Shard) ListChannelRuntimeMetaPage(ctx context.Context, cursor ChannelRuntimeMetaCursor, limit int) ([]ChannelRuntimeMeta, ChannelRuntimeMetaCursor, bool, error) {
	return s.ListChannelRuntimeMetaPageInto(ctx, cursor, limit, nil)
}

// ListChannelRuntimeMetaPageInto returns runtime metadata in channel ID/type
// order while reusing dst capacity when provided.
func (s *Shard) ListChannelRuntimeMetaPageInto(ctx context.Context, cursor ChannelRuntimeMetaCursor, limit int, dst []ChannelRuntimeMeta) ([]ChannelRuntimeMeta, ChannelRuntimeMetaCursor, bool, error) {
	rows, nextCursor, done, _, err := s.ListChannelRuntimeMetaPageWithBackingInto(ctx, cursor, limit, dst, nil)
	return rows, nextCursor, done, err
}

// ListChannelRuntimeMetaPageWithBackingInto returns runtime metadata in channel
// ID/type order while reusing both dst and u64Dst (the shared backing slab for
// row Replicas and ISR slices). Each row's Replicas and ISR slices use full-slice
// capacity expressions so appending to one slice never mutates siblings.
func (s *Shard) ListChannelRuntimeMetaPageWithBackingInto(ctx context.Context, cursor ChannelRuntimeMetaCursor, limit int, dst []ChannelRuntimeMeta, u64Dst []uint64) ([]ChannelRuntimeMeta, ChannelRuntimeMetaCursor, bool, []uint64, error) {
	if err := s.check(ctx); err != nil {
		return nil, ChannelRuntimeMetaCursor{}, false, u64Dst, err
	}
	if err := validateChannelRuntimeMetaCursor(cursor); err != nil {
		return nil, ChannelRuntimeMetaCursor{}, false, u64Dst, err
	}
	if limit <= 0 {
		return nil, ChannelRuntimeMetaCursor{}, false, u64Dst, dberrors.ErrInvalidArgument
	}
	var afterBuf [2]KeyPart
	var after KeyParts
	if cursor != (ChannelRuntimeMetaCursor{}) {
		afterBuf[0] = String(cursor.ChannelID)
		afterBuf[1] = Int64Ordered(cursor.ChannelType)
		after = afterBuf[:]
	}
	if len(after) > 0 {
		if err := channelRuntimeMetaTable.validatePrimaryKey(after); err != nil {
			return nil, ChannelRuntimeMetaCursor{}, false, u64Dst, err
		}
	}

	sc := scanPrimaryScratchPool.Get().(*scanPrimaryScratch)
	defer putScanPrimaryScratch(sc)

	basePrefix := appendRowPrefix(sc.basePrefixBuf[:0], s.hashSlot, channelRuntimeMetaTable.spec.ID)
	spanStart := basePrefix
	spanEnd := keycodec.AppendPrefixEnd(sc.spanEndBuf[:0], basePrefix)
	if len(after) > 0 {
		afterKey, err := appendTablePrimaryRowKey(sc.afterKeyBuf[:0], s.hashSlot, channelRuntimeMetaTable.spec.ID, after, channelRuntimeMetaTable.spec.Primary.FamilyID, channelRuntimeMetaTable.spec.Primary.OmitFamilySuffix)
		if err != nil {
			return nil, ChannelRuntimeMetaCursor{}, false, u64Dst, err
		}
		spanStart = keycodec.AppendPrefixEnd(sc.spanStartBuf[:0], afterKey)
	}

	const maxScanPrimaryInitialRowCap = 16
	var (
		rows    []ChannelRuntimeMeta
		u64Slab = u64Dst
		done    = true
	)
	if dst != nil {
		rows = dst[:0]
	}
	iter, err := s.acquireTableReadIter(spanStart, spanEnd)
	if err != nil {
		return nil, ChannelRuntimeMetaCursor{}, false, u64Slab, err
	}
	var scanErr error
	for ok := iter.First(); ok; ok = iter.Next() {
		if err := contextErr(ctx); err != nil {
			scanErr = err
			break
		}
		keyView := iter.KeyView()
		pk, ok := channelRuntimeMetaTable.decodePrimaryRowKeyInto(basePrefix, keyView, sc.pkCurBuf[:0])
		if !ok {
			continue
		}
		if len(rows) == limit {
			done = false
			break
		}
		value, err := iter.ValueView()
		if err != nil {
			scanErr = err
			break
		}
		if u64Slab == nil {
			initRows := limit
			if initRows > maxScanPrimaryInitialRowCap {
				initRows = maxScanPrimaryInitialRowCap
			}
			u64Slab = make([]uint64, 0, initRows*6)
		}
		row, nextSlab, err := decodeChannelRuntimeMetaValueWithSlab(keyView, value, u64Slab)
		if err != nil {
			scanErr = err
			break
		}
		u64Slab = nextSlab
		row.ChannelID = pk[0].S
		row.ChannelType = pk[1].I64
		if rows == nil {
			initCap := limit
			if initCap > maxScanPrimaryInitialRowCap {
				initCap = maxScanPrimaryInitialRowCap
			}
			rows = make([]ChannelRuntimeMeta, 0, initCap)
		}
		rows = append(rows, row)
	}
	if scanErr == nil {
		scanErr = iter.Error()
	}
	closeErr := engine.ReleaseViewIter(iter)
	if scanErr == nil {
		scanErr = closeErr
	}
	if scanErr != nil {
		clear(rows)
		return nil, ChannelRuntimeMetaCursor{}, false, u64Slab, scanErr
	}
	nextCursor := cursor
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		nextCursor = ChannelRuntimeMetaCursor{ChannelID: last.ChannelID, ChannelType: last.ChannelType}
	}
	return rows, nextCursor, done, u64Slab, nil
}

// AdvanceChannelRetentionThroughSeq advances only retention fields behind an observed fence.
func (s *Shard) AdvanceChannelRetentionThroughSeq(ctx context.Context, req ChannelRetentionAdvance) error {
	if err := s.check(ctx); err != nil {
		return err
	}
	if err := validateKeyString(req.ChannelID); err != nil {
		return err
	}
	unlock := s.lock()
	defer unlock()

	key := encodeChannelRuntimeMetaRowKey(s.hashSlot, req.ChannelID, req.ChannelType, channelRuntimeMetaPrimaryFamilyID)
	existing, exists, err := s.getChannelRuntimeMetaByKey(ctx, key, req.ChannelID, req.ChannelType)
	if err != nil {
		return err
	}
	if !exists {
		return dberrors.ErrNotFound
	}
	if existing.ChannelEpoch != req.ExpectedChannelEpoch ||
		existing.LeaderEpoch != req.ExpectedLeaderEpoch ||
		existing.Leader != req.ExpectedLeader ||
		existing.LeaseUntilMS != req.ExpectedLeaseUntilMS {
		return dberrors.ErrConflict
	}
	if req.RetentionThroughSeq <= existing.RetentionThroughSeq {
		return nil
	}
	next := existing
	next.RetentionThroughSeq = req.RetentionThroughSeq
	next.RetentionUpdatedAtMS = req.RetentionUpdatedAtMS
	next.RouteGeneration = nextChannelRouteGeneration(existing.RouteGeneration)

	batch := s.db.engine.NewBatch()
	defer batch.Close()
	value, err := channelRuntimeMetaTable.encodeValue(key, next)
	if err != nil {
		return err
	}
	if err := batch.Set(key, value); err != nil {
		return err
	}
	return s.db.commitTrackedBatch(batch, true)
}

func (s *Shard) getChannelRuntimeMetaByKey(ctx context.Context, key []byte, channelID string, channelType int64) (ChannelRuntimeMeta, bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return ChannelRuntimeMeta{}, false, err
		}
	}
	var (
		meta      ChannelRuntimeMeta
		decodeErr error
	)
	ok, err := s.db.engine.View(key, func(value []byte) error {
		meta, decodeErr = decodeChannelRuntimeMetaValue(key, value)
		if decodeErr == nil {
			meta.ChannelID = channelID
			meta.ChannelType = channelType
		}
		return decodeErr
	})
	if err != nil || !ok {
		return ChannelRuntimeMeta{}, false, err
	}
	return meta, true, nil
}

func channelRuntimeMetaPrimaryKey(channelID string, channelType int64) KeyParts {
	return KeyParts{String(channelID), Int64Ordered(channelType)}
}

func validateChannelRuntimeMeta(meta ChannelRuntimeMeta) error {
	if err := validateKeyString(meta.ChannelID); err != nil {
		return err
	}
	if len(meta.Replicas) == 0 {
		return dberrors.ErrInvalidArgument
	}
	uniqueReplicas := countUniqueUint64(meta.Replicas)
	if meta.MinISR <= 0 || meta.MinISR > int64(uniqueReplicas) {
		return dberrors.ErrInvalidArgument
	}
	if len(meta.Replicas) <= 16 {
		for _, member := range meta.ISR {
			if !containsUint64(meta.Replicas, member) {
				return dberrors.ErrInvalidArgument
			}
		}
		if meta.Leader != 0 {
			if !containsUint64(meta.Replicas, meta.Leader) || !containsUint64(meta.ISR, meta.Leader) {
				return dberrors.ErrInvalidArgument
			}
		}
	} else {
		replicas := make(map[uint64]struct{}, uniqueReplicas)
		for _, replica := range meta.Replicas {
			replicas[replica] = struct{}{}
		}
		for _, member := range meta.ISR {
			if _, ok := replicas[member]; !ok {
				return dberrors.ErrInvalidArgument
			}
		}
		if meta.Leader != 0 {
			if _, ok := replicas[meta.Leader]; !ok || !containsUint64(meta.ISR, meta.Leader) {
				return dberrors.ErrInvalidArgument
			}
		}
	}
	if meta.WriteFenceToken == "" {
		if meta.WriteFenceReason != 0 || meta.WriteFenceUntilMS != 0 {
			return dberrors.ErrInvalidArgument
		}
	} else if meta.WriteFenceVersion == 0 || meta.WriteFenceReason == 0 || meta.WriteFenceUntilMS <= 0 {
		return dberrors.ErrInvalidArgument
	}
	return nil
}

// countUniqueUint64 returns the number of distinct elements in values without
// heap allocations for strictly increasing inputs or slices up to 16 elements.
func countUniqueUint64(values []uint64) int {
	n := len(values)
	if n <= 1 || isStrictlyIncreasingUint64(values) {
		return n
	}
	if n <= 16 {
		var unique [16]uint64
		count := 0
		for _, v := range values {
			if !containsUint64(unique[:count], v) {
				unique[count] = v
				count++
			}
		}
		return count
	}
	seen := make(map[uint64]struct{}, n)
	for _, v := range values {
		seen[v] = struct{}{}
	}
	return len(seen)
}

func normalizeChannelRuntimeMeta(meta ChannelRuntimeMeta) ChannelRuntimeMeta {
	meta.Replicas, meta.ISR = cloneUint64SlicePair(meta.Replicas, meta.ISR)
	return normalizeOwnedChannelRuntimeMeta(meta)
}

// cloneUint64SlicePair packs both replica and ISR copies into a single backing
// allocation while preserving full-slice capacity isolation between the two.
func cloneUint64SlicePair(a, b []uint64) ([]uint64, []uint64) {
	na, nb := len(a), len(b)
	if na == 0 && nb == 0 {
		return nil, nil
	}
	buf := make([]uint64, na+nb)
	var outA, outB []uint64
	if na > 0 {
		copy(buf[:na], a)
		outA = buf[:na:na]
	}
	if nb > 0 {
		copy(buf[na:], b)
		outB = buf[na : na+nb : na+nb]
	}
	return outA, outB
}

// normalizeOwnedChannelRuntimeMeta consumes freshly decoded or cloned replica
// slices. Borrowed caller slices must go through normalizeChannelRuntimeMeta.
func normalizeOwnedChannelRuntimeMeta(meta ChannelRuntimeMeta) ChannelRuntimeMeta {
	meta.Replicas = normalizeOwnedUint64Set(meta.Replicas)
	meta.ISR = normalizeOwnedUint64Set(meta.ISR)
	if meta.RouteGeneration == 0 {
		meta.RouteGeneration = maxUint64(meta.ChannelEpoch, meta.LeaderEpoch, meta.WriteFenceVersion, 1)
	}
	if meta.ChannelType == 1 && meta.DirectoryGeneration == 0 {
		meta.DirectoryGeneration = 1
	}
	return meta
}

// NormalizeChannelRuntimeMeta returns the canonical representation of runtime metadata.
func NormalizeChannelRuntimeMeta(meta ChannelRuntimeMeta) ChannelRuntimeMeta {
	return normalizeChannelRuntimeMeta(meta)
}

// NormalizeOwnedChannelRuntimeMeta canonicalizes runtime metadata whose Replicas
// and ISR slices are already exclusively owned by the caller (for example right
// after RPC decoding), avoiding redundant slice clones.
func NormalizeOwnedChannelRuntimeMeta(meta ChannelRuntimeMeta) ChannelRuntimeMeta {
	return normalizeOwnedChannelRuntimeMeta(meta)
}

// NormalizeReadOnlyChannelRuntimeMeta returns the canonical representation of
// runtime metadata without cloning Replicas or ISR when both slices are already
// strictly ascending and non-zero. Callers must treat returned slices as
// strictly read-only.
func NormalizeReadOnlyChannelRuntimeMeta(meta ChannelRuntimeMeta) ChannelRuntimeMeta {
	if isCanonicalUint64Set(meta.Replicas) && isCanonicalUint64Set(meta.ISR) {
		if meta.RouteGeneration == 0 {
			meta.RouteGeneration = maxUint64(meta.ChannelEpoch, meta.LeaderEpoch, meta.WriteFenceVersion, 1)
		}
		if meta.ChannelType == 1 && meta.DirectoryGeneration == 0 {
			meta.DirectoryGeneration = 1
		}
		return meta
	}
	return normalizeChannelRuntimeMeta(meta)
}

func resolveMonotonicChannelRuntimeMeta(existing ChannelRuntimeMeta, exists bool, candidate ChannelRuntimeMeta) (ChannelRuntimeMeta, MonotonicResult) {
	candidateHadRouteGeneration := candidate.RouteGeneration != 0
	candidate = normalizeChannelRuntimeMeta(candidate)
	if !exists {
		return candidate, MonotonicApplied
	}
	existing = normalizeChannelRuntimeMeta(existing)
	switch {
	case candidateHadRouteGeneration && candidate.RouteGeneration < existing.RouteGeneration:
		return existing, MonotonicIgnoredStale
	case candidate.ChannelEpoch < existing.ChannelEpoch:
		return existing, MonotonicIgnoredStale
	case candidate.ChannelEpoch > existing.ChannelEpoch:
		preserveRuntimeMetaState(existing, &candidate)
		return bumpRuntimeRoute(existing, candidate, candidateHadRouteGeneration)
	case candidate.LeaderEpoch < existing.LeaderEpoch:
		return existing, MonotonicIgnoredStale
	case candidate.LeaderEpoch > existing.LeaderEpoch:
		preserveRuntimeMetaState(existing, &candidate)
		return bumpRuntimeRoute(existing, candidate, candidateHadRouteGeneration)
	case candidate.Leader != existing.Leader:
		return existing, MonotonicConflict
	}
	if candidate.LeaseUntilMS < existing.LeaseUntilMS {
		candidate.LeaseUntilMS = existing.LeaseUntilMS
	}
	preserveRuntimeMetaState(existing, &candidate)
	return bumpRuntimeRoute(existing, candidate, candidateHadRouteGeneration)
}

func preserveRuntimeMetaState(existing ChannelRuntimeMeta, candidate *ChannelRuntimeMeta) {
	if candidate.DirectoryGeneration < existing.DirectoryGeneration {
		candidate.DirectoryGeneration = existing.DirectoryGeneration
	}
	if candidate.RetentionThroughSeq < existing.RetentionThroughSeq ||
		(candidate.RetentionThroughSeq == existing.RetentionThroughSeq && candidate.RetentionUpdatedAtMS < existing.RetentionUpdatedAtMS) {
		candidate.RetentionThroughSeq = existing.RetentionThroughSeq
		candidate.RetentionUpdatedAtMS = existing.RetentionUpdatedAtMS
	}
	if candidate.WriteFenceVersion <= existing.WriteFenceVersion {
		candidate.WriteFenceToken = existing.WriteFenceToken
		candidate.WriteFenceVersion = existing.WriteFenceVersion
		candidate.WriteFenceReason = existing.WriteFenceReason
		candidate.WriteFenceUntilMS = existing.WriteFenceUntilMS
	}
}

func bumpRuntimeRoute(existing, candidate ChannelRuntimeMeta, candidateHadRouteGeneration bool) (ChannelRuntimeMeta, MonotonicResult) {
	if !candidateHadRouteGeneration && candidate.RouteGeneration < existing.RouteGeneration {
		candidate.RouteGeneration = existing.RouteGeneration
	}
	if runtimeRouteChanged(existing, candidate) && candidate.RouteGeneration <= existing.RouteGeneration {
		if existing.RouteGeneration == ^uint64(0) {
			return existing, MonotonicConflict
		}
		candidate.RouteGeneration = nextChannelRouteGeneration(existing.RouteGeneration)
	}
	return candidate, MonotonicApplied
}

func runtimeRouteChanged(a, b ChannelRuntimeMeta) bool {
	return a.DirectoryGeneration != b.DirectoryGeneration ||
		a.ChannelEpoch != b.ChannelEpoch ||
		a.LeaderEpoch != b.LeaderEpoch ||
		a.Leader != b.Leader ||
		!slices.Equal(a.Replicas, b.Replicas) ||
		!slices.Equal(a.ISR, b.ISR) ||
		a.MinISR != b.MinISR ||
		a.Status != b.Status ||
		a.LeaseUntilMS != b.LeaseUntilMS ||
		a.RetentionThroughSeq != b.RetentionThroughSeq ||
		a.RetentionUpdatedAtMS != b.RetentionUpdatedAtMS ||
		a.WriteFenceToken != b.WriteFenceToken ||
		a.WriteFenceVersion != b.WriteFenceVersion ||
		a.WriteFenceReason != b.WriteFenceReason ||
		a.WriteFenceUntilMS != b.WriteFenceUntilMS
}

func nextChannelRouteGeneration(current uint64) uint64 {
	if current == ^uint64(0) {
		return current
	}
	return current + 1
}

// isCanonicalUint64Set reports whether values is already strictly ascending
// with all non-zero elements, matching normalizeOwnedUint64Set's output.
func isCanonicalUint64Set(values []uint64) bool {
	var prev uint64
	for _, v := range values {
		if v == 0 || v <= prev {
			return false
		}
		prev = v
	}
	return true
}

func encodeChannelRuntimeMetaValue(key []byte, meta ChannelRuntimeMeta) []byte {
	if isCanonicalUint64Set(meta.Replicas) && isCanonicalUint64Set(meta.ISR) {
		if meta.RouteGeneration == 0 {
			meta.RouteGeneration = maxUint64(meta.ChannelEpoch, meta.LeaderEpoch, meta.WriteFenceVersion, 1)
		}
		if meta.ChannelType == 1 && meta.DirectoryGeneration == 0 {
			meta.DirectoryGeneration = 1
		}
	} else {
		meta = normalizeChannelRuntimeMeta(meta)
	}
	var (
		w          rowcodec.Writer
		repStack   [64]byte
		isrStack   [64]byte
		repEncoded []byte
		isrEncoded []byte
	)
	if len(meta.Replicas) <= 6 {
		repEncoded = appendUint64SliceInto(repStack[:0], meta.Replicas)
	} else {
		repEncoded = encodeUint64Slice(meta.Replicas)
	}
	if len(meta.ISR) <= 6 {
		isrEncoded = appendUint64SliceInto(isrStack[:0], meta.ISR)
	} else {
		isrEncoded = encodeUint64Slice(meta.ISR)
	}
	_ = w.Uint64(runtimeMetaColumnChannelEpoch, meta.ChannelEpoch)
	_ = w.Uint64(runtimeMetaColumnLeaderEpoch, meta.LeaderEpoch)
	_ = w.RawBytes(runtimeMetaColumnReplicas, repEncoded)
	_ = w.RawBytes(runtimeMetaColumnISR, isrEncoded)
	_ = w.Uint64(runtimeMetaColumnLeader, meta.Leader)
	_ = w.Int64(runtimeMetaColumnMinISR, meta.MinISR)
	_ = w.Uint8(runtimeMetaColumnStatus, meta.Status)
	_ = w.Uint64(runtimeMetaColumnFeatures, meta.Features)
	_ = w.Int64(runtimeMetaColumnLeaseUntilMS, meta.LeaseUntilMS)
	_ = w.Uint64(runtimeMetaColumnRetentionThroughSeq, meta.RetentionThroughSeq)
	_ = w.Int64(runtimeMetaColumnRetentionUpdatedAt, meta.RetentionUpdatedAtMS)
	_ = w.String(runtimeMetaColumnWriteFenceToken, meta.WriteFenceToken)
	_ = w.Uint64(runtimeMetaColumnWriteFenceVersion, meta.WriteFenceVersion)
	_ = w.Uint8(runtimeMetaColumnWriteFenceReason, meta.WriteFenceReason)
	_ = w.Int64(runtimeMetaColumnWriteFenceUntilMS, meta.WriteFenceUntilMS)
	_ = w.Uint64(runtimeMetaColumnRouteGeneration, meta.RouteGeneration)
	_ = w.Uint64(runtimeMetaColumnDirectoryGeneration, meta.DirectoryGeneration)
	return rowcodec.Wrap(key, runtimeMetaValueVersion, rowcodec.CodecColumns, rowcodec.FlagChecksum, w.BorrowedBytes())
}

func decodeChannelRuntimeMetaValue(key []byte, value []byte) (ChannelRuntimeMeta, error) {
	meta, _, err := decodeChannelRuntimeMetaValueWithSlab(key, value, nil)
	return meta, err
}

func decodeChannelRuntimeMetaValueWithSlab(key []byte, value []byte, slab []uint64) (ChannelRuntimeMeta, []uint64, error) {
	env, err := rowcodec.UnwrapBorrowed(key, value)
	if err != nil {
		return ChannelRuntimeMeta{}, slab, err
	}
	if env.Version != runtimeMetaValueVersion || env.Codec != rowcodec.CodecColumns {
		return ChannelRuntimeMeta{}, slab, fmt.Errorf("%w: invalid runtime meta envelope", dberrors.ErrCorruptValue)
	}
	var (
		meta          ChannelRuntimeMeta
		replicasBody  []byte
		replicasCount int
		isrBody       []byte
		isrCount      int
	)
	scanner := rowcodec.BorrowedScanner(env.Payload)
	for scanner.Next() {
		switch scanner.ColumnID() {
		case runtimeMetaColumnReplicas:
			raw, err := scanner.BorrowedBytes()
			if err != nil {
				return ChannelRuntimeMeta{}, slab, err
			}
			replicasBody, replicasCount, err = parseUint64SlicePayload(raw)
			if err != nil {
				return ChannelRuntimeMeta{}, slab, err
			}
		case runtimeMetaColumnISR:
			raw, err := scanner.BorrowedBytes()
			if err != nil {
				return ChannelRuntimeMeta{}, slab, err
			}
			isrBody, isrCount, err = parseUint64SlicePayload(raw)
			if err != nil {
				return ChannelRuntimeMeta{}, slab, err
			}
		default:
			if err := decodeRuntimeMetaColumn(&scanner, &meta); err != nil {
				return ChannelRuntimeMeta{}, slab, err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return ChannelRuntimeMeta{}, slab, err
	}
	// Pack Replicas and ISR into one shared backing slice using full-slice
	// expressions so callers appending to Replicas cannot overwrite ISR or
	// adjacent rows in a caller-supplied slab.
	if total := replicasCount + isrCount; total > 0 {
		var backing []uint64
		if slab != nil {
			start := len(slab)
			need := start + total
			if cap(slab) < need {
				nextCap := cap(slab) * 2
				if nextCap < need {
					nextCap = need
				}
				if nextCap < 64 {
					nextCap = 64
				}
				grown := make([]uint64, start, nextCap)
				copy(grown, slab)
				slab = grown
			}
			slab = slab[:need]
			backing = slab[start:need:need]
		} else {
			backing = make([]uint64, total)
		}
		if replicasCount > 0 {
			meta.Replicas = backing[:replicasCount:replicasCount]
			fillUint64Slice(meta.Replicas, replicasBody)
		}
		if isrCount > 0 {
			meta.ISR = backing[replicasCount:total:total]
			fillUint64Slice(meta.ISR, isrBody)
		}
	}
	return normalizeOwnedChannelRuntimeMeta(meta), slab, nil
}

const (
	// runtimeMetaStatusDeleting and runtimeMetaStatusDeleted mirror
	// pkg/channel.StatusDeleting (3) and StatusDeleted (4) without importing
	// pkg/channel into the storage layer.
	runtimeMetaStatusDeleting uint8 = 3
	runtimeMetaStatusDeleted  uint8 = 4
)

// decodeChannelRuntimeMetaPersonFence extracts only the scalar person-directory
// append fence and write-fence/non-appendable status while performing the same
// envelope and column wire validation as decodeChannelRuntimeMetaValue, avoiding
// Replicas, ISR, and WriteFenceToken heap allocations on permission snapshot reads.
func decodeChannelRuntimeMetaPersonFence(key, value []byte) (PersonDirectoryAppendFence, bool, error) {
	env, err := rowcodec.UnwrapBorrowed(key, value)
	if err != nil {
		return PersonDirectoryAppendFence{}, false, err
	}
	if env.Version != runtimeMetaValueVersion || env.Codec != rowcodec.CodecColumns {
		return PersonDirectoryAppendFence{}, false, fmt.Errorf("%w: invalid runtime meta envelope", dberrors.ErrCorruptValue)
	}
	var (
		channelEpoch        uint64
		leaderEpoch         uint64
		leader              uint64
		minISR              int64
		status              uint8
		writeFenceVersion   uint64
		routeGeneration     uint64
		directoryGeneration uint64
		replicaCount        uint64
		isrCount            uint64
		hasWriteFence       bool
	)
	scanner := rowcodec.BorrowedScanner(env.Payload)
	for scanner.Next() {
		switch scanner.ColumnID() {
		case runtimeMetaColumnChannelEpoch:
			channelEpoch, err = scanner.Uint64()
		case runtimeMetaColumnLeaderEpoch:
			leaderEpoch, err = scanner.Uint64()
		case runtimeMetaColumnReplicas:
			var raw []byte
			raw, err = scanner.BorrowedBytes()
			if err == nil {
				replicaCount, err = validateUint64SliceCount(raw)
			}
		case runtimeMetaColumnISR:
			var raw []byte
			raw, err = scanner.BorrowedBytes()
			if err == nil {
				isrCount, err = validateUint64SliceCount(raw)
			}
		case runtimeMetaColumnLeader:
			leader, err = scanner.Uint64()
		case runtimeMetaColumnFeatures, runtimeMetaColumnRetentionThroughSeq:
			_, err = scanner.Uint64()
		case runtimeMetaColumnMinISR:
			minISR, err = scanner.Int64()
		case runtimeMetaColumnLeaseUntilMS, runtimeMetaColumnRetentionUpdatedAt, runtimeMetaColumnWriteFenceUntilMS:
			_, err = scanner.Int64()
		case runtimeMetaColumnStatus:
			status, err = scanner.Uint8()
		case runtimeMetaColumnWriteFenceReason:
			_, err = scanner.Uint8()
		case runtimeMetaColumnWriteFenceToken:
			var token string
			token, err = scanner.String()
			if err == nil {
				hasWriteFence = token != ""
			}
		case runtimeMetaColumnWriteFenceVersion:
			writeFenceVersion, err = scanner.Uint64()
		case runtimeMetaColumnRouteGeneration:
			routeGeneration, err = scanner.Uint64()
		case runtimeMetaColumnDirectoryGeneration:
			directoryGeneration, err = scanner.Uint64()
		default:
			err = nil
		}
		if err != nil {
			return PersonDirectoryAppendFence{}, false, err
		}
	}
	if err := scanner.Err(); err != nil {
		return PersonDirectoryAppendFence{}, false, err
	}
	if routeGeneration == 0 {
		routeGeneration = maxUint64(channelEpoch, leaderEpoch, writeFenceVersion, 1)
	}
	nonAppendable := hasWriteFence ||
		status == runtimeMetaStatusDeleting ||
		status == runtimeMetaStatusDeleted ||
		leader == 0 ||
		minISR <= 0 ||
		replicaCount == 0 ||
		isrCount == 0 ||
		uint64(minISR) > isrCount
	return PersonDirectoryAppendFence{
		ChannelEpoch:        channelEpoch,
		LeaderEpoch:         leaderEpoch,
		RouteGeneration:     routeGeneration,
		DirectoryGeneration: directoryGeneration,
	}, nonAppendable, nil
}

func decodeRuntimeMetaColumn(scanner *rowcodec.Scanner, meta *ChannelRuntimeMeta) error {
	switch scanner.ColumnID() {
	case runtimeMetaColumnChannelEpoch:
		value, err := scanner.Uint64()
		meta.ChannelEpoch = value
		return err
	case runtimeMetaColumnLeaderEpoch:
		value, err := scanner.Uint64()
		meta.LeaderEpoch = value
		return err
	case runtimeMetaColumnReplicas:
		value, err := scanner.BorrowedBytes()
		if err != nil {
			return err
		}
		meta.Replicas, err = decodeUint64Slice(value)
		return err
	case runtimeMetaColumnISR:
		value, err := scanner.BorrowedBytes()
		if err != nil {
			return err
		}
		meta.ISR, err = decodeUint64Slice(value)
		return err
	case runtimeMetaColumnLeader:
		value, err := scanner.Uint64()
		meta.Leader = value
		return err
	case runtimeMetaColumnMinISR:
		value, err := scanner.Int64()
		meta.MinISR = value
		return err
	case runtimeMetaColumnStatus:
		value, err := scanner.Uint8()
		meta.Status = value
		return err
	case runtimeMetaColumnFeatures:
		value, err := scanner.Uint64()
		meta.Features = value
		return err
	case runtimeMetaColumnLeaseUntilMS:
		value, err := scanner.Int64()
		meta.LeaseUntilMS = value
		return err
	case runtimeMetaColumnRetentionThroughSeq:
		value, err := scanner.Uint64()
		meta.RetentionThroughSeq = value
		return err
	case runtimeMetaColumnRetentionUpdatedAt:
		value, err := scanner.Int64()
		meta.RetentionUpdatedAtMS = value
		return err
	case runtimeMetaColumnWriteFenceToken:
		value, err := scanner.String()
		meta.WriteFenceToken = value
		return err
	case runtimeMetaColumnWriteFenceVersion:
		value, err := scanner.Uint64()
		meta.WriteFenceVersion = value
		return err
	case runtimeMetaColumnWriteFenceReason:
		value, err := scanner.Uint8()
		meta.WriteFenceReason = value
		return err
	case runtimeMetaColumnWriteFenceUntilMS:
		value, err := scanner.Int64()
		meta.WriteFenceUntilMS = value
		return err
	case runtimeMetaColumnRouteGeneration:
		value, err := scanner.Uint64()
		meta.RouteGeneration = value
		return err
	case runtimeMetaColumnDirectoryGeneration:
		value, err := scanner.Uint64()
		meta.DirectoryGeneration = value
		return err
	default:
		return nil
	}
}

func decodeChannelRuntimeMetaRowKey(prefix []byte, key []byte) (string, int64, uint16, bool) {
	if !bytes.HasPrefix(key, prefix) {
		return "", 0, 0, false
	}
	channelID, rest, err := keycodec.ReadString(key[len(prefix):])
	if err != nil || len(rest) != 10 {
		return "", 0, 0, false
	}
	ordered := binary.BigEndian.Uint64(rest[:8])
	channelType := int64(ordered ^ (uint64(1) << 63))
	familyID := binary.BigEndian.Uint16(rest[8:])
	return channelID, channelType, familyID, true
}

func validateChannelRuntimeMetaCursor(cursor ChannelRuntimeMetaCursor) error {
	if cursor == (ChannelRuntimeMetaCursor{}) {
		return nil
	}
	if cursor.ChannelID == "" {
		return dberrors.ErrInvalidArgument
	}
	return validateKeyString(cursor.ChannelID)
}

func appendUint64SliceInto(dst []byte, values []uint64) []byte {
	dst = binary.AppendUvarint(dst, uint64(len(values)))
	for _, value := range values {
		dst = binary.BigEndian.AppendUint64(dst, value)
	}
	return dst
}

func encodeUint64Slice(values []uint64) []byte {
	var lenBuf [binary.MaxVarintLen64]byte
	hdrLen := binary.PutUvarint(lenBuf[:], uint64(len(values)))
	out := make([]byte, hdrLen+len(values)*8)
	copy(out, lenBuf[:hdrLen])
	offset := hdrLen
	for _, value := range values {
		binary.BigEndian.PutUint64(out[offset:], value)
		offset += 8
	}
	return out
}

func validateUint64SliceCount(value []byte) (uint64, error) {
	count, n := binary.Uvarint(value)
	if n <= 0 {
		return 0, dberrors.ErrCorruptValue
	}
	if uint64(len(value)-n) != count*8 {
		return 0, dberrors.ErrCorruptValue
	}
	return count, nil
}

func parseUint64SlicePayload(value []byte) ([]byte, int, error) {
	count, n := binary.Uvarint(value)
	if n <= 0 {
		return nil, 0, dberrors.ErrCorruptValue
	}
	body := value[n:]
	if uint64(len(body)) != count*8 {
		return nil, 0, dberrors.ErrCorruptValue
	}
	return body, int(count), nil
}

func fillUint64Slice(dst []uint64, body []byte) {
	for i := range dst {
		dst[i] = binary.BigEndian.Uint64(body[:8])
		body = body[8:]
	}
}

func decodeUint64Slice(value []byte) ([]uint64, error) {
	body, count, err := parseUint64SlicePayload(value)
	if err != nil {
		return nil, err
	}
	out := make([]uint64, count)
	fillUint64Slice(out, body)
	return out, nil
}

func normalizeUint64Set(values []uint64) []uint64 {
	return normalizeOwnedUint64Set(append([]uint64(nil), values...))
}

func normalizeOwnedUint64Set(values []uint64) []uint64 {
	if len(values) == 0 {
		return nil
	}
	if isStrictlyIncreasingUint64(values) {
		return values
	}
	slices.Sort(values)
	return slices.Compact(values)
}

func isStrictlyIncreasingUint64(values []uint64) bool {
	for i := 1; i < len(values); i++ {
		if values[i] <= values[i-1] {
			return false
		}
	}
	return true
}

func containsUint64(values []uint64, target uint64) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func maxUint64(values ...uint64) uint64 {
	var out uint64
	for _, value := range values {
		if value > out {
			out = value
		}
	}
	return out
}
