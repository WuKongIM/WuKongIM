package cluster

import (
	"context"
	"errors"
	"reflect"
	"testing"

	accessnode "github.com/WuKongIM/WuKongIM/internal/access/node"
	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
)

// TestPresenceDirectoryAuthorityByteTargetsOptContract defines all failure modes
// for PresenceDirectoryAuthority.EndpointsByByteTargetsInto before implementation:
//  1. Implements accessnode.PresenceTargetBatchByteBufferAuthority.
//  2. Exact parity with EndpointsByTargetsInto on both direct Directory and
//     recovery-backed (AuthorityRecovery) directories.
//  3. Handles canceled context, nil adapter, nil directory, empty groups, and
//     buffer reuse with 0 allocs/op on proven direct lookups.
func TestPresenceDirectoryAuthorityByteTargetsOptContract(t *testing.T) {
	dir := authoritypresence.NewDirectory(authoritypresence.DirectoryOptions{LocalNodeID: 1})
	t1 := presence.RouteTarget{HashSlot: 1, SlotID: 1, LeaderNodeID: 1, LeaderTerm: 2, ConfigEpoch: 3}
	dir.BecomeAuthority(t1)
	if _, err := dir.RegisterRoute(t1, presence.Route{
		UID: "u1", OwnerNodeID: 1, OwnerBootID: 10, OwnerSeq: 1, SessionID: 11,
		DeviceID: "d1", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp", LastSeenUnix: 100,
	}); err != nil {
		t.Fatalf("RegisterRoute: %v", err)
	}
	auth := NewPresenceDirectoryAuthority(dir)
	var _ accessnode.PresenceTargetBatchByteBufferAuthority = auth

	strGroups := []presence.EndpointLookupGroup{{Target: t1, UIDs: []string{"u1", "missing"}}}
	byteGroups := []presence.EndpointLookupByteGroup{{Target: t1, UIDs: [][]byte{[]byte("u1"), []byte("missing")}}}

	want, _ := auth.EndpointsByTargetsInto(context.Background(), strGroups, nil, nil)
	dstRes := make([]presence.EndpointLookupResult, 0, 2)
	dstRoutes := make([]presence.Route, 0, 4)
	got, routes := auth.EndpointsByByteTargetsInto(context.Background(), byteGroups, dstRes, dstRoutes)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("direct byte lookup mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}

	allocs := testing.AllocsPerRun(100, func() {
		got, routes = auth.EndpointsByByteTargetsInto(context.Background(), byteGroups, dstRes[:0], routes[:0])
	})
	if allocs != 0 {
		t.Fatalf("direct PresenceDirectoryAuthority.EndpointsByByteTargetsInto allocs = %.1f, want 0", allocs)
	}

	// Recovery-backed parity.
	rec := presence.NewAuthorityRecovery(dir, noopRecoveryOwners{})
	defer func() { _ = rec.Close(context.Background()) }()
	auth.SetRecovery(rec)
	gotRec, _ := auth.EndpointsByByteTargetsInto(context.Background(), byteGroups, dstRes[:0], routes[:0])
	if !reflect.DeepEqual(gotRec, want) {
		t.Fatalf("recovery-backed byte lookup mismatch:\ngot:  %+v\nwant: %+v", gotRec, want)
	}

	// Canceled context fails closed for every group.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelRes, _ := auth.EndpointsByByteTargetsInto(canceledCtx, byteGroups, dstRes[:0], routes[:0])
	if len(cancelRes) != 1 || !errors.Is(cancelRes[0].Err, context.Canceled) {
		t.Fatalf("canceled result = %+v, want context.Canceled", cancelRes)
	}

	// Nil adapter and nil directory fail closed with ErrRouteNotReady.
	var nilAuth *PresenceDirectoryAuthority
	nilRes, _ := nilAuth.EndpointsByByteTargetsInto(context.Background(), byteGroups, nil, nil)
	if len(nilRes) != 1 || !errors.Is(nilRes[0].Err, authoritypresence.ErrRouteNotReady) {
		t.Fatalf("nil adapter result = %+v, want ErrRouteNotReady", nilRes)
	}
	emptyDirRes, _ := NewPresenceDirectoryAuthority(nil).EndpointsByByteTargetsInto(context.Background(), byteGroups, nil, nil)
	if len(emptyDirRes) != 1 || !errors.Is(emptyDirRes[0].Err, authoritypresence.ErrRouteNotReady) {
		t.Fatalf("nil directory result = %+v, want ErrRouteNotReady", emptyDirRes)
	}
}

type noopRecoveryOwners struct{}

func (noopRecoveryOwners) RecoverRoutes(context.Context, presence.RouteTarget, []string) ([]presence.Route, error) {
	return nil, nil
}
