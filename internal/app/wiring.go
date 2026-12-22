package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	accessapi "github.com/WuKongIM/WuKongIM/internal/access/api"
	accessgateway "github.com/WuKongIM/WuKongIM/internal/access/gateway"
	accessmanager "github.com/WuKongIM/WuKongIM/internal/access/manager"
	accessnode "github.com/WuKongIM/WuKongIM/internal/access/node"
	accessops "github.com/WuKongIM/WuKongIM/internal/access/opsmcp"
	opscontract "github.com/WuKongIM/WuKongIM/internal/contracts/opsmcp"
	"github.com/WuKongIM/WuKongIM/internal/contracts/protocolmeta"
	clusterinfra "github.com/WuKongIM/WuKongIM/internal/infra/cluster"
	applog "github.com/WuKongIM/WuKongIM/internal/log"
	obsdiagnostics "github.com/WuKongIM/WuKongIM/internal/observability/diagnostics"
	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	runtimeops "github.com/WuKongIM/WuKongIM/internal/runtime/opsmcp"
	"github.com/WuKongIM/WuKongIM/internal/runtime/persondirectory"
	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	channelusecase "github.com/WuKongIM/WuKongIM/internal/usecase/channel"
	cmdsyncusecase "github.com/WuKongIM/WuKongIM/internal/usecase/cmdsync"
	conversationusecase "github.com/WuKongIM/WuKongIM/internal/usecase/conversation"
	managementusecase "github.com/WuKongIM/WuKongIM/internal/usecase/management"
	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	observe "github.com/WuKongIM/WuKongIM/internal/usecase/opsobserve"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	userusecase "github.com/WuKongIM/WuKongIM/internal/usecase/user"
	"github.com/WuKongIM/WuKongIM/pkg/cluster"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/gateway"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	obsmetrics "github.com/WuKongIM/WuKongIM/pkg/metrics"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	mqttwire "github.com/WuKongIM/WuKongIM/pkg/protocol/mqtt"
	"github.com/prometheus/client_golang/prometheus"
)

func (a *App) applyConfigDefaults() error {
	normalized, err := NormalizeConfig(a.cfg)
	if err != nil {
		return err
	}
	a.cfg = normalized
	return nil
}

// NormalizeConfig applies product defaults and validates the configuration
// without constructing runtimes or touching the filesystem.
func NormalizeConfig(cfg Config) (Config, error) {
	var err error
	cfg.MQTT, err = NormalizeMQTTConfig(cfg.MQTT)
	if err != nil {
		return Config{}, err
	}
	cfg.Gateway = defaultGatewayConfig(cfg.Gateway)
	cfg.Manager = defaultManagerConfig(cfg.Manager)
	if err := validateManagerConfig(cfg.Manager); err != nil {
		return Config{}, err
	}
	cfg.Message = defaultMessageConfig(cfg.Message)
	if err := validateMessageConfig(cfg.Message); err != nil {
		return Config{}, err
	}
	cfg.ChannelMessageRetention = defaultChannelMessageRetentionConfig(cfg.ChannelMessageRetention)
	if err := validateChannelMessageRetentionConfig(cfg.ChannelMessageRetention); err != nil {
		return Config{}, err
	}
	cfg.Presence = defaultPresenceConfig(cfg.Presence)
	if err := validatePresenceConfig(cfg.Presence); err != nil {
		return Config{}, err
	}
	cfg.Channel = defaultChannelConfig(cfg.Channel)
	if err := validateChannelConfig(cfg.Channel); err != nil {
		return Config{}, err
	}
	cfg.ChannelAppend = defaultChannelAppendConfig(cfg.ChannelAppend)
	if err := validateChannelAppendConfig(cfg.ChannelAppend); err != nil {
		return Config{}, err
	}
	cfg.Delivery = defaultDeliveryConfig(cfg.Delivery)
	if err := validateDeliveryConfig(cfg.Delivery); err != nil {
		return Config{}, err
	}
	{
		webhook, err := NormalizeWebhookConfig(cfg.Webhook)
		if err != nil {
			return Config{}, err
		}
		cfg.Webhook = webhook
	}
	cfg.Plugin = defaultPluginConfig(cfg.DataDir, cfg.Plugin)
	if err := validatePluginConfig(cfg.Plugin); err != nil {
		return Config{}, err
	}
	cfg.Observability = defaultObservabilityConfig(cfg.Observability)
	cfg.Observability.Prometheus = defaultPrometheusConfigForApp(cfg)
	if err := validateObservabilityConfig(cfg.Observability); err != nil {
		return Config{}, err
	}
	if err := validatePrometheusConfig(cfg); err != nil {
		return Config{}, err
	}
	cfg.Top, err = NormalizeTopConfig(cfg.Top)
	if err != nil {
		return Config{}, err
	}
	cfg.Log = defaultLogConfig(cfg.Log)
	return cfg, nil
}

func defaultGatewayConfig(cfg GatewayConfig) GatewayConfig {
	if !cfg.tokenAuthOnSet {
		cfg.TokenAuthOn = true
	}
	return cfg
}

func (a *App) applyOptions(opts []Option) {
	for _, opt := range opts {
		if opt != nil {
			opt(a)
		}
	}
}

func (a *App) ensureLogger() error {
	if a.logger == nil {
		logger, err := applog.NewLogger(applog.Config{
			Level:      a.cfg.Log.Level,
			Dir:        a.cfg.Log.Dir,
			MaxSize:    a.cfg.Log.MaxSize,
			MaxAge:     a.cfg.Log.MaxAge,
			MaxBackups: a.cfg.Log.MaxBackups,
			Compress:   a.cfg.Log.Compress,
			Console:    a.cfg.Log.Console,
			Format:     a.cfg.Log.Format,
			ConsoleExcludedEvents: []string{
				"internal.app.starting",
				"internal.app.started",
				"internal.app.lifecycle_start_failed",
			},
		})
		if err != nil {
			return fmt.Errorf("internal/app: create logger: %w", err)
		}
		a.logger = logger
	}
	return nil
}

func (a *App) ensureStartupConsole() {
	if a.startupConsole != nil || !a.cfg.Log.Console {
		return
	}
	a.startupConsole = &startupConsole{
		writer: os.Stdout,
		color:  applog.ConsoleColorEnabled(os.Stdout),
	}
}

func (a *App) configureObservability(clusterCfg *cluster.Config) {
	if a.channelRuntimeSummary == nil {
		a.channelRuntimeSummary = newChannelRuntimeSummaryCollector()
	}
	clusterCfg.Channel.Observer = combineChannelObservers(clusterCfg.Channel.Observer, a.channelRuntimeSummary)
	var top *topCollector
	if a.cfg.Top.APIEnabled {
		top = a.ensureTopCollector(clusterCfg.NodeID, true)
	}
	if a.cfg.Observability.MetricsEnabled {
		a.metrics = obsmetrics.NewWithLogicalSlots(
			clusterCfg.NodeID, fmt.Sprintf("node-%d", clusterCfg.NodeID), clusterCfg.Slots.InitialSlotCount,
		)
		if a.controllerTaskAudit != nil {
			a.controllerTaskAudit.metrics = a.metrics
		}
		if top == nil {
			top = a.ensureTopCollector(clusterCfg.NodeID, false)
		}
		top.setResourceMetrics(a.metrics.NodeResource)
		top.setStorageMetrics(a.metrics.Storage)
		clusterCfg.Channel.Observer = combineChannelObservers(clusterCfg.Channel.Observer, channelMetricsObserver{metrics: a.metrics})
		clusterCfg.Slots.Observer = combineSlotObservers(clusterCfg.Slots.Observer, slotMetricsObserver{metrics: a.metrics})
		clusterCfg.Slots.ReplicaMoveObserver = combineSlotReplicaMoveObservers(clusterCfg.Slots.ReplicaMoveObserver, a.metrics.NodeLifecycle)
		clusterCfg.Slots.PreferredLeaderObserver = combinePreferredLeaderObservers(clusterCfg.Slots.PreferredLeaderObserver, slotMetricsObserver{metrics: a.metrics})
		clusterCfg.Control.RaftObserver = combineControllerRaftObservers(clusterCfg.Control.RaftObserver, controllerRaftMetricsObserver{metrics: a.metrics})
		clusterCfg.Control.SnapshotObserver = combineControlSnapshotObservers(clusterCfg.Control.SnapshotObserver, controlSnapshotMetricsObserver{metrics: a.metrics})
		clusterCfg.Storage.CommitObserver = combineCommitCoordinatorObservers(clusterCfg.Storage.CommitObserver, storageCommitMetricsObserver{
			metrics: a.metrics,
			workers: commitCoordinatorWorkerCount(clusterCfg.Storage.CommitShards),
		})
		clusterCfg.Storage.MQTTStorageObserver = combineMQTTStorageObservers(clusterCfg.Storage.MQTTStorageObserver, a.metrics.MQTT)
		clusterCfg.Transport.Observer = combineTransportObservers(clusterCfg.Transport.Observer, &transportMetricsObserver{metrics: a.metrics})
		clusterCfg.MessageEvent.Observer = combineMessageEventObservers(clusterCfg.MessageEvent.Observer, messageEventMetricsObserver{metrics: a.metrics})
		clusterCfg.MembershipObserver = combineMembershipMutationObservers(clusterCfg.MembershipObserver, membershipMutationMetricsObserver{metrics: a.metrics})
	}
	if a.goroutines == nil {
		a.goroutines = goruntimeregistry.Default()
	}
	if a.metrics != nil {
		a.metrics.PrometheusRegistry().MustRegister(a.goroutines.CollectorWithConstLabels(prometheus.Labels{
			"node_id":   fmt.Sprintf("%d", clusterCfg.NodeID),
			"node_name": fmt.Sprintf("node-%d", clusterCfg.NodeID),
		}))
	}
	clusterCfg.Goroutines = a.goroutines
	clusterCfg.Transport.RPCTraceEvery = 0
	if top != nil && a.cfg.Top.APIEnabled {
		clusterCfg.Channel.Observer = combineChannelObservers(clusterCfg.Channel.Observer, topChannelObserver{top: top})
		clusterCfg.Slots.Observer = combineSlotObservers(clusterCfg.Slots.Observer, topSlotObserver{top: top})
		clusterCfg.Control.RaftObserver = combineControllerRaftObservers(clusterCfg.Control.RaftObserver, topControllerRaftObserver{top: top})
		clusterCfg.Storage.CommitObserver = combineCommitCoordinatorObservers(clusterCfg.Storage.CommitObserver, topStorageObserver{top: top})
		clusterCfg.Transport.Observer = combineTransportObservers(clusterCfg.Transport.Observer, &topTransportObserver{top: top})
	}
	if a.cfg.Observability.Diagnostics.Enabled {
		a.diagnostics = obsdiagnostics.NewStore(diagnosticsStoreOptions(a.cfg))
		if every := a.cfg.Observability.Diagnostics.RPCSampleEvery; every != 0 {
			clusterCfg.Transport.RPCTraceEvery = every
			clusterCfg.Transport.Observer = combineTransportObservers(clusterCfg.Transport.Observer,
				&rpcDiagnosticsObserver{store: a.diagnostics, nodeID: clusterCfg.NodeID})
		}
		clusterCfg.Slots.PreferredLeaderObserver = combinePreferredLeaderObservers(
			clusterCfg.Slots.PreferredLeaderObserver,
			&preferredLeaderDiagnosticsObserver{store: a.diagnostics, nodeID: clusterCfg.NodeID},
		)
		a.diagnosticsTracking = obsdiagnostics.NewTrackingRules(obsdiagnostics.TrackingRulesOptions{})
		samplerOptions := diagnosticsSamplerOptions(a.cfg)
		samplerOptions.TrackingRules = a.diagnosticsTracking
		a.attemptSummaries = obsdiagnostics.NewAttemptStore(obsdiagnostics.AttemptStoreOptions{Enabled: a.cfg.Observability.Diagnostics.AttemptLinkEnable, NodeID: diagnosticsNodeID(a.cfg)})
		sink := obsdiagnostics.NewSendTraceSink(a.diagnostics, obsdiagnostics.NewSampler(samplerOptions)).WithAttemptStore(a.attemptSummaries)
		if a.metrics != nil {
			sink = sink.WithMetrics(a.metrics.Diagnostics)
		}
		a.diagnosticsRestore = sendtrace.SetSink(sink)
	}
}

func (a *App) ensureTopCollector(nodeID uint64, exposeProvider bool) *topCollector {
	if collector, ok := a.top.(*topCollector); ok {
		if exposeProvider {
			a.topProvider = collector
		}
		return collector
	}
	if collector, ok := a.topProvider.(*topCollector); ok {
		if a.top == nil {
			a.top = collector
		}
		return collector
	}
	collector := newTopCollector(topCollectorOptions{
		MetricsOnly:     !a.cfg.Top.APIEnabled,
		NodeID:          nodeID,
		NodeName:        fmt.Sprintf("node-%d", nodeID),
		CollectInterval: a.cfg.Top.CollectInterval,
		HistoryWindow:   a.cfg.Top.HistoryWindow,
		ClusterSnapshot: func() cluster.Snapshot {
			if runtime, ok := a.cluster.(interface{ Snapshot() cluster.Snapshot }); ok {
				return runtime.Snapshot()
			}
			return cluster.Snapshot{NodeID: nodeID}
		},
		StorageMetricsSnapshot: func() cluster.StorageMetricsSnapshot {
			if runtime, ok := a.cluster.(interface {
				StorageMetricsSnapshot() cluster.StorageMetricsSnapshot
			}); ok {
				return runtime.StorageMetricsSnapshot()
			}
			return cluster.StorageMetricsSnapshot{}
		},
		MetricsEnabled: a.cfg.Observability.MetricsEnabled,
	})
	a.top = collector
	if exposeProvider {
		a.topProvider = collector
	}
	return collector
}

func (a *App) ensureCluster(clusterCfg cluster.Config) error {
	if a.cluster == nil {
		node, err := cluster.New(clusterCfg)
		if err != nil {
			return err
		}
		a.cluster = node
	}
	return nil
}

func (a *App) ensureOnlineRegistry() {
	if a.online == nil {
		a.online = online.NewRegistry(online.RegistryOptions{})
	}
}

func (a *App) wireDeliveryMetadata() {
	if a.deliveryMeta == nil {
		if node, ok := a.cluster.(deliveryMetaNode); ok {
			a.deliveryMeta = newDeliveryMetaStore(node)
		}
	}
	if a.cfg.Delivery.Enabled && a.deliverySubscribers == nil {
		if node, ok := a.cluster.(recipientSubscriberNode); ok {
			a.deliverySubscribers = channelAppendSubscriberSource{node: node}
		}
	}
}

func (a *App) wirePersonDirectoryProjector() error {
	if a.personDirectoryProjector != nil {
		return nil
	}
	source, sourceOK := a.cluster.(persondirectory.TaskSource)
	memberships, membershipsOK := a.cluster.(clusterinfra.PersonDirectoryMembershipNode)
	if !sourceOK && !membershipsOK {
		return nil
	}
	if !sourceOK || !membershipsOK {
		return fmt.Errorf("internal/app: incomplete person-directory cluster ports")
	}
	if node, ok := a.cluster.(*cluster.Node); ok {
		source = clusterinfra.NewBufferedPersonDirectoryTaskSource(node)
	}
	projector, err := persondirectory.New(persondirectory.Options{
		Source:      source,
		Memberships: clusterinfra.NewPersonDirectoryMembershipWriter(memberships),
		Goroutines:  a.goroutines,
		Observer:    personDirectoryPressureMetricsObserver{metrics: a.metrics},
	})
	if err != nil {
		return fmt.Errorf("internal/app: wire person-directory projector: %w", err)
	}
	a.personDirectoryProjector = projector
	if node, ok := a.cluster.(interface {
		SetPersonDirectoryPreparation(func(context.Context, []metadb.PersonDirectoryTaskEntry) []error)
	}); ok {
		node.SetPersonDirectoryPreparation(projector.Prepare)
	}
	return nil
}

type personDirectoryPressureMetricsObserver struct {
	metrics *obsmetrics.Registry
}

func (o personDirectoryPressureMetricsObserver) ObservePersonDirectoryPressure(observation persondirectory.PressureObservation) {
	if o.metrics == nil {
		return
	}
	o.metrics.RuntimePressure.SetPoolWorkers("message", "person_directory", observation.Workers)
	o.metrics.RuntimePressure.SetPoolInflight("message", "person_directory", observation.Inflight)
	o.metrics.RuntimePressure.SetQueue("message", "person_directory", "task", "none", obsmetrics.RuntimePressureQueueObservation{
		Depth: observation.Pending, Capacity: observation.Capacity,
	})
}

func (a *App) wireChannels() {
	if a.channels == nil {
		if node, ok := a.cluster.(clusterinfra.ChannelMetadataNode); ok {
			metadata := a.ensureChannelAppendMetadataCache()
			store := clusterinfra.NewChannelMetadataStore(node, metadata, a.goroutines)
			// Share directory admission with SEND so Stop and startup rollback
			// join the same owner before closing cluster dependencies.
			a.messageChannelStore = store
			channelOptions := channelusecase.Options{
				SendBanAudit:                  a.sendBanAuditObserver,
				CommandChannelSuffix:          a.cfg.Message.CMDChannelSuffix,
				Store:                         store,
				AgentGroupStore:               store,
				LargeGroupSubscriberThreshold: a.cfg.Channel.LargeGroupSubscriberThreshold,
				SubscriberMutationObserver:    channelAppendSubscriberMutationObserver{app: a},
			}
			if _, ok := node.(clusterinfra.ChannelMembershipNode); ok {
				channelOptions.MembershipIndex = store
				channelOptions.CommittedTail = store
			}
			if _, ok := node.(clusterinfra.PersonDirectoryNode); ok {
				channelOptions.PersonDirectory = store
			}
			if conversationNode, ok := a.cluster.(clusterinfra.ConversationNode); ok {
				channelOptions.MembershipActivation = clusterinfra.NewConversationStore(conversationNode)
			}
			a.channels = channelusecase.New(channelOptions)
		}
	}
}

func (a *App) newConversationReadStore() *clusterinfra.ConversationStore {
	if node, ok := a.cluster.(clusterinfra.ConversationNode); ok {
		return clusterinfra.NewConversationStore(node)
	}
	return nil
}

func (a *App) wireConversations(conversationReadStore *clusterinfra.ConversationStore) {
	if a.conversations == nil {
		if conversationReadStore != nil && conversationReadStore.SupportsMembershipDirectory() {
			options := conversationusecase.Options{
				Directory:           conversationReadStore,
				Hydrator:            conversationReadStore,
				MembershipMutations: conversationReadStore,
			}
			if a.messages != nil {
				options.LegacyMessages = conversationLegacyMessageReader{messages: a.messages}
			}
			a.conversations = conversationusecase.New(options)
		}
	}
}

func (a *App) wirePresence() error {
	if presenceNode, ok := a.cluster.(clusterinfra.PresenceNode); ok {
		observer := presenceMetricsObserver{metrics: a.metrics}
		recoveryNode, canRecover := a.cluster.(clusterinfra.PresenceRecoveryNode)
		generationNode, canFull := a.cluster.(clusterinfra.PresenceGenerationNode)
		directory := authoritypresence.NewDirectory(authoritypresence.DirectoryOptions{LocalNodeID: presenceNode.NodeID(), RequireRecovery: canRecover || canFull})
		a.presenceDirectory = directory
		authority := clusterinfra.NewPresenceDirectoryAuthority(directory)
		ownerActions := presenceOwnerActions{local: a.online}
		ownerBootID := newOwnerBootID()
		if canFull {
			ownerBootID = generationNode.PresenceBootID()
			if ownerBootID == 0 {
				return fmt.Errorf("presence full protocol requires a nonzero process identity")
			}
		}
		ownerReader := presence.NewOwnerRecovery(a.online, presenceNode.NodeID(), ownerBootID, func(target presence.RouteTarget) error {
			return clusterinfra.ValidatePresenceTarget(presenceNode, target)
		})
		client := clusterinfra.NewPresenceAuthorityClient(presenceNode, authority)
		var fullAuthority *presenceFullAuthority
		var fullOwner *presence.OwnerGeneration
		if canFull {
			fullAuthority = &presenceFullAuthority{}
			source := clusterinfra.NewPresenceGenerationAdapter(generationNode, nil)
			fullOwner = presence.NewOwnerGenerationWithChecks(a.online, presenceNode.NodeID(), ownerBootID, source.ValidateOwnerBegin, source.CheckOwnerGeneration)
			generationOwners := clusterinfra.NewPresenceGenerationAdapter(generationNode, fullOwner)
			client.SetGenerationAuthority(fullAuthority)
			a.reopenPresenceRecovery = func() {
				slots := presence.NewSlotRecovery(directory, source, generationOwners)
				callers := presence.NewAuthorityRecoveryWithOptions(slots, slots, presence.RecoveryOptions{
					ResultCensus: a.cfg.Observability.Diagnostics.Enabled && a.cfg.Observability.Diagnostics.RPCSampleEvery != 0,
				})
				a.presenceRecovery = &presenceFullRecovery{callers: callers, slots: slots}
				fullAuthority.current.Store(slots)
				authority.SetRecovery(callers)
				if a.metrics != nil {
					a.metrics.Presence.SetRecoverySnapshot(func() obsmetrics.PresenceRecoverySnapshot {
						return obsmetrics.PresenceRecoverySnapshot(callers.Stats())
					})
				}
			}
			a.reopenPresenceRecovery()
		} else if canRecover {
			a.reopenPresenceRecovery = func() {
				recovery := presence.NewAuthorityRecoveryWithOptions(directory, clusterinfra.NewPresenceRecoveryOwners(recoveryNode, ownerReader), presence.RecoveryOptions{
					ResultCensus: a.cfg.Observability.Diagnostics.Enabled && a.cfg.Observability.Diagnostics.RPCSampleEvery != 0,
				})
				a.presenceRecovery = recovery
				authority.SetRecovery(recovery)
				if a.metrics != nil {
					a.metrics.Presence.SetRecoverySnapshot(func() obsmetrics.PresenceRecoverySnapshot {
						return obsmetrics.PresenceRecoverySnapshot(recovery.Stats())
					})
				}
			}
			a.reopenPresenceRecovery()
		}
		client.SetLocalOwner(ownerActions)
		if a.metrics != nil {
			client.SetEndpointLookupObserver(observer)
		}
		a.presenceAuthorityClient = client
		nodeOptions := accessnode.Options{Authority: authority, Owner: ownerActions, OwnerRoutes: ownerReader, Logger: a.logger.Named("node")}
		if canFull {
			nodeOptions.GenerationAuthority = fullAuthority
			nodeOptions.GenerationOwner = fullOwner
		}
		adapter := accessnode.New(nodeOptions)
		presenceNode.RegisterRPC(accessnode.PresenceAuthorityRPCServiceID, classifiedOwnedNodeRPCHandler{
			classifiedNodeRPCHandler: classifiedNodeRPCHandler{handle: adapter.HandlePresenceAuthorityRPC, readOnly: accessnode.PresenceAuthorityReadOnly},
			owned:                    adapter.HandlePresenceAuthorityRPCOwned,
		})
		presenceNode.RegisterRPC(accessnode.PresenceOwnerRPCServiceID, classifiedNodeRPCHandler{handle: adapter.HandlePresenceOwnerRPC, readOnly: accessnode.PresenceOwnerReadOnly, traceOperation: accessnode.PresenceOwnerTraceOperation})
		if canFull {
			if err := generationNode.EnablePresenceProtocol(1); err != nil {
				return fmt.Errorf("activate presence generation protocol: %w", err)
			}
		}
		var ownerSequence atomic.Uint64
		if a.presence == nil {
			a.presence = presence.New(presence.Options{
				Local:                a.online,
				Authority:            client,
				OwnerActions:         client,
				OnlineStatusObserver: a.webhookPresence,
				OwnerNodeID:          presenceNode.NodeID(),
				OwnerBootID:          ownerBootID,
				OwnerSeq:             func(string) uint64 { return ownerSequence.Add(1) },
				HashSlot: func(uid string) (uint16, error) {
					target, err := client.ResolveRouteTarget(uid)
					if err != nil {
						return 0, err
					}
					return target.HashSlot, nil
				},
			})
		}
		if a.presenceWorker == nil {
			a.presenceWorker = newPresenceTouchWorker(presenceTouchWorkerOptions{
				NodeID:            presenceNode.NodeID(),
				Watch:             presenceNode.WatchRouteAuthorities,
				Initial:           a.currentPresenceAuthorities,
				InitialInto:       a.currentPresenceAuthoritiesInto,
				Local:             a.online,
				Authority:         client,
				Directory:         directory,
				Observer:          observer,
				FlushInterval:     a.cfg.Presence.TouchFlushInterval,
				BatchSize:         a.cfg.Presence.TouchBatchSize,
				MaxRoutesPerFlush: a.cfg.Presence.TouchMaxRoutesPerFlush,
				RouteTTL:          a.cfg.Presence.RouteTTL,
				Logger:            a.logger.Named("presence_touch"),
			})
		}
	}
	return nil
}

func (a *App) wireManagerConnectionRPC() {
	node, hasNode := a.cluster.(clusterinfra.ManagementNode)
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasNode || !hasRegistrar || a.online == nil {
		return
	}
	readService := managementusecase.New(managementusecase.Options{
		CommandChannelSuffix: a.cfg.Message.CMDChannelSuffix,
		Cluster:              clusterinfra.NewManagementSnapshotReader(node),
		RuntimeSummary: managementRuntimeSummaryReader{
			app:         a,
			localNodeID: node.NodeID(),
		},
		Connections: a.online,
	})
	service := managerConnectionRPCService{
		reads: readService,
		drain: managementGatewayDrainWriter{
			app:         a,
			localNodeID: node.NodeID(),
		},
	}
	adapter := accessnode.New(accessnode.Options{ManagerConnections: service, Logger: a.logger.Named("node")})
	registrar.RegisterRPC(accessnode.ManagerConnectionRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerConnectionRPC))
}

func (a *App) wireManagerLogRPC() {
	node, hasNode := a.cluster.(clusterinfra.ManagementLogNode)
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasNode || !hasRegistrar {
		return
	}
	logs := clusterinfra.NewManagementLogReader(node)
	adapter := accessnode.New(accessnode.Options{ManagerLogs: logs, Logger: a.logger.Named("node")})
	registrar.RegisterRPC(accessnode.ManagerLogRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerLogRPC))
}

func (a *App) wireManagerControllerRaftRPC() {
	node, hasNode := a.cluster.(clusterinfra.ManagementControllerRaftNode)
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasNode || !hasRegistrar {
		return
	}
	operator := clusterinfra.NewManagementControllerRaftOperator(node)
	adapter := accessnode.New(accessnode.Options{ManagerControllerRaft: operator, Logger: a.logger.Named("node")})
	registrar.RegisterRPC(accessnode.ManagerControllerRaftRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerControllerRaftRPC))
}

func (a *App) wireManagerSlotRaftRPC() {
	node, hasNode := a.cluster.(clusterinfra.ManagementSlotRaftNode)
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasNode || !hasRegistrar {
		return
	}
	operator := clusterinfra.NewManagementSlotRaftOperator(node)
	adapter := accessnode.New(accessnode.Options{ManagerSlotRaft: operator, Logger: a.logger.Named("node")})
	registrar.RegisterRPC(accessnode.ManagerSlotRaftRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerSlotRaftRPC))
}

func (a *App) wireManagerAppLogRPC() {
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasRegistrar {
		return
	}
	reader := a.newManagementApplicationLogReader()
	adapter := accessnode.New(accessnode.Options{ManagerAppLogs: reader, Logger: a.logger.Named("node")})
	registrar.RegisterRPC(accessnode.ManagerAppLogRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerAppLogRPC))
}

func (a *App) wireManagerNodeConfigRPC() {
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasRegistrar {
		return
	}
	adapter := accessnode.New(accessnode.Options{ManagerNodeConfig: a, Logger: a.logger.Named("node")})
	registrar.RegisterRPC(accessnode.ManagerNodeConfigRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerNodeConfigRPC))
	registrar.RegisterRPC(accessnode.ManagerNodeConfigDocumentRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerNodeConfigDocumentRPC))
}

func (a *App) wireManagerChannelRPC() {
	node, hasNode := a.cluster.(clusterinfra.ManagementNode)
	channelNode, hasChannelNode := a.cluster.(clusterinfra.ChannelBusinessScanNode)
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasNode || !hasChannelNode || !hasRegistrar {
		return
	}
	service := managementusecase.New(managementusecase.Options{
		CommandChannelSuffix:  a.cfg.Message.CMDChannelSuffix,
		Cluster:               clusterinfra.NewManagementSnapshotReader(node),
		ChannelBusinessReader: clusterinfra.NewChannelBusinessReader(channelNode),
	})
	adapter := accessnode.New(accessnode.Options{ManagerChannels: service, Logger: a.logger.Named("node")})
	if observerNode, ok := a.cluster.(clusterinfra.ManagementChannelObservationNode); ok {
		adapter.SetManagerChannelObservations(clusterinfra.NewManagementChannelObserver(observerNode))
	}
	registrar.RegisterRPC(accessnode.ManagerChannelRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerChannelRPC))
}

func (a *App) wireManagerMessageRetentionRPC() {
	node, hasNode := a.cluster.(clusterinfra.MessageRetentionNode)
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasNode || !hasRegistrar {
		return
	}
	service := managementusecase.New(managementusecase.Options{
		CommandChannelSuffix: a.cfg.Message.CMDChannelSuffix,
		MessageRetention:     clusterinfra.NewLocalManagementMessageRetentionOperator(node),
	})
	adapter := accessnode.New(accessnode.Options{ManagerMessageRetention: service, Logger: a.logger.Named("node")})
	registrar.RegisterRPC(accessnode.ManagerMessageRetentionRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerMessageRetentionRPC))
}

func (a *App) wireManagerLatestMessageRPC() {
	readNode, hasReadNode := a.cluster.(clusterinfra.ChannelMessageReadNode)
	_, hasLatestNode := a.cluster.(clusterinfra.ManagementLatestMessageNode)
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasReadNode || !hasLatestNode || !hasRegistrar {
		return
	}
	reader := clusterinfra.NewManagementMessageReader(readNode)
	adapter := accessnode.New(accessnode.Options{ManagerLatestMessages: reader, Logger: a.logger.Named("node")})
	registrar.RegisterRPC(accessnode.ManagerLatestMessagesRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerLatestMessagesRPC))
}

func (a *App) wireManagerDBInspectRPC() {
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasRegistrar {
		return
	}
	reader := a.newDBInspectReader()
	adapter := accessnode.New(accessnode.Options{ManagerDBInspect: reader, Logger: a.logger.Named("node")})
	registrar.RegisterRPC(accessnode.ManagerDBInspectRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerDBInspectRPC))
}

func (a *App) wireManagerDiagnosticsRPC() {
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasRegistrar {
		return
	}
	adapter := accessnode.New(accessnode.Options{ManagerDiagnostics: a, Logger: a.logger.Named("node")})
	registrar.RegisterRPC(accessnode.ManagerDiagnosticsRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerDiagnosticsRPC))
}

func (a *App) wireManagerTaskAuditRPC() {
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasRegistrar || a.controllerTaskAudit == nil {
		return
	}
	adapter := accessnode.New(accessnode.Options{ManagerTaskAudit: a.controllerTaskAudit, Logger: a.logger.Named("node")})
	registrar.RegisterRPC(accessnode.ManagerTaskAuditRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerTaskAuditRPC))
}

func (a *App) wireManagerGoroutineRPC() {
	registrar, ok := a.cluster.(nodeRPCRegistrar)
	if !ok || a.goroutines == nil {
		return
	}
	adapter := accessnode.New(accessnode.Options{
		ManagerGoroutines: managerGoroutineLocalReader{registry: a.goroutines},
		Logger:            a.logger.Named("node"),
	})
	registrar.RegisterRPC(accessnode.ManagerGoroutineRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerGoroutineRPC))
}

func (a *App) wireNodeLifecycleRPC() {
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasRegistrar {
		return
	}
	management := a.newManagerManagement()
	if management == nil {
		return
	}
	adapter := accessnode.New(accessnode.Options{
		NodeLifecycle:            management,
		NodeReadiness:            a,
		ControllerVoterReadiness: a,
		ControllerVoterPreparer:  a,
		NodeLifecycleClusterID:   strings.TrimSpace(a.cfg.Cluster.Control.ClusterID),
		NodeLifecycleJoinToken:   a.cfg.Cluster.Join.Token,
		Logger:                   a.logger.Named("node"),
	})
	registrar.RegisterRPC(accessnode.NodeLifecycleRPCServiceID, nodeRPCHandlerFunc(adapter.HandleNodeLifecycleRPC))
}

func (a *App) wireSeedJoinLoop() {
	if a.seedJoinLoop != nil || !seedJoinConfigPresent(a.cfg.Cluster.Join) {
		return
	}
	node, hasNode := a.cluster.(clusterinfra.NodeLifecycleNode)
	snapshots, hasSnapshots := a.cluster.(seedJoinSnapshotReader)
	if !hasNode || !hasSnapshots {
		return
	}
	nodeID := a.cfg.Cluster.NodeID
	if nodeID == 0 {
		nodeID = a.cfg.NodeID
	}
	snapshot, _ := snapshots.LocalControlSnapshot(context.Background())
	a.seedJoinLoop = newSeedJoinLoop(seedJoinLoopConfig{
		NodeID:         nodeID,
		AdvertiseAddr:  strings.TrimSpace(a.cfg.Cluster.Join.AdvertiseAddr),
		ClusterID:      strings.TrimSpace(a.cfg.Cluster.Control.ClusterID),
		JoinToken:      a.cfg.Cluster.Join.Token,
		Seeds:          seedJoinSeedIDs(snapshot, a.cfg.Cluster.Join.Seeds, nodeID),
		SeedAddrs:      append([]string(nil), a.cfg.Cluster.Join.Seeds...),
		CapacityWeight: 1,
	}, clusterinfra.NewNodeLifecycleClient(node), snapshots, a.logger.Named("seed_join"))
}

func seedJoinConfigPresent(join cluster.JoinConfig) bool {
	return len(join.Seeds) > 0 &&
		strings.TrimSpace(join.AdvertiseAddr) != "" &&
		join.Token != ""
}

func (a *App) wireManagerPluginRPC() {
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasRegistrar || a.plugins == nil {
		return
	}
	service := managementusecase.New(managementusecase.Options{
		CommandChannelSuffix: a.cfg.Message.CMDChannelSuffix, Plugins: a.plugins})
	if node, ok := a.cluster.(clusterinfra.ManagementNode); ok {
		service = managementusecase.New(managementusecase.Options{
			CommandChannelSuffix: a.cfg.Message.CMDChannelSuffix,
			Cluster:              clusterinfra.NewManagementSnapshotReader(node),
			Plugins:              a.plugins,
		})
	}
	adapter := accessnode.New(accessnode.Options{
		ManagerPlugins:   service,
		PluginHTTPRoutes: a.plugins,
		Logger:           a.logger.Named("node"),
	})
	registrar.RegisterRPC(accessnode.ManagerPluginRPCServiceID, nodeRPCHandlerFunc(adapter.HandleManagerPluginRPC))
}

func (a *App) wireUsers() {
	if a.users == nil {
		if node, ok := a.cluster.(clusterinfra.UserMetadataNode); ok {
			userStore := clusterinfra.NewUserMetadataStore(node)
			var systemUIDs userusecase.SystemUIDStore
			if channelNode, ok := a.cluster.(clusterinfra.ChannelMetadataNode); ok {
				systemUIDs = clusterinfra.NewChannelMetadataStore(channelNode, nil, a.goroutines)
			}
			a.users = userusecase.New(userusecase.Options{
				SendBanAudit:             a.sendBanAuditObserver,
				Users:                    userStore,
				Devices:                  userStore,
				DeviceReader:             userStore,
				DeviceCredentials:        userStore,
				DeviceCredentialResolver: userStore,
				Online:                   a.online,
				Presence:                 a.presence,
				OwnerActions:             a.presenceAuthorityClient,
				SystemUIDs:               systemUIDs,
				SystemUID:                a.cfg.Message.SystemUID,
				Logger:                   a.logger.Named("usecase.user"),
			})
		}
	}
}

func (a *App) wireChannelAppend(nodeID uint64) error {
	if a.mqttInboxWrites {
		node, ok := a.cluster.(*cluster.Node)
		if !ok || node == nil || a.personDirectoryProjector == nil || a.channelAppends != nil {
			return fmt.Errorf("internal/app: inbox append requires real cluster, directory projector and owned appender")
		}
	}
	if a.channelAppends == nil {
		appendNode, hasAppendNode := a.cluster.(clusterinfra.ChannelAppendNode)
		authorityNode, hasAuthorityNode := a.cluster.(clusterinfra.ChannelAppendAuthorityNode)
		if hasAppendNode && hasAuthorityNode {
			metadata := a.ensureChannelAppendMetadataCache()
			messageIDs := a.messageIDs
			if messageIDs == nil {
				var err error
				messageIDs, err = newNodeMessageIDs(nodeID)
				if err != nil {
					return fmt.Errorf("internal/app: create message id generator: %w", err)
				}
				a.messageIDs = messageIDs
			}
			var durableAppender channelappend.Appender = clusterinfra.NewChannelAppender(appendNode, a.logger.Named("cluster.append"))
			if a.mqttInboxWrites {
				var err error
				durableAppender, err = newMQTTInboxAppender(a.cluster.(*cluster.Node), messageIDs, durableAppender, a.personDirectoryProjector.Wake)
				if err != nil {
					return fmt.Errorf("internal/app: wire inbox append: %w", err)
				}
			}
			opts := channelappend.Options{
				CommandChannelSuffix:   a.cfg.Message.CMDChannelSuffix,
				LocalNodeID:            nodeID,
				Appender:               durableAppender,
				MessageID:              messageIDs,
				AuthorityShardCount:    a.cfg.ChannelAppend.AuthorityShardCount,
				AdvancePoolSize:        a.cfg.ChannelAppend.AdvancePoolSize,
				EffectPoolSize:         a.cfg.ChannelAppend.EffectPoolSize,
				RecipientBatchSize:     a.cfg.Delivery.PushBatchSize,
				SubscriberScanPageSize: a.cfg.Delivery.FanoutPageSize,
			}
			if idempotencyNode, ok := a.cluster.(clusterinfra.ChannelIdempotencyNode); ok {
				opts.Idempotency = clusterinfra.NewChannelIdempotencyStore(idempotencyNode)
			}
			if a.deliverySubscribers != nil {
				opts.Subscribers = a.deliverySubscribers
			} else if subscriberNode, ok := a.cluster.(recipientSubscriberNode); ok {
				opts.Subscribers = channelAppendSubscriberSource{node: subscriberNode}
			}
			var recipientObserver clusterinfra.RecipientAuthorityResolveObserver
			if a.metrics != nil {
				recipientObserver = deliveryMetricsObserver{metrics: a.metrics}
			}
			if resolver := clusterinfra.NewRecipientAuthorityResolver(a.cluster, recipientObserver); resolver != nil {
				opts.RecipientAuthorityResolver = resolver
			}
			opts.PersistAfterEnqueuer = composePersistAfterEnqueuers(a.pluginPersistAfter, a.webhookNotify)
			if a.cfg.MQTT.Enabled {
				opts.PersistAfterEnqueuer = composePersistAfterEnqueuers(mqttPostCommitWake{notify: a.wakeMQTTSource}, opts.PersistAfterEnqueuer)
			}
			var observer deliveryMessageObserver
			if _, topEnabled := a.topProvider.(*topCollector); a.cfg.Delivery.Enabled || a.metrics != nil || topEnabled {
				observer = deliveryMessageObserver{app: a}
				opts.Observer = observer
			}
			if a.cfg.Delivery.Enabled {
				opts.OnlineDeliveryEnqueuer = a.onlineDelivery
			}
			if channelStore := a.messageChannelStore; channelStore != nil {
				opts.AgentGroupStates = channelStore
			} else if channelNode, ok := a.cluster.(clusterinfra.ChannelMetadataNode); ok {
				channelStore := clusterinfra.NewChannelMetadataStore(channelNode, metadata, a.goroutines)
				a.messageChannelStore = channelStore
				opts.AgentGroupStates = channelStore
			}
			if tailNode, ok := a.cluster.(clusterinfra.AgentGroupTailReadNode); ok {
				opts.AgentGroupTail = clusterinfra.NewAgentGroupTailReader(tailNode)
			}
			if a.users != nil {
				opts.SystemUIDs = a.users
			}
			opts.SystemDeviceID = a.cfg.Message.SystemDeviceID
			if a.webhookAgentLoop != nil {
				opts.AgentLoopAlerts = a.webhookAgentLoop
			}
			if a.metrics != nil && a.metrics.AgentGroup != nil {
				opts.AgentGroupMetrics = a.metrics.AgentGroup
			}
			group := channelappend.New(opts)
			var remote clusterinfra.ChannelAppendRemoteForwarder
			if rpcNode, ok := a.cluster.(accessnode.PresenceRPCNode); ok {
				remote = accessnode.NewClient(rpcNode)
			}
			client := clusterinfra.NewChannelAppendClient(authorityNode, remote, metadata)
			router := channelappend.NewRouter(channelappend.RouterOptions{
				CommandChannelSuffix: a.cfg.Message.CMDChannelSuffix,
				LocalNodeID:          nodeID,
				Resolver:             client,
				Local:                group,
				Remote:               client,
				MaxOutboundPerNode:   a.cfg.Delivery.EventQueueSize,
				MaxRouteAttempts:     defaultDeliveryRetryMaxAttempts,
				Observer:             observer,
				PressureObserver:     observer,
			})
			a.channelAppends = group
			a.channelAppendRouter = router
			if a.messages == nil && a.gateway == nil && a.handler == nil && len(a.cfg.Gateway.Listeners) > 0 {
				if err := a.wireChannelSubmissions(router); err != nil {
					return err
				}
			}
			if registrar, ok := a.cluster.(nodeRPCRegistrar); ok {
				adapter := accessnode.NewChannelAppendAdapter(accessnode.ChannelAppendOptions{
					ChannelAppend: channelAppendAuthorityLocal{group: group},
					Logger:        a.logger.Named("node"),
				})
				registrar.RegisterRPC(accessnode.ChannelAppendRPCServiceID, clusternet.OwnedHandler{
					Fallback: adapter.HandleChannelAppendRPC,
					Owned:    adapter.HandleChannelAppendRPCOwned,
				})
			}
		}
	}
	return nil
}

func (a *App) ensureChannelAppendMetadataCache() *clusterinfra.ChannelAppendMetadataCache {
	if a.channelAppendMetadata == nil {
		a.channelAppendMetadata = clusterinfra.NewChannelAppendMetadataCache()
	}
	return a.channelAppendMetadata
}

func (a *App) wireMessages() {
	if a.messages == nil {
		messageOpts := message.Options{
			BeforeSendWebhook:      a.beforeSendWebhook,
			CommandChannelSuffix:   a.cfg.Message.CMDChannelSuffix,
			Submitter:              a.channelAppendRouter,
			SystemUIDs:             a.users,
			PersonWhitelistEnabled: a.cfg.Message.PersonWhitelistEnabled,
			SystemDeviceID:         a.cfg.Message.SystemDeviceID,
			PermissionCacheTTL:     a.cfg.Message.PermissionCacheTTL,
			SendBatchObserver:      deliveryMessageObserver{app: a},
			PermissionObserver:     deliveryMessageObserver{app: a},
		}
		if a.plugins != nil {
			messageOpts.SendHook = a.plugins
		}
		if channelNode, ok := a.cluster.(clusterinfra.ChannelMetadataNode); ok {
			channelStore := a.messageChannelStore
			if channelStore == nil {
				channelStore = clusterinfra.NewChannelMetadataStore(channelNode, a.ensureChannelAppendMetadataCache(), a.goroutines)
			}
			a.messageChannelStore = channelStore
			messageOpts.PermissionStore = channelStore
			if _, ok := channelNode.(clusterinfra.AuthoritativePermissionBatchNode); ok {
				messageOpts.PermissionBatchStore = channelStore
			}
			messageOpts.ChannelState = channelStore
			messageOpts.AgentGroupReader = channelStore
			if _, ok := a.cluster.(clusterinfra.PersonDirectoryNode); ok && a.personDirectoryProjector != nil {
				messageOpts.PersonDirectory = channelStore
			}
		}
		if readNode, ok := a.cluster.(clusterinfra.ChannelMessageReadNode); ok {
			messageOpts.LookupReader = clusterinfra.NewCommittedMessageReader(readNode)
			messageOpts.Reader = message.NewPageReader(messageOpts.LookupReader)
		}
		if readNode, ok := a.cluster.(clusterinfra.PersistedMessageReadNode); ok {
			messageOpts.PersistedReader = message.NewPersistedPageReader(clusterinfra.NewPersistedMessageReader(readNode))
		}
		if membershipNode, ok := a.cluster.(clusterinfra.MessageMembershipNode); ok {
			messageOpts.Memberships = clusterinfra.NewMessageMembershipStore(membershipNode)
		}
		if eventNode, ok := a.cluster.(clusterinfra.MessageEventNode); ok {
			messageOpts.EventStore = clusterinfra.NewMessageEventStore(eventNode)
		}
		if node, ok := a.cluster.(clusterinfra.MessageUpdateNode); ok {
			messageOpts.Updates = clusterinfra.NewMessageUpdateStore(node)
			messageOpts.ContentEpoch = a.messageContentEpoch
		}
		if node, ok := a.cluster.(clusterinfra.ThreadSummaryNode); ok {
			messageOpts.ThreadSummaries = clusterinfra.NewThreadSummaryReader(node)
		}
		a.wireMessageUpdateHints(&messageOpts)
		a.wireMessageEvents(&messageOpts)
		if a.channelSubmissions != nil {
			messageOpts.BatchAdmission = a.channelSubmissions
		}
		a.messages = message.New(messageOpts)
		if a.channelSubmissions != nil {
			a.deferredGatewayMessages = a.messages
		}
		a.wireMessageUpdateWorker()
	}
}

func (a *App) wireCMDSync() {
	if a.cmdSync == nil {
		if node, ok := a.cluster.(clusterinfra.CMDSyncNode); ok {
			store := clusterinfra.NewCMDSyncStore(node)
			store.CommandChannelSuffix = a.cfg.Message.CMDChannelSuffix
			a.cmdSync = cmdsyncusecase.New(cmdsyncusecase.Options{
				CommandChannelSuffix: a.cfg.Message.CMDChannelSuffix,
				States:               store,
				Messages:             store,
			})
		}
	}
}

func (a *App) wireAPIMessageFacade() {
	if a.apiMessages == nil && a.messages != nil {
		a.apiMessages = a.messages
	}
}

func (a *App) wireGatewayHandler(ownerNodeID uint64) {
	if a.handler == nil {
		handlerMessages := accessgateway.MessageUsecase(a.messages)
		// Disabled delivery leaves the optional feedback port absent.
		var feedback runtimedelivery.FeedbackHandler
		if a.onlineDelivery != nil {
			feedback = a.onlineDelivery
		}
		var editCapabilities accessgateway.MessageUpdateCapabilities
		if a.messageUpdateHintsReady {
			editCapabilities = a.online
		}
		a.handler = accessgateway.New(accessgateway.Options{
			MessageUpdateCapabilities: editCapabilities,
			Messages:                  handlerMessages,
			Presence:                  a.gatewayPresenceUsecase(),
			Delivery:                  feedback,
			OwnerNodeID:               ownerNodeID,
			SendTimeout:               a.cfg.Gateway.SendTimeout,
			SendackObserver:           a.sendackObserver(),
			Logger:                    a.logger.Named("access.gateway"),
		})
	}
}

func (a *App) wireAPI() {
	if a.api == nil && strings.TrimSpace(a.cfg.API.ListenAddr) != "" {
		var pluginRouter accessapi.PluginHTTPRouter
		if a.plugins != nil {
			pluginRouter = a.plugins
		}
		legacyRouteExternal, legacyRouteIntranet := legacyRouteAddresses(a.cfg.API, a.cfg.Gateway.Listeners)
		legacyRouteNodes := legacyRouteNodeAddresses(a.cfg.NodeID, a.cfg.Cluster.Control.Voters, legacyRouteExternal, legacyRouteIntranet)
		a.api = accessapi.New(accessapi.Options{
			ContentEpoch:             a.messageContentEpoch,
			ContentReadFence:         a.messageContentReadFence,
			ListenAddr:               a.cfg.API.ListenAddr,
			Readyz:                   a.readyzReport,
			Maintenance:              a.restoreMaintenance.Load,
			BenchEnabled:             a.cfg.Bench.APIEnabled,
			BenchToken:               a.cfg.Bench.APIToken,
			BenchMaxBatchSize:        a.cfg.Bench.APIMaxBatchSize,
			BenchMaxPayloadBytes:     a.cfg.Bench.APIMaxPayloadBytes,
			Gateway:                  apiGatewayAddresses(a.cfg.API, a.cfg.Gateway.Listeners),
			BenchRuntime:             a.benchRuntimeController(),
			BenchPresence:            a.benchPresenceController(),
			BenchTerminalFence:       a.benchTerminalController(),
			BenchData:                a.deliveryMeta,
			Channels:                 a.channels,
			Users:                    a.users,
			Messages:                 a.apiMessages,
			Plugins:                  pluginRouter,
			PluginTimeout:            a.cfg.Plugin.Timeout,
			SystemUID:                a.cfg.Message.SystemUID,
			CMDSync:                  a.cmdSync,
			Conversations:            a.conversations,
			ConversationListObserver: a.conversationListObserver(),
			LegacyRouteExternal:      legacyRouteExternal,
			LegacyRouteHostFallback: accessapi.LegacyRouteHostFallback{
				TCP: strings.TrimSpace(a.cfg.API.ExternalTCPAddr) == "",
				WS:  strings.TrimSpace(a.cfg.API.ExternalWSAddr) == "",
				WSS: strings.TrimSpace(a.cfg.API.ExternalWSSAddr) == "",
			},
			LegacyRouteIntranet: legacyRouteIntranet,
			LegacyRouteNodes:    legacyRouteNodes,
			MetricsHandler:      a.metricsHandler(),
			DebugAPIEnabled:     a.cfg.Observability.DebugAPIEnabled,
			DebugConfig:         a.debugConfigSnapshot,
			DebugCluster: func(ctx context.Context) (any, error) {
				return a.debugClusterSnapshot(ctx)
			},
			Diagnostics:  a,
			SendAttempts: a,
			GoroutineSnapshot: func() any {
				return a.goroutines.Snapshot()
			},
			Top:    a.topProvider,
			Logger: a.logger.Named("access.api"),
		})
	}
}

func (a *App) wireManager() {
	if a.manager == nil && strings.TrimSpace(a.cfg.Manager.ListenAddr) != "" {
		a.ensureOpsMCPCallControl()
		management := a.newManagerManagement()
		var opsMCPManagement accessmanager.OpsMCPManagement
		if candidate, ok := management.(accessmanager.OpsMCPManagement); ok {
			opsMCPManagement = candidate
		}
		a.wireOpsMCP(management)
		a.manager = accessmanager.New(accessmanager.Options{
			ListenAddr: a.cfg.Manager.ListenAddr,
			Auth: accessmanager.AuthConfig{
				On:        a.cfg.Manager.AuthOn,
				JWTSecret: a.cfg.Manager.JWTSecret,
				JWTIssuer: a.cfg.Manager.JWTIssuer,
				JWTExpire: a.cfg.Manager.JWTExpire,
				Users:     managerUserConfigs(a.cfg.Manager.Users),
			},
			Management:      management,
			OpsMCP:          opsMCPManagement,
			OpsMCPHandler:   a.opsMCPEndpoint,
			RealtimeMonitor: a.newManagerMonitorProvider(management),
			Top:             a.topProvider,
			WebhookConfig:   a,
			Backup:          a.newBackupManagement(),
			Restore:         a.newRestoreManagement(),
			SessionEpoch:    a.managerSessionEpoch,
			Maintenance:     a.restoreMaintenance.Load,
			Logger:          a.logger.Named("access.manager"),
		})
	}
}

type opsMCPRPCNode interface {
	clusterinfra.ManagementNode
	accessnode.PresenceRPCNode
}

type opsMCPProfileLeaseRouter struct {
	localNodeID uint64
	local       *runtimeops.ProfileAnalyzer
	remote      *accessnode.Client
}

func (r opsMCPProfileLeaseRouter) VerifyOpsMCPProfileLease(
	ctx context.Context,
	ownerNodeID uint64,
	request opscontract.ProfileLeaseRequest,
) error {
	if ownerNodeID == r.localNodeID {
		return r.local.AuthorizeProfileLease(ctx, request)
	}
	return r.remote.VerifyOpsMCPProfileLease(ctx, ownerNodeID, request)
}

func (a *App) ensureOpsMCPCallControl() {
	if a == nil || a.opsMCPCalls != nil {
		return
	}
	a.opsMCPCalls = runtimeops.NewCallControl(runtimeops.CallControlConfig{
		AuditPath: filepath.Join(a.cfg.Log.Dir, "mcp-audit.jsonl"),
		Observer:  opsMCPMetrics(a.metrics),
	})
}

func opsMCPMetrics(registry *obsmetrics.Registry) runtimeops.CallObserver {
	if registry == nil {
		return nil
	}
	return registry.OpsMCP
}

func (a *App) wireOpsMCP(management accessmanager.Management) {
	if a == nil || a.opsMCPEndpoint != nil || management == nil {
		return
	}
	node, hasNode := a.cluster.(opsMCPRPCNode)
	registrar, hasRegistrar := a.cluster.(nodeRPCRegistrar)
	if !hasNode || !hasRegistrar {
		return
	}
	clusterID := strings.TrimSpace(a.cfg.Cluster.Control.ClusterID)
	if runtime, ok := a.cluster.(startupClusterRuntime); ok {
		clusterID = strings.TrimSpace(runtime.ClusterID())
	}
	state := clusterinfra.NewOpsMCPStateReader(node)
	client := accessnode.NewClient(node)
	analyzer := runtimeops.NewProfileAnalyzer(state, client, node.NodeID())
	profiler := runtimeops.NewProfiler(state, opsMCPProfileLeaseRouter{
		localNodeID: node.NodeID(), local: analyzer, remote: client,
	}, node.NodeID())
	metrics, err := clusterinfra.NewOpsPrometheusReader(managerPrometheusBaseURL(a.cfg.Observability.Prometheus), nil)
	if err != nil {
		metrics = nil
	}
	inventory, _ := management.(clusterinfra.OpsInventoryReader)
	tasks, _ := management.(clusterinfra.OpsTaskReader)
	logs, _ := management.(clusterinfra.OpsLogReader)
	diagnosticsReader, _ := management.(clusterinfra.OpsDiagnosticsReader)
	configReader, _ := management.(clusterinfra.OpsConfigReader)
	source := clusterinfra.NewOpsObservationSource(clusterinfra.OpsObservationSourceConfig{
		Inventory: inventory, Tasks: tasks, Logs: logs, Diagnostics: diagnosticsReader,
		Config: configReader, Metrics: metrics, Backup: a.newBackupManagement(), Profiles: analyzer,
	})
	service, err := observe.New(observe.Config{ClusterID: clusterID, Source: source})
	if err != nil {
		return
	}
	endpoint, err := accessops.NewEndpoint(accessops.Config{
		Verifier: runtimeops.NewNodeVerifier(state, node.NodeID()), Service: service,
		LocalNodeID: node.NodeID(), Forwarder: client, Calls: a.opsMCPCalls,
	})
	if err != nil {
		return
	}
	a.opsMCPEndpoint = endpoint
	adapter := accessnode.NewOpsMCPRPCAdapterWithServices(endpoint, profiler, a.opsMCPCalls, analyzer)
	registrar.RegisterRPC(accessnode.OpsMCPRPCServiceID, nodeRPCHandlerFunc(adapter.HandleRPC))
}

func (a *App) newManagerMonitorProvider(control managerClusterControlReader) accessmanager.RealtimeMonitorProvider {
	prometheusBaseURL := managerPrometheusBaseURL(a.cfg.Observability.Prometheus)
	nodeID := a.cfg.NodeID
	if nodeID == 0 {
		nodeID = a.cfg.Cluster.NodeID
	}
	base := newManagerPrometheusMonitorProvider(managerPrometheusMonitorOptions{
		Enabled:    a.cfg.Observability.MetricsEnabled && strings.TrimSpace(prometheusBaseURL) != "",
		BaseURL:    prometheusBaseURL,
		NodeID:     nodeID,
		NodeName:   fmt.Sprintf("node-%d", nodeID),
		Control:    control,
		Goroutines: a.goroutines,
	})
	var remote managerGoroutineSnapshotReader
	if node, ok := a.cluster.(accessnode.PresenceRPCNode); ok {
		remote = accessnode.NewClient(node)
	}
	return &managerRealtimeMonitorProvider{
		base: base,
		goroutines: &managerGoroutineMonitor{
			localNodeID: nodeID,
			registry:    a.goroutines,
			control:     control,
			remote:      remote,
		},
	}
}

func managerPrometheusBaseURL(cfg PrometheusConfig) string {
	if baseURL := strings.TrimRight(strings.TrimSpace(cfg.QueryBaseURL), "/"); baseURL != "" {
		return baseURL
	}
	if !cfg.Enabled {
		return ""
	}
	if listenAddr := strings.TrimSpace(cfg.ListenAddr); listenAddr != "" {
		return "http://" + listenAddr
	}
	return ""
}

func (a *App) newManagerManagement() accessmanager.Management {
	if node, ok := a.cluster.(clusterinfra.ManagementNode); ok {
		opts := managementusecase.Options{
			CommandChannelSuffix:    a.cfg.Message.CMDChannelSuffix,
			Cluster:                 clusterinfra.NewManagementSnapshotReader(node),
			Conversations:           a.conversations,
			ChannelBusinessOperator: newManagerChannelBusinessOperator(a.channels),
			AgentGroupOperator:      newManagerAgentGroupOperator(a.channels),
		}
		if tailNode, ok := a.cluster.(clusterinfra.AgentGroupTailReadNode); ok {
			opts.AgentGroupTail = clusterinfra.NewAgentGroupTailReader(tailNode)
		}
		if a.users != nil {
			opts.AgentGroupSystemUIDs = a.users
		}
		if a.metrics != nil {
			observer := &nodeLifecycleMetricsObserver{metrics: a.metrics}
			opts.ScaleInStatusObserver = observer
			opts.NodeLifecycleAttemptObserver = observer
			controllerObserver := controllerRaftMetricsObserver{metrics: a.metrics}
			opts.ControllerVoterPromotionObserver = controllerObserver
			opts.ControllerRaftStatusObserver = controllerObserver
		}
		var remoteConnectionReader *clusterinfra.ManagementConnectionReader
		if rpcNode, ok := a.cluster.(clusterinfra.ManagementDiagnosticsRPCNode); ok {
			diagnostics := clusterinfra.NewManagementDiagnosticsReader(rpcNode, a)
			opts.Diagnostics = diagnostics
			opts.DiagnosticsTracking = diagnostics
		}
		localApplicationLogs := a.newManagementApplicationLogReader()
		opts.ApplicationLogs = localApplicationLogs
		if rpcNode, ok := a.cluster.(clusterinfra.ManagementApplicationLogRPCNode); ok {
			opts.ApplicationLogs = clusterinfra.NewManagementApplicationLogReader(rpcNode, localApplicationLogs)
		}
		opts.NodeConfig = a
		if rpcNode, ok := a.cluster.(clusterinfra.ManagementNodeConfigRPCNode); ok {
			opts.NodeConfig = clusterinfra.NewManagementNodeConfigReader(rpcNode, a)
		}
		opts.DBInspect = a.newDBInspectReader()
		if rpcNode, ok := a.cluster.(clusterinfra.ManagementDBInspectNode); ok {
			opts.RemoteDBInspect = clusterinfra.NewManagementDBInspectReader(rpcNode)
		}
		if runtimeNode, ok := a.cluster.(clusterinfra.ChannelRuntimeMetaScanNode); ok {
			opts.ChannelRuntimeMeta = clusterinfra.NewChannelRuntimeMetaReader(runtimeNode)
		}
		if runtimeNode, ok := a.cluster.(clusterinfra.ChannelRuntimeMetaPointNode); ok {
			opts.ChannelRuntimeMetaPoint = clusterinfra.NewChannelRuntimeMetaPointReader(runtimeNode)
		}
		if observerNode, ok := a.cluster.(clusterinfra.ManagementChannelObservationNode); ok {
			opts.ChannelObservations = clusterinfra.NewManagementChannelObserver(observerNode)
		}
		if migrationNode, ok := a.cluster.(clusterinfra.ChannelMigrationStoreNode); ok {
			opts.ChannelMigration = clusterinfra.NewChannelMigrationStore(migrationNode)
		}
		if channelNode, ok := a.cluster.(clusterinfra.ChannelBusinessScanNode); ok {
			opts.ChannelBusinessReader = clusterinfra.NewChannelBusinessReader(channelNode)
		}
		if channelRPCNode, ok := a.cluster.(clusterinfra.ManagementChannelNode); ok {
			opts.RemoteBusinessChannels = clusterinfra.NewManagementChannelReader(channelRPCNode)
		}
		if userNode, ok := a.cluster.(clusterinfra.UserMetadataNode); ok {
			opts.Users = clusterinfra.NewUserMetadataStore(userNode)
		}
		if a.users != nil {
			opts.UserOperator = a.users
			opts.SystemUsers = a.users
		}
		if a.presence != nil {
			opts.UserPresence = a.presence
		}
		if a.presenceAuthorityClient != nil {
			opts.UserActions = a.presenceAuthorityClient
		}
		if readNode, ok := a.cluster.(clusterinfra.ChannelMessageReadNode); ok {
			reader := clusterinfra.NewManagementMessageReader(readNode)
			opts.Messages = reader
			opts.LatestMessages = reader
		}
		if retentionNode, ok := a.cluster.(clusterinfra.MessageRetentionNode); ok {
			opts.MessageRetention = clusterinfra.NewManagementMessageRetentionOperator(retentionNode)
		}
		if a.online != nil {
			opts.Connections = a.online
		}
		if a.plugins != nil {
			opts.Plugins = a.plugins
		}
		if pluginNode, ok := a.cluster.(clusterinfra.ManagementPluginNode); ok {
			opts.RemotePlugins = clusterinfra.NewManagementPluginReader(pluginNode)
		}
		if bindingNode, ok := a.cluster.(clusterinfra.ManagementPluginBindingNode); ok {
			opts.PluginBindings = clusterinfra.NewManagementPluginBindingStore(bindingNode)
		}
		if connNode, ok := a.cluster.(clusterinfra.ManagementConnectionNode); ok {
			remoteConnectionReader = clusterinfra.NewManagementConnectionReader(connNode)
			opts.RemoteConnections = remoteConnectionReader
		}
		opts.RuntimeSummary = managementRuntimeSummaryReader{
			app:         a,
			localNodeID: node.NodeID(),
			remote:      remoteConnectionReader,
		}
		opts.GatewayDrain = managementGatewayDrainWriter{
			app:         a,
			localNodeID: node.NodeID(),
			remote:      remoteConnectionReader,
		}
		if logNode, ok := a.cluster.(clusterinfra.ManagementLogNode); ok {
			opts.Logs = clusterinfra.NewManagementLogReader(logNode)
		}
		if raftNode, ok := a.cluster.(clusterinfra.ManagementControllerRaftNode); ok {
			opts.ControllerRaft = clusterinfra.NewManagementControllerRaftOperator(raftNode)
		}
		if taskAuditNode, ok := a.cluster.(clusterinfra.ManagementTaskAuditNode); ok {
			opts.ControllerTaskAudit = clusterinfra.NewManagementTaskAuditReader(taskAuditNode, a.controllerTaskAudit)
		} else if a.controllerTaskAudit != nil {
			opts.ControllerTaskAudit = a.controllerTaskAudit
		}
		if slotRaftNode, ok := a.cluster.(clusterinfra.ManagementSlotRaftNode); ok {
			opts.SlotRaft = clusterinfra.NewManagementSlotRaftOperator(slotRaftNode)
			opts.SlotRuntimeStatus = clusterinfra.NewManagementSlotRuntimeStatusReader(slotRaftNode)
		}
		if leaderTransferNode, ok := a.cluster.(clusterinfra.ManagementLeaderTransferNode); ok {
			opts.LeaderTransfer = clusterinfra.NewManagementLeaderTransferAdapter(leaderTransferNode)
		}
		if slotReplicaMoveNode, ok := a.cluster.(clusterinfra.ManagementSlotReplicaMoveNode); ok {
			opts.SlotReplicaMove = clusterinfra.NewManagementSlotReplicaMoveAdapter(slotReplicaMoveNode)
		}
		if lifecycleNode, ok := a.cluster.(clusterinfra.ManagementNodeLifecycleNode); ok {
			lifecycleAdapter := clusterinfra.NewManagementNodeLifecycleAdapter(lifecycleNode)
			opts.NodeLifecycle = lifecycleAdapter
			opts.ControllerVoterPromoter = lifecycleAdapter
		}
		if lifecycleNode, ok := a.cluster.(clusterinfra.NodeLifecycleNode); ok {
			lifecycleClient := clusterinfra.NewNodeLifecycleClient(lifecycleNode, strings.TrimSpace(a.cfg.Cluster.Control.ClusterID))
			opts.NodeReadiness = lifecycleClient
			opts.ControllerVoterReadiness = lifecycleClient
			opts.ControllerVoterPreparer = lifecycleClient
		}
		if opsMCPNode, ok := a.cluster.(clusterinfra.ManagementOpsMCPNode); ok {
			opts.OpsMCP = clusterinfra.NewManagementOpsMCPWriter(opsMCPNode)
		}
		if auditNode, ok := a.cluster.(clusterinfra.ManagementOpsMCPAuditNode); ok {
			opts.OpsMCPAudit = clusterinfra.NewManagementOpsMCPAuditReader(auditNode, a.opsMCPCalls)
		} else {
			opts.OpsMCPAudit = a.opsMCPCalls
		}
		return managementusecase.New(opts)
	}
	return nil
}

func (a *App) newManagementApplicationLogReader() *applicationLogReader {
	if a == nil {
		return nil
	}
	return newApplicationLogReader(a.cfg.NodeID, a.cfg.Log.Dir)
}

func (a *App) newDBInspectReader() *dbInspectReader {
	if a == nil || strings.TrimSpace(a.cfg.DataDir) == "" {
		return nil
	}
	hashSlotCount := a.cfg.Cluster.Slots.HashSlotCount
	if hashSlotCount == 0 {
		hashSlotCount = 16
	}
	return newDBInspectReader(dbInspectReaderOptions{
		NodeID:        a.cfg.NodeID,
		DataDir:       a.cfg.DataDir,
		HashSlotCount: hashSlotCount,
	})
}

func managerUserConfigs(users []ManagerUserConfig) []accessmanager.UserConfig {
	out := make([]accessmanager.UserConfig, 0, len(users))
	for _, user := range users {
		out = append(out, accessmanager.UserConfig{
			Username:    user.Username,
			Password:    user.Password,
			Permissions: managerPermissionConfigs(user.Permissions),
		})
	}
	return out
}

func managerPermissionConfigs(permissions []ManagerPermissionConfig) []accessmanager.PermissionConfig {
	out := make([]accessmanager.PermissionConfig, 0, len(permissions))
	for _, permission := range permissions {
		out = append(out, accessmanager.PermissionConfig{
			Resource: permission.Resource,
			Actions:  append([]string(nil), permission.Actions...),
		})
	}
	return out
}

func (a *App) wireGateway(nodeID uint64) error {
	if a.gateway == nil && len(a.cfg.Gateway.Listeners) > 0 {
		options := gateway.Options{
			Handler:        a.gatewayHandler(),
			Authenticator:  a.newGatewayAuthenticator(nodeID),
			Listeners:      a.cfg.Gateway.Listeners,
			DefaultSession: a.cfg.Gateway.Session,
			Runtime: func() gateway.RuntimeOptions {
				runtimeOptions := a.cfg.Gateway.Runtime
				runtimeOptions.Goroutines = a.goroutines
				return runtimeOptions
			}(),
			Transport: a.cfg.Gateway.Transport,
			Observer:  a.gatewayObserver(),
			Logger:    a.logger.Named("gateway"),
		}
		if a.mqtt != nil {
			options.PacketHandler = a.mqtt
			options.PacketProtocols = append(options.PacketProtocols, newMQTTProtocol(mqttwire.Limits{MaxPacketBytes: int(a.cfg.MQTT.MaxPacketBytes)}))
		}
		gw, err := gateway.New(options)
		if err != nil {
			return err
		}
		a.gateway = gw
	}
	return nil
}

func (a *App) newGatewayAuthenticator(nodeID uint64) gateway.Authenticator {
	opts := gateway.WKProtoAuthOptions{
		TokenAuthOn: a.cfg.Gateway.TokenAuthOn,
		NodeID:      nodeID,
	}
	if a.users != nil {
		opts.VerifyToken = func(uid string, deviceFlag frame.DeviceFlag, token string) (frame.DeviceLevel, error) {
			level, err := a.users.VerifyToken(context.Background(), uid, protocolmeta.DeviceFlag(deviceFlag), token)
			return frame.DeviceLevel(level), err
		}
		opts.VerifyDeviceToken = func(uid string, deviceFlag frame.DeviceFlag, deviceID string, token string) (frame.DeviceLevel, error) {
			level, err := a.users.VerifyDeviceToken(context.Background(), uid, protocolmeta.DeviceFlag(deviceFlag), deviceID, token)
			return frame.DeviceLevel(level), err
		}
	}
	return gateway.NewWKProtoAuthenticator(opts)
}

// mqttStorageObserver keeps product wiring independent of the storage adapter.
type mqttStorageObserver interface {
	ObserveMQTTStorage(used, granted, nodeLimit, clusterLimit uint64)
	ObserveMQTTStorageEvent(string)
}
type combinedMQTTStorageObservers struct{ first, second mqttStorageObserver }

func (o combinedMQTTStorageObservers) ObserveMQTTStorage(used, granted, nodeLimit, clusterLimit uint64) {
	o.first.ObserveMQTTStorage(used, granted, nodeLimit, clusterLimit)
	o.second.ObserveMQTTStorage(used, granted, nodeLimit, clusterLimit)
}
func (o combinedMQTTStorageObservers) ObserveMQTTStorageEvent(event string) {
	o.first.ObserveMQTTStorageEvent(event)
	o.second.ObserveMQTTStorageEvent(event)
}
func combineMQTTStorageObservers(first, second mqttStorageObserver) mqttStorageObserver {
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	return combinedMQTTStorageObservers{first, second}
}
