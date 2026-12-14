package presence

import "errors"

// ErrNotLeader reports that a RouteTarget no longer matches local authority state.
var ErrNotLeader = errors.New("internal/runtime/presence: not leader")

// ErrStaleRoute reports an owner route older than the stored owner-sequence fence.
var ErrStaleRoute = errors.New("internal/runtime/presence: stale route")

// ErrRouteNotReady reports incomplete authority reconstruction or a pending route conflict.
var ErrRouteNotReady = errors.New("internal/runtime/presence: route not ready")

// RouteTarget fences an authority operation to one observed hash-slot route.
type RouteTarget struct {
	// HashSlot is the physical user hash slot owned by this authority.
	HashSlot uint16
	// SlotID is the logical Slot Raft Group currently hosting the hash-slot authority.
	SlotID uint32
	// LeaderNodeID is the node that the caller observed as the slot leader.
	LeaderNodeID uint64
	// LeaderTerm is the Slot Raft term observed for LeaderNodeID.
	LeaderTerm uint64
	// ConfigEpoch is the control-plane Slot config epoch.
	ConfigEpoch uint64
	// RouteRevision is the caller-observed routing-table revision.
	RouteRevision uint64
	// AuthorityEpoch is a local observation sequence kept for diagnostics only.
	AuthorityEpoch uint64
}

// EndpointLookupGroup binds one ordered UID collection to an exact authority target.
type EndpointLookupGroup struct {
	// Target is the complete authority fence observed for every UID in this group.
	Target RouteTarget
	// UIDs preserves the caller's lookup order within this authority target.
	UIDs []string
}

// EndpointLookupByteGroup binds one ordered read-only byte-slice UID collection
// to an exact authority target. Callers keep the backing byte slices valid for
// the duration of the synchronous call; implementations must not retain them
// after return.
type EndpointLookupByteGroup struct {
	// Target is the complete authority fence observed for every UID in this group.
	Target RouteTarget
	// UIDs preserves the caller's lookup order within this authority target.
	UIDs [][]byte
}

// EndpointLookupResult preserves one group-aligned authority lookup outcome.
type EndpointLookupResult struct {
	// Routes contains an immutable call-owned snapshot in group UID order and deterministic
	// route order per UID. Sibling groups may share one backing allocation, but every result
	// is capacity-limited so appending cannot overwrite another group's routes.
	Routes []Route
	// Err records the group-scoped fence failure without rejecting sibling groups.
	Err error
}

// Route identifies a virtual client connection known by the UID authority.
type Route struct {
	// UID is the authenticated user ID for this route.
	UID string
	// OwnerNodeID is the gateway node that owns the real client session.
	OwnerNodeID uint64
	// OwnerBootID identifies the owner node process generation.
	OwnerBootID uint64
	// OwnerSeq is the owner-local monotonic sequence for route fencing.
	OwnerSeq uint64
	// SessionID is the owner-local gateway session identifier.
	SessionID uint64
	// DeviceID is the authenticated client device identifier.
	DeviceID string
	// DeviceFlag is the WuKong protocol device category.
	DeviceFlag uint8
	// DeviceLevel is the WuKong protocol device conflict level.
	DeviceLevel uint8
	// Listener records the gateway listener that accepted the session.
	Listener string
	// ConnectedUnix records when the owner accepted the route.
	ConnectedUnix int64
	// LastSeenUnix records the latest authority-observed owner activity for TTL expiry.
	LastSeenUnix int64
}

const (
	// ActionKindClose silently closes a replaced session without sending DISCONNECT.
	ActionKindClose = "close"
	// ActionKindKickThenClose sends a protocol DISCONNECT notice before closing the session.
	ActionKindKickThenClose = "kick_then_close"
)

// RouteAction asks an owner node to resolve an authority-side route conflict.
type RouteAction struct {
	// UID is the user whose existing route should be acted on.
	UID string
	// OwnerNodeID is the node that owns the conflicting route.
	OwnerNodeID uint64
	// OwnerBootID identifies the owner node process generation.
	OwnerBootID uint64
	// SessionID is the owner-local session to close or kick.
	SessionID uint64
	// Kind names the owner action to apply.
	Kind string
	// Reason explains why the authority requested the action.
	Reason string
	// ReasonCode optionally overrides the protocol DISCONNECT reason code for
	// kick_then_close actions. Zero selects the protocol default (ReasonConnectKick).
	ReasonCode uint8
	// DelayMS optionally delays the owner action.
	DelayMS int64
}

// RouteIdentity identifies one route independently from mutable route metadata.
type RouteIdentity struct {
	// UID is the authenticated user ID for this route.
	UID string
	// OwnerNodeID is the gateway node that owns the real client session.
	OwnerNodeID uint64
	// OwnerBootID identifies the owner node process generation.
	OwnerBootID uint64
	// SessionID is the owner-local gateway session identifier.
	SessionID uint64
}

// PendingRouteToken names a conflict candidate waiting for action completion.
type PendingRouteToken string

// RegisterResult describes immediate or pending authority registration work.
type RegisterResult struct {
	// Receipt is present only after a strict generation's final activation commit.
	Receipt *ActivationReceipt
	// PendingClaim binds a staged conflict to the actual authority that accepted
	// it. Clients must not reconstruct it from a later route resolution.
	PendingClaim *GenerationClaim
	// PendingToken is set when a conflicting route must be committed later.
	PendingToken PendingRouteToken
	// Actions are owner-side operations required before committing a pending route.
	Actions []RouteAction
}

// Snapshot summarizes local authority route state for bench diagnostics.
type Snapshot struct {
	// Active counts active authority routes on this node.
	Active int
	// ByHashSlot groups active authority routes by hash slot.
	ByHashSlot map[uint16]int
	// TouchRoutesTotal counts touch route entries accepted by the target fence.
	TouchRoutesTotal uint64
	// ExpiredRoutesTotal counts routes expired by TTL cleanup.
	ExpiredRoutesTotal uint64
	// ExpiryIndexRoutes counts active routes currently scheduled for TTL expiry.
	ExpiryIndexRoutes int
	// ExpiryIndexBuckets counts non-empty activity-second expiry buckets.
	ExpiryIndexBuckets int
}

// ExpireResult describes one indexed TTL expiry pass.
type ExpireResult struct {
	// Expired counts active routes removed by this pass.
	Expired int
	// DueBuckets counts activity-second buckets whose deadlines were before now.
	DueBuckets int
	// Examined counts route identities in due buckets inspected by this pass.
	Examined int
	// IndexRoutes counts indexed active routes remaining after this pass.
	IndexRoutes int
	// IndexBuckets counts non-empty expiry buckets remaining after this pass.
	IndexBuckets int
}

// DirectoryOptions configures the authority route directory.
type DirectoryOptions struct {
	// RequireRecovery keeps UID lookups unavailable until current owners have been queried.
	RequireRecovery bool
	// LocalNodeID optionally fences authority targets to this local node.
	LocalNodeID uint64
	// ShardCount controls the number of hash-slot shards; values <= 0 use the default.
	ShardCount int
}
