package user

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/protocolmeta"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type fakeDeviceCredentialStore struct {
	fakeDeviceStore
	creds       map[credKey]metadb.DeviceCredential
	clearedKeys []deviceKey
}

type credKey struct {
	uid        string
	deviceFlag int64
	deviceID   string
}

func (f *fakeDeviceCredentialStore) UpsertDevice(ctx context.Context, device metadb.Device) error {
	if err := f.fakeDeviceStore.UpsertDevice(ctx, device); err != nil {
		return err
	}
	if f.devices == nil {
		f.devices = make(map[deviceKey]metadb.Device)
	}
	f.devices[deviceKey{uid: device.UID, flag: device.DeviceFlag}] = device
	return nil
}

func (f *fakeDeviceCredentialStore) UpsertDeviceCredential(_ context.Context, cred metadb.DeviceCredential) error {
	if f.creds == nil {
		f.creds = make(map[credKey]metadb.DeviceCredential)
	}
	f.creds[credKey{uid: cred.UID, deviceFlag: cred.DeviceFlag, deviceID: cred.DeviceID}] = cred
	return nil
}

func (f *fakeDeviceCredentialStore) ClearDeviceCredentials(_ context.Context, uid string, deviceFlag int64) error {
	f.clearedKeys = append(f.clearedKeys, deviceKey{uid: uid, flag: deviceFlag})
	for k := range f.creds {
		if k.uid == uid && k.deviceFlag == deviceFlag {
			delete(f.creds, k)
		}
	}
	return nil
}

func (f *fakeDeviceCredentialStore) ResolveDevice(ctx context.Context, uid string, deviceFlag int64, deviceID string) (metadb.Device, error) {
	if deviceID != "" {
		if cred, ok := f.creds[credKey{uid: uid, deviceFlag: deviceFlag, deviceID: deviceID}]; ok {
			return metadb.Device{
				UID:         cred.UID,
				DeviceFlag:  cred.DeviceFlag,
				Token:       cred.Token,
				DeviceLevel: cred.DeviceLevel,
			}, nil
		}
	}
	return f.GetDevice(ctx, uid, deviceFlag)
}

func TestPerDeviceTokenRegistrationVerificationAndRevocation(t *testing.T) {
	users := &fakeUserStore{}
	store := &fakeDeviceCredentialStore{}
	actions := &recordingRouteActionDispatcher{}
	nowMS := int64(1700000000000)
	dir := &fakePresenceDirectory{
		routes: map[string][]presence.Route{
			"u1": {
				{UID: "u1", OwnerNodeID: 1, OwnerBootID: 10, SessionID: 101, DeviceFlag: uint8(frame.WEB), DeviceID: "web-1"},
				{UID: "u1", OwnerNodeID: 2, OwnerBootID: 20, SessionID: 202, DeviceFlag: uint8(frame.WEB), DeviceID: "web-2"},
				{UID: "u1", OwnerNodeID: 1, OwnerBootID: 10, SessionID: 303, DeviceFlag: uint8(frame.APP), DeviceID: "app-1"},
			},
		},
	}

	app := New(Options{
		Users:        users,
		Devices:      store,
		DeviceReader: store,
		Presence:     dir,
		OwnerActions: actions,
		Now:          func() time.Time { return time.UnixMilli(nowMS) },
		AfterFunc:    func(_ time.Duration, fn func()) { fn() },
	})

	// Seed a legacy shared WEB token to verify fallback AND no-fallback on revocation.
	if err := app.UpdateToken(context.Background(), UpdateTokenCommand{
		UID:         "u1",
		Token:       "legacy-shared-web",
		DeviceFlag:  protocolmeta.DeviceFlagWeb,
		DeviceLevel: protocolmeta.DeviceLevelSlave,
	}); err != nil {
		t.Fatalf("legacy UpdateToken() error = %v", err)
	}

	// Register two independent Slave devices under DeviceFlagWeb.
	nowMS += 100
	if err := app.UpdateToken(context.Background(), UpdateTokenCommand{
		UID:         "u1",
		Token:       "tok-web-1",
		DeviceFlag:  protocolmeta.DeviceFlagWeb,
		DeviceLevel: protocolmeta.DeviceLevelSlave,
		DeviceID:    "web-1",
	}); err != nil {
		t.Fatalf("UpdateToken(web-1) error = %v", err)
	}
	nowMS += 100
	if err := app.UpdateToken(context.Background(), UpdateTokenCommand{
		UID:         "u1",
		Token:       "tok-web-2",
		DeviceFlag:  protocolmeta.DeviceFlagWeb,
		DeviceLevel: protocolmeta.DeviceLevelSlave,
		DeviceID:    "web-2",
	}); err != nil {
		t.Fatalf("UpdateToken(web-2) error = %v", err)
	}
	if len(actions.calls) != 0 {
		t.Fatalf("slave per-device UpdateToken unexpectedly kicked sessions: %+v", actions.calls)
	}

	// Each device validates ONLY its own token; legacy device without row falls back.
	if level, err := app.VerifyDeviceToken(context.Background(), "u1", protocolmeta.DeviceFlagWeb, "web-1", "tok-web-1"); err != nil || level != protocolmeta.DeviceLevelSlave {
		t.Fatalf("VerifyDeviceToken(web-1 valid) = (%v, %v)", level, err)
	}
	if level, err := app.VerifyDeviceToken(context.Background(), "u1", protocolmeta.DeviceFlagWeb, "web-2", "tok-web-2"); err != nil || level != protocolmeta.DeviceLevelSlave {
		t.Fatalf("VerifyDeviceToken(web-2 valid) = (%v, %v)", level, err)
	}
	if _, err := app.VerifyDeviceToken(context.Background(), "u1", protocolmeta.DeviceFlagWeb, "web-1", "tok-web-2"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("VerifyDeviceToken(cross-device token) err = %v, want ErrInvalidToken", err)
	}
	if _, err := app.VerifyDeviceToken(context.Background(), "u1", protocolmeta.DeviceFlagWeb, "web-1", "legacy-shared-web"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("VerifyDeviceToken(web-1 with legacy token) err = %v, want ErrInvalidToken", err)
	}
	if level, err := app.VerifyDeviceToken(context.Background(), "u1", protocolmeta.DeviceFlagWeb, "web-legacy", "legacy-shared-web"); err != nil || level != protocolmeta.DeviceLevelSlave {
		t.Fatalf("VerifyDeviceToken(web-legacy fallback) = (%v, %v)", level, err)
	}

	// Kick ONLY web-1 via DeviceQuit(DeviceID="web-1"): revokes web-1 (blank token), kicks session 101 only.
	nowMS += 100
	if err := app.DeviceQuit(context.Background(), DeviceQuitCommand{
		UID:        "u1",
		DeviceFlag: int(protocolmeta.DeviceFlagWeb),
		DeviceID:   "web-1",
		Reason:     "single browser signout",
		ReasonCode: 132,
	}); err != nil {
		t.Fatalf("DeviceQuit(web-1) error = %v", err)
	}
	if len(actions.calls) != 1 || actions.calls[0].SessionID != 101 || actions.calls[0].ReasonCode != 132 || actions.calls[0].Reason != "single browser signout" {
		t.Fatalf("actions after DeviceQuit(web-1) = %+v, want only session 101", actions.calls)
	}
	// Revoked web-1 MUST NOT authenticate with its old token OR fall back to legacy-shared-web!
	if _, err := app.VerifyDeviceToken(context.Background(), "u1", protocolmeta.DeviceFlagWeb, "web-1", "tok-web-1"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("VerifyDeviceToken(revoked web-1 old token) = %v, want ErrInvalidToken", err)
	}
	if _, err := app.VerifyDeviceToken(context.Background(), "u1", protocolmeta.DeviceFlagWeb, "web-1", "legacy-shared-web"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("VerifyDeviceToken(revoked web-1 legacy fallback) = %v, want ErrInvalidToken", err)
	}
	// Sibling web-2 MUST remain completely valid!
	if level, err := app.VerifyDeviceToken(context.Background(), "u1", protocolmeta.DeviceFlagWeb, "web-2", "tok-web-2"); err != nil || level != protocolmeta.DeviceLevelSlave {
		t.Fatalf("VerifyDeviceToken(sibling web-2) = (%v, %v), want valid", level, err)
	}

	// Flag-wide DeviceQuit (no DeviceID, no SessionID) clears legacy + ALL per-device credentials for WEB.
	actions.calls = nil
	if err := app.DeviceQuit(context.Background(), DeviceQuitCommand{
		UID:        "u1",
		DeviceFlag: int(protocolmeta.DeviceFlagWeb),
	}); err != nil {
		t.Fatalf("DeviceQuit(flag-wide WEB) error = %v", err)
	}
	if len(actions.calls) != 2 {
		t.Fatalf("flag-wide actions = %+v, want both WEB sessions (101 & 202)", actions.calls)
	}
	if _, err := app.VerifyDeviceToken(context.Background(), "u1", protocolmeta.DeviceFlagWeb, "web-2", "tok-web-2"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("VerifyDeviceToken(web-2 after flag-wide quit) = %v, want ErrInvalidToken", err)
	}
	if _, err := app.VerifyDeviceToken(context.Background(), "u1", protocolmeta.DeviceFlagWeb, "web-legacy", "legacy-shared-web"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("VerifyDeviceToken(legacy after flag-wide quit) = %v, want ErrInvalidToken", err)
	}
}

func TestPerDeviceMasterTokenKicksOnlyOtherDeviceIDs(t *testing.T) {
	users := &fakeUserStore{}
	store := &fakeDeviceCredentialStore{}
	actions := &recordingRouteActionDispatcher{}
	dir := &fakePresenceDirectory{
		routes: map[string][]presence.Route{
			"u1": {
				{UID: "u1", OwnerNodeID: 1, OwnerBootID: 1, SessionID: 11, DeviceFlag: uint8(frame.APP), DeviceID: "phone-1"},
				{UID: "u1", OwnerNodeID: 2, OwnerBootID: 2, SessionID: 22, DeviceFlag: uint8(frame.APP), DeviceID: "phone-2"},
			},
		},
	}
	app := New(Options{
		Users:        users,
		Devices:      store,
		DeviceReader: store,
		Presence:     dir,
		OwnerActions: actions,
		AfterFunc:    func(_ time.Duration, fn func()) { fn() },
	})

	if err := app.UpdateToken(context.Background(), UpdateTokenCommand{
		UID:         "u1",
		Token:       "tok-phone-2",
		DeviceFlag:  protocolmeta.DeviceFlagApp,
		DeviceLevel: protocolmeta.DeviceLevelMaster,
		DeviceID:    "phone-2",
	}); err != nil {
		t.Fatalf("UpdateToken(master phone-2) error = %v", err)
	}
	if len(actions.calls) != 1 || actions.calls[0].SessionID != 11 {
		t.Fatalf("master phone-2 kick actions = %+v, want only phone-1 (session 11)", actions.calls)
	}
}

func TestDeviceQuitBySessionIDKicksExactSessionWithoutRevokingCredentials(t *testing.T) {
	store := &fakeDeviceCredentialStore{
		creds: map[credKey]metadb.DeviceCredential{
			{uid: "u1", deviceFlag: int64(protocolmeta.DeviceFlagWeb), deviceID: "web-1"}: {
				UID: "u1", DeviceFlag: int64(protocolmeta.DeviceFlagWeb), DeviceID: "web-1", Token: "tok-1", DeviceLevel: 0, UpdatedAt: 100,
			},
		},
	}
	actions := &recordingRouteActionDispatcher{}
	dir := &fakePresenceDirectory{
		routes: map[string][]presence.Route{
			"u1": {
				{UID: "u1", OwnerNodeID: 1, OwnerBootID: 10, SessionID: 501, DeviceFlag: uint8(frame.WEB), DeviceID: "web-1"},
				{UID: "u1", OwnerNodeID: 2, OwnerBootID: 20, SessionID: 502, DeviceFlag: uint8(frame.WEB), DeviceID: "web-2"},
			},
		},
	}
	app := New(Options{
		Devices:      store,
		DeviceReader: store,
		Presence:     dir,
		OwnerActions: actions,
		AfterFunc:    func(_ time.Duration, fn func()) { fn() },
	})

	if err := app.DeviceQuit(context.Background(), DeviceQuitCommand{
		UID:        "u1",
		DeviceFlag: -1,
		SessionID:  502,
		Reason:     "kick single session",
	}); err != nil {
		t.Fatalf("DeviceQuit(session 502) error = %v", err)
	}
	if len(actions.calls) != 1 || actions.calls[0].SessionID != 502 || actions.calls[0].OwnerNodeID != 2 {
		t.Fatalf("session kick actions = %+v, want only session 502 on node 2", actions.calls)
	}
	// Stored credential must remain intact.
	if _, err := app.VerifyDeviceToken(context.Background(), "u1", protocolmeta.DeviceFlagWeb, "web-1", "tok-1"); err != nil {
		t.Fatalf("session-only kick unexpectedly revoked credentials: %v", err)
	}
}

func TestDeviceCredentialValidationErrors(t *testing.T) {
	store := &fakeDeviceCredentialStore{}
	app := New(Options{Users: &fakeUserStore{}, Devices: store, DeviceReader: store})

	if err := app.UpdateToken(context.Background(), UpdateTokenCommand{
		UID: "u1", Token: "tok", DeviceFlag: protocolmeta.DeviceFlagWeb, DeviceID: "   ",
	}); err == nil {
		t.Fatal("expected error for whitespace-only DeviceID in UpdateToken")
	}
	if err := app.UpdateToken(context.Background(), UpdateTokenCommand{
		UID: "u1", Token: "tok", DeviceFlag: protocolmeta.DeviceFlagWeb, DeviceID: strings.Repeat("d", MaxDeviceIDBytes+1),
	}); !errors.Is(err, ErrDeviceIDTooLong) {
		t.Fatalf("oversized DeviceID error = %v, want ErrDeviceIDTooLong", err)
	}
	if err := app.DeviceQuit(context.Background(), DeviceQuitCommand{
		UID: "u1", DeviceFlag: 1, DeviceID: "web-1", SessionID: 123,
	}); !errors.Is(err, ErrConflictingQuitTargets) {
		t.Fatalf("conflicting device_id+session_id error = %v, want ErrConflictingQuitTargets", err)
	}
	if err := app.DeviceQuit(context.Background(), DeviceQuitCommand{
		UID: "u1", DeviceFlag: 1, DeviceID: strings.Repeat("d", MaxDeviceIDBytes+1),
	}); !errors.Is(err, ErrDeviceIDTooLong) {
		t.Fatalf("oversized DeviceID in DeviceQuit error = %v, want ErrDeviceIDTooLong", err)
	}
}

func TestOnlineStatusExposesDeviceIDAndSessionIDWhenPresent(t *testing.T) {
	dir := &fakePresenceDirectory{
		routes: map[string][]presence.Route{
			"u1": {
				{UID: "u1", DeviceFlag: uint8(frame.WEB), DeviceID: "web-1", SessionID: 42},
			},
		},
	}
	app := New(Options{Presence: dir})
	statuses, err := app.OnlineStatus(context.Background(), []string{"u1"})
	if err != nil {
		t.Fatalf("OnlineStatus() error = %v", err)
	}
	if len(statuses) != 1 || statuses[0].DeviceID != "web-1" || statuses[0].SessionID != 42 {
		t.Fatalf("statuses = %+v, want device_id=web-1 session_id=42", statuses)
	}
}
