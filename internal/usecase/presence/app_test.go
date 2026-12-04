package presence

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestActivateRegistersPendingLocalRouteThenAuthorityThenMarksActive(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	authority := &fakeAuthorityClient{calls: &calls}
	app := New(Options{
		Local:       local,
		Authority:   authority,
		OwnerNodeID: 9,
		OwnerBootID: 99,
		HashSlot:    func(string) (uint16, error) { return 7, nil },
		OwnerSeq:    func(string) uint64 { return 33 },
	})

	err := app.Activate(context.Background(), ActivateCommand{
		UID:           "u1",
		DeviceID:      "d1",
		DeviceFlag:    1,
		DeviceLevel:   1,
		Listener:      "tcp",
		ConnectedUnix: 123,
		SessionID:     11,
		Session:       fakeSessionHandle{},
	})
	if err != nil {
		t.Fatalf("Activate() error = %v", err)
	}

	want := []string{"local.register_pending", "authority.register", "local.mark_active"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	if got := local.pending[11].Route; got.UID != "u1" || got.HashSlot != 7 || got.OwnerBootID != 99 || got.OwnerSeq != 33 {
		t.Fatalf("pending conn = %#v, want owner metadata copied", got)
	}
	if got := authority.registered; got.UID != "u1" || got.OwnerNodeID != 9 || got.OwnerBootID != 99 || got.OwnerSeq != 33 || got.SessionID != 11 {
		t.Fatalf("registered route = %#v, want route from command and owner metadata", got)
	}
}

func TestActivateRollsBackLocalRouteWhenAuthorityRegisterFails(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	authority := &fakeAuthorityClient{calls: &calls, registerErr: errBoom}
	app := New(Options{Local: local, Authority: authority})

	err := app.Activate(context.Background(), ActivateCommand{
		UID:       "u1",
		SessionID: 11,
		Session:   fakeSessionHandle{},
	})
	if !errors.Is(err, errBoom) {
		t.Fatalf("Activate() error = %v, want errBoom", err)
	}

	want := []string{"local.register_pending", "authority.register", "local.mark_closing_unregister"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	if _, ok := local.pending[11]; ok {
		t.Fatal("session remains registered locally after authority register failure")
	}
}

func TestActivateReturnsHashSlotErrorBeforeLocalRegister(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	authority := &fakeAuthorityClient{calls: &calls}
	app := New(Options{
		Local:     local,
		Authority: authority,
		HashSlot:  func(string) (uint16, error) { return 0, errBoom },
	})

	err := app.Activate(context.Background(), ActivateCommand{
		UID:       "u1",
		SessionID: 11,
		Session:   fakeSessionHandle{},
	})
	if !errors.Is(err, errBoom) {
		t.Fatalf("Activate() error = %v, want errBoom", err)
	}
	if len(calls) != 0 {
		t.Fatalf("calls = %v, want no local or authority calls", calls)
	}
}

func TestActivateUnregistersAuthorityWhenSessionClosedDuringActivation(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	authority := &fakeAuthorityClient{calls: &calls}
	app := New(Options{
		Local:       local,
		Authority:   authority,
		OwnerNodeID: 3,
		OwnerBootID: 4,
		OwnerSeq:    func(string) uint64 { return 5 },
	})
	authority.afterRegister = func() {
		local.MarkClosingAndUnregister(11)
	}

	err := app.Activate(context.Background(), ActivateCommand{
		UID:       "u1",
		SessionID: 11,
		Session:   fakeSessionHandle{},
	})
	if !errors.Is(err, ErrSessionNotActive) {
		t.Fatalf("Activate() error = %v, want ErrSessionNotActive", err)
	}

	want := []string{"local.register_pending", "authority.register", "local.mark_closing_unregister", "local.mark_active", "authority.enqueue_unregister", "local.mark_closing_unregister"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	wantIdentity := RouteIdentity{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, SessionID: 11}
	if authority.unregisteredIdentity != wantIdentity || authority.unregisteredSeq != 5 {
		t.Fatalf("unregister = (%#v,%d), want (%#v,5)", authority.unregisteredIdentity, authority.unregisteredSeq, wantIdentity)
	}
}

func TestActivateCleansPendingLocalRouteWhenMarkActiveFails(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	local.markActiveErr = errBoom
	authority := &fakeAuthorityClient{calls: &calls}
	app := New(Options{
		Local:       local,
		Authority:   authority,
		OwnerNodeID: 3,
		OwnerBootID: 4,
		OwnerSeq:    func(string) uint64 { return 5 },
	})

	err := app.Activate(context.Background(), ActivateCommand{
		UID:       "u1",
		SessionID: 11,
		Session:   fakeSessionHandle{},
	})
	if !errors.Is(err, errBoom) {
		t.Fatalf("Activate() error = %v, want errBoom", err)
	}

	want := []string{"local.register_pending", "authority.register", "local.mark_active", "authority.enqueue_unregister", "local.mark_closing_unregister"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	if _, ok := local.pending[11]; ok {
		t.Fatal("pending route remains after MarkActive failure")
	}
}

func TestActivateEmitsOnlineStatusAfterSuccessfulMarkActive(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	observer := &fakeOnlineStatusObserver{calls: &calls, err: errBoom}
	fixedNow := time.UnixMilli(1785398400123)
	app := New(Options{
		Local:                local,
		Authority:            &fakeAuthorityClient{calls: &calls},
		OnlineStatusObserver: observer,
		OwnerNodeID:          3,
		Now:                  func() time.Time { return fixedNow },
	})

	err := app.Activate(context.Background(), ActivateCommand{
		UID:        "u1",
		DeviceID:   "dev-pc-1",
		DeviceFlag: 2,
		SessionID:  11,
		Session:    fakeSessionHandle{},
	})
	require.NoError(t, err)

	require.Equal(t, []string{"local.register_pending", "authority.register", "local.mark_active", "observer.online_status"}, calls)
	require.Equal(t, []OnlineStatusEvent{{
		UID:               "u1",
		DeviceFlag:        2,
		DeviceID:          "dev-pc-1",
		SessionID:         11,
		OwnerNodeID:       3,
		Online:            true,
		DeviceOnlineCount: 1,
		TotalOnlineCount:  1,
		TimestampUnixMS:   fixedNow.UnixMilli(),
		Value:             "u1-2-1-11-1-1",
	}}, observer.events)
}

func TestActivateOnlineStatusCountsActiveLocalSessionsAfterTransition(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	local.pending[10] = LocalSession{Route: OwnerRoute{UID: "u1", DeviceFlag: 2, SessionID: 10}, State: RouteStateActive}
	local.pending[12] = LocalSession{Route: OwnerRoute{UID: "u1", DeviceFlag: 3, SessionID: 12}, State: RouteStateActive}
	local.pending[13] = LocalSession{Route: OwnerRoute{UID: "u1", DeviceFlag: 2, SessionID: 13}, State: RouteStatePending}
	local.pending[14] = LocalSession{Route: OwnerRoute{UID: "u2", DeviceFlag: 2, SessionID: 14}, State: RouteStateActive}
	observer := &fakeOnlineStatusObserver{calls: &calls}
	fixedNow := time.UnixMilli(1785398400456)
	app := New(Options{
		Local:                local,
		Authority:            &fakeAuthorityClient{calls: &calls},
		OnlineStatusObserver: observer,
		OwnerNodeID:          5,
		Now:                  func() time.Time { return fixedNow },
	})

	err := app.Activate(context.Background(), ActivateCommand{
		UID:        "u1",
		DeviceID:   "dev-pc-2",
		DeviceFlag: 2,
		SessionID:  11,
		Session:    fakeSessionHandle{},
	})
	require.NoError(t, err)

	require.Equal(t, []OnlineStatusEvent{{
		UID:               "u1",
		DeviceFlag:        2,
		DeviceID:          "dev-pc-2",
		SessionID:         11,
		OwnerNodeID:       5,
		Online:            true,
		DeviceOnlineCount: 2,
		TotalOnlineCount:  3,
		TimestampUnixMS:   fixedNow.UnixMilli(),
		Value:             "u1-2-1-11-2-3",
	}}, observer.events)
}

func TestActivateFailurePathsDoNotEmitOnlineStatus(t *testing.T) {
	tests := []struct {
		name      string
		authority *fakeAuthorityClient
		localErr  error
	}{
		{
			name:      "authority register fails",
			authority: &fakeAuthorityClient{registerErr: errBoom},
		},
		{
			name:     "mark active fails",
			localErr: errBoom,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			local := newFakeLocalRegistry(&calls)
			local.markActiveErr = tt.localErr
			authority := tt.authority
			if authority == nil {
				authority = &fakeAuthorityClient{}
			}
			authority.calls = &calls
			observer := &fakeOnlineStatusObserver{calls: &calls}
			app := New(Options{
				Local:                local,
				Authority:            authority,
				OnlineStatusObserver: observer,
			})

			err := app.Activate(context.Background(), ActivateCommand{
				UID:       "u1",
				SessionID: 11,
				Session:   fakeSessionHandle{},
			})
			require.Error(t, err)
			require.Empty(t, observer.events)
		})
	}
}

func TestActivateWithNilOnlineStatusObserverIsNoop(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	app := New(Options{
		Local:     local,
		Authority: &fakeAuthorityClient{calls: &calls},
	})

	err := app.Activate(context.Background(), ActivateCommand{
		UID:       "u1",
		SessionID: 11,
		Session:   fakeSessionHandle{},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"local.register_pending", "authority.register", "local.mark_active"}, calls)
}

func TestActivateAppliesPendingActionsBeforeCommitThenMarksActive(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	local.pending[21] = LocalSession{Route: OwnerRoute{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, SessionID: 21}, Session: fakeSessionHandle{}}
	authority := &fakeAuthorityClient{
		calls: &calls,
		registerResult: RegisterResult{
			PendingToken: "pending-1",
			Actions: []RouteAction{{
				UID:         "u1",
				OwnerNodeID: 3,
				OwnerBootID: 4,
				SessionID:   21,
				Reason:      "presence_conflict",
			}},
		},
	}
	ownerActions := &fakeOwnerActionClient{calls: &calls, local: local}
	app := New(Options{Local: local, Authority: authority, OwnerActions: ownerActions})

	err := app.Activate(context.Background(), ActivateCommand{
		UID:       "u1",
		SessionID: 11,
		Session:   fakeSessionHandle{},
	})
	if err != nil {
		t.Fatalf("Activate() error = %v", err)
	}

	want := []string{"local.register_pending", "authority.register", "owner.apply_action", "local.mark_closing_unregister", "authority.commit", "local.mark_active"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	if _, ok := local.pending[21]; ok {
		t.Fatal("conflicting route remains after successful pending action")
	}
}

func TestActivateAbortsPendingRouteAndKeepsConflictsWhenActionFails(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	local.pending[21] = LocalSession{Route: OwnerRoute{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, SessionID: 21}, Session: fakeSessionHandle{}}
	local.pending[22] = LocalSession{Route: OwnerRoute{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, SessionID: 22}, Session: fakeSessionHandle{err: errBoom}}
	authority := &fakeAuthorityClient{
		calls: &calls,
		registerResult: RegisterResult{
			PendingToken: "pending-1",
			Actions: []RouteAction{{
				UID:         "u1",
				OwnerNodeID: 3,
				OwnerBootID: 4,
				SessionID:   21,
				Reason:      "presence_conflict",
			}, {
				UID:         "u1",
				OwnerNodeID: 3,
				OwnerBootID: 4,
				SessionID:   22,
				Reason:      "presence_conflict",
			}},
		},
	}
	ownerActions := &fakeOwnerActionClient{calls: &calls, local: local}
	app := New(Options{Local: local, Authority: authority, OwnerActions: ownerActions})

	err := app.Activate(context.Background(), ActivateCommand{
		UID:       "u1",
		SessionID: 11,
		Session:   fakeSessionHandle{},
	})
	if !errors.Is(err, errBoom) {
		t.Fatalf("Activate() error = %v, want errBoom", err)
	}

	want := []string{"local.register_pending", "authority.register", "owner.apply_action", "local.mark_closing_unregister", "owner.apply_action", "authority.abort", "local.mark_closing_unregister"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	if _, ok := local.pending[21]; ok {
		t.Fatal("first conflicting route remains after acknowledged owner action")
	}
	if _, ok := local.pending[22]; !ok {
		t.Fatal("second conflicting route was removed after failed action")
	}
	if _, ok := local.pending[11]; ok {
		t.Fatal("new pending route remains after action failure")
	}
}

func TestActivateAbortsPendingRouteWhenOwnerActionClientMissing(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	authority := &fakeAuthorityClient{
		calls: &calls,
		registerResult: RegisterResult{
			PendingToken: "pending-1",
			Actions: []RouteAction{{
				UID:         "u1",
				OwnerNodeID: 3,
				OwnerBootID: 4,
				SessionID:   21,
				Reason:      "presence_conflict",
			}},
		},
	}
	app := New(Options{Local: local, Authority: authority})

	err := app.Activate(context.Background(), ActivateCommand{
		UID:       "u1",
		SessionID: 11,
		Session:   fakeSessionHandle{},
	})
	if !errors.Is(err, ErrOwnerActionUnavailable) {
		t.Fatalf("Activate() error = %v, want ErrOwnerActionUnavailable", err)
	}
	want := []string{"local.register_pending", "authority.register", "authority.abort", "local.mark_closing_unregister"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

func TestDeactivateRemovesLocalRouteAndQueuesAuthorityTombstone(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	local.pending[11] = LocalSession{Route: OwnerRoute{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, OwnerSeq: 5, SessionID: 11}}
	authority := &fakeAuthorityClient{calls: &calls}
	app := New(Options{Local: local, Authority: authority})

	err := app.Deactivate(context.Background(), DeactivateCommand{UID: "u1", SessionID: 11})
	if err != nil {
		t.Fatalf("Deactivate() error = %v", err)
	}

	want := []string{"local.mark_closing_unregister", "authority.enqueue_unregister"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	wantIdentity := RouteIdentity{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, SessionID: 11}
	if authority.unregisteredIdentity != wantIdentity || authority.unregisteredSeq != 5 {
		t.Fatalf("unregister = (%#v,%d), want (%#v,5)", authority.unregisteredIdentity, authority.unregisteredSeq, wantIdentity)
	}
}

func TestDeactivateEmitsOfflineStatusForLastLocalSession(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	local.pending[11] = LocalSession{Route: OwnerRoute{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, OwnerSeq: 5, SessionID: 11, DeviceFlag: 2, DeviceID: "pc-1"}, State: RouteStateActive}
	observer := &fakeOnlineStatusObserver{calls: &calls, err: errBoom}
	fixedNow := time.UnixMilli(1785398410000)
	app := New(Options{
		Local:                local,
		Authority:            &fakeAuthorityClient{calls: &calls},
		OnlineStatusObserver: observer,
		Now:                  func() time.Time { return fixedNow },
	})

	err := app.Deactivate(context.Background(), DeactivateCommand{
		UID:         "u1",
		SessionID:   11,
		CloseReason: "peer_closed",
	})
	require.NoError(t, err)

	require.Equal(t, []string{"local.mark_closing_unregister", "observer.online_status", "authority.enqueue_unregister"}, calls)
	require.Equal(t, []OnlineStatusEvent{{
		UID:               "u1",
		DeviceFlag:        2,
		DeviceID:          "pc-1",
		SessionID:         11,
		OwnerNodeID:       3,
		Online:            false,
		DeviceOnlineCount: 0,
		TotalOnlineCount:  0,
		CloseReason:       "peer_closed",
		TimestampUnixMS:   fixedNow.UnixMilli(),
		Value:             "u1-2-0-11-0-0",
	}}, observer.events)
}

func TestDeactivateDoesNotEmitOfflineStatusForPendingSession(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	local.pending[11] = LocalSession{Route: OwnerRoute{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, OwnerSeq: 5, SessionID: 11}, State: RouteStatePending}
	observer := &fakeOnlineStatusObserver{calls: &calls}
	app := New(Options{
		Local:                local,
		Authority:            &fakeAuthorityClient{calls: &calls},
		OnlineStatusObserver: observer,
	})

	err := app.Deactivate(context.Background(), DeactivateCommand{UID: "u1", SessionID: 11})
	require.NoError(t, err)

	require.Empty(t, observer.events)
	require.Equal(t, []string{"local.mark_closing_unregister", "authority.enqueue_unregister"}, calls)
}

func TestDeactivateEmitsOfflineStatusWithRemainingCountsWhenSameUIDSessionRemains(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	local.pending[11] = LocalSession{Route: OwnerRoute{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, OwnerSeq: 5, SessionID: 11, DeviceFlag: 0, DeviceID: "app-1"}, State: RouteStateActive}
	local.pending[12] = LocalSession{Route: OwnerRoute{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, OwnerSeq: 6, SessionID: 12, DeviceFlag: 0, DeviceID: "app-2"}, State: RouteStateActive}
	local.pending[13] = LocalSession{Route: OwnerRoute{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, OwnerSeq: 7, SessionID: 13, DeviceFlag: 2, DeviceID: "pc-1"}, State: RouteStateActive}
	local.pending[14] = LocalSession{Route: OwnerRoute{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, OwnerSeq: 8, SessionID: 14, DeviceFlag: 0, DeviceID: "app-pending"}, State: RouteStatePending}
	observer := &fakeOnlineStatusObserver{calls: &calls}
	fixedNow := time.UnixMilli(1785398420000)
	app := New(Options{
		Local:                local,
		Authority:            &fakeAuthorityClient{calls: &calls},
		OnlineStatusObserver: observer,
		Now:                  func() time.Time { return fixedNow },
	})

	// Closing one of two active APP sessions while PC also remains must report device=1, total=2.
	err := app.Deactivate(context.Background(), DeactivateCommand{
		UID:         "u1",
		SessionID:   11,
		CloseReason: CloseReasonKicked,
		ReasonCode:  130,
		Reason:      "security logout",
	})
	require.NoError(t, err)
	require.Equal(t, []OnlineStatusEvent{{
		UID:               "u1",
		DeviceFlag:        0,
		DeviceID:          "app-1",
		SessionID:         11,
		OwnerNodeID:       3,
		Online:            false,
		DeviceOnlineCount: 1,
		TotalOnlineCount:  2,
		CloseReason:       CloseReasonKicked,
		ReasonCode:        130,
		Reason:            "security logout",
		TimestampUnixMS:   fixedNow.UnixMilli(),
		Value:             "u1-0-0-11-1-2",
	}}, observer.events)

	// Closing the second APP session while PC remains must report device=0, total=1.
	err = app.Deactivate(context.Background(), DeactivateCommand{
		UID:         "u1",
		SessionID:   12,
		CloseReason: "peer_closed",
	})
	require.NoError(t, err)
	require.Len(t, observer.events, 2)
	require.Equal(t, OnlineStatusEvent{
		UID:               "u1",
		DeviceFlag:        0,
		DeviceID:          "app-2",
		SessionID:         12,
		OwnerNodeID:       3,
		Online:            false,
		DeviceOnlineCount: 0,
		TotalOnlineCount:  1,
		CloseReason:       "peer_closed",
		TimestampUnixMS:   fixedNow.UnixMilli(),
		Value:             "u1-0-0-12-0-1",
	}, observer.events[1])
}

func TestDeactivateEmitsOfflineStatusWhenOnlySameUIDPendingSessionRemains(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	local.pending[11] = LocalSession{Route: OwnerRoute{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, OwnerSeq: 5, SessionID: 11, DeviceFlag: 2, DeviceID: "pc-1"}, State: RouteStateActive}
	local.pending[12] = LocalSession{Route: OwnerRoute{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, OwnerSeq: 6, SessionID: 12, DeviceFlag: 2, DeviceID: "pc-2"}, State: RouteStatePending}
	observer := &fakeOnlineStatusObserver{calls: &calls}
	fixedNow := time.UnixMilli(1785398430000)
	app := New(Options{
		Local:                local,
		Authority:            &fakeAuthorityClient{calls: &calls},
		OnlineStatusObserver: observer,
		Now:                  func() time.Time { return fixedNow },
	})

	err := app.Deactivate(context.Background(), DeactivateCommand{UID: "u1", SessionID: 11, CloseReason: "idle_timeout"})
	require.NoError(t, err)

	require.Equal(t, []string{"local.mark_closing_unregister", "observer.online_status", "authority.enqueue_unregister"}, calls)
	require.Equal(t, []OnlineStatusEvent{{
		UID:               "u1",
		DeviceFlag:        2,
		DeviceID:          "pc-1",
		SessionID:         11,
		OwnerNodeID:       3,
		Online:            false,
		DeviceOnlineCount: 0,
		TotalOnlineCount:  0,
		CloseReason:       "idle_timeout",
		TimestampUnixMS:   fixedNow.UnixMilli(),
		Value:             "u1-2-0-11-0-0",
	}}, observer.events)
}

func TestDeactivateWithNilOnlineStatusObserverIsNoop(t *testing.T) {
	var calls []string
	local := newFakeLocalRegistry(&calls)
	local.pending[11] = LocalSession{Route: OwnerRoute{UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, OwnerSeq: 5, SessionID: 11}}
	app := New(Options{
		Local:     local,
		Authority: &fakeAuthorityClient{calls: &calls},
	})

	err := app.Deactivate(context.Background(), DeactivateCommand{UID: "u1", SessionID: 11})
	require.NoError(t, err)
	require.Equal(t, []string{"local.mark_closing_unregister", "authority.enqueue_unregister"}, calls)
}

func TestEndpointsByUIDUsesAuthorityClient(t *testing.T) {
	var calls []string
	authority := &fakeAuthorityClient{
		calls:     &calls,
		endpoints: []Route{{UID: "u1", SessionID: 11}},
	}
	app := New(Options{Authority: authority})

	routes, err := app.EndpointsByUID(context.Background(), "u1")
	if err != nil {
		t.Fatalf("EndpointsByUID() error = %v", err)
	}
	if len(routes) != 1 || routes[0].SessionID != 11 {
		t.Fatalf("routes = %#v, want session 11", routes)
	}
	want := []string{"authority.endpoints_by_uid"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

func TestTouchMarksLocalSessionTouched(t *testing.T) {
	local := &fakeLocalRegistry{}
	app := New(Options{Local: local})

	err := app.Touch(context.Background(), TouchCommand{SessionID: 44, ActivityUnix: 123})
	require.NoError(t, err)
	require.Equal(t, uint64(44), local.touchedSessionID)
	require.Equal(t, int64(123), local.touchedUnix)
}

func TestTouchRequiresLocalRegistry(t *testing.T) {
	app := New(Options{})
	err := app.Touch(context.Background(), TouchCommand{SessionID: 44, ActivityUnix: 123})
	require.ErrorIs(t, err, ErrLocalRegistryUnavailable)
}

func TestRouteFromOwnerRouteCarriesLastSeenUnix(t *testing.T) {
	route := routeFromOwnerRoute(OwnerRoute{
		UID:              "u1",
		OwnerNodeID:      1,
		OwnerBootID:      2,
		OwnerSeq:         3,
		SessionID:        4,
		ConnectedUnix:    10,
		LastActivityUnix: 20,
	})
	require.Equal(t, int64(20), route.LastSeenUnix)
}

var errBoom = errors.New("boom")

type fakeLocalRegistry struct {
	calls            *[]string
	pending          map[uint64]LocalSession
	markActiveErr    error
	touchedSessionID uint64
	touchedUnix      int64
}

func newFakeLocalRegistry(calls *[]string) *fakeLocalRegistry {
	return &fakeLocalRegistry{
		calls:   calls,
		pending: make(map[uint64]LocalSession),
	}
}

func (f *fakeLocalRegistry) RegisterPending(session LocalSession) error {
	*f.calls = append(*f.calls, "local.register_pending")
	f.pending[session.Route.SessionID] = session
	return nil
}

func (f *fakeLocalRegistry) MarkActive(sessionID uint64) error {
	*f.calls = append(*f.calls, "local.mark_active")
	if f.markActiveErr != nil {
		return f.markActiveErr
	}
	session, ok := f.pending[sessionID]
	if !ok {
		return ErrSessionNotActive
	}
	session.State = RouteStateActive
	f.pending[sessionID] = session
	return nil
}

func (f *fakeLocalRegistry) MarkClosingAndUnregister(sessionID uint64) (OwnerRoute, bool) {
	*f.calls = append(*f.calls, "local.mark_closing_unregister")
	session, ok := f.pending[sessionID]
	delete(f.pending, sessionID)
	return session.Route, ok
}

func (f *fakeLocalRegistry) LocalSession(sessionID uint64) (LocalSession, bool) {
	session, ok := f.pending[sessionID]
	return session, ok
}

func (f *fakeLocalRegistry) LocalSessionsByUID(uid string) []LocalSession {
	var sessions []LocalSession
	for _, session := range f.pending {
		if session.Route.UID == uid {
			sessions = append(sessions, session)
		}
	}
	return sessions
}

func (f *fakeLocalRegistry) MarkTouched(sessionID uint64, activityUnix int64) (OwnerRoute, bool) {
	f.touchedSessionID = sessionID
	f.touchedUnix = activityUnix
	return OwnerRoute{SessionID: sessionID, LastActivityUnix: activityUnix}, true
}

type fakeAuthorityClient struct {
	calls                *[]string
	registerErr          error
	registerResult       RegisterResult
	registered           Route
	afterRegister        func()
	unregisteredIdentity RouteIdentity
	unregisteredSeq      uint64
	endpoints            []Route
	endpointsErr         error
}

func (f *fakeAuthorityClient) RegisterRoute(_ context.Context, route Route) (RegisterResult, error) {
	*f.calls = append(*f.calls, "authority.register")
	f.registered = route
	if f.registerErr != nil {
		return RegisterResult{}, f.registerErr
	}
	if f.afterRegister != nil {
		f.afterRegister()
	}
	return f.registerResult, nil
}

func (f *fakeAuthorityClient) CommitRoute(context.Context, PendingRouteToken) error {
	*f.calls = append(*f.calls, "authority.commit")
	return nil
}

func (f *fakeAuthorityClient) AbortRoute(context.Context, PendingRouteToken) error {
	*f.calls = append(*f.calls, "authority.abort")
	return nil
}

func (f *fakeAuthorityClient) EnqueueUnregister(_ context.Context, identity RouteIdentity, ownerSeq uint64) {
	*f.calls = append(*f.calls, "authority.enqueue_unregister")
	f.unregisteredIdentity = identity
	f.unregisteredSeq = ownerSeq
}

func (f *fakeAuthorityClient) EndpointsByUID(context.Context, string) ([]Route, error) {
	*f.calls = append(*f.calls, "authority.endpoints_by_uid")
	return f.endpoints, f.endpointsErr
}

type fakeOwnerActionClient struct {
	calls *[]string
	local *fakeLocalRegistry
}

func (f *fakeOwnerActionClient) ApplyRouteAction(_ context.Context, action RouteAction) error {
	*f.calls = append(*f.calls, "owner.apply_action")
	if f.local == nil {
		return nil
	}
	session, ok := f.local.pending[action.SessionID]
	route := session.Route
	if !ok || route.UID != action.UID || route.OwnerNodeID != action.OwnerNodeID || route.OwnerBootID != action.OwnerBootID {
		return nil
	}
	if session.Session != nil {
		if err := session.Session.CloseSession(action.Reason); err != nil {
			return err
		}
	}
	f.local.MarkClosingAndUnregister(action.SessionID)
	return nil
}

type fakeSessionHandle struct {
	err error
}

func (h fakeSessionHandle) WriteDelivery(any) error { return h.err }

func (h fakeSessionHandle) CloseSession(string) error { return h.err }

type fakeOnlineStatusObserver struct {
	calls  *[]string
	events []OnlineStatusEvent
	err    error
}

func (f *fakeOnlineStatusObserver) ObserveOnlineStatus(_ context.Context, event OnlineStatusEvent) error {
	*f.calls = append(*f.calls, "observer.online_status")
	f.events = append(f.events, event)
	return f.err
}
