package app

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	accessapi "github.com/WuKongIM/WuKongIM/internal/access/api"
	accessgateway "github.com/WuKongIM/WuKongIM/internal/access/gateway"
	accessnode "github.com/WuKongIM/WuKongIM/internal/access/node"
	accessops "github.com/WuKongIM/WuKongIM/internal/access/opsmcp"
	clusterinfra "github.com/WuKongIM/WuKongIM/internal/infra/cluster"
	obsdiagnostics "github.com/WuKongIM/WuKongIM/internal/observability/diagnostics"
	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	"github.com/WuKongIM/WuKongIM/internal/runtime/messageupdates"
	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	runtimeops "github.com/WuKongIM/WuKongIM/internal/runtime/opsmcp"
	"github.com/WuKongIM/WuKongIM/internal/runtime/persondirectory"
	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	backupusecase "github.com/WuKongIM/WuKongIM/internal/usecase/backup"
	"github.com/WuKongIM/WuKongIM/internal/usecase/benchterminal"
	channelusecase "github.com/WuKongIM/WuKongIM/internal/usecase/channel"
	cmdsyncusecase "github.com/WuKongIM/WuKongIM/internal/usecase/cmdsync"
	conversationusecase "github.com/WuKongIM/WuKongIM/internal/usecase/conversation"
	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	pluginusecase "github.com/WuKongIM/WuKongIM/internal/usecase/plugin"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	userusecase "github.com/WuKongIM/WuKongIM/internal/usecase/user"
	"github.com/WuKongIM/WuKongIM/pkg/cluster"
	"github.com/WuKongIM/WuKongIM/pkg/dataformat"
	"github.com/WuKongIM/WuKongIM/pkg/db"
	"github.com/WuKongIM/WuKongIM/pkg/gateway"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	obsmetrics "github.com/WuKongIM/WuKongIM/pkg/metrics"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
	"github.com/bwmarrin/snowflake"
)

// ClusterRuntime is the cluster lifecycle surface used by the app root.
type ClusterRuntime interface {
	Start(context.Context) error
	Stop(context.Context) error
}

// GatewayRuntime is the gateway lifecycle surface used by the app root.
type GatewayRuntime interface {
	Start() error
	Stop() error
}

// APIRuntime is the HTTP API lifecycle surface used by the app root.
type APIRuntime interface {
	Start() error
	Stop(context.Context) error
}

// ManagerRuntime is the manager HTTP lifecycle surface used by the app root.
type ManagerRuntime interface {
	Start() error
	Stop(context.Context) error
}

// WorkerRuntime is a background app worker managed inside the lifecycle.
type WorkerRuntime interface {
	Start(context.Context) error
	Stop(context.Context) error
}

type seedJoinRuntime interface {
	WorkerRuntime
	WaitForAdmission(context.Context) error
}

// Option customizes App construction.
type Option func(*App)

// App is the internal composition root for cluster, message, and gateway runtimes.
type App struct {
	cfg Config
	// buildVersion is the release version reported by this process to cluster management views.
	buildVersion string
	// buildIdentity is immutable creator provenance passed to fresh node directories.
	buildIdentity dataformat.Build
	cluster       ClusterRuntime
	api           APIRuntime
	manager       ManagerRuntime
	// opsMCPEndpoint serves stateless MCP on every configured Manager listener.
	opsMCPEndpoint *accessops.Endpoint
	// opsMCPCalls owns node-local rate budgets and rotated audit output.
	opsMCPCalls         *runtimeops.CallControl
	gateway             GatewayRuntime
	handler             *accessgateway.Handler
	messages            *message.App
	apiMessages         accessapi.MessageUsecase
	channelAppends      *channelappend.Group
	channelAppendRouter *channelappend.Router
	// channelSubmissions owns bounded gateway routing until ordered completion.
	channelSubmissions *channelappend.OrderedSubmitter
	// deferredGatewayMessages is set only for the default, fully wired usecase.
	deferredGatewayMessages *message.App
	channelAppendMetadata   *clusterinfra.ChannelAppendMetadataCache
	// mqtt owns the optional entry and its joined runtime lifecycle.
	mqtt *mqttProduct
	// mqttInboxWrites enables full-cluster preparation for future person sources.
	// Product MQTT and focused module integrations share the same appender gate.
	mqttInboxWrites bool
	// benchTerminal owns the one-shot terminal drain and opaque grant for one
	// benchmark product-process generation.
	benchTerminal *benchterminal.Controller
	// messageIDs owns the node-scoped allocator so activated restore fences can
	// be installed before ordinary traffic starts.
	messageIDs *nodeMessageIDs
	// pluginRuntime owns the node-local plugin process/socket runtime.
	pluginRuntime WorkerRuntime
	// pluginHook owns the bounded PersistAfter worker that drains durable commit side effects.
	pluginHook WorkerRuntime
	// pluginPersistAfter adapts durable committed envelopes into plugin PersistAfter events.
	pluginPersistAfter channelappend.PersistAfterEnqueuer
	// pluginReceive adapts offline recipient events into plugin Receive events.
	pluginReceive channelappend.OfflineRecipientObserver
	// webhook owns bounded best-effort webhook delivery workers.
	webhook WorkerRuntime
	// beforeSendWebhook owns synchronous admission independently of notification workers.
	beforeSendWebhook *message.BeforeSendWebhook
	// webhookNotify adapts durable committed envelopes into msg.notify webhook events.
	webhookNotify channelappend.PersistAfterEnqueuer
	// webhookOffline adapts offline recipient batches into msg.offline webhook events.
	webhookOffline channelappend.OfflineRecipientsObserver
	// webhookPresence adapts owner-local online status transitions into webhook events.
	webhookPresence presence.OnlineStatusObserver
	// webhookAgentLoop adapts rate-limited AgentGroup anti-loop soft-freeze alerts into webhook events.
	webhookAgentLoop channelappend.AgentLoopAlertObserver
	// plugins exposes v2 plugin lifecycle and hook usecases.
	plugins       *pluginusecase.App
	channels      *channelusecase.App
	cmdSync       *cmdsyncusecase.App
	conversations *conversationusecase.App
	users         *userusecase.App
	// onlineDelivery owns canonical recipient-plan processing and owner-local ACK state.
	onlineDelivery *runtimedelivery.Runtime
	// deliveryRemoteClient coalesces remote owner-node PushOwnerCounts bursts onto RPCDeliveryPushBatch.
	deliveryRemoteClient *accessnode.DeliveryPushBatchClient
	// deliveryWorker owns the canonical delivery runtime lifecycle.
	deliveryWorker WorkerRuntime
	// personDirectoryProjector materializes UID-owned directory rows from
	// durable source-Slot tasks using one scanner and fixed workers.
	personDirectoryProjector *persondirectory.Projector
	// messageUpdateWorker repairs durable body-free edit notifications.
	messageUpdateWorker     *messageupdates.Worker
	messageUpdateHintsReady bool
	// messageChannelStore owns the request-side durable directory admission
	// batcher and must be sealed before the cluster runtime stops.
	messageChannelStore *clusterinfra.ChannelMetadataStore
	// seedJoinLoop retries pre-membership JoinNode RPCs and gates entry startup until admission is observed.
	seedJoinLoop seedJoinRuntime
	// deliverySubscribers scans durable non-person channel subscribers when provided.
	deliverySubscribers     channelappend.SubscriberSource
	deliveryMeta            *deliveryMetaStore
	presence                *presence.App
	presenceAuthorityClient *clusterinfra.PresenceAuthorityClient
	online                  *online.Registry
	presenceDirectory       *authoritypresence.Directory
	// presenceRecovery owns bounded recovery work until its real owners join.
	presenceRecovery interface{ Close(context.Context) error }
	// reopenPresenceRecovery replaces a drained cohort after startup rollback.
	reopenPresenceRecovery func()
	presenceWorker         WorkerRuntime
	metrics                *obsmetrics.Registry
	// goroutines is the always-on process supervisor shared by first-party runtimes.
	goroutines *goruntimeregistry.Registry
	// goroutineBaseline excludes tasks that predate this App from its shutdown wait.
	goroutineBaseline goruntimeregistry.Baseline
	// channelRuntimeSummary aggregates active Channel runtime counts for manager node reads.
	channelRuntimeSummary *channelRuntimeSummaryCollector
	// top is the optional node-local collector used by /top/v1/snapshot.
	top         WorkerRuntime
	topProvider accessapi.TopSnapshotProvider
	topStarted  bool
	// prometheus is the optional child Prometheus process managed by the app lifecycle.
	prometheus WorkerRuntime
	// diagnostics stores sampled send-path trace events for app-local queries.
	diagnostics *obsdiagnostics.Store
	// attemptSummaries is separately enabled and never owns business work.
	attemptSummaries *obsdiagnostics.AttemptStore
	// diagnosticsTracking stores dynamic diagnostics sampling rules.
	diagnosticsTracking *obsdiagnostics.TrackingRules
	// diagnosticsRestore restores the process-wide sendtrace sink installed by this app.
	diagnosticsRestore func()
	// controllerTaskAudit stores retained Controller task history for manager reads.
	controllerTaskAudit *controllerTaskAuditRuntime
	// backup owns Manager-facing scheduled full-backup operations.
	backup *backupusecase.ManagementService
	// scheduledBackup owns the durable plan and job state machine.
	scheduledBackup *backupusecase.ScheduledService
	// restore owns current-cluster maintenance restore admission.
	restore *backupusecase.RestoreService
	// backupRuntime owns leader-only scheduling and resumable backup/restore work.
	backupRuntime WorkerRuntime
	// restoreMaintenance mirrors the Controller fence for entry quiescence.
	restoreMaintenance atomic.Bool
	// restoreReadFence packs a transition sequence with the active bit so HTTP
	// content reads can reject restore overlap without a second Controller read.
	restoreReadFence atomic.Uint64
	// restoreSideEffectsMu serializes drain/suspend/resume around one restore.
	restoreSideEffectsMu        sync.Mutex
	restoreSideEffectsSuspended bool
	// restoreAdmissionMu orders maintenance reopen against terminal shutdown.
	// Once stopped, an observer can never admit a new Gateway connection.
	restoreAdmissionMu      sync.Mutex
	restoreAdmissionStopped bool
	logger                  wklog.Logger
	// startupConsole renders the human-facing startup lifecycle when console output is enabled.
	startupConsole *startupConsole

	lifecycleMu            sync.Mutex
	started                bool
	stopped                bool
	clusterStarted         bool
	seedJoinStarted        bool
	presenceStarted        bool
	channelAppendStarted   bool
	deliveryStarted        bool
	personDirectoryStarted bool
	pluginRuntimeStarted   bool
	pluginHookStarted      bool
	webhookStarted         bool
	backupRuntimeStarted   bool
	apiStarted             bool
	managerStarted         bool
	prometheusStarted      bool
	gatewayStarted         bool
	// gatewayReady reports whether a configured gateway runtime has completed
	// Start and has not entered shutdown, allowing /readyz to inspect admission
	// readiness without blocking on lifecycleMu.
	gatewayReady   atomic.Bool
	deliveryErrors atomic.Uint64
}

// New creates an internal App.
func New(cfg Config, opts ...Option) (*App, error) {
	return NewWithContext(context.Background(), cfg, opts...)
}

// NewWithContext permits startup migration to stop at a durable retry boundary.
func NewWithContext(ctx context.Context, cfg Config, opts ...Option) (*App, error) {
	if ctx == nil {
		return nil, fmt.Errorf("startup context is nil")
	}
	app := &App{cfg: cfg}
	constructionOK := false
	defer func() {
		if !constructionOK {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = app.Stop(cleanupCtx)
		}
	}()

	if err := app.applyConfigDefaults(); err != nil {
		return nil, err
	}
	app.applyOptions(opts)
	app.mqttInboxWrites = app.mqttInboxWrites || app.cfg.MQTT.Enabled
	clusterCfg := defaultClusterConfig(app.cfg)
	clusterCfg.Storage.MQTTNodeBytes = app.cfg.MQTT.StorageNodeBytes
	clusterCfg.Storage.MQTTClusterBytes = app.cfg.MQTT.StorageClusterBytes
	clusterCfg.CreatedBy = app.buildIdentity
	clusterCfg.CreatedBy.Version = app.buildVersion
	// Inspect freshness before a nested log directory can make the root nonempty.
	// An injected cluster owns its own data-directory lifecycle.
	if app.cluster == nil {
		var lastStage string
		var lastReport time.Time
		if err := db.UpgradeFormat1(ctx, clusterCfg.DataDir, clusterCfg.Control.StateDir, func(stage string) {
			if stage != lastStage || time.Since(lastReport) >= 5*time.Second {
				fmt.Fprintf(os.Stderr, "wukongim: format 1 -> 2: %s\n", stage)
				lastStage, lastReport = stage, time.Now()
			}
		}); err != nil {
			return nil, err
		}
		if err := dataformat.EnsureFresh(clusterCfg.DataDir, clusterCfg.CreatedBy, clusterCfg.Control.StateDir); err != nil {
			return nil, err
		}
	}
	app.ensureStartupConsole()
	if err := app.ensureLogger(); err != nil {
		return nil, err
	}

	clusterCfg.Logger = app.logger.Named("cluster")
	clusterCfg.MaintenanceObserver = appMaintenanceObserver{
		app: app, next: clusterCfg.MaintenanceObserver,
	}
	app.wireControllerTaskAudit(&clusterCfg)
	app.configureObservability(&clusterCfg)
	app.goroutineBaseline = app.goroutines.Baseline()
	if err := app.ensureCluster(clusterCfg); err != nil {
		return nil, err
	}
	messageIDs, err := newNodeMessageIDs(clusterCfg.NodeID)
	if err != nil {
		return nil, fmt.Errorf("internal/app: create message id generator: %w", err)
	}
	app.messageIDs = messageIDs
	if imported, found, err := cluster.ReadOfflineImportSeal(clusterCfg.DataDir); err != nil {
		return nil, err
	} else if found {
		if err := messageIDs.SetFloor(imported.MaxMessageID); err != nil {
			return nil, err
		}
	}

	app.ensureOnlineRegistry()
	if err := app.wireWebhook(); err != nil {
		return nil, err
	}
	app.wireDeliveryMetadata()
	app.wireChannels()
	if err := app.wirePersonDirectoryProjector(); err != nil {
		return nil, err
	}
	conversationReadStore := app.newConversationReadStore()
	if err := app.wirePresence(); err != nil {
		return nil, err
	}
	if err := app.wireBackup(clusterCfg); err != nil {
		return nil, err
	}
	app.wireManagerConnectionRPC()
	app.wireManagerLogRPC()
	app.wireManagerControllerRaftRPC()
	app.wireManagerSlotRaftRPC()
	app.wireManagerAppLogRPC()
	app.wireManagerNodeConfigRPC()
	app.wireManagerChannelRPC()
	app.wireManagerMessageRetentionRPC()
	app.wireManagerLatestMessageRPC()
	app.wireManagerDBInspectRPC()
	app.wireManagerDiagnosticsRPC()
	app.wireManagerTaskAuditRPC()
	app.wireManagerGoroutineRPC()
	app.wireNodeLifecycleRPC()
	app.wireSeedJoinLoop()
	app.wireUsers()
	if err := app.wirePluginSubsystem(clusterCfg.NodeID); err != nil {
		return nil, err
	}
	app.wireDelivery()
	app.wireManagerPluginRPC()
	if err := app.wireChannelAppend(clusterCfg.NodeID); err != nil {
		return nil, err
	}
	app.wireMessages()
	app.wireConversations(conversationReadStore)
	app.wireCMDSync()
	app.wireAPIMessageFacade()
	app.wireGatewayHandler(clusterCfg.NodeID)
	if err := app.wireMQTT(clusterCfg.NodeID); err != nil {
		return nil, err
	}
	if err := app.wireGateway(clusterCfg.NodeID); err != nil {
		return nil, err
	}
	app.wireBenchTerminal()
	app.wireAPI()
	app.wireManager()
	app.wirePrometheus()

	constructionOK = true
	return app, nil
}

func commitCoordinatorWorkerCount(shards int) int {
	if shards <= 1 {
		return dbMessageCommitWorkerCap
	}
	return shards
}

// WithCluster overrides the cluster runtime.
func WithCluster(cluster ClusterRuntime) Option {
	return func(a *App) { a.cluster = cluster }
}

// WithAPI overrides the HTTP API runtime.
func WithAPI(api APIRuntime) Option {
	return func(a *App) { a.api = api }
}

// WithManager overrides the manager HTTP runtime.
func WithManager(manager ManagerRuntime) Option {
	return func(a *App) { a.manager = manager }
}

// WithGateway overrides the gateway runtime.
func WithGateway(gateway GatewayRuntime) Option {
	return func(a *App) { a.gateway = gateway }
}

// WithGoroutineRegistry overrides the process goroutine supervisor.
func WithGoroutineRegistry(registry *goruntimeregistry.Registry) Option {
	return func(a *App) { a.goroutines = registry }
}

// WithMessages overrides the message usecase app.
func WithMessages(messages *message.App) Option {
	return func(a *App) { a.messages = messages }
}

// WithChannels overrides the channel usecase app.
func WithChannels(channels *channelusecase.App) Option {
	return func(a *App) { a.channels = channels }
}

// WithConversations overrides the conversation usecase app.
func WithConversations(conversations *conversationusecase.App) Option {
	return func(a *App) { a.conversations = conversations }
}

// WithPresence overrides the presence usecase app.
func WithPresence(presence *presence.App) Option {
	return func(a *App) { a.presence = presence }
}

// WithOnlineRegistry overrides the owner-local online registry.
func WithOnlineRegistry(reg *online.Registry) Option {
	return func(a *App) { a.online = reg }
}

// WithDeliverySubscriberSource overrides the durable subscriber source used by channelappend.
func WithDeliverySubscriberSource(source channelappend.SubscriberSource) Option {
	return func(a *App) { a.deliverySubscribers = source }
}

// WithLogger overrides the root logger used by the app.
func WithLogger(logger wklog.Logger) Option {
	return func(a *App) { a.logger = logger }
}

// WithBuildVersion sets the program version reported by this process.
func WithBuildVersion(version string) Option {
	return func(a *App) { a.buildVersion = strings.TrimSpace(version) }
}

// WithBuildIdentity records the initializing binary without changing stored data versions.
func WithBuildIdentity(build dataformat.Build) Option {
	return func(a *App) {
		a.buildIdentity = build
		a.buildVersion = strings.TrimSpace(build.Version)
	}
}

// Handler returns the gateway access handler.
func (a *App) Handler() *accessgateway.Handler {
	if a == nil {
		return nil
	}
	return a.handler
}

// Messages returns the message usecase app.
func (a *App) Messages() *message.App {
	if a == nil {
		return nil
	}
	return a.messages
}

// Conversations returns the conversation list usecase app.
func (a *App) Conversations() *conversationusecase.App {
	if a == nil {
		return nil
	}
	return a.conversations
}

func (a *App) metricsHandler() http.Handler {
	if a == nil || a.metrics == nil {
		return nil
	}
	return a.metrics.Handler()
}

func (a *App) conversationListObserver() accessapi.ConversationListObserver {
	if a == nil || a.metrics == nil {
		return nil
	}
	return conversationListMetricsObserver{metrics: a.metrics}
}

func (a *App) gatewayObserver() gateway.Observer {
	if a == nil {
		return nil
	}
	observers := make([]gateway.Observer, 0, 2)
	if a.metrics != nil {
		observers = append(observers, gatewayMetricsObserver{metrics: a.metrics})
	}
	if collector, ok := a.topProvider.(*topCollector); ok {
		observers = append(observers, topGatewayObserver{top: collector})
	}
	switch len(observers) {
	case 0:
		return nil
	case 1:
		return observers[0]
	default:
		return multiGatewayObserver(observers)
	}
}

func (a *App) sendackObserver() accessgateway.SendackObserver {
	if a == nil {
		return nil
	}
	observers := make([]accessgateway.SendackObserver, 0, 2)
	if a.metrics != nil {
		observers = append(observers, gatewayMetricsObserver{metrics: a.metrics})
	}
	if collector, ok := a.topProvider.(*topCollector); ok {
		observers = append(observers, topSendackObserver{top: collector})
	}
	switch len(observers) {
	case 0:
		return nil
	case 1:
		return observers[0]
	default:
		return multiSendackObserver(observers)
	}
}

func (a *App) benchRuntimeController() accessapi.ChannelRuntimeBenchController {
	if a == nil {
		return nil
	}
	node, ok := a.cluster.(clusterinfra.ChannelRuntimeBenchNode)
	if !ok {
		return nil
	}
	return clusterinfra.NewChannelRuntimeBenchController(node)
}

func (a *App) gatewayPresenceUsecase() accessgateway.PresenceUsecase {
	if a == nil || a.presence == nil {
		return nil
	}
	if a.cfg.Presence.ActivationTimeout <= 0 {
		return a.presence
	}
	return activationTimeoutPresence{
		next:    a.presence,
		timeout: a.cfg.Presence.ActivationTimeout,
	}
}

func (a *App) currentPresenceAuthorities() []cluster.RouteAuthority {
	return a.currentPresenceAuthoritiesInto(nil)
}

func (a *App) currentPresenceAuthoritiesInto(dst []cluster.RouteAuthority) []cluster.RouteAuthority {
	routes, ok := a.cluster.(clusterWriteReadyRuntime)
	if !ok {
		return nil
	}
	snapshot := routes.Snapshot()
	if snapshot.HashSlotCount == 0 {
		return nil
	}
	authorities := dst[:0]
	if cap(authorities) < int(snapshot.HashSlotCount) {
		authorities = make([]cluster.RouteAuthority, 0, snapshot.HashSlotCount)
	}
	if scalarRoutes, ok := a.cluster.(hashSlotAuthorityRouter); ok {
		for hashSlot := uint16(0); hashSlot < snapshot.HashSlotCount; hashSlot++ {
			authority, err := scalarRoutes.RouteAuthorityHashSlot(hashSlot)
			if err != nil {
				continue
			}
			authorities = append(authorities, authority)
		}
		return authorities
	}
	for hashSlot := uint16(0); hashSlot < snapshot.HashSlotCount; hashSlot++ {
		route, err := routes.RouteHashSlot(hashSlot)
		if err != nil {
			continue
		}
		authorities = append(authorities, cluster.RouteAuthority{
			HashSlot:       route.HashSlot,
			SlotID:         route.SlotID,
			LeaderNodeID:   route.Leader,
			LeaderTerm:     route.LeaderTerm,
			ConfigEpoch:    route.ConfigEpoch,
			RouteRevision:  route.Revision,
			AuthorityEpoch: route.AuthorityEpoch,
		})
	}
	return authorities
}

func defaultClusterConfig(cfg Config) cluster.Config {
	clusterCfg := cfg.Cluster
	if clusterCfg.NodeID == 0 {
		clusterCfg.NodeID = cfg.NodeID
	}
	if clusterCfg.DataDir == "" {
		clusterCfg.DataDir = cfg.DataDir
	}
	clusterCfg.ChannelRetention = cluster.ChannelRetentionConfig{
		MaxAge:            cfg.ChannelMessageRetention.MaxAge,
		PhysicalGCEnabled: cfg.ChannelMessageRetention.PhysicalGCEnabled,
		ScanInterval:      cfg.ChannelMessageRetention.ScanInterval,
		ChannelBatchSize:  cfg.ChannelMessageRetention.ChannelBatchSize,
		MaxTrimMessages:   cfg.ChannelMessageRetention.MaxTrimMessages,
		MaxTrimBytes:      cfg.ChannelMessageRetention.MaxTrimBytes,
	}
	return clusterCfg
}

func apiGatewayAddresses(cfg APIConfig, listeners []gateway.ListenerOptions) accessapi.GatewayAddresses {
	addrs := gatewayAddressesFromListeners(listeners)
	if trimmed := strings.TrimSpace(cfg.ExternalTCPAddr); trimmed != "" {
		addrs.TCPAddr = trimmed
	}
	if trimmed := strings.TrimSpace(cfg.ExternalWSAddr); trimmed != "" {
		addrs.WSAddr = trimmed
	}
	if trimmed := strings.TrimSpace(cfg.ExternalWSSAddr); trimmed != "" {
		addrs.WSSAddr = trimmed
	}
	return addrs
}

func gatewayAddressesFromListeners(listeners []gateway.ListenerOptions) accessapi.GatewayAddresses {
	var out accessapi.GatewayAddresses
	for _, listener := range listeners {
		network := strings.ToLower(strings.TrimSpace(listener.Network))
		switch network {
		case "websocket":
			addr := normalizeWebsocketAddress(listener.Address)
			if strings.HasPrefix(strings.ToLower(addr), "wss://") {
				if out.WSSAddr == "" {
					out.WSSAddr = addr
				}
			} else if out.WSAddr == "" {
				out.WSAddr = addr
			}
		default:
			if out.TCPAddr == "" {
				out.TCPAddr = normalizeTCPAddress(listener.Address)
			}
		}
	}
	return out
}

func legacyRouteAddresses(apiCfg APIConfig, listeners []gateway.ListenerOptions) (accessapi.LegacyRouteAddresses, accessapi.LegacyRouteAddresses) {
	external, intranet := legacyRouteAddressesFromListeners(listeners)
	if trimmed := strings.TrimSpace(apiCfg.ExternalTCPAddr); trimmed != "" {
		external.TCPAddr = trimmed
	}
	if trimmed := strings.TrimSpace(apiCfg.ExternalWSAddr); trimmed != "" {
		external.WSAddr = trimmed
	}
	if trimmed := strings.TrimSpace(apiCfg.ExternalWSSAddr); trimmed != "" {
		external.WSSAddr = trimmed
	}
	return external, intranet
}

func legacyRouteAddressesFromListeners(listeners []gateway.ListenerOptions) (accessapi.LegacyRouteAddresses, accessapi.LegacyRouteAddresses) {
	var external accessapi.LegacyRouteAddresses
	var intranet accessapi.LegacyRouteAddresses
	for _, listener := range listeners {
		network := strings.ToLower(strings.TrimSpace(listener.Network))
		switch network {
		case "websocket":
			addr := normalizeWebsocketAddress(listener.Address)
			switch {
			case strings.HasPrefix(strings.ToLower(addr), "wss://"):
				if external.WSSAddr == "" {
					external.WSSAddr = addr
				}
			case external.WSAddr == "":
				external.WSAddr = addr
			}
		default:
			if external.TCPAddr == "" {
				external.TCPAddr = normalizeTCPAddress(listener.Address)
			}
			if intranet.TCPAddr == "" {
				intranet.TCPAddr = normalizeTCPAddress(listener.Address)
			}
		}
	}
	return external, intranet
}

func legacyRouteNodeAddresses(localNodeID uint64, voters []cluster.ControlVoter, external, intranet accessapi.LegacyRouteAddresses) map[uint64]accessapi.LegacyRouteNodeAddresses {
	out := make(map[uint64]accessapi.LegacyRouteNodeAddresses, len(voters)+1)
	if localNodeID != 0 {
		out[localNodeID] = accessapi.LegacyRouteNodeAddresses{External: external, Intranet: intranet}
	}
	for _, voter := range voters {
		if voter.NodeID == 0 || voter.NodeID == localNodeID {
			continue
		}
		host := legacyRouteNodeHost(voter.Addr)
		if host == "" {
			continue
		}
		out[voter.NodeID] = accessapi.LegacyRouteNodeAddresses{
			External: legacyRouteAddressesForHost(external, host),
			Intranet: legacyRouteAddressesForHost(intranet, host),
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func legacyRouteAddressesForHost(addrs accessapi.LegacyRouteAddresses, host string) accessapi.LegacyRouteAddresses {
	return accessapi.LegacyRouteAddresses{
		TCPAddr: legacyRouteHostPort(addrs.TCPAddr, host),
		WSAddr:  legacyRouteURLHost(addrs.WSAddr, host),
		WSSAddr: legacyRouteURLHost(addrs.WSSAddr, host),
	}
}

func legacyRouteNodeHost(addr string) string {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return ""
	}
	if parsed, err := url.Parse(trimmed); err == nil && parsed.Host != "" {
		return legacyRouteHostOnly(parsed.Host)
	}
	trimmed = strings.TrimPrefix(trimmed, "tcp://")
	return legacyRouteHostOnly(trimmed)
}

func legacyRouteHostOnly(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err == nil {
		return strings.Trim(host, "[]")
	}
	if strings.Contains(err.Error(), "missing port in address") {
		return strings.Trim(addr, "[]")
	}
	return ""
}

func legacyRouteHostPort(addr string, host string) string {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" || strings.TrimSpace(host) == "" {
		return trimmed
	}
	_, port, err := net.SplitHostPort(trimmed)
	if err != nil {
		return trimmed
	}
	return net.JoinHostPort(host, port)
}

func legacyRouteURLHost(addr string, host string) string {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" || strings.TrimSpace(host) == "" {
		return trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return trimmed
	}
	_, port, err := net.SplitHostPort(parsed.Host)
	if err == nil {
		parsed.Host = net.JoinHostPort(host, port)
		return parsed.String()
	}
	if strings.Contains(err.Error(), "missing port in address") {
		parsed.Host = host
		return parsed.String()
	}
	return trimmed
}

func normalizeTCPAddress(addr string) string {
	trimmed := strings.TrimSpace(addr)
	return strings.TrimPrefix(trimmed, "tcp://")
}

func normalizeWebsocketAddress(addr string) string {
	trimmed := strings.TrimSpace(addr)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "ws://") || strings.HasPrefix(lower, "wss://") || trimmed == "" {
		return trimmed
	}
	return "ws://" + trimmed
}

// nodeMessageIDs allocates node-scoped Snowflake message ids.
type nodeMessageIDs struct {
	// node is the Snowflake generator bound to the effective cluster node id.
	node *snowflake.Node
	// floor is the greatest naturally generated message ID in this process.
	floor atomic.Uint64
}

func newNodeMessageIDs(nodeID uint64) (*nodeMessageIDs, error) {
	node, err := snowflake.NewNode(int64(nodeID))
	if err != nil {
		return nil, err
	}
	return &nodeMessageIDs{node: node}, nil
}

func (g *nodeMessageIDs) Next() uint64 {
	for {
		raw := uint64(g.node.Generate())
		floor := g.floor.Load()
		if raw <= floor {
			continue
		}
		if g.floor.CompareAndSwap(floor, raw) {
			return raw
		}
	}
}

// SetFloor proves the natural clock-derived allocator is already above every
// restored durable message ID. It never synthesizes future IDs that a restart
// could later reuse before the wall clock catches up.
func (g *nodeMessageIDs) SetFloor(floor uint64) error {
	if g == nil || g.node == nil {
		return fmt.Errorf("internal/app: message ID allocator is unavailable")
	}
	current := g.floor.Load()
	if floor <= current {
		return nil
	}
	probe := uint64(g.node.Generate())
	if probe <= floor {
		return fmt.Errorf("internal/app: natural Snowflake clock has not advanced above restored message ID fence %d", floor)
	}
	for {
		current = g.floor.Load()
		if probe <= current {
			return nil
		}
		if g.floor.CompareAndSwap(current, probe) {
			return nil
		}
	}
}

type nodeRPCHandlerFunc func(context.Context, []byte) ([]byte, error)

func (f nodeRPCHandlerFunc) HandleRPC(ctx context.Context, payload []byte) ([]byte, error) {
	return f(ctx, payload)
}

// classifiedNodeRPCHandler preserves trusted opcode policy through cluster
// registration without splitting a mixed service or adding executor capacity.
type classifiedNodeRPCHandler struct {
	handle   nodeRPCHandlerFunc
	readOnly func([]byte) bool
	// traceOperation is optional header-only observation, independent of readOnly.
	traceOperation func([]byte) uint8
}

func (h classifiedNodeRPCHandler) HandleRPC(ctx context.Context, payload []byte) ([]byte, error) {
	return h.handle(ctx, payload)
}

// CancelRunningFor only classifies borrowed request bytes; decoding and business
// validation remain in the entry adapter before any mutation can execute.
func (h classifiedNodeRPCHandler) CancelRunningFor(payload []byte) bool {
	return h.readOnly != nil && h.readOnly(payload)
}

// TraceOperationFor preserves an optional trusted header declaration; nil is
// unknown and never changes the independent running-cancellation classifier.
func (h classifiedNodeRPCHandler) TraceOperationFor(payload []byte) uint8 {
	if h.traceOperation == nil {
		return 0
	}
	return h.traceOperation(payload)
}

// classifiedOwnedNodeRPCHandler preserves trusted opcode policy while opting
// into pooled transport response slabs for hot-path RPC replies.
type classifiedOwnedNodeRPCHandler struct {
	classifiedNodeRPCHandler
	owned func(context.Context, []byte) (transport.EncodedRPCResponse, []byte, error)
}

func (h classifiedOwnedNodeRPCHandler) HandleOwnedRPC(ctx context.Context, payload []byte) (transport.EncodedRPCResponse, []byte, error) {
	if h.owned != nil {
		return h.owned(ctx, payload)
	}
	resp, err := h.handle(ctx, payload)
	return transport.EncodedRPCResponse{}, resp, err
}

type nodeRPCRegistrar interface {
	RegisterRPC(uint8, cluster.NodeRPCHandler)
}

type presenceOwnerActions struct {
	// local stores real sessions owned by this node.
	local presenceOwnerLocalRegistry
}

type activationTimeoutPresence struct {
	// next is the underlying entry-agnostic presence usecase.
	next accessgateway.PresenceUsecase
	// timeout bounds authority registration during gateway activation.
	timeout time.Duration
}

func (p activationTimeoutPresence) Activate(ctx context.Context, cmd presence.ActivateCommand) error {
	if p.next == nil {
		return nil
	}
	if p.timeout <= 0 {
		return p.next.Activate(ctx, cmd)
	}
	activateCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	return p.next.Activate(activateCtx, cmd)
}

func (p activationTimeoutPresence) Deactivate(ctx context.Context, cmd presence.DeactivateCommand) error {
	if p.next == nil {
		return nil
	}
	return p.next.Deactivate(ctx, cmd)
}

func (p activationTimeoutPresence) Touch(ctx context.Context, cmd presence.TouchCommand) error {
	if p.next == nil {
		return nil
	}
	return p.next.Touch(ctx, cmd)
}

func (a presenceOwnerActions) ApplyRouteAction(ctx context.Context, action presence.RouteAction) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.local == nil {
		return authoritypresence.ErrRouteNotReady
	}
	session, ok := a.local.LocalSession(action.SessionID)
	route := session.Route
	if !ok || route.UID != action.UID || route.OwnerNodeID != action.OwnerNodeID || route.OwnerBootID != action.OwnerBootID {
		return nil
	}
	if session.Session != nil {
		if action.Kind == presence.ActionKindKickThenClose {
			if kicker, ok := session.Session.(online.SessionKicker); ok {
				if err := kicker.KickSession(action.ReasonCode, action.Reason); err != nil {
					return err
				}
			} else if err := session.Session.CloseSession(action.Reason); err != nil {
				return err
			}
		} else if err := session.Session.CloseSession(action.Reason); err != nil {
			return err
		}
	}
	a.local.MarkClosingAndUnregister(action.SessionID)
	return nil
}

func newOwnerBootID() uint64 {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		if id := binary.LittleEndian.Uint64(buf[:]); id != 0 {
			return id
		}
	}
	return uint64(time.Now().UnixNano())
}
