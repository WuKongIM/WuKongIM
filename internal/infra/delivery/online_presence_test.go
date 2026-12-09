package delivery

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	presenceusecase "github.com/WuKongIM/WuKongIM/internal/usecase/presence"
)

func TestPresenceResolverPreservesExactTargetsAndAlignedResults(t *testing.T) {
	first := authority.Target{
		HashSlot: 1, SlotID: 11, LeaderNodeID: 10, LeaderTerm: 101,
		ConfigEpoch: 1001, RouteRevision: 100, AuthorityEpoch: 1000,
	}
	second := authority.Target{
		HashSlot: 2, SlotID: 22, LeaderNodeID: 20, LeaderTerm: 202,
		ConfigEpoch: 2002, RouteRevision: 200, AuthorityEpoch: 2000,
	}
	fake := &targetedPresenceAuthorityForOnlineDeliveryTest{
		results: []presenceusecase.EndpointLookupResult{{
			Routes: []presenceusecase.Route{{
				UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, OwnerSeq: 5,
				SessionID: 6, DeviceID: "d1", DeviceFlag: 1, DeviceLevel: 2,
			}},
		}},
	}
	resolver := NewPresenceResolver(presenceusecase.New(presenceusecase.Options{Authority: fake}))

	got := resolver.EndpointsByTargets(context.Background(), []onlinedelivery.RecipientTargetBatch{
		{Target: first, Recipients: []channelappendcontract.Recipient{{UID: "u1"}}},
		{Target: second, Recipients: []channelappendcontract.Recipient{{UID: "u2"}}},
	})

	if len(got) != 2 || got[0].Err != nil || !errors.Is(got[1].Err, runtimedelivery.ErrPresenceResultMissing) {
		t.Fatalf("target results = %#v, want first success and aligned missing second result", got)
	}
	wantRoutes := []onlinedelivery.Route{{
		UID: "u1", OwnerNodeID: 3, OwnerBootID: 4, OwnerSeq: 5,
		SessionID: 6, DeviceID: "d1", DeviceFlag: 1, DeviceLevel: 2,
	}}
	if !reflect.DeepEqual(got[0].Routes, wantRoutes) {
		t.Fatalf("first routes = %#v, want %#v", got[0].Routes, wantRoutes)
	}
	wantGroups := []presenceusecase.EndpointLookupGroup{
		{Target: presenceTargetFromOnlineDeliveryTarget(first), UIDs: []string{"u1"}},
		{Target: presenceTargetFromOnlineDeliveryTarget(second), UIDs: []string{"u2"}},
	}
	if !reflect.DeepEqual(fake.groups, wantGroups) {
		t.Fatalf("presence groups = %#v, want exact targets %#v", fake.groups, wantGroups)
	}
	if fake.legacyCalls != 0 {
		t.Fatalf("legacy endpoint calls = %d, want 0", fake.legacyCalls)
	}
}

type targetedPresenceAuthorityForOnlineDeliveryTest struct {
	groups      []presenceusecase.EndpointLookupGroup
	results     []presenceusecase.EndpointLookupResult
	legacyCalls int
}

func (a *targetedPresenceAuthorityForOnlineDeliveryTest) RegisterRoute(context.Context, presenceusecase.Route) (presenceusecase.RegisterResult, error) {
	return presenceusecase.RegisterResult{}, nil
}

func (a *targetedPresenceAuthorityForOnlineDeliveryTest) CommitRoute(context.Context, presenceusecase.PendingRouteToken) error {
	return nil
}

func (a *targetedPresenceAuthorityForOnlineDeliveryTest) AbortRoute(context.Context, presenceusecase.PendingRouteToken) error {
	return nil
}

func (a *targetedPresenceAuthorityForOnlineDeliveryTest) EnqueueUnregister(context.Context, presenceusecase.RouteIdentity, uint64) {
}

func (a *targetedPresenceAuthorityForOnlineDeliveryTest) EndpointsByUID(context.Context, string) ([]presenceusecase.Route, error) {
	a.legacyCalls++
	return nil, nil
}

func (a *targetedPresenceAuthorityForOnlineDeliveryTest) EndpointsByTargets(_ context.Context, groups []presenceusecase.EndpointLookupGroup) []presenceusecase.EndpointLookupResult {
	a.groups = make([]presenceusecase.EndpointLookupGroup, len(groups))
	for i, group := range groups {
		a.groups[i] = presenceusecase.EndpointLookupGroup{Target: group.Target, UIDs: append([]string(nil), group.UIDs...)}
	}
	return append([]presenceusecase.EndpointLookupResult(nil), a.results...)
}

func TestPresenceResolverReportsUnavailableDependencyPerTarget(t *testing.T) {
	got := NewPresenceResolver(nil).EndpointsByTargets(context.Background(), []onlinedelivery.RecipientTargetBatch{
		{Recipients: []channelappendcontract.Recipient{{UID: "u1"}}},
		{Recipients: []channelappendcontract.Recipient{{UID: "u2"}}},
	})

	if len(got) != 2 {
		t.Fatalf("target results = %d, want 2", len(got))
	}
	for i := range got {
		if !errors.Is(got[i].Err, presenceusecase.ErrAuthorityUnavailable) {
			t.Fatalf("target result %d error = %v, want ErrAuthorityUnavailable", i, got[i].Err)
		}
	}
}

func TestPresenceResolverFlatSlicesPreventCrossTargetAliasing(t *testing.T) {
	first := authority.Target{HashSlot: 1, SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1, AuthorityEpoch: 1}
	second := authority.Target{HashSlot: 2, SlotID: 2, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1, AuthorityEpoch: 1}
	fake := &targetedPresenceAuthorityForOnlineDeliveryTest{
		results: []presenceusecase.EndpointLookupResult{
			{Routes: []presenceusecase.Route{{UID: "u1", OwnerNodeID: 1, SessionID: 11}}},
			{Routes: []presenceusecase.Route{{UID: "u2", OwnerNodeID: 2, SessionID: 22}}},
		},
	}
	resolver := NewPresenceResolver(presenceusecase.New(presenceusecase.Options{Authority: fake}))
	got := resolver.EndpointsByTargets(context.Background(), []onlinedelivery.RecipientTargetBatch{
		{Target: first, Recipients: []channelappendcontract.Recipient{{UID: "u1"}}},
		{Target: second, Recipients: []channelappendcontract.Recipient{{UID: "u2"}}},
	})
	if len(got) != 2 || len(got[0].Routes) != 1 || len(got[1].Routes) != 1 {
		t.Fatalf("unexpected results: %#v", got)
	}
	// Appending to got[0].Routes must never overwrite got[1].Routes.
	_ = append(got[0].Routes, onlinedelivery.Route{UID: "corrupted", SessionID: 99})
	if got[1].Routes[0].UID != "u2" || got[1].Routes[0].SessionID != 22 {
		t.Fatalf("flat backing aliased sibling target routes: %#v", got[1].Routes)
	}
}
