package presence

import (
	"errors"

	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	authority "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
)

// ErrLocalRegistryUnavailable reports a missing local registry dependency.
var ErrLocalRegistryUnavailable = errors.New("internal/usecase/presence: local registry unavailable")

// ErrAuthorityUnavailable reports a missing authority client dependency.
var ErrAuthorityUnavailable = errors.New("internal/usecase/presence: authority client unavailable")

// ErrOwnerActionUnavailable reports a missing owner action client dependency.
var ErrOwnerActionUnavailable = errors.New("internal/usecase/presence: owner action client unavailable")

// ErrSessionNotActive reports that the local session disappeared before activation completed.
var ErrSessionNotActive = errors.New("internal/usecase/presence: session not active")

// RouteState records the owner-local lifecycle stage for a route.
type RouteState = online.RouteState

const (
	// RouteStatePending marks a session that is locally accepted but not authority-active.
	RouteStatePending = online.RouteStatePending
	// RouteStateActive marks a session that has completed authority registration.
	RouteStateActive = online.RouteStateActive
	// RouteStateClosing marks a session removed from the local route index.
	RouteStateClosing = online.RouteStateClosing
)

// ActivateCommand registers one authenticated gateway session with the presence authority.
type ActivateCommand struct {
	// UID is the authenticated user ID for this connection.
	UID string
	// DeviceID is the authenticated client device identifier.
	DeviceID string
	// DeviceFlag is the protocol device category for the session.
	DeviceFlag uint8
	// DeviceLevel is the protocol device conflict level for the session.
	DeviceLevel uint8
	// Listener records the gateway listener that accepted the session.
	Listener string
	// ConnectedUnix records when the gateway session was accepted locally.
	ConnectedUnix int64
	// SessionID is the owner-local gateway session identifier.
	SessionID uint64
	// Session lets local conflict actions close the concrete gateway session without importing gateway types.
	Session SessionHandle
}

const (
	// CloseReasonKicked marks a session closed after sending a server-initiated DISCONNECT frame.
	CloseReasonKicked = "kicked"
	// CloseReasonReplaced marks a session silently closed by a same-device replacement connection.
	CloseReasonReplaced = "replaced"
)

// DeactivateCommand removes one owner-local session route.
type DeactivateCommand struct {
	// UID is the authenticated user ID for this connection.
	UID string
	// SessionID is the owner-local gateway session identifier.
	SessionID uint64
	// CloseReason is the bounded low-cardinality disconnect reason observed by the gateway.
	CloseReason string
	// ReasonCode carries the protocol DISCONNECT reason code when the session was kicked.
	ReasonCode uint8
	// Reason carries optional human-readable kick or conflict details when present.
	Reason string
}

// TouchCommand records owner-observed activity for one local gateway session.
type TouchCommand struct {
	// SessionID is the owner-local gateway session identifier.
	SessionID uint64
	// ActivityUnix records the latest owner-observed client activity time.
	ActivityUnix int64
}

// SessionHandle closes a concrete gateway session through an entry-agnostic boundary.
type SessionHandle = online.SessionHandle

// SessionKicker sends a protocol DISCONNECT notice before closing a concrete gateway session.
type SessionKicker = online.SessionKicker

// OwnerRoute is the usecase DTO stored through the local owner route registry port.
type OwnerRoute = online.OwnerRoute

// LocalSession stores the local gateway session separately from the route projection.
type LocalSession = online.LocalSession

// RouteTarget fences an authority operation to one observed hash-slot route.
type RouteTarget = authority.RouteTarget

// RouteTargetResult preserves the aligned route-resolution outcome for one input UID.
type RouteTargetResult struct {
	// Target is populated with the complete authority fence when Err is nil.
	Target RouteTarget
	// Err records the routing failure for the corresponding input UID.
	Err error
}

// EndpointLookupGroup binds a bounded UID set to one exact authority target.
type EndpointLookupGroup = authority.EndpointLookupGroup

// EndpointLookupByteGroup binds a bounded read-only byte-slice UID set to one
// exact authority target for zero-copy proven lookups.
type EndpointLookupByteGroup = authority.EndpointLookupByteGroup

// EndpointLookupResult preserves the aligned outcome for one endpoint lookup group.
type EndpointLookupResult = authority.EndpointLookupResult

// Route identifies a virtual client connection known by the UID authority.
type Route = authority.Route

// RouteIdentity identifies one route independently from mutable route metadata.
type RouteIdentity = authority.RouteIdentity

const (
	// ActionKindClose silently closes a replaced session without sending DISCONNECT.
	ActionKindClose = authority.ActionKindClose
	// ActionKindKickThenClose sends a protocol DISCONNECT notice before closing the session.
	ActionKindKickThenClose = authority.ActionKindKickThenClose
)

// RouteAction asks an owner node to resolve an authority-side route conflict.
type RouteAction = authority.RouteAction

// PendingRouteToken names a conflict candidate waiting for action completion.
type PendingRouteToken = authority.PendingRouteToken

// RegisterResult describes immediate or pending authority registration work.
type RegisterResult = authority.RegisterResult
