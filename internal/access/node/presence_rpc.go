package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	backupcontract "github.com/WuKongIM/WuKongIM/internal/contracts/backup"
	"github.com/WuKongIM/WuKongIM/internal/observability/diagnostics"
	"github.com/WuKongIM/WuKongIM/internal/observability/presencelog"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	managementusecase "github.com/WuKongIM/WuKongIM/internal/usecase/management"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/plugin/pluginproto"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

const (
	rpcStatusOK                      = "ok"
	rpcStatusNotLeader               = "not_leader"
	rpcStatusStaleRoute              = "stale_route"
	rpcStatusRouteNotReady           = "route_not_ready"
	rpcStatusContextCanceled         = "context_canceled"
	rpcStatusContextDeadlineExceeded = "context_deadline_exceeded"
	rpcStatusNotFound                = "not_found"
	rpcStatusInvalidArgument         = "invalid_argument"
	rpcStatusBackpressured           = "backpressured"
	rpcStatusRejected                = "rejected"

	presenceOpRegisterRoute            = "register_route"
	presenceOpCommitRoute              = "commit_route"
	presenceOpAbortRoute               = "abort_route"
	presenceOpUnregisterRoute          = "unregister_route"
	presenceOpEndpointsByUID           = "endpoints_by_uid"
	presenceOpEndpointsByTargets       = "endpoints_by_targets"
	presenceOpTouchRoutes              = "touch_routes"
	presenceOpApplyRouteAction         = "apply_route_action"
	presenceOpApplyRouteActionWithCode = "apply_route_action_with_code"
	presenceOpReadOwnerRoutes          = "read_owner_routes"
	presenceOpReadOwnerRoutesByTargets = "read_owner_routes_by_targets"
	presenceOpReadOwnerRouteCalls      = "read_owner_route_calls"
)

// PresenceAuthorityRPCServiceID is the cluster RPC service for UID route authority calls.
const PresenceAuthorityRPCServiceID uint8 = clusternet.RPCPresenceAuthority

// PresenceOwnerRPCServiceID is the cluster RPC service for owner-node actions.
const PresenceOwnerRPCServiceID uint8 = clusternet.RPCPresenceOwner

// PresenceAuthority is the authority-side route API exposed over node RPC.
type PresenceAuthority interface {
	RegisterRoute(context.Context, presence.RouteTarget, presence.Route) (presence.RegisterResult, error)
	CommitRoute(context.Context, presence.RouteTarget, string) error
	AbortRoute(context.Context, presence.RouteTarget, string) error
	UnregisterRoute(context.Context, presence.RouteTarget, presence.RouteIdentity, uint64) error
	EndpointsByUID(context.Context, presence.RouteTarget, string) ([]presence.Route, error)
	TouchRoutes(context.Context, presence.RouteTarget, []presence.Route) error
}

// PresenceBatchAuthority optionally resolves multiple UIDs under one exact authority fence.
type PresenceBatchAuthority interface {
	EndpointsByUIDs(context.Context, presence.RouteTarget, []string) ([]presence.Route, error)
}

// PresenceTargetBatchAuthority optionally resolves multiple exact target groups in one call.
// Implementations must preserve input cardinality and result order.
type PresenceTargetBatchAuthority interface {
	EndpointsByTargets(context.Context, []presence.EndpointLookupGroup) []presence.EndpointLookupResult
}

// PresenceTargetBatchBufferAuthority optionally resolves multiple exact target
// groups while reusing caller-provided result and route backing buffers.
// Implementations must preserve input cardinality and result order and must not
// retain input groups or their UID slices after return.
type PresenceTargetBatchBufferAuthority interface {
	EndpointsByTargetsInto(context.Context, []presence.EndpointLookupGroup, []presence.EndpointLookupResult, []presence.Route) ([]presence.EndpointLookupResult, []presence.Route)
}

// PresenceTargetBatchByteBufferAuthority optionally resolves multiple exact
// target groups using read-only byte-slice UIDs pointing into the request frame
// while reusing caller-provided result and route backing buffers.
// Implementations must preserve input cardinality and result order and must not
// retain input groups or UID byte slices after return.
type PresenceTargetBatchByteBufferAuthority interface {
	EndpointsByByteTargetsInto(context.Context, []presence.EndpointLookupByteGroup, []presence.EndpointLookupResult, []presence.Route) ([]presence.EndpointLookupResult, []presence.Route)
}

// PresenceOwner applies authority-requested actions to owner-local sessions.
type PresenceOwner interface {
	ApplyRouteAction(context.Context, presence.RouteAction) error
}

// DeliveryOwnerPush accepts owner-node delivery batches over node RPC.
type DeliveryOwnerPush interface {
	Push(context.Context, runtimedelivery.PushCommand) (runtimedelivery.PushResult, error)
}

// ManagerConnectionReader handles owner-local manager connection inventory requests.
type ManagerConnectionReader interface {
	ListConnections(context.Context, managementusecase.ListConnectionsRequest) (managementusecase.ListConnectionsResponse, error)
	GetConnection(context.Context, managementusecase.GetConnectionRequest) (managementusecase.ConnectionDetail, error)
	NodeRuntimeSummary(context.Context, uint64) (managementusecase.NodeRuntimeSummary, error)
	SetNodeDrainMode(context.Context, managementusecase.SetNodeDrainModeRequest) (managementusecase.SetNodeDrainModeResponse, error)
}

// ManagerGoroutineReader returns the node-local managed goroutine snapshot.
type ManagerGoroutineReader interface {
	Snapshot() managementusecase.GoroutineSnapshot
}

// ManagerLogReader handles node-local manager distributed log page requests.
type ManagerLogReader interface {
	ControllerLogEntries(context.Context, managementusecase.ListControllerLogEntriesRequest) (managementusecase.ControllerLogEntriesResponse, error)
	SlotLogEntries(context.Context, managementusecase.ListSlotLogEntriesRequest) (managementusecase.SlotLogEntriesResponse, error)
}

// ManagerControllerRaftOperator handles node-local manager Controller Raft operations.
type ManagerControllerRaftOperator interface {
	ControllerRaftStatus(context.Context, uint64) (managementusecase.ControllerRaftStatus, error)
	CompactControllerRaftLog(context.Context, uint64) (managementusecase.ControllerRaftCompactionResult, error)
}

// ManagerSlotRaftOperator handles node-local manager Slot Raft operations.
type ManagerSlotRaftOperator interface {
	SlotRaftStatus(context.Context, uint64, uint32) (managementusecase.SlotNodeLogStatus, error)
	CompactSlotRaftLog(context.Context, uint64, uint32) (managementusecase.SlotRaftCompactionResult, error)
}

// ManagerChannelReader handles node-local manager channel list requests.
type ManagerChannelReader interface {
	ListBusinessChannels(context.Context, managementusecase.ListBusinessChannelsRequest) (managementusecase.ListBusinessChannelsResponse, error)
}

// ManagerMessageRetentionOperator handles node-local manager message retention requests.
type ManagerMessageRetentionOperator interface {
	AdvanceMessageRetention(context.Context, managementusecase.AdvanceMessageRetentionRequest) (managementusecase.AdvanceMessageRetentionResponse, error)
}

// ManagerDBInspectReader handles node-local manager DB inspect requests.
type ManagerDBInspectReader interface {
	QueryDBInspect(context.Context, managementusecase.DBInspectQueryRequest) (managementusecase.DBInspectQueryResponse, error)
}

// ManagerAppLogReader handles selected-node ordinary application log requests.
type ManagerAppLogReader interface {
	ApplicationLogSources(context.Context, managementusecase.ApplicationLogSourcesRequest) (managementusecase.ApplicationLogSourcesResponse, error)
	ApplicationLogEntries(context.Context, managementusecase.ApplicationLogEntriesRequest) (managementusecase.ApplicationLogEntriesResponse, error)
}

// ManagerNodeConfigReader handles selected-node effective startup config requests.
type ManagerNodeConfigReader interface {
	// NodeConfigSnapshot returns one selected node's allowlisted effective startup config.
	NodeConfigSnapshot(context.Context, uint64) (managementusecase.NodeConfigSnapshot, error)
}

// ManagerDiagnostics handles node-local diagnostics queries and tracking rules.
type ManagerDiagnostics interface {
	QueryDiagnostics(ctx context.Context, query diagnostics.Query) diagnostics.QueryResult
	AddDiagnosticsTrackingRule(ctx context.Context, input diagnostics.TrackingRuleInput) (diagnostics.TrackingRule, error)
	ListDiagnosticsTrackingRules(ctx context.Context) ([]diagnostics.TrackingRule, error)
	DeleteDiagnosticsTrackingRule(ctx context.Context, ruleID string) error
}

// ManagerTaskAuditReader handles node-local Controller task audit reads.
type ManagerTaskAuditReader interface {
	// ListControllerTaskAudits returns retained Controller task histories.
	ListControllerTaskAudits(context.Context, managementusecase.ControllerTaskAuditListRequest) (managementusecase.ControllerTaskAuditListResponse, error)
	// ControllerTaskAuditEvents returns retained events for one Controller task.
	ControllerTaskAuditEvents(context.Context, string) (managementusecase.ControllerTaskAuditEventsResponse, error)
}

// ManagerPluginReader handles node-local manager plugin inventory requests.
type ManagerPluginReader interface {
	// ListNodePlugins returns this node's plugin inventory projection.
	ListNodePlugins(context.Context, uint64) (managementusecase.NodePluginList, error)
	// GetNodePlugin returns one plugin detail from this node.
	GetNodePlugin(context.Context, uint64, string) (managementusecase.Plugin, error)
	// UpdateNodePluginConfig persists desired config for one plugin on this node.
	UpdateNodePluginConfig(context.Context, uint64, string, json.RawMessage) (managementusecase.Plugin, error)
	// RestartNodePlugin restarts one plugin process on this node.
	RestartNodePlugin(context.Context, uint64, string) (managementusecase.Plugin, error)
	// UninstallNodePlugin disables and removes one plugin process on this node.
	UninstallNodePlugin(context.Context, uint64, string) error
}

// NodeLifecycleManager handles validated seed-join lifecycle requests.
type NodeLifecycleManager interface {
	JoinNode(context.Context, managementusecase.JoinNodeRequest) (managementusecase.JoinNodeResponse, error)
}

// NodeReadinessProvider reports app-local startup readiness for a joining node.
type NodeReadinessProvider interface {
	NodeReadiness(context.Context, NodeReadinessRequest) (NodeReadinessResponse, error)
}

// ControllerVoterReadinessProvider reports target readiness before Controller voter preparation.
type ControllerVoterReadinessProvider interface {
	ControllerVoterReadiness(context.Context, ControllerVoterReadinessRequest) (ControllerVoterReadinessResponse, error)
}

// ControllerVoterPreparer prepares a target node for Controller Raft voter promotion.
type ControllerVoterPreparer interface {
	PrepareControllerVoter(context.Context, PrepareControllerVoterRequest) (PrepareControllerVoterResponse, error)
}

// PluginHTTPRouter invokes one node-local plugin HTTP route.
type PluginHTTPRouter interface {
	Route(context.Context, string, *pluginproto.HttpRequest) (*pluginproto.HttpResponse, error)
}

// ManagerLatestMessageReader reads one node-local newest-message page.
type ManagerLatestMessageReader interface {
	ListLocalLatestMessages(context.Context, uint64, int) (managementusecase.ListMessagesResponse, error)
}

// ScheduledFullBackupExporter writes Slot and message streams directly into
// the configured archive repository.
type ScheduledFullBackupExporter interface {
	ExportSlot(
		context.Context,
		backupcontract.SlotExportCommand,
	) (backupcontract.SlotExportReceipt, error)
	ExportMessages(
		context.Context,
		backupcontract.MessageExportCommand,
	) (backupcontract.MessageExportReceipt, error)
}

// ScheduledBackupRepositoryProbe verifies one cross-node repository marker.
type ScheduledBackupRepositoryProbe interface {
	ObserveRepositoryProbe(
		context.Context,
		backupcontract.RepositoryProbeCommand,
	) error
}

// ScheduledBackupRestore performs replica-local staged restore steps.
type ScheduledBackupRestore interface {
	Run(
		context.Context,
		backupcontract.RestoreNodeCommand,
	) (backupcontract.RestoreNodeReceipt, error)
}

// ScheduledBackupStoreResolver resolves only an exact repository reference
// from target-local Controller state; it must never fetch credentials over RPC.
type ScheduledBackupStoreResolver interface {
	ResolveBackupStore(context.Context, backupcontract.StoreReference) (backupcontract.StoreConfig, error)
}

// Options configures the internal node RPC adapter.
type Options struct {
	// GenerationAuthority handles only the explicit complete-slot protocol.
	GenerationAuthority PresenceGenerationAuthority
	// GenerationOwner owns validated owner barriers and bounded page projection.
	GenerationOwner PresenceGenerationOwner
	// Authority handles UID route authority requests after payload decoding.
	Authority PresenceAuthority
	// Owner handles owner-local session conflict actions after payload decoding.
	Owner PresenceOwner
	// OwnerRoutes serves bounded active-route reconstruction reads.
	OwnerRoutes presence.OwnerRouteReader
	// Delivery handles owner-local delivery push batches after payload decoding.
	Delivery DeliveryOwnerPush
	// ManagerConnections handles owner-local manager connection inventory requests.
	ManagerConnections ManagerConnectionReader
	// ManagerLogs handles node-local manager distributed log page requests.
	ManagerLogs ManagerLogReader
	// ManagerControllerRaft handles node-local manager Controller Raft operations.
	ManagerControllerRaft ManagerControllerRaftOperator
	// ManagerSlotRaft handles node-local manager Slot Raft operations.
	ManagerSlotRaft ManagerSlotRaftOperator
	// ManagerChannels handles node-local manager channel list requests.
	ManagerChannels ManagerChannelReader
	// ManagerChannelObservations reads runtime residency without activation.
	ManagerChannelObservations managementusecase.LocalChannelObserver
	// ManagerMessageRetention handles manager message retention requests on the channel leader.
	ManagerMessageRetention ManagerMessageRetentionOperator
	// ManagerLatestMessages handles node-local latest-message index reads.
	ManagerLatestMessages ManagerLatestMessageReader
	// ManagerDBInspect handles node-local manager DB inspect requests.
	ManagerDBInspect ManagerDBInspectReader
	// ManagerAppLogs handles selected-node ordinary application log requests.
	ManagerAppLogs ManagerAppLogReader
	// ManagerNodeConfig handles selected-node effective startup config requests.
	ManagerNodeConfig ManagerNodeConfigReader
	// ManagerDiagnostics handles node-local diagnostics query and tracking requests.
	ManagerDiagnostics ManagerDiagnostics
	// ManagerTaskAudit handles node-local Controller task audit reads.
	ManagerTaskAudit ManagerTaskAuditReader
	// ManagerGoroutines handles node-local managed goroutine snapshot reads.
	ManagerGoroutines ManagerGoroutineReader
	// ManagerPlugins handles node-local plugin inventory requests.
	ManagerPlugins ManagerPluginReader
	// NodeLifecycle handles validated seed-join lifecycle requests.
	NodeLifecycle NodeLifecycleManager
	// NodeReadiness reports app-local readiness for startup probes.
	NodeReadiness NodeReadinessProvider
	// ControllerVoterReadiness reports app-local readiness for Controller voter preparation.
	ControllerVoterReadiness ControllerVoterReadinessProvider
	// ControllerVoterPreparer prepares this node for Controller voter promotion.
	ControllerVoterPreparer ControllerVoterPreparer
	// NodeLifecycleClusterID is the cluster identity accepted by lifecycle RPCs.
	NodeLifecycleClusterID string
	// NodeLifecycleJoinToken is the shared token accepted by JoinNode RPCs.
	NodeLifecycleJoinToken string
	// PluginHTTPRoutes handles node-local plugin HTTP route requests.
	PluginHTTPRoutes PluginHTTPRouter
	// ScheduledBackup exports full-backup payloads on their current owners.
	ScheduledBackup ScheduledFullBackupExporter
	// ScheduledBackupProbe proves that every active node sees one repository.
	ScheduledBackupProbe ScheduledBackupRepositoryProbe
	// ScheduledRestore owns node-local staged restore files and storage changes.
	ScheduledRestore ScheduledBackupRestore
	// ScheduledBackupStores resolves exact repository credentials on this node.
	ScheduledBackupStores ScheduledBackupStoreResolver
	// Logger records node RPC adapter failures that are converted into statuses.
	Logger wklog.Logger
}

// Adapter decodes node RPC payloads and forwards them to local authority ports.
type Adapter struct {
	generationAuthority PresenceGenerationAuthority
	generationOwner     PresenceGenerationOwner
	// generationBudget bounds server-side decoded page/UID response ownership.
	generationBudget *presence.RecoveryResultBudget
	// authority owns business decisions; Adapter only performs RPC adaptation.
	authority PresenceAuthority
	// owner mutates only owner-local real session state.
	owner       PresenceOwner
	ownerRoutes presence.OwnerRouteReader
	// delivery pushes messages into owner-local delivery sessions.
	delivery DeliveryOwnerPush
	// presence owns UID connection authority decisions.
	// managerConnections reads owner-local connection inventory for manager pages.
	managerConnections ManagerConnectionReader
	// managerLogs reads node-local distributed logs for manager pages.
	managerLogs ManagerLogReader
	// managerControllerRaft runs node-local Controller Raft status and compaction operations.
	managerControllerRaft ManagerControllerRaftOperator
	// managerSlotRaft runs node-local Slot Raft compaction operations.
	managerSlotRaft ManagerSlotRaftOperator
	// managerChannels reads node-local channel metadata for manager pages.
	managerChannels ManagerChannelReader
	// managerChannelObservations observes exact local leader residency.
	managerChannelObservations managementusecase.LocalChannelObserver
	// managerMessageRetention advances message retention boundaries on the channel leader.
	managerMessageRetention ManagerMessageRetentionOperator
	// managerLatestMessages reads the node-local latest-message index.
	managerLatestMessages ManagerLatestMessageReader
	// managerDBInspect reads node-local DB inspect results for manager pages.
	managerDBInspect ManagerDBInspectReader
	// managerAppLogs reads selected-node ordinary application logs for manager pages.
	managerAppLogs ManagerAppLogReader
	// managerNodeConfig reads selected-node effective startup config for manager pages.
	managerNodeConfig ManagerNodeConfigReader
	// managerDiagnostics queries diagnostics events and mutates temporary tracking rules.
	managerDiagnostics ManagerDiagnostics
	// managerTaskAudit reads retained Controller task audit history.
	managerTaskAudit ManagerTaskAuditReader
	// managerGoroutines reads the node-local managed goroutine snapshot.
	managerGoroutines ManagerGoroutineReader
	// managerPlugins reads node-local plugin inventory for manager pages.
	managerPlugins ManagerPluginReader
	// nodeLifecycle submits validated seed joins through the management usecase.
	nodeLifecycle NodeLifecycleManager
	// nodeReadiness reports local startup readiness to seed nodes.
	nodeReadiness NodeReadinessProvider
	// controllerVoterReadiness reports local readiness before Controller voter preparation.
	controllerVoterReadiness ControllerVoterReadinessProvider
	// controllerVoterPreparer prepares this node for Controller voter promotion.
	controllerVoterPreparer ControllerVoterPreparer
	// nodeLifecycleClusterID is the cluster identity accepted by lifecycle RPCs.
	nodeLifecycleClusterID string
	// nodeLifecycleJoinToken is the shared token accepted by JoinNode RPCs.
	nodeLifecycleJoinToken string
	// pluginHTTPRoutes invokes node-local plugin HTTP route hooks.
	pluginHTTPRoutes PluginHTTPRouter
	// scheduledBackup owns simplified full-backup node-local exports.
	scheduledBackup ScheduledFullBackupExporter
	// scheduledBackupProbe verifies shared repository visibility.
	scheduledBackupProbe ScheduledBackupRepositoryProbe
	// scheduledRestore owns node-local staged restore files and storage changes.
	scheduledRestore ScheduledBackupRestore
	// scheduledBackupStores resolves repository references before effects execute.
	scheduledBackupStores ScheduledBackupStoreResolver
	// logger records adapter decode errors and rejected local operations.
	logger wklog.Logger
}

// New creates a node RPC adapter.
func New(opts Options) *Adapter {
	if opts.Logger == nil {
		opts.Logger = wklog.NewNop()
	}
	return &Adapter{
		generationAuthority:        opts.GenerationAuthority,
		generationOwner:            opts.GenerationOwner,
		generationBudget:           presence.NewRecoveryResultBudget(presence.RecoveryResultMaxRows, presence.RecoveryResultMaxBytes),
		authority:                  opts.Authority,
		owner:                      opts.Owner,
		ownerRoutes:                opts.OwnerRoutes,
		delivery:                   opts.Delivery,
		managerConnections:         opts.ManagerConnections,
		managerLogs:                opts.ManagerLogs,
		managerControllerRaft:      opts.ManagerControllerRaft,
		managerSlotRaft:            opts.ManagerSlotRaft,
		managerChannels:            opts.ManagerChannels,
		managerChannelObservations: opts.ManagerChannelObservations,
		managerMessageRetention:    opts.ManagerMessageRetention,
		managerLatestMessages:      opts.ManagerLatestMessages,
		managerDBInspect:           opts.ManagerDBInspect,
		managerAppLogs:             opts.ManagerAppLogs,
		managerNodeConfig:          opts.ManagerNodeConfig,
		managerDiagnostics:         opts.ManagerDiagnostics,
		managerTaskAudit:           opts.ManagerTaskAudit,
		managerGoroutines:          opts.ManagerGoroutines,
		managerPlugins:             opts.ManagerPlugins,
		nodeLifecycle:              opts.NodeLifecycle,
		nodeReadiness:              opts.NodeReadiness,
		controllerVoterReadiness:   opts.ControllerVoterReadiness,
		controllerVoterPreparer:    opts.ControllerVoterPreparer,
		nodeLifecycleClusterID:     opts.NodeLifecycleClusterID,
		nodeLifecycleJoinToken:     opts.NodeLifecycleJoinToken,
		pluginHTTPRoutes:           opts.PluginHTTPRoutes,
		scheduledBackup:            opts.ScheduledBackup,
		scheduledBackupProbe:       opts.ScheduledBackupProbe,
		scheduledRestore:           opts.ScheduledRestore,
		scheduledBackupStores:      opts.ScheduledBackupStores,
		logger:                     opts.Logger,
	}
}

// HandlePresenceAuthorityRPC handles one encoded presence authority RPC payload.
func (a *Adapter) HandlePresenceAuthorityRPC(ctx context.Context, payload []byte) ([]byte, error) {
	if isGenerationFrame(payload) {
		return a.handlePresenceGeneration(ctx, payload, false)
	}
	if isPresenceEndpointsByTargetsRequest(payload) {
		_, fallback, err := a.handlePresenceEndpointsByTargetsPayload(ctx, payload, false)
		return fallback, err
	}
	req, err := decodePresenceRPCRequest(payload)
	if err != nil {
		a.rpcLogger().Warn("presence authority rpc decode failed",
			wklog.Event("internal.access.node.presence_authority_decode_failed"),
			wklog.Int("payloadBytes", len(payload)),
			wklog.Error(err),
		)
		return nil, err
	}
	if a == nil || a.authority == nil {
		return encodePresenceRPCResponseBinary(presenceRPCResponse{Status: rpcStatusRejected})
	}

	switch req.Op {
	case presenceOpRegisterRoute:
		result, err := a.authority.RegisterRoute(ctx, req.Target, req.Route)
		if err != nil {
			status := presenceRPCStatusForError(err)
			a.logPresenceAuthorityError(req, status, err)
			return encodePresenceRPCResponseBinary(presenceRPCResponse{Status: status})
		}
		return encodePresenceRPCResponseBinary(presenceRPCResponse{Status: rpcStatusOK, Register: result})
	case presenceOpCommitRoute:
		err := a.authority.CommitRoute(ctx, req.Target, req.PendingToken)
		status := presenceRPCStatusForError(err)
		a.logPresenceAuthorityError(req, status, err)
		return encodePresenceRPCResponseBinary(presenceRPCResponse{Status: status})
	case presenceOpAbortRoute:
		err := a.authority.AbortRoute(ctx, req.Target, req.PendingToken)
		status := presenceRPCStatusForError(err)
		a.logPresenceAuthorityError(req, status, err)
		return encodePresenceRPCResponseBinary(presenceRPCResponse{Status: status})
	case presenceOpUnregisterRoute:
		err := a.authority.UnregisterRoute(ctx, req.Target, req.Identity, req.OwnerSeq)
		status := presenceRPCStatusForError(err)
		a.logPresenceAuthorityError(req, status, err)
		return encodePresenceRPCResponseBinary(presenceRPCResponse{Status: status})
	case presenceOpEndpointsByUID:
		routes, err := a.authority.EndpointsByUID(ctx, req.Target, req.UID)
		if err != nil {
			status := presenceRPCStatusForError(err)
			a.logPresenceAuthorityError(req, status, err)
			return encodePresenceRPCResponseBinary(presenceRPCResponse{Status: status})
		}
		return encodePresenceRPCResponseBinary(presenceRPCResponse{Status: rpcStatusOK, Endpoints: routes})
	case presenceOpTouchRoutes:
		err := a.authority.TouchRoutes(ctx, req.Target, req.Routes)
		status := presenceRPCStatusForError(err)
		a.logPresenceAuthorityError(req, status, err)
		return encodePresenceRPCResponseBinary(presenceRPCResponse{Status: status})
	default:
		err := fmt.Errorf("internal/access/node: unknown presence rpc op %q", req.Op)
		a.rpcLogger().Warn("presence authority rpc unknown operation",
			wklog.Event("internal.access.node.presence_authority_unknown_op"),
			wklog.String("op", req.Op),
			wklog.Error(err),
		)
		return nil, err
	}
}

// HandlePresenceAuthorityRPCOwned handles one encoded presence authority RPC
// payload, writing hot EndpointsByTargets responses directly into a pooled
// transport response slab to eliminate server-side encode allocations.
func (a *Adapter) HandlePresenceAuthorityRPCOwned(ctx context.Context, payload []byte) (transport.EncodedRPCResponse, []byte, error) {
	if isPresenceEndpointsByTargetsRequest(payload) {
		return a.handlePresenceEndpointsByTargetsPayload(ctx, payload, true)
	}
	resp, err := a.HandlePresenceAuthorityRPC(ctx, payload)
	return transport.EncodedRPCResponse{}, resp, err
}

func encodePresenceEndpointsByTargetsUniformOutcome(count int, status string, owned bool) (transport.EncodedRPCResponse, []byte, error) {
	size, err := presenceEndpointsByTargetsUniformStatusResponseSize(count, status)
	if err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	if owned {
		rb, dst := transport.AcquireRPCResponseBuffer(size)
		encoded := appendPresenceEndpointsByTargetsUniformStatusResponse(dst, count, status)
		if finalized, ok := rb.TryFinalize(encoded); ok {
			return finalized, nil, nil
		}
		rb.Release()
		return transport.EncodedRPCResponse{}, encoded, nil
	}
	return transport.EncodedRPCResponse{}, appendPresenceEndpointsByTargetsUniformStatusResponse(make([]byte, 0, size), count, status), nil
}

func encodePresenceEndpointsByTargetsLookupOutcome(results []presence.EndpointLookupResult, owned bool) (transport.EncodedRPCResponse, []byte, error) {
	size, err := presenceEndpointsByTargetsResponseSizeFromLookup(results)
	if err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	if owned {
		rb, dst := transport.AcquireRPCResponseBuffer(size)
		encoded := appendPresenceEndpointsByTargetsResponseFromLookup(dst, results)
		if finalized, ok := rb.TryFinalize(encoded); ok {
			return finalized, nil, nil
		}
		rb.Release()
		return transport.EncodedRPCResponse{}, encoded, nil
	}
	return transport.EncodedRPCResponse{}, appendPresenceEndpointsByTargetsResponseFromLookup(make([]byte, 0, size), results), nil
}

func (a *Adapter) handlePresenceEndpointsByTargetsPayload(ctx context.Context, payload []byte, owned bool) (transport.EncodedRPCResponse, []byte, error) {
	offset := len(presenceRPCRequestMagic) + 1
	var (
		byteBuffered    PresenceTargetBatchByteBufferAuthority
		hasByteBuffered bool
		buffered        PresenceTargetBatchBufferAuthority
		hasBuffered     bool
	)
	if a != nil && a.authority != nil {
		byteBuffered, hasByteBuffered = a.authority.(PresenceTargetBatchByteBufferAuthority)
		if !hasByteBuffered {
			buffered, hasBuffered = a.authority.(PresenceTargetBatchBufferAuthority)
		}
	}
	if a == nil || a.authority == nil || hasByteBuffered {
		scratch := borrowPresenceLookupRequestScratch()
		defer releasePresenceLookupRequestScratch(scratch)
		byteGroups, endOffset, err := readPresenceEndpointLookupByteGroupsInto(payload, offset, scratch)
		if err == nil && endOffset != len(payload) {
			err = fmt.Errorf("internal/access/node: trailing presence request bytes")
		}
		if err != nil {
			a.rpcLogger().Warn("presence authority rpc decode failed",
				wklog.Event("internal.access.node.presence_authority_decode_failed"),
				wklog.Int("payloadBytes", len(payload)),
				wklog.Error(err),
			)
			return transport.EncodedRPCResponse{}, nil, err
		}
		if a == nil || a.authority == nil {
			return encodePresenceEndpointsByTargetsUniformOutcome(len(byteGroups), rpcStatusRejected, owned)
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return encodePresenceEndpointsByTargetsUniformOutcome(len(byteGroups), presenceRPCStatusForError(ctxErr), owned)
		}
		batchResults, batchRoutes := byteBuffered.EndpointsByByteTargetsInto(ctx, byteGroups, scratch.results[:0], scratch.routes[:0])
		scratch.results = batchResults
		scratch.routes = batchRoutes
		if len(batchResults) != len(byteGroups) {
			err := fmt.Errorf("internal/access/node: presence target-batch result count %d does not match group count %d", len(batchResults), len(byteGroups))
			a.rpcLogger().Warn("presence authority target batch result is not aligned",
				wklog.Event("internal.access.node.presence_authority_target_batch_misaligned"),
				wklog.Int("groupCount", len(byteGroups)),
				wklog.Int("resultCount", len(batchResults)),
				wklog.Error(err),
			)
			return encodePresenceEndpointsByTargetsUniformOutcome(len(byteGroups), presenceRPCStatusForError(authoritypresence.ErrRouteNotReady), owned)
		}
		return encodePresenceEndpointsByTargetsLookupOutcome(batchResults, owned)
	}
	if hasBuffered {
		scratch := borrowPresenceLookupRequestScratch()
		defer releasePresenceLookupRequestScratch(scratch)
		groups, endOffset, err := readPresenceEndpointLookupGroupsInto(payload, offset, scratch)
		if err == nil && endOffset != len(payload) {
			err = fmt.Errorf("internal/access/node: trailing presence request bytes")
		}
		if err != nil {
			a.rpcLogger().Warn("presence authority rpc decode failed",
				wklog.Event("internal.access.node.presence_authority_decode_failed"),
				wklog.Int("payloadBytes", len(payload)),
				wklog.Error(err),
			)
			return transport.EncodedRPCResponse{}, nil, err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return encodePresenceEndpointsByTargetsUniformOutcome(len(groups), presenceRPCStatusForError(ctxErr), owned)
		}
		batchResults, batchRoutes := buffered.EndpointsByTargetsInto(ctx, groups, scratch.results[:0], scratch.routes[:0])
		scratch.results = batchResults
		scratch.routes = batchRoutes
		if len(batchResults) != len(groups) {
			err := fmt.Errorf("internal/access/node: presence target-batch result count %d does not match group count %d", len(batchResults), len(groups))
			a.rpcLogger().Warn("presence authority target batch result is not aligned",
				wklog.Event("internal.access.node.presence_authority_target_batch_misaligned"),
				wklog.Int("groupCount", len(groups)),
				wklog.Int("resultCount", len(batchResults)),
				wklog.Error(err),
			)
			return encodePresenceEndpointsByTargetsUniformOutcome(len(groups), presenceRPCStatusForError(authoritypresence.ErrRouteNotReady), owned)
		}
		return encodePresenceEndpointsByTargetsLookupOutcome(batchResults, owned)
	}

	// Non-buffered authorities may retain input groups; allocate independent
	// group/UID slices while still packing UID strings into a single arena.
	groups, endOffset, err := readPresenceEndpointLookupGroups(payload, offset)
	if err == nil && endOffset != len(payload) {
		err = fmt.Errorf("internal/access/node: trailing presence request bytes")
	}
	if err != nil {
		a.rpcLogger().Warn("presence authority rpc decode failed",
			wklog.Event("internal.access.node.presence_authority_decode_failed"),
			wklog.Int("payloadBytes", len(payload)),
			wklog.Error(err),
		)
		return transport.EncodedRPCResponse{}, nil, err
	}
	if targetBatchAuthority, ok := a.authority.(PresenceTargetBatchAuthority); ok {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return encodePresenceEndpointsByTargetsUniformOutcome(len(groups), presenceRPCStatusForError(ctxErr), owned)
		}
		batchResults := targetBatchAuthority.EndpointsByTargets(ctx, groups)
		if len(batchResults) != len(groups) {
			err := fmt.Errorf("internal/access/node: presence target-batch result count %d does not match group count %d", len(batchResults), len(groups))
			a.rpcLogger().Warn("presence authority target batch result is not aligned",
				wklog.Event("internal/access/node.presence_authority_target_batch_misaligned"),
				wklog.Int("groupCount", len(groups)),
				wklog.Int("resultCount", len(batchResults)),
				wklog.Error(err),
			)
			return encodePresenceEndpointsByTargetsUniformOutcome(len(groups), presenceRPCStatusForError(authoritypresence.ErrRouteNotReady), owned)
		}
		return encodePresenceEndpointsByTargetsLookupOutcome(batchResults, owned)
	}
	results := make([]presence.EndpointLookupResult, len(groups))
	batchAuthority, hasBatchAuthority := a.authority.(PresenceBatchAuthority)
	for i, group := range groups {
		var routes []presence.Route
		var err error
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		} else if hasBatchAuthority {
			routes, err = batchAuthority.EndpointsByUIDs(ctx, group.Target, group.UIDs)
		} else {
			for _, uid := range group.UIDs {
				var uidRoutes []presence.Route
				uidRoutes, err = a.authority.EndpointsByUID(ctx, group.Target, uid)
				if err != nil {
					break
				}
				routes = append(routes, uidRoutes...)
			}
		}
		results[i] = presence.EndpointLookupResult{Routes: routes, Err: err}
	}
	return encodePresenceEndpointsByTargetsLookupOutcome(results, owned)
}

// HandlePresenceOwnerRPC handles one encoded presence owner-action RPC payload.
func (a *Adapter) HandlePresenceOwnerRPC(ctx context.Context, payload []byte) ([]byte, error) {
	if isGenerationFrame(payload) {
		return a.handlePresenceGeneration(ctx, payload, true)
	}
	req, err := decodePresenceRPCRequest(payload)
	if err != nil {
		a.rpcLogger().Warn("presence owner rpc decode failed",
			wklog.Event("internal.access.node.presence_owner_decode_failed"),
			wklog.Int("payloadBytes", len(payload)),
			wklog.Error(err),
		)
		return nil, err
	}
	if req.Op == presenceOpReadOwnerRouteCalls {
		return a.handleOwnerRouteCalls(ctx, req)
	}
	if req.Op == presenceOpReadOwnerRoutesByTargets {
		return a.handleOwnerRoutesByTargets(ctx, req)
	}
	if req.Op == presenceOpReadOwnerRoutes {
		return a.handleOwnerRoutes(ctx, req)
	}
	if a == nil || a.owner == nil {
		return encodePresenceRPCResponseBinary(presenceRPCResponse{Status: rpcStatusRejected})
	}
	if req.Op != presenceOpApplyRouteAction && req.Op != presenceOpApplyRouteActionWithCode {
		err := fmt.Errorf("internal/access/node: unknown presence owner rpc op %q", req.Op)
		a.rpcLogger().Warn("presence owner rpc unknown operation",
			wklog.Event("internal.access.node.presence_owner_unknown_op"),
			wklog.String("op", req.Op),
			wklog.Error(err),
		)
		return nil, err
	}
	err = a.owner.ApplyRouteAction(ctx, req.Action)
	status := presenceRPCStatusForError(err)
	if status == rpcStatusRejected {
		fields := []wklog.Field{
			wklog.Event("internal.access.node.presence_owner_rejected"),
			wklog.String("op", req.Op),
			wklog.String("status", status),
			wklog.UID(req.Action.UID),
			wklog.Uint64("ownerNodeID", req.Action.OwnerNodeID),
			wklog.Uint64("ownerBootID", req.Action.OwnerBootID),
			wklog.SessionID(req.Action.SessionID),
			wklog.String("action", req.Action.Kind),
			wklog.Error(err),
		}
		a.rpcLogger().Warn("presence owner rpc rejected", fields...)
	}
	return encodePresenceRPCResponseBinary(presenceRPCResponse{Status: status})
}

func (a *Adapter) rpcLogger() wklog.Logger {
	if a == nil || a.logger == nil {
		return wklog.NewNop()
	}
	return a.logger.Named("rpc")
}

func (a *Adapter) logPresenceAuthorityError(req presenceRPCRequest, status string, err error) {
	if err == nil {
		return
	}
	// Activation failures retain their closed authority-side phase because the
	// compatible RPC status intentionally omits source errors. Exclude lookups,
	// identities and cause text so recipient fanout cannot amplify these logs.
	if (status == rpcStatusRouteNotReady || status == rpcStatusContextDeadlineExceeded) &&
		(req.Op == presenceOpRegisterRoute || req.Op == presenceOpCommitRoute) {
		event := "internal.access.node.presence_activation_not_ready"
		message := "presence activation authority not ready"
		if status == rpcStatusContextDeadlineExceeded {
			event = "internal.access.node.presence_activation_deadline"
			message = "presence activation authority deadline"
		}
		phase := presence.ActivationFailurePhase(err).String()
		if phase == "" {
			phase = "unknown"
		}
		fields := []wklog.Field{
			wklog.Event(event),
			wklog.String("op", req.Op), wklog.String("status", status),
			wklog.String("activation_phase", phase),
			wklog.Int("hashSlot", int(req.Target.HashSlot)),
			wklog.Uint64("slotID", uint64(req.Target.SlotID)), wklog.LeaderNodeID(req.Target.LeaderNodeID)}
		if req.Op == presenceOpRegisterRoute {
			if hash := presence.ActivationRouteHash(req.Route.OwnerNodeID, req.Route.OwnerBootID, req.Route.SessionID); hash != [16]byte{} {
				fields = append(fields, wklog.String("activation_route_hash", fmt.Sprintf("%x", hash)))
			}
		}
		a.rpcLogger().Warn(message, presencelog.AppendRecoveryProviderFailure(fields, err)...)
		return
	}
	if status != rpcStatusRejected {
		return
	}
	fields := []wklog.Field{
		wklog.Event("internal.access.node.presence_authority_rejected"),
		wklog.String("op", req.Op),
		wklog.String("status", status),
		wklog.Int("hashSlot", int(req.Target.HashSlot)),
		wklog.Uint64("slotID", uint64(req.Target.SlotID)),
		wklog.LeaderNodeID(req.Target.LeaderNodeID),
		wklog.Uint64("routeRevision", req.Target.RouteRevision),
		wklog.Uint64("authorityEpoch", req.Target.AuthorityEpoch),
		wklog.UID(req.UID),
		wklog.Int("routes", len(req.Routes)),
		wklog.Error(err),
	}
	if req.Route.UID != "" {
		fields = append(fields, wklog.UID(req.Route.UID), wklog.SessionID(req.Route.SessionID))
	}
	a.rpcLogger().Warn("presence authority rpc rejected", fields...)
}

// PresenceRPCNode sends raw RPC payloads to another internal node.
type PresenceRPCNode interface {
	CallRPC(context.Context, uint64, uint8, []byte) ([]byte, error)
}

// Client forwards presence authority calls to the target leader node.
type Client struct {
	// node is the raw cluster RPC transport used by this adapter.
	node PresenceRPCNode
}

// NewClient creates a presence authority RPC client.
func NewClient(node PresenceRPCNode) *Client {
	return &Client{node: node}
}

// RegisterRoute registers one owner route on the target authority node.
func (c *Client) RegisterRoute(ctx context.Context, target presence.RouteTarget, route presence.Route) (presence.RegisterResult, error) {
	resp, err := c.call(ctx, target, presenceRPCRequest{Op: presenceOpRegisterRoute, Target: target, Route: route})
	if err != nil {
		return presence.RegisterResult{}, err
	}
	if err := presenceRPCErrorForStatus(resp.Status); err != nil {
		return presence.RegisterResult{}, err
	}
	return resp.Register, nil
}

// CommitRoute promotes one pending authority route on the target node.
func (c *Client) CommitRoute(ctx context.Context, target presence.RouteTarget, token string) error {
	resp, err := c.call(ctx, target, presenceRPCRequest{Op: presenceOpCommitRoute, Target: target, PendingToken: token})
	if err != nil {
		return err
	}
	return presenceRPCErrorForStatus(resp.Status)
}

// AbortRoute drops one pending authority route on the target node.
func (c *Client) AbortRoute(ctx context.Context, target presence.RouteTarget, token string) error {
	resp, err := c.call(ctx, target, presenceRPCRequest{Op: presenceOpAbortRoute, Target: target, PendingToken: token})
	if err != nil {
		return err
	}
	return presenceRPCErrorForStatus(resp.Status)
}

// UnregisterRoute tombstones one exact owner route on the target node.
func (c *Client) UnregisterRoute(ctx context.Context, target presence.RouteTarget, identity presence.RouteIdentity, ownerSeq uint64) error {
	resp, err := c.call(ctx, target, presenceRPCRequest{Op: presenceOpUnregisterRoute, Target: target, Identity: identity, OwnerSeq: ownerSeq})
	if err != nil {
		return err
	}
	return presenceRPCErrorForStatus(resp.Status)
}

// EndpointsByUID reads active authority routes for one UID from the target node.
func (c *Client) EndpointsByUID(ctx context.Context, target presence.RouteTarget, uid string) ([]presence.Route, error) {
	resp, err := c.call(ctx, target, presenceRPCRequest{Op: presenceOpEndpointsByUID, Target: target, UID: uid})
	if err != nil {
		return nil, err
	}
	if err := presenceRPCErrorForStatus(resp.Status); err != nil {
		return nil, err
	}
	return resp.Endpoints, nil
}

// EndpointsByTargets resolves exact-target UID groups on one destination node.
func (c *Client) EndpointsByTargets(ctx context.Context, nodeID uint64, groups []presence.EndpointLookupGroup) ([]presence.EndpointLookupResult, error) {
	if len(groups) == 0 {
		return nil, nil
	}
	results, _, err := c.EndpointsByTargetsInto(ctx, nodeID, groups, nil, nil)
	return results, err
}

// EndpointsByTargetsInto resolves exact-target UID groups on one destination
// node while reusing caller-provided result and route backing buffers and
// pooled transport request/response slabs when supported by the node.
func (c *Client) EndpointsByTargetsInto(
	ctx context.Context,
	nodeID uint64,
	groups []presence.EndpointLookupGroup,
	dstResults []presence.EndpointLookupResult,
	dstRoutes []presence.Route,
) ([]presence.EndpointLookupResult, []presence.Route, error) {
	if len(groups) == 0 {
		return dstResults[:0], dstRoutes[:0], nil
	}
	if nodeID == 0 {
		return nil, dstRoutes[:0], fmt.Errorf("internal/access/node: presence endpoint destination node is zero")
	}
	for i, group := range groups {
		if group.Target.LeaderNodeID != nodeID {
			return nil, dstRoutes[:0], fmt.Errorf("internal/access/node: presence endpoint group %d leader %d does not match destination %d", i, group.Target.LeaderNodeID, nodeID)
		}
	}
	if c == nil || c.node == nil {
		return nil, dstRoutes[:0], fmt.Errorf("internal/access/node: presence rpc client not configured")
	}
	size, err := presenceEndpointLookupGroupsRequestSize(groups)
	if err != nil {
		return nil, dstRoutes[:0], err
	}
	var (
		results []presence.EndpointLookupResult
		routes  []presence.Route
		callErr error
	)
	if ownedBufNode, ok := c.node.(ownedBufferRPCNode); ok {
		rb, dst := transport.AcquireRPCRequestBuffer(size)
		frame := appendPresenceEndpointLookupGroupsRequest(dst, presenceOpEndpointsByTargetsID, groups)
		reqBuf := rb.Finalize(frame)
		respBuf, err := ownedBufNode.CallRPCOwnedBuffer(ctx, nodeID, PresenceAuthorityRPCServiceID, reqBuf)
		if err != nil {
			callErr = err
		} else {
			results, routes, err = decodePresenceEndpointsByTargetsResultsWithGroupsInto(respBuf.Bytes(), groups, dstResults, dstRoutes)
			respBuf.Release()
			if err != nil {
				return nil, routes[:0], err
			}
		}
	} else if ownedNode, ok := c.node.(ownedResponseRPCNode); ok {
		body := appendPresenceEndpointLookupGroupsRequest(make([]byte, 0, size), presenceOpEndpointsByTargetsID, groups)
		respBuf, err := ownedNode.CallRPCOwned(ctx, nodeID, PresenceAuthorityRPCServiceID, body)
		if err != nil {
			callErr = err
		} else {
			results, routes, err = decodePresenceEndpointsByTargetsResultsWithGroupsInto(respBuf.Bytes(), groups, dstResults, dstRoutes)
			respBuf.Release()
			if err != nil {
				return nil, routes[:0], err
			}
		}
	} else {
		body := appendPresenceEndpointLookupGroupsRequest(make([]byte, 0, size), presenceOpEndpointsByTargetsID, groups)
		responseBody, err := c.node.CallRPC(ctx, nodeID, PresenceAuthorityRPCServiceID, body)
		if err != nil {
			callErr = err
		} else {
			results, routes, err = decodePresenceEndpointsByTargetsResultsWithGroupsInto(responseBody, groups, dstResults, dstRoutes)
			if err != nil {
				return nil, routes[:0], err
			}
		}
	}
	if callErr != nil {
		if isPresenceEndpointsByTargetsUnsupported(callErr) {
			return c.endpointsByTargetsLegacy(ctx, groups), dstRoutes[:0], nil
		}
		return nil, dstRoutes[:0], callErr
	}
	if len(results) != len(groups) {
		return nil, routes[:0], fmt.Errorf("internal/access/node: presence endpoint result count %d does not match group count %d", len(results), len(groups))
	}
	return results, routes, nil
}

func (c *Client) endpointsByTargetsLegacy(ctx context.Context, groups []presence.EndpointLookupGroup) []presence.EndpointLookupResult {
	results := make([]presence.EndpointLookupResult, len(groups))
	for i, group := range groups {
		for _, uid := range group.UIDs {
			if uid == "" {
				continue
			}
			routes, err := c.EndpointsByUID(ctx, group.Target, uid)
			if err != nil {
				results[i].Err = err
				break
			}
			results[i].Routes = append(results[i].Routes, routes...)
		}
	}
	return results
}

func isPresenceEndpointsByTargetsUnsupported(err error) bool {
	if err == nil {
		return false
	}
	var remoteErr transport.RemoteError
	if !errors.As(err, &remoteErr) {
		return false
	}
	return remoteErr.Code == "remote_error" &&
		remoteErr.Message == fmt.Sprintf("internal/access/node: unknown presence op id %d", presenceOpEndpointsByTargetsID)
}

// TouchRoutes refreshes owner routes on the target authority node.
func (c *Client) TouchRoutes(ctx context.Context, target presence.RouteTarget, routes []presence.Route) error {
	resp, err := c.call(ctx, target, presenceRPCRequest{Op: presenceOpTouchRoutes, Target: target, Routes: routes})
	if err != nil {
		return err
	}
	return presenceRPCErrorForStatus(resp.Status)
}

// ApplyRouteAction applies one conflict action on the owner node.
func (c *Client) ApplyRouteAction(ctx context.Context, ownerNodeID uint64, action presence.RouteAction) error {
	op := presenceOpApplyRouteAction
	if action.ReasonCode != 0 {
		op = presenceOpApplyRouteActionWithCode
	}
	resp, err := c.callService(ctx, ownerNodeID, PresenceOwnerRPCServiceID, presenceRPCRequest{Op: op, Action: action})
	if err != nil {
		return err
	}
	return presenceRPCErrorForStatus(resp.Status)
}

func (c *Client) call(ctx context.Context, target presence.RouteTarget, req presenceRPCRequest) (presenceRPCResponse, error) {
	return c.callService(ctx, target.LeaderNodeID, PresenceAuthorityRPCServiceID, req)
}

func (c *Client) callService(ctx context.Context, nodeID uint64, serviceID uint8, req presenceRPCRequest) (presenceRPCResponse, error) {
	if c == nil || c.node == nil {
		return presenceRPCResponse{}, fmt.Errorf("internal/access/node: presence rpc client not configured")
	}
	body, err := encodePresenceRPCRequestBinary(req)
	if err != nil {
		return presenceRPCResponse{}, err
	}
	if ownedNode, ok := c.node.(ownedResponseRPCNode); ok {
		respBuf, err := ownedNode.CallRPCOwned(ctx, nodeID, serviceID, body)
		if err != nil {
			return presenceRPCResponse{}, err
		}
		resp, decErr := decodePresenceRPCResponse(respBuf.Bytes())
		respBuf.Release()
		return resp, decErr
	}
	respBody, err := c.node.CallRPC(ctx, nodeID, serviceID, body)
	if err != nil {
		return presenceRPCResponse{}, err
	}
	return decodePresenceRPCResponse(respBody)
}

func presenceRPCStatusForError(err error) string {
	switch {
	case err == nil:
		return rpcStatusOK
	case errors.Is(err, authoritypresence.ErrNotLeader):
		return rpcStatusNotLeader
	case errors.Is(err, authoritypresence.ErrStaleRoute):
		return rpcStatusStaleRoute
	case errors.Is(err, authoritypresence.ErrRouteNotReady):
		return rpcStatusRouteNotReady
	case errors.Is(err, context.Canceled):
		return rpcStatusContextCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return rpcStatusContextDeadlineExceeded
	default:
		return rpcStatusRejected
	}
}

func presenceRPCErrorForStatus(status string) error {
	switch status {
	case rpcStatusOK:
		return nil
	case rpcStatusNotLeader:
		return authoritypresence.ErrNotLeader
	case rpcStatusStaleRoute:
		return authoritypresence.ErrStaleRoute
	case rpcStatusRouteNotReady:
		return authoritypresence.ErrRouteNotReady
	case rpcStatusContextCanceled:
		return context.Canceled
	case rpcStatusContextDeadlineExceeded:
		return context.DeadlineExceeded
	case rpcStatusRejected:
		return fmt.Errorf("internal/access/node: presence rpc rejected")
	default:
		return fmt.Errorf("internal/access/node: unknown presence rpc status %q", status)
	}
}
