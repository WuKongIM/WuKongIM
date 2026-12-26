package replication

import (
	"context"
	"errors"
	"sync"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

const (
	// Align retained follower exchange scratch capacity with MaxExchangeBatchItems
	// (256) and freelist bound with peak peer+local worker concurrency (64).
	maxPooledExchangeServerCap    = MaxExchangeBatchItems
	maxPooledExchangeServerFree   = 64
	maxPooledExchangeServerBgFree = 16
)

type channelOperationKey struct {
	key ch.ChannelKey
	id  ch.ChannelID
}

type exchangeServerScratch struct {
	mutations         []Mutation
	mutationPositions []int
	mutationResults   []MutationResult
	seen              map[uint64]struct{}
	channelKinds      map[channelOperationKey]ExchangeKind
}

type replicaStoreSyncInto interface {
	SyncInto(context.Context, []Mutation, []MutationResult) []MutationResult
}

func (s *ExchangeServer) borrowScratch() *exchangeServerScratch {
	return s.borrowScratchFor(ExchangePriorityForeground)
}

func (s *ExchangeServer) borrowScratchFor(priority ExchangePriority) *exchangeServerScratch {
	if s != nil {
		s.scratchMu.Lock()
		if priority == ExchangePriorityBackground {
			if n := len(s.bgScratchFree); n > 0 {
				sc := s.bgScratchFree[n-1]
				s.bgScratchFree[n-1] = nil
				s.bgScratchFree = s.bgScratchFree[:n-1]
				s.scratchMu.Unlock()
				return sc
			}
			s.scratchMu.Unlock()
			return &exchangeServerScratch{}
		}
		if n := len(s.scratchFree); n > 0 {
			sc := s.scratchFree[n-1]
			s.scratchFree[n-1] = nil
			s.scratchFree = s.scratchFree[:n-1]
			s.scratchMu.Unlock()
			return sc
		}
		s.scratchMu.Unlock()
	}
	return &exchangeServerScratch{}
}

func (s *ExchangeServer) releaseScratch(sc *exchangeServerScratch) {
	s.releaseScratchFor(ExchangePriorityForeground, sc)
}

func (s *ExchangeServer) releaseScratchFor(priority ExchangePriority, sc *exchangeServerScratch) {
	if sc == nil {
		return
	}
	clear(sc.mutations)
	if cap(sc.mutations) <= maxPooledExchangeServerCap {
		sc.mutations = sc.mutations[:0]
	} else {
		sc.mutations = nil
	}
	if cap(sc.mutationPositions) <= maxPooledExchangeServerCap {
		sc.mutationPositions = sc.mutationPositions[:0]
	} else {
		sc.mutationPositions = nil
	}
	clear(sc.mutationResults)
	if cap(sc.mutationResults) <= maxPooledExchangeServerCap {
		sc.mutationResults = sc.mutationResults[:0]
	} else {
		sc.mutationResults = nil
	}
	if len(sc.seen) > maxPooledExchangeServerCap {
		sc.seen = nil
	} else {
		clear(sc.seen)
	}
	if len(sc.channelKinds) > maxPooledExchangeServerCap {
		sc.channelKinds = nil
	} else {
		clear(sc.channelKinds)
	}
	if s == nil {
		return
	}
	s.scratchMu.Lock()
	if priority == ExchangePriorityBackground {
		if len(s.bgScratchFree) < maxPooledExchangeServerBgFree {
			s.bgScratchFree = append(s.bgScratchFree, sc)
		}
	} else if len(s.scratchFree) < maxPooledExchangeServerFree {
		s.scratchFree = append(s.scratchFree, sc)
	}
	s.scratchMu.Unlock()
}

// ExchangeServerConfig configures one bounded follower exchange endpoint.
type ExchangeServerConfig struct {
	LocalNode     ch.NodeID
	Store         ReplicaStore
	Observer      StageObserver
	MaxBatchItems int
	MaxBatchBytes int
}

// ExchangeServer validates data-bearing peer work before synchronous storage.
type ExchangeServer struct {
	cfg ExchangeServerConfig
	// scratchMu guards instance-scoped reusable scratch buffers so hot follower
	// RPC workers survive GC cycles without reallocating 256-item slices/maps.
	// bgScratchFree isolates ExchangePriorityBackground batches from foreground
	// scratches so larger trailing batches cannot inflate foreground capacities.
	scratchMu     sync.Mutex
	scratchFree   []*exchangeServerScratch
	bgScratchFree []*exchangeServerScratch
}

// NewExchangeServer creates one exact follower exchange endpoint.
func NewExchangeServer(cfg ExchangeServerConfig) (*ExchangeServer, error) {
	if cfg.LocalNode == 0 || cfg.Store == nil || cfg.MaxBatchItems <= 0 || cfg.MaxBatchBytes <= 0 {
		return nil, ch.ErrInvalidConfig
	}
	return &ExchangeServer{cfg: cfg}, nil
}

// SupportsBorrowedPayload reports whether this server's underlying ReplicaStore
// synchronously consumes record payloads and record slices without retaining
// references after HandleInto returns.
func (s *ExchangeServer) SupportsBorrowedPayload() bool {
	if s == nil || s.cfg.Store == nil {
		return false
	}
	capable, ok := s.cfg.Store.(interface{ supportsBorrowedSyncPayloads() bool })
	return ok && capable.supportsBorrowedSyncPayloads()
}

// Handle validates and synchronously applies one bounded data-bearing batch.
func (s *ExchangeServer) Handle(ctx context.Context, from ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, error) {
	return s.HandleInto(ctx, from, batch, nil)
}

// HandleInto validates and synchronously applies one bounded data-bearing batch,
// reusing dst for response items when dst has sufficient capacity.
func (s *ExchangeServer) HandleInto(ctx context.Context, from ch.NodeID, batch ExchangeBatch, dst []ExchangeItemResult) (ExchangeBatchResult, error) {
	if s == nil || ctx == nil || from == 0 || batch.Version != ExchangeVersion || !batch.Priority.Valid() || len(batch.Items) == 0 || len(batch.Items) > s.cfg.MaxBatchItems {
		return ExchangeBatchResult{}, ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return ExchangeBatchResult{}, err
	}
	const inlineCheckLimit = 8
	nItems := len(batch.Items)
	type inlineOpEntry struct {
		reqID uint64
		opKey channelOperationKey
		kind  ExchangeKind
	}
	var inlineOps [inlineCheckLimit]inlineOpEntry
	inlineCount := 0
	scratch := s.borrowScratchFor(batch.Priority)
	var seen map[uint64]struct{}
	var channelKinds map[channelOperationKey]ExchangeKind
	if nItems > inlineCheckLimit {
		if scratch.seen == nil {
			scratch.seen = make(map[uint64]struct{}, nItems)
		}
		if scratch.channelKinds == nil {
			scratch.channelKinds = make(map[channelOperationKey]ExchangeKind, nItems)
		}
		seen = scratch.seen
		channelKinds = scratch.channelKinds
	}
	mutations := scratch.mutations[:0]
	mutationPositions := scratch.mutationPositions[:0]
	if batch.Items[0].Kind == ExchangeReplicate {
		wantCap := nItems
		if wantCap <= maxPooledExchangeServerCap {
			wantCap = min(nextPooledDrainCap(wantCap), maxPooledExchangeServerCap)
		}
		if cap(mutations) < nItems {
			mutations = make([]Mutation, 0, wantCap)
		}
		if cap(mutationPositions) < nItems {
			mutationPositions = make([]int, 0, wantCap)
		}
	}
	defer func() {
		scratch.mutations = mutations
		scratch.mutationPositions = mutationPositions
		s.releaseScratchFor(batch.Priority, scratch)
	}()
	var loads []LoadRequest
	var loadPositions []int
	var fetches []FetchRange
	var fetchPositions []int
	var fundingPositions []int
	totalBytes := 0
	for index, item := range batch.Items {
		if item.RequestID == 0 || item.Kind != ExchangeStoragePrepare && item.Kind != ExchangeStorageCancel && item.FundingNonce != 0 {
			return ExchangeBatchResult{}, ch.ErrInvalidConfig
		}
		if seen != nil {
			if _, exists := seen[item.RequestID]; exists {
				return ExchangeBatchResult{}, ch.ErrInvalidConfig
			}
			seen[item.RequestID] = struct{}{}
		} else {
			for i := 0; i < inlineCount; i++ {
				if inlineOps[i].reqID == item.RequestID {
					return ExchangeBatchResult{}, ch.ErrInvalidConfig
				}
			}
		}
		itemBytes := 0
		var operationKey channelOperationKey
		switch item.Kind {
		case ExchangeReplicate, ExchangeStoragePrepare, ExchangeStorageCancel:
			if item.Replicate == nil || item.Probe != nil || item.Fetch != nil {
				return ExchangeBatchResult{}, ch.ErrInvalidConfig
			}
			request := *item.Replicate
			if request.Leader != from || request.Follower != s.cfg.LocalNode || !request.Valid() {
				return ExchangeBatchResult{}, ch.ErrInvalidConfig
			}
			itemBytes = estimateReplicateRequestBytes(request)
			operationKey = channelOperationKey{key: request.ChannelKey, id: request.ChannelID}
			if item.Kind != ExchangeReplicate {
				if batch.Priority != ExchangePriorityForeground || item.FundingNonce == 0 {
					return ExchangeBatchResult{}, ch.ErrInvalidConfig
				}
				fundingPositions = append(fundingPositions, index)
				break
			}
			if item.FundingNonce != 0 {
				return ExchangeBatchResult{}, ch.ErrInvalidConfig
			}
			class := MutationClassFollowerQuorum
			if batch.Priority == ExchangePriorityBackground {
				class = MutationClassTrailing
			}
			mutations = append(mutations, Mutation{
				ChannelKey: request.ChannelKey, ChannelID: request.ChannelID,
				Manifest: request.Manifest, Records: request.Records, Committed: request.Committed,
				Class:                     class,
				ServerAllocatedMessageIDs: request.ServerAllocatedMessageIDs,
				Writer:                    request.Writer,
			})
			mutationPositions = append(mutationPositions, index)
		case ExchangeProbe:
			if batch.Priority != ExchangePriorityForeground || item.Probe == nil || item.Replicate != nil || item.Fetch != nil {
				return ExchangeBatchResult{}, ch.ErrInvalidConfig
			}
			request := *item.Probe
			if request.Leader != from || request.Follower != s.cfg.LocalNode || !request.Valid() {
				return ExchangeBatchResult{}, ch.ErrInvalidConfig
			}
			itemBytes = estimateProbeRequestBytes(request)
			operationKey = channelOperationKey{key: request.ChannelKey, id: request.ChannelID}
			loads = append(loads, LoadRequest{
				ChannelKey: request.ChannelKey, ChannelID: request.ChannelID,
				ProbeIndexes: append([]uint64(nil), request.Indexes...),
				Promise:      request.Promise,
			})
			loadPositions = append(loadPositions, index)
		case ExchangeFetch:
			if batch.Priority != ExchangePriorityForeground || item.Fetch == nil || item.Replicate != nil || item.Probe != nil {
				return ExchangeBatchResult{}, ch.ErrInvalidConfig
			}
			request := *item.Fetch
			if request.Leader != from || request.Follower != s.cfg.LocalNode || !request.Valid() {
				return ExchangeBatchResult{}, ch.ErrInvalidConfig
			}
			itemBytes = estimateFetchRequestBytes(request)
			operationKey = channelOperationKey{key: request.ChannelKey, id: request.ChannelID}
			fetches = append(fetches, FetchRange{
				ChannelKey: request.ChannelKey, ChannelID: request.ChannelID, Expected: request.Expected,
				From: request.From, Through: request.Through, Previous: request.Previous, MaxBytes: request.MaxBytes,
			})
			fetchPositions = append(fetchPositions, index)
		default:
			return ExchangeBatchResult{}, ch.ErrInvalidConfig
		}
		if channelKinds != nil {
			if previous, exists := channelKinds[operationKey]; exists && previous != item.Kind {
				return ExchangeBatchResult{}, ch.ErrInvalidConfig
			}
			channelKinds[operationKey] = item.Kind
		} else {
			for i := 0; i < inlineCount; i++ {
				if inlineOps[i].opKey == operationKey && inlineOps[i].kind != item.Kind {
					return ExchangeBatchResult{}, ch.ErrInvalidConfig
				}
			}
			inlineOps[inlineCount] = inlineOpEntry{reqID: item.RequestID, opKey: operationKey, kind: item.Kind}
			inlineCount++
		}
		if itemBytes > s.cfg.MaxBatchBytes || totalBytes > s.cfg.MaxBatchBytes-itemBytes {
			return ExchangeBatchResult{}, ch.ErrBackpressured
		}
		totalBytes += itemBytes
	}
	var responseItems []ExchangeItemResult
	if cap(dst) >= nItems {
		responseItems = dst[:nItems]
		clear(responseItems)
	} else {
		allocCap := nItems
		if dst != nil && nItems <= maxPooledExchangeServerCap {
			allocCap = nextPooledResultCap(nItems)
		}
		responseItems = make([]ExchangeItemResult, nItems, allocCap)
	}
	response := ExchangeBatchResult{Version: ExchangeVersion, Items: responseItems}
	for index, item := range batch.Items {
		response.Items[index].RequestID = item.RequestID
	}
	if len(fundingPositions) > 0 {
		funding, ok := s.cfg.Store.(storageFundingStore)
		if !ok {
			return ExchangeBatchResult{}, ch.ErrInvalidConfig
		}
		for _, position := range fundingPositions {
			item := batch.Items[position]
			request := *item.Replicate
			mutation := Mutation{ChannelKey: request.ChannelKey, ChannelID: request.ChannelID, Manifest: request.Manifest, Records: request.Records, Committed: request.Committed, Class: MutationClassFollowerQuorum, ServerAllocatedMessageIDs: request.ServerAllocatedMessageIDs}
			out, err := funding.prepareStorage(ctx, mutation, item.FundingNonce, item.Kind == ExchangeStorageCancel)
			result := StorageFundingResult{Nonce: item.FundingNonce}
			if err == nil {
				result.Prepared, result.Canceled = out.Prepared, out.Canceled
				if result.Prepared || result.Canceled {
					result.Proof = replicateProofFor(request)
				}
			} else {
				result.NeedFrom = out.NeedFrom
			}
			response.Items[position].Funding = result
		}
	}
	if len(loads) > 0 {
		loaded, err := s.cfg.Store.Load(ctx, LoadBatch{Items: loads})
		if err != nil || len(loaded.Items) != len(loads) {
			return ExchangeBatchResult{}, errInvalidExchangeResult
		}
		for index, result := range loaded.Items {
			request := *batch.Items[loadPositions[index]].Probe
			if request.Promise != (AuthorityID{}) && errors.Is(result.Err, ch.ErrStaleMeta) {
				// A higher durable promise refuses this authority. The reply uses
				// the closed stale-fence status, so sibling items still complete.
				response.Items[loadPositions[index]].Replicate = ReplicateResult{Status: ReplicateStaleFence}
				continue
			}
			probe, ok := mapProbeResult(request, result)
			if !ok {
				return ExchangeBatchResult{}, errInvalidExchangeResult
			}
			response.Items[loadPositions[index]].Probe = probe
		}
	}
	if len(mutations) > 0 {
		startedAt := time.Now()
		var results []MutationResult
		if syncInto, ok := s.cfg.Store.(replicaStoreSyncInto); ok {
			results = syncInto.SyncInto(ctx, mutations, scratch.mutationResults[:0])
			scratch.mutationResults = results
		} else {
			results = s.cfg.Store.Sync(ctx, mutations)
		}
		var storeErr error
		if len(results) != len(mutations) {
			storeErr = errInvalidExchangeResult
		} else {
			for index := range results {
				if results[index].Err != nil {
					storeErr = results[index].Err
					break
				}
			}
		}
		storeStage := stageFollowerForegroundStore
		if batch.Priority == ExchangePriorityBackground {
			storeStage = stageFollowerBackgroundStore
		}
		observeReplicationStage(s.cfg.Observer, storeStage, storeErr, time.Since(startedAt))
		if len(results) != len(mutations) {
			return ExchangeBatchResult{}, errInvalidExchangeResult
		}
		for index, result := range results {
			position := mutationPositions[index]
			mapped, ok := mapMutationResult(*batch.Items[position].Replicate, mutations[index], result)
			if !ok {
				return ExchangeBatchResult{}, errInvalidExchangeResult
			}
			response.Items[position].Replicate = mapped
		}
	}
	if len(fetches) > 0 {
		results := s.cfg.Store.Fetch(ctx, fetches)
		if len(results) != len(fetches) {
			return ExchangeBatchResult{}, errInvalidExchangeResult
		}
		for index, result := range results {
			position := fetchPositions[index]
			mapped, ok := mapFetchResult(*batch.Items[position].Fetch, result)
			if !ok {
				return ExchangeBatchResult{}, errInvalidExchangeResult
			}
			response.Items[position].Fetch = mapped
		}
	}
	return response, nil
}

func mapFetchResult(request FetchRequest, result FetchRangeResult) (FetchResult, bool) {
	if result.Err != nil || result.State != request.Expected || !validRecoveryProposals(request, result.Proposals) {
		return FetchResult{}, false
	}
	return FetchResult{
		Proof: fetchProofFor(request), State: result.State, Proposals: cloneRecoveryProposals(result.Proposals),
	}, true
}

func validRecoveryProposals(request FetchRequest, proposals []RecoveryProposal) bool {
	if len(proposals) == 0 {
		return false
	}
	base := request.From - 1
	records := 0
	bytes := 0
	previous := request.Previous
	for _, proposal := range proposals {
		manifest := proposal.Manifest
		if manifest.BaseOffset != base || !manifest.ValidFor(base, len(proposal.Records)) {
			return false
		}
		sealed, entries, ok := ch.SealProposalManifest(manifest, proposal.Records)
		if !ok || sealed != manifest || len(entries) != len(proposal.Records) || entries[len(entries)-1].Digest != manifest.Digest {
			return false
		}
		if manifest.PreviousIndex != previous.Index || manifest.PreviousTerm != previous.LeaderTerm ||
			manifest.PreviousDigest != previous.Digest {
			return false
		}
		for _, record := range proposal.Records {
			recordBytes := 96 + len(record.FromUID) + len(record.ClientMsgNo) + len(record.Payload) + len(record.PublicationMetadata)
			if bytes > request.MaxBytes-recordBytes {
				return false
			}
			bytes += recordBytes
			records++
		}
		previous = entries[len(entries)-1]
		base = manifest.LastOffset
	}
	return base >= request.From && base <= request.Through && records == int(base-request.From+1) && records <= maxRecoveryProbeIndexes
}

func cloneRecoveryProposals(source []RecoveryProposal) []RecoveryProposal {
	cloned := make([]RecoveryProposal, len(source))
	for index, proposal := range source {
		cloned[index].Manifest = proposal.Manifest
		cloned[index].Records = make([]ch.Record, len(proposal.Records))
		for recordIndex, record := range proposal.Records {
			record.Payload = append([]byte(nil), record.Payload...)
			record.PublicationMetadata = append([]byte(nil), record.PublicationMetadata...)
			cloned[index].Records[recordIndex] = record
		}
	}
	return cloned
}

func mapProbeResult(request ProbeRequest, result LoadResult) (ProbeResult, bool) {
	if result.Err != nil || !validReplicaState(result.State) || len(result.Entries) != len(request.Indexes) {
		return ProbeResult{}, false
	}
	entries := make([]EntryProbe, len(result.Entries))
	for index, entry := range result.Entries {
		if entry.Index != request.Indexes[index] || entry.Present != (entry.Identity != (ch.EntryIdentity{})) ||
			(entry.Present && entry.Identity.Index != entry.Index) ||
			(entry.Present && !validEntryIdentity(entry.Identity)) ||
			(entry.Index <= result.State.LEO && !entry.Present) || (entry.Index > result.State.LEO && entry.Present) {
			return ProbeResult{}, false
		}
		entries[index] = entry
	}
	if !validProbeEntryChain(entries) {
		return ProbeResult{}, false
	}
	return ProbeResult{Proof: probeProofFor(request), State: result.State, Entries: entries}, true
}

func validReplicaState(state ReplicaState) bool {
	if state.LEO == 0 {
		return state.Committed == 0 && state.Manifest == (ch.ProposalManifest{}) && state.TailIdentity == (ch.EntryIdentity{})
	}
	manifest := state.Manifest
	tail := state.TailIdentity
	return state.Committed <= state.LEO && manifest.StructurallyValid() && manifest.LastOffset == state.LEO &&
		validEntryIdentity(tail) && tail.Index == state.LEO && tail.Version == manifest.Version && tail.ChannelEpoch == manifest.ChannelEpoch &&
		tail.LeaderTerm == manifest.LeaderTerm && tail.FenceVersion == manifest.FenceVersion &&
		tail.CommandID == manifest.CommandID && tail.Digest == manifest.Digest
}

func mapMutationResult(request ReplicateRequest, mutation Mutation, result MutationResult) (ReplicateResult, bool) {
	if !result.Outcome.Valid() {
		return ReplicateResult{}, false
	}
	if result.Outcome.Durable() {
		if result.Err != nil || result.LastOffset != mutation.Manifest.LastOffset || result.NeedFrom != 0 {
			return ReplicateResult{}, false
		}
		status := ReplicateDurable
		if result.Outcome == ch.AppendOutcomeAlreadyDurable {
			status = ReplicateAlreadyDurable
		}
		return ReplicateResult{Status: status, LastOffset: result.LastOffset, Proof: replicateProofFor(request)}, true
	}
	if result.Err == nil || result.LastOffset != 0 {
		return ReplicateResult{}, false
	}
	switch result.Outcome {
	case ch.AppendOutcomeConflict:
		if result.NeedFrom > 0 && result.NeedFrom <= mutation.Manifest.LastOffset {
			return ReplicateResult{Status: ReplicateNeedFrom, NeedFrom: result.NeedFrom}, true
		}
		if result.NeedFrom != 0 {
			return ReplicateResult{}, false
		}
		return ReplicateResult{Status: ReplicateConflict}, true
	case ch.AppendOutcomeDefinitelyNotWritten:
		if result.NeedFrom != 0 {
			return ReplicateResult{}, false
		}
		if errors.Is(result.Err, ch.ErrStaleMeta) || errors.Is(result.Err, ch.ErrWriteFenced) || errors.Is(result.Err, ch.ErrNotReplica) {
			return ReplicateResult{Status: ReplicateStaleFence}, true
		}
		return ReplicateResult{Status: ReplicateBackpressured}, true
	case ch.AppendOutcomeUnknown:
		if result.NeedFrom != 0 {
			return ReplicateResult{}, false
		}
		return ReplicateResult{Status: ReplicateOutcomeUnknown}, true
	default:
		return ReplicateResult{}, false
	}
}
