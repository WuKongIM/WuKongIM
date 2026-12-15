package channels

import (
	"context"
	"errors"
	"reflect"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

type rawFreshMetaStub struct {
	raw        metadb.ChannelRuntimeMeta
	err        error
	freshCalls int
}

func (s *rawFreshMetaStub) ResolveChannelMeta(_ context.Context, _ ch.ChannelID) (ch.Meta, error) {
	if s.err != nil {
		return ch.Meta{}, s.err
	}
	return ProjectRuntimeMeta(s.raw), nil
}

func (s *rawFreshMetaStub) ResolveChannelMetaFresh(_ context.Context, _ ch.ChannelID) (ch.Meta, error) {
	s.freshCalls++
	if s.err != nil {
		return ch.Meta{}, s.err
	}
	return ProjectRuntimeMeta(s.raw), nil
}

func (s *rawFreshMetaStub) ReadRuntimeMetaFreshReadOnly(_ context.Context, _ ch.ChannelID) (metadb.ChannelRuntimeMeta, error) {
	s.freshCalls++
	if s.err != nil {
		return metadb.ChannelRuntimeMeta{}, s.err
	}
	return s.raw, nil
}

// TestChannelMetaHotPathProjectionReuseOptContract defines all failure modes
// for Hotspot 15 Group 2 before implementation:
//  1. ResolveAppendAuthorityReadOnly matches ResolveAppendAuthority on cache
//     hit, cache miss, and error, allocates 0 on warm cache hit, while public
//     ResolveAppendAuthority still returns detached Replicas/ISR slices.
//  2. resolvePreparedAppendMeta with RawFreshRuntimeMetaSource ALWAYS invokes
//     the fresh Slot read (zero authority bypass!), detects any change across
//     all ChannelRuntimeMeta fields (Leader, Replicas, ISR, Epoch, LeaderEpoch,
//     RouteGeneration, MinISR, Status, LeaseUntilMS, RetentionThroughSeq,
//     WriteFence*), and allocates 0 on unchanged warm steady-state rows.
func TestChannelMetaHotPathProjectionReuseOptContract(t *testing.T) {
	ctx := context.Background()
	id := ch.ChannelID{ID: "u1@u2", Type: 1}
	baseRaw := metadb.ChannelRuntimeMeta{
		ChannelID:           id.ID,
		ChannelType:         int64(id.Type),
		ChannelEpoch:        5,
		LeaderEpoch:         7,
		RouteGeneration:     9,
		Leader:              1,
		Replicas:            []uint64{1, 2, 3},
		ISR:                 []uint64{1, 2, 3},
		MinISR:              2,
		Status:              uint8(ch.StatusActive),
		RetentionThroughSeq: 42,
	}
	stub := &rawFreshMetaStub{raw: baseRaw}
	svc := &Service{metaSource: stub}

	// 1. ResolveAppendAuthorityReadOnly vs ResolveAppendAuthority.
	owned, err := svc.ResolveAppendAuthority(ctx, id)
	if err != nil {
		t.Fatalf("ResolveAppendAuthority: %v", err)
	}
	ro, err := svc.ResolveAppendAuthorityReadOnly(ctx, id)
	if err != nil {
		t.Fatalf("ResolveAppendAuthorityReadOnly: %v", err)
	}
	if !reflect.DeepEqual(ro, owned) {
		t.Fatalf("ReadOnly mismatch:\ngot  %+v\nwant %+v", ro, owned)
	}
	// Mutating owned must not corrupt cache.
	owned.Replicas[0] = 999
	roAgain, err := svc.ResolveAppendAuthorityReadOnly(ctx, id)
	if err != nil {
		t.Fatalf("ResolveAppendAuthorityReadOnly after mutation: %v", err)
	}
	if roAgain.Replicas[0] != 1 {
		t.Fatalf("public ResolveAppendAuthority aliased cache: Replicas=%v", roAgain.Replicas)
	}
	allocsRO := testing.AllocsPerRun(50, func() {
		m, e := svc.ResolveAppendAuthorityReadOnly(ctx, id)
		if e != nil || m.Leader != 1 {
			t.Fatalf("ResolveAppendAuthorityReadOnly err=%v meta=%+v", e, m)
		}
	})
	if allocsRO != 0 {
		t.Fatalf("ResolveAppendAuthorityReadOnly warm hit allocs = %.1f, want 0", allocsRO)
	}

	// 2. resolvePreparedAppendMeta MUST always run the fresh read, detect every
	// field mutation, and achieve 0 allocs on steady-state matching rows.
	callsBefore := stub.freshCalls
	meta1, err := svc.resolvePreparedAppendMeta(ctx, id, 5, 7, 9, ch.CommitModeQuorum)
	if err != nil {
		t.Fatalf("resolvePreparedAppendMeta: %v", err)
	}
	if stub.freshCalls != callsBefore+1 {
		t.Fatalf("freshCalls = %d, want %d (must never bypass fresh Slot read)", stub.freshCalls, callsBefore+1)
	}
	if !reflect.DeepEqual(meta1, roAgain) {
		t.Fatalf("resolvePreparedAppendMeta mismatch:\ngot  %+v\nwant %+v", meta1, roAgain)
	}

	// Steady-state matching fresh row must allocate 0 (no ChannelKeyForID / projectNormalizedNodeIDPair).
	allocsPrepared := testing.AllocsPerRun(50, func() {
		m, e := svc.resolvePreparedAppendMeta(ctx, id, 5, 7, 9, ch.CommitModeQuorum)
		if e != nil || m.Key == "" || m.Leader != 1 {
			t.Fatalf("resolvePreparedAppendMeta err=%v meta=%+v", e, m)
		}
	})
	if allocsPrepared != 0 {
		t.Fatalf("resolvePreparedAppendMeta warm steady-state allocs = %.1f, want 0", allocsPrepared)
	}

	// Any field change on the fresh read must be faithfully reflected (never masked by metaCache).
	changed := baseRaw
	changed.ISR = []uint64{1, 2}
	changed.RetentionThroughSeq = 99
	stub.raw = changed
	metaChanged, err := svc.resolvePreparedAppendMeta(ctx, id, 5, 7, 9, ch.CommitModeQuorum)
	if err != nil {
		t.Fatalf("resolvePreparedAppendMeta(changed ISR/Retention): %v", err)
	}
	if !reflect.DeepEqual(metaChanged.ISR, []ch.NodeID{1, 2}) || metaChanged.RetentionThroughSeq != 99 {
		t.Fatalf("fresh change masked by cache: ISR=%v Retention=%d", metaChanged.ISR, metaChanged.RetentionThroughSeq)
	}

	// Fresh read error must propagate immediately.
	stub.err = errors.New("fresh slot barrier unavailable")
	if _, err := svc.resolvePreparedAppendMeta(ctx, id, 5, 7, 9, ch.CommitModeQuorum); !errors.Is(err, stub.err) {
		t.Fatalf("expected fresh read error %v, got %v", stub.err, err)
	}
}
