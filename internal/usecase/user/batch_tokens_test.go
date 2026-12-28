package user

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/protocolmeta"
	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type fakeBatchUserDeviceStore struct {
	fakeUserStore
	calls    [][]metadb.Device
	accepted int
	err      error
}

func (s *fakeBatchUserDeviceStore) EnsureUsersAndUpsertDevices(_ context.Context, devices []metadb.Device) (int, error) {
	s.calls = append(s.calls, append([]metadb.Device(nil), devices...))
	if s.err != nil {
		return s.accepted, s.err
	}
	return len(devices), nil
}

func TestUpdateTokensBatchValidatesAllUpfrontBeforeMutation(t *testing.T) {
	store := &fakeBatchUserDeviceStore{}
	devices := &fakeDeviceStore{}
	app := New(Options{Users: store, Devices: devices})

	for _, tc := range []struct {
		name string
		cmds []UpdateTokenCommand
	}{
		{
			name: "second_missing_token",
			cmds: []UpdateTokenCommand{
				{UID: "u1", Token: "t1"},
				{UID: "u2", Token: ""},
			},
		},
		{
			name: "second_system_uid",
			cmds: []UpdateTokenCommand{
				{UID: "u1", Token: "t1"},
				{UID: DefaultSystemUID, Token: "t2"},
			},
		},
		{
			name: "second_special_char_uid",
			cmds: []UpdateTokenCommand{
				{UID: "u1", Token: "t1"},
				{UID: "bad@uid", Token: "t2"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accepted, err := app.UpdateTokensBatch(context.Background(), tc.cmds)
			if err == nil || accepted != 0 {
				t.Fatalf("UpdateTokensBatch(%s) = (%d, %v), want (0, err)", tc.name, accepted, err)
			}
			if len(store.calls) != 0 || len(devices.upserted) != 0 {
				t.Fatalf("invalid batch mutated stores: batchCalls=%d deviceUpserts=%d", len(store.calls), len(devices.upserted))
			}
		})
	}
}

func TestUpdateTokensBatchDelegatesToBatchStoreAndKicksOnlyMasters(t *testing.T) {
	reg := online.NewRegistry(online.RegistryOptions{})
	masterSess := &recordingSession{}
	slaveSess := &recordingSession{}
	if err := reg.RegisterPending(online.LocalSession{Route: online.OwnerRoute{UID: "u-master", SessionID: 1, DeviceFlag: uint8(frame.APP)}, Session: masterSess}); err != nil {
		t.Fatalf("RegisterPending(master): %v", err)
	}
	if err := reg.RegisterPending(online.LocalSession{Route: online.OwnerRoute{UID: "u-slave", SessionID: 2, DeviceFlag: uint8(frame.APP)}, Session: slaveSess}); err != nil {
		t.Fatalf("RegisterPending(slave): %v", err)
	}

	store := &fakeBatchUserDeviceStore{}
	devices := &fakeDeviceStore{}
	app := New(Options{
		Users:   store,
		Devices: devices,
		Online:  reg,
		AfterFunc: func(_ time.Duration, fn func()) {
			fn()
		},
	})

	cmds := []UpdateTokenCommand{
		{UID: "u-slave", Token: "t-slave", DeviceFlag: protocolmeta.DeviceFlagApp, DeviceLevel: protocolmeta.DeviceLevelSlave},
		{UID: "u-master", Token: "t-master", DeviceFlag: protocolmeta.DeviceFlagApp, DeviceLevel: protocolmeta.DeviceLevelMaster},
	}
	accepted, err := app.UpdateTokensBatch(context.Background(), cmds)
	if err != nil || accepted != 2 {
		t.Fatalf("UpdateTokensBatch() = (%d, %v), want (2, nil)", accepted, err)
	}
	if len(store.calls) != 1 || len(store.calls[0]) != 2 {
		t.Fatalf("batch store calls = %#v, want 1 batch of 2", store.calls)
	}
	if masterSess.closed != 1 {
		t.Fatalf("master session closed = %d, want 1", masterSess.closed)
	}
	if slaveSess.closed != 0 {
		t.Fatalf("slave session closed = %d, want 0", slaveSess.closed)
	}
}

func TestUpdateTokensBatchPropagatesPartialAcceptedCountAndFallback(t *testing.T) {
	partialErr := errors.New("partial slot failure")
	store := &fakeBatchUserDeviceStore{accepted: 3, err: partialErr}
	app := New(Options{Users: store, Devices: &fakeDeviceStore{}})
	accepted, err := app.UpdateTokensBatch(context.Background(), []UpdateTokenCommand{
		{UID: "u1", Token: "t1"},
		{UID: "u2", Token: "t2"},
		{UID: "u3", Token: "t3"},
		{UID: "u4", Token: "t4"},
	})
	if !errors.Is(err, partialErr) || accepted != 3 {
		t.Fatalf("partial batch = (%d, %v), want (3, %v)", accepted, err, partialErr)
	}

	// Without batch store, UpdateTokensBatch still persists all items through fallback ports.
	users := &fakeUserStore{getErr: metadb.ErrNotFound}
	devices := &fakeDeviceStore{}
	fallbackApp := New(Options{Users: users, Devices: devices})
	accepted, err = fallbackApp.UpdateTokensBatch(context.Background(), []UpdateTokenCommand{
		{UID: "u1", Token: "t1"},
		{UID: "u2", Token: "t2"},
		{UID: "u3", Token: "t3"},
	})
	if err != nil || accepted != 3 || len(devices.upserted) != 3 {
		t.Fatalf("fallback batch = (%d, %v) upserted=%d, want (3, nil, 3)", accepted, err, len(devices.upserted))
	}
}
