package management

import (
	"context"
	"fmt"
	"sort"
	"time"

	opscontract "github.com/WuKongIM/WuKongIM/internal/contracts/opsmcp"
	"github.com/WuKongIM/WuKongIM/internal/observability/diagnostics"
	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	controller "github.com/WuKongIM/WuKongIM/pkg/controller"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
)

const controllerRaftHealthUnknown = "unknown"

// ControlSnapshotReader exposes the cluster control snapshot used by manager read models.
type ControlSnapshotReader interface {
	// NodeID returns the local cluster node ID.
	NodeID() uint64
	// LocalControlSnapshot returns the latest locally visible cluster control snapshot.
	LocalControlSnapshot(context.Context) (control.Snapshot, error)
}

// RuntimeSummaryReader reads local or remote node runtime counters for manager inventory.
type RuntimeSummaryReader interface {
	// NodeRuntimeSummary returns online and gateway counters for one cluster node.
	NodeRuntimeSummary(ctx context.Context, nodeID uint64) (NodeRuntimeSummary, error)
}

// NodeLifecycleWriter submits cluster-authoritative node lifecycle mutations.
type NodeLifecycleWriter interface {
	// JoinNode submits a data-node join request to the control writer.
	JoinNode(context.Context, control.JoinNodeRequest) (control.JoinNodeResult, error)
	// ActivateNode submits a node activation request to the control writer.
	ActivateNode(context.Context, control.ActivateNodeRequest) (control.ActivateNodeResult, error)
	// MarkNodeLeaving submits a node leaving request to the control writer.
	MarkNodeLeaving(context.Context, control.MarkNodeLeavingRequest) (control.MarkNodeLeavingResult, error)
	// MarkNodeRemoved submits a node removed request to the control writer.
	MarkNodeRemoved(context.Context, control.MarkNodeRemovedRequest) (control.MarkNodeRemovedResult, error)
}

// ControllerVoterPromoter submits cluster-authoritative Controller voter promotion writes.
type ControllerVoterPromoter interface {
	PromoteControllerVoter(context.Context, control.PromoteControllerVoterRequest) (control.PromoteControllerVoterResult, error)
}

// ControllerVoterReadinessReader reads target readiness before Controller voter promotion.
type ControllerVoterReadinessReader interface {
	ControllerVoterReadiness(context.Context, uint64) (ControllerVoterReadiness, error)
}

// ControllerVoterPreparer prepares a target node and may return best-effort local Controller Raft status.
type ControllerVoterPreparer interface {
	PrepareControllerVoter(context.Context, PrepareControllerVoterRequest) (PrepareControllerVoterResponse, error)
}

// NodeReadinessReader reads app-local readiness for activation gates.
type NodeReadinessReader interface {
	// NodeReadiness returns the selected node's activation readiness view.
	NodeReadiness(context.Context, uint64) (NodeReadiness, error)
}

// DiagnosticsReader reads node-local diagnostics events through an entry-agnostic adapter.
type DiagnosticsReader interface {
	// QueryNodeDiagnostics returns retained diagnostics events from one cluster node.
	QueryNodeDiagnostics(ctx context.Context, nodeID uint64, query diagnostics.Query) (diagnostics.QueryResult, error)
}

// DiagnosticsTrackingOperator mutates node-local diagnostics tracking rules through manager fanout.
type DiagnosticsTrackingOperator interface {
	// AddNodeDiagnosticsTrackingRule installs a runtime diagnostics tracking rule on one node.
	AddNodeDiagnosticsTrackingRule(ctx context.Context, nodeID uint64, input diagnostics.TrackingRuleInput) (diagnostics.TrackingRule, error)
	// ListNodeDiagnosticsTrackingRules returns active runtime diagnostics tracking rules from one node.
	ListNodeDiagnosticsTrackingRules(ctx context.Context, nodeID uint64) ([]diagnostics.TrackingRule, error)
	// DeleteNodeDiagnosticsTrackingRule removes a runtime diagnostics tracking rule from one node.
	DeleteNodeDiagnosticsTrackingRule(ctx context.Context, nodeID uint64, ruleID string) error
}

// ScaleInStatusObserver observes completed scale-in status projections.
type ScaleInStatusObserver interface {
	// ObserveScaleInStatus observes one scale-in status response after construction.
	ObserveScaleInStatus(NodeScaleInStatusResponse)
}

// NodeLifecycleAttemptObserver observes node lifecycle write attempts.
type NodeLifecycleAttemptObserver interface {
	// ObserveNodeLifecycleAttempt observes one lifecycle operation attempt with a bounded result class.
	ObserveNodeLifecycleAttempt(operation, result string)
}

// ControllerVoterPromotionObserver observes Controller voter promotion attempts and phases.
type ControllerVoterPromotionObserver interface {
	// ObserveControllerVoterPromotionAttempt observes one promotion attempt result.
	ObserveControllerVoterPromotionAttempt(result string)
	// ObserveControllerVoterPromotionBlocker observes one bounded promotion blocker reason.
	ObserveControllerVoterPromotionBlocker(reason string)
	// ObserveControllerVoterPromotionPhase observes one promotion phase duration.
	ObserveControllerVoterPromotionPhase(phase string, duration time.Duration)
}

// ControllerRaftStatusObserver observes Controller Raft status collection.
type ControllerRaftStatusObserver interface {
	// ObserveControllerRaftStatus observes one successfully collected Controller Raft status.
	ObserveControllerRaftStatus(ControllerRaftStatus)
}

// OpsMCPStateWriter commits bounded embedded operations MCP desired state.
type OpsMCPStateWriter interface {
	// ReplaceOpsMCPState writes one globally revision-fenced replacement.
	ReplaceOpsMCPState(context.Context, uint64, controller.OpsMCPState) error
}

// OpsMCPAuditReader reads bounded non-secret MCP audit summaries.
type OpsMCPAuditReader interface {
	// RecentAudits returns newest-first entries from the configured audit scope.
	RecentAudits(context.Context, int) ([]opscontract.AuditEntry, error)
}

// Options configures the manager management usecase.
type Options struct {
	// CommandChannelSuffix identifies internal command channels excluded from business operations.
	CommandChannelSuffix string
	// Cluster reads cluster control state.
	Cluster ControlSnapshotReader
	// NodeConfig reads selected-node redacted effective startup configuration.
	NodeConfig NodeConfigReader
	// RuntimeSummary reads node runtime counters for the manager node list.
	RuntimeSummary RuntimeSummaryReader
	// GatewayDrain mutates gateway admission drain mode locally or remotely.
	GatewayDrain GatewayDrainWriter
	// NodeLifecycle submits cluster-authoritative node join, activation, and leaving requests.
	NodeLifecycle NodeLifecycleWriter
	// ControllerVoterPromoter submits cluster-authoritative Controller voter promotion writes.
	ControllerVoterPromoter ControllerVoterPromoter
	// ControllerVoterReadiness reads selected-node readiness before Controller voter promotion.
	ControllerVoterReadiness ControllerVoterReadinessReader
	// ControllerVoterPreparer prepares a target node and may return best-effort local Controller Raft status.
	ControllerVoterPreparer ControllerVoterPreparer
	// NodeReadiness reads selected-node readiness before activation writes.
	NodeReadiness NodeReadinessReader
	// Diagnostics reads local or remote node diagnostics events for manager aggregations.
	Diagnostics DiagnosticsReader
	// DiagnosticsTracking mutates local or remote runtime diagnostics tracking rules.
	DiagnosticsTracking DiagnosticsTrackingOperator
	// ScaleInStatusObserver observes generated scale-in safety statuses.
	ScaleInStatusObserver ScaleInStatusObserver
	// NodeLifecycleAttemptObserver observes lifecycle write attempts for metrics.
	NodeLifecycleAttemptObserver NodeLifecycleAttemptObserver
	// ControllerVoterPromotionObserver observes Controller voter promotion attempts for metrics.
	ControllerVoterPromotionObserver ControllerVoterPromotionObserver
	// ControllerRaftStatusObserver observes Controller Raft status collection for metrics.
	ControllerRaftStatusObserver ControllerRaftStatusObserver
	// ChannelRuntimeMeta scans channel runtime metadata for cluster channel pages.
	ChannelRuntimeMeta ChannelRuntimeMetaReader
	// ChannelRuntimeMetaPoint reads one exact channel runtime row without scanning.
	ChannelRuntimeMetaPoint ChannelRuntimeMetaPointReader
	// ChannelObservations reads Leader residency and committed tails without activation.
	ChannelObservations ChannelObserver
	// ChannelMigration creates and reads Channel migration tasks.
	ChannelMigration ChannelMigrationStore
	// ChannelBusinessReader scans durable channel metadata for manager channel pages.
	ChannelBusinessReader ChannelBusinessReader
	// ChannelBusinessOperator reads and mutates authoritative business channel state.
	ChannelBusinessOperator ChannelBusinessOperator
	// AgentGroupOperator reads and mutates AgentGroup (12) policies and orthogonal member attributes.
	AgentGroupOperator AgentGroupOperator
	// AgentGroupTail performs bounded non-activating committed tail reads for anti-loop guard inspection.
	AgentGroupTail channelappend.AgentGroupTailReader
	// AgentGroupSystemUIDs identifies system UIDs excluded from anti-loop consecutive turn counts.
	AgentGroupSystemUIDs channelappend.AgentGroupSystemChecker
	// RemoteBusinessChannels reads manager channel pages from peer nodes.
	RemoteBusinessChannels RemoteBusinessChannelReader
	// Users scans durable UID and device metadata for manager user pages.
	Users UserReader
	// UserOperator applies user mutations reused by manager actions.
	UserOperator UserOperator
	// UserPresence reads authoritative online routes for user summaries.
	UserPresence UserPresenceDirectory
	// UserActions applies owner-route actions for manager force-offline requests.
	UserActions UserRouteActionDispatcher
	// SystemUsers lists and mutates persisted system UID rows.
	SystemUsers SystemUserOperator
	// Conversations syncs UID-owned recent conversations for manager pages.
	Conversations ConversationLister
	// Messages reads committed channel messages for manager pages.
	Messages MessageReader
	// LatestMessages reads cluster-wide newest messages for manager pages.
	LatestMessages LatestMessageReader
	// MessageRetention advances channel message retention boundaries.
	MessageRetention MessageRetentionOperator
	// Connections reads owner-local gateway session snapshots for manager connection pages.
	Connections ConnectionReader
	// RemoteConnections reads owner-local gateway session snapshots from peer nodes.
	RemoteConnections RemoteConnectionReader
	// Plugins reads node-local plugin runtime snapshots for manager plugin pages.
	Plugins PluginReader
	// RemotePlugins reads node-local plugin runtime snapshots from peer nodes.
	RemotePlugins RemotePluginReader
	// PluginBindings reads and mutates cluster-authoritative UID plugin bindings.
	PluginBindings PluginBindingStore
	// Logs reads node-local distributed Raft log pages.
	Logs LogReader
	// SlotRaft runs node-local Slot Raft compaction operations.
	SlotRaft SlotRaftOperator
	// LeaderTransfer submits Controller-backed Slot leader transfer intents.
	LeaderTransfer SlotLeaderTransferWriter
	// SlotReplicaMove submits Controller-backed staged Slot replica move intents.
	SlotReplicaMove SlotReplicaMoveWriter
	// SlotRuntimeStatus reads the live Slot Raft status used to validate transfers and summarize node leadership.
	SlotRuntimeStatus SlotRuntimeStatusReader
	// ControllerRaft runs node-local Controller Raft status and compaction operations.
	ControllerRaft ControllerRaftOperator
	// ControllerTaskAudit reads retained Controller task audit history.
	ControllerTaskAudit ControllerTaskAuditReader
	// ApplicationLogs reads selected-node ordinary application log pages.
	ApplicationLogs ApplicationLogReader
	// DBInspect runs read-only node-local DB inspect queries.
	DBInspect DBInspectReader
	// RemoteDBInspect runs read-only DB inspect queries on peer nodes.
	RemoteDBInspect RemoteDBInspectReader
	// OpsMCP commits embedded operations MCP desired state.
	OpsMCP OpsMCPStateWriter
	// OpsMCPAudit reads bounded MCP audit summaries.
	OpsMCPAudit OpsMCPAuditReader
	// Now returns timestamps for generated read models.
	Now func() time.Time
}

// nodeManagementDeps groups node lifecycle and diagnostics ports.
type nodeManagementDeps struct {
	// cluster reads the local control snapshot and node identity.
	cluster ControlSnapshotReader
	// nodeConfig reads redacted effective startup configuration.
	nodeConfig NodeConfigReader
	// runtimeSummary reads node-local runtime counters.
	runtimeSummary RuntimeSummaryReader
	// gatewayDrain changes node-local gateway admission mode.
	gatewayDrain GatewayDrainWriter
	// nodeLifecycle submits durable node lifecycle changes.
	nodeLifecycle NodeLifecycleWriter
	// controllerVoterPromoter submits Controller voter promotion changes.
	controllerVoterPromoter ControllerVoterPromoter
	// controllerVoterReadiness reads target promotion readiness.
	controllerVoterReadiness ControllerVoterReadinessReader
	// controllerVoterPreparer prepares a target Controller voter.
	controllerVoterPreparer ControllerVoterPreparer
	// nodeReadiness reads activation readiness.
	nodeReadiness NodeReadinessReader
	// diagnostics reads node-local diagnostic events.
	diagnostics DiagnosticsReader
	// diagnosticsTracking mutates diagnostic tracking rules.
	diagnosticsTracking DiagnosticsTrackingOperator
	// scaleInStatusObserver observes completed scale-in projections.
	scaleInStatusObserver ScaleInStatusObserver
	// lifecycleAttempts observes node lifecycle write attempts.
	lifecycleAttempts NodeLifecycleAttemptObserver
	// controllerVoterPromotion observes voter promotion attempts.
	controllerVoterPromotion ControllerVoterPromotionObserver
	// controllerRaftStatusObserver observes collected Controller status.
	controllerRaftStatusObserver ControllerRaftStatusObserver
}

// channelManagementDeps groups channel inventory and migration ports.
type channelManagementDeps struct {
	// channelRuntimeMeta reads channel runtime metadata.
	channelRuntimeMeta ChannelRuntimeMetaReader
	// channelRuntimeMetaPoint reads one exact channel runtime row.
	channelRuntimeMetaPoint ChannelRuntimeMetaPointReader
	// channelObservations is the bounded non-activating runtime observation port.
	channelObservations ChannelObserver
	// channelMigration stores channel migration tasks.
	channelMigration ChannelMigrationStore
	// channelBusinessReader reads durable channel business metadata.
	channelBusinessReader ChannelBusinessReader
	// channelBusinessOperator reads and mutates one business channel and its member sets.
	channelBusinessOperator ChannelBusinessOperator
	// agentGroupOperator reads and mutates AgentGroup (12) policies and member attributes.
	agentGroupOperator AgentGroupOperator
	// agentGroupTail performs bounded non-activating committed tail reads for anti-loop inspection.
	agentGroupTail channelappend.AgentGroupTailReader
	// agentGroupSystemUIDs identifies system UIDs excluded from anti-loop turn counting.
	agentGroupSystemUIDs channelappend.AgentGroupSystemChecker
	// remoteBusinessChannels reads channel pages from peer nodes.
	remoteBusinessChannels RemoteBusinessChannelReader
}

// userManagementDeps groups user, presence, and connection ports.
type userManagementDeps struct {
	// users reads durable user and device metadata.
	users UserReader
	// userOperator applies user mutations.
	userOperator UserOperator
	// userPresence reads authoritative user routes.
	userPresence UserPresenceDirectory
	// userActions dispatches owner-route actions.
	userActions UserRouteActionDispatcher
	// systemUsers reads and mutates system UID rows.
	systemUsers SystemUserOperator
	// connections reads owner-local gateway sessions.
	connections ConnectionReader
	// remoteConnections reads gateway sessions from peer nodes.
	remoteConnections RemoteConnectionReader
}

// messageManagementDeps groups conversation, message, and retention ports.
type messageManagementDeps struct {
	// conversations constructs recent conversation views from memberships.
	conversations ConversationLister
	// messages reads committed channel messages.
	messages MessageReader
	// latestMessages reads cluster-wide newest messages.
	latestMessages LatestMessageReader
	// messageRetention advances message retention boundaries.
	messageRetention MessageRetentionOperator
}

// operationsManagementDeps groups operational plugin, Raft, log, and DB ports.
type operationsManagementDeps struct {
	// plugins reads node-local plugin runtime snapshots.
	plugins PluginReader
	// remotePlugins reads plugin runtime snapshots from peer nodes.
	remotePlugins RemotePluginReader
	// pluginBindings reads and mutates UID plugin bindings.
	pluginBindings PluginBindingStore
	// logs reads distributed Raft log pages.
	logs LogReader
	// slotRaft runs node-local Slot Raft operations.
	slotRaft SlotRaftOperator
	// leaderTransfer submits Slot leader transfer intents.
	leaderTransfer SlotLeaderTransferWriter
	// slotReplicaMove submits staged Slot replica move intents.
	slotReplicaMove SlotReplicaMoveWriter
	// slotRuntimeStatus reads live Slot Raft status.
	slotRuntimeStatus SlotRuntimeStatusReader
	// controllerRaft runs node-local Controller Raft operations.
	controllerRaft ControllerRaftOperator
	// controllerTaskAudit reads retained Controller task history.
	controllerTaskAudit ControllerTaskAuditReader
	// applicationLogs reads ordinary application log pages.
	applicationLogs ApplicationLogReader
	// dbInspect runs local read-only database inspection.
	dbInspect DBInspectReader
	// remoteDBInspect runs database inspection on peer nodes.
	remoteDBInspect RemoteDBInspectReader
	// opsMCP commits embedded operations MCP desired state.
	opsMCP OpsMCPStateWriter
	// opsMCPAudit reads bounded MCP audit summaries.
	opsMCPAudit OpsMCPAuditReader
}

// App serves manager management usecases through grouped domain capabilities.
type App struct {
	// commandChannels keeps internal command IDs consistent with this node configuration.
	commandChannels runtimechannelid.CommandCodec
	// nodeManagementDeps provides node lifecycle and diagnostic capabilities.
	nodeManagementDeps
	// channelManagementDeps provides channel inventory and migration capabilities.
	channelManagementDeps
	// userManagementDeps provides user and connection capabilities.
	userManagementDeps
	// messageManagementDeps provides conversation and message capabilities.
	messageManagementDeps
	// operationsManagementDeps provides plugin, Raft, log, and DB capabilities.
	operationsManagementDeps
	// now returns timestamps for generated manager projections.
	now func() time.Time
	// opsMCPMutations serializes rare manager MCP state changes and idempotency replay.
	opsMCPMutations *opsMCPMutationState
}

// New constructs the manager management usecase.
func New(opts Options) *App {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &App{
		commandChannels: runtimechannelid.CommandCodec{Suffix: opts.CommandChannelSuffix},
		nodeManagementDeps: nodeManagementDeps{
			cluster: opts.Cluster, nodeConfig: opts.NodeConfig, runtimeSummary: opts.RuntimeSummary,
			gatewayDrain: opts.GatewayDrain, nodeLifecycle: opts.NodeLifecycle,
			controllerVoterPromoter: opts.ControllerVoterPromoter, controllerVoterReadiness: opts.ControllerVoterReadiness,
			controllerVoterPreparer: opts.ControllerVoterPreparer, nodeReadiness: opts.NodeReadiness,
			diagnostics: opts.Diagnostics, diagnosticsTracking: opts.DiagnosticsTracking,
			scaleInStatusObserver: opts.ScaleInStatusObserver, lifecycleAttempts: opts.NodeLifecycleAttemptObserver,
			controllerVoterPromotion: opts.ControllerVoterPromotionObserver, controllerRaftStatusObserver: opts.ControllerRaftStatusObserver,
		},
		channelManagementDeps: channelManagementDeps{
			channelRuntimeMeta: opts.ChannelRuntimeMeta, channelMigration: opts.ChannelMigration,
			channelRuntimeMetaPoint: opts.ChannelRuntimeMetaPoint,
			channelObservations:     opts.ChannelObservations,
			channelBusinessReader:   opts.ChannelBusinessReader, channelBusinessOperator: opts.ChannelBusinessOperator,
			agentGroupOperator: opts.AgentGroupOperator, agentGroupTail: opts.AgentGroupTail,
			agentGroupSystemUIDs:   opts.AgentGroupSystemUIDs,
			remoteBusinessChannels: opts.RemoteBusinessChannels,
		},
		userManagementDeps: userManagementDeps{
			users: opts.Users, userOperator: opts.UserOperator, userPresence: opts.UserPresence,
			userActions: opts.UserActions, systemUsers: opts.SystemUsers,
			connections: opts.Connections, remoteConnections: opts.RemoteConnections,
		},
		messageManagementDeps: messageManagementDeps{
			conversations: opts.Conversations, messages: opts.Messages, latestMessages: opts.LatestMessages, messageRetention: opts.MessageRetention,
		},
		operationsManagementDeps: operationsManagementDeps{
			plugins: opts.Plugins, remotePlugins: opts.RemotePlugins, pluginBindings: opts.PluginBindings,
			logs: opts.Logs, slotRaft: opts.SlotRaft, leaderTransfer: opts.LeaderTransfer,
			slotReplicaMove: opts.SlotReplicaMove, slotRuntimeStatus: opts.SlotRuntimeStatus,
			controllerRaft: opts.ControllerRaft, controllerTaskAudit: opts.ControllerTaskAudit,
			applicationLogs: opts.ApplicationLogs, dbInspect: opts.DBInspect, remoteDBInspect: opts.RemoteDBInspect,
			opsMCP: opts.OpsMCP, opsMCPAudit: opts.OpsMCPAudit,
		},
		now:             now,
		opsMCPMutations: newOpsMCPMutationState(),
	}
}

// NodeList is the manager-facing node inventory snapshot.
type NodeList struct {
	// GeneratedAt records when this inventory snapshot was built.
	GeneratedAt time.Time
	// ControllerLeaderID is the Controller leader known to this node.
	ControllerLeaderID uint64
	// Items contains ordered node inventory rows.
	Items []Node
}

// Node is the manager-facing node DTO.
type Node struct {
	// NodeID is the node identifier.
	NodeID uint64
	// Version is the program version reported by the node runtime.
	Version string
	// Name is the operator-facing node name.
	Name string
	// Addr is the cluster listen address of the node.
	Addr string
	// Status is the manager-facing node status string.
	Status string
	// LastHeartbeatAt is the best available control snapshot timestamp for this node.
	LastHeartbeatAt time.Time
	// IsLocal reports whether the node is the current process node.
	IsLocal bool
	// CapacityWeight is the current relative planner capacity.
	CapacityWeight int
	// Membership contains durable membership role and lifecycle state.
	Membership NodeMembership
	// Health contains observed node health and operator state.
	Health NodeHealth
	// Controller contains Controller role and voter context.
	Controller NodeController
	// Slots contains lightweight Slot placement counts.
	Slots NodeSlotSummary
	// ChannelRuntime contains node-local active Channel runtime counts.
	ChannelRuntime NodeChannelRuntimeSummary
	// Runtime contains node-local online and gateway counters.
	Runtime NodeRuntimeSummary
	// Actions contains backend business capability hints for UI actions.
	Actions NodeActions
}

// NodeMembership describes durable cluster membership for one node.
type NodeMembership struct {
	// Role is the durable cluster membership role.
	Role string
	// JoinState is the durable membership lifecycle state.
	JoinState string
	// Schedulable reports whether the planner may place data replicas on this node.
	Schedulable bool
}

// NodeHealth describes observed node health and operator state.
type NodeHealth struct {
	// Status is the manager-facing health or operator state.
	Status string
	// LastHeartbeatAt is the best available control snapshot timestamp for this node.
	LastHeartbeatAt time.Time
	// Fresh reports whether the latest durable health report is within its TTL.
	Fresh bool
	// Freshness is fresh, stale, or missing.
	Freshness string
	// RuntimeReady reports whether the node can serve foreground traffic.
	RuntimeReady bool
	// ReportAgeMS is the current health report age in milliseconds.
	ReportAgeMS int64
	// ReportTTLMS is the configured freshness TTL in milliseconds.
	ReportTTLMS int64
	// ObservedControlRevision is the latest Controller revision observed by the node.
	ObservedControlRevision uint64
	// ObservedSlotRevision is the latest local Slot observation revision.
	ObservedSlotRevision uint64
	// ErrorCode is a bounded machine-readable runtime reason.
	ErrorCode string
}

// NodeController describes Controller role and voter context.
type NodeController struct {
	// Role is leader, follower, or none.
	Role string
	// Voter reports whether this node is a configured Controller voter.
	Voter bool
	// LeaderID is the current Controller leader known locally.
	LeaderID uint64
	// RaftHealth is the summarized local Controller Raft health state.
	RaftHealth string
	// FirstIndex is the first available local Controller Raft log index.
	FirstIndex uint64
	// AppliedIndex is the queried node's applied index watermark.
	AppliedIndex uint64
	// SnapshotIndex is the latest persisted Controller Raft snapshot index.
	SnapshotIndex uint64
}

// NodeSlotSummary contains lightweight Slot placement counts for one node.
type NodeSlotSummary struct {
	// HostedIDs contains the ordered Slot IDs whose desired replica set includes the node.
	HostedIDs []uint32
	// LeaderIDs contains the ordered Slot IDs whose observed Raft leader is the node.
	LeaderIDs []uint32
	// ReplicaCount is the number of desired Slot replicas hosted by the node.
	ReplicaCount int
	// LeaderCount is the number of actual Slot Raft leaders hosted by the node.
	LeaderCount int
	// FollowerCount is the number of desired Slot replicas that are not observed leaders.
	FollowerCount int
	// QuorumLostCount is reserved for runtime observation once available.
	QuorumLostCount int
	// UnreportedCount is reserved for runtime observation once available.
	UnreportedCount int
}

// NodeChannelRuntimeSummary contains node-local active Channel runtime counts.
type NodeChannelRuntimeSummary struct {
	// ActiveTotal is the number of loaded Channel runtimes on the node.
	ActiveTotal int
	// ActiveLeader is the number of loaded Channel runtimes in leader role.
	ActiveLeader int
	// ActiveFollower is the number of loaded Channel runtimes in follower role.
	ActiveFollower int
	// Unknown means the complete per-reactor count set is unavailable.
	Unknown bool
}

// NodeRuntimeSummary contains node-local online and gateway counters.
type NodeRuntimeSummary struct {
	// NodeID identifies the cluster node described by this summary.
	NodeID uint64
	// Version is the program version of the node process.
	Version string
	// ControlRevision is the local control snapshot revision observed by the node.
	ControlRevision uint64
	// ActiveOnline counts active authenticated online connections.
	ActiveOnline int
	// ClosingOnline counts authenticated online connections that are closing but not fully removed.
	ClosingOnline int
	// TotalOnline counts all authenticated online connections tracked by the node.
	TotalOnline int
	// GatewaySessions counts all gateway sessions, including unauthenticated sessions.
	GatewaySessions int
	// PendingActivations counts local sessions accepted but not yet authority-active.
	PendingActivations int
	// SessionsByListener groups gateway sessions by listener name or address.
	SessionsByListener map[string]int
	// AcceptingNewSessions reports whether gateway admission currently accepts new sessions.
	AcceptingNewSessions bool
	// Draining reports whether the target node believes it is in drain mode.
	Draining bool
	// Unknown means runtime counters could not be read.
	Unknown bool
	// ChannelRuntime contains node-local active Channel runtime counts.
	ChannelRuntime NodeChannelRuntimeSummary
}

// NodeActions contains backend business capability hints for UI actions.
type NodeActions struct {
	// CanDrain reports whether the legacy node-drain action can be used.
	CanDrain bool
	// CanResume reports whether the legacy node-resume action can be used.
	CanResume bool
	// CanScaleIn reports whether the data-node scale-in flow can be considered.
	CanScaleIn bool
	// CanOnboard reports whether the node can be considered for explicit resource allocation.
	CanOnboard bool
	// CanMoveSlotsIn reports whether Slot replicas can be moved into this data node.
	CanMoveSlotsIn bool
	// CanMoveSlotsOut reports whether Slot replicas can be moved out of this data node without changing node lifecycle.
	CanMoveSlotsOut bool
	// CanPromoteControllerVoter reports whether the node can be considered for Controller voter promotion.
	CanPromoteControllerVoter bool
}

// ListNodes returns the manager node list DTOs ordered by node ID.
func (a *App) ListNodes(ctx context.Context) (NodeList, error) {
	if a == nil || a.cluster == nil {
		return NodeList{}, nil
	}
	snapshot, err := a.cluster.LocalControlSnapshot(ctx)
	if err != nil {
		return NodeList{}, err
	}
	generatedAt := a.now()
	slots := a.summarizeSlots(ctx, snapshot.Slots)
	nodes := make([]Node, 0, len(snapshot.Nodes))
	for _, node := range snapshot.Nodes {
		nodes = append(nodes, buildNode(nodeBuildOptions{
			node:               node,
			slots:              slots,
			runtime:            a.nodeRuntimeSummary(ctx, node.NodeID),
			localNodeID:        a.cluster.NodeID(),
			controllerLeaderID: snapshot.ControllerID,
			generatedAt:        generatedAt,
		}))
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].NodeID < nodes[j].NodeID })
	return NodeList{GeneratedAt: generatedAt, ControllerLeaderID: snapshot.ControllerID, Items: nodes}, nil
}

type slotSummary struct {
	replicas  map[uint64]int
	leaders   map[uint64]int
	hostedIDs map[uint64][]uint32
	leaderIDs map[uint64][]uint32
}

func (a *App) summarizeSlots(ctx context.Context, assignments []control.SlotAssignment) slotSummary {
	summary := slotSummary{
		replicas:  map[uint64]int{},
		leaders:   map[uint64]int{},
		hostedIDs: map[uint64][]uint32{},
		leaderIDs: map[uint64][]uint32{},
	}
	for _, assignment := range assignments {
		for _, nodeID := range assignment.DesiredPeers {
			summary.replicas[nodeID]++
			summary.hostedIDs[nodeID] = append(summary.hostedIDs[nodeID], assignment.SlotID)
		}
		leaderID := a.actualSlotLeaderID(ctx, assignment)
		if leaderID != 0 {
			summary.leaders[leaderID]++
			summary.leaderIDs[leaderID] = append(summary.leaderIDs[leaderID], assignment.SlotID)
		}
	}
	for nodeID := range summary.hostedIDs {
		sort.Slice(summary.hostedIDs[nodeID], func(i, j int) bool {
			return summary.hostedIDs[nodeID][i] < summary.hostedIDs[nodeID][j]
		})
	}
	for nodeID := range summary.leaderIDs {
		sort.Slice(summary.leaderIDs[nodeID], func(i, j int) bool {
			return summary.leaderIDs[nodeID][i] < summary.leaderIDs[nodeID][j]
		})
	}
	return summary
}

func (a *App) actualSlotLeaderID(ctx context.Context, assignment control.SlotAssignment) uint64 {
	if a == nil || a.slotRuntimeStatus == nil {
		return 0
	}
	status, err := a.slotRuntimeStatus.SlotRuntimeStatus(ctx, assignment.SlotID, append([]uint64(nil), assignment.DesiredPeers...))
	if err != nil {
		return 0
	}
	return status.LeaderID
}

// NodeRuntimeSummary returns the best available runtime counters for one node.
func (a *App) NodeRuntimeSummary(ctx context.Context, nodeID uint64) (NodeRuntimeSummary, error) {
	return a.nodeRuntimeSummary(ctx, nodeID), nil
}

func (a *App) nodeRuntimeSummary(ctx context.Context, nodeID uint64) NodeRuntimeSummary {
	if a == nil || a.runtimeSummary == nil {
		return unknownNodeRuntimeSummary(nodeID)
	}
	summary, err := a.runtimeSummary.NodeRuntimeSummary(ctx, nodeID)
	if err != nil {
		return unknownNodeRuntimeSummary(nodeID)
	}
	if summary.NodeID == 0 {
		summary.NodeID = nodeID
	}
	if summary.SessionsByListener == nil {
		summary.SessionsByListener = map[string]int{}
	}
	return summary
}

func unknownNodeRuntimeSummary(nodeID uint64) NodeRuntimeSummary {
	return NodeRuntimeSummary{
		NodeID:             nodeID,
		SessionsByListener: map[string]int{},
		Unknown:            true,
		ChannelRuntime:     NodeChannelRuntimeSummary{Unknown: true},
	}
}

type nodeBuildOptions struct {
	node               control.Node
	slots              slotSummary
	runtime            NodeRuntimeSummary
	localNodeID        uint64
	controllerLeaderID uint64
	generatedAt        time.Time
}

func buildNode(opts nodeBuildOptions) Node {
	status := managerNodeStatus(opts.node.Status)
	role := managerNodeRole(opts.node.Roles)
	joinState := managerNodeJoinState(opts.node.JoinState)
	health := opts.node.Health
	healthStatus := health.Status
	if healthStatus == "" {
		healthStatus = opts.node.Status
	}
	lastHeartbeatAt := health.ReportedAt
	if lastHeartbeatAt.IsZero() {
		lastHeartbeatAt = opts.generatedAt
	}
	schedulable := control.NodeSchedulableForPlacement(opts.node)
	controllerVoter := hasRole(opts.node.Roles, control.RoleController)
	replicas := opts.slots.replicas[opts.node.NodeID]
	leaders := opts.slots.leaders[opts.node.NodeID]
	followers := replicas - leaders
	if followers < 0 {
		followers = 0
	}
	return Node{
		NodeID:          opts.node.NodeID,
		Version:         opts.runtime.Version,
		Name:            fmt.Sprintf("node-%d", opts.node.NodeID),
		Addr:            opts.node.Addr,
		Status:          status,
		LastHeartbeatAt: opts.generatedAt,
		IsLocal:         opts.node.NodeID == opts.localNodeID,
		CapacityWeight:  managerNodeCapacityWeight(opts.node.CapacityWeight),
		Membership: NodeMembership{
			Role:        role,
			JoinState:   joinState,
			Schedulable: schedulable,
		},
		Health: NodeHealth{
			Status:                  managerNodeStatus(healthStatus),
			LastHeartbeatAt:         lastHeartbeatAt,
			Fresh:                   health.Freshness == control.NodeHealthFresh,
			Freshness:               managerNodeHealthFreshness(health.Freshness),
			RuntimeReady:            health.RuntimeReady,
			ReportAgeMS:             health.ReportAge.Milliseconds(),
			ReportTTLMS:             health.ReportTTL.Milliseconds(),
			ObservedControlRevision: health.ObservedControlRevision,
			ObservedSlotRevision:    health.ObservedSlotRevision,
			ErrorCode:               health.ErrorCode,
		},
		Controller: NodeController{
			Role:       managerControllerRole(opts.node.NodeID, opts.controllerLeaderID, controllerVoter),
			Voter:      controllerVoter,
			LeaderID:   opts.controllerLeaderID,
			RaftHealth: controllerRaftHealthUnknown,
		},
		Slots: NodeSlotSummary{
			HostedIDs:     append([]uint32(nil), opts.slots.hostedIDs[opts.node.NodeID]...),
			LeaderIDs:     append([]uint32(nil), opts.slots.leaderIDs[opts.node.NodeID]...),
			ReplicaCount:  replicas,
			LeaderCount:   leaders,
			FollowerCount: followers,
		},
		ChannelRuntime: opts.runtime.ChannelRuntime,
		Runtime:        opts.runtime,
		Actions:        nodeActions(opts.node, controllerVoter),
	}
}

// nodeActions derives read-model lifecycle action hints from durable membership state.
func nodeActions(node control.Node, controllerVoter bool) NodeActions {
	joinState := managerNodeJoinState(node.JoinState)
	dataNode := hasRole(node.Roles, control.RoleData)
	activeData := dataNode && joinState == "active"
	dataOnly := dataNode && !controllerVoter
	return NodeActions{
		CanScaleIn:                dataOnly && (joinState == "active" || joinState == "leaving"),
		CanOnboard:                activeData,
		CanMoveSlotsIn:            activeData,
		CanMoveSlotsOut:           activeData,
		CanPromoteControllerVoter: dataOnly && joinState == "active",
	}
}

func managerNodeJoinState(state control.NodeJoinState) string {
	switch managerControlJoinState(state) {
	case control.NodeJoinStateActive:
		return "active"
	case control.NodeJoinStateJoining:
		return "joining"
	case control.NodeJoinStateLeaving:
		return "leaving"
	case control.NodeJoinStateRemoved:
		return "removed"
	default:
		return "unknown"
	}
}

func managerNodeCapacityWeight(weight uint32) int {
	if weight == 0 {
		return 1
	}
	return int(weight)
}

func managerNodeStatus(status control.NodeStatus) string {
	switch status {
	case control.NodeAlive:
		return "alive"
	case control.NodeSuspect:
		return "suspect"
	case control.NodeDown:
		return "dead"
	default:
		return "unknown"
	}
}

func managerNodeHealthFreshness(freshness control.NodeHealthFreshness) string {
	switch freshness {
	case control.NodeHealthFresh:
		return "fresh"
	case control.NodeHealthStale:
		return "stale"
	case control.NodeHealthMissing, "":
		return "missing"
	default:
		return "unknown"
	}
}

func managerNodeRole(roles []control.Role) string {
	if hasRole(roles, control.RoleData) {
		return "data"
	}
	if hasRole(roles, control.RoleController) {
		return "controller_voter"
	}
	return "unknown"
}

func managerControllerRole(nodeID, leaderID uint64, voter bool) string {
	if nodeID != 0 && nodeID == leaderID {
		return "leader"
	}
	if voter {
		return "follower"
	}
	return "none"
}

func hasRole(roles []control.Role, want control.Role) bool {
	for _, role := range roles {
		if role == want {
			return true
		}
	}
	return false
}
