package presence

import (
	"strconv"
	"testing"
	"time"
)

func TestDirectoryTouchRoutesInPlaceAndExpiryConsistency(t *testing.T) {
	dir := NewDirectory(DirectoryOptions{LocalNodeID: 1, ShardCount: 4})
	target := RouteTarget{
		HashSlot:       7,
		SlotID:         1,
		LeaderNodeID:   1,
		LeaderTerm:     2,
		ConfigEpoch:    3,
		RouteRevision:  4,
		AuthorityEpoch: 5,
	}
	dir.BecomeAuthority(target)

	base := Route{
		UID:           "user-1",
		OwnerNodeID:   2,
		OwnerBootID:   10,
		OwnerSeq:      1,
		SessionID:     100,
		DeviceID:      "dev-a",
		DeviceFlag:    1,
		DeviceLevel:   deviceLevelMaster,
		Listener:      "tcp",
		ConnectedUnix: 100,
		LastSeenUnix:  100,
	}
	res, err := dir.RegisterRoute(target, base)
	if err != nil {
		t.Fatalf("RegisterRoute() error = %v", err)
	}
	if res.PendingToken != "" {
		t.Fatalf("RegisterRoute() pending token = %q, want empty", res.PendingToken)
	}

	// Same-second touch must keep route active and expiry intact.
	if err := dir.TouchRoutes(target, []Route{base}); err != nil {
		t.Fatalf("same-second TouchRoutes() error = %v", err)
	}
	if got := dir.ExpireRoutesDetailed(time.Unix(105, 0), 5*time.Second); got.Expired != 0 {
		t.Fatalf("same-second ExpireRoutesDetailed(105) expired = %d, want 0", got.Expired)
	}

	// Advancing-second touch must move the route out of the old expiry bucket.
	advanced := base
	advanced.LastSeenUnix = 110
	if err := dir.TouchRoutes(target, []Route{advanced}); err != nil {
		t.Fatalf("advancing TouchRoutes() error = %v", err)
	}
	if got := dir.ExpireRoutesDetailed(time.Unix(108, 0), 5*time.Second); got.Expired != 0 || got.IndexBuckets != 1 || got.IndexRoutes != 1 {
		t.Fatalf("ExpireRoutesDetailed(108) = %+v, want expired=0 buckets=1 routes=1", got)
	}

	// Regressing LastSeenUnix must clamp to existing LastSeenUnix.
	regressed := base
	regressed.LastSeenUnix = 102
	if err := dir.TouchRoutes(target, []Route{regressed}); err != nil {
		t.Fatalf("regressing TouchRoutes() error = %v", err)
	}
	routes, err := dir.EndpointsByUID(target, base.UID)
	if err != nil {
		t.Fatalf("EndpointsByUID() error = %v", err)
	}
	if len(routes) != 1 || routes[0].LastSeenUnix != 110 {
		t.Fatalf("routes after regressed touch = %+v, want single route with LastSeenUnix=110", routes)
	}

	// Expiry past the moved deadline removes the route cleanly.
	if got := dir.ExpireRoutesDetailed(time.Unix(116, 0), 5*time.Second); got.Expired != 1 || got.IndexRoutes != 0 || got.IndexBuckets != 0 {
		t.Fatalf("ExpireRoutesDetailed(116) = %+v, want expired=1 routes=0 buckets=0", got)
	}

	// Touch after expiry recreates when there is no conflict.
	recreated := base
	recreated.LastSeenUnix = 120
	if err := dir.TouchRoutes(target, []Route{recreated}); err != nil {
		t.Fatalf("recreate TouchRoutes() error = %v", err)
	}
	routes, err = dir.EndpointsByUID(target, base.UID)
	if err != nil {
		t.Fatalf("EndpointsByUID() after recreate error = %v", err)
	}
	if len(routes) != 1 || routes[0].LastSeenUnix != 120 {
		t.Fatalf("routes after recreate = %+v, want LastSeenUnix=120", routes)
	}

	// Expire again, register a conflicting replacement, and verify stale touch cannot resurrect.
	if got := dir.ExpireRoutesDetailed(time.Unix(126, 0), 5*time.Second); got.Expired != 1 {
		t.Fatalf("ExpireRoutesDetailed(126) expired = %d, want 1", got.Expired)
	}
	replacement := base
	replacement.SessionID = 200
	replacement.OwnerSeq = 2
	replacement.DeviceID = "dev-b"
	replacement.ConnectedUnix = 127
	replacement.LastSeenUnix = 127
	if _, err := dir.RegisterRoute(target, replacement); err != nil {
		t.Fatalf("RegisterRoute(replacement) error = %v", err)
	}
	resurrect := base
	resurrect.LastSeenUnix = 128
	if err := dir.TouchRoutes(target, []Route{resurrect}); err != nil {
		t.Fatalf("conflicting TouchRoutes() error = %v", err)
	}
	routes, err = dir.EndpointsByUID(target, base.UID)
	if err != nil {
		t.Fatalf("EndpointsByUID() after conflict error = %v", err)
	}
	if len(routes) != 1 || routes[0].SessionID != replacement.SessionID {
		t.Fatalf("routes after conflicting resurrect = %+v, want only replacement session %d", routes, replacement.SessionID)
	}
}

func TestDirectoryExpireRoutesInvalidatesLegacyRecoveryProof(t *testing.T) {
	dir := NewDirectory(DirectoryOptions{LocalNodeID: 1, ShardCount: 1, RequireRecovery: true})
	target := RouteTarget{HashSlot: 0, SlotID: 1, LeaderNodeID: 1, RouteRevision: 1}
	dir.BecomeAuthority(target)

	for i := 0; i < 64; i++ {
		uid := "uid-" + strconv.Itoa(i)
		_, err := dir.RegisterRoute(target, Route{
			UID:           uid,
			OwnerNodeID:   1,
			OwnerBootID:   1,
			OwnerSeq:      uint64(i + 1),
			SessionID:     uint64(i + 1),
			ConnectedUnix: 100,
			LastSeenUnix:  100,
		})
		if err != nil {
			t.Fatalf("RegisterRoute(%s) error = %v", uid, err)
		}
		if err := dir.InstallRecoveredRoutes(target, []string{uid}, nil); err != nil {
			t.Fatalf("InstallRecoveredRoutes(%s) error = %v", uid, err)
		}
	}

	slot := dir.shards[0].slots[0]
	beforeGen := slot.recoveryGeneration

	expired := dir.ExpireRoutesDetailed(time.Unix(106, 0), 5*time.Second)
	if expired.Expired != 64 {
		t.Fatalf("Expired = %d, want 64", expired.Expired)
	}
	if slot.recoveryGeneration == beforeGen {
		t.Fatal("recoveryGeneration did not rotate after mass expiry")
	}
	if _, err := dir.EndpointsByUID(target, "uid-0"); err != ErrRouteNotReady {
		t.Fatalf("EndpointsByUID(uid-0) after expiry error = %v, want %v", err, ErrRouteNotReady)
	}
}

func TestDirectoryRegisterMultiDeviceNoConflictAndSortedConflicts(t *testing.T) {
	dir := NewDirectory(DirectoryOptions{LocalNodeID: 1, ShardCount: 1})
	target := RouteTarget{HashSlot: 3, SlotID: 1, LeaderNodeID: 1, RouteRevision: 1}
	dir.BecomeAuthority(target)

	// Two non-conflicting slaves on different devices.
	for i := 1; i <= 2; i++ {
		res, err := dir.RegisterRoute(target, Route{
			UID:           "multi-user",
			OwnerNodeID:   1,
			OwnerBootID:   1,
			OwnerSeq:      uint64(i),
			SessionID:     uint64(100 + i),
			DeviceID:      "slave-" + strconv.Itoa(i),
			DeviceFlag:    1,
			DeviceLevel:   deviceLevelSlave,
			ConnectedUnix: 100,
		})
		if err != nil || res.PendingToken != "" {
			t.Fatalf("RegisterRoute(slave-%d) = (%+v, %v), want active without pending", i, res, err)
		}
	}

	// Master on same device flag conflicts with both slaves and produces deterministic sorted actions.
	res, err := dir.RegisterRoute(target, Route{
		UID:           "multi-user",
		OwnerNodeID:   1,
		OwnerBootID:   1,
		OwnerSeq:      3,
		SessionID:     200,
		DeviceID:      "master-1",
		DeviceFlag:    1,
		DeviceLevel:   deviceLevelMaster,
		ConnectedUnix: 101,
	})
	if err != nil {
		t.Fatalf("RegisterRoute(master) error = %v", err)
	}
	if res.PendingToken == "" || len(res.Actions) != 2 {
		t.Fatalf("RegisterRoute(master) = %+v, want pending token and 2 actions", res)
	}
	if res.Actions[0].SessionID != 101 || res.Actions[1].SessionID != 102 {
		t.Fatalf("Actions session order = [%d, %d], want [101, 102]", res.Actions[0].SessionID, res.Actions[1].SessionID)
	}
}

func benchmarkTouchDirectory(routeCount int, batchSize int) (*Directory, RouteTarget, []Route) {
	dir := NewDirectory(DirectoryOptions{LocalNodeID: 1, ShardCount: 32})
	target := RouteTarget{
		HashSlot:       0,
		SlotID:         1,
		LeaderNodeID:   1,
		LeaderTerm:     1,
		ConfigEpoch:    1,
		RouteRevision:  1,
		AuthorityEpoch: 1,
	}
	dir.BecomeAuthority(target)
	batch := make([]Route, 0, batchSize)
	for i := 0; i < routeCount; i++ {
		route := Route{
			UID:           "bench-user-" + strconv.Itoa(i),
			OwnerNodeID:   uint64(i%3 + 1),
			OwnerBootID:   1,
			OwnerSeq:      1,
			SessionID:     uint64(i + 1),
			DeviceID:      "dev-1",
			DeviceFlag:    1,
			DeviceLevel:   deviceLevelMaster,
			Listener:      "tcp",
			ConnectedUnix: 1_000,
			LastSeenUnix:  1_000,
		}
		if _, err := dir.RegisterRoute(target, route); err != nil {
			panic(err)
		}
		if i < batchSize {
			batch = append(batch, route)
		}
	}
	return dir, target, batch
}

func BenchmarkDirectoryTouchRoutes(b *testing.B) {
	const (
		activeRoutes = 10_000
		batchSize    = 256
	)
	b.Run("same_second_256", func(b *testing.B) {
		dir, target, batch := benchmarkTouchDirectory(activeRoutes, batchSize)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := dir.TouchRoutes(target, batch); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("advancing_second_256", func(b *testing.B) {
		dir, target, batch := benchmarkTouchDirectory(activeRoutes, batchSize)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			ts := int64(1_001 + i)
			for j := range batch {
				batch[j].LastSeenUnix = ts
			}
			if err := dir.TouchRoutes(target, batch); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("full_generation_advancing_256", func(b *testing.B) {
		dir := NewDirectory(DirectoryOptions{LocalNodeID: 1, ShardCount: 32, RequireRecovery: true})
		target := RouteTarget{
			HashSlot:       0,
			SlotID:         1,
			LeaderNodeID:   1,
			LeaderTerm:     1,
			ConfigEpoch:    1,
			RouteRevision:  1,
			AuthorityEpoch: 1,
		}
		claim := GenerationClaim{
			Target:           target,
			OwnerSetEpoch:    1,
			ServingBoot:      1,
			Generation:       1,
			AppliedRaftIndex: 1,
		}
		owners := []OwnerCut{
			{NodeID: 1, BootID: 1, Cut: 100_000},
			{NodeID: 2, BootID: 1, Cut: 100_000},
			{NodeID: 3, BootID: 1, Cut: 100_000},
		}
		dir.BecomeAuthority(target)
		if err := dir.BeginGeneration(claim, owners); err != nil {
			b.Fatal(err)
		}
		for _, owner := range owners {
			if err := dir.InstallSlotPage(SlotPage{Claim: claim, Owner: owner, Sequence: 1, Exhausted: true}); err != nil {
				b.Fatal(err)
			}
			if err := dir.EndGenerationOwner(SlotEnd{Claim: claim, Owner: owner, Sequence: 1}); err != nil {
				b.Fatal(err)
			}
		}
		if err := dir.CompleteGeneration(claim); err != nil {
			b.Fatal(err)
		}
		batch := make([]Route, 0, batchSize)
		for i := 0; i < activeRoutes; i++ {
			route := Route{
				UID:           "bench-user-" + strconv.Itoa(i),
				OwnerNodeID:   uint64(i%3 + 1),
				OwnerBootID:   1,
				OwnerSeq:      uint64(i + 1),
				SessionID:     uint64(i + 1),
				DeviceID:      "dev-1",
				DeviceFlag:    1,
				DeviceLevel:   deviceLevelMaster,
				Listener:      "tcp",
				ConnectedUnix: 1_000,
				LastSeenUnix:  1_000,
			}
			if _, err := dir.RegisterRouteWithReceipt(claim, route); err != nil {
				b.Fatal(err)
			}
			if i < batchSize {
				batch = append(batch, route)
			}
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			ts := int64(1_001 + i)
			for j := range batch {
				batch[j].LastSeenUnix = ts
			}
			if err := dir.TouchRoutesWithClaim(claim, batch); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkDirectoryRegisterNonConflictingMultiDevice(b *testing.B) {
	dir := NewDirectory(DirectoryOptions{LocalNodeID: 1, ShardCount: 32})
	target := RouteTarget{HashSlot: 0, SlotID: 1, LeaderNodeID: 1, RouteRevision: 1}
	dir.BecomeAuthority(target)
	if _, err := dir.RegisterRoute(target, Route{
		UID:           "hot-uid",
		OwnerNodeID:   1,
		OwnerBootID:   1,
		OwnerSeq:      1,
		SessionID:     1,
		DeviceID:      "web-1",
		DeviceFlag:    2,
		DeviceLevel:   deviceLevelMaster,
		ConnectedUnix: 1_000,
	}); err != nil {
		b.Fatal(err)
	}
	incoming := Route{
		UID:           "hot-uid",
		OwnerNodeID:   1,
		OwnerBootID:   1,
		OwnerSeq:      2,
		SessionID:     2,
		DeviceID:      "app-1",
		DeviceFlag:    1,
		DeviceLevel:   deviceLevelMaster,
		ConnectedUnix: 1_000,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		incoming.OwnerSeq = uint64(i + 2)
		if _, err := dir.RegisterRoute(target, incoming); err != nil {
			b.Fatal(err)
		}
	}
}
