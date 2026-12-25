package cluster

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelreplication "github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/internal/lifecycle"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/observe"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/propose"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
	"github.com/WuKongIM/WuKongIM/pkg/dataformat"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/raftlog"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	slotproxy "github.com/WuKongIM/WuKongIM/pkg/slot/proxy"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

var (
	clusterMetaSlicePool      = readpool.NewSlicePool[channelruntime.Meta](256)
	clusterMsgPtrSlicePool    = readpool.NewSlicePool[*channelruntime.Message](256)
	clusterPermReadSlicePool  = readpool.NewSlicePool[slotproxy.PermissionMetadataRead](256)
	clusterUpdateReadPool     = readpool.NewSlicePool[metadb.MessageUpdateRead](256)
	clusterUpdateIDUint64Pool = readpool.NewSlicePool[uint64](256)
)

func noopCancel() {}

func withBoundedTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok && !deadline.After(time.Now().Add(timeout)) {
			return ctx, noopCancel
		}
	}
	return context.WithTimeout(ctx, timeout)
}

// Option customizes Node construction.
type Option func(*Node)

type resultProposer interface {
	ProposeResult(context.Context, propose.Request) ([]byte, error)
}

type slotReconciler interface {
	Reconcile(context.Context, control.Snapshot) error
}

type taskExecutor interface {
	Reconcile(context.Context, control.Snapshot) error
}

type channelService interface {
	Append(context.Context, channelruntime.AppendRequest) (channelruntime.AppendResult, error)
	AppendBatch(context.Context, channelruntime.AppendBatchRequest) (channelruntime.AppendBatchResult, error)
	ResolveAppendAuthority(context.Context, channelruntime.ChannelID) (channelruntime.Meta, error)
	ReadChannelLastVisible(context.Context, channelruntime.ChannelID, uint64) (channelruntime.Message, bool, error)
	RetentionView(context.Context, channelruntime.ChannelID) (channelruntime.RetentionView, error)
	ApplyRetentionBoundary(context.Context, channelruntime.RetentionApplyRequest) (channelruntime.RetentionApplyResult, error)
	RuntimeSnapshot(context.Context) (channelruntime.RuntimeSnapshot, error)
	RuntimeProbe(context.Context, channelruntime.RuntimeSelector) (channelruntime.RuntimeProbeResult, error)
	RuntimeEvict(context.Context, channelruntime.RuntimeSelector) (channelruntime.RuntimeEvictResult, error)
	DrainChannel(context.Context, channelruntime.DrainChannelRequest) (channelruntime.DrainChannelResult, error)
	Tick(context.Context) error
	Close() error
}

const (
	latestMessageScanBatch      = 64
	latestMessageScanMinBudget  = 512
	latestMessageScanMultiplier = 16
)

type localLatestChannelKey struct {
	id  string
	typ uint8
}

type localLatestVisibility struct {
	hw               uint64
	retentionThrough uint64
}

// routeAuthorityReadView binds one immutable Raft route table to the
// Node-local observation epochs published for exactly that table boundary.
type routeAuthorityReadView struct {
	// table is the immutable Router snapshot covered by this publication.
	table *routing.Table
	// epochs stores the Node-local authority epoch aligned by physical hash slot.
	epochs []uint64
}

// slotPeersReadView caches immutable multiraft.NodeID peer slices derived from
// one immutable *routing.Table snapshot so PeersForSlot avoids per-call copies.
type slotPeersReadView struct {
	// table is the immutable Router snapshot that produced peers.
	table *routing.Table
	// peers maps physical Slot ID to a full-slice-isolated read-only peer slice.
	peers map[uint32][]multiraft.NodeID
}

// Node is the cluster lifecycle root and public runtime facade.
type Node struct {
	// presenceBoot is equality-only process identity; ordering comes from committed G.
	presenceBoot uint64
	// presenceProbeMu bounds unjoined endpoint probes to one owned client.
	presenceProbeMu      sync.Mutex
	presenceProbePending *clusternet.TransportClient
	presenceProtocol     atomic.Uint32
	presenceRead         atomic.Pointer[presenceReadView]
	// presenceRetired survives local publication changes; no old G reopens after a claim attempt.
	presenceRetired atomic.Pointer[presenceRetiredView]
	cfg             Config
	resources       []lifecycle.NamedResource
	control         control.Controller
	router          *routing.Router
	// slotPeersCache caches immutable multiraft peer slices keyed by the current *routing.Table pointer.
	slotPeersCache   atomic.Pointer[slotPeersReadView]
	discovery        *clusternet.Discovery
	transportServer  *clusternet.TransportServer
	transportClient  *clusternet.TransportClient
	slotStatusCaller clusternet.Caller
	// slotStatusRuntime proves current local Slot runtime availability and observed leadership for write readiness.
	slotStatusRuntime slotStatusRuntime
	// writeProbe owns one in-flight noop batch and a short-lived authority-fenced write proof.
	writeProbe writeProbeCache
	slots      slotReconciler
	tasks      taskExecutor
	// preferredLeaderReconciler is an idle-only background seam and is never
	// invoked synchronously by Start, applySnapshot, or the control watch loop.
	preferredLeaderReconciler taskExecutor
	channels                  channelService
	// channelsSupportsPayloadLease publishes whether the currently installed
	// Channel service executes durable appends through QuorumLog and honors
	// ch.Record.PayloadLease. Updated atomically whenever channels changes.
	channelsSupportsPayloadLease atomic.Bool
	// channelDataNodes tracks health-schedulable data nodes for default Channel placement.
	channelDataNodes dataNodeView
	// channelDataPlaneLease gates local Channel leader appends on fresh control visibility.
	channelDataPlaneLease *channelDataPlaneLeaseGuard
	// defaultControl reports whether Node constructed the Controller runtime.
	defaultControl bool
	// defaultControlRaftTransport owns the bounded Controller Raft send workers.
	defaultControlRaftTransport *control.RaftTransport
	// defaultTransport reports whether Node constructed the node RPC transport.
	defaultTransport bool
	// defaultChannels reports whether Node constructed channels during Start.
	defaultChannels bool
	// channelRPCGateway is registered once per transport server and atomically
	// follows Channel runtime rebuilds after a restore activation.
	channelRPCGateway *channels.ServiceGateway
	// channelQuorumGateway is registered once and follows node-owned quorum runtime rebuilds.
	channelQuorumGateway *channels.QuorumExchangeGateway
	// defaultChannelReplication owns local durability, peer batches, and recovery workers.
	defaultChannelReplication *channelreplication.Runtime
	// defaultChannelStore owns the Node-created message DB factory.
	defaultChannelStore *channelstore.MessageDBFactory
	// channelStoreFactory is the narrow acquisition surface used by local message read facades.
	// Production falls back to defaultChannelStore; tests may supply an independently tracked factory.
	channelStoreFactory channelstore.Factory
	// defaultSlots reports whether Node constructed the local Slot runtime.
	defaultSlots bool
	// defaultProposer owns the service bound to the current Slot runtime and transport.
	defaultProposer bool
	// defaultTaskExecutor owns task handlers bound to the current Slot runtime and Controller.
	defaultTaskExecutor bool
	// defaultPreferredLeaderReconciler reports whether Node constructed the idle placement reconciler.
	defaultPreferredLeaderReconciler bool
	// defaultSlotRuntime owns the Node-created Slot Multi-Raft runtime.
	defaultSlotRuntime *multiraft.Runtime
	// readBarrierDeadlines pools per-call ReadSlotBarrier/ReadSlotBarriersInto
	// deadline contexts and timers so local Slot barriers bound execution to
	// readSlotBarrierTimeout without calling parent.Done() or breaking caller
	// context recycling.
	readBarrierDeadlines readBarrierDeadlinePool
	// slotRaftDiagnostics performs context-bounded, owner-loop fresh Slot status reads.
	slotRaftDiagnostics slotRaftDiagnosticReader
	// defaultSlotRaftDB owns the Node-created Slot Raft log store.
	defaultSlotRaftDB *raftlog.DB
	// defaultSlotMetaDB owns the Node-created Slot metadata store.
	defaultSlotMetaDB *metadb.DB
	// defaultSlotProxy provides authoritative Slot-owner metadata operations.
	defaultSlotProxy *slotproxy.Store
	// defaultSlotProposer adapts the default Slot runtime to the propose service.
	defaultSlotProposer propose.SlotRuntime
	// defaultSlotLeaderCoalescer merges concurrent local and forwarded
	// person-directory Slot proposals arriving at the local Slot leader.
	defaultSlotLeaderCoalescer atomic.Pointer[personDirectorySlotCoalescer]
	// messageEventStreamCache keeps in-flight stream event projections on the Slot leader.
	messageEventStreamCache *messageEventStreamCache
	// messageEventFinishCoalescer groups concurrent stream.finish proposals for the same channel.
	messageEventFinishCoalescer *messageEventFinishCoalescer
	// pendingRPCHandlers stores public RPC handlers until the default transport exists.
	pendingRPCHandlers map[uint8]clusternet.Handler
	// localPersonPrepare invokes the registered person-directory preparation
	// receiver directly for local-node calls without JSON marshal/unmarshal,
	// sharing the same bounded owned/gate admission channels as RPC 109.
	localPersonPrepare func(context.Context, []metadb.PersonDirectoryTaskLocation) ([]metadb.PersonDirectoryAppendFence, error)
	// personDirCoalescer merges concurrent same-(kind, slotID) person-directory
	// Raft proposals while another proposal for that lane is already in flight.
	personDirCoalescer atomic.Pointer[personDirectorySlotCoalescer]
	// personPrepareCoalescer bounds concurrent origin person-directory
	// preparation calls per target node and coalesces waiting burst callers
	// into deduplicated waves up to personPrepareMaxItems.
	personPrepareCoalescer atomic.Pointer[personPrepareCoalescer]
	// registeredRPCHandlers records handlers installed on the current default transport.
	registeredRPCHandlers map[uint8]struct{}
	// routeAuthorityWatchers receive best-effort route authority change events.
	routeAuthorityWatchers []chan RouteAuthorityEvent
	// routeAuthorityEpochs tracks observed authority epochs by physical hash slot.
	routeAuthorityEpochs map[uint16]uint64
	// routeAuthorityPublished tracks the last authority identity published per physical hash slot.
	routeAuthorityPublished map[uint16]routeAuthorityKey
	// routeAuthorityRead stores the last complete route plus local-epoch publication.
	routeAuthorityRead atomic.Pointer[routeAuthorityReadView]
	proposer           interface {
		Propose(context.Context, propose.Request) error
	}
	group lifecycle.Group

	mu              sync.RWMutex
	snapshot        Snapshot
	controlSnapshot control.Snapshot
	// controlPresenceSeq records the control.Runtime presence sequence matching
	// controlSnapshot.Presence (zero when controlSnapshot did not come from a
	// sequence-tracked control source).
	controlPresenceSeq uint64
	// mqttStorageMemberIDs changes only with the durable storage roster.
	mqttStorageMemberIDs []uint64
	// controlApplyMu serializes control snapshot application from startup, watches, and probes.
	controlApplyMu sync.Mutex
	// routeAuthorityPublishMu serializes low-frequency Router mutations with
	// their publication so authority-loss cleanup observes every transition and
	// a delayed publisher cannot replace a newer complete authority read view.
	routeAuthorityPublishMu          sync.Mutex
	routeAuthorityLastPublishedTable *routing.Table
	taskReconcileMu                  sync.Mutex
	taskReconcileCancel              context.CancelFunc
	taskReconcileWG                  sync.WaitGroup
	// taskReconcileWake coalesces notifications without retaining stale snapshots.
	// Its channel identity is immutable after allocation under mu.
	taskReconcileWake     chan struct{}
	preferredLeaderCancel context.CancelFunc
	preferredLeaderWG     sync.WaitGroup
	// preferredLeaderInterval is a test override for the idle background interval.
	preferredLeaderInterval time.Duration
	// preferredLeaderIntentMu protects the currently published Controller-intent
	// generation used to cancel strict transfers before a newer snapshot apply begins.
	preferredLeaderIntentMu         sync.Mutex
	preferredLeaderIntentGeneration *preferredLeaderIntentGeneration
	watchCancel                     context.CancelFunc
	watchWG                         sync.WaitGroup
	channelTickMu                   sync.Mutex
	channelTickCancel               context.CancelFunc
	channelTickWG                   sync.WaitGroup
	channelRetentionMu              sync.Mutex
	channelRetentionCancel          context.CancelFunc
	channelRetentionWG              sync.WaitGroup
	channelRetentionGCMu            sync.Mutex
	channelRetentionCursor          channelruntime.ChannelKey
	channelRetentionNow             func() time.Time
	channelMigrationMu              sync.Mutex
	channelMigrationCancel          context.CancelFunc
	channelMigrationWG              sync.WaitGroup
	// channelMigrationScan bounds and rotates active-task reads across owned hash slots.
	channelMigrationScan migrationTaskScan
	// healthReportCancel stops the low-frequency Controller health reporter.
	healthReportCancel context.CancelFunc
	// healthReporter sends low-frequency Controller node health reports.
	healthReporter *observe.Reporter
	// healthReportWG waits for the low-frequency health reporter to exit.
	healthReportWG   sync.WaitGroup
	slotLeaderCancel context.CancelFunc
	slotLeaderWG     sync.WaitGroup
	// channelPromiseProbeState owns the paced authority-promise activation loop
	// and the private probe client used for unjoined endpoints.
	channelPromiseProbeState
	started  atomic.Bool
	stopping atomic.Bool
	// maintenanceAdmissionMu linearizes restore maintenance transitions with
	// ordinary Slot proposal enqueue, including forwarded requests.
	maintenanceAdmissionMu sync.RWMutex
	// releaseWriteAdmissionFn caches maintenanceAdmissionMu.RUnlock once per
	// Node so hot acquireWriteAdmission callers avoid a per-call method closure.
	releaseWriteAdmissionFn func()
	maintenance             atomic.Bool
}

// preferredLeaderIntentGeneration linearizes snapshot invalidation against
// the final nonblocking Raft TransferLeader call. It implements context.Context
// directly with lazy Done() channel creation so routine Controller heartbeats
// do not allocate context.WithCancel state when no transfer is active.
type preferredLeaderIntentGeneration struct {
	// mu serializes invalidation, lazy Done() allocation, and guarded actions.
	mu sync.Mutex
	// done is lazily allocated on Done() while current and closed on invalidate().
	done chan struct{}
	// current reports whether guarded actions may still execute.
	current bool
	// revision, hasTasks, and slots hold only the immutable Controller intent
	// fields required for exact matching without cloning unrelated Snapshot
	// sections such as PresenceState.
	revision uint64
	hasTasks bool
	slots    []control.SlotAssignment
}

// New validates cfg, records format identity for a fresh directory, and creates a node.
// Nonempty unregistered directories are rejected before writable runtimes open.
func New(cfg Config, opts ...Option) (*Node, error) {
	cfg = cfg.WithDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if err := validateOfflineImportConfig(cfg); err != nil {
		return nil, err
	}
	if err := dataformat.EnsureFresh(cfg.DataDir, cfg.CreatedBy, cfg.Control.StateDir); err != nil {
		return nil, err
	}
	node := &Node{cfg: cfg, router: routing.NewRouter(), discovery: clusternet.NewDiscovery(), snapshot: Snapshot{NodeID: cfg.NodeID}, channelDataPlaneLease: newChannelDataPlaneLeaseGuard(time.Now, cfg.HealthReport.TTL), messageEventStreamCache: newMessageEventStreamCache(0), messageEventFinishCoalescer: newMessageEventFinishCoalescer(defaultMessageEventFinishCoalesceWindow)}
	boot, err := newPresenceBoot()
	if err != nil {
		return nil, err
	}
	node.releaseWriteAdmissionFn = node.maintenanceAdmissionMu.RUnlock
	node.presenceBoot = boot
	node.personDirCoalescer.Store(newPersonDirectorySlotCoalescerWithRegistry(node.Propose, cfg.Goroutines))
	node.personPrepareCoalescer.Store(newPersonPrepareCoalescer(node.callPersonDirectoryPreparationRaw, cfg.Goroutines))
	for _, opt := range opts {
		if opt != nil {
			opt(node)
		}
	}
	return node, nil
}

func withResources(resources ...lifecycle.NamedResource) Option {
	return func(n *Node) {
		n.resources = append([]lifecycle.NamedResource(nil), resources...)
	}
}

func withController(controller control.Controller) Option {
	return func(n *Node) { n.control = controller }
}

func withSlotReconciler(reconciler slotReconciler) Option {
	return func(n *Node) { n.slots = reconciler }
}

func withSlotStatusRuntime(runtime slotStatusRuntime) Option {
	return func(n *Node) { n.slotStatusRuntime = runtime }
}

func withTaskExecutor(executor taskExecutor) Option {
	return func(n *Node) { n.tasks = executor }
}

func withPreferredLeaderReconciler(reconciler taskExecutor) Option {
	return func(n *Node) { n.preferredLeaderReconciler = reconciler }
}

func withPreferredLeaderReconcileInterval(interval time.Duration) Option {
	return func(n *Node) { n.preferredLeaderInterval = interval }
}

// WithChannels overrides the default Channel service hosted by Node.
func WithChannels(service *channels.Service) Option {
	return func(n *Node) {
		n.channels = service
		n.updateChannelsPayloadLease(service)
		n.defaultChannels = false
	}
}

// WithProposer overrides the default Slot propose service used by Node.Propose.
func WithProposer(proposer interface {
	Propose(context.Context, propose.Request) error
}) Option {
	return func(n *Node) { n.proposer = proposer }
}

// NodeID returns this node's stable cluster identity.
func (n *Node) NodeID() uint64 {
	if n == nil {
		return 0
	}
	return n.cfg.NodeID
}

// ClusterID returns the effective cluster identity after configuration defaults are applied.
func (n *Node) ClusterID() string {
	if n == nil {
		return ""
	}
	return n.cfg.Control.ClusterID
}

// ListenAddr returns the bound cluster transport address when the node is running.
func (n *Node) ListenAddr() string {
	if n == nil {
		return ""
	}
	if n.transportServer != nil {
		if addr := n.transportServer.Addr(); addr != "" {
			return addr
		}
	}
	return n.cfg.ListenAddr
}

// NodeCount returns the number of nodes in the latest locally visible control snapshot.
func (n *Node) NodeCount() int {
	if n == nil {
		return 0
	}
	n.mu.RLock()
	defer n.mu.RUnlock()
	return len(n.controlSnapshot.Nodes)
}

// Snapshot returns the latest locally visible cluster readiness summary.
func (n *Node) Snapshot() Snapshot {
	if n == nil {
		return Snapshot{}
	}
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.snapshot
}

// RouteKey routes key using the currently installed route snapshot.
func (n *Node) RouteKey(key string) (Route, error) {
	if err := n.ensureForeground(); err != nil {
		return Route{}, err
	}
	return n.routeWithAuthorityEpoch(convertRoute(n.router.RouteKey(key)))
}

// RouteKeys routes keys using the currently installed route snapshot and preserves input order.
func (n *Node) RouteKeys(keys []string) ([]Route, error) {
	if err := n.ensureForeground(); err != nil {
		return nil, err
	}
	routes, err := n.router.RouteKeys(keys)
	if err != nil {
		return nil, mapRouteError(err)
	}
	out := make([]Route, len(routes))
	for i, route := range routes {
		converted, err := convertRoute(route, nil)
		if err != nil {
			return nil, err
		}
		out[i] = converted
	}
	n.mu.RLock()
	for i := range out {
		out[i].AuthorityEpoch = n.routeAuthorityEpochs[out[i].HashSlot]
	}
	n.mu.RUnlock()
	return out, nil
}

// RouteAuthority routes key using the currently installed route snapshot and
// returns only distributed authority fence fields plus the local observation
// epoch without cloning placement peers.
func (n *Node) RouteAuthority(key string) (RouteAuthority, error) {
	if err := n.ensureForeground(); err != nil {
		return RouteAuthority{}, err
	}
	view := n.loadRouteAuthorityReadView()
	if view == nil || view.table == nil {
		return RouteAuthority{}, mapRouteError(routing.ErrRouteNotReady)
	}
	authority, _, err := view.table.RouteAuthorityKey(key)
	if err != nil {
		return RouteAuthority{}, mapRouteError(err)
	}
	if hashSlot := int(authority.HashSlot); hashSlot < len(view.epochs) {
		authority.AuthorityEpoch = view.epochs[hashSlot]
	}
	return authority, nil
}

// RouteAuthorities routes keys using one installed route snapshot and returns
// only distributed authority fence fields plus the local observation epoch.
func (n *Node) RouteAuthorities(keys []string) ([]RouteAuthority, error) {
	if err := n.ensureForeground(); err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, nil
	}
	view := n.loadRouteAuthorityReadView()
	if view == nil || view.table == nil {
		return nil, mapRouteError(routing.ErrRouteNotReady)
	}
	authorities, err := view.table.RouteAuthorities(keys)
	if err != nil {
		return nil, mapRouteError(err)
	}
	for i := range authorities {
		if hashSlot := int(authorities[i].HashSlot); hashSlot < len(view.epochs) {
			authorities[i].AuthorityEpoch = view.epochs[hashSlot]
		}
	}
	return authorities, nil
}

// RouteKeysPartial routes keys using one installed route snapshot and preserves aligned key-specific failures.
// The outer error reports Node lifecycle or missing-table failures; key-specific failures stay in the result.
func (n *Node) RouteKeysPartial(keys []string) ([]RouteKeyResult, error) {
	if err := n.ensureForeground(); err != nil {
		return nil, err
	}
	results, err := n.router.RouteKeysPartial(keys)
	if err != nil {
		return nil, mapRouteError(err)
	}
	out := make([]RouteKeyResult, len(results))
	for i, result := range results {
		converted, err := convertRoute(result.Route, result.Err)
		if err != nil {
			out[i].Err = err
			continue
		}
		out[i].Route = converted
	}
	n.mu.RLock()
	for i := range out {
		if out[i].Err == nil {
			out[i].Route.AuthorityEpoch = n.routeAuthorityEpochs[out[i].Route.HashSlot]
		}
	}
	n.mu.RUnlock()
	return out, nil
}

// RouteAuthoritiesPartial routes keys using one installed route snapshot and
// preserves aligned key-specific failures without cloning placement fields.
func (n *Node) RouteAuthoritiesPartial(keys []string) ([]RouteAuthorityResult, error) {
	return n.RouteAuthoritiesPartialInto(keys, nil)
}

// RouteAuthoritiesPartialInto routes keys using one installed route snapshot
// into dst when its capacity suffices, preserving aligned failures and local
// authority epochs without cloning placement fields.
func (n *Node) RouteAuthoritiesPartialInto(keys []string, dst []RouteAuthorityResult) ([]RouteAuthorityResult, error) {
	if err := n.ensureForeground(); err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		if dst == nil {
			return nil, nil
		}
		return dst[:0], nil
	}
	view := n.loadRouteAuthorityReadView()
	if view == nil || view.table == nil {
		return nil, mapRouteError(routing.ErrRouteNotReady)
	}
	results, err := view.table.RouteAuthoritiesPartialInto(keys, dst)
	if err != nil {
		return nil, mapRouteError(err)
	}
	for i := range results {
		if results[i].Err != nil {
			results[i].Err = mapRouteError(results[i].Err)
			continue
		}
		if hashSlot := int(results[i].Authority.HashSlot); hashSlot < len(view.epochs) {
			results[i].Authority.AuthorityEpoch = view.epochs[hashSlot]
		}
	}
	return results, nil
}

// RouteHashSlot routes hashSlot using the currently installed route snapshot.
func (n *Node) RouteHashSlot(hashSlot uint16) (Route, error) {
	if err := n.ensureForeground(); err != nil {
		return Route{}, err
	}
	return n.routeWithAuthorityEpoch(convertRoute(n.router.RouteHashSlot(hashSlot)))
}

// RouteAuthorityHashSlot routes hashSlot using one installed route snapshot and
// returns scalar distributed authority fields plus the local observation epoch
// without cloning placement peer slices.
func (n *Node) RouteAuthorityHashSlot(hashSlot uint16) (RouteAuthority, error) {
	if err := n.ensureForeground(); err != nil {
		return RouteAuthority{}, err
	}
	view := n.loadRouteAuthorityReadView()
	if view == nil || view.table == nil {
		return RouteAuthority{}, mapRouteError(routing.ErrRouteNotReady)
	}
	authority, err := view.table.RouteAuthorityHashSlot(hashSlot)
	if err != nil {
		return RouteAuthority{}, mapRouteError(err)
	}
	if int(authority.HashSlot) < len(view.epochs) {
		authority.AuthorityEpoch = view.epochs[authority.HashSlot]
	}
	return authority, nil
}

// Propose submits a Slot metadata command through cluster routing.
func (n *Node) Propose(ctx context.Context, req ProposeRequest) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if err := n.ensureForeground(); err != nil {
		return err
	}
	if n.proposer == nil {
		return ErrNotStarted
	}
	return n.proposer.Propose(ctx, propose.Request{
		Key:     req.Key,
		Command: req.Command,
		Target:  propose.Target{HashSlot: req.Target.HashSlot, HasHashSlot: req.Target.HasHashSlot, SlotID: req.Target.SlotID, HasSlotID: req.Target.HasSlotID},
	})
}

// ProposeResult submits a Slot metadata command and returns FSM apply bytes when supported.
func (n *Node) ProposeResult(ctx context.Context, req ProposeRequest) ([]byte, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if err := n.ensureForeground(); err != nil {
		return nil, err
	}
	if n.proposer == nil {
		return nil, ErrNotStarted
	}
	proposeReq := propose.Request{
		Key:     req.Key,
		Command: req.Command,
		Target:  propose.Target{HashSlot: req.Target.HashSlot, HasHashSlot: req.Target.HasHashSlot, SlotID: req.Target.SlotID, HasSlotID: req.Target.HasSlotID},
	}
	if proposer, ok := n.proposer.(resultProposer); ok {
		return proposer.ProposeResult(ctx, proposeReq)
	}
	return nil, ErrProposalResultUnsupported
}

// RegisterRPC registers a node RPC handler on the default cluster transport.
func (n *Node) RegisterRPC(serviceID uint8, handler NodeRPCHandler) {
	if n == nil || serviceID == 0 || handler == nil {
		return
	}
	// Preserve optional trusted request policies carried by the handler's type.
	var wrapped clusternet.Handler = handler
	n.mu.Lock()
	if n.pendingRPCHandlers == nil {
		n.pendingRPCHandlers = make(map[uint8]clusternet.Handler)
	}
	n.pendingRPCHandlers[serviceID] = wrapped
	server := n.transportServer
	register := false
	if server != nil {
		if n.registeredRPCHandlers == nil {
			n.registeredRPCHandlers = make(map[uint8]struct{})
		}
		if _, ok := n.registeredRPCHandlers[serviceID]; !ok {
			n.registeredRPCHandlers[serviceID] = struct{}{}
			register = true
		}
	}
	n.mu.Unlock()
	if register {
		server.Register(serviceID, wrapped)
	}
}

// CallRPC invokes a node RPC service on a peer node.
func (n *Node) CallRPC(ctx context.Context, nodeID uint64, serviceID uint8, payload []byte) ([]byte, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	// Restore coordination must keep reaching peer nodes after Controller has
	// fenced foreground traffic. The restore handler independently validates
	// the durable coordinator, phase, topology, and per-Slot attempt fences.
	if err := n.ensureForeground(); err != nil &&
		!(err == ErrMaintenance &&
			serviceID == clusternet.RPCScheduledBackupRestore) {
		return nil, err
	}
	n.mu.RLock()
	client := n.transportClient
	n.mu.RUnlock()
	if client == nil {
		return nil, ErrNotStarted
	}
	return client.Call(ctx, nodeID, serviceID, payload)
}

// CallRPCOwned invokes a node RPC service on a peer node transferring ownership
// of payload (which must not be mutated after the call) and returning a pooled
// OwnedBuffer response that the caller must Release after decoding.
func (n *Node) CallRPCOwned(ctx context.Context, nodeID uint64, serviceID uint8, payload []byte) (transport.OwnedBuffer, error) {
	return n.CallRPCOwnedBuffer(ctx, nodeID, serviceID, transport.NewOwnedBuffer(payload, nil))
}

// CallRPCOwnedBuffer invokes a node RPC service on a peer node transferring
// ownership of a pooled request buffer (always released on every return path)
// and returning a pooled OwnedBuffer response that callers must Release.
func (n *Node) CallRPCOwnedBuffer(ctx context.Context, nodeID uint64, serviceID uint8, payload transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	if err := ctxErr(ctx); err != nil {
		payload.Release()
		return transport.OwnedBuffer{}, err
	}
	if err := n.ensureForeground(); err != nil &&
		!(err == ErrMaintenance &&
			serviceID == clusternet.RPCScheduledBackupRestore) {
		payload.Release()
		return transport.OwnedBuffer{}, err
	}
	n.mu.RLock()
	client := n.transportClient
	n.mu.RUnlock()
	if client == nil {
		payload.Release()
		return transport.OwnedBuffer{}, ErrNotStarted
	}
	return client.CallOwnedResponse(ctx, nodeID, serviceID, payload)
}

// WatchRouteAuthorities returns a buffered stream of route authority changes.
func (n *Node) WatchRouteAuthorities() <-chan RouteAuthorityEvent {
	ch := make(chan RouteAuthorityEvent, 16)
	if n == nil {
		close(ch)
		return ch
	}
	n.mu.Lock()
	if n.stopping.Load() {
		close(ch)
		n.mu.Unlock()
		return ch
	}
	n.routeAuthorityWatchers = append(n.routeAuthorityWatchers, ch)
	n.mu.Unlock()
	return ch
}

func (n *Node) publishRouteAuthorityChanges(before *routing.Table) {
	if n == nil || n.router == nil {
		return
	}
	n.routeAuthorityPublishMu.Lock()
	defer n.routeAuthorityPublishMu.Unlock()
	after := n.router.Table()
	n.publishRouteAuthorityTransitionLocked(before, after)
}

func (n *Node) updateRouteAuthorityTable(update func() error) error {
	if n == nil || n.router == nil || update == nil {
		return nil
	}
	n.routeAuthorityPublishMu.Lock()
	defer n.routeAuthorityPublishMu.Unlock()
	before := n.router.Table()
	if err := update(); err != nil {
		return err
	}
	after := n.router.Table()
	n.publishRouteAuthorityTransitionLocked(before, after)
	return nil
}

func (n *Node) updateRouteAuthoritySlotLeaders(statuses []routing.SlotStatus) {
	if n == nil || n.router == nil || len(statuses) == 0 {
		return
	}
	n.routeAuthorityPublishMu.Lock()
	defer n.routeAuthorityPublishMu.Unlock()
	before := n.router.Table()
	n.router.UpdateSlotLeaders(statuses)
	after := n.router.Table()
	n.publishRouteAuthorityTransitionLocked(before, after)
}

func (n *Node) publishRouteAuthorityTransitionLocked(before, after *routing.Table) {
	if before != nil && before == after && n.routeAuthorityLastPublishedTable == after && n.routeAuthorityRead.Load() != nil {
		return
	}
	n.clearMessageEventStreamCacheForLostLocalAuthority(before, after)
	n.dispatchRouteAuthority(n.routeAuthorityChangesForPublish(after)...)
	if after != nil {
		n.routeAuthorityLastPublishedTable = after
	}
}

func (n *Node) dispatchRouteAuthority(authorities ...RouteAuthority) {
	if n == nil || len(authorities) == 0 {
		return
	}
	event := RouteAuthorityEvent{Authorities: append([]RouteAuthority(nil), authorities...)}
	n.mu.RLock()
	defer n.mu.RUnlock()
	for _, watcher := range n.routeAuthorityWatchers {
		select {
		case watcher <- event:
		default:
		}
	}
}

func (n *Node) routeAuthorityChangesForPublish(after *routing.Table) []RouteAuthority {
	if n == nil || after == nil {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.routeAuthorityPublished == nil {
		n.routeAuthorityPublished = make(map[uint16]routeAuthorityKey)
	}
	out := make([]RouteAuthority, 0)
	for hashSlot, slotID := range after.HashToSlot {
		if slotID == 0 {
			continue
		}
		hashSlotID := uint16(hashSlot)
		current := routeAuthorityKey{slotID: slotID, leaderNodeID: after.SlotLeaders[slotID], leaderTerm: after.SlotLeaderTerms[slotID], configEpoch: after.SlotConfigEpochs[slotID], revision: after.Revision}
		published, publishedOK := n.routeAuthorityPublished[hashSlotID]
		if publishedOK && sameRouteAuthorityIdentity(published, current) {
			// Keep the remembered revision aligned with the complete read view even
			// though revision-only changes do not create a new authority identity.
			n.routeAuthorityPublished[hashSlotID] = current
			continue
		}
		n.routeAuthorityPublished[hashSlotID] = current
		out = append(out, RouteAuthority{
			HashSlot:       hashSlotID,
			SlotID:         current.slotID,
			LeaderNodeID:   current.leaderNodeID,
			LeaderTerm:     current.leaderTerm,
			ConfigEpoch:    current.configEpoch,
			RouteRevision:  current.revision,
			AuthorityEpoch: n.authorityEpochForChangeLocked(hashSlotID, published, publishedOK, current),
		})
	}
	n.storeRouteAuthorityReadViewLocked(after, len(out) != 0)
	return out
}

func (n *Node) loadRouteAuthorityReadView() *routeAuthorityReadView {
	if n == nil {
		return nil
	}
	if view := n.routeAuthorityRead.Load(); view != nil {
		return view
	}
	// Production startup installs the complete view before started becomes true.
	// This fallback preserves direct Node construction used by focused package
	// tests without introducing a second allocation on steady-state reads.
	n.mu.RLock()
	table := n.router.Table()
	view := newRouteAuthorityReadView(table, n.routeAuthorityEpochs)
	n.mu.RUnlock()
	if view == nil {
		return nil
	}
	if n.routeAuthorityRead.CompareAndSwap(nil, view) {
		return view
	}
	return n.routeAuthorityRead.Load()
}

func (n *Node) storeRouteAuthorityReadViewLocked(table *routing.Table, authorityChanged bool) {
	if table == nil {
		return
	}
	current := n.routeAuthorityRead.Load()
	if !authorityChanged && current != nil && sameRouteAuthorityTable(current.table, table) {
		return
	}
	n.routeAuthorityRead.Store(newRouteAuthorityReadView(table, n.routeAuthorityEpochs))
}

func sameRouteAuthorityTable(left, right *routing.Table) bool {
	if left == right {
		return true
	}
	if left == nil || right == nil || left.Revision != right.Revision || len(left.HashToSlot) != len(right.HashToSlot) {
		return false
	}
	for hashSlot, leftSlotID := range left.HashToSlot {
		rightSlotID := right.HashToSlot[hashSlot]
		if leftSlotID != rightSlotID ||
			left.SlotLeaders[leftSlotID] != right.SlotLeaders[rightSlotID] ||
			left.SlotLeaderTerms[leftSlotID] != right.SlotLeaderTerms[rightSlotID] ||
			left.SlotConfigEpochs[leftSlotID] != right.SlotConfigEpochs[rightSlotID] {
			return false
		}
	}
	return true
}

func newRouteAuthorityReadView(table *routing.Table, epochs map[uint16]uint64) *routeAuthorityReadView {
	if table == nil {
		return nil
	}
	view := &routeAuthorityReadView{table: table, epochs: make([]uint64, len(table.HashToSlot))}
	for hashSlot := range view.epochs {
		view.epochs[hashSlot] = epochs[uint16(hashSlot)]
	}
	return view
}

func (n *Node) closeRouteAuthorityWatchers() {
	if n == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, watcher := range n.routeAuthorityWatchers {
		close(watcher)
	}
	n.routeAuthorityWatchers = nil
}

func (n *Node) nextAuthorityEpoch(hashSlot uint16, leaderNodeID uint64) uint64 {
	if n == nil {
		return 0
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.nextAuthorityEpochLocked(hashSlot)
}

func (n *Node) authorityEpochForChange(hashSlot uint16, previous routeAuthorityKey, previousOK bool, current routeAuthorityKey) uint64 {
	if n == nil {
		return 0
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.authorityEpochForChangeLocked(hashSlot, previous, previousOK, current)
}

func (n *Node) authorityEpochForChangeLocked(hashSlot uint16, previous routeAuthorityKey, previousOK bool, current routeAuthorityKey) uint64 {
	if !previousOK || !sameRouteAuthorityIdentity(previous, current) {
		return n.nextAuthorityEpochLocked(hashSlot)
	}
	if n.routeAuthorityEpochs == nil {
		n.routeAuthorityEpochs = make(map[uint16]uint64)
	}
	if n.routeAuthorityEpochs[hashSlot] == 0 {
		n.routeAuthorityEpochs[hashSlot] = 1
	}
	return n.routeAuthorityEpochs[hashSlot]
}

func (n *Node) nextAuthorityEpochLocked(hashSlot uint16) uint64 {
	if n.routeAuthorityEpochs == nil {
		n.routeAuthorityEpochs = make(map[uint16]uint64)
	}
	n.routeAuthorityEpochs[hashSlot]++
	return n.routeAuthorityEpochs[hashSlot]
}

func sameRouteAuthorityIdentity(a, b routeAuthorityKey) bool {
	return a.slotID == b.slotID &&
		a.leaderNodeID == b.leaderNodeID &&
		a.leaderTerm == b.leaderTerm &&
		a.configEpoch == b.configEpoch
}

func (n *Node) routeWithAuthorityEpoch(route Route, err error) (Route, error) {
	if err != nil || n == nil {
		return route, err
	}
	n.mu.RLock()
	route.AuthorityEpoch = n.routeAuthorityEpochs[route.HashSlot]
	n.mu.RUnlock()
	return route, nil
}

// AppendChannel appends one message through the hosted Channel service.
func (n *Node) AppendChannel(ctx context.Context, req channelruntime.AppendRequest) (channelruntime.AppendResult, error) {
	if err := ctxErr(ctx); err != nil {
		return channelruntime.AppendResult{}, err
	}
	if err := n.ensureForeground(); err != nil {
		return channelruntime.AppendResult{}, err
	}
	if n.channels == nil {
		return channelruntime.AppendResult{}, ErrNotStarted
	}
	return n.channels.Append(ctx, req)
}

// AppendChannelBatch appends a batch of messages through the hosted Channel service.
func (n *Node) AppendChannelBatch(ctx context.Context, req channelruntime.AppendBatchRequest) (channelruntime.AppendBatchResult, error) {
	return n.AppendChannelBatchInto(ctx, req, nil)
}

func (n *Node) updateChannelsPayloadLease(svc channelService) {
	if n == nil {
		return
	}
	if svc == nil {
		n.channelsSupportsPayloadLease.Store(false)
		return
	}
	sup, ok := svc.(interface{ SupportsPayloadLease() bool })
	n.channelsSupportsPayloadLease.Store(ok && sup.SupportsPayloadLease())
}

// SupportsPayloadLease reports whether this node's hosted Channel service
// honors ch.Message.PayloadLease across quorum and trailing-follower writes.
func (n *Node) SupportsPayloadLease() bool {
	return n != nil && n.channelsSupportsPayloadLease.Load()
}

type channelServiceAppendBatchInto interface {
	AppendBatchInto(context.Context, channelruntime.AppendBatchRequest, []channelruntime.AppendBatchItemResult) (channelruntime.AppendBatchResult, error)
}

// AppendChannelBatchInto appends a batch of messages through the hosted Channel
// service, reusing dst for single-item results when capacity permits.
func (n *Node) AppendChannelBatchInto(ctx context.Context, req channelruntime.AppendBatchRequest, dst []channelruntime.AppendBatchItemResult) (channelruntime.AppendBatchResult, error) {
	if err := ctxErr(ctx); err != nil {
		return channelruntime.AppendBatchResult{}, err
	}
	if err := n.ensureForeground(); err != nil {
		return channelruntime.AppendBatchResult{}, err
	}
	if n.channels == nil {
		return channelruntime.AppendBatchResult{}, ErrNotStarted
	}
	if into, ok := n.channels.(channelServiceAppendBatchInto); ok {
		return into.AppendBatchInto(ctx, req, dst)
	}
	return n.channels.AppendBatch(ctx, req)
}

// ResolveChannelAppendAuthority resolves the Channel append authority through the hosted service.
func (n *Node) ResolveChannelAppendAuthority(ctx context.Context, id channelruntime.ChannelID) (channelruntime.Meta, error) {
	if err := ctxErr(ctx); err != nil {
		return channelruntime.Meta{}, err
	}
	if err := n.ensureForeground(); err != nil {
		return channelruntime.Meta{}, err
	}
	if n.channels == nil {
		return channelruntime.Meta{}, ErrNotStarted
	}
	return n.channels.ResolveAppendAuthority(ctx, id)
}

// ResolveChannelAppendAuthorityReadOnly resolves the Channel append authority
// while allowing warm cache hits to borrow immutable Replicas/ISR slices
// without cloning. Callers must treat returned slices as strictly read-only.
func (n *Node) ResolveChannelAppendAuthorityReadOnly(ctx context.Context, id channelruntime.ChannelID) (channelruntime.Meta, error) {
	if err := ctxErr(ctx); err != nil {
		return channelruntime.Meta{}, err
	}
	if err := n.ensureForeground(); err != nil {
		return channelruntime.Meta{}, err
	}
	if n.channels == nil {
		return channelruntime.Meta{}, ErrNotStarted
	}
	if ro, ok := n.channels.(interface {
		ResolveAppendAuthorityReadOnly(context.Context, channelruntime.ChannelID) (channelruntime.Meta, error)
	}); ok {
		return ro.ResolveAppendAuthorityReadOnly(ctx, id)
	}
	return n.channels.ResolveAppendAuthority(ctx, id)
}

// InvalidateChannelAppendAuthority conditionally removes one failed cached
// authority version so the next bounded router attempt resolves fresh metadata.
func (n *Node) InvalidateChannelAppendAuthority(id channelruntime.ChannelID, leader uint64, epoch uint64, leaderEpoch uint64, routeGeneration uint64) {
	if n == nil || n.channels == nil {
		return
	}
	invalidator, ok := n.channels.(interface {
		InvalidateAppendAuthority(channelruntime.ChannelID, channelruntime.NodeID, uint64, uint64, uint64)
	})
	if !ok {
		return
	}
	invalidator.InvalidateAppendAuthority(id, channelruntime.NodeID(leader), epoch, leaderEpoch, routeGeneration)
}

// ReadChannelCommitted reads locally committed channel messages from the Node-created Channel store.
func (n *Node) ReadChannelCommitted(ctx context.Context, id channelruntime.ChannelID, req channelstore.ReadCommittedRequest) (channelstore.ReadCommittedResult, error) {
	if err := ctxErr(ctx); err != nil {
		return channelstore.ReadCommittedResult{}, err
	}
	if err := n.ensureForeground(); err != nil {
		return channelstore.ReadCommittedResult{}, err
	}
	storeFactory := n.localChannelStoreFactory()
	if storeFactory == nil {
		return channelstore.ReadCommittedResult{}, ErrNotStarted
	}
	store, err := storeFactory.ChannelStore(channelruntime.ChannelKeyForID(id), id)
	if err != nil {
		return channelstore.ReadCommittedResult{}, err
	}
	defer func() { _ = store.Close() }()
	if n.defaultSlotMetaDB == nil {
		return channelstore.ReadCommittedResult{}, ErrNotStarted
	}
	route, err := n.RouteKey(id.ID)
	if err != nil {
		return channelstore.ReadCommittedResult{}, err
	}
	meta, err := n.defaultSlotMetaDB.ForHashSlot(route.HashSlot).GetChannelRuntimeMeta(ctx, id.ID, int64(id.Type))
	if err != nil {
		return channelstore.ReadCommittedResult{}, err
	}
	req.MinSeq = maxReadCommittedMinSeq(req.MinSeq, minAvailableSeq(meta.RetentionThroughSeq))
	return store.ReadCommitted(ctx, req)
}

// ReadChannelCommittedBatch delegates aligned committed-message reads to the
// Channel service, which groups remote calls by exact Channel Leader.
func (n *Node) ReadChannelCommittedBatch(ctx context.Context, reads []channels.CommittedRead) ([]channels.CommittedReadResult, error) {
	results, err := n.ReadChannelOriginalCommittedBatch(ctx, reads)
	if err != nil {
		return nil, err
	}
	if err := n.overlayMessageReads(ctx, reads, results); err != nil {
		return nil, err
	}
	return results, nil
}

// ReadChannelOriginalCommittedBatch proves original publication content through
// the current Channel Leader without applying later payload edits. It preserves
// authority, HW and retention fences; it cannot bypass history retention.
func (n *Node) ReadChannelOriginalCommittedBatch(ctx context.Context, reads []channels.CommittedRead) ([]channels.CommittedReadResult, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if err := n.ensureForeground(); err != nil {
		return nil, err
	}
	reader, ok := n.channels.(interface {
		ReadCommittedBatch(context.Context, []channels.CommittedRead) ([]channels.CommittedReadResult, error)
	})
	if !ok {
		return nil, ErrNotStarted
	}
	return reader.ReadCommittedBatch(ctx, reads)
}

// ReadChannelPersistedBatch routes conversation recents to current-Leader disk state.
func (n *Node) ReadChannelPersistedBatch(ctx context.Context, reads []channels.CommittedRead) ([]channels.CommittedReadResult, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if err := n.ensureForeground(); err != nil {
		return nil, err
	}
	reader, ok := n.channels.(interface {
		ReadPersistedBatch(context.Context, []channels.CommittedRead) ([]channels.CommittedReadResult, error)
	})
	if !ok {
		return nil, ErrNotStarted
	}
	results, err := reader.ReadPersistedBatch(ctx, reads)
	if err != nil {
		return nil, err
	}
	if err := n.overlayMessageReads(ctx, reads, results); err != nil {
		return nil, err
	}
	return results, nil
}

// ReadLocalLatestMessages reads one newest-first page from this node's persisted message replicas.
func (n *Node) ReadLocalLatestMessages(ctx context.Context, beforeMessageID uint64, limit int) ([]channelruntime.Message, bool, uint64, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, false, 0, err
	}
	if err := n.ensureForeground(); err != nil {
		return nil, false, 0, err
	}
	storeFactory := n.localChannelStoreFactory()
	if storeFactory == nil {
		return nil, false, 0, ErrNotStarted
	}
	latestStore, ok := storeFactory.(interface {
		ListLatestMessages(context.Context, uint64, int) ([]channelruntime.Message, bool, uint64, error)
	})
	if !ok {
		return nil, false, 0, channelruntime.ErrInvalidConfig
	}
	if limit <= 0 {
		return nil, false, 0, channelruntime.ErrInvalidConfig
	}
	if n.defaultSlotMetaDB == nil {
		return nil, false, 0, ErrNotStarted
	}

	visibility := make(map[localLatestChannelKey]localLatestVisibility)
	visible := make([]channelruntime.Message, 0, limit+1)
	scanBefore := beforeMessageID
	scanLimit := max(limit+1, latestMessageScanBatch)
	scanBudget := max(latestMessageScanMinBudget, limit*latestMessageScanMultiplier)
	scanned := 0
	for {
		remaining := scanBudget - scanned
		if remaining <= 0 {
			return nil, false, 0, channelruntime.ErrBackpressured
		}
		items, hasMore, next, err := latestStore.ListLatestMessages(ctx, scanBefore, min(scanLimit, remaining))
		if err != nil {
			return nil, false, 0, err
		}
		scanned += len(items)
		if err := n.loadLocalLatestVisibility(ctx, storeFactory, items, visibility); err != nil {
			return nil, false, 0, err
		}
		pageFull := false
		for _, item := range items {
			state := visibility[localLatestChannelKey{id: item.ChannelID, typ: item.ChannelType}]
			if item.MessageSeq <= state.retentionThrough {
				continue
			}
			if item.MessageSeq > state.hw {
				continue
			}
			visible = append(visible, item)
			if len(visible) == limit+1 {
				pageFull = true
				break
			}
		}
		if pageFull {
			return visible[:limit], true, visible[limit-1].MessageID, nil
		}
		if !hasMore || next == 0 || next == scanBefore {
			break
		}
		if scanned >= scanBudget {
			return nil, false, 0, channelruntime.ErrBackpressured
		}
		scanBefore = next
	}
	return visible, false, 0, nil
}

func (n *Node) loadLocalLatestVisibility(ctx context.Context, storeFactory channelstore.Factory, items []channelruntime.Message, cache map[localLatestChannelKey]localLatestVisibility) error {
	unknown := make([]channelruntime.ChannelID, 0, len(items))
	seen := make(map[localLatestChannelKey]struct{}, len(items))
	for _, item := range items {
		key := localLatestChannelKey{id: item.ChannelID, typ: item.ChannelType}
		if _, ok := cache[key]; ok {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		unknown = append(unknown, channelruntime.ChannelID{ID: item.ChannelID, Type: item.ChannelType})
	}
	if len(unknown) == 0 {
		return nil
	}
	if n.channels == nil {
		return ErrNotStarted
	}
	probe, err := n.channels.RuntimeProbe(ctx, channelruntime.RuntimeSelector{ChannelIDs: unknown})
	if err != nil {
		return err
	}
	runtimeHW := make(map[localLatestChannelKey]uint64, len(probe.Channels))
	for _, channel := range probe.Channels {
		runtimeHW[localLatestChannelKey{id: channel.ChannelID.ID, typ: channel.ChannelID.Type}] = channel.HW
	}
	for _, id := range unknown {
		key := localLatestChannelKey{id: id.ID, typ: id.Type}
		route, err := n.RouteKey(id.ID)
		if err != nil {
			return err
		}
		meta, err := n.defaultSlotMetaDB.ForHashSlot(route.HashSlot).GetChannelRuntimeMeta(ctx, id.ID, int64(id.Type))
		if err != nil {
			return err
		}
		hw, loaded := runtimeHW[key]
		if !loaded {
			store, err := storeFactory.ChannelStore(channelruntime.ChannelKeyForID(id), id)
			if err != nil {
				return err
			}
			state, loadErr := store.Load(ctx)
			closeErr := store.Close()
			if loadErr != nil {
				return loadErr
			}
			if closeErr != nil {
				return closeErr
			}
			hw = state.HW
			if localLeaderCommitsOwnLEO(meta, n.NodeID()) {
				hw = state.LEO
			}
		}
		cache[key] = localLatestVisibility{hw: hw, retentionThrough: meta.RetentionThroughSeq}
	}
	return nil
}

func localLeaderCommitsOwnLEO(meta metadb.ChannelRuntimeMeta, localNodeID uint64) bool {
	return meta.Leader == localNodeID && meta.MinISR <= 1
}

// LookupChannelIdempotency reads one local Channel idempotency index entry.
func (n *Node) LookupChannelIdempotency(ctx context.Context, id channelruntime.ChannelID, fromUID string, clientMsgNo string) (channelstore.IdempotencyHit, bool, error) {
	return n.lookupChannelIdempotency(ctx, id, fromUID, clientMsgNo, "")
}

// LookupChannelWillIdempotency reads one local server-domain candidate. The
// caller must prove visibility through the current Leader's committed log.
func (n *Node) LookupChannelWillIdempotency(ctx context.Context, id channelruntime.ChannelID, fromUID, serverKey string) (channelstore.IdempotencyHit, bool, error) {
	if serverKey == "" {
		return channelstore.IdempotencyHit{}, false, channelruntime.ErrInvalidConfig
	}
	return n.lookupChannelIdempotency(ctx, id, fromUID, "", serverKey)
}

func (n *Node) lookupChannelIdempotency(ctx context.Context, id channelruntime.ChannelID, fromUID, clientMsgNo, serverKey string) (channelstore.IdempotencyHit, bool, error) {
	if err := ctxErr(ctx); err != nil {
		return channelstore.IdempotencyHit{}, false, err
	}
	if err := n.ensureForeground(); err != nil {
		return channelstore.IdempotencyHit{}, false, err
	}
	storeFactory := n.localChannelStoreFactory()
	if storeFactory == nil {
		return channelstore.IdempotencyHit{}, false, ErrNotStarted
	}
	store, err := storeFactory.ChannelStore(channelruntime.ChannelKeyForID(id), id)
	if err != nil {
		return channelstore.IdempotencyHit{}, false, err
	}
	defer func() { _ = store.Close() }()
	if serverKey != "" {
		lookup, ok := store.(channelstore.WillIdempotencyLookup)
		if !ok {
			return channelstore.IdempotencyHit{}, false, channelruntime.ErrInvalidConfig
		}
		return lookup.LookupWillIdempotency(ctx, fromUID, serverKey)
	}
	lookup, ok := store.(channelstore.IdempotencyLookup)
	if !ok {
		return channelstore.IdempotencyHit{}, false, channelruntime.ErrInvalidConfig
	}
	return lookup.LookupIdempotency(ctx, fromUID, clientMsgNo)
}

func (n *Node) localChannelStoreFactory() channelstore.Factory {
	if n == nil {
		return nil
	}
	if n.channelStoreFactory != nil {
		return n.channelStoreFactory
	}
	return n.defaultChannelStore
}

// ReadChannelLastVisible reads the newest visible message from the authoritative channel leader.
func (n *Node) ReadChannelLastVisible(ctx context.Context, id channelruntime.ChannelID, visibleAfterSeq uint64) (channelruntime.Message, bool, error) {
	if err := ctxErr(ctx); err != nil {
		return channelruntime.Message{}, false, err
	}
	if err := n.ensureForeground(); err != nil {
		return channelruntime.Message{}, false, err
	}
	if n.channels == nil {
		return channelruntime.Message{}, false, ErrNotStarted
	}
	return n.channels.ReadChannelLastVisible(ctx, id, visibleAfterSeq)
}

// ReadChannelConversationHead reads the exact conversation construction tuple
// from the authoritative Channel leader.
func (n *Node) ReadChannelConversationHead(ctx context.Context, id channelruntime.ChannelID, uid string) (channels.ConversationHead, error) {
	if err := ctxErr(ctx); err != nil {
		return channels.ConversationHead{}, err
	}
	if err := n.ensureForeground(); err != nil {
		return channels.ConversationHead{}, err
	}
	metadata, metadataErr := n.GetChannelMetadata(ctx, id.ID, int64(id.Type))
	if metadataErr == nil && metadata.Disband != 0 {
		return channels.ConversationHead{}, channelruntime.ErrChannelNotFound
	}
	if metadataErr != nil && !errors.Is(metadataErr, metadb.ErrNotFound) {
		return channels.ConversationHead{}, metadataErr
	}
	reader, ok := n.channels.(interface {
		ReadConversationHead(context.Context, channelruntime.ChannelID, string) (channels.ConversationHead, error)
	})
	if !ok {
		return channels.ConversationHead{}, ErrNotStarted
	}
	return reader.ReadConversationHead(ctx, id, uid)
}

// ReadChannelConversationHeads validates business channel lifecycle state and
// delegates one aligned batch to the Channel service, which groups remote
// reads by exact leader.
func (n *Node) ReadChannelConversationHeads(ctx context.Context, ids []channelruntime.ChannelID, uid string, badges ...channels.ConversationBadgeQuery) ([]channels.ConversationHeadResult, error) {
	return n.readChannelConversationHeads(ctx, ids, uid, false, badges...)
}

// ReadChannelPersistedConversationHeads reads current-Leader disk state for list previews only.
func (n *Node) ReadChannelPersistedConversationHeads(ctx context.Context, ids []channelruntime.ChannelID, uid string, badges ...channels.ConversationBadgeQuery) ([]channels.ConversationHeadResult, error) {
	if len(ids) > 200 {
		return nil, channelruntime.ErrInvalidConfig
	}
	return n.readChannelConversationHeads(ctx, ids, uid, true, badges...)
}

func (n *Node) readChannelConversationHeads(ctx context.Context, ids []channelruntime.ChannelID, uid string, persisted bool, badges ...channels.ConversationBadgeQuery) ([]channels.ConversationHeadResult, error) {
	if len(badges) != 0 && len(badges) != len(ids) {
		return nil, channelruntime.ErrInvalidConfig
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if err := n.ensureForeground(); err != nil {
		return nil, err
	}
	reader, ok := n.channels.(interface {
		ReadConversationHeads(context.Context, []channelruntime.ChannelID, string, ...channels.ConversationBadgeQuery) ([]channels.ConversationHeadResult, error)
	})
	if !ok {
		return nil, ErrNotStarted
	}
	if len(ids) == 0 {
		return make([]channels.ConversationHeadResult, 0), nil
	}
	timer := n.conversationReadTimer(persisted)
	metadataStart := timer.start()
	metadataFailed := false
	resolvedReader, hasResolvedReader := n.channels.(interface {
		ReadPersistedConversationHeadsResolved(context.Context, []channelruntime.ChannelID, string, []channelruntime.Meta, ...channels.ConversationBadgeQuery) ([]channels.ConversationHeadResult, error)
	})
	// Injected services may resolve a different authoritative metadata source.
	useResolved := persisted && n.defaultChannels && n.defaultSlotProxy != nil && hasResolvedReader
	lease := readpool.FromContext(ctx)
	var eligibleMetas []channelruntime.Meta
	headCtx := ctx
	if useResolved {
		eligibleMetas = clusterMetaSlicePool.MakeCap(lease, len(ids))
		var cancel context.CancelFunc
		headCtx, cancel = withBoundedTimeout(ctx, channels.PersistedConversationReadTimeout)
		defer cancel()
	}
	metadataResults := n.readConversationChannelMetadataBatch(headCtx, ids, useResolved)
	var (
		results         []channels.ConversationHeadResult
		eligibleIDs     []channelruntime.ChannelID
		eligibleBadges  []channels.ConversationBadgeQuery
		eligibleIndexes []int
	)
	ensureFiltered := func(upto int) {
		if results != nil {
			return
		}
		results = make([]channels.ConversationHeadResult, len(ids))
		eligibleIDs = make([]channelruntime.ChannelID, 0, len(ids)-1)
		eligibleIndexes = make([]int, 0, len(ids)-1)
		if len(badges) != 0 {
			eligibleBadges = make([]channels.ConversationBadgeQuery, 0, len(ids)-1)
		}
		for i := 0; i < upto; i++ {
			eligibleIDs = append(eligibleIDs, ids[i])
			eligibleIndexes = append(eligibleIndexes, i)
			if len(badges) != 0 {
				eligibleBadges = append(eligibleBadges, badges[i])
			}
		}
	}
	for index, id := range ids {
		metadata := metadataResults[index].Channel
		err := metadataResults[index].Err
		metadataFailed = metadataFailed || err != nil
		switch {
		case err == nil && metadataResults[index].Found && metadata.Disband != 0:
			ensureFiltered(index)
			results[index].Err = channelruntime.ErrChannelNotFound
		case err == nil:
			if useResolved {
				raw := metadataResults[index].Runtime
				if raw == nil {
					ensureFiltered(index)
					results[index].Err = channelruntime.ErrChannelNotFound
					metadataFailed = true
					continue
				}
				if raw.ChannelID != id.ID || raw.ChannelType != int64(id.Type) ||
					(metadataResults[index].Found && (metadata.ChannelID != id.ID || metadata.ChannelType != int64(id.Type))) {
					ensureFiltered(index)
					results[index].Err = channelruntime.ErrStaleMeta
					metadataFailed = true
					continue
				}
				eligibleMetas = append(eligibleMetas, channels.ProjectPersistedReadMeta(*raw))
			}
			if results != nil {
				eligibleIDs = append(eligibleIDs, id)
				if len(badges) != 0 {
					eligibleBadges = append(eligibleBadges, badges[index])
				}
				eligibleIndexes = append(eligibleIndexes, index)
			}
		default:
			ensureFiltered(index)
			results[index].Err = err
		}
	}
	timer.finish("metadata", metadataStart, metadataFailed)
	allEligible := results == nil
	if !allEligible && len(eligibleIDs) == 0 {
		return results, nil
	}
	queryIDs := ids
	queryBadges := badges
	if !allEligible {
		queryIDs = eligibleIDs
		queryBadges = eligibleBadges
	}
	headsStart := timer.start()
	var (
		batch []channels.ConversationHeadResult
		err   error
	)
	if useResolved {
		batch, err = resolvedReader.ReadPersistedConversationHeadsResolved(headCtx, queryIDs, uid, eligibleMetas, queryBadges...)
	} else if persisted {
		persistedReader, ok := n.channels.(interface {
			ReadPersistedConversationHeads(context.Context, []channelruntime.ChannelID, string, ...channels.ConversationBadgeQuery) ([]channels.ConversationHeadResult, error)
		})
		if !ok {
			return nil, ErrNotStarted
		}
		batch, err = persistedReader.ReadPersistedConversationHeads(headCtx, queryIDs, uid, queryBadges...)
	} else {
		batch, err = reader.ReadConversationHeads(headCtx, queryIDs, uid, queryBadges...)
	}
	headsFailed := err != nil || len(batch) != len(queryIDs)
	if timer.observer != nil {
		for i := range batch {
			headsFailed = headsFailed || batch[i].Err != nil
		}
	}
	timer.finish("heads", headsStart, headsFailed)
	if err != nil {
		return nil, err
	}
	if len(batch) != len(queryIDs) {
		return nil, channelruntime.ErrInvalidConfig
	}
	targets := clusterMsgPtrSlicePool.MakeCap(lease, len(batch))
	for i := range batch {
		if batch[i].Err == nil && batch[i].Head.Found {
			targets = append(targets, &batch[i].Head.Message)
		}
	}
	overlayStart := timer.start()
	err = n.overlayMessageContent(ctx, targets)
	if len(targets) != 0 && n.defaultSlotProxy != nil {
		timer.finish("edit_overlay", overlayStart, err != nil)
	}
	if err != nil {
		return nil, err
	}
	if allEligible {
		return batch, nil
	}
	for index, result := range batch {
		results[eligibleIndexes[index]] = result
	}
	return results, nil
}

const (
	maxPersistedThreadSummaries       = 200
	threadChannelType           uint8 = 13
)

// ThreadSummaryHeadResult reports non-activating persisted disk summary state for
// one candidate derived thread channel. Exists is false when no thread channel exists
// or when it contains zero ordinary replies.
type ThreadSummaryHeadResult struct {
	// Exists reports whether persisted thread metadata and ordinary replies exist.
	Exists bool
	// ReplyCount is the non-system persistent reply count above retention.
	ReplyCount uint64
	// LastReplySeq is the thread sequence of the latest ordinary reply.
	LastReplySeq uint64
	// Head stores the persisted conversation head and optional hydrated message.
	Head channels.ConversationHead
	// Err preserves any per-thread storage or routing error.
	Err error
}

// ReadChannelPersistedThreadSummaries reads disk-only reply counts and optional
// latest reply heads for up to maxPersistedThreadSummaries derived thread channels
// without activating cold runtimes or failing on absent thread channels.
func (n *Node) ReadChannelPersistedThreadSummaries(ctx context.Context, ids []channelruntime.ChannelID, uid string, includeLastReply bool) ([]ThreadSummaryHeadResult, error) {
	if len(ids) > maxPersistedThreadSummaries || uid == "" {
		return nil, channelruntime.ErrInvalidConfig
	}
	for _, id := range ids {
		if id.ID == "" || id.Type != threadChannelType {
			return nil, channelruntime.ErrInvalidConfig
		}
	}
	results := make([]ThreadSummaryHeadResult, len(ids))
	if len(ids) == 0 {
		return results, nil
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if err := n.ensureForeground(); err != nil {
		return nil, err
	}
	persistedReader, hasPersistedReader := n.channels.(interface {
		ReadPersistedConversationHeads(context.Context, []channelruntime.ChannelID, string, ...channels.ConversationBadgeQuery) ([]channels.ConversationHeadResult, error)
	})
	resolvedReader, hasResolvedReader := n.channels.(interface {
		ReadPersistedConversationHeadsResolved(context.Context, []channelruntime.ChannelID, string, []channelruntime.Meta, ...channels.ConversationBadgeQuery) ([]channels.ConversationHeadResult, error)
	})
	useResolved := n.defaultChannels && n.defaultSlotProxy != nil && hasResolvedReader
	if !useResolved && !hasPersistedReader {
		return nil, ErrNotStarted
	}

	headCtx, cancel := withBoundedTimeout(ctx, channels.PersistedConversationReadTimeout)
	defer cancel()

	eligibleIDs := ids
	eligibleIndexes := make([]int, 0, len(ids))
	var eligibleMetas []channelruntime.Meta
	if useResolved {
		eligibleIDs = make([]channelruntime.ChannelID, 0, len(ids))
		eligibleMetas = make([]channelruntime.Meta, 0, len(ids))
		metadataResults := n.readConversationChannelMetadataBatch(headCtx, ids, true)
		for index, id := range ids {
			err := metadataResults[index].Err
			if err != nil {
				results[index].Err = err
				continue
			}
			raw := metadataResults[index].Runtime
			if raw == nil {
				// Absent thread channel means zero replies; short-circuit without Channel RPC.
				continue
			}
			if raw.ChannelID != id.ID || raw.ChannelType != int64(id.Type) {
				results[index].Err = channelruntime.ErrStaleMeta
				continue
			}
			if raw.Status == uint8(channelruntime.StatusDeleting) || raw.Status == uint8(channelruntime.StatusDeleted) {
				continue
			}
			eligibleIDs = append(eligibleIDs, id)
			eligibleMetas = append(eligibleMetas, channels.ProjectPersistedReadMeta(*raw))
			eligibleIndexes = append(eligibleIndexes, index)
		}
	} else {
		for index := range ids {
			eligibleIndexes = append(eligibleIndexes, index)
		}
	}
	if len(eligibleIDs) == 0 {
		return results, nil
	}

	var (
		batch []channels.ConversationHeadResult
		err   error
	)
	if useResolved {
		batch, err = resolvedReader.ReadPersistedConversationHeadsResolved(headCtx, eligibleIDs, uid, eligibleMetas)
	} else {
		batch, err = persistedReader.ReadPersistedConversationHeads(headCtx, eligibleIDs, uid)
	}
	if err != nil {
		return nil, err
	}
	if len(batch) != len(eligibleIDs) {
		return nil, channelruntime.ErrInvalidConfig
	}

	overlayTargets := make([]*channelruntime.Message, 0, len(batch))
	for i, item := range batch {
		origIdx := eligibleIndexes[i]
		if item.Err != nil {
			if errors.Is(item.Err, channelruntime.ErrChannelNotFound) {
				continue
			}
			results[origIdx].Err = item.Err
			continue
		}
		head := item.Head
		var replyCount uint64
		if head.ReadThroughSeq > head.RetentionThroughSeq {
			span := head.ReadThroughSeq - head.RetentionThroughSeq
			if span > head.NonBusinessUnread {
				replyCount = span - head.NonBusinessUnread
			}
		}
		if replyCount == 0 {
			continue
		}
		var lastReplySeq uint64
		if head.Found {
			lastReplySeq = head.Message.MessageSeq
		}
		if !includeLastReply {
			head.Message = channelruntime.Message{}
			head.Found = false
		}
		results[origIdx] = ThreadSummaryHeadResult{
			Exists:       true,
			ReplyCount:   replyCount,
			LastReplySeq: lastReplySeq,
			Head:         head,
		}
		if includeLastReply && results[origIdx].Head.Found {
			overlayTargets = append(overlayTargets, &results[origIdx].Head.Message)
		}
	}
	if includeLastReply && len(overlayTargets) > 0 {
		if err := n.overlayMessageContent(ctx, overlayTargets); err != nil {
			return nil, err
		}
	}
	return results, nil
}

func (n *Node) readConversationChannelMetadataBatch(ctx context.Context, ids []channelruntime.ChannelID, includeRuntime bool) []slotproxy.PermissionMetadataReadResult {
	if n != nil && n.defaultSlotProxy != nil {
		reads := clusterPermReadSlicePool.MakeLen(readpool.FromContext(ctx), len(ids))
		kind := slotproxy.PermissionMetadataReadChannel
		if includeRuntime {
			kind = slotproxy.PermissionMetadataReadConversation
		}
		for i, id := range ids {
			reads[i] = slotproxy.PermissionMetadataRead{
				Kind: kind, ChannelID: id.ID, ChannelType: int64(id.Type),
			}
		}
		return n.readPermissionMetadataBatchWithRetryReadOnly(ctx, reads)
	}
	results := make([]slotproxy.PermissionMetadataReadResult, len(ids))
	for i, id := range ids {
		metadata, err := n.GetChannelMetadata(ctx, id.ID, int64(id.Type))
		if errors.Is(err, metadb.ErrNotFound) {
			continue
		}
		results[i].Channel = metadata
		results[i].Found = err == nil
		results[i].Err = err
	}
	return results
}

func minAvailableSeq(retentionThroughSeq uint64) uint64 {
	if retentionThroughSeq == ^uint64(0) {
		return retentionThroughSeq
	}
	return retentionThroughSeq + 1
}

func maxReadCommittedMinSeq(left, right uint64) uint64 {
	if left > right {
		return left
	}
	return right
}
