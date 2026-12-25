package channels

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

const (
	channelMetaStageSlotRead      = "meta_slot_read"
	channelMetaStageCreateBuild   = "meta_create_build"
	channelMetaStageCreatePropose = "meta_create_propose"
	channelMetaStageCreateWrite   = "meta_create_write"
	channelMetaStageFinalRead     = "meta_final_read"
)

// SlotMetaSource resolves Channel metadata from Slot authoritative runtime metadata.
type SlotMetaSource struct {
	reader   RuntimeMetaReader
	batcher  *metaCreateBatcher
	batchErr error
	opts     SlotMetaSourceOptions
}

// appendMetaReloadability preserves floors for embeddings and identities that
// cannot be reloaded with the Slot fresh-read contract.
func appendMetaReloadability(source ChannelMetaSource) func(ch.ChannelID) bool {
	never := func(ch.ChannelID) bool { return false }
	if source == nil {
		return never
	}
	slot, isSlot := source.(*SlotMetaSource)
	if !isSlot {
		return nil
	}
	if slot == nil {
		return never
	}
	if _, ok := slot.reader.(RuntimeMetaFreshReader); !ok {
		return never
	}
	if slot.opts.WideFreshIDs {
		return func(id ch.ChannelID) bool {
			return id.Type != 0 && len(id.ID) > 0 && len(id.ID) <= 1<<16-1
		}
	}
	return func(id ch.ChannelID) bool {
		return id.Type != 0 && len(id.ID) > 0 && len(id.ID) <= 1024 &&
			utf8.ValidString(id.ID) && !strings.ContainsRune(id.ID, 0)
	}
}

// NewSlotMetaSource creates a Slot-backed ChannelMetaSource.
func NewSlotMetaSource(reader RuntimeMetaReader, opts ...SlotMetaSourceOptions) *SlotMetaSource {
	cfg := SlotMetaSourceOptions{}
	if len(opts) > 0 {
		cfg = opts[0]
	}
	cfg.DefaultReplicas = append([]ch.NodeID(nil), cfg.DefaultReplicas...)
	source := &SlotMetaSource{reader: reader, opts: cfg}
	if cfg.Router != nil && cfg.BatchStore != nil {
		source.batcher = newMetaCreateBatcher(cfg.Router, cfg.BatchStore, cfg.BatchObserver, cfg.Goroutines, source.buildRuntimeMetaBatch, source.observeMetaStage)
		if cfg.Placement == nil {
			source.batcher.skipRoutePeers = true
		} else if _, ok := cfg.Placement.(*SlotPlacementResolver); ok {
			source.batcher.skipRoutePeers = true
		}
		if cfg.metaCreateCollectWait > 0 {
			source.batcher.collectWait = cfg.metaCreateCollectWait
		}
	} else if cfg.Router != nil || cfg.BatchStore != nil {
		source.batchErr = fmt.Errorf("%w: runtime metadata batch router/store must be configured together", ch.ErrInvalidConfig)
	}
	return source
}

// Close stops new metadata-create admission, cancels queued entries, and joins
// the bounded in-flight Slot batches owned by this source.
func (s *SlotMetaSource) Close() error {
	if s == nil || s.batcher == nil {
		return nil
	}
	return s.batcher.close()
}

// ResolveChannelMeta returns metadata for id from authoritative Slot storage.
func (s *SlotMetaSource) ResolveChannelMeta(ctx context.Context, id ch.ChannelID) (ch.Meta, error) {
	if err := ctxErr(ctx); err != nil {
		return ch.Meta{}, err
	}
	started := time.Now()
	meta, err := s.readRuntimeMeta(ctx, id)
	s.observeMetaStage(channelMetaStageSlotRead, metaStageResult(err), time.Since(started))
	if err != nil {
		if errors.Is(err, metadb.ErrNotFound) {
			return ch.Meta{}, fmt.Errorf("%w: %v", ch.ErrChannelNotFound, id)
		}
		return ch.Meta{}, err
	}
	return projectRuntimeMeta(meta), nil
}

type runtimeMetaReadOnlyBatchReader interface {
	BatchReadChannelRuntimeMetasReadOnly(ctx context.Context, keys []metadb.ChannelKey) ([]RuntimeMetaReadResult, error)
}

type runtimeMetaDirectReadRouteBatchReader interface {
	BatchResolveChannelReadMetas(ctx context.Context, ids []ch.ChannelID, out []ChannelMetaResult) error
}

// ResolveChannelMetas batch-reads Slot-owned runtime metadata while preserving
// input alignment and item-scoped missing or stale outcomes.
func (s *SlotMetaSource) ResolveChannelMetas(ctx context.Context, ids []ch.ChannelID) []ChannelMetaResult {
	return s.resolveChannelMetasMode(ctx, ids, false)
}

// ResolveChannelReadMetas batch-reads Slot-owned runtime metadata for persisted
// read routing, projecting only scalar route and retention fields without
// allocating ChannelKey strings or Replicas/ISR slices.
func (s *SlotMetaSource) ResolveChannelReadMetas(ctx context.Context, ids []ch.ChannelID) []ChannelMetaResult {
	return s.resolveChannelMetasMode(ctx, ids, true)
}

func (s *SlotMetaSource) resolveChannelMetasMode(ctx context.Context, ids []ch.ChannelID, readOnlyRoute bool) []ChannelMetaResult {
	lease := readpool.FromContext(ctx)
	resolved := channelMetaResultSlicePool.MakeLen(lease, len(ids))
	if len(ids) == 0 {
		return resolved
	}
	if readOnlyRoute {
		if directReader, ok := s.reader.(runtimeMetaDirectReadRouteBatchReader); ok {
			started := time.Now()
			err := directReader.BatchResolveChannelReadMetas(ctx, ids, resolved)
			s.observeMetaStage(channelMetaStageSlotRead, metaStageResult(err), time.Since(started))
			if err != nil {
				for i := range resolved {
					resolved[i] = ChannelMetaResult{Err: err}
				}
			}
			return resolved
		}
	}
	reader, ok := s.reader.(RuntimeMetaBatchReader)
	if !ok {
		for i, id := range ids {
			meta, err := s.ResolveChannelMeta(ctx, id)
			resolved[i] = ChannelMetaResult{Meta: meta, Found: err == nil, Err: err}
		}
		return resolved
	}
	keys := metaChannelKeySlicePool.MakeLen(lease, len(ids))
	for i, id := range ids {
		keys[i] = metadb.ChannelKey{ChannelID: id.ID, ChannelType: int64(id.Type)}
	}
	started := time.Now()
	var (
		readResults []RuntimeMetaReadResult
		err         error
	)
	if readOnlyRoute {
		if roReader, ok := s.reader.(runtimeMetaReadOnlyBatchReader); ok {
			readResults, err = roReader.BatchReadChannelRuntimeMetasReadOnly(ctx, keys)
		} else {
			readResults, err = reader.BatchReadChannelRuntimeMetas(ctx, keys)
		}
	} else {
		readResults, err = reader.BatchReadChannelRuntimeMetas(ctx, keys)
	}
	s.observeMetaStage(channelMetaStageSlotRead, metaStageResult(err), time.Since(started))
	if err != nil {
		for i := range resolved {
			resolved[i].Err = err
		}
		return resolved
	}
	if len(readResults) != len(ids) {
		err := fmt.Errorf("%w: aligned runtime metadata batch", ch.ErrInvalidConfig)
		aligned := make([]ChannelMetaResult, len(ids))
		for i := range aligned {
			aligned[i].Err = err
		}
		return aligned
	}
	for i, result := range readResults {
		if result.Err != nil {
			if errors.Is(result.Err, metadb.ErrNotFound) {
				resolved[i].Err = fmt.Errorf("%w: %v", ch.ErrChannelNotFound, ids[i])
			} else {
				resolved[i].Err = result.Err
			}
			continue
		}
		if result.Meta.ChannelID != ids[i].ID || result.Meta.ChannelType != int64(ids[i].Type) {
			resolved[i].Err = fmt.Errorf("%w: resolved %s/%d for %v", ch.ErrStaleMeta, result.Meta.ChannelID, result.Meta.ChannelType, ids[i])
			continue
		}
		if readOnlyRoute {
			resolved[i] = ChannelMetaResult{Meta: ProjectPersistedReadMeta(result.Meta), Found: true}
		} else {
			resolved[i] = ChannelMetaResult{Meta: projectRuntimeMeta(result.Meta), Found: true}
		}
	}
	return resolved
}

// EnsureChannelMeta returns metadata for append admission, creating it when absent.
func (s *SlotMetaSource) EnsureChannelMeta(ctx context.Context, id ch.ChannelID) (ch.Meta, error) {
	if err := ctxErr(ctx); err != nil {
		return ch.Meta{}, err
	}
	started := time.Now()
	meta, err := s.readRuntimeMeta(ctx, id)
	s.observeMetaStage(channelMetaStageSlotRead, metaStageResult(err), time.Since(started))
	if err == nil {
		return projectRuntimeMeta(meta), nil
	}
	if !errors.Is(err, metadb.ErrNotFound) {
		return ch.Meta{}, err
	}
	if s.batchErr != nil {
		return ch.Meta{}, s.batchErr
	}
	if s.batcher == nil {
		return ch.Meta{}, fmt.Errorf("%w: missing runtime metadata batch router/store", ch.ErrInvalidConfig)
	}
	started = time.Now()
	outcome := s.batcher.ensure(ctx, id)
	meta, err = outcome.meta, outcome.err
	s.observeMetaStage(channelMetaStageCreateWrite, metaStageResult(err), time.Since(started))
	if err != nil {
		return ch.Meta{}, err
	}
	return projectRuntimeMeta(meta), nil
}

func (s *SlotMetaSource) buildRuntimeMetaBatch(ctx context.Context, plans []runtimeMetaCreatePlanItem) ([]RuntimeMetaCreateItem, error) {
	ids := make([]ch.ChannelID, len(plans))
	routes := make([]routing.Route, len(plans))
	for i, plan := range plans {
		ids[i], routes[i] = plan.id, plan.route
	}
	placements := make([]ChannelPlacement, len(plans))
	if s.opts.Placement != nil {
		var err error
		placements, err = s.opts.Placement.ResolveChannelPlacementBatch(ctx, ids, routes)
		if err != nil {
			return nil, err
		}
		if len(placements) != len(plans) {
			return nil, fmt.Errorf("%w: aligned channel placement batch", ch.ErrInvalidConfig)
		}
	} else {
		for i := range placements {
			placements[i] = ChannelPlacement{
				Leader: firstNodeID(s.opts.DefaultReplicas), Replicas: append([]ch.NodeID(nil), s.opts.DefaultReplicas...), MinISR: s.opts.DefaultMinISR,
			}
		}
	}
	items := make([]RuntimeMetaCreateItem, len(plans))
	for i, plan := range plans {
		meta, err := RuntimeMetaFromPlacement(plan.id, placements[i])
		if err != nil {
			return nil, err
		}
		items[i] = RuntimeMetaCreateItem{HashSlot: plan.route.HashSlot, Meta: meta}
	}
	return items, nil
}

func (s *SlotMetaSource) readRuntimeMeta(ctx context.Context, id ch.ChannelID) (metadb.ChannelRuntimeMeta, error) {
	if s == nil || s.reader == nil {
		return metadb.ChannelRuntimeMeta{}, fmt.Errorf("%w: slot metadata reader is nil", ch.ErrInvalidConfig)
	}
	meta, err := s.reader.GetChannelRuntimeMeta(ctx, id.ID, int64(id.Type))
	if err != nil {
		return metadb.ChannelRuntimeMeta{}, err
	}
	if meta.ChannelID != id.ID || meta.ChannelType != int64(id.Type) {
		return metadb.ChannelRuntimeMeta{}, fmt.Errorf("%w: resolved %s/%d for %v", ch.ErrStaleMeta, meta.ChannelID, meta.ChannelType, id)
	}
	return meta, nil
}

// RuntimeMetaFromPlacement builds one normalized create-only candidate from an
// authoritative placement decision. It is shared by ordinary append creation
// and person-directory prepare batches so both paths use identical metadata.
func RuntimeMetaFromPlacement(id ch.ChannelID, placement ChannelPlacement) (metadb.ChannelRuntimeMeta, error) {
	replicas := projectUint64NodeIDs(placement.Replicas)
	if len(replicas) == 0 {
		return metadb.ChannelRuntimeMeta{}, fmt.Errorf("%w: empty initial channel replicas", ch.ErrInvalidConfig)
	}
	leader := uint64(placement.Leader)
	if leader == 0 {
		leader = replicas[0]
	}
	minISR := placement.MinISR
	if minISR <= 0 {
		minISR = 1
	}
	if minISR > len(replicas) {
		return metadb.ChannelRuntimeMeta{}, fmt.Errorf("%w: initial min ISR exceeds replicas", ch.ErrInvalidConfig)
	}
	return metadb.NormalizeOwnedChannelRuntimeMeta(metadb.ChannelRuntimeMeta{
		ChannelID:    id.ID,
		ChannelType:  int64(id.Type),
		ChannelEpoch: 1,
		LeaderEpoch:  1,
		Leader:       leader,
		Replicas:     replicas,
		ISR:          append([]uint64(nil), replicas...),
		MinISR:       int64(minISR),
		Status:       uint8(ch.StatusActive),
	}), nil
}

func (s *SlotMetaSource) observeMetaStage(stage string, result string, d time.Duration) {
	if s == nil || s.opts.Observer == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	s.opts.Observer.ObserveChannelAppendStage(stage, result, d)
}

func metaStageResult(err error) string {
	if err == nil {
		return "ok"
	}
	if errors.Is(err, metadb.ErrNotFound) {
		return "miss"
	}
	return "err"
}

func firstNodeID(nodes []ch.NodeID) ch.NodeID {
	if len(nodes) == 0 {
		return 0
	}
	return nodes[0]
}
