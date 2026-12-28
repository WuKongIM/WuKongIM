package user

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/protocolmeta"
	"github.com/WuKongIM/WuKongIM/internal/contracts/sendbanaudit"
	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

// DefaultSystemUID is the built-in system account UID reserved by the user usecase.
const DefaultSystemUID = "____system"

// MaxKickReasonBytes bounds optional DISCONNECT kick reason strings across HTTP and node RPC boundaries.
const MaxKickReasonBytes = 512

// MaxDeviceIDBytes bounds optional per-device identifier strings across HTTP and storage boundaries.
const MaxDeviceIDBytes = 128

const (
	updateTokenCloseDelay  = 10 * time.Second
	updateTokenKickReason  = "账号在其他设备上登录"
	deviceQuitCloseDelay   = 2 * time.Second
	userKickActionTimeout  = 5 * time.Second
	deviceQuitMissingToken = ""
	systemUIDChannelID     = "__wk_internal_system_uids__"
	systemUIDChannelType   = int64(protocolmeta.ChannelTypeSystemUIDRegistry)
	systemUIDPageLimit     = 1000
)

var (
	// ErrUserStoreRequired reports that the user metadata store is missing.
	ErrUserStoreRequired = errors.New("internal/usecase/user: user store required")
	// ErrDeviceStoreRequired reports that the device metadata store is missing.
	ErrDeviceStoreRequired = errors.New("internal/usecase/user: device store required")
	// ErrInvalidToken reports that CONNECT credentials do not match durable device metadata.
	ErrInvalidToken = errors.New("internal/usecase/user: invalid token")
	// ErrKickReasonTooLong reports that an optional kick reason exceeds MaxKickReasonBytes.
	ErrKickReasonTooLong = errors.New("internal/usecase/user: kick reason exceeds maximum length")
	// ErrDeviceIDTooLong reports that an optional device_id exceeds MaxDeviceIDBytes.
	ErrDeviceIDTooLong = errors.New("internal/usecase/user: device_id exceeds maximum length")
	// ErrDeviceCredentialStoreRequired reports that the per-device credential store is missing.
	ErrDeviceCredentialStoreRequired = errors.New("internal/usecase/user: device credential store required")
	// ErrConflictingQuitTargets reports that both device_id and session_id were supplied to DeviceQuit.
	ErrConflictingQuitTargets = errors.New("internal/usecase/user: device_id and session_id cannot both be set")
)

// UserStore persists UID metadata.
type UserStore interface {
	GetUser(ctx context.Context, uid string) (metadb.User, error)
	CreateUser(ctx context.Context, user metadb.User) error
}

// DeviceStore persists per-device token metadata.
type DeviceStore interface {
	UpsertDevice(ctx context.Context, device metadb.Device) error
}

// UserDeviceBatchStore optionally persists legacy user-create and device-upsert batches concurrently.
type UserDeviceBatchStore interface {
	EnsureUsersAndUpsertDevices(ctx context.Context, devices []metadb.Device) (int, error)
}

// DeviceReader loads per-device token metadata for CONNECT verification and device lifecycle operations.
type DeviceReader interface {
	GetDevice(ctx context.Context, uid string, deviceFlag int64) (metadb.Device, error)
}

// DeviceCredentialStore persists per-(UID, DeviceFlag, DeviceID) token metadata.
type DeviceCredentialStore interface {
	UpsertDeviceCredential(ctx context.Context, cred metadb.DeviceCredential) error
	ClearDeviceCredentials(ctx context.Context, uid string, deviceFlag int64) error
}

// DeviceCredentialResolver resolves CONNECT credentials for (UID, DeviceFlag, DeviceID).
type DeviceCredentialResolver interface {
	ResolveDevice(ctx context.Context, uid string, deviceFlag int64, deviceID string) (metadb.Device, error)
}

// PresenceDirectory exposes authoritative online route lookups.
type PresenceDirectory interface {
	EndpointsByUIDs(ctx context.Context, uids []string) (map[string][]presence.Route, error)
}

// RouteActionDispatcher applies kick/close actions on the owner node for each target route.
type RouteActionDispatcher interface {
	// ApplyRouteAction executes one owner-side kick or close action locally or over node RPC.
	ApplyRouteAction(ctx context.Context, action presence.RouteAction) error
}

// SystemUIDStore persists the reserved system account UID list.
type SystemUIDStore interface {
	AddChannelSubscribers(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion ...uint64) error
	RemoveChannelSubscribers(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion ...uint64) error
	ListChannelSubscribers(ctx context.Context, channelID string, channelType int64, afterUID string, limit int) ([]string, string, bool, error)
}

// RestoreSystemUIDStore exposes a maintenance-only local read used to rebuild
// the system-account cache before ordinary foreground admission resumes.
type RestoreSystemUIDStore interface {
	ListChannelSubscribersForRestore(ctx context.Context, channelID string, channelType int64, afterUID string, limit int) ([]string, string, bool, error)
}

// Options configures the user usecase dependencies.
type Options struct {
	// SendBanAudit receives attempted policy mutations with apply-time facts.
	SendBanAudit sendbanaudit.Observer
	// Users stores durable UID metadata.
	Users UserStore
	// Devices stores durable per-device token metadata.
	Devices DeviceStore
	// DeviceReader loads stored device metadata for CONNECT verification and device-quit requests.
	DeviceReader DeviceReader
	// DeviceCredentials stores per-(UID, DeviceFlag, DeviceID) token metadata.
	DeviceCredentials DeviceCredentialStore
	// DeviceCredentialResolver resolves CONNECT credentials by (UID, DeviceFlag, DeviceID).
	DeviceCredentialResolver DeviceCredentialResolver
	// Online indexes owner-local gateway sessions.
	Online *online.Registry
	// Presence reads authoritative online routes for status queries and cross-node kicks.
	Presence PresenceDirectory
	// OwnerActions dispatches kick actions to the node owning each matching route.
	OwnerActions RouteActionDispatcher
	// SystemUIDs stores reserved system account UIDs.
	SystemUIDs SystemUIDStore
	// SystemUID identifies the configured primary system account; empty uses DefaultSystemUID.
	SystemUID string
	// Now returns the current clock used to stamp per-device credential updates.
	Now func() time.Time
	// AfterFunc schedules delayed local session closes.
	AfterFunc func(time.Duration, func())
	// Logger records user-usecase failures that are otherwise best-effort.
	Logger wklog.Logger
}

// App coordinates legacy-compatible user operations.
type App struct {
	// sendBanAudit records policy attempts without credentials or message data.
	sendBanAudit             sendbanaudit.Observer
	users                    UserStore
	devices                  DeviceStore
	deviceReader             DeviceReader
	deviceCredentials        DeviceCredentialStore
	deviceCredentialResolver DeviceCredentialResolver
	online                   *online.Registry
	presence                 PresenceDirectory
	ownerActions             RouteActionDispatcher
	systemUIDs               SystemUIDStore
	systemUID                string
	now                      func() time.Time
	afterFunc                func(time.Duration, func())
	logger                   wklog.Logger

	systemUIDCacheMu sync.RWMutex
	systemUIDCache   map[string]struct{}
}

// UpdateTokenCommand updates one UID/device token.
type UpdateTokenCommand struct {
	// UID identifies the user.
	UID string
	// Token is the new device token.
	Token string
	// DeviceFlag is the WuKong protocol device category.
	DeviceFlag protocolmeta.DeviceFlag
	// DeviceLevel is the WuKong protocol device conflict level.
	DeviceLevel protocolmeta.DeviceLevel
	// DeviceID optionally scopes the token to one specific device under (UID, DeviceFlag).
	DeviceID string
}

// DeviceQuitCommand requests that a user's device token be cleared and sessions kicked.
type DeviceQuitCommand struct {
	// UID identifies the user.
	UID string
	// DeviceFlag selects one device flag, or -1 for APP/WEB/PC.
	DeviceFlag int
	// DeviceID optionally targets one specific device under (UID, DeviceFlag) for token revocation and kick.
	DeviceID string
	// SessionID optionally targets one exact live session for kick without revoking durable tokens.
	SessionID uint64
	// Reason optionally specifies the DISCONNECT reason string sent to kicked sessions.
	Reason string
	// ReasonCode optionally overrides the protocol DISCONNECT reason code (0 selects ReasonConnectKick).
	ReasonCode uint8
}

// OnlineStatus describes one device-level online entry returned by the legacy API.
type OnlineStatus struct {
	UID        string `json:"uid"`
	DeviceFlag uint8  `json:"device_flag"`
	Online     int    `json:"online"`
	DeviceID   string `json:"device_id,omitempty"`
	SessionID  uint64 `json:"session_id,omitempty"`
}

// New creates a user usecase.
func New(opts Options) *App {
	if opts.AfterFunc == nil {
		opts.AfterFunc = func(d time.Duration, fn func()) { time.AfterFunc(d, fn) }
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.DeviceReader == nil {
		if reader, ok := opts.Devices.(DeviceReader); ok {
			opts.DeviceReader = reader
		}
	}
	if opts.DeviceCredentials == nil {
		if store, ok := opts.Devices.(DeviceCredentialStore); ok {
			opts.DeviceCredentials = store
		}
	}
	if opts.DeviceCredentialResolver == nil {
		if resolver, ok := opts.DeviceReader.(DeviceCredentialResolver); ok {
			opts.DeviceCredentialResolver = resolver
		} else if resolver, ok := opts.Devices.(DeviceCredentialResolver); ok {
			opts.DeviceCredentialResolver = resolver
		}
	}
	if opts.SystemUID == "" {
		opts.SystemUID = DefaultSystemUID
	}
	if opts.Logger == nil {
		opts.Logger = wklog.NewNop()
	}
	return &App{
		sendBanAudit:             opts.SendBanAudit,
		users:                    opts.Users,
		devices:                  opts.Devices,
		deviceReader:             opts.DeviceReader,
		deviceCredentials:        opts.DeviceCredentials,
		deviceCredentialResolver: opts.DeviceCredentialResolver,
		online:                   opts.Online,
		presence:                 opts.Presence,
		ownerActions:             opts.OwnerActions,
		systemUIDs:               opts.SystemUIDs,
		systemUID:                opts.SystemUID,
		now:                      opts.Now,
		afterFunc:                opts.AfterFunc,
		logger:                   opts.Logger,
		systemUIDCache:           make(map[string]struct{}),
	}
}

func (c UpdateTokenCommand) validate() error {
	switch {
	case c.UID == "":
		return errors.New("uid不能为空！")
	case c.Token == "":
		return errors.New("token不能为空！")
	case strings.Contains(c.UID, "@"), strings.Contains(c.UID, "#"), strings.Contains(c.UID, "&"):
		return errors.New("uid不能包含特殊字符！")
	case c.DeviceID != "" && strings.TrimSpace(c.DeviceID) == "":
		return errors.New("device_id不能为空白！")
	case len(strings.TrimSpace(c.DeviceID)) > MaxDeviceIDBytes:
		return ErrDeviceIDTooLong
	default:
		return nil
	}
}
