package replication

import (
	"context"
	"errors"
	"sync"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

const (
	maxRecoveryProbeIndexes         = 256
	maxRecoveryReplacementProposals = 256
)

// StoreAdapterConfig bounds one local ReplicaStore adapter.
type StoreAdapterConfig struct {
	// Factory opens exact per-Channel durable state handles.
	Factory channelstore.Factory
	// MaxBatchItems caps positional Load and Sync admission.
	MaxBatchItems int
	// MaxBatchBytes caps identity bytes for Load and immutable mutation bytes for Sync.
	MaxBatchBytes int
}

type storeAdapter struct {
	cfg StoreAdapterConfig

	syncScratchMu     sync.Mutex
	syncScratchFree   []*storeSyncScratch
	bgSyncScratchFree []*storeSyncScratch
}

// NewStoreAdapter adapts the Channel store factory to the exact ReplicaStore
// seam used by the durable quorum log.
func NewStoreAdapter(cfg StoreAdapterConfig) (ReplicaStore, error) {
	if cfg.Factory == nil || cfg.MaxBatchItems <= 0 || cfg.MaxBatchBytes <= 0 {
		return nil, ch.ErrInvalidConfig
	}
	return &storeAdapter{cfg: cfg}, nil
}

func (a *storeAdapter) Load(ctx context.Context, batch LoadBatch) (LoadBatchResult, error) {
	if a == nil || ctx == nil || len(batch.Items) == 0 || len(batch.Items) > a.cfg.MaxBatchItems {
		return LoadBatchResult{}, ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return LoadBatchResult{}, err
	}
	bytes := 0
	for _, item := range batch.Items {
		if len(item.ProbeIndexes) > maxRecoveryProbeIndexes || !validProbeIndexes(item.ProbeIndexes) {
			return LoadBatchResult{}, ch.ErrInvalidConfig
		}
		probeBytes, ok := boundedProduct(a.cfg.MaxBatchBytes, len(item.ProbeIndexes), 192)
		if !ok {
			return LoadBatchResult{}, ch.ErrBackpressured
		}
		itemBytes, ok := boundedByteSize(a.cfg.MaxBatchBytes, 64, len(item.ChannelKey), len(item.ChannelID.ID), probeBytes)
		if !ok || bytes > a.cfg.MaxBatchBytes-itemBytes {
			return LoadBatchResult{}, ch.ErrBackpressured
		}
		bytes += itemBytes
	}
	result := LoadBatchResult{Items: make([]LoadResult, len(batch.Items))}
	promiseErrors := a.promiseLoadBatch(ctx, batch)
	for index, item := range batch.Items {
		if item.ChannelKey == "" || item.ChannelID.ID == "" {
			result.Items[index].Err = ch.ErrInvalidConfig
			continue
		}
		if promiseErrors != nil && promiseErrors[index] != nil {
			result.Items[index].Err = promiseErrors[index]
			continue
		}
		store, err := a.cfg.Factory.ChannelStore(item.ChannelKey, item.ChannelID)
		if err != nil {
			result.Items[index].Err = err
			continue
		}
		if item.Promise != (AuthorityID{}) && promiseErrors == nil {
			promiser, ok := store.(channelstore.AuthorityPromiser)
			if !ok {
				_ = store.Close()
				result.Items[index].Err = ch.ErrInvalidConfig
				continue
			}
			// Promise first: every append accepted before it is visible to the
			// read below, and every lower append after it is rejected.
			if err := promiser.PromiseAuthority(ctx, authorityFence(item.Promise)); err != nil {
				_ = store.Close()
				result.Items[index].Err = err
				continue
			}
		}
		state, entries, loadErr := loadExactRecoveryState(ctx, store, item.ProbeIndexes)
		closeErr := store.Close()
		if loadErr == nil && closeErr != nil {
			loadErr = closeErr
		}
		if loadErr == nil {
			loadErr = validateExactState(state)
		}
		if loadErr != nil {
			result.Items[index].Err = loadErr
			continue
		}
		result.Items[index].State = ReplicaState{
			LEO: state.LEO, Committed: state.HW,
			Manifest: state.Manifest, TailIdentity: state.TailIdentity,
		}
		result.Items[index].Entries = entries
	}
	return result, nil
}

// promiseLoadBatch preserves the bounded probe cohort through physical
// persistence. Factories without this capability keep the per-item path.
func (a *storeAdapter) promiseLoadBatch(ctx context.Context, batch LoadBatch) []error {
	batcher, ok := a.cfg.Factory.(channelstore.AuthorityPromiseBatcher)
	if !ok || len(batch.Items) < 2 {
		return nil
	}
	items := make([]channelstore.AuthorityPromiseBatchItem, 0, len(batch.Items))
	indexes := make([]int, 0, len(batch.Items))
	for i, item := range batch.Items {
		if item.ChannelKey != "" && item.ChannelID.ID != "" && item.Promise != (AuthorityID{}) {
			items = append(items, channelstore.AuthorityPromiseBatchItem{
				ChannelKey: item.ChannelKey, ChannelID: item.ChannelID, Promise: authorityFence(item.Promise),
			})
			indexes = append(indexes, i)
		}
	}
	if len(items) < 2 {
		return nil
	}
	errors := make([]error, len(batch.Items))
	results := batcher.PromiseAuthorityBatch(ctx, items)
	for i, index := range indexes {
		if len(results) != len(items) {
			errors[index] = ch.ErrInvalidConfig
		} else {
			errors[index] = results[i]
		}
	}
	return errors
}

func (a *storeAdapter) LookupCommands(ctx context.Context, lookups []CommandLookup) []CommandLookupResult {
	results := make([]CommandLookupResult, len(lookups))
	if a == nil || ctx == nil || len(lookups) == 0 || len(lookups) > a.cfg.MaxBatchItems {
		return rejectCommandLookups(results, ch.ErrInvalidConfig)
	}
	for index, lookup := range lookups {
		if lookup.ChannelKey == "" || lookup.ChannelID.ID == "" || lookup.CommandID == (ch.CommandID{}) ||
			lookup.MaxRecords <= 0 || lookup.MaxRecords > maxRecoveryProbeIndexes || lookup.MaxBytes <= 0 || lookup.MaxBytes > a.cfg.MaxBatchBytes {
			results[index].Err = ch.ErrInvalidConfig
			continue
		}
		store, err := a.cfg.Factory.ChannelStore(lookup.ChannelKey, lookup.ChannelID)
		if err != nil {
			results[index].Err = err
			continue
		}
		loader, ok := store.(channelstore.ExactProposalLookup)
		if !ok {
			results[index].Err = ch.ErrInvalidConfig
			_ = store.Close()
			continue
		}
		proposal, found, loadErr := loader.LoadExactProposal(ctx, channelstore.ExactProposalRequest{
			CommandID: lookup.CommandID, MaxRecords: lookup.MaxRecords, MaxBytes: lookup.MaxBytes,
		})
		closeErr := store.Close()
		if loadErr == nil && closeErr != nil {
			loadErr = closeErr
		}
		if loadErr != nil {
			results[index].Err = loadErr
			continue
		}
		results[index] = CommandLookupResult{
			Manifest: proposal.Manifest, Records: cloneRecords(proposal.Records), Found: found,
		}
	}
	return results
}

func rejectCommandLookups(results []CommandLookupResult, err error) []CommandLookupResult {
	for index := range results {
		results[index].Err = err
	}
	return results
}

func loadExactRecoveryState(ctx context.Context, store channelstore.ChannelStore, indexes []uint64) (channelstore.ExactState, []EntryProbe, error) {
	if len(indexes) == 0 {
		loader, ok := store.(channelstore.ExactStateLoader)
		if !ok {
			return channelstore.ExactState{}, nil, ch.ErrInvalidConfig
		}
		state, err := loader.LoadExactState(ctx)
		return state, nil, err
	}
	loader, ok := store.(channelstore.ExactRecoveryStateLoader)
	if !ok {
		return channelstore.ExactState{}, nil, ch.ErrInvalidConfig
	}
	recovery, err := loader.LoadExactRecoveryState(ctx, indexes)
	if err != nil {
		return channelstore.ExactState{}, nil, err
	}
	if len(recovery.Entries) != len(indexes) {
		return channelstore.ExactState{}, nil, ch.ErrLogConflict
	}
	entries := make([]EntryProbe, len(indexes))
	for position, entry := range recovery.Entries {
		if entry.Index != indexes[position] || entry.Present != (entry.Identity != (ch.EntryIdentity{})) ||
			(entry.Present && entry.Identity.Index != entry.Index) ||
			(entry.Present && !validEntryIdentity(entry.Identity)) ||
			(entry.Index <= recovery.LEO && !entry.Present) || (entry.Index > recovery.LEO && entry.Present) {
			return channelstore.ExactState{}, nil, ch.ErrLogConflict
		}
		entries[position] = EntryProbe{Index: entry.Index, Present: entry.Present, Identity: entry.Identity}
	}
	if !validProbeEntryChain(entries) {
		return channelstore.ExactState{}, nil, ch.ErrLogConflict
	}
	return recovery.ExactState, entries, nil
}

func validProbeIndexes(indexes []uint64) bool {
	seen := make(map[uint64]struct{}, len(indexes))
	for _, index := range indexes {
		if index == 0 {
			return false
		}
		if _, exists := seen[index]; exists {
			return false
		}
		seen[index] = struct{}{}
	}
	return true
}

func validEntryIdentity(identity ch.EntryIdentity) bool {
	if !ch.SupportedProposalVersion(identity.Version) || identity.ChannelEpoch == 0 || identity.LeaderTerm == 0 ||
		identity.FenceVersion == 0 || identity.Index == 0 || identity.PreviousIndex+1 != identity.Index ||
		identity.CommandID == (ch.CommandID{}) || identity.Digest == (ch.EntryDigest{}) {
		return false
	}
	if identity.PreviousIndex == 0 {
		return identity.PreviousTerm == 0 && identity.PreviousDigest == (ch.EntryDigest{})
	}
	return identity.PreviousTerm != 0 && identity.PreviousDigest != (ch.EntryDigest{})
}

func validProbeEntryChain(entries []EntryProbe) bool {
	byIndex := make(map[uint64]ch.EntryIdentity, len(entries))
	for _, entry := range entries {
		if entry.Present {
			byIndex[entry.Index] = entry.Identity
		}
	}
	for index, identity := range byIndex {
		if index <= 1 {
			continue
		}
		previous, probed := byIndex[index-1]
		if probed && (identity.PreviousIndex != previous.Index || identity.PreviousTerm != previous.LeaderTerm ||
			identity.PreviousDigest != previous.Digest) {
			return false
		}
	}
	return true
}

type leaderAppendBatchInto interface {
	AppendLeaderBatchInto(context.Context, []channelstore.AppendLeaderBatchItem, []channelstore.AppendLeaderBatchResult) []channelstore.AppendLeaderBatchResult
}

const (
	// Align retained sync scratch capacity with MaxExchangeBatchItems (256) and
	// freelist bound with peak peer+local worker concurrency (64).
	maxPooledStoreSyncCap     = MaxExchangeBatchItems
	maxPooledStoreSyncFreeLen = 64
	maxPooledStoreSyncBgFree  = 16
)

type storeSyncScratch struct {
	items   []channelstore.AppendLeaderBatchItem
	results []channelstore.AppendLeaderBatchResult
	fences  []channelstore.AuthorityFence
}

func (a *storeAdapter) borrowStoreSyncScratch() *storeSyncScratch {
	return a.borrowStoreSyncScratchFor(false)
}

func (a *storeAdapter) borrowStoreSyncScratchFor(trailing bool) *storeSyncScratch {
	a.syncScratchMu.Lock()
	if trailing {
		if n := len(a.bgSyncScratchFree); n > 0 {
			s := a.bgSyncScratchFree[n-1]
			a.bgSyncScratchFree[n-1] = nil
			a.bgSyncScratchFree = a.bgSyncScratchFree[:n-1]
			a.syncScratchMu.Unlock()
			return s
		}
		a.syncScratchMu.Unlock()
		return &storeSyncScratch{}
	}
	if n := len(a.syncScratchFree); n > 0 {
		s := a.syncScratchFree[n-1]
		a.syncScratchFree[n-1] = nil
		a.syncScratchFree = a.syncScratchFree[:n-1]
		a.syncScratchMu.Unlock()
		return s
	}
	a.syncScratchMu.Unlock()
	return &storeSyncScratch{}
}

func (a *storeAdapter) releaseStoreSyncScratch(s *storeSyncScratch) {
	a.releaseStoreSyncScratchFor(false, s)
}

func (a *storeAdapter) releaseStoreSyncScratchFor(trailing bool, s *storeSyncScratch) {
	if s == nil {
		return
	}
	clear(s.items)
	if cap(s.items) <= maxPooledStoreSyncCap {
		s.items = s.items[:0]
	} else {
		s.items = nil
	}
	clear(s.results)
	if cap(s.results) <= maxPooledStoreSyncCap {
		s.results = s.results[:0]
	} else {
		s.results = nil
	}
	clear(s.fences)
	if cap(s.fences) <= maxPooledStoreSyncCap {
		s.fences = s.fences[:0]
	} else {
		s.fences = nil
	}
	a.syncScratchMu.Lock()
	if trailing {
		if len(a.bgSyncScratchFree) < maxPooledStoreSyncBgFree {
			a.bgSyncScratchFree = append(a.bgSyncScratchFree, s)
		}
	} else if len(a.syncScratchFree) < maxPooledStoreSyncFreeLen {
		a.syncScratchFree = append(a.syncScratchFree, s)
	}
	a.syncScratchMu.Unlock()
}

func (a *storeAdapter) supportsBorrowedSyncPayloads() bool {
	if a == nil || a.cfg.Factory == nil {
		return false
	}
	capable, ok := a.cfg.Factory.(interface{ SupportsBorrowedSyncPayloads() bool })
	return ok && capable.SupportsBorrowedSyncPayloads()
}

func (a *storeAdapter) Sync(ctx context.Context, mutations []Mutation) []MutationResult {
	return a.SyncInto(ctx, mutations, nil)
}

func (a *storeAdapter) SyncInto(ctx context.Context, mutations []Mutation, resultsDst []MutationResult) []MutationResult {
	var results []MutationResult
	if cap(resultsDst) >= len(mutations) {
		results = resultsDst[:len(mutations)]
		clear(results)
	} else {
		allocCap := len(mutations)
		if resultsDst != nil && allocCap <= maxPooledStoreSyncCap {
			allocCap = min(nextPooledDrainCap(allocCap), maxPooledStoreSyncCap)
		}
		results = make([]MutationResult, len(mutations), allocCap)
	}
	if a == nil || ctx == nil || len(mutations) == 0 || len(mutations) > a.cfg.MaxBatchItems {
		return rejectMutations(results, ch.ErrInvalidConfig)
	}
	bytes := 0
	for _, mutation := range mutations {
		if mutation.Manifest.Version == quorumlog.MQTTSourceProposalManifestVersion && !a.supportsMQTTActivation() {
			return rejectMutations(results, ch.ErrInvalidConfig)
		}
		if mutation.Manifest.Version == quorumlog.MQTTReplayAnchorProposalManifestVersion && !a.supportsMQTTAnchors() {
			return rejectMutations(results, ch.ErrInvalidConfig)
		}
		if mutation.Manifest.Version == quorumlog.MQTTReplayRetirementProposalManifestVersion && !a.supportsMQTTRetirements() {
			return rejectMutations(results, ch.ErrInvalidConfig)
		}
		if !validMutation(mutation) {
			return rejectMutations(results, ch.ErrInvalidConfig)
		}
		itemBytes, ok := estimateMutationBytes(mutation, a.cfg.MaxBatchBytes)
		if !ok || bytes > a.cfg.MaxBatchBytes-itemBytes {
			return rejectMutations(results, ch.ErrBackpressured)
		}
		bytes += itemBytes
	}
	if err := ctx.Err(); err != nil {
		return rejectMutations(results, err)
	}
	if batcher, ok := a.cfg.Factory.(channelstore.LeaderAppendBatcher); ok {
		trailing := mutations[0].Class == MutationClassTrailing
		scratch := a.borrowStoreSyncScratchFor(trailing)
		defer a.releaseStoreSyncScratchFor(trailing, scratch)
		var items []channelstore.AppendLeaderBatchItem
		if cap(scratch.items) >= len(mutations) {
			items = scratch.items[:len(mutations)]
		} else {
			allocCap := len(mutations)
			if allocCap <= maxPooledStoreSyncCap {
				allocCap = min(nextPooledDrainCap(allocCap), maxPooledStoreSyncCap)
			}
			items = make([]channelstore.AppendLeaderBatchItem, len(mutations), allocCap)
		}
		scratch.items = items
		var fences []channelstore.AuthorityFence
		if cap(scratch.fences) >= len(mutations) {
			fences = scratch.fences[:len(mutations)]
		} else {
			allocCap := len(mutations)
			if allocCap <= maxPooledStoreSyncCap {
				allocCap = min(nextPooledDrainCap(allocCap), maxPooledStoreSyncCap)
			}
			fences = make([]channelstore.AuthorityFence, len(mutations), allocCap)
		}
		scratch.fences = fences
		for index, mutation := range mutations {
			class := channelStoreAppendClass(mutation.Class)
			var fencePtr *channelstore.AuthorityFence
			if mutation.Writer != (AuthorityID{}) {
				fences[index] = authorityFence(mutation.Writer)
				fencePtr = &fences[index]
			}
			items[index] = channelstore.AppendLeaderBatchItem{
				ChannelKey: mutation.ChannelKey,
				ChannelID:  mutation.ChannelID,
				Request: channelstore.AppendLeaderRequest{
					CommitObservation: mutation.CommitObservation,
					Records:           mutation.Records, Class: class, Committed: mutation.Committed, ExactBaseOffset: true,
					ExpectedBaseOffset: mutation.Manifest.BaseOffset, Proposal: mutation.Manifest,
					ServerAllocatedMessageIDs: mutation.ServerAllocatedMessageIDs,
					WriterAuthority:           fencePtr,
				},
			}
		}
		var batchResults []channelstore.AppendLeaderBatchResult
		if into, ok := batcher.(leaderAppendBatchInto); ok {
			batchResults = into.AppendLeaderBatchInto(ctx, items, scratch.results[:0])
			scratch.results = batchResults
		} else {
			batchResults = batcher.AppendLeaderBatch(ctx, items)
		}
		if len(batchResults) != len(mutations) {
			return rejectMutationsUnknown(results, ch.ErrInvalidConfig)
		}
		for index, result := range batchResults {
			results[index] = normalizeMutationResult(mutations[index], MutationResult{
				Outcome: result.Outcome, LastOffset: result.LastOffset, NeedFrom: result.NeedFrom, Err: result.Err,
			})
		}
		return results
	}
	for index, mutation := range mutations {
		store, err := a.cfg.Factory.ChannelStore(mutation.ChannelKey, mutation.ChannelID)
		if err != nil {
			results[index] = MutationResult{Outcome: ch.AppendOutcomeDefinitelyNotWritten, Err: err}
			continue
		}
		class := channelStoreAppendClass(mutation.Class)
		appendResult, appendErr := store.AppendLeader(ctx, channelstore.AppendLeaderRequest{
			CommitObservation: mutation.CommitObservation,
			Records:           mutation.Records, Class: class, Committed: mutation.Committed, ExactBaseOffset: true,
			ExpectedBaseOffset: mutation.Manifest.BaseOffset, Proposal: mutation.Manifest,
			ServerAllocatedMessageIDs: mutation.ServerAllocatedMessageIDs,
			WriterAuthority:           writerFence(mutation.Writer),
		})
		closeErr := store.Close()
		if appendErr == nil && closeErr != nil && !appendResult.Outcome.Durable() {
			appendErr = closeErr
		}
		results[index] = normalizeMutationResult(mutation, MutationResult{
			Outcome: appendResult.Outcome, LastOffset: appendResult.LastOffset,
			NeedFrom: appendResult.NeedFrom, Err: appendErr,
		})
	}
	return results
}

func authorityFence(id AuthorityID) channelstore.AuthorityFence {
	return channelstore.AuthorityFence{ChannelEpoch: id.ChannelEpoch, LeaderTerm: id.LeaderTerm, FenceVersion: id.FenceVersion}
}

// writerFence maps an explicit writer; zero keeps manifest-authority fencing.
func writerFence(writer AuthorityID) *channelstore.AuthorityFence {
	if writer == (AuthorityID{}) {
		return nil
	}
	fence := authorityFence(writer)
	return &fence
}

func channelStoreAppendClass(class MutationClass) channelstore.AppendClass {
	switch class {
	case MutationClassFollowerQuorum:
		return channelstore.AppendClassFollowerQuorum
	case MutationClassTrailing:
		return channelstore.AppendClassTrailing
	default:
		return channelstore.AppendClassLeaderQuorum
	}
}

func (a *storeAdapter) Replace(ctx context.Context, replacements []RecoveryReplacement) []RecoveryReplacementResult {
	results := make([]RecoveryReplacementResult, len(replacements))
	if a == nil || ctx == nil || len(replacements) == 0 || len(replacements) > a.cfg.MaxBatchItems {
		return rejectRecoveryReplacements(results, ch.ErrInvalidConfig)
	}
	totalBytes := 0
	for _, replacement := range replacements {
		for _, proposal := range replacement.Proposals {
			if proposal.Manifest.Version == quorumlog.MQTTReplayAnchorProposalManifestVersion && !a.supportsMQTTAnchors() {
				return rejectRecoveryReplacements(results, ch.ErrInvalidConfig)
			}
			if proposal.Manifest.Version == quorumlog.MQTTReplayRetirementProposalManifestVersion && !a.supportsMQTTRetirements() {
				return rejectRecoveryReplacements(results, ch.ErrInvalidConfig)
			}
			if proposal.Manifest.Version == quorumlog.MQTTSourceProposalManifestVersion && !a.supportsMQTTActivation() {
				return rejectRecoveryReplacements(results, ch.ErrInvalidConfig)
			}
		}
		itemBytes, validationErr := validateRecoveryReplacement(replacement, a.cfg.MaxBatchBytes)
		if validationErr != nil {
			return rejectRecoveryReplacements(results, validationErr)
		}
		if totalBytes > a.cfg.MaxBatchBytes-itemBytes {
			return rejectRecoveryReplacements(results, ch.ErrBackpressured)
		}
		totalBytes += itemBytes
	}
	if err := ctx.Err(); err != nil {
		return rejectRecoveryReplacements(results, err)
	}
	for index, replacement := range replacements {
		store, err := a.cfg.Factory.ChannelStore(replacement.ChannelKey, replacement.ChannelID)
		if err != nil {
			results[index] = RecoveryReplacementResult{Outcome: ch.AppendOutcomeDefinitelyNotWritten, Err: err}
			continue
		}
		replacer, ok := store.(channelstore.RecoverySuffixReplacer)
		if !ok {
			_ = store.Close()
			results[index] = RecoveryReplacementResult{Outcome: ch.AppendOutcomeDefinitelyNotWritten, Err: ch.ErrInvalidConfig}
			continue
		}
		proposals := make([]channelstore.RecoveryProposal, len(replacement.Proposals))
		for proposalIndex, proposal := range replacement.Proposals {
			proposals[proposalIndex] = channelstore.RecoveryProposal{Manifest: proposal.Manifest, Records: proposal.Records}
		}
		replaceResult, replaceErr := replacer.ReplaceRecoverySuffix(ctx, channelstore.ReplaceRecoverySuffixRequest{
			Expected: channelstore.ExactState{
				InitialState: channelstore.InitialState{
					LEO: replacement.Expected.LEO, HW: replacement.Expected.Committed,
					CheckpointHW: replacement.Expected.Committed,
				},
				Manifest: replacement.Expected.Manifest, TailIdentity: replacement.Expected.TailIdentity,
			},
			KeepThrough: replacement.KeepThrough,
			Proposals:   proposals,
			Committed:   replacement.Committed,
		})
		closeErr := store.Close()
		if replaceErr == nil && closeErr != nil && !replaceResult.Outcome.Durable() {
			replaceErr = closeErr
		}
		results[index] = normalizeRecoveryReplacementResult(replacement, RecoveryReplacementResult{
			Outcome: replaceResult.Outcome, LastOffset: replaceResult.LastOffset, Err: replaceErr,
		})
	}
	return results
}

// localRepairFetcher serves append-only local leader follower-repair reads
// without rejecting concurrent monotonic tail/HW growth under the same or
// bounded writer authority. External donor Fetch remains strict.
type localRepairFetcher interface {
	FetchForLocalRepair(ctx context.Context, request FetchRange, maxAuthority AuthorityID) FetchRangeResult
}

func (a *storeAdapter) Fetch(ctx context.Context, ranges []FetchRange) []FetchRangeResult {
	results := make([]FetchRangeResult, len(ranges))
	if a == nil || ctx == nil || len(ranges) == 0 || len(ranges) > a.cfg.MaxBatchItems {
		return rejectFetchRanges(results, ch.ErrInvalidConfig)
	}
	totalBytes := 0
	for _, request := range ranges {
		itemBytes, err := a.validateFetchRange(request)
		if err != nil {
			return rejectFetchRanges(results, err)
		}
		if totalBytes > a.cfg.MaxBatchBytes-itemBytes {
			return rejectFetchRanges(results, ch.ErrBackpressured)
		}
		totalBytes += itemBytes
	}
	if err := ctx.Err(); err != nil {
		return rejectFetchRanges(results, err)
	}
	for index, request := range ranges {
		results[index] = a.fetchOne(ctx, request, false, AuthorityID{})
	}
	return results
}

// FetchForLocalRepair reads one exact repair page from the active leader's
// local store. Unlike external donor Fetch, monotonic append-only LEO/HW
// growth under the same or bounded active writer authority stays valid because
// ReadExactRecoveryPage captures one atomic channel snapshot and
// recoveryProposalsFromPage still cryptographically verifies the Previous
// digest linkage and every sealed proposal manifest.
func (a *storeAdapter) FetchForLocalRepair(ctx context.Context, request FetchRange, maxAuthority AuthorityID) FetchRangeResult {
	if a == nil || ctx == nil {
		return FetchRangeResult{Err: ch.ErrInvalidConfig}
	}
	if _, err := a.validateFetchRange(request); err != nil {
		return FetchRangeResult{Err: err}
	}
	if err := ctx.Err(); err != nil {
		return FetchRangeResult{Err: err}
	}
	return a.fetchOne(ctx, request, true, maxAuthority)
}

func (a *storeAdapter) validateFetchRange(request FetchRange) (int, error) {
	if request.ChannelKey == "" || request.ChannelID.ID == "" || request.From == 0 || request.Through < request.From ||
		request.Through-request.From >= maxRecoveryProbeIndexes || request.MaxBytes <= 0 || request.MaxBytes > a.cfg.MaxBatchBytes {
		return 0, ch.ErrInvalidConfig
	}
	expected := channelstore.ExactState{
		InitialState: channelstore.InitialState{
			LEO: request.Expected.LEO, HW: request.Expected.Committed, CheckpointHW: request.Expected.Committed,
		},
		Manifest: request.Expected.Manifest, TailIdentity: request.Expected.TailIdentity,
	}
	if validateExactState(expected) != nil || request.Through > request.Expected.LEO {
		return 0, ch.ErrInvalidConfig
	}
	if request.From == 1 && request.Previous != (ch.EntryIdentity{}) ||
		request.From > 1 && (!validEntryIdentity(request.Previous) || request.Previous.Index != request.From-1) {
		return 0, ch.ErrInvalidConfig
	}
	itemBytes, ok := boundedByteSize(a.cfg.MaxBatchBytes, 192, len(request.ChannelKey), len(request.ChannelID.ID), request.MaxBytes)
	if !ok {
		return 0, ch.ErrBackpressured
	}
	return itemBytes, nil
}

func (a *storeAdapter) fetchOne(ctx context.Context, request FetchRange, allowAppendOnlyGrowth bool, maxAuthority AuthorityID) FetchRangeResult {
	store, err := a.cfg.Factory.ChannelStore(request.ChannelKey, request.ChannelID)
	if err != nil {
		return FetchRangeResult{Err: err}
	}
	reader, ok := store.(channelstore.ExactRecoveryPageReader)
	if !ok {
		_ = store.Close()
		return FetchRangeResult{Err: ch.ErrInvalidConfig}
	}
	page, readErr := reader.ReadExactRecoveryPage(ctx, channelstore.ExactRecoveryPageRequest{
		From: request.From, Through: request.Through, MaxBytes: request.MaxBytes,
	})
	closeErr := store.Close()
	if readErr == nil && closeErr != nil {
		readErr = closeErr
	}
	if readErr != nil {
		return FetchRangeResult{Err: readErr}
	}
	state := ReplicaState{
		LEO: page.LEO, Committed: page.HW, Manifest: page.Manifest, TailIdentity: page.TailIdentity,
	}
	if allowAppendOnlyGrowth {
		if !localRepairStateCompatible(request.Expected, state, maxAuthority) {
			return FetchRangeResult{Err: ch.ErrStaleMeta}
		}
	} else if state != request.Expected {
		return FetchRangeResult{Err: ch.ErrStaleMeta}
	}
	proposals, validationErr := recoveryProposalsFromPage(request, page)
	if validationErr != nil {
		return FetchRangeResult{Err: validationErr}
	}
	return FetchRangeResult{State: state, Proposals: proposals}
}

// localRepairStateCompatible reports whether actual is a monotonic append-only
// continuation of expected under an authority bounded by maxAuthority.
func localRepairStateCompatible(expected, actual ReplicaState, maxAuthority AuthorityID) bool {
	if actual.LEO < expected.LEO || actual.Committed < expected.Committed {
		return false
	}
	if actual.LEO == expected.LEO {
		return actual.Manifest == expected.Manifest && actual.TailIdentity == expected.TailIdentity
	}
	expectedAuth := AuthorityID{
		ChannelEpoch: expected.Manifest.ChannelEpoch,
		LeaderTerm:   expected.Manifest.LeaderTerm,
		FenceVersion: expected.Manifest.FenceVersion,
	}
	actualAuth := AuthorityID{
		ChannelEpoch: actual.Manifest.ChannelEpoch,
		LeaderTerm:   actual.Manifest.LeaderTerm,
		FenceVersion: actual.Manifest.FenceVersion,
	}
	if compareAuthorityID(actualAuth, expectedAuth) < 0 {
		return false
	}
	if maxAuthority != (AuthorityID{}) && compareAuthorityID(actualAuth, maxAuthority) > 0 {
		return false
	}
	return true
}

func recoveryProposalsFromPage(request FetchRange, page channelstore.ExactRecoveryPage) ([]RecoveryProposal, error) {
	count := len(page.Records)
	if count == 0 || count > int(request.Through-request.From+1) || count > maxRecoveryProbeIndexes || len(page.Entries) != count {
		return nil, ch.ErrLogConflict
	}
	entries := make([]EntryProbe, count)
	used := 0
	for index := range page.Records {
		expectedIndex := request.From + uint64(index)
		entry := page.Entries[index]
		if entry.Index != expectedIndex || !entry.Present || entry.Identity.Index != expectedIndex || !validEntryIdentity(entry.Identity) ||
			page.Records[index].Index != expectedIndex {
			return nil, ch.ErrLogConflict
		}
		page.Records[index].Epoch = entry.Identity.ChannelEpoch
		recordBytes := 96 + len(page.Records[index].FromUID) + len(page.Records[index].ClientMsgNo) + len(page.Records[index].Payload) + len(page.Records[index].PublicationMetadata)
		if used > request.MaxBytes-recordBytes {
			return nil, ch.ErrBackpressured
		}
		used += recordBytes
		entries[index] = EntryProbe{Index: entry.Index, Present: true, Identity: entry.Identity}
	}
	if !validProbeEntryChain(entries) {
		return nil, ch.ErrLogConflict
	}
	first := entries[0].Identity
	if first.PreviousIndex != request.Previous.Index || first.PreviousTerm != request.Previous.LeaderTerm ||
		first.PreviousDigest != request.Previous.Digest {
		return nil, ch.ErrLogConflict
	}
	proposals := make([]RecoveryProposal, 0, count)
	for first := 0; first < count; {
		identity := entries[first].Identity
		last := first + 1
		for last < count && entries[last].Identity.CommandID == identity.CommandID {
			candidate := entries[last].Identity
			if candidate.Version != identity.Version || candidate.ChannelEpoch != identity.ChannelEpoch ||
				candidate.LeaderTerm != identity.LeaderTerm || candidate.FenceVersion != identity.FenceVersion {
				return nil, ch.ErrLogConflict
			}
			last++
		}
		lastIdentity := entries[last-1].Identity
		manifest := ch.ProposalManifest{
			Version: identity.Version, ChannelEpoch: identity.ChannelEpoch, LeaderTerm: identity.LeaderTerm,
			FenceVersion: identity.FenceVersion, CommandID: identity.CommandID,
			BaseOffset: identity.PreviousIndex, LastOffset: lastIdentity.Index,
			PreviousTerm: identity.PreviousTerm, PreviousIndex: identity.PreviousIndex,
			PreviousDigest: identity.PreviousDigest, Digest: lastIdentity.Digest,
		}
		records := append([]ch.Record(nil), page.Records[first:last]...)
		sealed, derived, ok := ch.SealProposalManifest(manifest, records)
		if !ok || sealed != manifest || len(derived) != len(records) || derived[len(derived)-1] != lastIdentity {
			return nil, ch.ErrLogConflict
		}
		proposals = append(proposals, RecoveryProposal{Manifest: manifest, Records: records})
		first = last
	}
	if len(proposals) == 0 || proposals[0].Manifest.BaseOffset+1 != request.From ||
		proposals[len(proposals)-1].Manifest.LastOffset > request.Through {
		return nil, ch.ErrLogConflict
	}
	return proposals, nil
}

func rejectFetchRanges(results []FetchRangeResult, err error) []FetchRangeResult {
	for index := range results {
		results[index].Err = err
	}
	return results
}

func validateRecoveryReplacement(replacement RecoveryReplacement, maxBytes int) (int, error) {
	if replacement.ChannelKey == "" || replacement.ChannelID.ID == "" ||
		len(replacement.Proposals) > maxRecoveryReplacementProposals || replacement.KeepThrough > replacement.Expected.LEO ||
		replacement.KeepThrough < replacement.Expected.Committed || replacement.Committed < replacement.Expected.Committed {
		return 0, ch.ErrInvalidConfig
	}
	expected := channelstore.ExactState{
		InitialState: channelstore.InitialState{
			LEO: replacement.Expected.LEO, HW: replacement.Expected.Committed,
			CheckpointHW: replacement.Expected.Committed,
		},
		Manifest: replacement.Expected.Manifest, TailIdentity: replacement.Expected.TailIdentity,
	}
	if validateExactState(expected) != nil {
		return 0, ch.ErrInvalidConfig
	}
	total, ok := boundedByteSize(maxBytes, 256, len(replacement.ChannelKey), len(replacement.ChannelID.ID))
	if !ok {
		return 0, ch.ErrBackpressured
	}
	base := replacement.KeepThrough
	for _, proposal := range replacement.Proposals {
		mutation := Mutation{
			ChannelKey: replacement.ChannelKey, ChannelID: replacement.ChannelID,
			Manifest: proposal.Manifest, Records: proposal.Records,
		}
		if proposal.Manifest.BaseOffset != base || !validMutation(mutation) {
			return 0, ch.ErrInvalidConfig
		}
		itemBytes, ok := estimateMutationBytes(mutation, maxBytes-total)
		if !ok {
			return 0, ch.ErrBackpressured
		}
		total += itemBytes
		base = proposal.Manifest.LastOffset
	}
	if replacement.Committed > base {
		return 0, ch.ErrInvalidConfig
	}
	return total, nil
}

func normalizeRecoveryReplacementResult(replacement RecoveryReplacement, result RecoveryReplacementResult) RecoveryReplacementResult {
	lastOffset := replacement.KeepThrough
	if len(replacement.Proposals) > 0 {
		lastOffset = replacement.Proposals[len(replacement.Proposals)-1].Manifest.LastOffset
	}
	valid := result.Outcome.Valid()
	if result.Outcome.Durable() {
		valid = valid && result.Err == nil && result.LastOffset == lastOffset
	} else {
		valid = valid && result.Err != nil && result.LastOffset == 0
	}
	if valid {
		return result
	}
	return RecoveryReplacementResult{Outcome: ch.AppendOutcomeUnknown, Err: ch.ErrInvalidConfig}
}

func rejectRecoveryReplacements(results []RecoveryReplacementResult, err error) []RecoveryReplacementResult {
	outcome := ch.AppendOutcomeDefinitelyNotWritten
	if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
		!errors.Is(err, ch.ErrInvalidConfig) && !errors.Is(err, ch.ErrBackpressured) {
		outcome = ch.AppendOutcomeUnknown
	}
	for index := range results {
		results[index] = RecoveryReplacementResult{Outcome: outcome, Err: err}
	}
	return results
}

func rejectMutationsUnknown(results []MutationResult, err error) []MutationResult {
	for index := range results {
		results[index] = MutationResult{Outcome: ch.AppendOutcomeUnknown, Err: err}
	}
	return results
}

func validMutation(mutation Mutation) bool {
	if mutation.ChannelKey == "" || mutation.ChannelID.ID == "" ||
		!mutation.Class.valid() || !validOptionalAuthorityID(mutation.Writer) ||
		!mutation.Manifest.ValidFor(mutation.Manifest.BaseOffset, len(mutation.Records)) ||
		mutation.Committed > mutation.Manifest.LastOffset {
		return false
	}
	return ch.VerifyProposalManifest(mutation.Manifest, mutation.Records)
}

func estimateMutationBytes(mutation Mutation, maxBytes int) (int, bool) {
	const fixedBytes = 192
	total, ok := boundedByteSize(maxBytes, fixedBytes, len(mutation.ChannelKey), len(mutation.ChannelID.ID))
	if !ok {
		return 0, false
	}
	for _, record := range mutation.Records {
		itemBytes, ok := boundedByteSize(maxBytes-total, 96, len(record.FromUID), len(record.ClientMsgNo), len(record.Payload), len(record.PublicationMetadata))
		if !ok {
			return 0, false
		}
		total += itemBytes
	}
	return total, true
}

func boundedByteSize(limit int, values ...int) (int, bool) {
	if limit < 0 {
		return 0, false
	}
	total := 0
	for _, value := range values {
		if value < 0 || value > limit-total {
			return 0, false
		}
		total += value
	}
	return total, true
}

func boundedProduct(limit, left, right int) (int, bool) {
	if limit < 0 || left < 0 || right < 0 || (left != 0 && right > limit/left) {
		return 0, false
	}
	return left * right, true
}

func validateExactState(state channelstore.ExactState) error {
	if state.LEO == 0 {
		if state.HW != 0 || state.CheckpointHW != 0 || state.Manifest != (ch.ProposalManifest{}) ||
			state.TailIdentity != (ch.EntryIdentity{}) {
			return ch.ErrLogConflict
		}
		return nil
	}
	manifest := state.Manifest
	tail := state.TailIdentity
	if state.HW > state.LEO || state.CheckpointHW != state.HW || !manifest.StructurallyValid() ||
		manifest.LastOffset != state.LEO || !validEntryIdentity(tail) || tail.Version != manifest.Version || tail.Index != state.LEO ||
		tail.ChannelEpoch != manifest.ChannelEpoch || tail.LeaderTerm != manifest.LeaderTerm ||
		tail.FenceVersion != manifest.FenceVersion || tail.CommandID != manifest.CommandID || tail.Digest != manifest.Digest {
		return ch.ErrLogConflict
	}
	return nil
}

func normalizeMutationResult(mutation Mutation, result MutationResult) MutationResult {
	valid := result.Outcome.Valid()
	if result.Outcome.Durable() {
		valid = valid && result.Err == nil && result.LastOffset == mutation.Manifest.LastOffset && result.NeedFrom == 0
	} else {
		valid = valid && result.Err != nil && result.LastOffset == 0
		if result.NeedFrom != 0 {
			valid = valid && result.Outcome == ch.AppendOutcomeConflict && result.NeedFrom <= mutation.Manifest.LastOffset
		}
	}
	if valid {
		return result
	}
	return MutationResult{Outcome: ch.AppendOutcomeUnknown, Err: ch.ErrInvalidConfig}
}

func rejectMutations(results []MutationResult, err error) []MutationResult {
	outcome := ch.AppendOutcomeDefinitelyNotWritten
	if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
		!errors.Is(err, ch.ErrInvalidConfig) && !errors.Is(err, ch.ErrBackpressured) {
		outcome = ch.AppendOutcomeUnknown
	}
	for index := range results {
		results[index] = MutationResult{Outcome: outcome, Err: err}
	}
	return results
}

// supportsMQTTActivation refuses stores that only persist the message record.
func (a *storeAdapter) supportsMQTTActivation() bool {
	capable, ok := a.cfg.Factory.(channelstore.MQTTSourceActivationFactory)
	return ok && capable.SupportsMQTTSourceActivation()
}

func (a *storeAdapter) supportsMQTTAnchors() bool {
	capable, ok := a.cfg.Factory.(channelstore.MQTTReplayAnchorFactory)
	return ok && capable.SupportsMQTTReplayAnchors()
}

func (a *storeAdapter) supportsMQTTRetirements() bool {
	capable, ok := a.cfg.Factory.(channelstore.MQTTReplayRetirementFactory)
	return ok && capable.SupportsMQTTReplayRetirements()
}
