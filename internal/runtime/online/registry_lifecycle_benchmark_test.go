package online

import (
	"strconv"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	"github.com/stretchr/testify/require"
)

func testSlotGenerationClaim(hashSlot uint16, gen uint64) presence.GenerationClaim {
	return presence.GenerationClaim{
		Target: presence.RouteTarget{
			HashSlot:       hashSlot,
			SlotID:         1,
			LeaderNodeID:   1,
			LeaderTerm:     1,
			ConfigEpoch:    1,
			RouteRevision:  1,
			AuthorityEpoch: 1,
		},
		OwnerSetEpoch:    1,
		ServingBoot:      1,
		Generation:       gen,
		AppliedRaftIndex: 1,
	}
}

func TestRegistrySlotFastPathAndOverflowHashSlots(t *testing.T) {
	reg := NewRegistry(RegistryOptions{ShardCount: 8})
	slots := []uint16{0, 1, 127, 255, 256, 512, 65535}
	for i, hashSlot := range slots {
		sid := uint64(i + 1)
		route := OwnerRoute{
			UID:           "uid-" + strconv.Itoa(i),
			HashSlot:      hashSlot,
			OwnerNodeID:   1,
			OwnerBootID:   1,
			OwnerSeq:      sid,
			SessionID:     sid,
			ConnectedUnix: 100,
		}
		require.NoError(t, reg.RegisterPending(LocalSession{Route: route, Session: fakeSessionHandle{}}))
		require.NoError(t, reg.MarkActive(sid))

		got, ok := reg.MarkTouched(sid, 120)
		require.True(t, ok)
		require.Equal(t, int64(120), got.LastActivityUnix)

		claim := testSlotGenerationClaim(hashSlot, 1)
		cut, err := reg.BeginSlot(claim, 1, 1)
		require.NoError(t, err)
		owned, err := reg.ReadSlotPage(presence.SlotPageRequest{
			Claim:    claim,
			Owner:    cut,
			Sequence: 1,
			MaxRows:  16,
			MaxBytes: 64 << 10,
		})
		require.NoError(t, err)
		require.Len(t, owned.Page.Routes, 1)
		require.Equal(t, int64(120), owned.Page.Routes[0].LastSeenUnix)
		owned.Release()
	}

	drained := reg.DrainTouched(32)
	require.Len(t, drained, len(slots))
	require.Equal(t, 0, reg.Snapshot().TouchedDirty)
	require.Empty(t, reg.DrainTouched(32))

	for i, hashSlot := range slots {
		sid := uint64(i + 1)
		_, ok := reg.MarkClosingAndUnregister(sid)
		require.True(t, ok)

		claim := testSlotGenerationClaim(hashSlot, 2)
		cut, err := reg.BeginSlot(claim, 1, 1)
		require.NoError(t, err)
		owned, err := reg.ReadSlotPage(presence.SlotPageRequest{
			Claim:    claim,
			Owner:    cut,
			Sequence: 1,
			MaxRows:  16,
			MaxBytes: 64 << 10,
		})
		require.NoError(t, err)
		require.Empty(t, owned.Page.Routes)
		owned.Release()
	}
}

func TestRegistryMarkTouchedFastPathAndPartialDrainCursor(t *testing.T) {
	reg := NewRegistry(RegistryOptions{ShardCount: 1})

	// Pending session cannot be touched.
	require.NoError(t, reg.RegisterPending(LocalSession{
		Route: OwnerRoute{UID: "pending", HashSlot: 1, OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 1, SessionID: 1, ConnectedUnix: 100},
	}))
	_, ok := reg.MarkTouched(1, 101)
	require.False(t, ok)
	require.Equal(t, 0, reg.Snapshot().TouchedDirty)

	// Activate 10 sessions.
	for i := uint64(10); i < 20; i++ {
		require.NoError(t, reg.RegisterPending(LocalSession{
			Route: OwnerRoute{UID: "u-" + strconv.FormatUint(i, 10), HashSlot: uint16(i % 4), OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: i, SessionID: i, ConnectedUnix: 100},
		}))
		require.NoError(t, reg.MarkActive(i))
	}

	// Same-second touch marks dirty once and stays idempotent on repeat.
	r1, ok := reg.MarkTouched(10, 100)
	require.True(t, ok)
	require.Equal(t, int64(100), r1.LastActivityUnix)
	require.Equal(t, 1, reg.Snapshot().TouchedDirty)

	r2, ok := reg.MarkTouched(10, 99)
	require.True(t, ok)
	require.Equal(t, int64(100), r2.LastActivityUnix)
	require.Equal(t, 1, reg.Snapshot().TouchedDirty)

	// Advancing-second touch updates both shard and slot B-tree.
	r3, ok := reg.MarkTouched(10, 105)
	require.True(t, ok)
	require.Equal(t, int64(105), r3.LastActivityUnix)
	claim := testSlotGenerationClaim(10%4, 1)
	cut, err := reg.BeginSlot(claim, 1, 1)
	require.NoError(t, err)
	owned, err := reg.ReadSlotPage(presence.SlotPageRequest{
		Claim:    claim,
		Owner:    cut,
		Sequence: 1,
		MaxRows:  16,
		MaxBytes: 64 << 10,
	})
	require.NoError(t, err)
	found := false
	for _, row := range owned.Page.Routes {
		if row.SessionID == 10 {
			require.Equal(t, int64(105), row.LastSeenUnix)
			found = true
		}
	}
	owned.Release()
	require.True(t, found)

	// Touch all remaining sessions and verify partial drains + mid-queue unregister.
	for i := uint64(11); i < 20; i++ {
		_, ok := reg.MarkTouched(i, 105)
		require.True(t, ok)
	}
	require.Equal(t, 10, reg.Snapshot().TouchedDirty)

	// Unregister one dirty session before draining.
	_, ok = reg.MarkClosingAndUnregister(13)
	require.True(t, ok)
	require.Equal(t, 9, reg.Snapshot().TouchedDirty)

	seen := make(map[uint64]int)
	for {
		batch := reg.DrainTouched(3)
		if len(batch) == 0 {
			break
		}
		require.LessOrEqual(t, len(batch), 3)
		for _, r := range batch {
			seen[r.SessionID]++
		}
	}
	require.Len(t, seen, 9)
	require.NotContains(t, seen, uint64(13))
	for sid, count := range seen {
		require.Equal(t, 1, count, "session %d drained %d times", sid, count)
	}
	require.Equal(t, 0, reg.Snapshot().TouchedDirty)

	// Requeue with exact current route identities (plus closed session 13) and drain again.
	r10, ok := reg.Route(10)
	require.True(t, ok)
	r14, ok := reg.Route(14)
	require.True(t, ok)
	reg.RequeueTouched([]OwnerRoute{r10, {UID: "u-13", OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 13, SessionID: 13}, r14})
	require.Equal(t, 2, reg.Snapshot().TouchedDirty)
	requeued := reg.DrainTouched(10)
	require.Len(t, requeued, 2)
	require.Equal(t, 0, reg.Snapshot().TouchedDirty)
}

func TestRegistryConcurrentTouchDrainUnregisterReadPage(t *testing.T) {
	reg := NewRegistry(RegistryOptions{ShardCount: 16})
	const total = 256
	for i := uint64(1); i <= total; i++ {
		require.NoError(t, reg.RegisterPending(LocalSession{
			Route: OwnerRoute{
				UID:           "u-" + strconv.FormatUint(i, 10),
				HashSlot:      uint16(i % 16),
				OwnerNodeID:   1,
				OwnerBootID:   1,
				OwnerSeq:      i,
				SessionID:     i,
				ConnectedUnix: 100,
			},
		}))
		require.NoError(t, reg.MarkActive(i))
	}

	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for round := 0; round < 50; round++ {
				for sid := uint64(worker + 1); sid <= total; sid += 4 {
					ts := int64(100 + round/2)
					reg.MarkTouched(sid, ts)
				}
			}
		}(w)
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		for round := 0; round < 80; round++ {
			batch := reg.DrainTouched(32)
			if round%5 == 0 && len(batch) > 0 {
				reg.RequeueTouched(batch[:1])
			}
		}
	}()
	go func() {
		defer wg.Done()
		for round := 0; round < 32; round++ {
			slot := uint16(round % 16)
			claim := testSlotGenerationClaim(slot, uint64(round+1))
			cut, err := reg.BeginSlot(claim, 1, 1)
			if err != nil {
				continue
			}
			owned, err := reg.ReadSlotPage(presence.SlotPageRequest{
				Claim:    claim,
				Owner:    cut,
				Sequence: 1,
				MaxRows:  16,
				MaxBytes: 64 << 10,
			})
			if err == nil {
				owned.Release()
			}
		}
	}()
	wg.Wait()

	for i := uint64(1); i <= total; i += 3 {
		reg.MarkClosingAndUnregister(i)
	}
	for len(reg.DrainTouched(64)) > 0 {
	}
	require.Equal(t, 0, reg.Snapshot().TouchedDirty)
}

func benchmarkOnlineRegistry(n int) *Registry {
	reg := NewRegistry(RegistryOptions{ShardCount: 32})
	for i := 1; i <= n; i++ {
		route := OwnerRoute{
			UID:           "u-" + strconv.Itoa(i),
			HashSlot:      uint16(i % 256),
			OwnerNodeID:   1,
			OwnerBootID:   1,
			OwnerSeq:      uint64(i),
			SessionID:     uint64(i),
			ConnectedUnix: 1_000,
		}
		if err := reg.RegisterPending(LocalSession{Route: route}); err != nil {
			panic(err)
		}
		if err := reg.MarkActive(uint64(i)); err != nil {
			panic(err)
		}
	}
	return reg
}

func BenchmarkOnlineRegistryMarkTouched(b *testing.B) {
	const total = 10_000
	b.Run("same_second_already_dirty", func(b *testing.B) {
		reg := benchmarkOnlineRegistry(total)
		for i := 1; i <= total; i++ {
			reg.MarkTouched(uint64(i), 1_000)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sid := uint64(i%total + 1)
			if _, ok := reg.MarkTouched(sid, 1_000); !ok {
				b.Fatalf("MarkTouched(%d) failed", sid)
			}
		}
	})
	b.Run("same_second_fresh_dirty", func(b *testing.B) {
		reg := benchmarkOnlineRegistry(total)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sid := uint64(i%total + 1)
			if _, ok := reg.MarkTouched(sid, 1_000); !ok {
				b.Fatalf("MarkTouched(%d) failed", sid)
			}
			if (i+1)%total == 0 {
				b.StopTimer()
				for len(reg.DrainTouched(4096)) > 0 {
				}
				b.StartTimer()
			}
		}
	})
	b.Run("advancing_second", func(b *testing.B) {
		reg := benchmarkOnlineRegistry(total)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sid := uint64(i%total + 1)
			ts := int64(1_001 + i/total)
			if _, ok := reg.MarkTouched(sid, ts); !ok {
				b.Fatalf("MarkTouched(%d) failed", sid)
			}
		}
	})
}

func BenchmarkOnlineRegistryDrainTouched(b *testing.B) {
	const total = 10_000
	b.Run("empty", func(b *testing.B) {
		reg := benchmarkOnlineRegistry(total)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if got := reg.DrainTouched(512); len(got) != 0 {
				b.Fatalf("DrainTouched() = %d, want 0", len(got))
			}
		}
	})
	b.Run("dirty_512", func(b *testing.B) {
		reg := benchmarkOnlineRegistry(total)
		seed := make([]OwnerRoute, 512)
		for i := range seed {
			route, ok := reg.Route(uint64(i + 1))
			if !ok {
				b.Fatalf("Route(%d) missing", i+1)
			}
			seed[i] = route
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			reg.RequeueTouched(seed)
			b.StartTimer()
			got := reg.DrainTouched(512)
			if len(got) != 512 {
				b.Fatalf("DrainTouched(512) = %d, want 512", len(got))
			}
		}
	})
}
