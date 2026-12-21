package channels

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/reactor"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	channelservice "github.com/WuKongIM/WuKongIM/pkg/channel/service"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	channeltransport "github.com/WuKongIM/WuKongIM/pkg/channel/transport"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	nodetransport "github.com/WuKongIM/WuKongIM/pkg/transport"
)

func noopCancel() {}

// withBoundedTimeout returns ctx unchanged when it already carries a deadline
// no later than now+timeout, avoiding redundant child timer allocations across
// nested read layers while preserving exact deadline and cancellation semantics.
func withBoundedTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok && !deadline.After(time.Now().Add(timeout)) {
			return ctx, noopCancel
		}
	}
	return context.WithTimeout(ctx, timeout)
}

const forwardAppendRecoveryTimeout = 100 * time.Millisecond

const channelMetaApplyLockCount = 256

const coldReadActivationWorkers = 16

const channelReadFanoutWorkers = 8

const channelTypeThread uint8 = 13

const (
	appendStageForwardAppend       = "forward_append"
	appendStageForwardAppendRPC    = "forward_append_rpc"
	appendStageForwardAppendRemote = "forward_append_remote"
)

type channelRuntime interface {
	ch.Cluster
	channeltransport.Server
}

// runtimeHWProbe reads current Leader HW without forcing one durable
// checkpoint write per quorum-committed append.
type runtimeHWProbe interface {
	RuntimeProbe(context.Context, ch.RuntimeSelector) (ch.RuntimeProbeResult, error)
}

type runtimeMetaContextApplier interface {
	ApplyMetaContext(context.Context, ch.Meta) error
}

type runtimeAppendBatchWithKey interface {
	AppendBatchWithKey(context.Context, ch.ChannelKey, ch.AppendBatchRequest) (ch.AppendBatchResult, error)
}

type runtimeAppendBatchInto interface {
	AppendBatchInto(context.Context, ch.ChannelKey, ch.AppendBatchRequest, []ch.AppendBatchItemResult) (ch.AppendBatchResult, error)
}

// runtimeHWExpectation fences one local runtime HW observation to the
// authoritative metadata used to route the read.
type runtimeHWExpectation struct {
	ChannelID            ch.ChannelID
	ExpectedChannelEpoch uint64
	ExpectedLeaderEpoch  uint64
	ExpectedMinISR       int
}

// AppendStageObserver receives low-cardinality client append stage latencies.
type AppendStageObserver interface {
	ObserveChannelAppendStage(stage string, result string, d time.Duration)
}

// ConversationHydrationObserver receives bounded directory hydration costs.
type ConversationHydrationObserver interface {
	ObserveConversationHydrationBatch(result string, items, remoteCalls, localReads int, duration time.Duration)
}

// ForwardClient forwards client append calls to the authoritative channel leader.
type ForwardClient interface {
	// ForwardAppend forwards one append request to node.
	ForwardAppend(context.Context, ch.NodeID, ch.AppendRequest) (ch.AppendResult, error)
	// ForwardAppendBatch forwards one append batch request to node.
	ForwardAppendBatch(context.Context, ch.NodeID, ch.AppendBatchRequest) (ch.AppendBatchResult, error)
	// ForwardLastVisible forwards one last-visible message read to node.
	ForwardLastVisible(context.Context, ch.NodeID, LastVisibleRequest) (LastVisibleResponse, error)
	// ForwardConversationHeads forwards one aligned conversation-head batch to
	// node. A successful response transfers ownership of message payloads to the caller.
	ForwardConversationHeads(context.Context, ch.NodeID, ConversationHeadsRequest) (ConversationHeadsResponse, error)
	// ForwardCommittedReads forwards one aligned committed-message batch to node.
	// Successful pages transfer their message slice and payload ownership to the caller.
	ForwardCommittedReads(context.Context, ch.NodeID, CommittedReadsRequest) (CommittedReadsResponse, error)
}

// LastVisibleRequest reads the newest committed channel message above a visibility floor.
type LastVisibleRequest struct {
	// ChannelID identifies the channel-owned message log.
	ChannelID ch.ChannelID
	// VisibleAfterSeq hides messages at or below this sequence.
	VisibleAfterSeq uint64
	// ExpectedLeader is the channel leader resolved by the origin node.
	ExpectedLeader ch.NodeID
	// ExpectedChannelEpoch is the channel epoch resolved by the origin node.
	ExpectedChannelEpoch uint64
	// ExpectedLeaderEpoch is the leader epoch resolved by the origin node.
	ExpectedLeaderEpoch uint64
	// HeadUID requests the complete conversation-head tuple for this user.
	// Empty preserves the narrow last-visible read.
	HeadUID string
	// ExpectedMinISR lets a leader whose metadata follower is briefly behind
	// distinguish single-replica committed LEO from a quorum checkpoint.
	ExpectedMinISR int
}

// LastVisibleResponse contains a routed last-visible message read result.
type LastVisibleResponse struct {
	// Message is set when Found is true.
	Message ch.Message
	// Found reports whether a visible message exists.
	Found bool
	// ReadThroughSeq is the channel commit boundary used for badge math.
	ReadThroughSeq uint64
	// RetentionThroughSeq is the effective logical compaction floor.
	RetentionThroughSeq uint64
	// CurrentUserLastSendSeq is the latest sender-index sequence at or below
	// ReadThroughSeq.
	CurrentUserLastSendSeq uint64
}

// ConversationBadgeQuery supplies the UID-owned read floor for a Channel read.
// KeepUnread optionally requests the read boundary that leaves at most that many
// ordinary messages. The leader adds retention and the latest own-send floor.
type ConversationBadgeQuery struct {
	AfterSeq   uint64
	KeepUnread *uint64
}

// ConversationHead is the bounded leader-owned state needed to construct one
// membership-backed conversation.
type ConversationHead struct {
	// NonBusinessUnread counts SyncOnce positions above the effective badge floor.
	NonBusinessUnread uint64
	// UnreadBoundary is computed only when the query supplies KeepUnread.
	UnreadBoundary   uint64
	BoundaryComputed bool
	// ReadThroughSeq bounds the tuple: committed HW for committed reads, disk LEO for persisted previews.
	ReadThroughSeq uint64
	// RetentionThroughSeq is the logical message compaction floor.
	RetentionThroughSeq uint64
	// CurrentUserLastSendSeq is the latest sender-index entry at or below ReadThroughSeq.
	CurrentUserLastSendSeq uint64
	// Message is the newest membership-visible message when Found is true.
	Message ch.Message
	// Found reports whether Message is present above all visibility floors.
	Found bool
}

// ConversationHeadRequest carries the origin node's route fence for one
// channel in a same-leader conversation-head batch.
type ConversationHeadRequest struct {
	// Badge carries the original UID-owned boundary without changing route fences.
	Badge ConversationBadgeQuery
	// ChannelID identifies the channel-owned message log.
	ChannelID ch.ChannelID
	// RetentionThroughSeq is the origin's slot-authoritative compaction floor.
	RetentionThroughSeq uint64
	// ExpectedLeader fences the request to the resolved Channel Leader.
	ExpectedLeader ch.NodeID
	// ExpectedChannelEpoch rejects a stale channel generation.
	ExpectedChannelEpoch uint64
	// ExpectedLeaderEpoch rejects a stale Channel Leader term.
	ExpectedLeaderEpoch uint64
	// ExpectedMinISR preserves quorum commit semantics during metadata lag.
	ExpectedMinISR int
	// localMeta is the authoritative metadata resolved on the serving Leader.
	// It borrows this call's immutable metadata result and is excluded from RPC.
	localMeta *ch.Meta
}

// ConversationHeadsRequest reads one user's head tuple for channels that the
// origin grouped onto the same leader.
type ConversationHeadsRequest struct {
	// Persisted selects the distinct disk-only RPC kind; it never authorizes committed reads.
	Persisted bool
	// UID selects the sender-index sequence used for every aligned item.
	UID string
	// Items contains channel reads already grouped to one exact leader.
	Items []ConversationHeadRequest
}

// ConversationHeadResult is aligned with one requested channel. Routing and
// channel lifecycle failures stay item-scoped.
type ConversationHeadResult struct {
	// Head contains the bounded leader-owned conversation state on success.
	Head ConversationHead
	// Err is item-scoped so transient failures do not discard sibling results.
	Err error
}

// ConversationHeadsResponse preserves request item ordering.
type ConversationHeadsResponse struct {
	// Items is positionally aligned with ConversationHeadsRequest.Items. Message
	// payloads are response-owned immutable bytes transferred to the caller.
	Items []ConversationHeadResult
}

// CommittedRead describes one client-visible committed-message read.
type CommittedRead struct {
	// ChannelID identifies the channel-owned message log.
	ChannelID ch.ChannelID
	// Request contains the bounded committed range and direction.
	Request channelstore.ReadCommittedRequest
}

// CommittedReadRequest carries one read and the origin node's route fence.
type CommittedReadRequest struct {
	CommittedRead
	// RetentionThroughSeq is the origin's slot-authoritative compaction floor.
	RetentionThroughSeq uint64
	// ExpectedLeader fences the request to the resolved Channel Leader.
	ExpectedLeader ch.NodeID
	// ExpectedChannelEpoch rejects a stale channel generation.
	ExpectedChannelEpoch uint64
	// ExpectedLeaderEpoch rejects a stale Channel Leader term.
	ExpectedLeaderEpoch uint64
	// ExpectedMinISR preserves quorum commit semantics during metadata lag.
	ExpectedMinISR int
	// localMeta borrows this call's serving-Leader metadata, never RPC input.
	localMeta *ch.Meta
}

// CommittedReadsRequest contains reads already grouped onto one exact leader.
type CommittedReadsRequest struct {
	// Persisted selects disk LEO through a distinct RPC kind; false keeps committed history.
	Persisted bool
	// Items contains reads already grouped to one exact Channel Leader.
	Items []CommittedReadRequest
}

// CommittedReadResult is aligned with one requested channel.
type CommittedReadResult struct {
	// ContentTruncated preserves continuation when a replacement grows past the origin page budget.
	ContentTruncated bool
	// Read contains the committed message page on success.
	Read channelstore.ReadCommittedResult
	// Err is item-scoped so one channel failure does not discard siblings.
	Err error
}

// CommittedReadsResponse preserves request item ordering.
type CommittedReadsResponse struct {
	// Items is positionally aligned with CommittedReadsRequest.Items.
	Items []CommittedReadResult
}

// Config wires a Channel service wrapper.
type Config struct {
	// Runtime optionally supplies an already constructed Channel runtime.
	Runtime any
	// LocalNode is this node's Channel node ID when constructing Runtime.
	LocalNode ch.NodeID
	// ReactorCount is the number of Channel reactor partitions.
	ReactorCount int
	// StoreAppendWorkers caps blocking leader append store workers. Zero keeps the Channel runtime default.
	StoreAppendWorkers int
	// StoreAppendBatchMaxWait overrides store-append worker cross-channel coalescing wait. Zero keeps the Channel worker default.
	StoreAppendBatchMaxWait time.Duration
	// StoreApplyWorkers caps blocking follower apply store workers. Zero keeps the Channel runtime default.
	StoreApplyWorkers int
	// RPCWorkers caps blocking Channel replication RPC workers. Zero keeps the Channel runtime default.
	RPCWorkers int
	// RPCBatchMaxItems caps same-target Channel Pull or PullHint items in one
	// blocking transport call. Zero keeps the Channel runtime default.
	RPCBatchMaxItems int
	// MailboxSize bounds each Channel reactor mailbox.
	MailboxSize int
	// MaxChannels bounds loaded Channel runtimes on this node. Zero keeps unlimited behavior.
	MaxChannels int
	// AppendBatchMaxRecords is the queued Channel record count that triggers a store append flush.
	AppendBatchMaxRecords int
	// AppendBatchMaxWait is the maximum age of the oldest queued Channel append before flushing.
	AppendBatchMaxWait time.Duration
	// AppendBatchAdaptiveFlush enables a shorter cold-channel flush delay before the normal append batch window.
	AppendBatchAdaptiveFlush bool
	// AppendBatchColdMaxWait is the cold-channel flush delay used when AppendBatchAdaptiveFlush is enabled.
	AppendBatchColdMaxWait time.Duration
	// FollowerRecoveryProbeInterval is the base delay for parked follower recovery probes. Zero uses the runtime default.
	FollowerRecoveryProbeInterval time.Duration
	// FollowerRecoveryProbeJitter spreads parked follower recovery probes across this bounded window.
	FollowerRecoveryProbeJitter time.Duration
	// Observer receives lightweight Channel reactor and worker metrics.
	Observer reactor.Observer
	// Goroutines supervises bounded Channel service worker cohorts.
	Goroutines *goruntimeregistry.Registry
	// AppendAdmissionGuard can reject local leader appends before Channel reactor admission.
	AppendAdmissionGuard ch.AppendAdmissionGuard
	// Store opens Channel stores when constructing Runtime.
	Store channelstore.Factory
	// Transport sends Channel replication RPCs when constructing Runtime.
	Transport channeltransport.Client
	// QuorumLog owns exact authority recovery and quorum durability for leader appends.
	QuorumLog replication.DurableQuorumLog
	// MetaSource resolves authoritative channel metadata.
	MetaSource ChannelMetaSource
	// Forward sends client append calls to the resolved channel leader.
	Forward ForwardClient
	// MigrationStore exposes Slot-backed migration task and fence commands.
	MigrationStore *MigrationStore
}

// Service wraps Channel and exposes both client and replication surfaces.
type Service struct {
	// MQTT copy coordination and replica I/O have separate no-queue admission.
	mqttCopyCoordinators, mqttCopyReceivers chan struct{}
	// Repair receivers and donor reads have separate bounded, no-queue admission.
	mqttRepairReceivers, mqttRepairDonors chan struct{}
	// Consumer content reads cannot occupy repair admission or wait in a queue.
	mqttConsumerReads chan struct{}
	// willReceiptReads bounds foreground publication-proof queries without waiting.
	willReceiptReads chan struct{}
	// persistedReads bounds disk-only batches across all callers on this node; overflow fails immediately.
	persistedReads chan struct{}
	// replicaStore reads native exchange durability independently of reactor residency.
	replicaStore replication.ReplicaStore
	// replicaCommitRefresh propagates only an installed native sequencer frontier.
	replicaCommitRefresh replication.CommittedReplicaRefresher
	// retentionProber performs bounded read-only ISR probes for hot/cold retention.
	retentionProber replication.RetentionProber
	runtime         channelRuntime
	localNode       ch.NodeID
	metaSource      ChannelMetaSource
	ensurer         ChannelMetaEnsurer
	forward         ForwardClient
	store           channelstore.Factory
	metaCache       channelMetaCache
	// metaApplyLocks serialize complete application only for the same Channel.
	// Shard guards never remain held across runtime activation or recovery.
	metaApplyLocks [channelMetaApplyLockCount]channelMetaApplyShard
	observer       any
	migration      *MigrationStore
	goroutines     *goruntimeregistry.Registry
	appendTimeouts appendTimeoutPool
}

// channelMetaApplyShard retains only active Channel applications. Each closed
// notification releases same-Channel waiters; idle identities are not retained.
type channelMetaApplyWaiter struct {
	done chan struct{}
}

type channelMetaApplyShard struct {
	sync.Mutex
	hasSingle  bool
	singleID   ch.ChannelID
	singleDone chan struct{}
	active     map[ch.ChannelID]*channelMetaApplyWaiter
}

// NewService creates a Service from cfg.
func NewService(cfg Config) (*Service, error) {
	runtime := cfg.Runtime
	if cfg.Forward == nil {
		if forward, ok := cfg.Transport.(ForwardClient); ok {
			cfg.Forward = forward
		}
	}
	if runtime == nil {
		cluster, err := channelservice.New(channelservice.Config{
			LocalNode:                     cfg.LocalNode,
			ReactorCount:                  cfg.ReactorCount,
			StoreAppendWorkers:            cfg.StoreAppendWorkers,
			StoreAppendBatchMaxWait:       cfg.StoreAppendBatchMaxWait,
			StoreApplyWorkers:             cfg.StoreApplyWorkers,
			RPCWorkers:                    cfg.RPCWorkers,
			RPCBatchMaxItems:              cfg.RPCBatchMaxItems,
			MailboxSize:                   cfg.MailboxSize,
			MaxChannels:                   cfg.MaxChannels,
			AppendBatchMaxRecords:         cfg.AppendBatchMaxRecords,
			AppendBatchMaxWait:            cfg.AppendBatchMaxWait,
			AppendBatchAdaptiveFlush:      cfg.AppendBatchAdaptiveFlush,
			AppendBatchColdMaxWait:        cfg.AppendBatchColdMaxWait,
			FollowerRecoveryProbeInterval: cfg.FollowerRecoveryProbeInterval,
			FollowerRecoveryProbeJitter:   cfg.FollowerRecoveryProbeJitter,
			AppendAdmissionGuard:          cfg.AppendAdmissionGuard,
			Store:                         cfg.Store,
			Transport:                     cfg.Transport,
			QuorumLog:                     cfg.QuorumLog,
			MetaResolver:                  cfg.MetaSource,
			Observer:                      cfg.Observer,
		})
		if err != nil {
			return nil, err
		}
		runtime = cluster
	}
	combined, ok := runtime.(channelRuntime)
	if !ok {
		return nil, fmt.Errorf("channels: runtime must implement channel.Cluster and channel/transport.Server")
	}
	var replicaStore replication.ReplicaStore
	if cfg.QuorumLog != nil && cfg.Store != nil {
		var err error
		replicaStore, err = replication.NewStoreAdapter(replication.StoreAdapterConfig{Factory: cfg.Store, MaxBatchItems: 1, MaxBatchBytes: replication.MaxExchangeBatchBytes})
		if err != nil {
			return nil, err
		}
	}
	ensurer, _ := cfg.MetaSource.(ChannelMetaEnsurer)
	commitRefresh, _ := cfg.QuorumLog.(replication.CommittedReplicaRefresher)
	retentionProber, _ := cfg.QuorumLog.(replication.RetentionProber)
	return &Service{willReceiptReads: make(chan struct{}, willReceiptConcurrent), mqttConsumerReads: make(chan struct{}, mqttConsumerConcurrent), mqttRepairReceivers: make(chan struct{}, mqttRepairConcurrent), mqttRepairDonors: make(chan struct{}, mqttRepairConcurrent), mqttCopyCoordinators: make(chan struct{}, mqttCopyConcurrent), mqttCopyReceivers: make(chan struct{}, mqttCopyConcurrent), persistedReads: make(chan struct{}, persistedConversationReadBatches), replicaStore: replicaStore, replicaCommitRefresh: commitRefresh, retentionProber: retentionProber, runtime: combined, localNode: cfg.LocalNode, metaSource: cfg.MetaSource, ensurer: ensurer, forward: cfg.Forward, store: cfg.Store, observer: cfg.Observer, migration: cfg.MigrationStore, goroutines: cfg.Goroutines, metaCache: channelMetaCache{canReload: appendMetaReloadability(cfg.MetaSource)}}, nil
}

// Runtime returns the Channel public cluster surface.
func (s *Service) Runtime() ch.Cluster { return s.runtime }

// SupportsPayloadLease reports whether the underlying Channel runtime executes
// durable appends through QuorumLog and honors ch.Record.PayloadLease.
func (s *Service) SupportsPayloadLease() bool {
	if s == nil || s.runtime == nil {
		return false
	}
	sup, ok := s.runtime.(interface{ SupportsPayloadLease() bool })
	return ok && sup.SupportsPayloadLease()
}

// Server returns the Channel replication server surface.
func (s *Service) Server() channeltransport.Server { return s.runtime }

// MigrationStore returns the Slot-backed migration facade, when configured.
func (s *Service) MigrationStore() *MigrationStore {
	if s == nil {
		return nil
	}
	return s.migration
}

// ApplyMeta applies authoritative metadata to the local Channel runtime and
// advances the append cache through the same per-channel ordering boundary.
func (s *Service) ApplyMeta(meta ch.Meta) error { return s.applyRuntimeMeta(meta, true) }

// Append appends one message.
func (s *Service) Append(ctx context.Context, req ch.AppendRequest) (ch.AppendResult, error) {
	if req.ExpectedRouteGeneration != 0 {
		if ctx == nil {
			ctx = context.Background()
		}
		var tc *appendTimeoutContext
		if tc = s.appendTimeouts.acquire(ctx, 5*time.Second); tc != nil {
			defer tc.releaseIfClean()
			ctx = tc
		}
		meta, err := s.resolvePreparedAppendMeta(ctx, req.ChannelID, req.ExpectedChannelEpoch, req.ExpectedLeaderEpoch, req.ExpectedRouteGeneration, req.CommitMode)
		if err != nil {
			return ch.AppendResult{}, err
		}
		res, err := s.appendWithMeta(ctx, req, meta, true)
		if err == nil {
			tc.markClean()
		}
		return res, err
	}
	res, err, usedMeta, usedCache := s.appendOnce(ctx, req)
	if err == nil || !usedCache || !retryableMetaCacheError(err) {
		return res, err
	}
	if s.metaCache.invalidateUsedMeta(req.ChannelID, usedMeta) {
		s.observeMetaCache("invalidate")
	}
	return s.appendFresh(ctx, req)
}

// AppendBatch appends messages to one channel.
func (s *Service) AppendBatch(ctx context.Context, req ch.AppendBatchRequest) (ch.AppendBatchResult, error) {
	return s.AppendBatchInto(ctx, req, nil)
}

// AppendBatchInto appends messages to one channel, reusing dst for single-item
// completions when the underlying runtime supports AppendBatchInto.
func (s *Service) AppendBatchInto(ctx context.Context, req ch.AppendBatchRequest, dst []ch.AppendBatchItemResult) (ch.AppendBatchResult, error) {
	if req.ExpectedRouteGeneration != 0 {
		if ctx == nil {
			ctx = context.Background()
		}
		var tc *appendTimeoutContext
		if tc = s.appendTimeouts.acquire(ctx, 5*time.Second); tc != nil {
			defer tc.releaseIfClean()
			ctx = tc
		}
		phase := rpctrace.BeginAppendPhase(ctx, rpctrace.StageChannelMetaResolve)
		meta, err := s.resolvePreparedAppendMeta(ctx, req.ChannelID, req.ExpectedChannelEpoch, req.ExpectedLeaderEpoch, req.ExpectedRouteGeneration, req.CommitMode)
		if phase != nil {
			phase.End(rpctrace.ResultFor(err))
		}
		if err != nil {
			return ch.AppendBatchResult{}, err
		}
		res, err := s.appendBatchWithMetaInto(ctx, req, meta, true, dst)
		if err == nil {
			tc.markClean()
		}
		return res, err
	}
	res, err, usedMeta, usedCache := s.appendBatchOnceInto(ctx, req, dst)
	if err == nil || !usedCache || !retryableMetaCacheError(err) {
		return res, err
	}
	if s.metaCache.invalidateUsedMeta(req.ChannelID, usedMeta) {
		s.observeMetaCache("invalidate")
	}
	return s.appendBatchFreshInto(ctx, req, dst)
}

// ResolveAppendAuthority resolves the current append authority using append metadata admission.
func (s *Service) ResolveAppendAuthority(ctx context.Context, id ch.ChannelID) (ch.Meta, error) {
	started := time.Now()
	meta, ok, _, err := s.resolveAppendMetaCached(ctx, id)
	s.observeAppendStage("meta_resolve", err, time.Since(started))
	if err != nil {
		return ch.Meta{}, err
	}
	if !ok || !cacheableAppendMeta(id, meta) {
		return ch.Meta{}, unavailableAppendMetaError(meta)
	}
	return meta, nil
}

// ResolveAppendAuthorityReadOnly resolves the current append authority while
// allowing warm cache hits to borrow immutable cached Replicas/ISR slices
// without cloning. Callers must treat returned slices as strictly read-only.
func (s *Service) ResolveAppendAuthorityReadOnly(ctx context.Context, id ch.ChannelID) (ch.Meta, error) {
	started := time.Now()
	meta, ok, _, err := s.resolveAppendMetaCachedReadOnly(ctx, id)
	s.observeAppendStage("meta_resolve", err, time.Since(started))
	if err != nil {
		return ch.Meta{}, err
	}
	if !ok || !cacheableAppendMeta(id, meta) {
		return ch.Meta{}, unavailableAppendMetaError(meta)
	}
	return meta, nil
}

// InvalidateAppendAuthority removes the cached authority only when it still
// matches the failed route version observed by the caller.
func (s *Service) InvalidateAppendAuthority(id ch.ChannelID, leader ch.NodeID, epoch uint64, leaderEpoch uint64, routeGeneration uint64) {
	if s == nil {
		return
	}
	if s.metaCache.invalidateAuthority(id, leader, epoch, leaderEpoch, routeGeneration) {
		s.observeMetaCache("invalidate")
	}
}

// Tick advances Channel background work.
func (s *Service) Tick(ctx context.Context) error { return s.runtime.Tick(ctx) }

// Close stops metadata-create admission before closing the Channel runtime.
func (s *Service) Close() error {
	var errs []error
	if closer, ok := s.metaSource.(interface{ Close() error }); ok {
		errs = append(errs, closer.Close())
	}
	if s.runtime != nil {
		errs = append(errs, s.runtime.Close())
	}
	s.appendTimeouts.close()
	return errors.Join(errs...)
}

// ReadChannelLastVisible reads the newest visible message from the authoritative channel leader.
func (s *Service) ReadChannelLastVisible(ctx context.Context, id ch.ChannelID, visibleAfterSeq uint64) (ch.Message, bool, error) {
	meta, ok, err := s.resolveReadMeta(ctx, id)
	if err != nil {
		return ch.Message{}, false, err
	}
	if !ok || meta.Leader == 0 {
		return ch.Message{}, false, ch.ErrNotReady
	}
	visibleAfterSeq = maxUint64Value(visibleAfterSeq, meta.RetentionThroughSeq)
	if meta.Leader != s.localNode {
		if s.forward == nil {
			return ch.Message{}, false, ch.ErrNotLeader
		}
		resp, err := s.forward.ForwardLastVisible(ctx, meta.Leader, LastVisibleRequest{
			ChannelID:            id,
			VisibleAfterSeq:      visibleAfterSeq,
			ExpectedLeader:       meta.Leader,
			ExpectedChannelEpoch: meta.Epoch,
			ExpectedLeaderEpoch:  meta.LeaderEpoch,
		})
		if err != nil {
			return ch.Message{}, false, err
		}
		resp.Message.Payload = append([]byte(nil), resp.Message.Payload...)
		resp.Message.PublicationMetadata = append([]byte(nil), resp.Message.PublicationMetadata...)
		return resp.Message, resp.Found, nil
	}
	return s.readLocalLastVisible(ctx, id, visibleAfterSeq)
}

// ReadConversationHead reads committed head, retention, latest ordinary
// message, and the current user's latest send from the authoritative leader.
func (s *Service) ReadConversationHead(ctx context.Context, id ch.ChannelID, uid string) (ConversationHead, error) {
	if uid == "" {
		return ConversationHead{}, ch.ErrInvalidConfig
	}
	meta, ok, err := s.resolveReadMeta(ctx, id)
	if err != nil {
		return ConversationHead{}, err
	}
	if !ok || meta.Leader == 0 {
		return ConversationHead{}, ch.ErrNotReady
	}
	if meta.Status == ch.StatusDeleting || meta.Status == ch.StatusDeleted {
		return ConversationHead{}, ch.ErrChannelNotFound
	}
	if meta.Leader != s.localNode {
		if s.forward == nil {
			return ConversationHead{}, ch.ErrNotLeader
		}
		resp, err := s.forward.ForwardLastVisible(ctx, meta.Leader, LastVisibleRequest{
			ChannelID:            id,
			VisibleAfterSeq:      meta.RetentionThroughSeq,
			ExpectedLeader:       meta.Leader,
			ExpectedChannelEpoch: meta.Epoch,
			ExpectedLeaderEpoch:  meta.LeaderEpoch,
			HeadUID:              uid,
			ExpectedMinISR:       meta.MinISR,
		})
		if err != nil {
			return ConversationHead{}, err
		}
		resp.Message.Payload = append([]byte(nil), resp.Message.Payload...)
		resp.Message.PublicationMetadata = append([]byte(nil), resp.Message.PublicationMetadata...)
		return conversationHeadFromResponse(resp), nil
	}
	result := s.readLocalConversationHeads(ctx, uid, []ConversationHeadRequest{{
		ChannelID:            id,
		RetentionThroughSeq:  meta.RetentionThroughSeq,
		ExpectedLeader:       meta.Leader,
		ExpectedChannelEpoch: meta.Epoch,
		ExpectedLeaderEpoch:  meta.LeaderEpoch,
		ExpectedMinISR:       meta.MinISR,
		localMeta:            &meta,
	}})[0]
	return result.Head, result.Err
}

// ReadConversationHeads resolves the current route for every channel, groups
// remote reads by exact leader, and returns one result aligned with every ID.
func (s *Service) ReadConversationHeads(ctx context.Context, ids []ch.ChannelID, uid string, badges ...ConversationBadgeQuery) ([]ConversationHeadResult, error) {
	return s.readConversationHeads(ctx, ids, uid, false, badges...)
}

// ReadPersistedConversationHeads reads disk LEO without probing or activating runtimes.
// One call scans at most 200 channels and shares the node-wide disk admission budget.
func (s *Service) ReadPersistedConversationHeads(ctx context.Context, ids []ch.ChannelID, uid string, badges ...ConversationBadgeQuery) ([]ConversationHeadResult, error) {
	if len(ids) > persistedConversationMaxChannels {
		return nil, ch.ErrInvalidConfig
	}
	ctx, cancel := withBoundedTimeout(ctx, PersistedConversationReadTimeout)
	defer cancel()
	return s.readConversationHeads(ctx, ids, uid, true, badges...)
}

// ReadPersistedConversationHeadsResolved consumes invocation-scoped metadata
// already read from the authoritative Slot owner. Callers must not reuse it
// across requests. Remote Channel leaders still perform their own validation.
func (s *Service) ReadPersistedConversationHeadsResolved(ctx context.Context, ids []ch.ChannelID, uid string, metas []ch.Meta, badges ...ConversationBadgeQuery) ([]ConversationHeadResult, error) {
	if len(ids) > persistedConversationMaxChannels || len(metas) != len(ids) {
		return nil, ch.ErrInvalidConfig
	}
	ctx, cancel := withBoundedTimeout(ctx, PersistedConversationReadTimeout)
	defer cancel()
	return s.readConversationHeadsWithMetadata(ctx, ids, uid, true, nil, metas, badges...)
}

func (s *Service) readConversationHeads(ctx context.Context, ids []ch.ChannelID, uid string, persisted bool, badges ...ConversationBadgeQuery) ([]ConversationHeadResult, error) {
	return s.readConversationHeadsWithMetadata(ctx, ids, uid, persisted, nil, nil, badges...)
}

func (s *Service) readConversationHeadsWithMetadata(ctx context.Context, ids []ch.ChannelID, uid string, persisted bool, metaResults []ChannelMetaResult, resolvedMetas []ch.Meta, badges ...ConversationBadgeQuery) ([]ConversationHeadResult, error) {
	started := time.Now()
	resultLabel := "ok"
	remoteCalls := 0
	localReads := 0
	defer func() {
		s.observeConversationHydrationBatch(resultLabel, len(ids), remoteCalls, localReads, time.Since(started))
	}()
	if uid == "" || (len(badges) != 0 && len(badges) != len(ids)) {
		resultLabel = "error"
		return nil, ch.ErrInvalidConfig
	}
	lease := readpool.FromContext(ctx)
	results := convHeadResultSlicePool.MakeLen(lease, len(ids))
	if len(ids) == 0 {
		return results, nil
	}
	if metaResults == nil && resolvedMetas == nil {
		var err error
		if persisted {
			metaResults, err = s.resolveReadMetasForRead(ctx, ids)
		} else {
			metaResults, err = s.resolveReadMetas(ctx, ids)
		}
		if err != nil {
			resultLabel = "error"
			return nil, err
		}
	}
	var bucketBuf [4]conversationHeadRemoteBucket
	remoteBuckets := bucketBuf[:0]
	findOrAddBucket := func(leader ch.NodeID) int {
		for i := range remoteBuckets {
			if remoteBuckets[i].leader == leader {
				return i
			}
		}
		remoteBuckets = append(remoteBuckets, conversationHeadRemoteBucket{leader: leader})
		return len(remoteBuckets) - 1
	}
	localCount := 0
	// Pre-count local and per-leader remote items so every bucket allocates exact capacity once.
	for index, id := range ids {
		if err := ctx.Err(); err != nil {
			resultLabel = "error"
			return nil, err
		}
		var (
			meta  ch.Meta
			found bool
			err   error
		)
		if resolvedMetas != nil {
			meta, found, err = validateResolvedReadMeta(id, resolvedMetas[index])
		} else {
			meta, found, err = metaResults[index].Meta, metaResults[index].Found, metaResults[index].Err
		}
		if err != nil {
			results[index].Err = err
			continue
		}
		if !found || meta.Leader == 0 {
			results[index].Err = ch.ErrNotReady
			continue
		}
		if meta.Status == ch.StatusDeleting || meta.Status == ch.StatusDeleted {
			results[index].Err = ch.ErrChannelNotFound
			continue
		}
		if meta.Leader == s.localNode {
			localCount++
		} else {
			remoteBuckets[findOrAddBucket(meta.Leader)].count++
		}
	}
	var (
		localIndexes  []int
		localRequests []ConversationHeadRequest
	)
	if localCount > 0 && !persisted {
		localIndexes = channelIntIndexSlicePool.MakeCap(lease, localCount)
		localRequests = convHeadRequestSlicePool.MakeCap(lease, localCount)
	}
	if len(remoteBuckets) > 0 {
		remoteTotal := 0
		for i := range remoteBuckets {
			remoteTotal += remoteBuckets[i].count
		}
		allIndexes := channelIntIndexSlicePool.MakeLen(lease, remoteTotal)
		allRequests := convHeadRequestSlicePool.MakeLen(lease, remoteTotal)
		cursor := 0
		for i := range remoteBuckets {
			c := remoteBuckets[i].count
			remoteBuckets[i].indexes = allIndexes[cursor : cursor : cursor+c]
			remoteBuckets[i].requests = allRequests[cursor : cursor : cursor+c]
			cursor += c
		}
	}
	if (!persisted && localCount > 0) || len(remoteBuckets) > 0 {
		for index, id := range ids {
			if results[index].Err != nil {
				continue
			}
			var (
				meta      ch.Meta
				localMeta *ch.Meta
			)
			if resolvedMetas != nil {
				meta = resolvedMetas[index]
			} else {
				meta = metaResults[index].Meta
				localMeta = &metaResults[index].Meta
			}
			if meta.Leader == s.localNode {
				if persisted {
					continue
				}
				badge := ConversationBadgeQuery{}
				if len(badges) != 0 {
					badge = badges[index]
				}
				localIndexes = append(localIndexes, index)
				localRequests = append(localRequests, ConversationHeadRequest{
					Badge:                badge,
					ChannelID:            id,
					RetentionThroughSeq:  meta.RetentionThroughSeq,
					ExpectedLeader:       meta.Leader,
					ExpectedChannelEpoch: meta.Epoch,
					ExpectedLeaderEpoch:  meta.LeaderEpoch,
					ExpectedMinISR:       meta.MinISR,
					localMeta:            localMeta,
				})
				continue
			}
			badge := ConversationBadgeQuery{}
			if len(badges) != 0 {
				badge = badges[index]
			}
			bi := findOrAddBucket(meta.Leader)
			remoteBuckets[bi].indexes = append(remoteBuckets[bi].indexes, index)
			remoteBuckets[bi].requests = append(remoteBuckets[bi].requests, ConversationHeadRequest{
				Badge:                badge,
				ChannelID:            id,
				RetentionThroughSeq:  meta.RetentionThroughSeq,
				ExpectedLeader:       meta.Leader,
				ExpectedChannelEpoch: meta.Epoch,
				ExpectedLeaderEpoch:  meta.LeaderEpoch,
				ExpectedMinISR:       meta.MinISR,
			})
		}
	}
	if len(remoteBuckets) == 0 {
		if localCount > 0 {
			if persisted {
				s.readLocalPersistedBatchDirect(ctx, uid, ids, metaResults, resolvedMetas, badges, localCount, results)
			} else {
				localResults := s.readLocalConversationHeads(ctx, uid, localRequests)
				for i, idx := range localIndexes {
					results[idx] = localResults[i]
				}
			}
			localReads += localCount
		}
		return results, nil
	}
	calls, okReads := s.executeConversationHeadFanout(ctx, uid, persisted, ids, metaResults, resolvedMetas, badges, localCount, localIndexes, localRequests, remoteBuckets, results)
	remoteCalls = calls
	localReads += localCount + okReads
	return results, nil
}

type conversationHeadRemoteBucket struct {
	leader   ch.NodeID
	count    int
	indexes  []int
	requests []ConversationHeadRequest
}

// executeConversationHeadFanout isolates closure captures from the single-node
// fast path in readConversationHeadsWithMetadata so local-only reads avoid
// heap-escaping stack bucket buffers.
func (s *Service) executeConversationHeadFanout(
	ctx context.Context,
	uid string,
	persisted bool,
	ids []ch.ChannelID,
	metaResults []ChannelMetaResult,
	resolvedMetas []ch.Meta,
	badges []ConversationBadgeQuery,
	localCount int,
	localIndexes []int,
	localRequests []ConversationHeadRequest,
	remoteBuckets []conversationHeadRemoteBucket,
	results []ConversationHeadResult,
) (remoteCalls int, remoteOKReads int) {
	runLocal := func() {
		if localCount == 0 {
			return
		}
		if persisted {
			s.readLocalPersistedBatchDirect(ctx, uid, ids, metaResults, resolvedMetas, badges, localCount, results)
			return
		}
		localResults := s.readLocalConversationHeads(ctx, uid, localRequests)
		for i, idx := range localIndexes {
			results[idx] = localResults[i]
		}
	}
	var (
		okCountsBuf [8]int
		okCounts    []int
	)
	if len(remoteBuckets) <= len(okCountsBuf) {
		okCounts = okCountsBuf[:len(remoteBuckets)]
	} else {
		okCounts = make([]int, len(remoteBuckets))
	}
	runRemoteBucket := func(i int) {
		bucket := &remoteBuckets[i]
		request := ConversationHeadsRequest{Persisted: persisted, UID: uid, Items: bucket.requests}
		response, err := s.forward.ForwardConversationHeads(ctx, bucket.leader, request)
		if err != nil {
			for _, idx := range bucket.indexes {
				results[idx].Err = err
			}
			return
		}
		if len(response.Items) != len(bucket.indexes) {
			for _, idx := range bucket.indexes {
				results[idx].Err = ch.ErrInvalidConfig
			}
			return
		}
		okCounts[i] = len(bucket.indexes)
		for j, idx := range bucket.indexes {
			results[idx] = response.Items[j]
		}
	}
	switch {
	case s.forward == nil:
		runLocal()
		for i := range remoteBuckets {
			for _, idx := range remoteBuckets[i].indexes {
				results[idx].Err = ch.ErrNotLeader
			}
		}
	case localCount == 0 && len(remoteBuckets) == 1:
		runRemoteBucket(0)
		remoteCalls = 1
	default:
		// Overlap local storage reads and independent remote Leader RPCs so
		// multi-node latency tracks max(local, remote...) instead of their sum.
		remoteCalls = len(remoteBuckets)
		s.fanoutChannelReads(localCount > 0, len(remoteBuckets), runLocal, runRemoteBucket)
	}
	for _, n := range okCounts {
		remoteOKReads += n
	}
	return remoteCalls, remoteOKReads
}

func (s *Service) observeConversationHydrationBatch(result string, items, remoteCalls, localReads int, duration time.Duration) {
	if s == nil || s.observer == nil {
		return
	}
	observer, ok := s.observer.(ConversationHydrationObserver)
	if !ok {
		return
	}
	observer.ObserveConversationHydrationBatch(result, items, remoteCalls, localReads, duration)
}

func (s *Service) handleForwardConversationHeads(ctx context.Context, req ConversationHeadsRequest) (ConversationHeadsResponse, error) {
	if req.UID == "" || (req.Persisted && len(req.Items) > persistedConversationMaxChannels) {
		return ConversationHeadsResponse{}, ch.ErrInvalidConfig
	}
	if req.Persisted {
		var cancel context.CancelFunc
		ctx, cancel = withBoundedTimeout(ctx, PersistedConversationReadTimeout)
		defer cancel()
	}
	lease := readpool.FromContext(ctx)
	response := ConversationHeadsResponse{Items: convHeadResultSlicePool.MakeLen(lease, len(req.Items))}
	if len(req.Items) == 0 {
		return response, nil
	}
	ids := chIDSlicePool.MakeLen(lease, len(req.Items))
	for i, item := range req.Items {
		ids[i] = item.ChannelID
	}
	var (
		metaResults []ChannelMetaResult
		err         error
	)
	if req.Persisted {
		metaResults, err = s.resolveReadMetasForRead(ctx, ids)
	} else {
		metaResults, err = s.resolveReadMetas(ctx, ids)
	}
	if err != nil {
		return ConversationHeadsResponse{}, err
	}
	if req.Persisted {
		localCount := 0
		for index := range req.Items {
			item := &req.Items[index]
			metaResult := metaResults[index]
			meta, ok, metaErr := metaResult.Meta, metaResult.Found, metaResult.Err
			if metaErr != nil {
				response.Items[index].Err = metaErr
				continue
			}
			if !ok || meta.Leader == 0 {
				response.Items[index].Err = ch.ErrNotReady
				continue
			}
			if meta.Status == ch.StatusDeleting || meta.Status == ch.StatusDeleted {
				response.Items[index].Err = ch.ErrChannelNotFound
				continue
			}
			if meta.Leader != s.localNode || (item.ExpectedLeader != 0 && item.ExpectedLeader != s.localNode) {
				response.Items[index].Err = ch.ErrNotLeader
				continue
			}
			if (item.ExpectedChannelEpoch != 0 && meta.Epoch < item.ExpectedChannelEpoch) ||
				(item.ExpectedLeaderEpoch != 0 && meta.LeaderEpoch < item.ExpectedLeaderEpoch) {
				response.Items[index].Err = ch.ErrStaleMeta
				continue
			}
			item.RetentionThroughSeq = maxUint64Value(item.RetentionThroughSeq, meta.RetentionThroughSeq)
			item.ExpectedMinISR = meta.MinISR
			localCount++
		}
		if localCount > 0 {
			s.readForwardedPersistedHeadsDirect(ctx, req.UID, req.Items, localCount, response.Items)
		}
		return response, nil
	}
	localItems := make([]ConversationHeadRequest, 0, len(req.Items))
	localIndexes := make([]int, 0, len(req.Items))
	for index, item := range req.Items {
		metaResult := metaResults[index]
		meta, ok, err := metaResult.Meta, metaResult.Found, metaResult.Err
		if err != nil && !canFallbackConversationHeadOnMissingMeta(s.localNode, item, err) {
			response.Items[index].Err = err
			continue
		}
		if err != nil {
			localItems = append(localItems, item)
			localIndexes = append(localIndexes, index)
			continue
		}
		if !ok || meta.Leader == 0 {
			response.Items[index].Err = ch.ErrNotReady
			continue
		}
		if meta.Status == ch.StatusDeleting || meta.Status == ch.StatusDeleted {
			response.Items[index].Err = ch.ErrChannelNotFound
			continue
		}
		if meta.Leader != s.localNode || (item.ExpectedLeader != 0 && item.ExpectedLeader != s.localNode) {
			response.Items[index].Err = ch.ErrNotLeader
			continue
		}
		if (item.ExpectedChannelEpoch != 0 && meta.Epoch < item.ExpectedChannelEpoch) ||
			(item.ExpectedLeaderEpoch != 0 && meta.LeaderEpoch < item.ExpectedLeaderEpoch) {
			response.Items[index].Err = ch.ErrStaleMeta
			continue
		}
		item.RetentionThroughSeq = maxUint64Value(item.RetentionThroughSeq, meta.RetentionThroughSeq)
		item.ExpectedChannelEpoch = meta.Epoch
		item.ExpectedLeaderEpoch = meta.LeaderEpoch
		item.ExpectedMinISR = meta.MinISR
		item.localMeta = &metaResults[index].Meta
		localItems = append(localItems, item)
		localIndexes = append(localIndexes, index)
	}
	localResults := s.readLocalConversationHeads(ctx, req.UID, localItems)
	for index, result := range localResults {
		response.Items[localIndexes[index]] = result
	}
	return response, nil
}

// ReadCommittedBatch resolves every channel route, groups remote reads by
// exact leader, and preserves the caller's item ordering.
func (s *Service) ReadCommittedBatch(ctx context.Context, reads []CommittedRead) ([]CommittedReadResult, error) {
	return s.readMessageBatch(ctx, reads, false)
}

func (s *Service) readMessageBatch(ctx context.Context, reads []CommittedRead, persisted bool) ([]CommittedReadResult, error) {
	lease := readpool.FromContext(ctx)
	results := committedReadResultSlicePool.MakeLen(lease, len(reads))
	if len(reads) == 0 {
		return results, nil
	}
	ids := chIDSlicePool.MakeLen(lease, len(reads))
	for i, read := range reads {
		ids[i] = read.ChannelID
	}
	var (
		metas []ChannelMetaResult
		err   error
	)
	if persisted {
		metas, err = s.resolveReadMetasForRead(ctx, ids)
	} else {
		metas, err = s.resolveReadMetas(ctx, ids)
	}
	if err != nil {
		return nil, err
	}
	var bucketBuf [4]messageBatchRemoteBucket
	remoteBuckets := bucketBuf[:0]
	findOrAddBucket := func(leader ch.NodeID) int {
		for i := range remoteBuckets {
			if remoteBuckets[i].leader == leader {
				return i
			}
		}
		remoteBuckets = append(remoteBuckets, messageBatchRemoteBucket{leader: leader})
		return len(remoteBuckets) - 1
	}
	localCount := 0
	remoteTotal := 0
	for index := range reads {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		meta, ok, err := metas[index].Meta, metas[index].Found, metas[index].Err
		if err != nil {
			results[index].Err = err
			continue
		}
		if !ok || meta.Leader == 0 {
			results[index].Err = ch.ErrNotReady
			continue
		}
		if meta.Status == ch.StatusDeleting || meta.Status == ch.StatusDeleted {
			results[index].Err = ch.ErrChannelNotFound
			continue
		}
		if meta.Leader == s.localNode {
			localCount++
		} else {
			remoteBuckets[findOrAddBucket(meta.Leader)].count++
			remoteTotal++
		}
	}
	var (
		localIndexes  []int
		localRequests []CommittedReadRequest
	)
	if localCount > 0 {
		localIndexes = channelIntIndexSlicePool.MakeCap(lease, localCount)
		localRequests = committedReadRequestSlicePool.MakeCap(lease, localCount)
	}
	if remoteTotal > 0 {
		allIndexes := channelIntIndexSlicePool.MakeLen(lease, remoteTotal)
		allRequests := committedReadRequestSlicePool.MakeLen(lease, remoteTotal)
		cursor := 0
		for i := range remoteBuckets {
			c := remoteBuckets[i].count
			remoteBuckets[i].indexes = allIndexes[cursor : cursor : cursor+c]
			remoteBuckets[i].requests = allRequests[cursor : cursor : cursor+c]
			cursor += c
		}
	}
	for index, read := range reads {
		if results[index].Err != nil {
			continue
		}
		meta := metas[index].Meta
		req := CommittedReadRequest{
			CommittedRead:        read,
			RetentionThroughSeq:  meta.RetentionThroughSeq,
			ExpectedLeader:       meta.Leader,
			ExpectedChannelEpoch: meta.Epoch,
			ExpectedLeaderEpoch:  meta.LeaderEpoch,
			ExpectedMinISR:       meta.MinISR,
			localMeta:            &metas[index].Meta,
		}
		if meta.Leader == s.localNode {
			localIndexes = append(localIndexes, index)
			localRequests = append(localRequests, req)
			continue
		}
		bi := findOrAddBucket(meta.Leader)
		remoteBuckets[bi].indexes = append(remoteBuckets[bi].indexes, index)
		remoteBuckets[bi].requests = append(remoteBuckets[bi].requests, req)
	}
	if len(remoteBuckets) == 0 {
		if len(localRequests) > 0 {
			if persisted {
				s.readPersistedMessageBatchInto(ctx, localRequests, results, localIndexes)
			} else {
				localResults := s.readSelectedMessageBatch(ctx, localRequests, false)
				for index, origIdx := range localIndexes {
					results[origIdx] = localResults[index]
				}
			}
		}
		return results, nil
	}
	s.executeMessageBatchFanout(ctx, persisted, localIndexes, localRequests, remoteBuckets, results)
	return results, nil
}

type messageBatchRemoteBucket struct {
	leader   ch.NodeID
	count    int
	indexes  []int
	requests []CommittedReadRequest
}

// executeMessageBatchFanout isolates fanout closures from the single-node fast
// path in readMessageBatch so local-only reads avoid escaping stack buffers.
func (s *Service) executeMessageBatchFanout(
	ctx context.Context,
	persisted bool,
	localIndexes []int,
	localRequests []CommittedReadRequest,
	remoteBuckets []messageBatchRemoteBucket,
	results []CommittedReadResult,
) {
	runLocal := func() {
		if len(localRequests) == 0 {
			return
		}
		if persisted {
			s.readPersistedMessageBatchInto(ctx, localRequests, results, localIndexes)
			return
		}
		localResults := s.readSelectedMessageBatch(ctx, localRequests, false)
		for index, origIdx := range localIndexes {
			results[origIdx] = localResults[index]
		}
	}
	runRemoteBucket := func(i int) {
		bucket := &remoteBuckets[i]
		request := CommittedReadsRequest{Persisted: persisted, Items: bucket.requests}
		response, err := s.forward.ForwardCommittedReads(ctx, bucket.leader, request)
		if err != nil {
			for _, origIdx := range bucket.indexes {
				results[origIdx].Err = err
			}
			return
		}
		if len(response.Items) != len(bucket.indexes) {
			for _, origIdx := range bucket.indexes {
				results[origIdx].Err = ch.ErrInvalidConfig
			}
			return
		}
		for index, origIdx := range bucket.indexes {
			result := response.Items[index]
			result.Read.Messages = normalizeOwnedMessages(result.Read.Messages)
			results[origIdx] = result
		}
	}
	switch {
	case s.forward == nil:
		runLocal()
		for i := range remoteBuckets {
			for _, origIdx := range remoteBuckets[i].indexes {
				results[origIdx].Err = ch.ErrNotLeader
			}
		}
	case len(localRequests) == 0 && len(remoteBuckets) == 1:
		runRemoteBucket(0)
	default:
		s.fanoutChannelReads(len(localRequests) > 0, len(remoteBuckets), runLocal, runRemoteBucket)
	}
}

// fanoutChannelReads overlaps local execution and independent remote leader RPCs
// using bounded burst workers while executing one target on the caller goroutine.
func (s *Service) fanoutChannelReads(hasLocal bool, remoteCount int, runLocal func(), runRemote func(int)) {
	startIdx := 0
	if !hasLocal {
		// Caller executes remote bucket 0; workers handle remote buckets [1..remoteCount).
		startIdx = 1
	}
	remaining := remoteCount - startIdx
	workers := min(remaining, channelReadFanoutWorkers)
	var wg sync.WaitGroup
	if remaining <= workers {
		wg.Add(remaining)
		for i := startIdx; i < remoteCount; i++ {
			idx := i
			goruntimeregistry.SafeGo(s.goroutines, goruntimeregistry.TaskClusterChannelReadFanout, func() {
				defer wg.Done()
				runRemote(idx)
			})
		}
	} else {
		var next atomic.Int64
		next.Store(int64(startIdx))
		wg.Add(workers)
		for range workers {
			goruntimeregistry.SafeGo(s.goroutines, goruntimeregistry.TaskClusterChannelReadFanout, func() {
				defer wg.Done()
				for {
					idx := int(next.Add(1) - 1)
					if idx >= remoteCount {
						return
					}
					runRemote(idx)
				}
			})
		}
	}
	if hasLocal {
		runLocal()
	} else {
		runRemote(0)
	}
	wg.Wait()
}

func (s *Service) handleForwardCommittedReads(ctx context.Context, req CommittedReadsRequest) (CommittedReadsResponse, error) {
	if req.Persisted {
		if len(req.Items) > persistedConversationMaxChannels {
			return CommittedReadsResponse{}, ch.ErrInvalidConfig
		}
		var cancel context.CancelFunc
		ctx, cancel = withBoundedTimeout(ctx, PersistedConversationReadTimeout)
		defer cancel()
	}
	lease := readpool.FromContext(ctx)
	response := CommittedReadsResponse{Items: committedReadResultSlicePool.MakeLen(lease, len(req.Items))}
	localItems := committedReadRequestSlicePool.MakeCap(lease, len(req.Items))
	localIndexes := channelIntIndexSlicePool.MakeCap(lease, len(req.Items))
	ids := chIDSlicePool.MakeLen(lease, len(req.Items))
	for i, item := range req.Items {
		ids[i] = item.ChannelID
	}
	var (
		metas []ChannelMetaResult
		err   error
	)
	if req.Persisted {
		metas, err = s.resolveReadMetasForRead(ctx, ids)
	} else {
		metas, err = s.resolveReadMetas(ctx, ids)
	}
	if err != nil {
		return CommittedReadsResponse{}, err
	}
	for index, item := range req.Items {
		meta, ok, err := metas[index].Meta, metas[index].Found, metas[index].Err
		if err != nil && (req.Persisted || !canFallbackCommittedReadOnMissingMeta(s.localNode, item, err)) {
			response.Items[index].Err = err
			continue
		}
		if err != nil {
			localItems = append(localItems, item)
			localIndexes = append(localIndexes, index)
			continue
		}
		if !ok || meta.Leader == 0 {
			response.Items[index].Err = ch.ErrNotReady
			continue
		}
		if meta.Status == ch.StatusDeleting || meta.Status == ch.StatusDeleted {
			response.Items[index].Err = ch.ErrChannelNotFound
			continue
		}
		if meta.Leader != s.localNode || (item.ExpectedLeader != 0 && item.ExpectedLeader != s.localNode) {
			response.Items[index].Err = ch.ErrNotLeader
			continue
		}
		if (item.ExpectedChannelEpoch != 0 && meta.Epoch < item.ExpectedChannelEpoch) ||
			(item.ExpectedLeaderEpoch != 0 && meta.LeaderEpoch < item.ExpectedLeaderEpoch) {
			response.Items[index].Err = ch.ErrStaleMeta
			continue
		}
		retentionThroughSeq := maxUint64Value(item.RetentionThroughSeq, meta.RetentionThroughSeq)
		item.RetentionThroughSeq = retentionThroughSeq
		item.ExpectedChannelEpoch = meta.Epoch
		item.ExpectedLeaderEpoch = meta.LeaderEpoch
		item.ExpectedMinISR = meta.MinISR
		item.localMeta = &metas[index].Meta
		localItems = append(localItems, item)
		localIndexes = append(localIndexes, index)
	}
	localResults := s.readSelectedMessageBatch(ctx, localItems, req.Persisted)
	for index, result := range localResults {
		response.Items[localIndexes[index]] = result
	}
	return response, nil
}

func (s *Service) readLocalCommittedBatch(ctx context.Context, requests []CommittedReadRequest) []CommittedReadResult {
	results := make([]CommittedReadResult, len(requests))
	if len(requests) == 0 {
		return results
	}
	liveHW, itemErrors, err := s.liveCommittedReadHW(ctx, requests)
	if err != nil {
		for index := range results {
			results[index].Err = err
		}
		return results
	}
	// A cold or recovering quorum Leader must prove its frontier even when
	// local HW equals LEO: an empty or stale replica is not an empty history.
	activationByID := make(map[ch.ChannelID]ch.Meta)
	if itemErrors == nil {
		itemErrors = make(map[ch.ChannelID]error)
	}
	for _, request := range requests {
		if request.ExpectedMinISR <= 1 || itemErrors[request.ChannelID] != nil {
			continue
		}
		if _, ok := liveHW[request.ChannelID]; ok {
			continue
		}
		meta := request.localMeta
		if meta == nil || meta.ID != request.ChannelID || meta.Leader != s.localNode || meta.Status != ch.StatusActive ||
			meta.Epoch != request.ExpectedChannelEpoch || meta.LeaderEpoch != request.ExpectedLeaderEpoch || meta.MinISR != request.ExpectedMinISR {
			itemErrors[request.ChannelID] = ch.ErrNotReady
			continue
		}
		activationByID[request.ChannelID] = *meta
	}
	if len(activationByID) > 0 {
		activationErrors := s.activateColdReadMetas(ctx, activationByID)
		retries := make([]CommittedReadRequest, 0, len(activationByID))
		for _, request := range requests {
			if _, ok := activationByID[request.ChannelID]; !ok {
				continue
			}
			if activationErr := activationErrors[request.ChannelID]; activationErr != nil {
				itemErrors[request.ChannelID] = activationErr
			} else {
				retries = append(retries, request)
			}
		}
		recoveredHW, recoveredErrors, probeErr := s.liveCommittedReadHW(ctx, retries)
		if liveHW == nil {
			liveHW = make(map[ch.ChannelID]uint64)
		}
		for _, request := range retries {
			id := request.ChannelID
			switch {
			case probeErr != nil:
				itemErrors[id] = probeErr
			case recoveredErrors[id] != nil:
				itemErrors[id] = recoveredErrors[id]
			default:
				if committed, ok := recoveredHW[id]; ok {
					liveHW[id] = committed
				} else {
					itemErrors[id] = ch.ErrNotReady
				}
			}
		}
	}

	for index, request := range requests {
		if itemErr := itemErrors[request.ChannelID]; itemErr != nil {
			results[index].Err = itemErr
			continue
		}
		committed, hasLiveHW := liveHW[request.ChannelID]
		results[index].Read, results[index].Err = s.readLocalCommitted(
			ctx, request.CommittedRead, request.RetentionThroughSeq, request.ExpectedMinISR, committed, hasLiveHW,
		)
	}
	return results
}

func (s *Service) readLocalCommitted(ctx context.Context, read CommittedRead, retentionThroughSeq uint64, minISR int, liveCommitted uint64, hasLiveCommitted bool) (channelstore.ReadCommittedResult, error) {
	return s.readStoredMessages(ctx, read, retentionThroughSeq, minISR, liveCommitted, hasLiveCommitted, false)
}

// readStoredMessages applies the selected frontier and retention directly to disk scans.
func (s *Service) readStoredMessages(ctx context.Context, read CommittedRead, retentionThroughSeq uint64, minISR int, liveCommitted uint64, hasLiveCommitted, persisted bool) (channelstore.ReadCommittedResult, error) {
	if s == nil || s.store == nil {
		return channelstore.ReadCommittedResult{}, ch.ErrNotReady
	}
	store, err := s.store.ChannelStore(ch.ChannelKeyForID(read.ChannelID), read.ChannelID)
	if err != nil {
		return channelstore.ReadCommittedResult{}, err
	}
	defer func() { _ = store.Close() }()
	state, err := loadMessageReadState(ctx, store, persisted)
	if err != nil {
		return channelstore.ReadCommittedResult{}, err
	}
	committed := state.HW
	if persisted || minISR <= 1 {
		committed = state.LEO
	} else if hasLiveCommitted {
		committed = maxUint64Value(committed, liveCommitted)
	}
	retention, err := store.LoadRetentionState(ctx)
	if err != nil {
		return channelstore.ReadCommittedResult{}, err
	}
	request := read.Request
	request.MinSeq = maxUint64Value(request.MinSeq, nextSeq(maxUint64Value(retentionThroughSeq, retention.LocalRetentionThroughSeq)))
	if request.MaxSeq == 0 || request.MaxSeq > committed {
		request.MaxSeq = committed
	}
	if !request.Reverse && request.FromSeq > committed {
		return channelstore.ReadCommittedResult{NextSeq: request.FromSeq}, nil
	}
	if request.Reverse && request.FromSeq > committed {
		request.FromSeq = committed
	}
	// Storage uses MaxSeq=0 for an unbounded range, not an empty committed log.
	if committed == 0 {
		return channelstore.ReadCommittedResult{NextSeq: request.FromSeq}, nil
	}
	result, err := store.ReadCommitted(ctx, request)
	if err != nil {
		return channelstore.ReadCommittedResult{}, err
	}
	result.Messages = normalizeOwnedMessages(result.Messages)
	return result, nil
}

// loadMessageReadState selects the smallest storage proof for the read mode.
// Persisted callers use only LEO; committed reads retain the full checkpoint.
func loadMessageReadState(ctx context.Context, store channelstore.ChannelStore, persisted bool) (channelstore.InitialState, error) {
	if persisted {
		if loader, ok := store.(channelstore.PersistedFrontierLoader); ok {
			leo, err := loader.LoadPersistedFrontier(ctx)
			return channelstore.InitialState{LEO: leo}, err
		}
	}
	return store.Load(ctx)
}

// normalizeOwnedMessages preserves the read response's empty representations
// without copying caller-owned message slices or payloads.
func normalizeOwnedMessages(messages []ch.Message) []ch.Message {
	if messages == nil {
		return []ch.Message{}
	}
	for index := range messages {
		if len(messages[index].Payload) == 0 {
			messages[index].Payload = nil
		}
	}
	return messages
}

func canFallbackCommittedReadOnMissingMeta(local ch.NodeID, req CommittedReadRequest, err error) bool {
	return (channelErrorMatches(err, ch.ErrChannelNotFound) || errors.Is(err, metadb.ErrNotFound)) &&
		req.ExpectedLeader == local && req.ExpectedChannelEpoch != 0 && req.ExpectedLeaderEpoch != 0
}

func (s *Service) handleForwardLastVisible(ctx context.Context, req LastVisibleRequest) (LastVisibleResponse, error) {
	meta, ok, err := s.resolveReadMeta(ctx, req.ChannelID)
	if err != nil && !canFallbackLastVisibleOnMissingMeta(s.localNode, req, err) {
		return LastVisibleResponse{}, err
	}
	if err != nil && canFallbackLastVisibleOnMissingMeta(s.localNode, req, err) {
		if req.HeadUID != "" {
			result := s.readLocalConversationHeads(ctx, req.HeadUID, []ConversationHeadRequest{{
				ChannelID:            req.ChannelID,
				RetentionThroughSeq:  req.VisibleAfterSeq,
				ExpectedLeader:       req.ExpectedLeader,
				ExpectedChannelEpoch: req.ExpectedChannelEpoch,
				ExpectedLeaderEpoch:  req.ExpectedLeaderEpoch,
				ExpectedMinISR:       req.ExpectedMinISR,
			}})[0]
			return lastVisibleResponseFromHead(result.Head), result.Err
		}
		msg, ok, readErr := s.readLocalLastVisible(ctx, req.ChannelID, req.VisibleAfterSeq)
		return LastVisibleResponse{Message: msg, Found: ok}, readErr
	}
	if !ok || meta.Leader == 0 {
		return LastVisibleResponse{}, ch.ErrNotReady
	}
	if meta.Leader != s.localNode {
		return LastVisibleResponse{}, ch.ErrNotLeader
	}
	if req.ExpectedLeader != 0 && req.ExpectedLeader != s.localNode {
		return LastVisibleResponse{}, ch.ErrNotLeader
	}
	if metaOlderThanRequest(meta, req) {
		return LastVisibleResponse{}, ch.ErrStaleMeta
	}
	visibleAfterSeq := maxUint64Value(req.VisibleAfterSeq, meta.RetentionThroughSeq)
	if req.HeadUID != "" {
		result := s.readLocalConversationHeads(ctx, req.HeadUID, []ConversationHeadRequest{{
			ChannelID:            req.ChannelID,
			RetentionThroughSeq:  visibleAfterSeq,
			ExpectedLeader:       meta.Leader,
			ExpectedChannelEpoch: meta.Epoch,
			ExpectedLeaderEpoch:  meta.LeaderEpoch,
			ExpectedMinISR:       meta.MinISR,
			localMeta:            &meta,
		}})[0]
		return lastVisibleResponseFromHead(result.Head), result.Err
	}
	msg, ok, err := s.readLocalLastVisible(ctx, req.ChannelID, visibleAfterSeq)
	return LastVisibleResponse{Message: msg, Found: ok}, err
}

func canFallbackConversationHeadOnMissingMeta(local ch.NodeID, req ConversationHeadRequest, err error) bool {
	return (channelErrorMatches(err, ch.ErrChannelNotFound) || errors.Is(err, metadb.ErrNotFound)) &&
		req.ExpectedLeader == local && req.ExpectedChannelEpoch != 0 && req.ExpectedLeaderEpoch != 0
}

func (s *Service) readLocalConversationHeads(ctx context.Context, uid string, requests []ConversationHeadRequest) []ConversationHeadResult {
	results := make([]ConversationHeadResult, len(requests))
	if len(requests) == 0 {
		return results
	}
	liveHW, itemErrors, err := s.liveConversationHW(ctx, requests)
	if err != nil {
		for index := range results {
			results[index].Err = err
		}
		return results
	}
	activationIndexes := make([]int, 0)
	activationByID := make(map[ch.ChannelID]ch.Meta)
	for index, request := range requests {
		if itemErr := itemErrors[request.ChannelID]; itemErr != nil {
			results[index].Err = itemErr
			continue
		}
		committed, hasLiveHW := liveHW[request.ChannelID]
		var activationRequired bool
		results[index].Head, activationRequired, results[index].Err = s.readLocalConversationHead(
			ctx, request.ChannelID, uid, request.RetentionThroughSeq, request.ExpectedMinISR, committed, hasLiveHW, request.Badge,
		)
		if !activationRequired {
			continue
		}
		if request.localMeta == nil || !validColdReadActivationMeta(s.localNode, request, *request.localMeta) {
			results[index].Err = ch.ErrNotReady
			continue
		}
		activationIndexes = append(activationIndexes, index)
		activationByID[request.ChannelID] = *request.localMeta
	}
	if len(activationIndexes) == 0 {
		return results
	}
	activationErrors := s.activateColdReadMetas(ctx, activationByID)
	retryRequests := make([]ConversationHeadRequest, 0, len(activationIndexes))
	for _, index := range activationIndexes {
		request := requests[index]
		if activationErrors[request.ChannelID] == nil {
			retryRequests = append(retryRequests, request)
		}
	}
	recoveredHW, recoveredErrors, err := s.liveConversationHW(ctx, retryRequests)
	if err != nil {
		for _, index := range activationIndexes {
			results[index].Err = err
		}
		return results
	}
	for _, index := range activationIndexes {
		request := requests[index]
		if activationErr := activationErrors[request.ChannelID]; activationErr != nil {
			results[index].Err = activationErr
			continue
		}
		if itemErr := recoveredErrors[request.ChannelID]; itemErr != nil {
			results[index].Err = itemErr
			continue
		}
		committed, ok := recoveredHW[request.ChannelID]
		if !ok {
			results[index].Err = ch.ErrNotReady
			continue
		}
		var activationRequired bool
		results[index].Head, activationRequired, results[index].Err = s.readLocalConversationHead(
			ctx, request.ChannelID, uid, request.RetentionThroughSeq, request.ExpectedMinISR, committed, true, request.Badge,
		)
		if activationRequired && results[index].Err == nil {
			results[index].Err = ch.ErrNotReady
		}
	}
	return results
}

func validColdReadActivationMeta(local ch.NodeID, request ConversationHeadRequest, meta ch.Meta) bool {
	return meta.ID == request.ChannelID && meta.Leader == local && meta.Status == ch.StatusActive &&
		meta.Epoch == request.ExpectedChannelEpoch && meta.LeaderEpoch == request.ExpectedLeaderEpoch &&
		meta.MinISR == request.ExpectedMinISR
}

func (s *Service) activateColdReadMetas(ctx context.Context, metasByID map[ch.ChannelID]ch.Meta) map[ch.ChannelID]error {
	errorsByID := make(map[ch.ChannelID]error, len(metasByID))
	if len(metasByID) == 0 {
		return errorsByID
	}
	ids := make([]ch.ChannelID, 0, len(metasByID))
	metas := make([]ch.Meta, 0, len(metasByID))
	for id, meta := range metasByID {
		ids = append(ids, id)
		metas = append(metas, meta)
	}
	activationErrors := make([]error, len(metas))
	jobs := make(chan int, len(metas))
	for index := range metas {
		jobs <- index
	}
	close(jobs)
	workers := min(coldReadActivationWorkers, len(metas))
	var wg sync.WaitGroup
	wg.Add(workers)
	goruntimeregistry.SafeGoN(s.goroutines, goruntimeregistry.TaskClusterColdReadActivation, workers, func(int) {
		defer wg.Done()
		for index := range jobs {
			if err := ctx.Err(); err != nil {
				activationErrors[index] = err
				continue
			}
			if applier, ok := s.runtime.(runtimeMetaContextApplier); ok {
				activationErrors[index] = applier.ApplyMetaContext(ctx, metas[index])
			} else {
				activationErrors[index] = s.runtime.ApplyMeta(metas[index])
			}
		}
	})
	wg.Wait()
	for index, id := range ids {
		errorsByID[id] = activationErrors[index]
	}
	return errorsByID
}

func (s *Service) liveConversationHW(ctx context.Context, requests []ConversationHeadRequest) (map[ch.ChannelID]uint64, map[ch.ChannelID]error, error) {
	expected := make([]runtimeHWExpectation, 0, len(requests))
	for _, request := range requests {
		expected = append(expected, runtimeHWExpectation{
			ChannelID:            request.ChannelID,
			ExpectedChannelEpoch: request.ExpectedChannelEpoch,
			ExpectedLeaderEpoch:  request.ExpectedLeaderEpoch,
			ExpectedMinISR:       request.ExpectedMinISR,
		})
	}
	return s.liveRuntimeHW(ctx, expected)
}

func (s *Service) liveCommittedReadHW(ctx context.Context, requests []CommittedReadRequest) (map[ch.ChannelID]uint64, map[ch.ChannelID]error, error) {
	expected := make([]runtimeHWExpectation, 0, len(requests))
	for _, request := range requests {
		expected = append(expected, runtimeHWExpectation{
			ChannelID:            request.ChannelID,
			ExpectedChannelEpoch: request.ExpectedChannelEpoch,
			ExpectedLeaderEpoch:  request.ExpectedLeaderEpoch,
			ExpectedMinISR:       request.ExpectedMinISR,
		})
	}
	return s.liveRuntimeHW(ctx, expected)
}

func (s *Service) liveRuntimeHW(ctx context.Context, requests []runtimeHWExpectation) (map[ch.ChannelID]uint64, map[ch.ChannelID]error, error) {
	probeRuntime, ok := s.runtime.(runtimeHWProbe)
	if !ok {
		return nil, nil, nil
	}
	ids := make([]ch.ChannelID, 0, len(requests))
	expected := make(map[ch.ChannelID]runtimeHWExpectation, len(requests))
	for _, request := range requests {
		if request.ExpectedMinISR <= 1 {
			continue
		}
		if _, exists := expected[request.ChannelID]; exists {
			continue
		}
		expected[request.ChannelID] = request
		ids = append(ids, request.ChannelID)
	}
	if len(ids) == 0 {
		return nil, nil, nil
	}
	probe, err := probeRuntime.RuntimeProbe(ctx, ch.RuntimeSelector{ChannelIDs: ids})
	if err != nil {
		return nil, nil, err
	}
	liveHW := make(map[ch.ChannelID]uint64, len(probe.Channels))
	itemErrors := make(map[ch.ChannelID]error)
	for _, channel := range probe.Channels {
		request, exists := expected[channel.ChannelID]
		if !exists {
			continue
		}
		switch {
		case request.ExpectedChannelEpoch != 0 && channel.ChannelEpoch < request.ExpectedChannelEpoch,
			channel.ChannelEpoch == request.ExpectedChannelEpoch && request.ExpectedLeaderEpoch != 0 && channel.LeaderEpoch < request.ExpectedLeaderEpoch:
			// A replica can be activated while Slot startup is still replaying an
			// older authority. Let the read's fresh authoritative metadata join
			// the normal activation/recovery path, then require a new HW proof.
			// Never replace a current or newer runtime authority on this path.
			continue
		case channel.Role != ch.RoleLeader:
			itemErrors[channel.ChannelID] = ch.ErrNotLeader
		case channel.Status != ch.StatusActive:
			itemErrors[channel.ChannelID] = ch.ErrNotReady
		case request.ExpectedChannelEpoch != 0 && channel.ChannelEpoch != request.ExpectedChannelEpoch:
			itemErrors[channel.ChannelID] = ch.ErrStaleMeta
		case request.ExpectedLeaderEpoch != 0 && channel.LeaderEpoch != request.ExpectedLeaderEpoch:
			itemErrors[channel.ChannelID] = ch.ErrStaleMeta
		case channel.RecoveryRequired:
			// Loaded metadata is not a completed quorum authority installation.
			continue
		default:
			liveHW[channel.ChannelID] = channel.HW
		}
	}
	return liveHW, itemErrors, nil
}

func (s *Service) readLocalConversationHead(ctx context.Context, id ch.ChannelID, uid string, retentionThroughSeq uint64, minISR int, liveCommitted uint64, hasLiveCommitted bool, badges ...ConversationBadgeQuery) (ConversationHead, bool, error) {
	return s.readStoredConversationHead(ctx, id, uid, retentionThroughSeq, minISR, liveCommitted, hasLiveCommitted, false, badges...)
}

func (s *Service) readStoredConversationHead(ctx context.Context, id ch.ChannelID, uid string, retentionThroughSeq uint64, minISR int, liveCommitted uint64, hasLiveCommitted, persisted bool, badges ...ConversationBadgeQuery) (ConversationHead, bool, error) {
	if s == nil || s.store == nil || uid == "" {
		return ConversationHead{}, false, ch.ErrNotReady
	}
	if persisted {
		if reader, ok := s.store.(channelstore.PersistedHeadReader); ok {
			badge := ConversationBadgeQuery{}
			if len(badges) != 0 {
				badge = badges[0]
			}
			senderUID := uid
			if id.Type == channelTypeThread {
				senderUID = ""
			}
			res, hit, readErr := reader.ReadPersistedHead(ctx, channelstore.PersistedHeadRequest{
				ID:                id,
				SenderUID:         senderUID,
				MinRetentionSeq:   retentionThroughSeq,
				CountAfterSeq:     badge.AfterSeq,
				KeepOrdinaryCount: badge.KeepUnread,
				MaxMessageBytes:   1 << 20,
			})
			if readErr != nil {
				return ConversationHead{}, false, readErr
			}
			if hit {
				head, convErr := conversationHeadFromPersistedResult(res, badge)
				return head, false, convErr
			}
		}
	}
	return s.readStoredConversationHeadFromStore(ctx, id, uid, retentionThroughSeq, minISR, liveCommitted, hasLiveCommitted, persisted, badges...)
}

func conversationHeadFromPersistedResult(res channelstore.PersistedHeadResult, badge ConversationBadgeQuery) (ConversationHead, error) {
	head := ConversationHead{
		Message:                res.Message,
		Found:                  res.Found,
		ReadThroughSeq:         res.LEO,
		RetentionThroughSeq:    res.RetentionThroughSeq,
		CurrentUserLastSendSeq: res.LastSenderSeq,
		UnreadBoundary:         res.UnreadBoundary,
		BoundaryComputed:       res.BoundaryComputed,
	}
	if res.LEO > 0 {
		floor := maxUint64Value(badge.AfterSeq, maxUint64Value(res.RetentionThroughSeq, res.LastSenderSeq))
		if res.LEO > floor {
			if res.OrdinaryCount > res.LEO-floor {
				return ConversationHead{}, ch.ErrInvalidConfig
			}
			head.NonBusinessUnread = res.LEO - floor - res.OrdinaryCount
		}
	}
	return head, nil
}

func (s *Service) readStoredConversationHeadFromStore(ctx context.Context, id ch.ChannelID, uid string, retentionThroughSeq uint64, minISR int, liveCommitted uint64, hasLiveCommitted, persisted bool, badges ...ConversationBadgeQuery) (ConversationHead, bool, error) {
	if s == nil || s.store == nil || uid == "" {
		return ConversationHead{}, false, ch.ErrNotReady
	}
	store, err := s.store.ChannelStore(ch.ChannelKeyForID(id), id)
	if err != nil {
		return ConversationHead{}, false, err
	}
	defer func() { _ = store.Close() }()
	state, err := loadMessageReadState(ctx, store, persisted)
	if err != nil {
		return ConversationHead{}, false, err
	}
	committed := state.HW
	if persisted || minISR <= 1 {
		committed = state.LEO
	} else if hasLiveCommitted {
		committed = maxUint64Value(committed, liveCommitted)
	} else {
		// Local equality cannot prove a cold replica has the quorum tail.
		return ConversationHead{}, true, nil
	}
	retention, err := store.LoadRetentionState(ctx)
	if err != nil {
		return ConversationHead{}, false, err
	}
	retentionThroughSeq = maxUint64Value(retentionThroughSeq, retention.LocalRetentionThroughSeq)
	head := ConversationHead{ReadThroughSeq: committed, RetentionThroughSeq: retentionThroughSeq}
	if committed == 0 {
		return head, false, nil
	}
	// Derived thread channels exclude sender-last-send suppression so
	// NonBusinessUnread retains every SyncOnce barrier above retention.
	if id.Type != channelTypeThread {
		lookup, ok := store.(channelstore.SenderSequenceLookup)
		if !ok {
			return ConversationHead{}, false, ch.ErrInvalidConfig
		}
		if seq, found, lookupErr := lookup.GetLastSenderMessageSeq(ctx, uid, committed); lookupErr != nil {
			return ConversationHead{}, false, lookupErr
		} else if found {
			head.CurrentUserLastSendSeq = seq
		}
	}
	badge := ConversationBadgeQuery{}
	if len(badges) != 0 {
		badge = badges[0]
	}
	floor := maxUint64Value(badge.AfterSeq, maxUint64Value(retentionThroughSeq, head.CurrentUserLastSendSeq))
	counter, ok := store.(channelstore.OrdinaryMessageCounter)
	if !ok {
		return ConversationHead{}, false, ch.ErrInvalidConfig
	}
	ordinary, err := counter.CountOrdinaryMessages(ctx, floor, committed)
	if err != nil {
		return ConversationHead{}, false, err
	}
	if committed > floor {
		if ordinary > committed-floor {
			return ConversationHead{}, false, ch.ErrInvalidConfig
		}
		head.NonBusinessUnread = committed - floor - ordinary
	}
	if badge.KeepUnread != nil {
		low, high := min(floor, committed), committed
		// Rank queries make selection logarithmic in sequence range, independent
		// of the number of ordinary messages in the retained history.
		for low < high {
			middle := low + (high-low)/2
			count, err := counter.CountOrdinaryMessages(ctx, middle, committed)
			if err != nil {
				return ConversationHead{}, false, err
			}
			if count > *badge.KeepUnread {
				low = middle + 1
			} else {
				high = middle
			}
		}
		head.UnreadBoundary, head.BoundaryComputed = low, true
	}
	maxReadBytes := maxInt()
	if persisted {
		maxReadBytes = 1 << 20
	}
	message, found, err := readLastOrdinaryThrough(ctx, store, committed, retentionThroughSeq, maxReadBytes)
	if err != nil {
		return ConversationHead{}, false, err
	}
	head.Message = message
	head.Found = found
	return head, false, nil
}

func readLastOrdinaryThrough(ctx context.Context, store channelstore.ChannelStore, committed, retentionThroughSeq uint64, maxReadBytes int) (ch.Message, bool, error) {
	from := committed
	// Ordinary tails need one payload. Expand only after an internal record so
	// long recovery/SyncOnce suffixes still use bounded batches, not point reads.
	limit := 1
	for from > retentionThroughSeq {
		read, err := store.ReadCommitted(ctx, channelstore.ReadCommittedRequest{
			FromSeq: from, MaxSeq: committed, MinSeq: nextSeq(retentionThroughSeq),
			Limit: limit, MaxBytes: maxReadBytes, Reverse: true,
		})
		if err != nil {
			return ch.Message{}, false, err
		}
		for _, message := range read.Messages {
			if !message.SyncOnce {
				return message, true, nil
			}
		}
		if read.NextSeq == 0 || read.NextSeq >= from || read.NextSeq <= retentionThroughSeq {
			break
		}
		from = read.NextSeq
		limit = 64
	}
	return ch.Message{}, false, nil
}

func nextSeq(seq uint64) uint64 {
	if seq == ^uint64(0) {
		return seq
	}
	return seq + 1
}

func lastVisibleResponseFromHead(head ConversationHead) LastVisibleResponse {
	return LastVisibleResponse{
		Message: head.Message, Found: head.Found,
		ReadThroughSeq:         head.ReadThroughSeq,
		RetentionThroughSeq:    head.RetentionThroughSeq,
		CurrentUserLastSendSeq: head.CurrentUserLastSendSeq,
	}
}

func conversationHeadFromResponse(resp LastVisibleResponse) ConversationHead {
	return ConversationHead{
		Message: resp.Message, Found: resp.Found,
		ReadThroughSeq:         resp.ReadThroughSeq,
		RetentionThroughSeq:    resp.RetentionThroughSeq,
		CurrentUserLastSendSeq: resp.CurrentUserLastSendSeq,
	}
}

func (s *Service) readLocalLastVisible(ctx context.Context, id ch.ChannelID, visibleAfterSeq uint64) (ch.Message, bool, error) {
	if s == nil || s.store == nil {
		return ch.Message{}, false, ch.ErrNotReady
	}
	store, err := s.store.ChannelStore(ch.ChannelKeyForID(id), id)
	if err != nil {
		return ch.Message{}, false, err
	}
	defer func() {
		_ = store.Close()
	}()
	read, err := store.ReadCommitted(ctx, channelstore.ReadCommittedRequest{
		FromSeq:  maxUint64(),
		MaxSeq:   maxUint64(),
		Limit:    1,
		MaxBytes: maxInt(),
		Reverse:  true,
	})
	if err != nil {
		return ch.Message{}, false, err
	}
	for _, msg := range read.Messages {
		if msg.MessageSeq <= visibleAfterSeq {
			continue
		}
		msg.Payload = append([]byte(nil), msg.Payload...)
		msg.PublicationMetadata = append([]byte(nil), msg.PublicationMetadata...)
		return msg, true, nil
	}
	return ch.Message{}, false, nil
}

func canFallbackLastVisibleOnMissingMeta(local ch.NodeID, req LastVisibleRequest, err error) bool {
	return (channelErrorMatches(err, ch.ErrChannelNotFound) || errors.Is(err, metadb.ErrNotFound)) &&
		req.ExpectedLeader == local &&
		req.ExpectedChannelEpoch != 0 &&
		req.ExpectedLeaderEpoch != 0
}

func metaOlderThanRequest(meta ch.Meta, req LastVisibleRequest) bool {
	return (req.ExpectedChannelEpoch != 0 && meta.Epoch < req.ExpectedChannelEpoch) ||
		(req.ExpectedLeaderEpoch != 0 && meta.LeaderEpoch < req.ExpectedLeaderEpoch)
}

func (s *Service) appendOnce(ctx context.Context, req ch.AppendRequest) (ch.AppendResult, error, ch.Meta, bool) {
	started := time.Now()
	meta, ok, usedCache, err := s.resolveAppendMetaCachedReadOnly(ctx, req.ChannelID)
	s.observeAppendStage("meta_resolve", err, time.Since(started))
	if err != nil {
		return ch.AppendResult{}, err, meta, usedCache
	}
	res, err := s.appendWithMeta(ctx, req, meta, ok)
	return res, err, meta, usedCache
}

func (s *Service) appendFresh(ctx context.Context, req ch.AppendRequest) (ch.AppendResult, error) {
	started := time.Now()
	meta, ok, err := s.resolveAppendMetaFresh(ctx, req.ChannelID)
	s.observeAppendStage("meta_resolve", err, time.Since(started))
	if err != nil {
		return ch.AppendResult{}, err
	}
	return s.appendWithMeta(ctx, req, meta, ok)
}

func (s *Service) appendWithMeta(ctx context.Context, req ch.AppendRequest, meta ch.Meta, ok bool) (ch.AppendResult, error) {
	if ok {
		appendable := cacheableAppendMeta(req.ChannelID, meta)
		if meta.Leader != 0 && meta.Leader != s.localNode {
			if !appendable {
				return ch.AppendResult{}, unavailableAppendMetaError(meta)
			}
			if s.forward == nil {
				return ch.AppendResult{}, ch.ErrNotLeader
			}
			started := time.Now()
			res, err := s.forward.ForwardAppend(ctx, meta.Leader, req)
			forwardRPC := time.Since(started)
			s.observeAppendStage(appendStageForwardAppendRPC, err, forwardRPC)
			s.observeAppendStage(appendStageForwardAppend, err, forwardRPC)
			if err != nil {
				recoverStarted := time.Now()
				batch, recovered := s.recoverForwardAppendBatch(ctx, meta, ch.AppendBatchRequest{
					ChannelID:               req.ChannelID,
					Messages:                []ch.Message{req.Message},
					CommitMode:              req.CommitMode,
					ExpectedChannelEpoch:    req.ExpectedChannelEpoch,
					ExpectedLeaderEpoch:     req.ExpectedLeaderEpoch,
					ExpectedRouteGeneration: req.ExpectedRouteGeneration,
				}, err)
				s.observeAppendStage("forward_append_recover", recoveredAppendError(recovered, err), time.Since(recoverStarted))
				if recovered && len(batch.Items) == 1 && batch.Items[0].Err == nil {
					item := batch.Items[0]
					return ch.AppendResult{MessageID: item.MessageID, MessageSeq: item.MessageSeq, Message: item.Message}, nil
				}
			}
			return res, err
		}
		started := time.Now()
		err := s.applyAppendMeta(ctx, meta, req.ExpectedRouteGeneration)
		s.observeAppendStage("meta_apply", err, time.Since(started))
		if err != nil {
			return ch.AppendResult{}, err
		}
		if !appendable {
			return ch.AppendResult{}, unavailableAppendMetaError(meta)
		}
	}
	started := time.Now()
	res, err := s.runtime.Append(ctx, req)
	s.observeAppendStage("runtime_append", err, time.Since(started))
	return res, err
}

func (s *Service) appendBatchOnce(ctx context.Context, req ch.AppendBatchRequest) (ch.AppendBatchResult, error, ch.Meta, bool) {
	return s.appendBatchOnceInto(ctx, req, nil)
}

func (s *Service) appendBatchOnceInto(ctx context.Context, req ch.AppendBatchRequest, dst []ch.AppendBatchItemResult) (ch.AppendBatchResult, error, ch.Meta, bool) {
	started := time.Now()
	phase := rpctrace.BeginAppendPhase(ctx, rpctrace.StageChannelMetaResolve)
	meta, ok, usedCache, err := s.resolveAppendMetaCachedReadOnly(ctx, req.ChannelID)
	if phase != nil {
		phase.End(rpctrace.ResultFor(err))
	}
	s.observeAppendStage("meta_resolve", err, time.Since(started))
	if err != nil {
		return ch.AppendBatchResult{}, err, meta, usedCache
	}
	res, err := s.appendBatchWithMetaInto(ctx, req, meta, ok, dst)
	return res, err, meta, usedCache
}

func (s *Service) appendBatchFresh(ctx context.Context, req ch.AppendBatchRequest) (ch.AppendBatchResult, error) {
	return s.appendBatchFreshInto(ctx, req, nil)
}

func (s *Service) appendBatchFreshInto(ctx context.Context, req ch.AppendBatchRequest, dst []ch.AppendBatchItemResult) (ch.AppendBatchResult, error) {
	started := time.Now()
	phase := rpctrace.BeginAppendPhase(ctx, rpctrace.StageChannelMetaResolve)
	meta, ok, err := s.resolveAppendMetaFresh(ctx, req.ChannelID)
	if phase != nil {
		phase.End(rpctrace.ResultFor(err))
	}
	s.observeAppendStage("meta_resolve", err, time.Since(started))
	if err != nil {
		return ch.AppendBatchResult{}, err
	}
	return s.appendBatchWithMetaInto(ctx, req, meta, ok, dst)
}

func (s *Service) appendBatchWithMeta(ctx context.Context, req ch.AppendBatchRequest, meta ch.Meta, ok bool) (ch.AppendBatchResult, error) {
	return s.appendBatchWithMetaInto(ctx, req, meta, ok, nil)
}

func (s *Service) appendBatchWithMetaInto(ctx context.Context, req ch.AppendBatchRequest, meta ch.Meta, ok bool, dst []ch.AppendBatchItemResult) (ch.AppendBatchResult, error) {
	if ok {
		appendable := cacheableAppendMeta(req.ChannelID, meta)
		if meta.Leader != 0 && meta.Leader != s.localNode {
			if !appendable {
				return ch.AppendBatchResult{}, unavailableAppendMetaError(meta)
			}
			if s.forward == nil {
				return ch.AppendBatchResult{}, ch.ErrNotLeader
			}
			started := time.Now()
			res, err := s.forward.ForwardAppendBatch(ctx, meta.Leader, req)
			forwardRPC := time.Since(started)
			s.observeAppendStage(appendStageForwardAppendRPC, err, forwardRPC)
			s.observeAppendStage(appendStageForwardAppend, err, forwardRPC)
			if err != nil {
				recoverStarted := time.Now()
				recovered, ok := s.recoverForwardAppendBatch(ctx, meta, req, err)
				s.observeAppendStage("forward_append_recover", recoveredAppendError(ok, err), time.Since(recoverStarted))
				if ok {
					return recovered, nil
				}
			}
			return res, err
		}
		started := time.Now()
		phase := rpctrace.BeginAppendPhase(ctx, rpctrace.StageChannelMetaApply)
		err := s.applyAppendMeta(ctx, meta, req.ExpectedRouteGeneration)
		if phase != nil {
			phase.End(rpctrace.ResultFor(err))
		}
		s.observeAppendStage("meta_apply", err, time.Since(started))
		if err != nil {
			return ch.AppendBatchResult{}, err
		}
		if !appendable {
			return ch.AppendBatchResult{}, unavailableAppendMetaError(meta)
		}
	}
	started := time.Now()
	phase := rpctrace.BeginAppendPhase(ctx, rpctrace.StageChannelRuntimeAppend)
	var (
		res ch.AppendBatchResult
		err error
	)
	if into, intoOK := s.runtime.(runtimeAppendBatchInto); intoOK {
		var keyHint ch.ChannelKey
		if ok {
			keyHint = meta.Key
		}
		res, err = into.AppendBatchInto(ctx, keyHint, req, dst)
	} else if ok && req.ChannelKey == "" && meta.Key != "" {
		if keyed, keyedOK := s.runtime.(runtimeAppendBatchWithKey); keyedOK {
			res, err = keyed.AppendBatchWithKey(ctx, meta.Key, req)
		} else {
			res, err = s.runtime.AppendBatch(ctx, req)
		}
	} else {
		res, err = s.runtime.AppendBatch(ctx, req)
	}
	if phase != nil {
		if err != nil {
			phase.End(rpctrace.ResultFor(err))
		} else {
			// The synchronous observer keeps shared work scoped to each original
			// caller's aligned items; a sibling error is not a batch error.
			phase.EndItems(len(res.Items), func(i int) rpctrace.Result { return rpctrace.ResultFor(res.Items[i].Err) })
		}
	}
	s.observeAppendStage("runtime_append", err, time.Since(started))
	return res, err
}

func (s *Service) recoverForwardAppendBatch(_ context.Context, meta ch.Meta, req ch.AppendBatchRequest, forwardErr error) (ch.AppendBatchResult, bool) {
	if !recoverableForwardDeadline(forwardErr) || !localNodeIsReplica(meta, s.localNode) {
		return ch.AppendBatchResult{}, false
	}
	lookup, ok := s.runtime.(ch.CommittedMessageLookup)
	if !ok {
		return ch.AppendBatchResult{}, false
	}
	recoverCtx, cancel := context.WithTimeout(context.Background(), forwardAppendRecoveryTimeout)
	defer cancel()
	items := make([]ch.AppendBatchItemResult, len(req.Messages))
	recovered := false
	for i, msg := range req.Messages {
		items[i].Err = forwardErr
		if msg.MessageID == 0 {
			continue
		}
		committed, ok, err := lookup.LookupCommittedMessage(recoverCtx, req.ChannelID, msg.MessageID)
		if err != nil {
			if recovered {
				return ch.AppendBatchResult{Items: items}, true
			}
			return ch.AppendBatchResult{}, false
		}
		if !ok {
			continue
		}
		items[i] = ch.AppendBatchItemResult{
			MessageID:  committed.MessageID,
			MessageSeq: committed.MessageSeq,
			Message:    committed,
		}
		recovered = true
	}
	if !recovered {
		return ch.AppendBatchResult{}, false
	}
	return ch.AppendBatchResult{Items: items}, true
}

func recoverableForwardDeadline(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || (err != nil && strings.Contains(err.Error(), context.DeadlineExceeded.Error()))
}

func localNodeIsReplica(meta ch.Meta, local ch.NodeID) bool {
	for _, replica := range meta.Replicas {
		if replica == local {
			return true
		}
	}
	return false
}

func recoveredAppendError(recovered bool, err error) error {
	if recovered {
		return nil
	}
	return err
}

// ApplyMetaContext preserves authoritative cache provenance while allowing
// migration work to yield on contention or cancellation instead of pinning its supervisor.
func (s *Service) ApplyMetaContext(ctx context.Context, meta ch.Meta) error {
	return s.applyRuntimeMetaContext(ctx, meta, true, true)
}

func (s *Service) applyRuntimeMeta(meta ch.Meta, authoritative bool) error {
	return s.applyRuntimeMetaContext(context.Background(), meta, authoritative, false)
}

func (s *Service) applyRuntimeMetaContext(ctx context.Context, meta ch.Meta, authoritative, bounded bool) error {
	return s.applyRuntimeMetaWith(ctx, meta, authoritative, bounded, false)
}

// applyRequestMetaContext applies fresh authoritative metadata for one
// request-owned call (MQTT source/replay/anchor/retirement, Will receipts and
// prepared appends). Concurrent requests on one Channel contend for the same
// application ownership, so it waits within the caller's deadline instead of
// failing as not ready. Without a deadline it yields like the migration apply.
func (s *Service) applyRequestMetaContext(ctx context.Context, meta ch.Meta) error {
	return s.applyRuntimeMetaWith(ctx, meta, true, true, true)
}

func (s *Service) applyRuntimeMetaWith(ctx context.Context, meta ch.Meta, authoritative, bounded, wait bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if s == nil || s.runtime == nil {
		return ch.ErrNotReady
	}
	var applier runtimeMetaContextApplier
	if bounded {
		var ok bool
		applier, ok = s.runtime.(runtimeMetaContextApplier)
		if !ok {
			return ch.ErrInvalidConfig
		}
	}
	if meta.Key == "" {
		meta.Key = ch.ChannelKeyForID(meta.ID)
	}
	if !validAppendMetaIdentity(meta.ID, meta) {
		if bounded {
			return applier.ApplyMetaContext(ctx, meta)
		}
		return s.runtime.ApplyMeta(meta)
	}
	shard := &s.metaApplyLocks[channelMetaApplyLockIndex(meta.ID)]
	if !shard.acquire(ctx, meta.ID, bounded, wait) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return ch.ErrNotReady
	}
	defer shard.release(meta.ID)

	cold, readStarted, ok := s.metaCache.pin(meta.ID)
	if !ok {
		return ch.ErrNotReady
	}
	defer s.metaCache.unpin(meta.ID)
	if cold {
		current, err := s.readEvictedAppendMeta(ctx, meta.ID)
		if err != nil {
			return err
		}
		if !sameCompleteAppendMeta(current, meta) {
			return ch.ErrStaleMeta
		}
	}
	selected, usedFloor, ok := s.metaCache.selectForApplyReadOnly(meta.ID, meta, readStarted)
	if !ok {
		return ch.ErrStaleMeta
	}
	var applyErr error
	if bounded {
		applyErr = applier.ApplyMetaContext(ctx, selected)
	} else {
		applyErr = s.runtime.ApplyMeta(selected)
	}
	if applyErr != nil {
		return applyErr
	}
	if authoritative {
		// Keep the original authoritative candidate as provenance. A retained
		// newer floor selected for runtime safety must not impersonate an exact
		// refresh and reactivate an invalidated cache entry.
		candidate := selected
		if usedFloor {
			candidate = meta
		}
		s.metaCache.installIfNewerNoReturn(candidate.ID, candidate, readStarted)
	}
	return nil
}

// acquire keeps shard ownership short and waits only for the requested Channel.
// Migration calls still yield immediately; request-owned waits keep their deadline.
// Uncontended single-Channel ownership uses inline fields with zero map/channel allocations.
func (s *channelMetaApplyShard) acquire(ctx context.Context, id ch.ChannelID, bounded, wait bool) bool {
	for {
		if bounded {
			if ctx.Err() != nil || !lockWithinDeadline(ctx, &s.Mutex, wait) {
				return false
			}
		} else {
			s.Lock()
		}
		var done chan struct{}
		if s.active == nil {
			if !s.hasSingle {
				s.hasSingle = true
				s.singleID = id
				s.singleDone = nil
				s.Unlock()
				return true
			}
			if s.singleID == id {
				if s.singleDone == nil {
					s.singleDone = make(chan struct{})
				}
				done = s.singleDone
			} else {
				s.active = make(map[ch.ChannelID]*channelMetaApplyWaiter, 2)
				s.active[s.singleID] = &channelMetaApplyWaiter{done: s.singleDone}
				s.hasSingle = false
				s.singleID = ch.ChannelID{}
				s.singleDone = nil
				s.active[id] = &channelMetaApplyWaiter{}
				s.Unlock()
				return true
			}
		} else {
			waiter := s.active[id]
			if waiter == nil {
				s.active[id] = &channelMetaApplyWaiter{}
				s.Unlock()
				return true
			}
			if waiter.done == nil {
				waiter.done = make(chan struct{})
			}
			done = waiter.done
		}
		s.Unlock()
		if !bounded {
			<-done
			continue
		}
		if _, ok := ctx.Deadline(); !wait || !ok {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-done:
		}
	}
}

// release publishes completion after runtime application and cache provenance
// are settled. Clearing an empty map also releases its high-water allocation.
func (s *channelMetaApplyShard) release(id ch.ChannelID) {
	s.Lock()
	var done chan struct{}
	if s.active == nil {
		if s.hasSingle && s.singleID == id {
			done = s.singleDone
			s.hasSingle = false
			s.singleID = ch.ChannelID{}
			s.singleDone = nil
		}
	} else {
		if waiter := s.active[id]; waiter != nil {
			done = waiter.done
			delete(s.active, id)
		}
		if len(s.active) == 0 {
			s.active = nil
		}
	}
	if done != nil {
		close(done)
	}
	s.Unlock()
}

// lockWithinDeadline acquires lock without blocking past ctx. It polls with a
// short capped backoff because sync.Mutex cannot be abandoned mid-Lock; only
// waiters with a deadline poll, so the wait is always bounded.
func lockWithinDeadline(ctx context.Context, lock *sync.Mutex, wait bool) bool {
	if lock.TryLock() {
		return true
	}
	if _, ok := ctx.Deadline(); !wait || !ok {
		return false
	}
	delay := time.Millisecond
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
		}
		if lock.TryLock() {
			return true
		}
		delay = min(2*delay, 8*time.Millisecond)
		timer.Reset(delay)
	}
}

func channelMetaApplyLockIndex(id ch.ChannelID) int {
	const (
		offset64 = uint64(14695981039346656037)
		prime64  = uint64(1099511628211)
	)
	hash := offset64
	for index := 0; index < len(id.ID); index++ {
		hash ^= uint64(id.ID[index])
		hash *= prime64
	}
	hash ^= uint64(id.Type)
	hash *= prime64
	return int(hash % channelMetaApplyLockCount)
}

func (s *Service) resolveAppendMetaCached(ctx context.Context, id ch.ChannelID) (ch.Meta, bool, bool, error) {
	if s == nil {
		return ch.Meta{}, false, false, nil
	}
	if meta, ok := s.metaCache.get(id); ok {
		s.observeMetaCache("hit")
		return meta, true, true, nil
	}
	if s.ensurer != nil || s.metaSource != nil {
		s.observeMetaCache("miss")
	}
	meta, ok, err := s.resolveAppendMetaFresh(ctx, id)
	if err != nil {
		return meta, ok, false, err
	}
	return meta, ok, ok && cacheableAppendMeta(id, meta), nil
}

func (s *Service) resolveAppendMetaCachedReadOnly(ctx context.Context, id ch.ChannelID) (ch.Meta, bool, bool, error) {
	if s == nil {
		return ch.Meta{}, false, false, nil
	}
	if meta, ok := s.metaCache.getReadOnly(id); ok {
		s.observeMetaCache("hit")
		return meta, true, true, nil
	}
	if s.ensurer != nil || s.metaSource != nil {
		s.observeMetaCache("miss")
	}
	meta, ok, err := s.resolveAppendMetaFresh(ctx, id)
	if err != nil {
		return meta, ok, false, err
	}
	return meta, ok, ok && cacheableAppendMeta(id, meta), nil
}

func (s *Service) resolveAppendMetaFresh(ctx context.Context, id ch.ChannelID) (ch.Meta, bool, error) {
	if s.ensurer == nil && s.metaSource == nil {
		return ch.Meta{}, false, nil
	}
	cold, readStarted, pinned := s.metaCache.pin(id)
	if !pinned {
		return ch.Meta{}, false, ch.ErrNotReady
	}
	defer s.metaCache.unpin(id)
	meta, ok, err := s.loadAppendMeta(ctx, id, cold)
	if err != nil || !ok {
		return meta, ok, err
	}
	var freshEnough bool
	meta, freshEnough = s.metaCache.selectResolved(id, meta, readStarted)
	if !freshEnough {
		return meta, true, ch.ErrStaleMeta
	}
	return meta, ok, nil
}

func (s *Service) loadAppendMeta(ctx context.Context, id ch.ChannelID, cold bool) (ch.Meta, bool, error) {
	if !cold {
		return s.resolveAppendMeta(ctx, id)
	}
	meta, err := s.readEvictedAppendMeta(ctx, id)
	if s.ensurer == nil || !channelErrorMatches(err, ch.ErrChannelNotFound) {
		return meta, true, err
	}
	if _, err := s.ensurer.EnsureChannelMeta(ctx, id); err != nil {
		return ch.Meta{}, true, err
	}
	meta, err = s.readEvictedAppendMeta(ctx, id)
	return meta, true, err
}

// readEvictedAppendMeta rebuilds a discarded floor from the authority. Modern
// Slot adapters use an applied quorum read; embedders supply their authority
// through ChannelMetaSource.
func (s *Service) readEvictedAppendMeta(ctx context.Context, id ch.ChannelID) (ch.Meta, error) {
	if s.metaSource == nil {
		return ch.Meta{}, ch.ErrStaleMeta
	}
	resolve := s.metaSource.ResolveChannelMeta
	if source, ok := s.metaSource.(FreshChannelMetaSource); ok {
		resolve = source.ResolveChannelMetaFresh
	}
	meta, err := resolve(ctx, id)
	if err != nil {
		return ch.Meta{}, err
	}
	meta, _, err = normalizeAppendMeta(id, meta)
	return meta, err
}

func unavailableAppendMetaError(meta ch.Meta) error {
	if meta.Status == ch.StatusDeleting || meta.Status == ch.StatusDeleted {
		return ch.ErrChannelNotFound
	}
	return ch.ErrNotReady
}

func retryableMetaCacheError(err error) bool {
	// A failed dial sent no request on that connection. Refresh a cached dead
	// leader through the existing one-shot retry; ambiguous send failures retain
	// their separate committed-outcome recovery contract.
	return errors.Is(err, nodetransport.ErrDialFailed) ||
		channelErrorMatches(err, ch.ErrStaleMeta) ||
		channelErrorMatches(err, ch.ErrChannelNotFound) ||
		channelErrorMatches(err, ch.ErrNotLeader) ||
		channelErrorMatches(err, ch.ErrNotReplica) ||
		channelErrorMatches(err, ch.ErrNotReady) ||
		channelErrorMatches(err, ch.ErrWriteFenced)
}

func channelErrorMatches(err error, sentinel error) bool {
	return ch.ErrorMatches(err, sentinel)
}

func (s *Service) observeMetaCache(result string) {
	if s == nil || s.observer == nil {
		return
	}
	observer, ok := s.observer.(MetaCacheObserver)
	if !ok {
		return
	}
	observer.ObserveChannelMetaCache(result)
}

func (s *Service) observeAppendStage(stage string, err error, d time.Duration) {
	if s == nil || s.observer == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	result := "ok"
	if err != nil {
		result = "err"
	}
	observer, ok := s.observer.(AppendStageObserver)
	if !ok {
		return
	}
	observer.ObserveChannelAppendStage(stage, result, d)
}

func (s *Service) resolveAppendMeta(ctx context.Context, id ch.ChannelID) (ch.Meta, bool, error) {
	if s == nil {
		return ch.Meta{}, false, nil
	}
	if s.ensurer != nil {
		meta, err := s.ensurer.EnsureChannelMeta(ctx, id)
		if err != nil {
			return ch.Meta{}, true, err
		}
		return normalizeAppendMeta(id, meta)
	}
	if s.metaSource == nil {
		return ch.Meta{}, false, nil
	}
	meta, err := s.metaSource.ResolveChannelMeta(ctx, id)
	if err != nil {
		return ch.Meta{}, true, err
	}
	return normalizeAppendMeta(id, meta)
}

func (s *Service) resolveReadMeta(ctx context.Context, id ch.ChannelID) (ch.Meta, bool, error) {
	if s == nil {
		return ch.Meta{}, false, nil
	}
	if s.metaSource == nil {
		return ch.Meta{}, false, nil
	}
	meta, err := s.metaSource.ResolveChannelMeta(ctx, id)
	if err != nil {
		return ch.Meta{}, true, err
	}
	return normalizeAppendMeta(id, meta)
}

func (s *Service) resolveReadMetas(ctx context.Context, ids []ch.ChannelID) ([]ChannelMetaResult, error) {
	return s.resolveReadMetasMode(ctx, ids, false)
}

func (s *Service) resolveReadMetasForRead(ctx context.Context, ids []ch.ChannelID) ([]ChannelMetaResult, error) {
	return s.resolveReadMetasMode(ctx, ids, true)
}

type channelReadRouteBatchSource interface {
	ResolveChannelReadMetas(ctx context.Context, ids []ch.ChannelID) []ChannelMetaResult
}

func (s *Service) resolveReadMetasMode(ctx context.Context, ids []ch.ChannelID, skipKeyMaterialize bool) ([]ChannelMetaResult, error) {
	if s == nil || s.metaSource == nil {
		return make([]ChannelMetaResult, len(ids)), nil
	}
	if skipKeyMaterialize {
		if source, ok := s.metaSource.(channelReadRouteBatchSource); ok {
			batchResults := source.ResolveChannelReadMetas(ctx, ids)
			if len(batchResults) != len(ids) {
				return nil, ch.ErrInvalidConfig
			}
			for i, id := range ids {
				if batchResults[i].Err != nil || !batchResults[i].Found {
					continue
				}
				meta, found, err := validateResolvedReadMeta(id, batchResults[i].Meta)
				batchResults[i] = ChannelMetaResult{Meta: meta, Found: found, Err: err}
			}
			return batchResults, nil
		}
	}
	if source, ok := s.metaSource.(ChannelMetaBatchSource); ok {
		batchResults := source.ResolveChannelMetas(ctx, ids)
		if len(batchResults) != len(ids) {
			return nil, ch.ErrInvalidConfig
		}
		for i, id := range ids {
			if batchResults[i].Err != nil || !batchResults[i].Found {
				continue
			}
			var (
				meta  ch.Meta
				found bool
				err   error
			)
			if skipKeyMaterialize {
				meta, found, err = validateResolvedReadMeta(id, batchResults[i].Meta)
			} else {
				meta, found, err = normalizeAppendMeta(id, batchResults[i].Meta)
			}
			batchResults[i] = ChannelMetaResult{Meta: meta, Found: found, Err: err}
		}
		return batchResults, nil
	}
	results := make([]ChannelMetaResult, len(ids))
	for i, id := range ids {
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		meta, found, err := s.resolveReadMeta(ctx, id)
		results[i] = ChannelMetaResult{Meta: meta, Found: found, Err: err}
	}
	return results, nil
}

func normalizeAppendMeta(id ch.ChannelID, meta ch.Meta) (ch.Meta, bool, error) {
	if meta.ID == (ch.ChannelID{}) {
		meta.ID = id
	}
	if meta.ID != id {
		return ch.Meta{}, true, ch.ErrStaleMeta
	}
	if meta.Key == "" {
		meta.Key = ch.ChannelKeyForID(id)
		return meta, true, nil
	}
	if !matchesChannelKeyForID(meta.Key, id) {
		return ch.Meta{}, true, ch.ErrStaleMeta
	}
	return meta, true, nil
}

// validateResolvedReadMeta checks identity and optional key consistency without
// allocating a ChannelKey string when meta.Key is empty.
func validateResolvedReadMeta(id ch.ChannelID, meta ch.Meta) (ch.Meta, bool, error) {
	if meta.ID != (ch.ChannelID{}) && meta.ID != id {
		return ch.Meta{}, true, ch.ErrStaleMeta
	}
	if meta.Key != "" && !matchesChannelKeyForID(meta.Key, id) {
		return ch.Meta{}, true, ch.ErrStaleMeta
	}
	return meta, true, nil
}

func matchesChannelKeyForID(key ch.ChannelKey, id ch.ChannelID) bool {
	var typeBuf [4]byte
	prefix := strconv.AppendInt(typeBuf[:0], int64(id.Type), 10)
	prefix = append(prefix, ':')
	if len(key) != len(prefix)+len(id.ID) {
		return false
	}
	for i := range prefix {
		if key[i] != prefix[i] {
			return false
		}
	}
	return string(key[len(prefix):]) == id.ID
}

func maxUint64() uint64 {
	return ^uint64(0)
}

func maxUint64Value(left, right uint64) uint64 {
	if left > right {
		return left
	}
	return right
}

func maxInt() int {
	return int(^uint(0) >> 1)
}
