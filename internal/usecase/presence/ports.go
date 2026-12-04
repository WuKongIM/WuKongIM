package presence

import "context"

// LocalRegistry stores owner-local route projections and local session records.
type LocalRegistry interface {
	RegisterPending(LocalSession) error
	MarkActive(sessionID uint64) error
	MarkClosingAndUnregister(sessionID uint64) (OwnerRoute, bool)
	MarkTouched(sessionID uint64, activityUnix int64) (OwnerRoute, bool)
	LocalSession(sessionID uint64) (LocalSession, bool)
	LocalSessionsByUID(uid string) []LocalSession
}

// AuthorityClient routes presence operations to the current UID authority.
type AuthorityClient interface {
	RegisterRoute(context.Context, Route) (RegisterResult, error)
	CommitRoute(context.Context, PendingRouteToken) error
	AbortRoute(context.Context, PendingRouteToken) error
	EnqueueUnregister(context.Context, RouteIdentity, uint64)
	EndpointsByUID(context.Context, string) ([]Route, error)
}

// OwnerActionClient applies conflict actions on the node that owns a real session.
type OwnerActionClient interface {
	ApplyRouteAction(context.Context, RouteAction) error
}

// OnlineStatusEvent describes one session-level owner-local online or offline transition.
type OnlineStatusEvent struct {
	// UID is the authenticated user ID whose local session status changed.
	UID string
	// DeviceFlag is the protocol device category for the transitioning session.
	DeviceFlag uint8
	// DeviceID is the authenticated client device identifier for the session.
	DeviceID string
	// SessionID is the owner-local gateway session identifier.
	SessionID uint64
	// OwnerNodeID is the cluster node ID that owned the session.
	OwnerNodeID uint64
	// Online reports whether the session transitioned online (true) or offline (false).
	Online bool
	// DeviceOnlineCount is the remaining active local session count for (UID, DeviceFlag) after the transition.
	DeviceOnlineCount int
	// TotalOnlineCount is the remaining active local session count for UID on this node after the transition.
	TotalOnlineCount int
	// CloseReason is the bounded low-cardinality disconnect category on offline transitions; empty when Online is true.
	CloseReason string
	// ReasonCode carries the protocol DISCONNECT reason code when CloseReason is kicked; zero otherwise.
	ReasonCode uint8
	// Reason carries optional kick or conflict detail text when present.
	Reason string
	// TimestampUnixMS is the owner-local Unix timestamp in milliseconds when the transition was observed.
	TimestampUnixMS int64
	// Value carries the legacy webhook status value: uid-deviceFlag-online-sessionID-deviceOnlineCount-totalOnlineCount.
	Value string
}

// OnlineStatusObserver receives best-effort owner-local online status changes.
type OnlineStatusObserver interface {
	ObserveOnlineStatus(context.Context, OnlineStatusEvent) error
}
