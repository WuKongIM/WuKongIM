package goroutine

import "fmt"

// Module is a stable, low-cardinality owner of first-party goroutines.
type Module string

const (
	ModuleApp           Module = "app"
	ModuleAPI           Module = "api"
	ModuleManager       Module = "manager"
	ModuleGateway       Module = "gateway"
	ModuleTransport     Module = "transport"
	ModuleCluster       Module = "cluster"
	ModuleController    Module = "controller"
	ModuleSlot          Module = "slot"
	ModuleChannel       Module = "channel"
	ModuleDatabase      Module = "database"
	ModulePresence      Module = "presence"
	ModuleMQTT          Module = "mqtt"
	ModuleMessage       Module = "message"
	ModuleChannelAppend Module = "channelappend"
	ModuleDelivery      Module = "delivery"
	ModuleWebhook       Module = "webhook"
	ModulePlugin        Module = "plugin"
	ModuleBackup        Module = "backup"
	ModuleCloudLease    Module = "cloudlease"
	ModuleObservability Module = "observability"
)

// TaskKind describes the lifecycle and accounting semantics of one task.
type TaskKind string

const (
	TaskKindSingleton TaskKind = "singleton"
	TaskKindFixed     TaskKind = "fixed"
	TaskKindDynamic   TaskKind = "dynamic"
	TaskKindPool      TaskKind = "pool"
	TaskKindBurst     TaskKind = "burst"
)

// PanicPolicy determines whether a recovered panic is isolated or rethrown.
type PanicPolicy string

const (
	PanicPolicyRecover PanicPolicy = "recover"
	PanicPolicyRepanic PanicPolicy = "repanic"
)

// TaskID is a stable module/task identity from the compiled catalog.
type TaskID string

// TaskSpec describes one stable managed task.
type TaskSpec struct {
	// ID is the globally unique module/task identifier.
	ID TaskID
	// Module owns the task lifecycle.
	Module Module
	// Name is the stable task name within Module.
	Name string
	// Kind determines how task health and capacity are interpreted.
	Kind TaskKind
	// PanicPolicy determines whether a panic is isolated or crashes the node.
	PanicPolicy PanicPolicy
	// Expected is the normal live count for singleton or fixed tasks.
	Expected int
	// Required marks an expected task that must be live once the node is ready.
	Required bool
}

const (
	TaskAppDetachedWorkqueue             TaskID = "app/detached_workqueue"
	TaskAppTopCollector                  TaskID = "app/top_collector"
	TaskAppPresenceTouch                 TaskID = "app/presence_touch"
	TaskAppSeedJoin                      TaskID = "app/seed_join"
	TaskAppTaskAudit                     TaskID = "app/task_audit"
	TaskAppPrometheusWait                TaskID = "app/prometheus_wait"
	TaskAppDeliveryMetadata              TaskID = "app/delivery_metadata"
	TaskAppBenchTerminalPrepare          TaskID = "app/bench_terminal_prepare"
	TaskAPIHTTPServe                     TaskID = "api/http_serve"
	TaskManagerHTTPServe                 TaskID = "manager/http_serve"
	TaskManagerSnapshotFanout            TaskID = "manager/goroutine_snapshot_fanout"
	TaskManagerDiagnosticsFanout         TaskID = "manager/diagnostics_fanout"
	TaskManagerLatestMessagesFanout      TaskID = "manager/latest_messages_fanout"
	TaskManagerOpsMCPAuditFanout         TaskID = "manager/ops_mcp_audit_fanout"
	TaskManagerPrometheusQueryFanout     TaskID = "manager/prometheus_query_fanout"
	TaskGatewayAsyncDispatch             TaskID = "gateway/async_dispatch"
	TaskGatewayAsyncAuth                 TaskID = "gateway/async_auth"
	TaskGatewayIdleMonitor               TaskID = "gateway/idle_monitor"
	TaskGatewayTransportActor            TaskID = "gateway/transport_actor"
	TaskGatewayTransportServe            TaskID = "gateway/transport_serve"
	TaskGatewayAsyncDrain                TaskID = "gateway/async_drain"
	TaskDeliveryManagerAsync             TaskID = "delivery/manager_async"
	TaskOnlineDeliveryWorker             TaskID = "delivery/worker"
	TaskOnlineDeliveryLifecycle          TaskID = "delivery/lifecycle"
	TaskOnlineDeliveryOwnerPush          TaskID = "delivery/owner_push"
	TaskWebhookNotify                    TaskID = "webhook/notify"
	TaskWebhookOnline                    TaskID = "webhook/online"
	TaskWebhookSessionStatus             TaskID = "webhook/session_status"
	TaskWebhookAgentLoopLimit            TaskID = "webhook/agent_loop_limit"
	TaskWebhookOffline                   TaskID = "webhook/offline"
	TaskTransportConnRead                TaskID = "transport/conn_read"
	TaskTransportConnWrite               TaskID = "transport/conn_write"
	TaskTransportRPCService              TaskID = "transport/rpc_service"
	TaskTransportRPCExecutor             TaskID = "transport/rpc_executor"
	TaskTransportRPCExecutorRelease      TaskID = "transport/rpc_executor_release"
	TaskTransportClientObserver          TaskID = "transport/client_observer"
	TaskTransportServerObserver          TaskID = "transport/server_observer"
	TaskTransportServerShutdown          TaskID = "transport/server_shutdown"
	TaskTransportClientShutdown          TaskID = "transport/client_shutdown"
	TaskTransportAccept                  TaskID = "transport/accept"
	TaskTransportConnectionCleanup       TaskID = "transport/connection_cleanup"
	TaskClusterNodeControlWatch          TaskID = "cluster/node_control_watch"
	TaskClusterRuntimeControlWatch       TaskID = "cluster/runtime_control_watch"
	TaskClusterHealthReport              TaskID = "cluster/health_report"
	TaskClusterTaskReconcile             TaskID = "cluster/task_reconcile"
	TaskClusterPreferredLeader           TaskID = "cluster/preferred_leader"
	TaskClusterChannelTick               TaskID = "cluster/channel_tick"
	TaskClusterChannelRetention          TaskID = "cluster/channel_retention"
	TaskClusterChannelMigration          TaskID = "cluster/channel_migration"
	TaskClusterSlotLeaderRefresh         TaskID = "cluster/slot_leader_refresh"
	TaskClusterRemoteSlotLeaderRefresh   TaskID = "cluster/remote_slot_leader_refresh"
	TaskClusterRemoteSlotLeaderProbe     TaskID = "cluster/remote_slot_leader_probe"
	TaskClusterChannelPromiseActivation  TaskID = "cluster/channel_promise_activation"
	TaskClusterRaftTransport             TaskID = "cluster/raft_transport"
	TaskClusterObserveLoop               TaskID = "cluster/observe_loop"
	TaskClusterMembershipBatch           TaskID = "cluster/membership_batch"
	TaskClusterMetaCreateBatch           TaskID = "cluster/meta_create_batch"
	TaskClusterMQTTCopy                  TaskID = "cluster/mqtt_copy"
	TaskClusterColdReadActivation        TaskID = "cluster/conversation_cold_read_activation"
	TaskClusterChannelReadFanout         TaskID = "cluster/channel_read_fanout"
	TaskControllerRaftRun                TaskID = "controller/raft_run"
	TaskControllerRaftApply              TaskID = "controller/raft_apply_scheduler"
	TaskControllerRefresh                TaskID = "controller/refresh_loop"
	TaskSlotRaftWorker                   TaskID = "slot/raft_worker"
	TaskSlotRaftTicker                   TaskID = "slot/raft_ticker"
	TaskSlotRaftApplyWorker              TaskID = "slot/raft_apply_worker"
	TaskSlotConditionWaiter              TaskID = "slot/condition_waiter"
	TaskSlotMessageUpdateRead            TaskID = "slot/message_update_read"
	TaskSlotPermissionBatch              TaskID = "slot/permission_batch"
	TaskSlotRuntimeMetaBatch             TaskID = "slot/runtime_meta_batch"
	TaskChannelReactor                   TaskID = "channel/reactor"
	TaskChannelReactorClose              TaskID = "channel/reactor_close"
	TaskChannelStoreClose                TaskID = "channel/store_close"
	TaskChannelTaskCancellation          TaskID = "channel/task_cancellation"
	TaskChannelWorkerPool                TaskID = "channel/worker_pool"
	TaskChannelQuorumOwner               TaskID = "channel/quorum_owner"
	TaskDatabaseRaftWriteWorker          TaskID = "database/raft_write_worker"
	TaskDatabaseRaftSnapshotGC           TaskID = "database/raft_snapshot_gc"
	TaskDatabaseLatestMigration          TaskID = "database/latest_migration"
	TaskDatabaseBackupStream             TaskID = "database/backup_stream"
	TaskDatabaseCommitCoordinator        TaskID = "database/commit_coordinator"
	TaskPresenceBatchResolve             TaskID = "presence/batch_resolve"
	TaskPresenceRecoveryScheduler        TaskID = "presence/recovery_scheduler"
	TaskPresenceUnregister               TaskID = "presence/unregister"
	TaskMQTTWillScheduler                TaskID = "mqtt/will_scheduler"
	TaskMQTTConsumerScheduler            TaskID = "mqtt/consumer_scheduler"
	TaskMQTTConsumerWorker               TaskID = "mqtt/consumer_worker"
	TaskMQTTWillWorker                   TaskID = "mqtt/will_worker"
	TaskMQTTDeadlineWorker               TaskID = "mqtt/deadline_worker"
	TaskMQTTOwnerSweeper                 TaskID = "mqtt/owner_sweeper"
	TaskMQTTReplayWorker                 TaskID = "mqtt/replay_worker"
	TaskMQTTReplayConfirmation           TaskID = "mqtt/replay_confirmation"
	TaskMQTTConnectionScheduler          TaskID = "mqtt/connection_scheduler"
	TaskMQTTConnectionWorker             TaskID = "mqtt/connection_worker"
	TaskMQTTDeliveryScheduler            TaskID = "mqtt/delivery_scheduler"
	TaskMQTTDeliveryWorker               TaskID = "mqtt/delivery_worker"
	TaskMessagePermissionBatch           TaskID = "message/permission_batch"
	TaskMessageDirectoryBatch            TaskID = "message/directory_batch"
	TaskMessageDirectoryProjector        TaskID = "message/directory_projector"
	TaskMessageDirectoryScanner          TaskID = "message/directory_scanner"
	TaskMessageDirectoryWorker           TaskID = "message/directory_worker"
	TaskMessageUpdateWorker              TaskID = "message/update_worker"
	TaskMessageUpdateDispatch            TaskID = "message/update_dispatch"
	TaskChannelAppendRouter              TaskID = "channelappend/router"
	TaskChannelAppendPoolRelease         TaskID = "channelappend/pool_release"
	TaskChannelAppendAdvanceScheduler    TaskID = "channelappend/advance_scheduler"
	TaskChannelAppendMetrics             TaskID = "channelappend/metrics"
	TaskChannelAppendWriterAdvance       TaskID = "channelappend/writer_advance"
	TaskChannelAppendWorkerPool          TaskID = "channelappend/worker_pool"
	TaskChannelAppendStopDrain           TaskID = "channelappend/stop_drain"
	TaskChannelAppendPostCommitRetry     TaskID = "channelappend/post_commit_retry"
	TaskPluginChannelOwnerInit           TaskID = "plugin/channel_owner_init"
	TaskPluginHookWorker                 TaskID = "plugin/hook_worker"
	TaskPluginHookFinalize               TaskID = "plugin/hook_finalize"
	TaskPluginLifecycleClose             TaskID = "plugin/lifecycle_close"
	TaskPluginWatcher                    TaskID = "plugin/watcher"
	TaskPluginProcessWait                TaskID = "plugin/process_wait"
	TaskPluginStopCallback               TaskID = "plugin/stop_callback"
	TaskBackupScheduledCoordinator       TaskID = "backup/scheduled_coordinator"
	TaskBackupCoordinatorFenceMonitor    TaskID = "backup/coordinator_fence_monitor"
	TaskBackupScheduledSlotExport        TaskID = "backup/scheduled_slot_export"
	TaskCloudLeaseQuoteOffer             TaskID = "cloudlease/quote_offer"
	TaskObservabilityDashboard           TaskID = "observability/dashboard"
	TaskObservabilityOpsMCPMetricsFanout TaskID = "observability/ops_mcp_metrics_fanout"
)

var defaultTaskCatalog = []TaskSpec{
	{ID: TaskAppDetachedWorkqueue, Module: ModuleApp, Name: "detached_workqueue", Kind: TaskKindPool, PanicPolicy: PanicPolicyRecover},
	{ID: TaskAppTopCollector, Module: ModuleApp, Name: "top_collector", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskAppPresenceTouch, Module: ModuleApp, Name: "presence_touch", Kind: TaskKindFixed, PanicPolicy: PanicPolicyRepanic, Expected: 2},
	{ID: TaskAppSeedJoin, Module: ModuleApp, Name: "seed_join", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskAppTaskAudit, Module: ModuleApp, Name: "task_audit", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskAppPrometheusWait, Module: ModuleApp, Name: "prometheus_wait", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRecover, Expected: 1},
	{ID: TaskAppDeliveryMetadata, Module: ModuleApp, Name: "delivery_metadata", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskAppBenchTerminalPrepare, Module: ModuleApp, Name: "bench_terminal_prepare", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskAPIHTTPServe, Module: ModuleAPI, Name: "http_serve", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskManagerHTTPServe, Module: ModuleManager, Name: "http_serve", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskManagerSnapshotFanout, Module: ModuleManager, Name: "goroutine_snapshot_fanout", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskManagerDiagnosticsFanout, Module: ModuleManager, Name: "diagnostics_fanout", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskManagerLatestMessagesFanout, Module: ModuleManager, Name: "latest_messages_fanout", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskManagerOpsMCPAuditFanout, Module: ModuleManager, Name: "ops_mcp_audit_fanout", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskManagerPrometheusQueryFanout, Module: ModuleManager, Name: "prometheus_query_fanout", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskGatewayAsyncDispatch, Module: ModuleGateway, Name: "async_dispatch", Kind: TaskKindPool, PanicPolicy: PanicPolicyRecover},
	{ID: TaskGatewayAsyncAuth, Module: ModuleGateway, Name: "async_auth", Kind: TaskKindPool, PanicPolicy: PanicPolicyRecover},
	{ID: TaskGatewayIdleMonitor, Module: ModuleGateway, Name: "idle_monitor", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskGatewayTransportActor, Module: ModuleGateway, Name: "transport_actor", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskGatewayTransportServe, Module: ModuleGateway, Name: "transport_serve", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskGatewayAsyncDrain, Module: ModuleGateway, Name: "async_drain", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskDeliveryManagerAsync, Module: ModuleDelivery, Name: "manager_async", Kind: TaskKindPool, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskOnlineDeliveryWorker, Module: ModuleDelivery, Name: "worker", Kind: TaskKindPool, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskOnlineDeliveryLifecycle, Module: ModuleDelivery, Name: "lifecycle", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskOnlineDeliveryOwnerPush, Module: ModuleDelivery, Name: "owner_push", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskWebhookNotify, Module: ModuleWebhook, Name: "notify", Kind: TaskKindPool, PanicPolicy: PanicPolicyRecover},
	{ID: TaskWebhookOnline, Module: ModuleWebhook, Name: "online", Kind: TaskKindPool, PanicPolicy: PanicPolicyRecover},
	{ID: TaskWebhookSessionStatus, Module: ModuleWebhook, Name: "session_status", Kind: TaskKindPool, PanicPolicy: PanicPolicyRecover},
	{ID: TaskWebhookAgentLoopLimit, Module: ModuleWebhook, Name: "agent_loop_limit", Kind: TaskKindPool, PanicPolicy: PanicPolicyRecover},
	{ID: TaskWebhookOffline, Module: ModuleWebhook, Name: "offline", Kind: TaskKindPool, PanicPolicy: PanicPolicyRecover},
	{ID: TaskTransportConnRead, Module: ModuleTransport, Name: "conn_read", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskTransportConnWrite, Module: ModuleTransport, Name: "conn_write", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskTransportRPCService, Module: ModuleTransport, Name: "rpc_service", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskTransportRPCExecutor, Module: ModuleTransport, Name: "rpc_executor", Kind: TaskKindPool, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskTransportRPCExecutorRelease, Module: ModuleTransport, Name: "rpc_executor_release", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskTransportClientObserver, Module: ModuleTransport, Name: "client_observer", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskTransportServerObserver, Module: ModuleTransport, Name: "server_observer", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskTransportClientShutdown, Module: ModuleTransport, Name: "client_shutdown", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskTransportServerShutdown, Module: ModuleTransport, Name: "server_shutdown", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskTransportAccept, Module: ModuleTransport, Name: "accept", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1, Required: true},
	{ID: TaskTransportConnectionCleanup, Module: ModuleTransport, Name: "connection_cleanup", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRecover},
	{ID: TaskClusterNodeControlWatch, Module: ModuleCluster, Name: "node_control_watch", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1, Required: true},
	{ID: TaskClusterRuntimeControlWatch, Module: ModuleCluster, Name: "runtime_control_watch", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1, Required: true},
	{ID: TaskClusterHealthReport, Module: ModuleCluster, Name: "health_report", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskClusterTaskReconcile, Module: ModuleCluster, Name: "task_reconcile", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskClusterPreferredLeader, Module: ModuleCluster, Name: "preferred_leader", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskClusterChannelTick, Module: ModuleCluster, Name: "channel_tick", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskClusterChannelRetention, Module: ModuleCluster, Name: "channel_retention", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskClusterChannelMigration, Module: ModuleCluster, Name: "channel_migration", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskClusterSlotLeaderRefresh, Module: ModuleCluster, Name: "slot_leader_refresh", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	// The remote observation loop and its bounded per-round peer probes run
	// beside the local loop; sharing one singleton ID reported critical.
	{ID: TaskClusterRemoteSlotLeaderRefresh, Module: ModuleCluster, Name: "remote_slot_leader_refresh", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskClusterRemoteSlotLeaderProbe, Module: ModuleCluster, Name: "remote_slot_leader_probe", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	// Paced one-way activation of Channel authority promises; exits once active.
	{ID: TaskClusterChannelPromiseActivation, Module: ModuleCluster, Name: "channel_promise_activation", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskClusterRaftTransport, Module: ModuleCluster, Name: "raft_transport", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskClusterObserveLoop, Module: ModuleCluster, Name: "observe_loop", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskClusterMembershipBatch, Module: ModuleCluster, Name: "membership_batch", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskClusterMetaCreateBatch, Module: ModuleCluster, Name: "meta_create_batch", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskClusterMQTTCopy, Module: ModuleCluster, Name: "mqtt_copy", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskClusterColdReadActivation, Module: ModuleCluster, Name: "conversation_cold_read_activation", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskClusterChannelReadFanout, Module: ModuleCluster, Name: "channel_read_fanout", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskControllerRaftRun, Module: ModuleController, Name: "raft_run", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskControllerRaftApply, Module: ModuleController, Name: "raft_apply_scheduler", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskControllerRefresh, Module: ModuleController, Name: "refresh_loop", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskSlotRaftWorker, Module: ModuleSlot, Name: "raft_worker", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskSlotRaftTicker, Module: ModuleSlot, Name: "raft_ticker", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskSlotRaftApplyWorker, Module: ModuleSlot, Name: "raft_apply_worker", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskSlotConditionWaiter, Module: ModuleSlot, Name: "condition_waiter", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRecover},
	{ID: TaskSlotMessageUpdateRead, Module: ModuleSlot, Name: "message_update_read", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskSlotPermissionBatch, Module: ModuleSlot, Name: "permission_batch", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskSlotRuntimeMetaBatch, Module: ModuleSlot, Name: "runtime_meta_batch", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskChannelReactor, Module: ModuleChannel, Name: "reactor", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskChannelReactorClose, Module: ModuleChannel, Name: "reactor_close", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskChannelStoreClose, Module: ModuleChannel, Name: "store_close", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskChannelTaskCancellation, Module: ModuleChannel, Name: "task_cancellation", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRecover},
	{ID: TaskChannelWorkerPool, Module: ModuleChannel, Name: "worker_pool", Kind: TaskKindPool, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskChannelQuorumOwner, Module: ModuleChannel, Name: "quorum_owner", Kind: TaskKindPool, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskDatabaseRaftWriteWorker, Module: ModuleDatabase, Name: "raft_write_worker", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskDatabaseRaftSnapshotGC, Module: ModuleDatabase, Name: "raft_snapshot_gc", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskDatabaseLatestMigration, Module: ModuleDatabase, Name: "latest_migration", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskDatabaseBackupStream, Module: ModuleDatabase, Name: "backup_stream", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRecover},
	{ID: TaskDatabaseCommitCoordinator, Module: ModuleDatabase, Name: "commit_coordinator", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskPresenceBatchResolve, Module: ModulePresence, Name: "batch_resolve", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskPresenceRecoveryScheduler, Module: ModulePresence, Name: "recovery_scheduler", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskPresenceUnregister, Module: ModulePresence, Name: "unregister", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRecover},
	{ID: TaskMQTTWillScheduler, Module: ModuleMQTT, Name: "will_scheduler", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskMQTTConsumerScheduler, Module: ModuleMQTT, Name: "consumer_scheduler", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskMQTTConsumerWorker, Module: ModuleMQTT, Name: "consumer_worker", Kind: TaskKindPool, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskMQTTWillWorker, Module: ModuleMQTT, Name: "will_worker", Kind: TaskKindPool, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskMQTTDeadlineWorker, Module: ModuleMQTT, Name: "deadline_worker", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskMQTTOwnerSweeper, Module: ModuleMQTT, Name: "owner_sweeper", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskMQTTReplayWorker, Module: ModuleMQTT, Name: "replay_worker", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskMQTTReplayConfirmation, Module: ModuleMQTT, Name: "replay_confirmation", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskMQTTConnectionScheduler, Module: ModuleMQTT, Name: "connection_scheduler", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskMQTTConnectionWorker, Module: ModuleMQTT, Name: "connection_worker", Kind: TaskKindPool, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskMQTTDeliveryScheduler, Module: ModuleMQTT, Name: "delivery_scheduler", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskMQTTDeliveryWorker, Module: ModuleMQTT, Name: "delivery_worker", Kind: TaskKindPool, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskMessagePermissionBatch, Module: ModuleMessage, Name: "permission_batch", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskMessageDirectoryBatch, Module: ModuleMessage, Name: "directory_batch", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskMessageDirectoryProjector, Module: ModuleMessage, Name: "directory_projector", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskMessageDirectoryScanner, Module: ModuleMessage, Name: "directory_scanner", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskMessageUpdateWorker, Module: ModuleMessage, Name: "update_worker", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskMessageUpdateDispatch, Module: ModuleMessage, Name: "update_dispatch", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskMessageDirectoryWorker, Module: ModuleMessage, Name: "directory_worker", Kind: TaskKindFixed, PanicPolicy: PanicPolicyRepanic, Expected: 8},
	{ID: TaskChannelAppendRouter, Module: ModuleChannelAppend, Name: "router", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskChannelAppendPoolRelease, Module: ModuleChannelAppend, Name: "pool_release", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskChannelAppendAdvanceScheduler, Module: ModuleChannelAppend, Name: "advance_scheduler", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskChannelAppendMetrics, Module: ModuleChannelAppend, Name: "metrics", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskChannelAppendWriterAdvance, Module: ModuleChannelAppend, Name: "writer_advance", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskChannelAppendWorkerPool, Module: ModuleChannelAppend, Name: "worker_pool", Kind: TaskKindPool, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskChannelAppendStopDrain, Module: ModuleChannelAppend, Name: "stop_drain", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskChannelAppendPostCommitRetry, Module: ModuleChannelAppend, Name: "post_commit_retry", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskPluginChannelOwnerInit, Module: ModulePlugin, Name: "channel_owner_init", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskPluginHookWorker, Module: ModulePlugin, Name: "hook_worker", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskPluginHookFinalize, Module: ModulePlugin, Name: "hook_finalize", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskPluginLifecycleClose, Module: ModulePlugin, Name: "lifecycle_close", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskPluginWatcher, Module: ModulePlugin, Name: "watcher", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskPluginProcessWait, Module: ModulePlugin, Name: "process_wait", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRecover},
	{ID: TaskPluginStopCallback, Module: ModulePlugin, Name: "stop_callback", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
	{ID: TaskBackupScheduledCoordinator, Module: ModuleBackup, Name: "scheduled_coordinator", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskBackupCoordinatorFenceMonitor, Module: ModuleBackup, Name: "coordinator_fence_monitor", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskBackupScheduledSlotExport, Module: ModuleBackup, Name: "scheduled_slot_export", Kind: TaskKindDynamic, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskCloudLeaseQuoteOffer, Module: ModuleCloudLease, Name: "quote_offer", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRepanic},
	{ID: TaskObservabilityDashboard, Module: ModuleObservability, Name: "dashboard", Kind: TaskKindSingleton, PanicPolicy: PanicPolicyRepanic, Expected: 1},
	{ID: TaskObservabilityOpsMCPMetricsFanout, Module: ModuleObservability, Name: "ops_mcp_metrics_fanout", Kind: TaskKindBurst, PanicPolicy: PanicPolicyRecover},
}

func buildCatalog(specs []TaskSpec) (map[TaskID]TaskSpec, error) {
	catalog := make(map[TaskID]TaskSpec, len(specs))
	for _, spec := range specs {
		if spec.ID == "" || spec.Module == "" || spec.Name == "" || spec.Kind == "" || spec.PanicPolicy == "" {
			return nil, fmt.Errorf("goroutine: incomplete task spec: %+v", spec)
		}
		if TaskID(string(spec.Module)+"/"+spec.Name) != spec.ID {
			return nil, fmt.Errorf("goroutine: task %q does not match module/name", spec.ID)
		}
		if _, exists := catalog[spec.ID]; exists {
			return nil, fmt.Errorf("goroutine: duplicate task %q", spec.ID)
		}
		if spec.Required && spec.Expected <= 0 {
			return nil, fmt.Errorf("goroutine: required task %q must declare a positive expected count", spec.ID)
		}
		if spec.Kind == TaskKindFixed && spec.Expected <= 0 {
			return nil, fmt.Errorf("goroutine: fixed task %q must declare a positive expected count", spec.ID)
		}
		catalog[spec.ID] = spec
	}
	return catalog, nil
}
