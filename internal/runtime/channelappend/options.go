package channelappend

import (
	"context"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
)

const (
	// maxWorkerPoolSize is the largest capacity ants/v2 can represent. Its
	// internal pool capacity is int32 even on 64-bit hosts.
	maxWorkerPoolSize                  = int(^uint32(0) >> 1)
	defaultAuthorityShardCount         = 1
	defaultAdvancePoolSize             = 1
	defaultAdmissionCapacityPerShard   = 1024
	defaultChannelBacklogHighWatermark = 1024
	// defaultAppendInflightBatchesPerChannel keeps the generic Appender contract
	// safe: concurrent calls may reach a downstream per-channel serializer in
	// goroutine race order rather than upstream batch order. Callers may opt in
	// to a larger value only when their Appender preserves same-channel request
	// order before assigning durable MessageSeq values.
	defaultAppendInflightBatchesPerChannel = 1
	defaultInboxCoalesceWindow             = 250 * time.Microsecond
	defaultInboxCoalesceMaxItems           = 16
	defaultWriterIdleRetention             = 10 * time.Minute
	defaultEffectPoolSize                  = 2
	defaultSubscriberScanPageSize          = 256
	defaultRecipientBatchSize              = 256
)

// Clock provides the time source used by channel append runtime state.
type Clock interface {
	// Now returns the current wall-clock time.
	Now() time.Time
}

// Authorizer decides whether a send may enter the pre-append pending queue.
type Authorizer interface {
	// AuthorizeSend returns a send decision for the canonical command shape known so far.
	AuthorizeSend(context.Context, SendCommand) (Decision, error)
}

// MessageIDAllocator allocates durable message ids before append.
type MessageIDAllocator interface {
	// Next returns the next globally unique message id.
	Next() uint64
}

// IdempotencyStore recovers previously committed sends before allocating a new message id.
type IdempotencyStore interface {
	// LookupSend returns a prior successful result for a canonical sender/client/channel key.
	LookupSend(context.Context, IdempotencyQuery) (SendResult, bool, error)
}

// SenderFenceValidator validates sender-scoped fencing before a send is prepared.
type SenderFenceValidator interface {
	// ValidateSender returns an error when the sender fence rejects the command.
	ValidateSender(context.Context, SendCommand) error
}

// Appender owns blocking durable append for one channel batch.
type Appender interface {
	// AppendBatch appends one channel-aligned message batch.
	AppendBatch(context.Context, AppendBatchRequest) (AppendBatchResult, error)
}

// AppendObserver receives per-message durable append observations.
type AppendObserver interface {
	// AppendFinished observes one append item outcome.
	AppendFinished(path string, err error, dur time.Duration)
}

// RouterObservation describes one routed foreground SEND group or whole batch.
type RouterObservation struct {
	// Path is local, remote, pre_route, or batch.
	Path string
	// Result is a low-cardinality result or error class.
	Result string
	// Items is the number of items in the observed group or batch.
	Items int
	// Duration is the foreground routing and submit duration.
	Duration time.Duration
}

// RouterObserver receives foreground channel authority routing observations.
// Implementations must be safe for concurrent calls from SendBatch.
type RouterObserver interface {
	// ObserveChannelAppendRouter records one routed foreground SEND group or batch.
	ObserveChannelAppendRouter(RouterObservation)
}

// RouterGroupPressureObservation describes node-local group submission pressure
// shared by all concurrent SendBatch calls.
type RouterGroupPressureObservation struct {
	// Inflight is the number of canonical-channel groups currently submitted.
	Inflight int
	// Capacity is the fixed node-local submission bound.
	Capacity int
}

// RouterGroupPressureObserver receives node-local router group pressure gauges.
type RouterGroupPressureObserver interface {
	// SetChannelAppendRouterGroupPressure records current shared group pressure.
	SetChannelAppendRouterGroupPressure(RouterGroupPressureObservation)
}

// LocalAdmissionObservation describes local writer-group admission for one batch.
type LocalAdmissionObservation struct {
	// Result is accepted or a low-cardinality rejection class.
	Result string
	// Items is the number of items in the admitted group.
	Items int
}

// LocalAdmissionObserver receives local authority admission observations.
type LocalAdmissionObserver interface {
	// ObserveChannelAppendLocalAdmission records one local writer-group admission attempt.
	ObserveChannelAppendLocalAdmission(LocalAdmissionObservation)
}

// WriterPressureObservation describes bounded local append authority-group state.
type WriterPressureObservation struct {
	// AdmissionDepth is the current admitted-but-incomplete item count.
	AdmissionDepth int
	// AdmissionCapacity is the configured admitted item capacity.
	AdmissionCapacity int
	// WorkerRunning is the current foreground append worker pool running count.
	WorkerRunning int
	// WorkerCapacity is the foreground append worker pool capacity.
	WorkerCapacity int
	// PendingAppendItems is the total prepared-but-not-appended item count.
	PendingAppendItems int
	// AppendInflightItems is the total appender-owned item count.
	AppendInflightItems int
	// PostCommitBacklog is the total committed post-commit backlog count.
	PostCommitBacklog int
	// PostCommitHandoffDepth is the number of messages owning a reservation across pending append, append execution, and durable post-commit work.
	PostCommitHandoffDepth int
	// PostCommitHandoffCapacity is the configured append-bound message reservation capacity.
	PostCommitHandoffCapacity int
	// PostCommitRetryQueueDepth is the number of de-duplicated channel writers waiting in the retry FIFO.
	PostCommitRetryQueueDepth int
	// PostCommitRetryContended reports whether an older retry writer is waiting for or owns the retry turn.
	PostCommitRetryContended bool
}

// WriterPressureObserver receives local writer-group pressure gauges.
type WriterPressureObserver interface {
	// SetChannelAppendWriterPressure records current bounded writer-group pressure.
	SetChannelAppendWriterPressure(WriterPressureObservation)
}

// EffectPoolObservation describes effect-stage ants pool admission and pressure.
type EffectPoolObservation struct {
	// Stage is prepare, append, or post_commit.
	Stage string
	// Result is submitted, full, error, or released.
	Result string
	// Inflight is the current number of pool tokens in use.
	Inflight int
	// Capacity is the stage pool worker capacity.
	Capacity int
	// Saturated is true when Inflight is at or above Capacity.
	Saturated bool
}

// EffectPoolObserver receives effect-stage ants pool admission and pressure gauges.
type EffectPoolObserver interface {
	// ObserveChannelAppendEffectPool records one effect pool observation.
	ObserveChannelAppendEffectPool(EffectPoolObservation)
}

// AntsPoolObservation describes one bounded worker-pool occupancy sample.
type AntsPoolObservation struct {
	// Pool is the stable pool name within channelappend.
	Pool string
	// Running is the current executing-worker count. For the non-blocking
	// post_commit pool it is the logical admitted-task count, which excludes
	// idle ants workers that have not been purged.
	Running int
	// Capacity is the configured worker capacity.
	Capacity int
	// Waiting is the current number of blocked submitters.
	Waiting int
}

// AntsPoolObserver receives bounded worker-pool occupancy samples.
type AntsPoolObserver interface {
	// ObserveChannelAppendAntsPool records one worker-pool occupancy sample.
	ObserveChannelAppendAntsPool(AntsPoolObservation)
}

// PostCommitFailureObservation describes one best-effort post-commit side-effect failure.
type PostCommitFailureObservation struct {
	// ChannelID is the committed message channel id.
	ChannelID string
	// ChannelType is the committed message channel type.
	ChannelType uint8
	// MessageID is the committed message id.
	MessageID uint64
	// MessageSeq is the committed channel sequence.
	MessageSeq uint64
	// Attempt is the post-commit dispatch attempt number.
	Attempt int
	// Result is a low-cardinality error class.
	Result string
	// Phase identifies the post-commit sub-step that produced the failure.
	Phase string
	// UID is one representative recipient UID involved in the failure.
	UID string
	// UIDCount is the number of unique UIDs being resolved or processed.
	UIDCount int
	// RecipientCount is the number of recipient rows in the failed batch or page.
	RecipientCount int
	// TargetHashSlot is the recipient authority hash slot when known.
	TargetHashSlot uint16
	// TargetSlotID is the logical Slot Raft Group that owns TargetHashSlot when known.
	TargetSlotID uint32
	// TargetLeaderNodeID is the recipient authority leader node when known.
	TargetLeaderNodeID uint64
	// TargetRouteRevision is the route-table revision used to resolve the target when known.
	TargetRouteRevision uint64
	// TargetAuthorityEpoch is the authority epoch used to fence the target when known.
	TargetAuthorityEpoch uint64
	// DispatchTargetCount is the number of recipient authority targets in the failed dispatch fanout.
	DispatchTargetCount int
	// DispatchBatchSize is the number of recipients in the failed dispatch batch.
	DispatchBatchSize int
	// DispatchOwnerNodeID is the owner node for a failed online delivery push.
	DispatchOwnerNodeID uint64
	// DispatchOwnerRouteNum is the number of online routes in a failed owner push.
	DispatchOwnerRouteNum int
	// Err is the concrete failure for structured logs.
	Err error
}

// PostCommitFailureObserver receives best-effort post-commit failure events.
type PostCommitFailureObserver interface {
	// ObserveChannelAppendPostCommitFailure records a dropped best-effort post-commit side effect.
	ObserveChannelAppendPostCommitFailure(PostCommitFailureObservation)
}

// EffectObservation describes one asynchronous channel append effect.
type EffectObservation struct {
	// Stage is prepare, append, or post_commit.
	Stage string
	// Result is ok or a low-cardinality error class.
	Result string
	// Items is the number of logical items handled by the effect.
	Items int
	// Duration is the effect runtime.
	Duration time.Duration
}

// EffectObserver receives asynchronous prepare/append/post-commit observations.
type EffectObserver interface {
	// ObserveChannelAppendEffect records one channel append effect.
	ObserveChannelAppendEffect(EffectObservation)
}

// IdempotencyRecoveryObservation describes the final outcome of durable
// idempotency recovery after a generic append failure.
type IdempotencyRecoveryObservation struct {
	// RecoveredItems is the number of items completed from matching durable state.
	RecoveredItems int
	// UnresolvedItems is the number of lookup misses that remained terminal.
	UnresolvedItems int
	// LookupErrorItems is the number of items whose durable lookup itself failed.
	LookupErrorItems int
}

// IdempotencyRecoveryObserver receives low-cardinality final recovery outcomes.
type IdempotencyRecoveryObserver interface {
	// ObserveChannelAppendIdempotencyRecovery records one failed append batch's recovery summary.
	ObserveChannelAppendIdempotencyRecovery(IdempotencyRecoveryObservation)
}

// SubscriberSource pages channel subscribers for post-commit recipient selection.
type SubscriberSource interface {
	// NextSubscriberPage returns one bounded subscriber page for the requested channel.
	NextSubscriberPage(context.Context, SubscriberPageRequest) (SubscriberPage, error)
}

// RecipientAuthorityTarget identifies the fenced authority target for recipient-scoped effects.
type RecipientAuthorityTarget = authority.Target

// RecipientAuthorityResolver resolves the authority target for a recipient UID.
type RecipientAuthorityResolver interface {
	// ResolveRecipientAuthority returns the recipient authority target for uid.
	ResolveRecipientAuthority(context.Context, string) (RecipientAuthorityTarget, error)
}

// RecipientAuthorityResult is one UID authority lookup result aligned to the
// corresponding batch input UID.
type RecipientAuthorityResult struct {
	// Target is the exact UID authority fence when Err is nil.
	Target RecipientAuthorityTarget
	// Err reports a key-specific route failure without discarding aligned siblings.
	Err error
}

// BatchRecipientAuthorityResolver resolves authority targets for multiple recipient UIDs.
type BatchRecipientAuthorityResolver interface {
	// ResolveRecipientAuthorities returns one result per UID in input order. The
	// outer error is reserved for snapshot-wide or lifecycle failures. The
	// implementation must not retain the borrowed UID slice after return.
	ResolveRecipientAuthorities(context.Context, []string) ([]RecipientAuthorityResult, error)
}

// BatchRecipientAuthorityResolverInto is an optional allocation-reusing batch
// extension that writes aligned authority results into dst when its capacity
// suffices. The implementation must overwrite every slot in [0, len(uids)) and
// must not retain the borrowed UID slice after return.
type BatchRecipientAuthorityResolverInto interface {
	ResolveRecipientAuthoritiesInto(context.Context, []string, []RecipientAuthorityResult) ([]RecipientAuthorityResult, error)
}

// OnlineDeliveryEnqueuer accepts one bounded exact-target plan after
// recipient selection.
type OnlineDeliveryEnqueuer interface {
	// EnqueueRecipientDeliveryPlan transfers one bounded plan to Online Delivery.
	EnqueueRecipientDeliveryPlan(context.Context, onlinedelivery.RecipientDeliveryPlan) error
}

// PersistAfterEnqueuer accepts durable committed messages for plugin PersistAfter hooks.
type PersistAfterEnqueuer interface {
	// EnqueuePersistAfter queues one committed message for plugin side effects.
	EnqueuePersistAfter(context.Context, CommittedEnvelope)
}

// Options configures the local channel append group.
type Options struct {
	// CommandChannelSuffix selects command IDs; empty retains the legacy default.
	CommandChannelSuffix string
	// LocalNodeID is the node id allowed to own local channel authority state.
	LocalNodeID uint64
	// Appender owns blocking durable append for prepared channel messages.
	Appender Appender
	// MessageID allocates message ids for non-idempotent gateway-origin sends.
	MessageID MessageIDAllocator
	// Authorizer decides whether a send may enter the pending append queue.
	Authorizer Authorizer
	// Idempotency recovers successful sends before allocating a new message id.
	Idempotency IdempotencyStore
	// SenderFence validates sender-scoped fencing before authorization.
	SenderFence SenderFenceValidator
	// AuthorityShardCount is the number of channel-key lookup shards. Values <= 0 use one shard.
	AuthorityShardCount int
	// AdvancePoolSize bounds writer state-machine concurrency behind the dedicated non-blocking activation dispatcher. Values <= 0 use a conservative default; larger values are capped at the ants/v2 int32 capacity limit.
	AdvancePoolSize int
	// AdmissionCapacityPerShard bounds admitted-but-incomplete items per shard. Values <= 0 use a conservative bounded default.
	AdmissionCapacityPerShard int
	// ChannelBacklogHighWatermark bounds per-channel foreground append admission. Values <= 0 use a bounded default.
	ChannelBacklogHighWatermark int
	// PostCommitHandoffCapacity globally bounds append-bound messages across pending append, append execution, and required durable post-commit work. Admission reserves one slot before append so an acknowledged durable message is never dropped between append and post-commit scheduling. Values <= 0 derive a capacity from the foreground backlog and effect-pool batch throughput.
	PostCommitHandoffCapacity int
	// AppendInflightBatchesPerChannel bounds same-channel append batches in flight. Values <= 0 use the order-safe runtime default; values above one require an Appender that preserves same-channel request order.
	AppendInflightBatchesPerChannel int
	// InboxCoalesceWindow is the bounded delay a scheduled writer may wait to merge near-simultaneous same-channel submissions. A negative value disables coalescing; zero uses the runtime default.
	InboxCoalesceWindow time.Duration
	// InboxCoalesceMaxItems bounds logical send items collected during one coalescing wait. A negative value disables coalescing; zero uses the runtime default.
	InboxCoalesceMaxItems int
	// WriterIdleRetention keeps drained channel writers available for reuse before shard cleanup may reclaim them. Values <= 0 use a conservative default.
	WriterIdleRetention time.Duration
	// EffectPoolSize is the direct ants pool size used separately for blocking append calls and post-append recipient effects. Values <= 0 use a conservative default; larger values are capped at the ants/v2 int32 capacity limit.
	EffectPoolSize int
	// Observer receives non-fatal append observations.
	Observer AppendObserver
	// Subscribers pages channel subscribers for group-channel post-commit effects.
	Subscribers SubscriberSource
	// RecipientAuthorityResolver resolves each recipient UID to its recipient authority node.
	RecipientAuthorityResolver RecipientAuthorityResolver
	// OnlineDeliveryEnqueuer transfers canonical plans to Online Delivery.
	OnlineDeliveryEnqueuer OnlineDeliveryEnqueuer
	// PersistAfterEnqueuer queues durable committed messages for plugin PersistAfter side effects.
	PersistAfterEnqueuer PersistAfterEnqueuer
	// SubscriberScanPageSize bounds each group-channel subscriber scan page. Values <= 0 use a bounded default.
	SubscriberScanPageSize int
	// RecipientBatchSize bounds total recipients in one delivery plan. Values <= 0 use a bounded default.
	RecipientBatchSize int
	// Clock supplies runtime timestamps. Nil uses the system clock.
	Clock Clock
	// AgentGroupStates reads authoritative bounded AgentGroup (12) policy and member state.
	AgentGroupStates AgentGroupStateReader
	// AgentGroupTail scans recent committed tail records on cold/failover loop-guard rebuild.
	AgentGroupTail AgentGroupTailReader
	// SystemUIDs identifies internal system senders that are neutral to anti-loop counting.
	SystemUIDs AgentGroupSystemChecker
	// SystemDeviceID identifies trusted system devices that are neutral to anti-loop counting.
	SystemDeviceID string
	// AgentLoopAlerts receives rate-limited soft-freeze alerts (best effort, non-blocking).
	AgentLoopAlerts AgentLoopAlertObserver
	// AgentGroupMetrics records low-cardinality Prometheus counters for AgentGroup paths.
	AgentGroupMetrics AgentGroupMetricsObserver
}

type systemClock struct{}

func (systemClock) Now() time.Time {
	return time.Now()
}

func applyDefaults(opts Options) Options {
	if opts.AuthorityShardCount <= 0 {
		opts.AuthorityShardCount = defaultAuthorityShardCount
	}
	if opts.AdvancePoolSize <= 0 {
		opts.AdvancePoolSize = defaultAdvancePoolSize
	} else if opts.AdvancePoolSize > maxWorkerPoolSize {
		opts.AdvancePoolSize = maxWorkerPoolSize
	}
	if opts.AdmissionCapacityPerShard <= 0 {
		opts.AdmissionCapacityPerShard = defaultAdmissionCapacityPerShard
	}
	if opts.ChannelBacklogHighWatermark <= 0 {
		opts.ChannelBacklogHighWatermark = defaultChannelBacklogHighWatermark
	}
	if opts.AppendInflightBatchesPerChannel <= 0 {
		opts.AppendInflightBatchesPerChannel = defaultAppendInflightBatchesPerChannel
	}
	if opts.InboxCoalesceWindow < 0 || opts.InboxCoalesceMaxItems < 0 {
		opts.InboxCoalesceWindow = 0
		opts.InboxCoalesceMaxItems = 0
	} else {
		if opts.InboxCoalesceWindow == 0 {
			opts.InboxCoalesceWindow = defaultInboxCoalesceWindow
		}
		if opts.InboxCoalesceMaxItems == 0 {
			opts.InboxCoalesceMaxItems = defaultInboxCoalesceMaxItems
		}
	}
	if opts.WriterIdleRetention <= 0 {
		opts.WriterIdleRetention = defaultWriterIdleRetention
	}
	if opts.EffectPoolSize <= 0 {
		opts.EffectPoolSize = defaultEffectPoolSize
	} else if opts.EffectPoolSize > maxWorkerPoolSize {
		opts.EffectPoolSize = maxWorkerPoolSize
	}
	if opts.PostCommitHandoffCapacity <= 0 {
		maxInt := int(^uint(0) >> 1)
		if opts.EffectPoolSize > maxInt/commitBatchMaxEvents {
			opts.PostCommitHandoffCapacity = maxInt
		} else {
			opts.PostCommitHandoffCapacity = opts.EffectPoolSize * commitBatchMaxEvents
		}
		if opts.PostCommitHandoffCapacity < opts.ChannelBacklogHighWatermark {
			opts.PostCommitHandoffCapacity = opts.ChannelBacklogHighWatermark
		}
	}
	if opts.SubscriberScanPageSize <= 0 {
		opts.SubscriberScanPageSize = defaultSubscriberScanPageSize
	}
	if opts.RecipientBatchSize <= 0 {
		opts.RecipientBatchSize = defaultRecipientBatchSize
	}
	if opts.Authorizer == nil {
		opts.Authorizer = allowAllAuthorizer{}
	}
	if opts.Clock == nil {
		opts.Clock = systemClock{}
	}
	return opts
}

func preparePortsFromOptions(opts Options) preparePorts {
	return preparePorts{
		commandChannels: runtimechannelid.CommandCodec{Suffix: opts.CommandChannelSuffix},
		messageID:       opts.MessageID,
		authorizer:      opts.Authorizer,
		idempotency:     opts.Idempotency,
		senderFence:     opts.SenderFence,
		clock:           opts.Clock,
	}
}

func appendPortsFromOptions(opts Options) appendPorts {
	payloadLeaseAppender, _ := opts.Appender.(PayloadLeaseAppender)
	return appendPorts{
		commandChannels:      runtimechannelid.CommandCodec{Suffix: opts.CommandChannelSuffix},
		appender:             opts.Appender,
		idempotency:          opts.Idempotency,
		observer:             opts.Observer,
		clock:                opts.Clock,
		agentGroupStates:     opts.AgentGroupStates,
		agentGroupTail:       opts.AgentGroupTail,
		systemUIDs:           opts.SystemUIDs,
		systemDeviceID:       opts.SystemDeviceID,
		agentLoopAlerts:      opts.AgentLoopAlerts,
		agentGroupMetrics:    opts.AgentGroupMetrics,
		payloadLeaseAppender: payloadLeaseAppender,
	}
}

func commitPortsFromOptions(opts Options) commitPorts {
	supportsPayloadLease := true
	if opts.PersistAfterEnqueuer != nil {
		nr, ok := opts.PersistAfterEnqueuer.(NonRetainingPersistAfterPayload)
		if !ok || !nr.DoesNotRetainPersistAfterPayload() {
			supportsPayloadLease = false
		}
	}
	if opts.OnlineDeliveryEnqueuer != nil {
		nr, ok := opts.OnlineDeliveryEnqueuer.(NonRetainingDeliveryPayloadEnqueuer)
		if !ok || !nr.ReleasesDeliveryPlans() || !nr.ReleasesDeliveryPayloads() {
			supportsPayloadLease = false
		}
	}
	return commitPorts{
		commandChannels:            runtimechannelid.CommandCodec{Suffix: opts.CommandChannelSuffix},
		subscribers:                opts.Subscribers,
		recipientAuthorityResolver: opts.RecipientAuthorityResolver,
		deliveryEnqueuer:           opts.OnlineDeliveryEnqueuer,
		persistAfter:               opts.PersistAfterEnqueuer,
		subscriberPageSize:         opts.SubscriberScanPageSize,
		recipientBatchSize:         opts.RecipientBatchSize,
		observer:                   opts.Observer,
		agentGroupStates:           opts.AgentGroupStates,
		systemUIDs:                 opts.SystemUIDs,
		agentGroupMetrics:          opts.AgentGroupMetrics,
		supportsPayloadLease:       supportsPayloadLease,
	}
}

func stateLimitsFromOptions(opts Options) channelStateLimits {
	return channelStateLimits{
		pendingItemHighWatermark: opts.ChannelBacklogHighWatermark,
		appendInflightLimit:      opts.AppendInflightBatchesPerChannel,
	}
}
