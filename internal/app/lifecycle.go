package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/cluster"
	"github.com/WuKongIM/WuKongIM/pkg/gateway"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

const (
	defaultClusterWriteReadyTimeout = 30 * time.Second
	clusterWriteReadyPollInterval   = 10 * time.Millisecond
	clusterWriteReadyProbeTimeout   = time.Second
	clusterWriteReadyProbePerSlot   = 500 * time.Millisecond
)

// clusterWriteReadyRuntime exposes the cluster route state needed before gateway sends are admitted.
type clusterWriteReadyRuntime interface {
	Snapshot() cluster.Snapshot
	RouteHashSlot(uint16) (cluster.Route, error)
}

// clusterWriteProbeRuntime optionally proves that routed Slot writes can commit.
type clusterWriteProbeRuntime interface {
	ProbeWriteReady(context.Context) error
}

type startupClusterRuntime interface {
	ClusterID() string
	ListenAddr() string
	NodeCount() int
}

type startupAddrRuntime interface {
	Addr() string
}

type startupGatewayRuntime interface {
	ListenerAddr(name string) string
}

// Start starts the cluster first, then optional entry runtimes when configured.
func (a *App) Start(ctx context.Context) error {
	if a == nil {
		return ErrInvalidConfig
	}
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()

	if a.cluster == nil {
		return ErrInvalidConfig
	}
	if a.stopped {
		return ErrStopped
	}
	if a.started {
		return ErrAlreadyStarted
	}
	if a.presenceRecovery == nil && a.reopenPresenceRecovery != nil {
		a.reopenPresenceRecovery()
	}
	startedAt := time.Now()
	startingSnapshot := a.startupSnapshot()
	a.startupConsole.starting(startingSnapshot)
	a.lifecycleLogger().Info("Starting WuKongIM", append(
		a.startupLogFields(startingSnapshot),
		wklog.Event("internal.app.starting"),
	)...)
	if err := a.cluster.Start(ctx); err != nil {
		if stopRetainsDependencies(err) {
			// Startup can accept RPC work before a later component fails.
			// Keep its partial generation reachable from the unstarted Stop path.
			a.clusterStarted = true
		}
		a.logLifecycleError("cluster", "start", err)
		return err
	}
	a.started = true
	a.clusterStarted = true
	if err := a.backfillControllerTaskAudit(ctx); err != nil {
		a.logLifecycleWarn("controller_task_audit", "backfill", err)
	}
	if a.seedJoinLoop != nil {
		if err := a.seedJoinLoop.Start(ctx); err != nil {
			a.logLifecycleError("seed_join", "start", err)
			if closeErr := a.closePresenceRecovery(ctx); closeErr != nil {
				a.logLifecycleWarn("presence_recovery", "rollback_stop", closeErr)
				return errors.Join(err, closeErr)
			}
			stopErr := a.cluster.Stop(ctx)
			if stopErr != nil {
				a.logLifecycleWarn("cluster", "rollback_stop", stopErr)
			}
			if stopErr == nil {
				a.started = false
				a.clusterStarted = false
			}
			return errors.Join(err, stopErr)
		}
		a.seedJoinStarted = true
		if err := a.seedJoinLoop.WaitForAdmission(ctx); err != nil {
			stopErr := a.rollbackStarted(ctx)
			a.logLifecycleError("seed_join_admission", "start", err)
			return errors.Join(err, stopErr)
		}
	}
	if startupRequiresClusterWriteReady(a.seedJoinLocalControlNode(ctx)) {
		if err := a.waitClusterWriteReady(ctx); err != nil {
			stopErr := a.rollbackStarted(ctx)
			a.logLifecycleError("cluster_write_ready", "start", err)
			return errors.Join(err, stopErr)
		}
	}
	if a.messageUpdateWorker != nil {
		if err := a.messageUpdateWorker.Start(ctx); err != nil {
			return errors.Join(err, a.rollbackStarted(ctx))
		}
	}
	if a.personDirectoryProjector != nil {
		if err := a.personDirectoryProjector.Start(ctx); err != nil {
			a.logLifecycleError("person_directory", "start", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
		a.personDirectoryStarted = true
	}
	if a.backupRuntime != nil {
		if err := a.backupRuntime.Start(ctx); err != nil {
			a.logLifecycleError("backup_runtime", "start", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
		a.backupRuntimeStarted = true
	}
	if a.presenceWorker != nil {
		if err := a.presenceWorker.Start(ctx); err != nil {
			a.logLifecycleError("presence_worker", "start", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
		a.presenceStarted = true
	}
	if a.pluginRuntime != nil {
		if err := a.pluginRuntime.Start(ctx); err != nil {
			a.logLifecycleError("plugin_runtime", "start", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
		a.pluginRuntimeStarted = true
	}
	if a.pluginHook != nil {
		if err := a.pluginHook.Start(ctx); err != nil {
			a.logLifecycleError("plugin_hook", "start", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
		a.pluginHookStarted = true
	}
	if a.webhook != nil {
		if err := a.webhook.Start(ctx); err != nil {
			a.logLifecycleError("webhook", "start", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
		a.webhookStarted = true
	}
	if a.deliveryWorker != nil {
		if err := a.deliveryWorker.Start(ctx); err != nil {
			a.logLifecycleError("delivery_worker", "start", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
		a.deliveryStarted = true
	}
	if a.channelAppends != nil {
		if err := a.channelAppends.Start(ctx); err != nil {
			a.logLifecycleError("channel_append", "start", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
		a.channelAppendStarted = true
	}
	if err := a.mqtt.Start(ctx); err != nil {
		a.logLifecycleError("mqtt", "start", err)
		return errors.Join(err, a.rollbackStarted(ctx))
	}
	if err := a.preparePresenceFoundation(ctx, startedAt); err != nil {
		return errors.Join(err, a.rollbackStarted(ctx))
	}
	if a.restoreMaintenance.Load() {
		if err := a.suspendRestoreSideEffects(ctx); err != nil {
			a.logLifecycleError("restore_side_effects", "suspend", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
	}
	if a.top != nil {
		if err := a.top.Start(ctx); err != nil {
			a.logLifecycleError("top", "start", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
		a.topStarted = true
	}
	if a.api != nil {
		if err := a.api.Start(); err != nil {
			a.logLifecycleError("api", "start", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
		a.apiStarted = true
	}
	if a.manager != nil {
		if err := a.manager.Start(); err != nil {
			a.logLifecycleError("manager", "start", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
		a.managerStarted = true
	}
	if a.prometheus != nil {
		if err := a.prometheus.Start(ctx); err != nil {
			a.logLifecycleError("prometheus", "start", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
		a.prometheusStarted = true
	}
	if a.gateway != nil {
		if err := a.gateway.Start(); err != nil {
			a.logLifecycleError("gateway", "start", err)
			stopErr := a.rollbackStarted(ctx)
			return errors.Join(err, stopErr)
		}
		a.gatewayStarted = true
		a.applyRestoreGatewayMaintenance(a.restoreMaintenance.Load())
		a.gatewayReady.Store(true)
	}
	a.logStarted(startedAt)
	return nil
}

func (a *App) logStarted(startedAt time.Time) {
	if a.goroutines != nil {
		a.goroutines.SetReady(true)
	}
	readySnapshot := a.startupSnapshot()
	startupDuration := time.Since(startedAt)
	a.lifecycleLogger().Info("WuKongIM started", append(
		a.startupLogFields(readySnapshot),
		wklog.Event("internal.app.started"),
		wklog.Duration("startupDuration", startupDuration),
	)...)
	a.startupConsole.ready(readySnapshot, startupDuration)
}

func (a *App) startupSnapshot() startupConsoleSnapshot {
	clusterID := a.cfg.Cluster.Control.ClusterID
	clusterListen := a.cfg.Cluster.ListenAddr
	deployment := configuredDeployment(a.cfg.Cluster)
	if runtime, ok := a.cluster.(startupClusterRuntime); ok {
		if value := strings.TrimSpace(runtime.ClusterID()); value != "" {
			clusterID = value
		}
		if value := strings.TrimSpace(runtime.ListenAddr()); value != "" {
			clusterListen = value
		}
		if nodeCount := runtime.NodeCount(); nodeCount > 0 {
			deployment = deploymentFromNodeCount(nodeCount)
		}
	}
	return startupConsoleSnapshot{
		nodeID:           effectiveAppNodeID(a.cfg),
		clusterID:        clusterID,
		deployment:       deployment,
		configPath:       a.cfg.ConfigPath,
		dataDir:          a.cfg.DataDir,
		clusterListen:    clusterListen,
		apiListen:        boundRuntimeAddr(a.api, a.cfg.API.ListenAddr),
		managerListen:    boundRuntimeAddr(a.manager, a.cfg.Manager.ListenAddr),
		gatewayListeners: a.gatewayListenerSnapshots(),
		metricsEnabled:   a.cfg.Observability.MetricsEnabled,
	}
}

func (a *App) startupLogFields(snapshot startupConsoleSnapshot) []wklog.Field {
	return []wklog.Field{
		wklog.NodeID(snapshot.nodeID),
		wklog.String("clusterID", snapshot.clusterID),
		wklog.String("deployment", snapshot.deployment),
		wklog.String("configPath", snapshot.configPath),
		wklog.String("dataDir", snapshot.dataDir),
		wklog.String("clusterListen", snapshot.clusterListen),
		wklog.String("apiListen", snapshot.apiListen),
		wklog.String("managerListen", snapshot.managerListen),
		wklog.Any("gatewayListeners", gatewayListenerLogSummaries(snapshot.gatewayListeners)),
		wklog.Bool("metricsEnabled", snapshot.metricsEnabled),
	}
}

func effectiveAppNodeID(cfg Config) uint64 {
	if cfg.Cluster.NodeID != 0 {
		return cfg.Cluster.NodeID
	}
	return cfg.NodeID
}

func configuredDeployment(cfg cluster.Config) string {
	if len(cfg.Control.Voters) <= 1 && len(cfg.Join.Seeds) == 0 && cfg.Slots.ReplicaCount <= 1 {
		return "single-node-cluster"
	}
	return "multi-node-cluster"
}

func deploymentFromNodeCount(nodeCount int) string {
	if nodeCount == 1 {
		return "single-node-cluster"
	}
	return "multi-node-cluster"
}

func boundRuntimeAddr(runtime any, configured string) string {
	if listener, ok := runtime.(startupAddrRuntime); ok {
		if addr := strings.TrimSpace(listener.Addr()); addr != "" {
			return addr
		}
	}
	return strings.TrimSpace(configured)
}

func (a *App) gatewayListenerSnapshots() []startupGatewayListener {
	runtime, _ := a.gateway.(startupGatewayRuntime)
	out := make([]startupGatewayListener, 0, len(a.cfg.Gateway.Listeners))
	for _, listener := range a.cfg.Gateway.Listeners {
		address := listener.Address
		if runtime != nil {
			if bound := strings.TrimSpace(runtime.ListenerAddr(listener.Name)); bound != "" {
				address = bound
			}
		}
		out = append(out, startupGatewayListener{
			name:    strings.TrimSpace(listener.Name),
			address: gatewayListenerAddress(listener, address),
		})
	}
	return out
}

func gatewayListenerAddress(listener gateway.ListenerOptions, rawAddress string) string {
	network := strings.ToLower(strings.TrimSpace(listener.Network))
	address := "tcp://" + normalizeTCPAddress(rawAddress)
	if network == "websocket" {
		address = normalizeWebsocketAddress(rawAddress)
		path := strings.TrimSpace(listener.Path)
		if path != "" {
			if !strings.HasPrefix(path, "/") {
				path = "/" + path
			}
			address += path
		}
	}
	return address
}

func gatewayListenerLogSummaries(listeners []startupGatewayListener) []string {
	out := make([]string, 0, len(listeners))
	for _, listener := range listeners {
		if listener.name == "" {
			out = append(out, listener.address)
			continue
		}
		out = append(out, listener.name+"="+listener.address)
	}
	return out
}

// Stop stops entry runtimes first, then workers and the cluster runtime.
func (a *App) Stop(ctx context.Context) error {
	if a == nil {
		return nil
	}
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()

	a.stopped = true
	a.gatewayReady.Store(false)
	a.stopRestoreAdmission()
	if a.handler != nil {
		a.handler.BeginPlannedShutdown()
	}
	if a.goroutines != nil {
		a.goroutines.SetReady(false)
	}
	a.restoreDiagnosticsSink()
	if !a.started {
		if err := a.mqtt.Stop(ctx); err != nil {
			return err
		}
		var err error
		if stopErr := a.closePresenceRecovery(ctx); stopErr != nil {
			return stopErr
		}
		if stopErr := a.closeChannelSubmissions(ctx); stopErr != nil {
			return stopErr
		}
		if a.messageChannelStore != nil {
			if stopErr := a.messageChannelStore.Stop(ctx); stopErr != nil {
				a.logLifecycleWarn("person_directory_admission", "stop_before_start", stopErr)
				err = errors.Join(err, stopErr)
			}
		}
		if a.channelAppends != nil {
			if stopErr := a.channelAppends.Stop(ctx); stopErr != nil {
				a.logLifecycleWarn("channel_append", "stop_before_start", stopErr)
				err = errors.Join(err, stopErr)
			}
		}
		if a.clusterStarted && a.cluster != nil {
			if stopErr := a.cluster.Stop(ctx); stopErr != nil {
				a.logLifecycleWarn("cluster", "stop_before_start", stopErr)
				err = errors.Join(err, stopErr)
				if stopRetainsDependencies(stopErr) {
					return err
				}
			} else {
				a.clusterStarted = false
			}
		}
		if stopErr := a.closeControllerTaskAudit(); stopErr != nil {
			a.logLifecycleWarn("controller_task_audit", "stop", stopErr)
			err = errors.Join(err, stopErr)
		}
		err = errors.Join(err, a.closeOpsMCPCalls(), a.waitManagedGoroutines(ctx), a.syncLogger())
		return err
	}
	var err error
	if admission, ok := a.gateway.(gatewayDrainRuntime); ok {
		admission.SetAcceptingNewSessions(false)
	}
	if stopErr := a.drainGatewaySubmissions(ctx); stopErr != nil {
		return errors.Join(stopErr, a.syncLogger())
	}
	// MQTT quiescence joins physical-close callbacks on the gateway transport
	// loop. Keep that loop and business dependencies alive until cleanup joins;
	// a timeout retains them for a later Stop attempt.
	if stopErr := a.mqtt.Stop(ctx); stopErr != nil {
		a.logLifecycleWarn("mqtt", "stop", stopErr)
		return errors.Join(stopErr, a.syncLogger())
	}
	if a.gatewayStarted && a.gateway != nil {
		if stopErr := a.gateway.Stop(); stopErr != nil {
			a.logLifecycleWarn("gateway", "stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.gatewayStarted = false
		}
	}
	if a.prometheusStarted && a.prometheus != nil {
		if stopErr := a.prometheus.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("prometheus", "stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.prometheusStarted = false
		}
	}
	if a.managerStarted && a.manager != nil {
		if stopErr := a.manager.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("manager", "stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.managerStarted = false
		}
	}
	if a.apiStarted && a.api != nil {
		if stopErr := a.api.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("api", "stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.apiStarted = false
		}
	}
	if a.topStarted && a.top != nil {
		if stopErr := a.top.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("top", "stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.topStarted = false
		}
	}
	if a.backupRuntimeStarted && a.backupRuntime != nil {
		if stopErr := a.backupRuntime.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("backup_runtime", "stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.backupRuntimeStarted = false
		}
	}
	if stopErr := a.closeChannelSubmissions(ctx); stopErr != nil {
		return errors.Join(err, stopErr)
	}
	if a.messageChannelStore != nil {
		if stopErr := a.messageChannelStore.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("person_directory_admission", "stop", stopErr)
			err = errors.Join(err, stopErr)
			// Directory batches still call the cluster Slot proposal path. Preserve
			// their projector and cluster dependencies until a later Stop joins them.
			return errors.Join(err, a.syncLogger())
		}
	}
	if a.channelAppendStarted && a.channelAppends != nil {
		if stopErr := a.channelAppends.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("channel_append", "stop", stopErr)
			err = errors.Join(err, stopErr)
			// Channel append keeps the same graceful drain alive after a caller
			// deadline. Its delivery, conversation, plugin, webhook, and cluster
			// dependencies must remain running until a later Stop finishes that drain.
			return errors.Join(err, a.syncLogger())
		} else {
			a.channelAppendStarted = false
		}
	}
	if a.messageUpdateWorker != nil {
		if stopErr := a.messageUpdateWorker.Stop(ctx); stopErr != nil {
			return errors.Join(err, stopErr)
		}
	}
	if a.personDirectoryStarted && a.personDirectoryProjector != nil {
		if stopErr := a.personDirectoryProjector.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("person_directory", "stop", stopErr)
			err = errors.Join(err, stopErr)
			// Projector workers still read source tasks and write UID-owned
			// memberships through cluster ports. Preserve every dependency until
			// a later Stop joins the same projector generation.
			return errors.Join(err, a.syncLogger())
		} else {
			a.personDirectoryStarted = false
		}
	}
	if a.deliveryStarted && a.deliveryWorker != nil {
		if stopErr := a.deliveryWorker.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("delivery_worker", "stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.deliveryStarted = false
			if a.deliveryRemoteClient != nil {
				a.deliveryRemoteClient.Close()
			}
		}
	}
	if a.webhookStarted && a.webhook != nil {
		if stopErr := a.webhook.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("webhook", "stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.webhookStarted = false
		}
	}
	if a.pluginHookStarted && a.pluginHook != nil {
		if stopErr := a.pluginHook.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("plugin_hook", "stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.pluginHookStarted = false
		}
	}
	if a.pluginRuntimeStarted && a.pluginRuntime != nil {
		if stopErr := a.pluginRuntime.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("plugin_runtime", "stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.pluginRuntimeStarted = false
		}
	}
	if a.presenceStarted && a.presenceWorker != nil {
		if stopErr := a.presenceWorker.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("presence_worker", "stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.presenceStarted = false
		}
	}
	if a.seedJoinStarted && a.seedJoinLoop != nil {
		if stopErr := a.seedJoinLoop.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("seed_join", "stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.seedJoinStarted = false
		}
	}
	if stopErr := a.closePresenceRecovery(ctx); stopErr != nil {
		return errors.Join(err, stopErr)
	}
	if a.presenceAuthorityClient != nil {
		a.presenceAuthorityClient.Close()
	}
	if a.clusterStarted && a.cluster != nil {
		if stopErr := a.cluster.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("cluster", "stop", stopErr)
			err = errors.Join(err, stopErr)
			if stopRetainsDependencies(stopErr) {
				return err
			}
		} else {
			a.clusterStarted = false
		}
	}
	if stopErr := a.closeControllerTaskAudit(); stopErr != nil {
		a.logLifecycleWarn("controller_task_audit", "stop", stopErr)
		err = errors.Join(err, stopErr)
	}
	if stopErr := a.closeOpsMCPCalls(); stopErr != nil {
		a.logLifecycleWarn("ops_mcp_audit", "stop", stopErr)
		err = errors.Join(err, stopErr)
	}
	if !a.gatewayStarted && !a.prometheusStarted && !a.managerStarted && !a.apiStarted && !a.topStarted && !a.backupRuntimeStarted && !a.channelAppendStarted && !a.personDirectoryStarted && !a.deliveryStarted && !a.webhookStarted && !a.pluginHookStarted && !a.pluginRuntimeStarted && !a.presenceStarted && !a.seedJoinStarted && !a.clusterStarted {
		a.started = false
		err = errors.Join(err, a.waitManagedGoroutines(ctx))
	}
	err = errors.Join(err, a.syncLogger())
	return err
}

func (a *App) waitManagedGoroutines(ctx context.Context) error {
	if a == nil || a.goroutines == nil {
		return nil
	}
	modules := []goruntimeregistry.Module{
		goruntimeregistry.ModuleAPI,
		goruntimeregistry.ModuleManager,
		goruntimeregistry.ModuleGateway,
		goruntimeregistry.ModuleTransport,
		goruntimeregistry.ModuleCluster,
		goruntimeregistry.ModuleController,
		goruntimeregistry.ModuleSlot,
		goruntimeregistry.ModuleChannel,
		goruntimeregistry.ModuleDatabase,
		goruntimeregistry.ModulePresence,
		goruntimeregistry.ModuleChannelAppend,
		goruntimeregistry.ModuleDelivery,
		goruntimeregistry.ModuleWebhook,
		goruntimeregistry.ModulePlugin,
		goruntimeregistry.ModuleBackup,
		goruntimeregistry.ModuleObservability,
		goruntimeregistry.ModuleApp,
	}
	var err error
	for _, module := range modules {
		if waitErr := a.goroutines.Group(module).WaitFrom(ctx, a.goroutineBaseline); waitErr != nil {
			a.logLifecycleWarn(string(module), "stop", waitErr)
			err = errors.Join(err, waitErr)
		}
	}
	return err
}

func (a *App) closeOpsMCPCalls() error {
	if a == nil || a.opsMCPCalls == nil {
		return nil
	}
	err := a.opsMCPCalls.Close()
	a.opsMCPCalls = nil
	return err
}

func (a *App) syncLogger() error {
	if a == nil || a.logger == nil {
		return nil
	}
	return a.logger.Sync()
}

func (a *App) rollbackStarted(ctx context.Context) error {
	a.gatewayReady.Store(false)
	if err := a.mqtt.Stop(ctx); err != nil {
		return err
	}
	var err error
	if stopErr := a.drainGatewaySubmissions(ctx); stopErr != nil {
		return stopErr
	}
	if a.prometheusStarted && a.prometheus != nil {
		if stopErr := a.prometheus.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("prometheus", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.prometheusStarted = false
		}
	}
	if a.managerStarted && a.manager != nil {
		if stopErr := a.manager.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("manager", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.managerStarted = false
		}
	}
	if a.apiStarted && a.api != nil {
		if stopErr := a.api.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("api", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.apiStarted = false
		}
	}
	if a.topStarted && a.top != nil {
		if stopErr := a.top.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("top", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.topStarted = false
		}
	}
	if a.backupRuntimeStarted && a.backupRuntime != nil {
		if stopErr := a.backupRuntime.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("backup_runtime", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.backupRuntimeStarted = false
		}
	}
	if stopErr := a.closeChannelSubmissions(ctx); stopErr != nil {
		return errors.Join(err, stopErr)
	}
	if a.messageChannelStore != nil {
		if stopErr := a.messageChannelStore.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("person_directory_admission", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
			// Admission batches still own source-Slot proposals. Keep the
			// projector and cluster available until a later Stop joins them.
			return err
		}
	}
	if a.channelAppendStarted && a.channelAppends != nil {
		if stopErr := a.channelAppends.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("channel_append", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
			// Keep already-started post-commit dependencies available for the
			// channel append drain. App remains retryable because started and the
			// component flags are cleared only after a complete later Stop.
			return err
		} else {
			a.channelAppendStarted = false
		}
	}
	if a.messageUpdateWorker != nil {
		if stopErr := a.messageUpdateWorker.Stop(ctx); stopErr != nil {
			return errors.Join(err, stopErr)
		}
	}
	if a.personDirectoryStarted && a.personDirectoryProjector != nil {
		if stopErr := a.personDirectoryProjector.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("person_directory", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
			return err
		} else {
			a.personDirectoryStarted = false
		}
	}
	if a.deliveryStarted && a.deliveryWorker != nil {
		if stopErr := a.deliveryWorker.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("delivery_worker", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.deliveryStarted = false
			if a.deliveryRemoteClient != nil {
				a.deliveryRemoteClient.Close()
			}
		}
	}
	if a.webhookStarted && a.webhook != nil {
		if stopErr := a.webhook.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("webhook", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.webhookStarted = false
		}
	}
	if a.pluginHookStarted && a.pluginHook != nil {
		if stopErr := a.pluginHook.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("plugin_hook", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.pluginHookStarted = false
		}
	}
	if a.pluginRuntimeStarted && a.pluginRuntime != nil {
		if stopErr := a.pluginRuntime.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("plugin_runtime", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.pluginRuntimeStarted = false
		}
	}
	if a.presenceStarted && a.presenceWorker != nil {
		if stopErr := a.presenceWorker.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("presence_worker", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.presenceStarted = false
		}
	}
	if a.seedJoinStarted && a.seedJoinLoop != nil {
		if stopErr := a.seedJoinLoop.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("seed_join", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
		} else {
			a.seedJoinStarted = false
		}
	}
	if stopErr := a.closePresenceRecovery(ctx); stopErr != nil {
		return errors.Join(err, stopErr)
	}
	if a.presenceAuthorityClient != nil {
		a.presenceAuthorityClient.Close()
	}
	if a.clusterStarted && a.cluster != nil {
		if stopErr := a.cluster.Stop(ctx); stopErr != nil {
			a.logLifecycleWarn("cluster", "rollback_stop", stopErr)
			err = errors.Join(err, stopErr)
			if stopRetainsDependencies(stopErr) {
				return err
			}
		} else {
			a.clusterStarted = false
		}
	}
	if stopErr := a.closeControllerTaskAudit(); stopErr != nil {
		a.logLifecycleWarn("controller_task_audit", "rollback_stop", stopErr)
		err = errors.Join(err, stopErr)
	}
	if err == nil {
		a.started = false
	}
	return err
}

// stopRetainsDependencies distinguishes active shutdown ownership from an
// ordinary cleanup diagnostic, which must not block unrelated cleanup.
func stopRetainsDependencies(err error) bool {
	var incomplete interface{ StopIncomplete() bool }
	return errors.As(err, &incomplete) && incomplete.StopIncomplete()
}

// closePresenceRecovery retains the cohort and its cluster dependency until
// every executing owner has joined. A later lifecycle call may retry the drain.
func (a *App) closePresenceRecovery(ctx context.Context) error {
	if a.presenceRecovery == nil {
		return nil
	}
	if err := a.presenceRecovery.Close(ctx); err != nil {
		return err
	}
	a.presenceRecovery = nil
	return nil
}

func (a *App) logLifecycleError(component, phase string, err error) {
	if err == nil {
		return
	}
	if phase == "start" {
		a.startupConsole.failed(component, err)
	}
	a.lifecycleLogger().Error("app lifecycle component failed",
		wklog.Event("internal.app.lifecycle_start_failed"),
		wklog.String("component", component),
		wklog.String("phase", phase),
		wklog.Error(err),
	)
}

func (a *App) logLifecycleWarn(component, phase string, err error) {
	if err == nil {
		return
	}
	event := "internal.app.lifecycle_stop_failed"
	if phase == "rollback_stop" {
		event = "internal.app.lifecycle_rollback_failed"
	}
	a.lifecycleLogger().Warn("app lifecycle component stop failed",
		wklog.Event(event),
		wklog.String("component", component),
		wklog.String("phase", phase),
		wklog.Error(err),
	)
}

func (a *App) lifecycleLogger() wklog.Logger {
	if a == nil || a.logger == nil {
		return wklog.NewNop()
	}
	return a.logger.Named("lifecycle")
}

func (a *App) readyzReport(ctx context.Context) (bool, any) {
	if a == nil || a.cluster == nil {
		return false, map[string]any{"ready": false, "reason": "cluster not configured"}
	}
	if a.restoreMaintenance.Load() {
		return false, map[string]any{
			"ready": false, "reason": "restore maintenance",
		}
	}
	if a.gateway != nil && !a.gatewayReady.Load() {
		return false, map[string]any{"ready": false, "reason": "gateway not ready"}
	}
	if a.seedJoinPreActivationMode(ctx) {
		a.lifecycleMu.Lock()
		ready := a.clusterStarted && a.gatewayStarted
		a.lifecycleMu.Unlock()
		if ready {
			return true, map[string]any{"ready": true}
		}
		return false, map[string]any{"ready": false, "reason": "seed join runtime not ready"}
	}
	routes, ok := a.cluster.(clusterWriteReadyRuntime)
	if !ok {
		return true, map[string]any{"ready": true}
	}
	var lastErr error
	if clusterWriteReady(ctx, routes, &lastErr) {
		return true, map[string]any{"ready": true}
	}
	reason := "cluster write routing not ready"
	if lastErr != nil {
		reason = lastErr.Error()
	}
	return false, map[string]any{"ready": false, "reason": reason}
}

func (a *App) waitClusterWriteReady(ctx context.Context) error {
	return a.waitClusterReady(ctx, "cluster write readiness", clusterWriteReady)
}

func (a *App) waitClusterReady(ctx context.Context, label string, ready func(context.Context, clusterWriteReadyRuntime, *error) bool) error {
	routes, ok := a.cluster.(clusterWriteReadyRuntime)
	if !ok {
		return nil
	}
	timeout := a.cfg.Cluster.Timeouts.Start
	if timeout <= 0 {
		timeout = defaultClusterWriteReadyTimeout
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(clusterWriteReadyPollInterval)
	defer ticker.Stop()

	var lastErr error
	for {
		if ready(waitCtx, routes, &lastErr) {
			return nil
		}
		select {
		case <-waitCtx.Done():
			if lastErr != nil {
				return fmt.Errorf("internal/app: %s: %w", label, lastErr)
			}
			return fmt.Errorf("internal/app: %s: %w", label, waitCtx.Err())
		case <-ticker.C:
		}
	}
}

func clusterWriteReady(ctx context.Context, routes clusterWriteReadyRuntime, lastErr *error) bool {
	snapshot, ready := clusterRestoreRoutingReady(routes, lastErr)
	if !ready {
		return false
	}
	if probe, ok := routes.(clusterWriteProbeRuntime); ok {
		probeCtx, cancel := context.WithTimeout(ctx, clusterWriteReadyProbeBudget(snapshot))
		err := probe.ProbeWriteReady(probeCtx)
		cancel()
		if err != nil {
			*lastErr = fmt.Errorf("write probe: %w", err)
			return false
		}
	}
	return true
}

type hashSlotAuthorityRouter interface {
	RouteAuthorityHashSlot(uint16) (cluster.RouteAuthority, error)
}

func clusterRestoreRoutingReady(routes clusterWriteReadyRuntime, lastErr *error) (cluster.Snapshot, bool) {
	snapshot := routes.Snapshot()
	if !snapshot.RoutesReady || !snapshot.SlotsReady || !snapshot.ChannelsReady || snapshot.HashSlotCount == 0 {
		*lastErr = fmt.Errorf("snapshot not ready: routes=%t slots=%t channels=%t hashSlotCount=%d", snapshot.RoutesReady, snapshot.SlotsReady, snapshot.ChannelsReady, snapshot.HashSlotCount)
		return snapshot, false
	}
	if scalarRoutes, ok := routes.(hashSlotAuthorityRouter); ok {
		for hashSlot := uint16(0); hashSlot < snapshot.HashSlotCount; hashSlot++ {
			authority, err := scalarRoutes.RouteAuthorityHashSlot(hashSlot)
			if err != nil {
				*lastErr = fmt.Errorf("route hash slot %d: %w", hashSlot, err)
				return snapshot, false
			}
			if authority.LeaderNodeID == 0 {
				*lastErr = fmt.Errorf("route hash slot %d has no leader", hashSlot)
				return snapshot, false
			}
		}
		return snapshot, true
	}
	for hashSlot := uint16(0); hashSlot < snapshot.HashSlotCount; hashSlot++ {
		route, err := routes.RouteHashSlot(hashSlot)
		if err != nil {
			*lastErr = fmt.Errorf("route hash slot %d: %w", hashSlot, err)
			return snapshot, false
		}
		if route.Leader == 0 {
			*lastErr = fmt.Errorf("route hash slot %d has no leader", hashSlot)
			return snapshot, false
		}
	}
	return snapshot, true
}

func clusterWriteReadyProbeBudget(snapshot cluster.Snapshot) time.Duration {
	budget := clusterWriteReadyProbeTimeout
	if snapshot.SlotCount > 0 {
		scaled := time.Duration(snapshot.SlotCount) * clusterWriteReadyProbePerSlot
		if scaled > budget {
			budget = scaled
		}
	}
	return budget
}
