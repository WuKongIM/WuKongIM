package app

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/stretchr/testify/require"
)

type stubPresenceTouchLocal struct {
	chunks   [][]online.OwnerRoute
	requeued []online.OwnerRoute
}

func (s *stubPresenceTouchLocal) DrainTouched(limit int) []online.OwnerRoute {
	if len(s.chunks) == 0 {
		return nil
	}
	chunk := s.chunks[0]
	if len(chunk) <= limit {
		s.chunks = s.chunks[1:]
		return chunk
	}
	s.chunks[0] = chunk[limit:]
	return chunk[:limit]
}

func (s *stubPresenceTouchLocal) RequeueTouched(routes []online.OwnerRoute) {
	s.requeued = append(s.requeued, routes...)
}

type stubPresenceTouchAuthority struct {
	resolveFn func(ctx context.Context, uids []string) []presence.RouteTargetResult
	touchFn   func(ctx context.Context, target presence.RouteTarget, routes []presence.Route) error
}

func (s *stubPresenceTouchAuthority) ResolveRouteTargets(ctx context.Context, uids []string) []presence.RouteTargetResult {
	return s.resolveFn(ctx, uids)
}

func (s *stubPresenceTouchAuthority) TouchRoutesTo(ctx context.Context, target presence.RouteTarget, routes []presence.Route) error {
	return s.touchFn(ctx, target, routes)
}

func TestPresenceTouchWorkerFlushFailureModes(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		local := &stubPresenceTouchLocal{}
		resolveCalls := 0
		auth := &stubPresenceTouchAuthority{
			resolveFn: func(_ context.Context, _ []string) []presence.RouteTargetResult {
				resolveCalls++
				return nil
			},
			touchFn: func(_ context.Context, _ presence.RouteTarget, _ []presence.Route) error {
				return nil
			},
		}
		worker := newPresenceTouchWorker(presenceTouchWorkerOptions{
			Local:     local,
			Authority: auth,
			BatchSize: 64,
		})
		worker.flushOnce(context.Background(), time.Unix(100, 0))
		require.Zero(t, resolveCalls)
		require.Empty(t, local.requeued)
	})

	t.Run("duplicate_uids_and_partial_resolve_and_touch_failure", func(t *testing.T) {
		chunk := []online.OwnerRoute{
			{UID: "u1", HashSlot: 1, SessionID: 1, OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 1, LastActivityUnix: 100},
			{UID: "u1", HashSlot: 1, SessionID: 2, OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 2, LastActivityUnix: 100},
			{UID: "u-fail", HashSlot: 2, SessionID: 3, OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 3, LastActivityUnix: 100},
			{UID: "u-touch-err", HashSlot: 3, SessionID: 4, OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 4, LastActivityUnix: 100},
			{UID: "u-missing", HashSlot: 4, SessionID: 5, OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 5, LastActivityUnix: 100},
		}
		local := &stubPresenceTouchLocal{chunks: [][]online.OwnerRoute{chunk}}
		var resolvedUIDs []string
		touchedBySlot := map[uint16][]uint64{}
		auth := &stubPresenceTouchAuthority{
			resolveFn: func(_ context.Context, uids []string) []presence.RouteTargetResult {
				resolvedUIDs = append([]string(nil), uids...)
				// Return 3 results for 4 unique UIDs to test missing-result handling too.
				return []presence.RouteTargetResult{
					{Target: presence.RouteTarget{HashSlot: 1, SlotID: 1, LeaderNodeID: 1, RouteRevision: 1}},
					{Err: errors.New("route not ready")},
					{Target: presence.RouteTarget{HashSlot: 3, SlotID: 3, LeaderNodeID: 2, RouteRevision: 1}},
				}
			},
			touchFn: func(_ context.Context, target presence.RouteTarget, routes []presence.Route) error {
				if target.HashSlot == 3 {
					return errors.New("remote touch failed")
				}
				for _, r := range routes {
					touchedBySlot[target.HashSlot] = append(touchedBySlot[target.HashSlot], r.SessionID)
				}
				return nil
			},
		}
		worker := newPresenceTouchWorker(presenceTouchWorkerOptions{
			Local:     local,
			Authority: auth,
			BatchSize: 64,
		})
		worker.flushOnce(context.Background(), time.Unix(100, 0))

		require.Equal(t, []string{"u1", "u-fail", "u-touch-err", "u-missing"}, resolvedUIDs)
		require.Equal(t, []uint64{1, 2}, touchedBySlot[1])
		requeuedIDs := make([]uint64, 0, len(local.requeued))
		for _, r := range local.requeued {
			requeuedIDs = append(requeuedIDs, r.SessionID)
		}
		require.ElementsMatch(t, []uint64{3, 4, 5}, requeuedIDs)
	})

	t.Run("distinct_targets_same_hash_slot_not_merged", func(t *testing.T) {
		chunk := []online.OwnerRoute{
			{UID: "u-a", HashSlot: 5, SessionID: 11, OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 1, LastActivityUnix: 100},
			{UID: "u-b", HashSlot: 5, SessionID: 12, OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 2, LastActivityUnix: 100},
		}
		local := &stubPresenceTouchLocal{chunks: [][]online.OwnerRoute{chunk}}
		var targets []presence.RouteTarget
		var counts []int
		auth := &stubPresenceTouchAuthority{
			resolveFn: func(_ context.Context, uids []string) []presence.RouteTargetResult {
				return []presence.RouteTargetResult{
					{Target: presence.RouteTarget{HashSlot: 5, SlotID: 1, LeaderNodeID: 1, RouteRevision: 1}},
					{Target: presence.RouteTarget{HashSlot: 5, SlotID: 1, LeaderNodeID: 2, RouteRevision: 2}},
				}
			},
			touchFn: func(_ context.Context, target presence.RouteTarget, routes []presence.Route) error {
				targets = append(targets, target)
				counts = append(counts, len(routes))
				return nil
			},
		}
		worker := newPresenceTouchWorker(presenceTouchWorkerOptions{
			Local:     local,
			Authority: auth,
			BatchSize: 64,
		})
		worker.flushOnce(context.Background(), time.Unix(100, 0))

		require.Len(t, targets, 2)
		require.Equal(t, []int{1, 1}, counts)
		require.Empty(t, local.requeued)
	})

	t.Run("context_cancel_mid_groups_requeues_unsent", func(t *testing.T) {
		chunk := []online.OwnerRoute{
			{UID: "u1", HashSlot: 1, SessionID: 1, OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 1, LastActivityUnix: 100},
			{UID: "u2", HashSlot: 2, SessionID: 2, OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 2, LastActivityUnix: 100},
			{UID: "u3", HashSlot: 3, SessionID: 3, OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 3, LastActivityUnix: 100},
		}
		local := &stubPresenceTouchLocal{chunks: [][]online.OwnerRoute{chunk}}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		auth := &stubPresenceTouchAuthority{
			resolveFn: func(_ context.Context, uids []string) []presence.RouteTargetResult {
				out := make([]presence.RouteTargetResult, len(uids))
				for i := range uids {
					out[i] = presence.RouteTargetResult{
						Target: presence.RouteTarget{HashSlot: uint16(i + 1), SlotID: uint32(i + 1), LeaderNodeID: 1, RouteRevision: 1},
					}
				}
				return out
			},
			touchFn: func(_ context.Context, target presence.RouteTarget, _ []presence.Route) error {
				cancel()
				return nil
			},
		}
		worker := newPresenceTouchWorker(presenceTouchWorkerOptions{
			Local:     local,
			Authority: auth,
			BatchSize: 64,
		})
		worker.flushOnce(ctx, time.Unix(100, 0))
		require.Len(t, local.requeued, 2)
	})
}

type benchTouchLocal struct {
	chunk []online.OwnerRoute
	sent  bool
}

func (b *benchTouchLocal) DrainTouched(limit int) []online.OwnerRoute {
	if b.sent || len(b.chunk) == 0 {
		return nil
	}
	b.sent = true
	if len(b.chunk) > limit {
		return b.chunk[:limit]
	}
	return b.chunk
}

func (b *benchTouchLocal) RequeueTouched([]online.OwnerRoute) {}

type benchTouchAuthority struct {
	results []presence.RouteTargetResult
}

func (b *benchTouchAuthority) ResolveRouteTargets(_ context.Context, uids []string) []presence.RouteTargetResult {
	return b.results[:len(uids)]
}

func (b *benchTouchAuthority) TouchRoutesTo(_ context.Context, _ presence.RouteTarget, _ []presence.Route) error {
	return nil
}

func BenchmarkPresenceTouchWorkerFlush(b *testing.B) {
	b.Run("empty", func(b *testing.B) {
		reg := online.NewRegistry(online.RegistryOptions{ShardCount: 32})
		auth := &benchTouchAuthority{}
		worker := newPresenceTouchWorker(presenceTouchWorkerOptions{
			Local:     reg,
			Authority: auth,
			BatchSize: 512,
		})
		ctx := context.Background()
		now := time.Unix(1_000, 0)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			worker.flushOnce(ctx, now)
		}
	})

	b.Run("unique_512_across_221_slots", func(b *testing.B) {
		const (
			count     = 512
			slotCount = 221
		)
		chunk := make([]online.OwnerRoute, count)
		results := make([]presence.RouteTargetResult, count)
		for i := 0; i < count; i++ {
			slot := uint16(i % slotCount)
			chunk[i] = online.OwnerRoute{
				UID:              "bench-uid-" + strconv.Itoa(i),
				HashSlot:         slot,
				OwnerNodeID:      1,
				OwnerBootID:      1,
				OwnerSeq:         uint64(i + 1),
				SessionID:        uint64(i + 1),
				DeviceID:         "dev-1",
				DeviceFlag:       1,
				DeviceLevel:      1,
				Listener:         "tcp",
				ConnectedUnix:    1_000,
				LastActivityUnix: 1_001,
			}
			results[i] = presence.RouteTargetResult{
				Target: presence.RouteTarget{
					HashSlot:       slot,
					SlotID:         uint32(slot%10 + 1),
					LeaderNodeID:   uint64(slot%3 + 1),
					LeaderTerm:     11,
					ConfigEpoch:    7,
					RouteRevision:  19,
					AuthorityEpoch: 23,
				},
			}
		}
		local := &benchTouchLocal{chunk: chunk}
		auth := &benchTouchAuthority{results: results}
		worker := newPresenceTouchWorker(presenceTouchWorkerOptions{
			Local:             local,
			Authority:         auth,
			BatchSize:         512,
			MaxRoutesPerFlush: 512,
		})
		ctx := context.Background()
		now := time.Unix(1_001, 0)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			local.sent = false
			worker.flushOnce(ctx, now)
		}
	})

	b.Run("duplicate_uids_512", func(b *testing.B) {
		const (
			count     = 512
			uniqueUID = 256
			slotCount = 128
		)
		chunk := make([]online.OwnerRoute, count)
		results := make([]presence.RouteTargetResult, uniqueUID)
		for i := 0; i < count; i++ {
			uidIdx := i % uniqueUID
			slot := uint16(uidIdx % slotCount)
			chunk[i] = online.OwnerRoute{
				UID:              "bench-uid-" + strconv.Itoa(uidIdx),
				HashSlot:         slot,
				OwnerNodeID:      1,
				OwnerBootID:      1,
				OwnerSeq:         uint64(i + 1),
				SessionID:        uint64(i + 1),
				DeviceID:         "dev-" + strconv.Itoa(i/uniqueUID),
				DeviceFlag:       uint8(i/uniqueUID + 1),
				DeviceLevel:      1,
				Listener:         "tcp",
				ConnectedUnix:    1_000,
				LastActivityUnix: 1_001,
			}
			if i < uniqueUID {
				results[i] = presence.RouteTargetResult{
					Target: presence.RouteTarget{
						HashSlot:       slot,
						SlotID:         uint32(slot%10 + 1),
						LeaderNodeID:   uint64(slot%3 + 1),
						LeaderTerm:     11,
						ConfigEpoch:    7,
						RouteRevision:  19,
						AuthorityEpoch: 23,
					},
				}
			}
		}
		local := &benchTouchLocal{chunk: chunk}
		auth := &benchTouchAuthority{results: results}
		worker := newPresenceTouchWorker(presenceTouchWorkerOptions{
			Local:             local,
			Authority:         auth,
			BatchSize:         512,
			MaxRoutesPerFlush: 512,
		})
		ctx := context.Background()
		now := time.Unix(1_001, 0)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			local.sent = false
			worker.flushOnce(ctx, now)
		}
	})
}
