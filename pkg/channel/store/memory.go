package store

import (
	"context"
	"errors"
	"sync"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// MemoryFactory creates in-memory channel stores for tests and benchmarks.
type MemoryFactory struct {
	mu       sync.Mutex
	channels map[ch.ChannelKey]*MemoryChannelStore
}

// NewMemoryFactory returns an empty in-memory store factory.
func NewMemoryFactory() *MemoryFactory {
	return &MemoryFactory{channels: make(map[ch.ChannelKey]*MemoryChannelStore)}
}

// ChannelStore returns the stable in-memory store for one channel.
func (f *MemoryFactory) ChannelStore(key ch.ChannelKey, id ch.ChannelID) (ChannelStore, error) {
	if f == nil {
		return nil, ch.ErrInvalidConfig
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if existing := f.channels[key]; existing != nil {
		return existing, nil
	}
	cs := &MemoryChannelStore{id: id}
	f.channels[key] = cs
	return cs, nil
}

// MemoryChannelStore is a mutex-protected durable-log test double.
type MemoryChannelStore struct {
	mu                 sync.Mutex
	id                 ch.ChannelID
	records            []ch.Record
	checkpoint         ch.Checkpoint
	retention          RetentionState
	proposalsByCommand map[[32]byte]proposalRecord
	proposalsByLast    map[uint64]proposalRecord
	entriesByIndex     map[uint64]ch.EntryIdentity
	// promise is the durable authority promise outside the log.
	promise        AuthorityFence
	promisePresent bool
}

// PromiseAuthority records promise; see AuthorityPromiser.
func (s *MemoryChannelStore) PromiseAuthority(ctx context.Context, promise AuthorityFence) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if promise.IsZero() {
		return ch.ErrInvalidConfig
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.promisePresent && promise.Compare(s.promise) < 0 {
		return ch.ErrStaleMeta
	}
	s.promise, s.promisePresent = promise, true
	return nil
}

// AuthorityPromise returns the current promise; see AuthorityPromiser.
func (s *MemoryChannelStore) AuthorityPromise(ctx context.Context) (AuthorityFence, bool, error) {
	if err := ctx.Err(); err != nil {
		return AuthorityFence{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.promise, s.promisePresent, nil
}

// Load returns the current in-memory offsets.
func (s *MemoryChannelStore) Load(ctx context.Context) (InitialState, error) {
	if err := ctx.Err(); err != nil {
		return InitialState{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	leo := s.leoLocked()
	return InitialState{LEO: leo, HW: minUint64(s.checkpoint.HW, leo), CheckpointHW: minUint64(s.checkpoint.HW, leo)}, nil
}

// LoadExactState returns one consistent exact durable frontier snapshot.
func (s *MemoryChannelStore) LoadExactState(ctx context.Context) (ExactState, error) {
	if err := ctx.Err(); err != nil {
		return ExactState{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadExactStateLocked()
}

// LoadExactRecoveryState returns one consistent frontier plus exact identities
// at the requested indexes.
func (s *MemoryChannelStore) LoadExactRecoveryState(ctx context.Context, indexes []uint64) (ExactRecoveryState, error) {
	if err := ctx.Err(); err != nil {
		return ExactRecoveryState{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadExactStateLocked()
	if err != nil {
		return ExactRecoveryState{}, err
	}
	result := ExactRecoveryState{ExactState: state, Entries: make([]ExactEntryProbe, len(indexes))}
	for position, index := range indexes {
		if index == 0 {
			return ExactRecoveryState{}, ch.ErrInvalidConfig
		}
		probe := ExactEntryProbe{Index: index}
		if index <= state.LEO {
			identity, present := s.entriesByIndex[index]
			if !present || identity.Index != index {
				return ExactRecoveryState{}, ch.ErrLogConflict
			}
			probe.Present = true
			probe.Identity = identity
		}
		result.Entries[position] = probe
	}
	return result, nil
}

// ReadExactRecoveryPage returns one proposal-aligned record and identity page
// from the same in-memory frontier view.
func (s *MemoryChannelStore) ReadExactRecoveryPage(ctx context.Context, req ExactRecoveryPageRequest) (ExactRecoveryPage, error) {
	if ctx == nil || req.From == 0 || req.Through < req.From || req.Through-req.From >= 256 || req.MaxBytes <= 0 {
		return ExactRecoveryPage{}, ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return ExactRecoveryPage{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadExactStateLocked()
	if err != nil {
		return ExactRecoveryPage{}, err
	}
	if req.Through > state.LEO {
		return ExactRecoveryPage{}, ch.ErrLogConflict
	}
	first, present := s.entriesByIndex[req.From]
	if !present {
		return ExactRecoveryPage{}, ch.ErrLogConflict
	}
	firstProposal, present := s.proposalsByCommand[first.CommandID]
	if !present || firstProposal.manifest.BaseOffset+1 != req.From {
		return ExactRecoveryPage{}, ch.ErrLogConflict
	}
	result := ExactRecoveryPage{
		ExactState: state,
		Records:    make([]ch.Record, 0, req.Through-req.From+1),
		Entries:    make([]ExactEntryProbe, 0, req.Through-req.From+1),
	}
	used := 0
	proposal := firstProposal
	for {
		if proposal.manifest.LastOffset > req.Through {
			if len(result.Records) == 0 {
				return ExactRecoveryPage{}, ch.ErrBackpressured
			}
			break
		}
		proposalRecords := make([]ch.Record, 0, proposal.manifest.LastOffset-proposal.manifest.BaseOffset)
		proposalEntries := make([]ExactEntryProbe, 0, proposal.manifest.LastOffset-proposal.manifest.BaseOffset)
		proposalBytes := 0
		for index := proposal.manifest.BaseOffset + 1; index <= proposal.manifest.LastOffset; index++ {
			record, recordPresent := s.recordBySeqLocked(index)
			identity, identityPresent := s.entriesByIndex[index]
			if !recordPresent {
				return ExactRecoveryPage{}, ch.ErrNotReady
			}
			if !identityPresent || identity.Index != index || identity.CommandID != proposal.manifest.CommandID {
				return ExactRecoveryPage{}, ch.ErrLogConflict
			}
			recordBytes := 96 + len(record.FromUID) + len(record.ClientMsgNo) + len(record.Payload) + len(record.PublicationMetadata)
			if proposalBytes > req.MaxBytes-recordBytes {
				return ExactRecoveryPage{}, ch.ErrBackpressured
			}
			proposalBytes += recordBytes
			proposalRecords = append(proposalRecords, cloneRecord(record))
			proposalEntries = append(proposalEntries, ExactEntryProbe{Index: index, Present: true, Identity: identity})
		}
		if used > req.MaxBytes-proposalBytes {
			if len(result.Records) == 0 {
				return ExactRecoveryPage{}, ch.ErrBackpressured
			}
			break
		}
		used += proposalBytes
		result.Records = append(result.Records, proposalRecords...)
		result.Entries = append(result.Entries, proposalEntries...)
		if proposal.manifest.LastOffset == req.Through {
			break
		}
		next, present := s.entriesByIndex[proposal.manifest.LastOffset+1]
		if !present {
			return ExactRecoveryPage{}, ch.ErrLogConflict
		}
		nextProposal, present := s.proposalsByCommand[next.CommandID]
		if !present || nextProposal.manifest.BaseOffset != proposal.manifest.LastOffset {
			return ExactRecoveryPage{}, ch.ErrLogConflict
		}
		proposal = nextProposal
	}
	return result, nil
}

// LoadExactProposal returns one immutable in-memory proposal and its records.
func (s *MemoryChannelStore) LoadExactProposal(ctx context.Context, req ExactProposalRequest) (ExactProposal, bool, error) {
	if ctx == nil || req.CommandID == (ch.CommandID{}) || req.MaxRecords <= 0 || req.MaxBytes <= 0 {
		return ExactProposal{}, false, ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return ExactProposal{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	proposal, present := s.proposalsByCommand[req.CommandID]
	if !present {
		return ExactProposal{}, false, nil
	}
	count := proposal.manifest.LastOffset - proposal.manifest.BaseOffset
	if count > uint64(req.MaxRecords) {
		return ExactProposal{}, false, ch.ErrBackpressured
	}
	records := make([]ch.Record, 0, count)
	used := 0
	for index := proposal.manifest.BaseOffset + 1; index <= proposal.manifest.LastOffset; index++ {
		record, ok := s.recordBySeqLocked(index)
		if !ok {
			return ExactProposal{}, false, ch.ErrLogConflict
		}
		recordBytes := 96 + len(record.FromUID) + len(record.ClientMsgNo) + len(record.Payload) + len(record.PublicationMetadata)
		if recordBytes > req.MaxBytes-used {
			return ExactProposal{}, false, ch.ErrBackpressured
		}
		used += recordBytes
		records = append(records, cloneRecord(record))
	}
	return ExactProposal{Manifest: proposal.manifest, Records: records}, true, nil
}

func (s *MemoryChannelStore) loadExactStateLocked() (ExactState, error) {
	leo := s.leoLocked()
	if s.checkpoint.HW > leo {
		return ExactState{}, ch.ErrLogConflict
	}
	state := ExactState{InitialState: InitialState{
		LEO: leo, HW: s.checkpoint.HW, CheckpointHW: s.checkpoint.HW,
	}}
	if leo == 0 {
		return state, nil
	}
	proposal, proposalOK := s.proposalsByLast[leo]
	entry, entryOK := s.entriesByIndex[leo]
	if !proposalOK || !entryOK || proposal.manifest.LastOffset != leo || proposal.manifest.Digest != entry.Digest ||
		proposal.manifest.LeaderTerm != entry.LeaderTerm || proposal.manifest.ChannelEpoch != entry.ChannelEpoch ||
		proposal.manifest.FenceVersion != entry.FenceVersion || proposal.manifest.CommandID != entry.CommandID {
		return ExactState{}, ch.ErrLogConflict
	}
	state.Manifest = proposal.manifest
	state.TailIdentity = entry
	return state, nil
}

// ReplaceRecoverySuffix atomically swaps an uncommitted divergent suffix for
// a fully verified sequence of exact proposals.
func (s *MemoryChannelStore) ReplaceRecoverySuffix(ctx context.Context, req ReplaceRecoverySuffixRequest) (ReplaceRecoverySuffixResult, error) {
	if ctx == nil {
		return replaceRecoverySuffixErrorResult(ch.ErrInvalidConfig), ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return replaceRecoverySuffixErrorResult(err), err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.loadExactStateLocked()
	if err != nil {
		return replaceRecoverySuffixErrorResult(err), err
	}
	if current != req.Expected || req.KeepThrough > current.LEO || req.KeepThrough < current.HW ||
		req.Committed < current.HW || req.KeepThrough < s.retention.LocalRetentionThroughSeq {
		return replaceRecoverySuffixErrorResult(ch.ErrLogConflict), ch.ErrLogConflict
	}
	if req.KeepThrough > 0 {
		if proposal, ok := s.proposalsByLast[req.KeepThrough]; !ok || proposal.manifest.LastOffset != req.KeepThrough {
			return replaceRecoverySuffixErrorResult(ch.ErrLogConflict), ch.ErrLogConflict
		}
	}

	prefixRecords := make([]ch.Record, 0, len(s.records))
	for _, record := range s.records {
		if record.Index <= req.KeepThrough {
			prefixRecords = append(prefixRecords, cloneRecord(record))
		}
	}
	next := &MemoryChannelStore{
		id:                 s.id,
		records:            prefixRecords,
		checkpoint:         s.checkpoint,
		retention:          s.retention,
		proposalsByCommand: make(map[[32]byte]proposalRecord),
		proposalsByLast:    make(map[uint64]proposalRecord),
		entriesByIndex:     make(map[uint64]ch.EntryIdentity),
	}
	if next.retention.RetainedMaxSeq > req.KeepThrough {
		next.retention.RetainedMaxSeq = req.KeepThrough
	}
	for command, proposal := range s.proposalsByCommand {
		if proposal.manifest.LastOffset <= req.KeepThrough {
			next.proposalsByCommand[command] = proposal
		}
	}
	for last, proposal := range s.proposalsByLast {
		if last <= req.KeepThrough {
			next.proposalsByLast[last] = proposal
		}
	}
	for index, identity := range s.entriesByIndex {
		if index <= req.KeepThrough {
			next.entriesByIndex[index] = identity
		}
	}
	base := req.KeepThrough
	for _, proposal := range req.Proposals {
		if proposal.Manifest.BaseOffset != base {
			return replaceRecoverySuffixErrorResult(ch.ErrInvalidConfig), ch.ErrInvalidConfig
		}
		result, appendErr := next.appendLeaderExactLocked(AppendLeaderRequest{
			Records: proposal.Records, ExactBaseOffset: true,
			ExpectedBaseOffset: base, Proposal: proposal.Manifest,
		})
		if appendErr != nil || !result.Outcome.Durable() {
			if appendErr == nil {
				appendErr = ch.ErrLogConflict
			}
			return replaceRecoverySuffixErrorResult(appendErr), appendErr
		}
		base = proposal.Manifest.LastOffset
	}
	if req.Committed > base {
		return replaceRecoverySuffixErrorResult(ch.ErrInvalidConfig), ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return replaceRecoverySuffixErrorResult(err), err
	}
	next.checkpoint.HW = req.Committed
	if next.retention.RetainedMaxSeq > base {
		next.retention.RetainedMaxSeq = base
	}
	s.records = next.records
	s.checkpoint = next.checkpoint
	s.retention = next.retention
	s.proposalsByCommand = next.proposalsByCommand
	s.proposalsByLast = next.proposalsByLast
	s.entriesByIndex = next.entriesByIndex
	return ReplaceRecoverySuffixResult{LastOffset: base, Outcome: AppendOutcomeDurable}, nil
}

func replaceRecoverySuffixErrorResult(err error) ReplaceRecoverySuffixResult {
	outcome := AppendOutcomeDefinitelyNotWritten
	if errors.Is(err, ch.ErrLogConflict) {
		outcome = AppendOutcomeConflict
	}
	return ReplaceRecoverySuffixResult{Outcome: outcome}
}

// AppendLeader appends records as the local leader and assigns continuous indexes.
func (s *MemoryChannelStore) AppendLeader(ctx context.Context, req AppendLeaderRequest) (AppendLeaderResult, error) {
	if err := ctx.Err(); err != nil {
		return appendLeaderErrorResult(err), err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.ExactBaseOffset {
		if req.Committed > req.Proposal.LastOffset {
			return appendLeaderErrorResult(ch.ErrInvalidConfig), ch.ErrInvalidConfig
		}
		result, err := s.appendLeaderExactLocked(req)
		if err == nil && result.Outcome.Durable() && req.Committed > s.checkpoint.HW {
			s.checkpoint.HW = req.Committed
		}
		return result, err
	}
	if req.Committed != 0 {
		return appendLeaderErrorResult(ch.ErrInvalidConfig), ch.ErrInvalidConfig
	}
	if err := validatePublicationRecords(req.Records); err != nil {
		return appendLeaderErrorResult(err), err
	}
	if len(req.Records) == 0 {
		leo := s.leoLocked()
		return AppendLeaderResult{BaseOffset: leo + 1, LastOffset: leo, Outcome: AppendOutcomeDurable}, nil
	}
	base := s.leoLocked() + 1
	for i, record := range req.Records {
		record.Index = base + uint64(i)
		record.Payload = cloneBytes(record.Payload)
		record.PublicationMetadata = cloneBytes(record.PublicationMetadata)
		record.SizeBytes = max(record.SizeBytes, len(record.Payload)+len(record.PublicationMetadata))
		s.records = append(s.records, record)
	}
	return AppendLeaderResult{BaseOffset: base, LastOffset: s.leoLocked(), Outcome: AppendOutcomeDurable}, nil
}

func (s *MemoryChannelStore) appendLeaderExactLocked(req AppendLeaderRequest) (AppendLeaderResult, error) {
	if err := validatePublicationRecords(req.Records); err != nil {
		return appendLeaderErrorResult(err), err
	}
	raise, err := fenceExactAppend(req, s.promise, s.promisePresent)
	if err != nil {
		return appendLeaderErrorResult(err), err
	}
	proposal, entries, err := buildProposalRecord(req.Proposal, req.ExpectedBaseOffset, req.Records)
	if err != nil {
		return appendLeaderErrorResult(err), err
	}
	leo := s.leoLocked()
	if req.ExpectedBaseOffset > leo {
		return AppendLeaderResult{
			Outcome: AppendOutcomeConflict, NeedFrom: leo + 1,
		}, ch.ErrLogConflict
	}
	if req.Proposal.BaseOffset > 0 {
		previous, ok := s.proposalsByLast[req.Proposal.BaseOffset]
		if !ok || previous.manifest.LeaderTerm != req.Proposal.PreviousTerm || previous.manifest.Digest != req.Proposal.PreviousDigest {
			return appendLeaderErrorResult(ch.ErrLogConflict), ch.ErrLogConflict
		}
	}
	byCommand, commandPresent := s.proposalsByCommand[req.Proposal.CommandID]
	byLast, lastPresent := s.proposalsByLast[req.Proposal.LastOffset]
	if commandPresent || lastPresent {
		if !commandPresent || !lastPresent || byCommand != proposal || byLast != proposal || leo < req.Proposal.LastOffset {
			return appendLeaderErrorResult(ch.ErrLogConflict), ch.ErrLogConflict
		}
		for _, entry := range entries {
			if persisted, ok := s.entriesByIndex[entry.Index]; !ok || persisted != entry {
				return appendLeaderErrorResult(ch.ErrLogConflict), ch.ErrLogConflict
			}
		}
		return AppendLeaderResult{BaseOffset: req.ExpectedBaseOffset + 1, LastOffset: req.Proposal.LastOffset, Outcome: AppendOutcomeAlreadyDurable}, nil
	}
	for _, entry := range entries {
		if _, exists := s.entriesByIndex[entry.Index]; exists {
			return appendLeaderErrorResult(ch.ErrLogConflict), ch.ErrLogConflict
		}
	}
	last := req.ExpectedBaseOffset + uint64(len(req.Records))
	if leo < req.ExpectedBaseOffset || (leo > req.ExpectedBaseOffset && leo < last) {
		return appendLeaderErrorResult(ch.ErrLogConflict), ch.ErrLogConflict
	}
	if leo >= last {
		return appendLeaderErrorResult(ch.ErrLogConflict), ch.ErrLogConflict
	}
	base := req.ExpectedBaseOffset + 1
	for i, record := range req.Records {
		seq := base + uint64(i)
		if record.Index != 0 && record.Index != seq {
			return appendLeaderErrorResult(ch.ErrLogConflict), ch.ErrLogConflict
		}
		record.Index = seq
		record.Payload = cloneBytes(record.Payload)
		record.PublicationMetadata = cloneBytes(record.PublicationMetadata)
		record.SizeBytes = max(record.SizeBytes, len(record.Payload)+len(record.PublicationMetadata))
		s.records = append(s.records, record)
	}
	if s.proposalsByCommand == nil {
		s.proposalsByCommand = make(map[[32]byte]proposalRecord)
	}
	if s.proposalsByLast == nil {
		s.proposalsByLast = make(map[uint64]proposalRecord)
	}
	if s.entriesByIndex == nil {
		s.entriesByIndex = make(map[uint64]ch.EntryIdentity)
	}
	s.proposalsByCommand[req.Proposal.CommandID] = proposal
	s.proposalsByLast[req.Proposal.LastOffset] = proposal
	for _, entry := range entries {
		s.entriesByIndex[entry.Index] = entry
	}
	if raise != nil {
		s.promise, s.promisePresent = *raise, true
	}
	return AppendLeaderResult{BaseOffset: base, LastOffset: last, Outcome: AppendOutcomeDurable}, nil
}

func appendLeaderErrorResult(err error) AppendLeaderResult {
	if errors.Is(err, ch.ErrLogConflict) {
		return AppendLeaderResult{Outcome: AppendOutcomeConflict}
	}
	return AppendLeaderResult{Outcome: AppendOutcomeDefinitelyNotWritten}
}

// ApplyFollower applies leader records, skipping any duplicate prefix already stored.
func (s *MemoryChannelStore) ApplyFollower(ctx context.Context, req ApplyFollowerRequest) (ApplyFollowerResult, error) {
	if err := ctx.Err(); err != nil {
		return ApplyFollowerResult{}, err
	}
	if err := validatePublicationRecords(req.Records); err != nil {
		return ApplyFollowerResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	leo := s.leoLocked()
	for _, record := range req.Records {
		if record.Index == 0 {
			return ApplyFollowerResult{}, ch.ErrInvalidConfig
		}
		if record.Index <= leo {
			existing, ok := s.recordBySeqLocked(record.Index)
			if !ok && record.Index <= s.retention.LocalRetentionThroughSeq {
				continue
			}
			if !ok || existing.ID != record.ID || string(existing.Payload) != string(record.Payload) || string(existing.PublicationMetadata) != string(record.PublicationMetadata) {
				return ApplyFollowerResult{}, ch.ErrStaleMeta
			}
			continue
		}
		if record.Index != leo+1 {
			return ApplyFollowerResult{}, ch.ErrStaleMeta
		}
		next := record
		next.Payload = cloneBytes(record.Payload)
		next.PublicationMetadata = cloneBytes(record.PublicationMetadata)
		next.SizeBytes = max(next.SizeBytes, len(next.Payload)+len(next.PublicationMetadata))
		s.records = append(s.records, next)
		leo++
	}
	checkpointHW := uint64(0)
	if len(req.Records) > 0 && req.LeaderHW > 0 {
		checkpointHW = minUint64(req.LeaderHW, leo)
		if checkpointHW > s.checkpoint.HW {
			s.checkpoint.HW = checkpointHW
		}
	}
	return ApplyFollowerResult{LEO: leo, CheckpointHW: checkpointHW}, nil
}

// ReadCommitted returns message rows up to MaxSeq.
func (s *MemoryChannelStore) ReadCommitted(ctx context.Context, req ReadCommittedRequest) (ReadCommittedResult, error) {
	if err := ctx.Err(); err != nil {
		return ReadCommittedResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.MessageID != 0 || req.ClientMsgNo != "" {
		if req.MessageID != 0 && req.ClientMsgNo != "" || req.Limit <= 0 || req.MaxBytes <= 0 {
			return ReadCommittedResult{}, ch.ErrInvalidConfig
		}
		out := ReadCommittedResult{}
		used := 0
		for _, record := range s.records {
			m := messageFromRecord(s.id, record)
			if m.MessageSeq < req.MinSeq || m.MessageSeq > req.MaxSeq {
				continue
			}
			if req.MessageID != 0 && m.MessageID != req.MessageID || req.ClientMsgNo != "" && m.ClientMsgNo != req.ClientMsgNo {
				continue
			}
			used += len(m.Payload) + len(m.PublicationMetadata)
			if len(out.Messages) >= req.Limit || used > req.MaxBytes {
				return ReadCommittedResult{}, ch.ErrInvalidConfig
			}
			out.Messages = append(out.Messages, m)
		}
		return out, nil
	}
	leo := s.leoLocked()
	from := req.FromSeq
	if from == 0 {
		from = 1
	}
	if req.MinSeq > 0 && from < req.MinSeq {
		from = req.MinSeq
	}
	limit := req.Limit
	if limit <= 0 {
		limit = len(s.records)
	}
	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = int(^uint(0) >> 1)
	}
	if req.Reverse {
		return s.readCommittedReverseLocked(req, limit, maxBytes), nil
	}
	maxSeq := req.MaxSeq
	if maxSeq == 0 || maxSeq > leo {
		maxSeq = leo
	}
	if req.MinSeq > 0 && maxSeq < req.MinSeq {
		return ReadCommittedResult{NextSeq: from}, nil
	}
	messages := make([]ch.Message, 0, limit)
	used := 0
	next := from
	for seq := from; seq <= maxSeq; seq++ {
		record, ok := s.recordBySeqLocked(seq)
		if !ok {
			next = seq + 1
			continue
		}
		if len(messages) >= limit || used+record.SizeBytes > maxBytes && len(messages) > 0 {
			break
		}
		used += record.SizeBytes
		messages = append(messages, messageFromRecord(s.id, record))
		next = seq + 1
	}
	return ReadCommittedResult{Messages: messages, NextSeq: next}, nil
}

func (s *MemoryChannelStore) readCommittedReverseLocked(req ReadCommittedRequest, limit int, maxBytes int) ReadCommittedResult {
	leo := s.leoLocked()
	from := req.FromSeq
	if from == 0 || from > leo {
		from = leo
	}
	if req.MaxSeq > 0 && from > req.MaxSeq {
		from = req.MaxSeq
	}
	minSeq := req.MinSeq
	if minSeq == 0 {
		minSeq = 1
	}
	if from < minSeq {
		return ReadCommittedResult{NextSeq: from}
	}
	messages := make([]ch.Message, 0, limit)
	used := 0
	next := from
	for seq := from; seq >= minSeq && seq <= leo; seq-- {
		record, ok := s.recordBySeqLocked(seq)
		if !ok {
			if seq == minSeq {
				if minSeq == 1 {
					next = 0
				} else {
					next = minSeq - 1
				}
				break
			}
			if seq == 1 {
				next = 0
				break
			}
			next = seq - 1
			continue
		}
		if len(messages) >= limit || used+record.SizeBytes > maxBytes && len(messages) > 0 {
			break
		}
		used += record.SizeBytes
		messages = append(messages, messageFromRecord(s.id, record))
		if seq == minSeq {
			if minSeq == 1 {
				next = 0
			} else {
				next = minSeq - 1
			}
			break
		}
		if seq == 1 {
			next = 0
			break
		}
		next = seq - 1
	}
	return ReadCommittedResult{Messages: messages, NextSeq: next}
}

// LookupMessageByID returns one durable in-memory message by message id.
func (s *MemoryChannelStore) LookupMessageByID(ctx context.Context, messageID uint64) (ch.Message, bool, error) {
	if err := ctx.Err(); err != nil {
		return ch.Message{}, false, err
	}
	if messageID == 0 {
		return ch.Message{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range s.records {
		if record.ID == messageID {
			return messageFromRecord(s.id, record), true, nil
		}
	}
	return ch.Message{}, false, nil
}

// CountOrdinaryMessages implements the same badge contract as durable storage.
func (s *MemoryChannelStore) CountOrdinaryMessages(ctx context.Context, after, through uint64) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var count uint64
	for _, record := range s.records {
		if record.Index > after && record.Index <= through && !record.SyncOnce {
			count++
		}
	}
	return count, nil
}

// GetLastSenderMessageSeq returns the latest sender sequence through an
// explicit committed boundary.
func (s *MemoryChannelStore) GetLastSenderMessageSeq(ctx context.Context, fromUID string, throughSeq uint64) (uint64, bool, error) {
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	if fromUID == "" || throughSeq == 0 {
		return 0, false, ch.ErrInvalidConfig
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.records) - 1; i >= 0; i-- {
		record := s.records[i]
		if record.Index > throughSeq {
			continue
		}
		if record.FromUID == fromUID && !record.SyncOnce {
			return record.Index, true, nil
		}
	}
	return 0, false, nil
}

// ReadLog returns raw records for replication.
func (s *MemoryChannelStore) ReadLog(ctx context.Context, req ReadLogRequest) (ReadLogResult, error) {
	if err := ctx.Err(); err != nil {
		return ReadLogResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	leo := s.leoLocked()
	from := req.FromOffset
	if from == 0 {
		from = 1
	}
	max := req.MaxOffset
	if max == 0 || max > leo {
		max = leo
	}
	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = int(^uint(0) >> 1)
	}
	out := make([]ch.Record, 0)
	used := 0
	for seq := from; seq <= max; seq++ {
		record, ok := s.recordBySeqLocked(seq)
		if !ok {
			continue
		}
		if used+record.SizeBytes > maxBytes && len(out) > 0 {
			break
		}
		used += record.SizeBytes
		out = append(out, cloneRecord(record))
	}
	return ReadLogResult{Records: out}, nil
}

// LoadRetentionState returns the in-memory local retention progress.
func (s *MemoryChannelStore) LoadRetentionState(ctx context.Context) (RetentionState, error) {
	if err := ctx.Err(); err != nil {
		return RetentionState{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retention, nil
}

// ScanExpiredMessagePrefix scans the continuous in-memory message prefix whose timestamps are at or before cutoff.
func (s *MemoryChannelStore) ScanExpiredMessagePrefix(ctx context.Context, fromSeq uint64, cutoff time.Time, limit int) (ExpiredPrefixScanResult, error) {
	if err := ctx.Err(); err != nil {
		return ExpiredPrefixScanResult{}, err
	}
	if fromSeq == 0 {
		fromSeq = 1
	}
	result := ExpiredPrefixScanResult{FromSeq: fromSeq}
	if limit <= 0 {
		return result, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	expectedSeq := fromSeq
	for result.Count < limit {
		record, ok := s.recordBySeqLocked(expectedSeq)
		if !ok {
			break
		}
		if record.ServerTimestampMS <= 0 || time.UnixMilli(record.ServerTimestampMS).After(cutoff) {
			break
		}
		result.ThroughSeq = expectedSeq
		result.Count++
		expectedSeq++
	}
	return result, nil
}

// AdoptRetentionBoundary records a monotonic local retention boundary.
func (s *MemoryChannelStore) AdoptRetentionBoundary(ctx context.Context, throughSeq uint64, cursorName string) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if throughSeq == 0 {
		return 0, ch.ErrInvalidConfig
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	leo := s.leoLocked()
	if throughSeq > s.retention.LocalRetentionThroughSeq {
		s.retention.LocalRetentionThroughSeq = throughSeq
	}
	s.retention.RetainedMaxSeq = maxUint64(s.retention.RetainedMaxSeq, maxUint64(leo, throughSeq))
	return s.retention.RetainedMaxSeq, nil
}

// TrimMessagesThrough removes a bounded in-memory prefix through an adopted boundary.
func (s *MemoryChannelStore) TrimMessagesThrough(ctx context.Context, throughSeq uint64, opts RetentionTrimOptions) (RetentionTrimResult, error) {
	if err := ctx.Err(); err != nil {
		return RetentionTrimResult{}, err
	}
	if throughSeq == 0 {
		return RetentionTrimResult{}, ch.ErrInvalidConfig
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if throughSeq > s.retention.LocalRetentionThroughSeq {
		return RetentionTrimResult{}, ch.ErrInvalidConfig
	}
	leo := s.leoLocked()
	s.retention.RetainedMaxSeq = maxUint64(s.retention.RetainedMaxSeq, leo)
	result := RetentionTrimResult{}
	deleteCount := 0
	used := 0
	for deleteCount < len(s.records) {
		record := s.records[deleteCount]
		if record.Index > throughSeq {
			break
		}
		if opts.MaxMessages > 0 && result.Deleted >= opts.MaxMessages {
			result.More = true
			break
		}
		if opts.MaxBytes > 0 && result.Deleted > 0 && used+record.SizeBytes > opts.MaxBytes {
			result.More = true
			break
		}
		used += record.SizeBytes
		result.DeletedThroughSeq = record.Index
		result.Deleted++
		deleteCount++
	}
	if deleteCount < len(s.records) && s.records[deleteCount].Index <= throughSeq {
		result.More = true
	}
	if deleteCount > 0 {
		s.records = append([]ch.Record(nil), s.records[deleteCount:]...)
		if result.DeletedThroughSeq > s.retention.PhysicalRetentionThroughSeq {
			s.retention.PhysicalRetentionThroughSeq = result.DeletedThroughSeq
		}
	}
	return result, nil
}

// StoreCheckpoint stores the committed frontier for future loads, ignoring regressive HW.
func (s *MemoryChannelStore) StoreCheckpoint(ctx context.Context, checkpoint ch.Checkpoint) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if checkpoint.HW > s.checkpoint.HW {
		s.checkpoint = checkpoint
	}
	return nil
}

// Close releases the reactor's in-memory store handle while keeping channel data reloadable.
func (s *MemoryChannelStore) Close() error {
	return nil
}

func messageFromRecord(id ch.ChannelID, record ch.Record) ch.Message {
	return ch.Message{
		MessageID:           record.ID,
		MessageSeq:          record.Index,
		ChannelID:           id.ID,
		ChannelType:         id.Type,
		Setting:             record.Setting,
		FromUID:             record.FromUID,
		ClientMsgNo:         record.ClientMsgNo,
		Payload:             cloneBytes(record.Payload),
		PublicationMetadata: cloneBytes(record.PublicationMetadata),
		ServerTimestampMS:   record.ServerTimestampMS,
		SyncOnce:            record.SyncOnce,
		RedDot:              record.RedDot,
		Expire:              record.Expire,
	}
}

func cloneRecord(record ch.Record) ch.Record {
	record.Payload = cloneBytes(record.Payload)
	record.PublicationMetadata = cloneBytes(record.PublicationMetadata)
	return record
}

func cloneBytes(in []byte) []byte {
	if len(in) == 0 {
		return nil
	}
	out := make([]byte, len(in))
	copy(out, in)
	return out
}

func (s *MemoryChannelStore) leoLocked() uint64 {
	if len(s.records) == 0 {
		return s.retention.RetainedMaxSeq
	}
	return maxUint64(s.records[len(s.records)-1].Index, s.retention.RetainedMaxSeq)
}

func (s *MemoryChannelStore) recordBySeqLocked(seq uint64) (ch.Record, bool) {
	if len(s.records) == 0 {
		return ch.Record{}, false
	}
	first := s.records[0].Index
	if seq < first {
		return ch.Record{}, false
	}
	index := seq - first
	if index >= uint64(len(s.records)) {
		return ch.Record{}, false
	}
	record := s.records[index]
	if record.Index != seq {
		return ch.Record{}, false
	}
	return record, true
}

func minUint64(left, right uint64) uint64 {
	if left < right {
		return left
	}
	return right
}

func maxUint64(left, right uint64) uint64 {
	if left > right {
		return left
	}
	return right
}
