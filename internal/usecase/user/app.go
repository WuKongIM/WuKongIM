package user

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/protocolmeta"
	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

const batchTokenFallbackConcurrency = 32

// UpdateToken creates missing user metadata and upserts the selected device token.
func (a *App) UpdateToken(ctx context.Context, cmd UpdateTokenCommand) error {
	if err := cmd.validate(); err != nil {
		return err
	}
	if a != nil && a.systemUID != "" && cmd.UID == a.systemUID {
		return errors.New("系统账号不允许更新token！")
	}
	if a == nil || a.users == nil {
		return ErrUserStoreRequired
	}
	deviceID := strings.TrimSpace(cmd.DeviceID)
	if deviceID != "" {
		if a.deviceCredentials == nil {
			return ErrDeviceCredentialStoreRequired
		}
		if _, err := a.users.GetUser(ctx, cmd.UID); errors.Is(err, metadb.ErrNotFound) {
			if createErr := a.users.CreateUser(ctx, metadb.User{UID: cmd.UID}); createErr != nil && !errors.Is(createErr, metadb.ErrAlreadyExists) {
				return createErr
			}
		} else if err != nil {
			return err
		}
		if err := a.deviceCredentials.UpsertDeviceCredential(ctx, metadb.DeviceCredential{
			UID:         cmd.UID,
			DeviceFlag:  int64(cmd.DeviceFlag),
			DeviceID:    deviceID,
			Token:       cmd.Token,
			DeviceLevel: int64(cmd.DeviceLevel),
			UpdatedAt:   a.nowMS(),
		}); err != nil {
			return err
		}
		if cmd.DeviceLevel == protocolmeta.DeviceLevelMaster {
			a.kickMatchingSessions(ctx, cmd.UID, kickFilter{
				flags:           map[uint8]struct{}{uint8(cmd.DeviceFlag): {}},
				excludeDeviceID: deviceID,
			}, updateTokenCloseDelay, 0, updateTokenKickReason)
		}
		return nil
	}
	if a.devices == nil {
		return ErrDeviceStoreRequired
	}
	if _, err := a.users.GetUser(ctx, cmd.UID); errors.Is(err, metadb.ErrNotFound) {
		if createErr := a.users.CreateUser(ctx, metadb.User{UID: cmd.UID}); createErr != nil && !errors.Is(createErr, metadb.ErrAlreadyExists) {
			return createErr
		}
	} else if err != nil {
		return err
	}
	if err := a.devices.UpsertDevice(ctx, metadb.Device{
		UID:         cmd.UID,
		DeviceFlag:  int64(cmd.DeviceFlag),
		Token:       cmd.Token,
		DeviceLevel: int64(cmd.DeviceLevel),
	}); err != nil {
		return err
	}
	if cmd.DeviceLevel == protocolmeta.DeviceLevelMaster {
		a.kickDevice(ctx, cmd.UID, cmd.DeviceFlag, updateTokenCloseDelay, 0, updateTokenKickReason)
	}
	return nil
}

// UpdateTokensBatch validates every command upfront and persists a batch of
// user/device token updates concurrently, returning the exact count of durably
// persisted device updates even on partial failure.
func (a *App) UpdateTokensBatch(ctx context.Context, cmds []UpdateTokenCommand) (int, error) {
	if len(cmds) == 0 {
		return 0, nil
	}
	if a == nil || a.users == nil {
		return 0, ErrUserStoreRequired
	}
	hasLegacy := false
	hasPerDevice := false
	for _, cmd := range cmds {
		if err := cmd.validate(); err != nil {
			return 0, err
		}
		if a.systemUID != "" && cmd.UID == a.systemUID {
			return 0, errors.New("系统账号不允许更新token！")
		}
		if strings.TrimSpace(cmd.DeviceID) != "" {
			hasPerDevice = true
		} else {
			hasLegacy = true
		}
	}
	if hasLegacy && a.devices == nil {
		return 0, ErrDeviceStoreRequired
	}
	if hasPerDevice && a.deviceCredentials == nil {
		return 0, ErrDeviceCredentialStoreRequired
	}
	if !hasPerDevice {
		batchStore, ok := a.users.(UserDeviceBatchStore)
		if !ok {
			batchStore, ok = a.devices.(UserDeviceBatchStore)
		}
		if ok {
			devices := make([]metadb.Device, len(cmds))
			for i, cmd := range cmds {
				devices[i] = metadb.Device{
					UID:         cmd.UID,
					DeviceFlag:  int64(cmd.DeviceFlag),
					Token:       cmd.Token,
					DeviceLevel: int64(cmd.DeviceLevel),
				}
			}
			accepted, err := batchStore.EnsureUsersAndUpsertDevices(ctx, devices)
			if err != nil {
				return accepted, err
			}
			for _, cmd := range cmds {
				if cmd.DeviceLevel == protocolmeta.DeviceLevelMaster {
					a.kickDevice(ctx, cmd.UID, cmd.DeviceFlag, updateTokenCloseDelay, 0, updateTokenKickReason)
				}
			}
			return accepted, nil
		}
	}
	if len(cmds) == 1 {
		if err := a.UpdateToken(ctx, cmds[0]); err != nil {
			return 0, err
		}
		return 1, nil
	}
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan int, len(cmds))
	for i := range cmds {
		jobs <- i
	}
	close(jobs)
	workerCount := min(len(cmds), batchTokenFallbackConcurrency)
	var (
		wg           sync.WaitGroup
		accepted     atomic.Int64
		firstErr     error
		firstErrOnce sync.Once
	)
	run := func() {
		for idx := range jobs {
			if workCtx.Err() != nil {
				return
			}
			if err := a.UpdateToken(workCtx, cmds[idx]); err != nil {
				firstErrOnce.Do(func() {
					firstErr = err
					cancel()
				})
				continue
			}
			accepted.Add(1)
		}
	}
	if workerCount > 1 {
		wg.Add(workerCount - 1)
		goruntimeregistry.SafeGoN(nil, goruntimeregistry.TaskAppDeliveryMetadata, workerCount-1, func(int) {
			defer wg.Done()
			run()
		})
	}
	run()
	wg.Wait()
	if firstErr != nil {
		return int(accepted.Load()), firstErr
	}
	return int(accepted.Load()), ctx.Err()
}

// VerifyToken validates one CONNECT credential against legacy durable (UID, DeviceFlag) metadata.
func (a *App) VerifyToken(ctx context.Context, uid string, deviceFlag protocolmeta.DeviceFlag, token string) (protocolmeta.DeviceLevel, error) {
	if a == nil || a.deviceReader == nil {
		return 0, ErrDeviceStoreRequired
	}
	if token == "" {
		return 0, ErrInvalidToken
	}
	if ctx == nil {
		ctx = context.Background()
	}
	device, err := a.deviceReader.GetDevice(ctx, uid, int64(deviceFlag))
	if errors.Is(err, metadb.ErrNotFound) {
		return 0, ErrInvalidToken
	}
	if err != nil {
		return 0, err
	}
	if device.Token == "" || subtle.ConstantTimeCompare([]byte(device.Token), []byte(token)) != 1 {
		return 0, ErrInvalidToken
	}
	return protocolmeta.DeviceLevel(device.DeviceLevel), nil
}

// VerifyDeviceToken validates one CONNECT credential against authoritative
// per-device metadata when present, falling back to legacy (UID, DeviceFlag)
// metadata only when no per-device row (including revoked tombstones) exists.
func (a *App) VerifyDeviceToken(ctx context.Context, uid string, deviceFlag protocolmeta.DeviceFlag, deviceID string, token string) (protocolmeta.DeviceLevel, error) {
	if a == nil {
		return 0, ErrDeviceStoreRequired
	}
	if token == "" {
		return 0, ErrInvalidToken
	}
	trimmedDeviceID := strings.TrimSpace(deviceID)
	if trimmedDeviceID == "" || a.deviceCredentialResolver == nil {
		return a.VerifyToken(ctx, uid, deviceFlag, token)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	device, err := a.deviceCredentialResolver.ResolveDevice(ctx, uid, int64(deviceFlag), trimmedDeviceID)
	if errors.Is(err, metadb.ErrNotFound) {
		return 0, ErrInvalidToken
	}
	if err != nil {
		return 0, err
	}
	if device.Token == "" || subtle.ConstantTimeCompare([]byte(device.Token), []byte(token)) != 1 {
		return 0, ErrInvalidToken
	}
	return protocolmeta.DeviceLevel(device.DeviceLevel), nil
}

// DeviceQuit clears stored device tokens and kicks matching sessions across the cluster.
func (a *App) DeviceQuit(ctx context.Context, cmd DeviceQuitCommand) error {
	if len(cmd.Reason) > MaxKickReasonBytes {
		return ErrKickReasonTooLong
	}
	if cmd.DeviceID != "" && strings.TrimSpace(cmd.DeviceID) == "" {
		return errors.New("device_id不能为空白！")
	}
	deviceID := strings.TrimSpace(cmd.DeviceID)
	if len(deviceID) > MaxDeviceIDBytes {
		return ErrDeviceIDTooLong
	}
	if deviceID != "" && cmd.SessionID != 0 {
		return ErrConflictingQuitTargets
	}
	reason := strings.TrimSpace(cmd.Reason)

	// Session-targeted kick closes only the exact session without revoking durable tokens.
	if cmd.SessionID != 0 {
		var flagSet map[uint8]struct{}
		if cmd.DeviceFlag >= 0 {
			flagSet = map[uint8]struct{}{uint8(cmd.DeviceFlag): {}}
		}
		a.kickMatchingSessions(ctx, cmd.UID, kickFilter{
			flags:     flagSet,
			sessionID: cmd.SessionID,
		}, deviceQuitCloseDelay, cmd.ReasonCode, reason)
		return nil
	}

	// Device-targeted quit revokes only (UID, DeviceFlag, DeviceID) via a blank-token
	// tombstone (preventing fallback to legacy shared tokens) and kicks matching sessions.
	if deviceID != "" {
		if a == nil || a.deviceCredentials == nil {
			return ErrDeviceCredentialStoreRequired
		}
		flags := deviceQuitFlags(cmd.DeviceFlag)
		flagSet := make(map[uint8]struct{}, len(flags))
		for _, flag := range flags {
			flagSet[uint8(flag)] = struct{}{}
			if err := a.revokeSingleDevice(ctx, cmd.UID, flag, deviceID, cmd.DeviceFlag == -1); err != nil {
				return err
			}
		}
		a.kickMatchingSessions(ctx, cmd.UID, kickFilter{
			flags:    flagSet,
			deviceID: deviceID,
		}, deviceQuitCloseDelay, cmd.ReasonCode, reason)
		return nil
	}

	if a == nil || a.devices == nil || a.deviceReader == nil {
		return ErrDeviceStoreRequired
	}
	for _, flag := range deviceQuitFlags(cmd.DeviceFlag) {
		if err := a.quitDevice(ctx, cmd.UID, flag, cmd.ReasonCode, reason); err != nil {
			return err
		}
	}
	return nil
}

// OnlineStatus returns legacy online-status entries for online devices only.
func (a *App) OnlineStatus(ctx context.Context, uids []string) ([]OnlineStatus, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	if a != nil && a.presence != nil {
		routesByUID, err := a.presence.EndpointsByUIDs(ctx, uids)
		if err != nil {
			return nil, err
		}
		statuses := make([]OnlineStatus, 0)
		for _, uid := range uids {
			for _, route := range routesByUID[uid] {
				statuses = append(statuses, OnlineStatus{
					UID:        route.UID,
					DeviceFlag: route.DeviceFlag,
					Online:     1,
					DeviceID:   route.DeviceID,
					SessionID:  route.SessionID,
				})
			}
		}
		return statuses, nil
	}
	return nil, nil
}

// AddSystemUIDs persists system account UIDs and adds them to the local cache.
func (a *App) AddSystemUIDs(ctx context.Context, uids []string) error {
	if len(uids) == 0 {
		return nil
	}
	if a == nil || a.systemUIDs == nil {
		return ErrUserStoreRequired
	}
	if err := a.systemUIDs.AddChannelSubscribers(ctx, systemUIDChannelID, systemUIDChannelType, uids); err != nil {
		return err
	}
	return a.AddSystemUIDsToCache(uids)
}

// RemoveSystemUIDs removes persisted system account UIDs and local cache rows.
func (a *App) RemoveSystemUIDs(ctx context.Context, uids []string) error {
	if len(uids) == 0 {
		return nil
	}
	if a == nil || a.systemUIDs == nil {
		return ErrUserStoreRequired
	}
	if err := a.systemUIDs.RemoveChannelSubscribers(ctx, systemUIDChannelID, systemUIDChannelType, uids); err != nil {
		return err
	}
	return a.RemoveSystemUIDsFromCache(uids)
}

// ListSystemUIDs returns the persisted system account UID list.
func (a *App) ListSystemUIDs(ctx context.Context) ([]string, error) {
	return a.listSystemUIDs(ctx, false)
}

func (a *App) listSystemUIDs(
	ctx context.Context,
	forRestore bool,
) ([]string, error) {
	if a == nil || a.systemUIDs == nil {
		return nil, ErrUserStoreRequired
	}
	list := a.systemUIDs.ListChannelSubscribers
	if forRestore {
		if restoreStore, ok := a.systemUIDs.(RestoreSystemUIDStore); ok {
			list = restoreStore.ListChannelSubscribersForRestore
		}
	}
	var out []string
	cursor := ""
	for {
		uids, nextCursor, done, err := list(
			ctx, systemUIDChannelID, systemUIDChannelType,
			cursor, systemUIDPageLimit,
		)
		if err != nil {
			return nil, err
		}
		out = append(out, uids...)
		if done || nextCursor == "" || nextCursor == cursor {
			return out, nil
		}
		cursor = nextCursor
	}
}

// ReloadSystemUIDCache replaces the privilege cache from the restored durable
// subscriber set before foreground admission resumes.
func (a *App) ReloadSystemUIDCache(ctx context.Context) error {
	uids, err := a.listSystemUIDs(ctx, true)
	if err != nil {
		return err
	}
	next := make(map[string]struct{}, len(uids))
	for _, uid := range uids {
		if uid != "" {
			next[uid] = struct{}{}
		}
	}
	a.systemUIDCacheMu.Lock()
	a.systemUIDCache = next
	a.systemUIDCacheMu.Unlock()
	return nil
}

// AddSystemUIDsToCache adds UIDs to the process-local system account cache.
func (a *App) AddSystemUIDsToCache(uids []string) error {
	if a == nil {
		return nil
	}
	a.systemUIDCacheMu.Lock()
	defer a.systemUIDCacheMu.Unlock()
	if a.systemUIDCache == nil {
		a.systemUIDCache = make(map[string]struct{})
	}
	for _, uid := range uids {
		if uid == "" {
			continue
		}
		a.systemUIDCache[uid] = struct{}{}
	}
	return nil
}

// RemoveSystemUIDsFromCache removes UIDs from the process-local system account cache.
func (a *App) RemoveSystemUIDsFromCache(uids []string) error {
	if a == nil {
		return nil
	}
	a.systemUIDCacheMu.Lock()
	defer a.systemUIDCacheMu.Unlock()
	for _, uid := range uids {
		delete(a.systemUIDCache, uid)
	}
	return nil
}

// IsSystemUID reports whether uid is currently in the process-local system cache.
func (a *App) IsSystemUID(uid string) bool {
	if a == nil {
		return false
	}
	if uid != "" && uid == a.systemUID {
		return true
	}
	a.systemUIDCacheMu.RLock()
	defer a.systemUIDCacheMu.RUnlock()
	_, ok := a.systemUIDCache[uid]
	return ok
}

func (a *App) nowMS() int64 {
	if a != nil && a.now != nil {
		return a.now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (a *App) revokeSingleDevice(ctx context.Context, uid string, flag protocolmeta.DeviceFlag, deviceID string, onlyIfKnown bool) error {
	if onlyIfKnown && a.deviceCredentialResolver != nil {
		_, err := a.deviceCredentialResolver.ResolveDevice(ctx, uid, int64(flag), deviceID)
		if errors.Is(err, metadb.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return a.deviceCredentials.UpsertDeviceCredential(ctx, metadb.DeviceCredential{
		UID:         uid,
		DeviceFlag:  int64(flag),
		DeviceID:    deviceID,
		Token:       deviceQuitMissingToken,
		DeviceLevel: int64(protocolmeta.DeviceLevelSlave),
		UpdatedAt:   a.nowMS(),
	})
}

func (a *App) quitDevice(ctx context.Context, uid string, flag protocolmeta.DeviceFlag, reasonCode uint8, reason string) error {
	device, err := a.deviceReader.GetDevice(ctx, uid, int64(flag))
	if err != nil && !errors.Is(err, metadb.ErrNotFound) {
		return err
	}
	if err == nil && device.UID != "" {
		if err := a.devices.UpsertDevice(ctx, metadb.Device{
			UID:         uid,
			DeviceFlag:  int64(flag),
			Token:       deviceQuitMissingToken,
			DeviceLevel: int64(protocolmeta.DeviceLevelMaster),
		}); err != nil {
			return err
		}
	}
	if a.deviceCredentials != nil {
		if err := a.deviceCredentials.ClearDeviceCredentials(ctx, uid, int64(flag)); err != nil {
			return err
		}
	}
	a.kickDevice(ctx, uid, flag, deviceQuitCloseDelay, reasonCode, reason)
	return nil
}

type localKickTarget struct {
	sessionID uint64
	handle    online.SessionHandle
}

type kickFilter struct {
	flags           map[uint8]struct{}
	deviceID        string
	excludeDeviceID string
	sessionID       uint64
}

func (f kickFilter) matches(deviceFlag uint8, deviceID string, sessionID uint64) bool {
	if len(f.flags) > 0 {
		if _, ok := f.flags[deviceFlag]; !ok {
			return false
		}
	}
	if f.deviceID != "" && deviceID != f.deviceID {
		return false
	}
	if f.excludeDeviceID != "" && deviceID == f.excludeDeviceID {
		return false
	}
	if f.sessionID != 0 && sessionID != f.sessionID {
		return false
	}
	return true
}

func (a *App) kickDevice(ctx context.Context, uid string, flag protocolmeta.DeviceFlag, delay time.Duration, reasonCode uint8, reason string) {
	a.kickMatchingSessions(ctx, uid, kickFilter{
		flags: map[uint8]struct{}{uint8(flag): {}},
	}, delay, reasonCode, reason)
}

func (a *App) kickMatchingSessions(ctx context.Context, uid string, filter kickFilter, delay time.Duration, reasonCode uint8, reason string) {
	if a == nil || a.afterFunc == nil || uid == "" {
		return
	}
	var actions []presence.RouteAction
	seenLocalSessionIDs := make(map[uint64]struct{})
	if a.presence != nil && a.ownerActions != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		routesByUID, err := a.presence.EndpointsByUIDs(ctx, []string{uid})
		if err != nil {
			a.logger.Warn("lookup presence routes for device kick failed; falling back to local sessions",
				wklog.Event("internal.usecase.user.kick_lookup_failed"),
				wklog.UID(uid),
				wklog.Error(err),
			)
		} else {
			for _, route := range routesByUID[uid] {
				if !filter.matches(route.DeviceFlag, route.DeviceID, route.SessionID) {
					continue
				}
				actions = append(actions, presence.RouteAction{
					UID:         route.UID,
					OwnerNodeID: route.OwnerNodeID,
					OwnerBootID: route.OwnerBootID,
					SessionID:   route.SessionID,
					Kind:        presence.ActionKindKickThenClose,
					ReasonCode:  reasonCode,
					Reason:      reason,
				})
				seenLocalSessionIDs[route.SessionID] = struct{}{}
			}
		}
	}

	var localTargets []localKickTarget
	if a.online != nil {
		for _, sess := range a.online.LocalSessionsByUID(uid) {
			if sess.Session == nil || !filter.matches(sess.Route.DeviceFlag, sess.Route.DeviceID, sess.Route.SessionID) {
				continue
			}
			if _, covered := seenLocalSessionIDs[sess.Route.SessionID]; covered {
				continue
			}
			localTargets = append(localTargets, localKickTarget{
				sessionID: sess.Route.SessionID,
				handle:    sess.Session,
			})
		}
	}
	if len(actions) == 0 && len(localTargets) == 0 {
		return
	}
	a.afterFunc(delay, func() {
		if len(actions) > 0 && a.ownerActions != nil {
			kickCtx, cancel := context.WithTimeout(context.Background(), userKickActionTimeout)
			defer cancel()
			for _, action := range actions {
				if err := a.ownerActions.ApplyRouteAction(kickCtx, action); err != nil {
					a.logger.Warn("apply delayed device kick route action failed",
						wklog.Event("internal.usecase.user.kick_action_failed"),
						wklog.UID(action.UID),
						wklog.Uint64("ownerNodeID", action.OwnerNodeID),
						wklog.SessionID(action.SessionID),
						wklog.Error(err),
					)
				}
			}
		}
		for _, target := range localTargets {
			if kicker, ok := target.handle.(online.SessionKicker); ok {
				_ = kicker.KickSession(reasonCode, reason)
			} else {
				_ = target.handle.CloseSession(reason)
			}
			if a.online != nil {
				a.online.MarkClosingAndUnregister(target.sessionID)
			}
		}
	})
}

func deviceQuitFlags(flag int) []protocolmeta.DeviceFlag {
	if flag == -1 {
		return []protocolmeta.DeviceFlag{protocolmeta.DeviceFlagApp, protocolmeta.DeviceFlagWeb, protocolmeta.DeviceFlagPC}
	}
	return []protocolmeta.DeviceFlag{protocolmeta.DeviceFlag(flag)}
}
