package message

import (
	"context"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
)

// Options configures the message usecase.
type Options struct {
	// PermissionObserver reports bounded policy planning and evaluation.
	PermissionObserver PermissionObserver
	// Updates owns durable payload replacements and edit progress.
	Updates UpdateStore
	// ContentEpoch changes after a successful cluster restore.
	ContentEpoch func(context.Context) (uint64, error)
	// UpdateHints and UpdateSubscribers support bounded post-commit notification.
	UpdateHints       UpdateHintSender
	UpdateSubscribers UpdateSubscribers
	// UpdateCommitted schedules body-free work after durable success; it must not block on delivery.
	UpdateCommitted func(metadb.MessageUpdate)
	// CommandChannelSuffix selects command IDs; empty retains the legacy default.
	CommandChannelSuffix string
	// Submitter owns channel-authority send routing and append admission.
	Submitter Submitter
	// BatchAdmission optionally separates prepared admission from durable completion.
	BatchAdmission BatchAdmission
	// LookupReader executes authority-fenced indexed reads for exact message queries.
	LookupReader CommittedMessageReader
	// Reader owns compatible channel message sync reads.
	Reader ChannelMessageReader
	// PersistedReader supplies disk-only conversation previews; never falls back to Reader.
	PersistedReader ChannelMessageBatchReader
	// Memberships authorizes ordinary message pulls and supplies visibility floors.
	Memberships SyncMembershipStore
	// ChannelState rejects terminally disbanded channels during ordinary pulls.
	ChannelState SyncChannelStateStore
	// EventNotifications and EventSubscribers deliver accepted public stream events.
	EventNotifications EventNotificationSender
	EventSubscribers   UpdateSubscribers
	// EventNotificationResult observes incomplete fanout without publishing identities.
	EventNotificationResult func(error)
	// AgentGroupReader reads authoritative AgentGroup (12) state and orthogonal member attributes.
	AgentGroupReader AgentGroupReader
	// StreamFinishOffline dispatches Presence-confirmed offline AgentGroup stream.finish wakeups.
	StreamFinishOffline StreamFinishOfflineDispatcher
	// AgentGroupStreamFinishObserver records low-cardinality stream.finish wakeup outcomes.
	AgentGroupStreamFinishObserver func(outcome string, count int)
	// EventStore owns durable message event projection reads and writes.
	EventStore MessageEventStore
	// ThreadSummaries supplies non-activating persisted thread summary reads.
	ThreadSummaries ThreadSummaryStore
	// PermissionStore provides authoritative membership and channel reads for send authorization.
	// SendBatch may call it concurrently for independent items.
	PermissionStore PermissionStore
	// PermissionBatchStore optionally groups raw permission facts by authority.
	// Mandatory sending restrictions always use this fresh batch path.
	PermissionBatchStore PermissionBatchStore
	// PersonDirectory establishes both UID-owned memberships before the first
	// persistent ordinary append to a canonical person channel.
	PersonDirectory PersonDirectoryEnsurer
	// SendHook optionally mutates or rejects permission-accepted sends before append admission.
	SendHook SendHook
	// BeforeSendWebhook evaluates final payloads independently of plugin skip controls.
	BeforeSendWebhook *BeforeSendWebhook
	// SystemUIDs identifies internal system senders that bypass business permissions.
	SystemUIDs SystemUIDChecker
	// PersonWhitelistEnabled enables receiver-side personal allowlist checks.
	PersonWhitelistEnabled bool
	// SystemDeviceID identifies trusted system-device sessions after SendBan passes.
	SystemDeviceID string
	// PermissionCacheTTL caches auxiliary membership facts only; send bans and
	// terminal source-channel state always use fresh authority. Zero disables caching.
	PermissionCacheTTL time.Duration
	// Now supplies wall time for permission cache expiry.
	Now func() time.Time
	// SendBatchObserver receives bounded stage timing without entry-specific details.
	SendBatchObserver SendBatchObserver
}

// App is a thin message facade over channel append submission and sync reads.
type App struct {
	permissionObserver PermissionObserver
	updates            UpdateStore
	contentEpoch       func(context.Context) (uint64, error)
	updateHints        UpdateHintSender
	updateSubscribers  UpdateSubscribers
	updateCommitted    func(metadb.MessageUpdate)
	// commandChannels applies the deployment suffix without process-global state.
	commandChannels                runtimechannelid.CommandCodec
	submitter                      Submitter
	batchAdmission                 BatchAdmission
	batchAdmissionReleasesContexts bool
	reader                         ChannelMessageReader
	persistedReader                ChannelMessageBatchReader
	lookupReader                   CommittedMessageReader
	memberships                    SyncMembershipStore
	channelState                   SyncChannelStateStore
	eventStore                     MessageEventStore
	eventNotifications             EventNotificationSender
	eventSubscribers               UpdateSubscribers
	eventNotificationResult        func(error)
	agentGroupReader               AgentGroupReader
	agentGroupMemberReader         agentGroupMemberReader
	streamFinishOffline            StreamFinishOfflineDispatcher
	streamFinishObserver           func(outcome string, count int)
	// eventNotificationSlots caps active request-owned fanouts; there is no waiting queue.
	eventNotificationSlots chan struct{}
	threadSummaries        ThreadSummaryStore
	threadRoots            *threadRootCache
	memberListIDs          *memberListIDCache
	permissions            PermissionStore
	// permissionBatch performs one authoritative, batch-scoped metadata read
	// including mandatory policies regardless of the auxiliary cache TTL.
	permissionBatch PermissionBatchStore
	// permissionAuthority bypasses the optional cache for user and channel policy.
	permissionAuthority    PermissionStore
	personDirectory        PersonDirectoryEnsurer
	sendHook               SendHook
	beforeSendWebhook      *BeforeSendWebhook
	systemUIDs             SystemUIDChecker
	personWhitelistEnabled bool
	systemDeviceID         string
	now                    func() time.Time
	sendBatchObserver      SendBatchObserver
	// deadlinePool recycles deadline timers scoped to this App instance.
	// Stored as a pointer because internal policy evaluators shallow-copy App.
	deadlinePool *sendDeadlinePool
}

// New creates a message App.
func New(opts Options) *App {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	permissions := newPermissionCache(opts.PermissionStore, opts.PermissionCacheTTL, opts.Now)
	permissionBatch := opts.PermissionBatchStore
	agReader := opts.AgentGroupReader
	if agReader == nil {
		if r, ok := opts.PermissionStore.(AgentGroupReader); ok {
			agReader = r
		}
	}
	var agMemberReader agentGroupMemberReader
	if agReader != nil {
		agMemberReader = agReader
	}
	batchAdmissionReleasesContexts := false
	if ephemeral, ok := opts.BatchAdmission.(ephemeralContextBatchAdmission); ok && ephemeral.ReleasesItemContextsBeforeCallback() {
		batchAdmissionReleasesContexts = true
	}
	return &App{
		permissionObserver: opts.PermissionObserver,
		updates:            opts.Updates,
		contentEpoch:       opts.ContentEpoch,
		updateHints:        opts.UpdateHints, updateSubscribers: opts.UpdateSubscribers,
		updateCommitted:                opts.UpdateCommitted,
		commandChannels:                runtimechannelid.CommandCodec{Suffix: opts.CommandChannelSuffix},
		submitter:                      opts.Submitter,
		batchAdmission:                 opts.BatchAdmission,
		batchAdmissionReleasesContexts: batchAdmissionReleasesContexts,
		reader:                         opts.Reader,
		persistedReader:                opts.PersistedReader,
		lookupReader:                   opts.LookupReader,
		memberships:                    opts.Memberships,
		channelState:                   opts.ChannelState,
		eventStore:                     opts.EventStore,
		eventNotifications:             opts.EventNotifications,
		eventSubscribers:               opts.EventSubscribers,
		eventNotificationResult:        opts.EventNotificationResult,
		agentGroupReader:               agReader,
		agentGroupMemberReader:         agMemberReader,
		streamFinishOffline:            opts.StreamFinishOffline,
		streamFinishObserver:           opts.AgentGroupStreamFinishObserver,
		eventNotificationSlots:         make(chan struct{}, 4),
		threadSummaries:                opts.ThreadSummaries,
		threadRoots:                    newThreadRootCache(),
		memberListIDs:                  newMemberListIDCache(),
		permissions:                    permissions,
		permissionBatch:                permissionBatch,
		permissionAuthority:            opts.PermissionStore,
		personDirectory:                opts.PersonDirectory,
		sendHook:                       opts.SendHook,
		beforeSendWebhook:              opts.BeforeSendWebhook,
		systemUIDs:                     opts.SystemUIDs,
		personWhitelistEnabled:         opts.PersonWhitelistEnabled,
		systemDeviceID:                 opts.SystemDeviceID,
		now:                            opts.Now,
		sendBatchObserver:              opts.SendBatchObserver,
		deadlinePool:                   &sendDeadlinePool{},
	}
}

// SendBatchStageObservation describes one low-cardinality SendBatch stage.
type SendBatchStageObservation struct {
	// Stage is permission, pre_append, or submitter.
	Stage string
	// Result is ok or error.
	Result string
	// Items is the number of input items owned by the stage.
	Items int
	// Duration is the synchronous stage latency.
	Duration time.Duration
}

// SendBatchObserver receives entry-agnostic SendBatch stage observations.
type SendBatchObserver interface {
	// ObserveMessageSendBatchStage records one bounded stage observation.
	ObserveMessageSendBatchStage(SendBatchStageObservation)
}

// SyncMembershipStore reads UID-owned ordinary membership state for message pulls.
// Implementations must support concurrent reads and honor context cancellation.
type SyncMembershipStore interface {
	GetUserChannelMembership(ctx context.Context, uid, channelID string, channelType int64) (metadb.UserChannelMembership, bool, error)
}

// SyncChannelStateStore reads terminal channel business state for message pull.
// Implementations must support concurrent reads and honor context cancellation.
type SyncChannelStateStore interface {
	GetChannelForMessagePull(ctx context.Context, channelID string, channelType int64) (metadb.Channel, error)
}

// SyncMembershipReadResult preserves one authoritative membership lookup, including absence.
type SyncMembershipReadResult struct {
	Membership metadb.UserChannelMembership
	Found      bool
	Err        error
}

// SyncMembershipBatchStore reads a bounded UID-owned batch in input order.
// Errors must not be represented as missing memberships.
type SyncMembershipBatchStore interface {
	GetUserChannelMemberships(context.Context, string, []ChannelID) ([]SyncMembershipReadResult, error)
}

// SyncChannelStateReadResult preserves authoritative terminal state or its read error.
type SyncChannelStateReadResult struct {
	Channel metadb.Channel
	Err     error
}

// SyncChannelStateBatchStore reads bounded channel state without a permission cache.
type SyncChannelStateBatchStore interface {
	GetChannelsForMessagePull(context.Context, []ChannelID) ([]SyncChannelStateReadResult, error)
}

// ResetAfterRestore invalidates optional read-through authorization results so
// the restored membership and channel metadata are authoritative immediately.
func (a *App) ResetAfterRestore() {
	if a == nil {
		return
	}
	if cache, ok := a.permissions.(*permissionCache); ok {
		cache.resetAfterRestore()
	}
}

// PermissionStore provides authoritative membership and channel reads for send
// authorization. Implementations must support concurrent calls.
type PermissionStore interface {
	GetChannelForPermission(ctx context.Context, channelID string, channelType int64) (metadb.Channel, error)
	ContainsChannelSubscriber(ctx context.Context, channelID string, channelType int64, uid string) (bool, error)
	HasChannelSubscribers(ctx context.Context, channelID string, channelType int64) (bool, error)
}

// PermissionReadKind identifies one raw authorization fact. The usecase keeps
// policy evaluation local and asks infrastructure only for authoritative data.
type PermissionReadKind uint8

const (
	PermissionReadChannel PermissionReadKind = iota + 1
	PermissionReadSubscriberContains
	PermissionReadSubscriberHasAny
	// PermissionReadUserSendPolicy reads UID-owned policy without credentials.
	PermissionReadUserSendPolicy
	// PermissionReadAgentGroupMember reads orthogonal AgentGroup (12) member attributes fresh from Slot authority.
	PermissionReadAgentGroupMember
)

// PermissionRead describes one channel-owned authorization metadata lookup.
type PermissionRead struct {
	Kind        PermissionReadKind
	ChannelID   string
	ChannelType int64
	UID         string
}

// PermissionReadResult is aligned with one PermissionRead.
type PermissionReadResult struct {
	PersonDirectoryFence metadb.PersonDirectoryAppendFence
	UserPolicy           metadb.SendBanResult
	Channel              metadb.Channel
	AgentMember          metadb.AgentGroupMember
	Found                bool
	Value                bool
	Err                  error
}

// PermissionBatchStore reads independent permission facts through a bounded
// authoritative batch while preserving result alignment.
type PermissionBatchStore interface {
	ReadPermissionsBatch(context.Context, []PermissionRead) []PermissionReadResult
}

// PersonDirectoryEnsurer waits for both UID discovery memberships and the
// current source generation's durable Ready state before ordinary person append.
type PersonDirectoryEnsurer interface {
	AdmitPersonChannelDirectory(ctx context.Context, channelID string, channelType int64) error
}

// PersonDirectoryAdmission identifies one canonical person directory whose
// durable preparation must complete before its SEND can proceed.
type PersonDirectoryAdmission struct {
	Context     context.Context
	ChannelID   string
	ChannelType int64
	// ChannelFact is the authoritative channel read already used by this
	// SEND's permission decision. It is request-scoped and must never be
	// retained as a cross-request readiness proof.
	ChannelFact *PersonDirectoryChannelFact
}

// PersonDirectoryChannelFact carries one request-scoped authoritative channel
// observation from permission evaluation into directory admission.
type PersonDirectoryChannelFact struct {
	PersonDirectoryFence metadb.PersonDirectoryAppendFence
	Found                bool
	Channel              metadb.Channel
}

// PersonDirectoryBatchEnsurer admits one bounded wave and preserves exact
// result alignment without creating caller-owned goroutines per channel.
type PersonDirectoryBatchEnsurer interface {
	AdmitPersonChannelDirectories([]PersonDirectoryAdmission) []error
}

// PersonDirectoryAdmissionOutcome is one result in a completed durable wave.
type PersonDirectoryAdmissionOutcome struct {
	PersonDirectoryFence metadb.PersonDirectoryAppendFence
	Index                int
	Err                  error
}

// PersonDirectoryWaveEnsurer emits serialized waves as independently sealed
// durable batches finish, then returns only after every admission is final.
type PersonDirectoryWaveEnsurer interface {
	AdmitPersonChannelDirectoryWaves([]PersonDirectoryAdmission, func([]PersonDirectoryAdmissionOutcome))
}

// PersonDirectorySingleEnsurer admits one person channel directly without
// batch slice, wave callback, or reflect.Select allocations.
type PersonDirectorySingleEnsurer interface {
	AdmitSinglePersonChannelDirectory(ctx context.Context, channelID string, channelType int64, hasFact bool, fact PersonDirectoryChannelFact) (metadb.PersonDirectoryAppendFence, error)
}

// SystemUIDChecker identifies internal system senders that bypass business permissions.
type SystemUIDChecker interface {
	IsSystemUID(uid string) bool
}
