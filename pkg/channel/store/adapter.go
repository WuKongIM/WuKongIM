package store

import (
	"context"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

// AppendOutcome is the closed storage proof returned by every leader append.
type AppendOutcome = quorumlog.AppendOutcome

const (
	AppendOutcomeDurable              = quorumlog.AppendOutcomeDurable
	AppendOutcomeAlreadyDurable       = quorumlog.AppendOutcomeAlreadyDurable
	AppendOutcomeDefinitelyNotWritten = quorumlog.AppendOutcomeDefinitelyNotWritten
	AppendOutcomeConflict             = quorumlog.AppendOutcomeConflict
	AppendOutcomeUnknown              = quorumlog.AppendOutcomeUnknown
)

// Factory opens per-channel stores for channel reactors.
type Factory interface {
	ChannelStore(key ch.ChannelKey, id ch.ChannelID) (ChannelStore, error)
}

// LeaderAppendBatcher optionally appends leader batches for multiple channels in one store call.
type LeaderAppendBatcher interface {
	AppendLeaderBatch(ctx context.Context, items []AppendLeaderBatchItem) []AppendLeaderBatchResult
}

// FollowerApplyBatcher optionally applies follower batches for multiple channels in one store call.
type FollowerApplyBatcher interface {
	ApplyFollowerBatch(ctx context.Context, items []ApplyFollowerBatchItem) []ApplyFollowerBatchResult
}

// CheckpointBatcher optionally persists durable HW updates for multiple channels in one store call.
type CheckpointBatcher interface {
	StoreCheckpointBatch(ctx context.Context, items []StoreCheckpointBatchItem) []StoreCheckpointBatchResult
}

// ChannelCatalogLister pages the local message-store channel catalog.
type ChannelCatalogLister interface {
	ListChannelsPage(ctx context.Context, after ch.ChannelKey, limit int) ([]ChannelCatalogEntry, ch.ChannelKey, bool, error)
}

// ExpiredPrefixScanResult summarizes one continuous local message prefix whose timestamps are at or before cutoff.
type ExpiredPrefixScanResult struct {
	// FromSeq is the starting message sequence inspected.
	FromSeq uint64
	// ThroughSeq is the highest contiguous expired message sequence found, or zero if none expired.
	ThroughSeq uint64
	// Count is the number of contiguous expired messages found up to the requested limit.
	Count int
}

// ExpiredMessagePrefixScanner scans the continuous local message prefix whose timestamps have expired.
type ExpiredMessagePrefixScanner interface {
	ScanExpiredMessagePrefix(ctx context.Context, fromSeq uint64, cutoff time.Time, limit int) (ExpiredPrefixScanResult, error)
}

// ChannelStore is the narrow persistence contract used by the channel runtime.
type ChannelStore interface {
	Load(ctx context.Context) (InitialState, error)
	AppendLeader(ctx context.Context, req AppendLeaderRequest) (AppendLeaderResult, error)
	ApplyFollower(ctx context.Context, req ApplyFollowerRequest) (ApplyFollowerResult, error)
	ReadCommitted(ctx context.Context, req ReadCommittedRequest) (ReadCommittedResult, error)
	ReadLog(ctx context.Context, req ReadLogRequest) (ReadLogResult, error)
	LoadRetentionState(ctx context.Context) (RetentionState, error)
	AdoptRetentionBoundary(ctx context.Context, throughSeq uint64, cursorName string) (uint64, error)
	TrimMessagesThrough(ctx context.Context, throughSeq uint64, opts RetentionTrimOptions) (RetentionTrimResult, error)
	// StoreCheckpoint durably records checkpoint HW and must ignore regressive HW updates.
	StoreCheckpoint(ctx context.Context, checkpoint ch.Checkpoint) error
	// Close releases resources owned by this store handle without deleting durable channel state.
	Close() error
}

// PersistedFrontierLoader reads only the durable log end for disk-only previews.
// It does not load a committed checkpoint or prove quorum visibility. Stores
// without this capability retain the full Load fallback.
type PersistedFrontierLoader interface {
	LoadPersistedFrontier(ctx context.Context) (uint64, error)
}

// PersistedHeadRequest carries pure storage bounds for one disk-only head preview.
type PersistedHeadRequest struct {
	// ID is the durable channel identity whose default storage key is queried.
	ID ch.ChannelID
	// SenderUID optionally queries the sender's latest sequence through LEO.
	// Empty skips sender sequence lookup.
	SenderUID string
	// MinRetentionSeq is the authority-known retention floor combined with local retention.
	MinRetentionSeq uint64
	// CountAfterSeq is the caller's lower sequence floor for counting ordinary records.
	CountAfterSeq uint64
	// KeepOrdinaryCount optionally computes the sequence boundary leaving at most
	// *KeepOrdinaryCount ordinary records above the floor through LEO.
	KeepOrdinaryCount *uint64
	// MaxMessageBytes bounds reverse-scan fallback bytes when the tail is non-ordinary.
	MaxMessageBytes int
}

// PersistedHeadResult returns the exact storage facts for one persisted head preview.
type PersistedHeadResult struct {
	LEO                 uint64
	RetentionThroughSeq uint64
	LastSenderSeq       uint64
	OrdinaryCount       uint64
	UnreadBoundary      uint64
	BoundaryComputed    bool
	Message             ch.Message
	Found               bool
}

// PersistedHeadReader is an optional Factory port for non-activating persisted
// head previews that borrow warm or active channel metadata without allocating
// a mutable ChannelStore lease. Implementations return (zero, false, nil) when
// the caller must fall back to ChannelStore.
type PersistedHeadReader interface {
	ReadPersistedHead(ctx context.Context, req PersistedHeadRequest) (PersistedHeadResult, bool, error)
}

// PersistedHeadBatchReader is an optional Factory port that resolves a batch of
// warm/active persisted head previews under one shared storage snapshot and
// reusable iterator. Callers fall back to ChannelStore for items where
// hits[i] is false and itemErrs[i] is nil.
type PersistedHeadBatchReader interface {
	ReadPersistedHeads(ctx context.Context, reqs []PersistedHeadRequest, out []PersistedHeadResult, hits []bool, itemErrs []error) error
}

// PersistedMessageBatchRequest describes one persisted range scan inside
// PersistedMessageBatchReader.
type PersistedMessageBatchRequest struct {
	ID              ch.ChannelID
	MinRetentionSeq uint64
	Request         ReadCommittedRequest
}

// PersistedMessageBatchReader is an optional Factory port that executes a batch
// of warm/active persisted message range scans under one shared storage snapshot
// and reusable iterator. Callers fall back to ChannelStore for items where
// hits[i] is false and itemErrs[i] is nil.
type PersistedMessageBatchReader interface {
	ReadPersistedMessages(ctx context.Context, reqs []PersistedMessageBatchRequest, maxBatchBytes int, out []ReadCommittedResult, hits []bool, itemErrs []error) (budgetExceeded bool, err error)
}

// ExactStateLoader reads the exact proposal identity at the durable local
// frontier. Implementations must take one consistent append/checkpoint view.
type ExactStateLoader interface {
	LoadExactState(ctx context.Context) (ExactState, error)
}

// ExactRecoveryStateLoader reads one exact frontier plus a bounded,
// position-aligned set of entry identities from the same consistent view.
type ExactRecoveryStateLoader interface {
	LoadExactRecoveryState(ctx context.Context, indexes []uint64) (ExactRecoveryState, error)
}

// RecoverySuffixReplacer atomically replaces an uncommitted divergent suffix.
// The capability is recovery-only and is intentionally not part of ordinary
// append or follower-apply admission.
type RecoverySuffixReplacer interface {
	ReplaceRecoverySuffix(ctx context.Context, req ReplaceRecoverySuffixRequest) (ReplaceRecoverySuffixResult, error)
}

// ExactRecoveryPageReader reads one exact frontier and the largest bounded
// complete-proposal prefix within the requested range from one consistent view.
type ExactRecoveryPageReader interface {
	ReadExactRecoveryPage(ctx context.Context, req ExactRecoveryPageRequest) (ExactRecoveryPage, error)
}

// ExactProposalLookup reads one immutable proposal by its retry-stable command
// identity. It is used only for recovery and exact retry reconciliation.
type ExactProposalLookup interface {
	LoadExactProposal(ctx context.Context, req ExactProposalRequest) (ExactProposal, bool, error)
}

// ExactState is the local durability state required to recover a quorum-log
// sequencer. Manifest and TailIdentity are zero only for an empty log.
type ExactState struct {
	InitialState
	Manifest     ProposalManifest
	TailIdentity ch.EntryIdentity
}

// ExactEntryProbe is one position-aligned recovery identity lookup.
type ExactEntryProbe struct {
	Index    uint64
	Present  bool
	Identity ch.EntryIdentity
}

// ExactRecoveryState is one append/checkpoint-consistent recovery view.
type ExactRecoveryState struct {
	ExactState
	Entries []ExactEntryProbe
}

// RecoveryProposal is one complete exact proposal in a replacement suffix.
type RecoveryProposal struct {
	Manifest ProposalManifest
	Records  []ch.Record
}

// ReplaceRecoverySuffixRequest binds one replacement to the exact inspected
// frontier and a proposal-boundary prefix that must remain unchanged.
type ReplaceRecoverySuffixRequest struct {
	Expected    ExactState
	KeepThrough uint64
	Proposals   []RecoveryProposal
	Committed   uint64
}

// ReplaceRecoverySuffixResult reports the durable frontier after replacement.
type ReplaceRecoverySuffixResult struct {
	LastOffset uint64
	Outcome    AppendOutcome
}

// ExactRecoveryPageRequest bounds one inclusive recovery range.
type ExactRecoveryPageRequest struct {
	From     uint64
	Through  uint64
	MaxBytes int
}

// ExactRecoveryPage is one append/checkpoint-consistent donor page.
type ExactRecoveryPage struct {
	ExactState
	Records []ch.Record
	Entries []ExactEntryProbe
}

// ExactProposal is the complete semantic content sealed by one durable
// proposal manifest.
type ExactProposal struct {
	Manifest ProposalManifest
	Records  []ch.Record
}

// ExactProposalRequest bounds one command-index reconciliation read before
// any record-sized allocation.
type ExactProposalRequest struct {
	CommandID  ch.CommandID
	MaxRecords int
	MaxBytes   int
}

// MessageLookup is an optional point lookup surface for rare timeout recovery paths.
type MessageLookup interface {
	// LookupMessageByID returns a durable row without applying any committed-HW check.
	LookupMessageByID(ctx context.Context, messageID uint64) (ch.Message, bool, error)
}

// IdempotencyLookup is an optional committed-message lookup by sender/client key.
type IdempotencyLookup interface {
	// LookupIdempotency returns the durable row and raw payload hash for one sender/client key.
	LookupIdempotency(ctx context.Context, fromUID string, clientMsgNo string) (IdempotencyHit, bool, error)
}

// WillIdempotencyLookup selects the server Will domain independently of client
// numbers. Like IdempotencyLookup, a hit still requires current committed proof.
type WillIdempotencyLookup interface {
	LookupWillIdempotency(ctx context.Context, fromUID, serverKey string) (IdempotencyHit, bool, error)
}

// WillReceiptLookup pins one local receipt with its stored committed boundary
// and original/trim evidence. Current Channel authority is the caller's duty;
// absence is not proof of nonpublication after an uncertain append.
type WillReceiptLookup interface {
	LookupWillReceipt(ctx context.Context, fromUID, serverKey string) (ch.WillReceipt, bool, error)
}

// OrdinaryMessageCounter counts non-SyncOnce positions in (after, through].
// Callers supply committed and retention-aware bounds from the current authority.
type OrdinaryMessageCounter interface {
	CountOrdinaryMessages(context.Context, uint64, uint64) (uint64, error)
}

// SenderSequenceLookup finds the latest sequence sent by one user through an
// explicit committed boundary.
type SenderSequenceLookup interface {
	GetLastSenderMessageSeq(ctx context.Context, fromUID string, throughSeq uint64) (uint64, bool, error)
}

// IdempotencyHit is the durable message selected by an idempotency key.
type IdempotencyHit struct {
	// Message is the durable committed row selected by the sender/client key.
	Message ch.Message
	// PayloadHash is the FNV-64a hash persisted with the idempotency index.
	PayloadHash uint64
}

// InitialState is the durable state loaded before a channel becomes ready.
type InitialState struct {
	LEO          uint64
	HW           uint64
	CheckpointHW uint64
}

// RetentionState records local retention progress for one channel store.
type RetentionState struct {
	// LocalRetentionThroughSeq is the adopted logical retention boundary.
	LocalRetentionThroughSeq uint64
	// PhysicalRetentionThroughSeq is the highest physically deleted sequence.
	PhysicalRetentionThroughSeq uint64
	// RetainedMaxSeq preserves LEO when all rows at the tail are trimmed.
	RetainedMaxSeq uint64
}

// ChannelCatalogEntry describes one locally known channel in the message store.
type ChannelCatalogEntry struct {
	// Key is the stable channel partition key.
	Key ch.ChannelKey
	// ID is the user-facing channel identity.
	ID ch.ChannelID
}

// RetentionTrimOptions bounds one physical retention trim.
type RetentionTrimOptions struct {
	// MaxMessages caps deleted messages when positive.
	MaxMessages int
	// MaxBytes caps deleted payload bytes when positive.
	MaxBytes int
}

// RetentionTrimResult describes one bounded physical retention trim.
type RetentionTrimResult struct {
	// DeletedThroughSeq is the highest sequence deleted by this trim.
	DeletedThroughSeq uint64
	// Deleted is the number of message rows deleted.
	Deleted int
	// More reports whether another trim may still find rows below the boundary.
	More bool
}

// AppendClass separates leader-critical, quorum-follower, and post-quorum
// writes without changing any path's synchronous durability contract.
type AppendClass uint8

const (
	// AppendClassLeaderQuorum is the default for leader-local durability.
	AppendClassLeaderQuorum AppendClass = iota
	// AppendClassFollowerQuorum is a synchronous follower vote. It yields
	// commit selection to leader-local durability because another follower is
	// independently eligible for the same quorum.
	AppendClassFollowerQuorum
	// AppendClassTrailing identifies post-quorum replica convergence.
	AppendClassTrailing
)

// Valid reports whether the append class belongs to the closed store contract.
func (c AppendClass) Valid() bool {
	return c == AppendClassLeaderQuorum || c == AppendClassFollowerQuorum || c == AppendClassTrailing
}

// AppendLeaderRequest persists a leader-owned continuous record batch.
type AppendLeaderRequest struct {
	// CommitObservation is local-only sampled ownership, never durable metadata.
	CommitObservation rpctrace.CommitObservation `json:"-"`
	Records           []ch.Record
	// Class controls commit admission priority, never durability or validation.
	Class AppendClass
	// Committed is the monotonic committed frontier persisted atomically with
	// an exact append. It must not exceed Proposal.LastOffset.
	Committed uint64
	// ServerAllocatedMessageIDs proves globally unique allocator-issued IDs for
	// storage's fresh exact-append validation path.
	ServerAllocatedMessageIDs bool
	// ExactBaseOffset requires Records to begin at ExpectedBaseOffset+1 and
	// permits an exact idempotent replay of an already durable range.
	ExactBaseOffset bool
	// ExpectedBaseOffset is the durable frontier preceding an exact append.
	ExpectedBaseOffset uint64
	// Proposal is the immutable durable identity required by exact appends.
	Proposal ProposalManifest
	// WriterAuthority, when set on an exact append, is the authority of the
	// leader issuing it. It is fenced against the replica's durable promise and
	// raises the promise atomically with a new write. Nil fences the append by
	// Proposal's own authority and never creates or raises a promise.
	WriterAuthority *AuthorityFence
}

// AppendLeaderBatchItem is one channel-scoped leader append inside a store-level batch.
type AppendLeaderBatchItem struct {
	ChannelKey ch.ChannelKey
	ChannelID  ch.ChannelID
	Request    AppendLeaderRequest
}

// AppendLeaderResult returns the durable offset range for a leader append.
type AppendLeaderResult struct {
	BaseOffset uint64
	LastOffset uint64
	// NeedFrom is the exact next offset when this replica has a gap.
	NeedFrom uint64
	// Outcome proves whether this request committed, already existed, was
	// rejected before commit, conflicted, or lost certainty after admission.
	Outcome AppendOutcome
}

// AppendLeaderBatchResult returns the result for one AppendLeaderBatchItem.
type AppendLeaderBatchResult struct {
	BaseOffset uint64
	LastOffset uint64
	// NeedFrom is the exact next offset when this replica has a gap.
	NeedFrom uint64
	Outcome  AppendOutcome
	Err      error
}

// ApplyFollowerRequest persists records received from the leader.
type ApplyFollowerRequest struct {
	Records  []ch.Record
	LeaderHW uint64
}

// ApplyFollowerBatchItem is one channel-scoped follower apply inside a store-level batch.
type ApplyFollowerBatchItem struct {
	ChannelKey ch.ChannelKey
	ChannelID  ch.ChannelID
	Request    ApplyFollowerRequest
}

// ApplyFollowerResult returns the follower's durable log frontier and the checkpoint frontier covered by this apply.
type ApplyFollowerResult struct {
	LEO          uint64
	CheckpointHW uint64
}

// ApplyFollowerBatchResult returns the result for one ApplyFollowerBatchItem.
type ApplyFollowerBatchResult struct {
	LEO          uint64
	CheckpointHW uint64
	Err          error
}

// StoreCheckpointBatchItem is one channel-scoped durable HW update inside a store-level batch.
type StoreCheckpointBatchItem struct {
	ChannelKey ch.ChannelKey
	ChannelID  ch.ChannelID
	Checkpoint ch.Checkpoint
}

// StoreCheckpointBatchResult returns the result for one StoreCheckpointBatchItem.
type StoreCheckpointBatchResult struct {
	Err error
}

// ReadCommittedRequest reads client-visible messages up to MaxSeq.
type ReadCommittedRequest struct {
	// MessageID and ClientMsgNo select an indexed lookup instead of a range.
	// At most one may be set; committed and retention bounds still apply.
	MessageID   uint64
	ClientMsgNo string
	FromSeq     uint64
	MaxSeq      uint64
	// MinSeq is the lowest visible message sequence for logical compaction.
	MinSeq   uint64
	Limit    int
	MaxBytes int
	// Reverse reads messages at or before FromSeq in descending sequence order.
	Reverse bool
}

// ReadCommittedResult contains committed messages from storage. Messages and
// their payloads are owned by the caller and remain valid after the store
// handle is closed; callers may transfer that ownership without cloning.
type ReadCommittedResult struct {
	Messages []ch.Message
	NextSeq  uint64
}

// ReadLogRequest reads raw log records for replication.
type ReadLogRequest struct {
	FromOffset uint64
	MaxOffset  uint64
	MaxBytes   int
}

// ReadLogResult contains raw log records for follower catch-up.
type ReadLogResult struct {
	Records []ch.Record
}

// MQTTSourceActivationFactory attests that exact format-4 appends atomically
// protect their pending prefix and checkpoint commits materialize source state.
// Implementations without this capability must reject activation/recovery.
type MQTTSourceActivationFactory interface {
	SupportsMQTTSourceActivation() bool
}

// MQTTSourceReader verifies one committed activation/source/checkpoint view.
// Leader callers first persist captured reactor HW; replica callers require an
// existing checkpoint and must never advance it from requested coverage. This
// read supplies no independent current-leader or subscription authority.
type MQTTSourceReader interface {
	LoadCommittedMQTTSource(context.Context, uint64) (ch.MQTTSourceSnapshot, bool, error)
}

// MQTTReplayPreparer creates/reads bounded local shared content after the worker
// has persisted captured HW and verified source protection. It owns result bytes.
type MQTTReplayPreparer interface {
	PrepareMQTTReplay(context.Context, ch.MQTTReplayRange) (ch.MQTTReplayPage, error)
}

// MQTTReplayAnchorFactory attests atomic format-5 journal persistence, suffix
// cleanup, committed proof reads and portable backup preservation.
type MQTTReplayAnchorFactory interface{ SupportsMQTTReplayAnchors() bool }

// MQTTReplayRetirementFactory attests atomic format-6 decision journaling,
// committed anchor verification, suffix cleanup and backup preservation.
type MQTTReplayRetirementFactory interface{ SupportsMQTTReplayRetirements() bool }

// MQTTReplayRetirementReader verifies the committed decision and its original
// anchor in the replica's own journal. It does not delete shared content.
type MQTTReplayRetirementReader interface {
	LoadMQTTReplayRetirement(context.Context, uint64) (ch.MQTTReplayRetirementProof, bool, error)
}

// MQTTReplayLatestRetirementReader pins the source, native HW and latest covered
// decision. It supplies no caller-selected retirement floor and changes no state.
type MQTTReplayLatestRetirementReader interface {
	LoadLatestMQTTReplayRetirement(context.Context, string) (ch.MQTTReplayRetirementProof, bool, error)
}

// MQTTReplayRetirementSelector selects a whole accepted prefix within the
// captured consumer floor, with bounded reverse scans and verified continuations.
// It neither grants retirement authority nor mutates replica-local coverage.
type MQTTReplayRetirementSelector interface {
	SelectMQTTReplayRetirementAnchor(context.Context, ch.MQTTReplayRetirementScan) (ch.MQTTReplayRetirementSelection, error)
}

// MQTTReplayRetirer independently verifies its committed retirement, atomically
// materializes the cumulative baseline and removes at most limit primary rows
// with their meters. Retries may finish a newer already materialized decision.
type MQTTReplayRetirer interface {
	RetireMQTTReplay(context.Context, string, uint64, int) (ch.MQTTReplayRetirementResult, error)
}

// MQTTReplayAnchorReader reads an independently committed exact control proof;
// neither original-row retention nor a donor-supplied digest is its authority.
type MQTTReplayAnchorReader interface {
	LoadMQTTReplayAnchor(context.Context, uint64) (ch.MQTTReplayAnchorProof, bool, error)
}

// MQTTReplayAnchorStateReader returns source/latest/exact-command evidence from
// one snapshot at already persisted HW; it must not mutate committed progress.
// A zero command skips only the optional exact retry lookup.
type MQTTReplayAnchorStateReader interface {
	ReadMQTTReplayAnchors(context.Context, uint64, ch.CommandID) (ch.MQTTReplayAnchorState, error)
}

// MQTTReplayAnchorTransfer repairs shared content using an anchor committed on
// each replica independently. Export must reach that anchor's complete prefix;
// import obtains its expected digest from the receiver's own journal. Neither
// operation changes HW, source release, original history or learner readiness.
type MQTTReplayAnchorTransfer interface {
	ExportMQTTReplayAnchor(context.Context, uint64, ch.MQTTReplayRange) (ch.MQTTReplayPage, error)
	// The caller must keep the page immutable until import returns.
	ImportMQTTReplayAnchor(context.Context, uint64, ch.MQTTReplayPage) (ch.MQTTReplayPrefix, error)
}

// MQTTReplayConsumerReader returns typed original messages within a locally
// committed anchor, including verified native control classification. Pages may
// end before the anchor; routing, permissions and accounting remain above storage.
type MQTTReplayConsumerReader interface {
	ReadMQTTReplayAnchor(context.Context, uint64, ch.MQTTReplayRange) (ch.MQTTReplayConsumerPage, error)
}

// MQTTReplayRepairPlanner selects at most one next anchored interval from a
// pinned replica-local frontier. It never advances a checkpoint or infers cluster
// readiness. A scan cursor is revalidated against already covered content.
type MQTTReplayRepairPlanner interface {
	PlanMQTTReplayRepair(context.Context, ch.MQTTReplayRepairScan) (ch.MQTTReplayRepairPlan, error)
}

// MQTTReplayReadinessReader verifies local shared coverage at a captured native
// frontier in one pinned view. It cannot grant source release or consumer GC.
type MQTTReplayReadinessReader interface {
	ReadMQTTReplayReadiness(context.Context, uint64) (ch.MQTTReplayReadiness, error)
}

// MQTTSourceReleaser independently verifies its own committed anchor and shared
// content before advancing the original-source cleanup watermark. Success means
// at least that anchor's prefix is released; it never advances HW or reclaims
// shared replay. Implementations revalidate evidence on exact and older retries.
type MQTTSourceReleaser interface {
	ReleaseMQTTSourceAtAnchor(context.Context, string, uint64) error
}

// MQTTStoragePreparation is a capacity receipt, never a durable log vote.
type MQTTStoragePreparation struct {
	Nonce              uint64
	Prepared, Canceled bool
	NeedFrom           uint64
}

// MQTTStoragePreparer reserves or cancels one exact proposal before original
// dispatch. Nonce zero is valid only for allocating the local leader's nonce.
type MQTTStoragePreparer interface {
	PrepareMQTTStorage(context.Context, ch.ProposalManifest, []ch.Record, uint64, uint64, bool) (MQTTStoragePreparation, error)
}
