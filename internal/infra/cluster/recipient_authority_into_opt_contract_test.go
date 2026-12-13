package cluster

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	pkgcluster "github.com/WuKongIM/WuKongIM/pkg/cluster"
	obsmetrics "github.com/WuKongIM/WuKongIM/pkg/metrics"
)

type partialIntoRecipientAuthorityNode struct {
	results    []pkgcluster.RouteAuthorityResult
	err        error
	intoCalls  atomic.Int64
	allocCalls atomic.Int64
}

func (n *partialIntoRecipientAuthorityNode) RouteKey(string) (pkgcluster.Route, error) {
	return pkgcluster.Route{}, errors.New("unexpected single RouteKey")
}

func (n *partialIntoRecipientAuthorityNode) RouteAuthoritiesPartial(keys []string) ([]pkgcluster.RouteAuthorityResult, error) {
	n.allocCalls.Add(1)
	return n.RouteAuthoritiesPartialInto(keys, nil)
}

func (n *partialIntoRecipientAuthorityNode) RouteAuthoritiesPartialInto(keys []string, dst []pkgcluster.RouteAuthorityResult) ([]pkgcluster.RouteAuthorityResult, error) {
	n.intoCalls.Add(1)
	if n.err != nil {
		return nil, n.err
	}
	if len(keys) == 0 {
		return dst[:0], nil
	}
	if cap(dst) < len(keys) {
		dst = make([]pkgcluster.RouteAuthorityResult, len(keys))
	} else {
		dst = dst[:len(keys)]
	}
	for i := range keys {
		dst[i] = n.results[i%len(n.results)]
	}
	return dst, nil
}

func TestResolveRecipientAuthoritiesIntoZeroAllocAndStaleClear(t *testing.T) {
	baseResults := make([]pkgcluster.RouteAuthorityResult, 512)
	uids512 := make([]string, 512)
	for i := range baseResults {
		uids512[i] = "u-" + strconv.Itoa(i)
		hs := uint16(i % 221)
		baseResults[i].Authority = pkgcluster.RouteAuthority{
			HashSlot: hs, SlotID: uint32(hs%10 + 1), LeaderNodeID: 1,
			LeaderTerm: 3, ConfigEpoch: 2, RouteRevision: 5, AuthorityEpoch: 7,
		}
	}
	node := &partialIntoRecipientAuthorityNode{results: baseResults}
	obs := recipientAuthorityMetricsObserver{metrics: obsmetrics.New(1, "node-1")}
	resolver := NewRecipientAuthorityResolver(node, obs)

	// Failure mode 1: stale Target/Err in dst must be cleanly overwritten on mixed success/error.
	mixedNode := &partialIntoRecipientAuthorityNode{
		results: []pkgcluster.RouteAuthorityResult{
			{Authority: baseResults[0].Authority},
			{Err: pkgcluster.ErrNoSlotLeader},
			{Authority: pkgcluster.RouteAuthority{HashSlot: 5, SlotID: 1, LeaderNodeID: 0}},
		},
	}
	mixedResolver := NewRecipientAuthorityResolver(mixedNode, nil)
	dst := []channelappend.RecipientAuthorityResult{
		{Err: errors.New("stale-err")},
		{Target: channelappend.RecipientAuthorityTarget{HashSlot: 99, LeaderNodeID: 9}},
		{Target: channelappend.RecipientAuthorityTarget{HashSlot: 88, LeaderNodeID: 8}},
	}
	got, err := mixedResolver.ResolveRecipientAuthoritiesInto(context.Background(), []string{"a", "b", "c"}, dst[:0])
	if err != nil {
		t.Fatalf("ResolveRecipientAuthoritiesInto(mixed) err = %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3", len(got))
	}
	if got[0].Err != nil || got[0].Target.LeaderNodeID != 1 {
		t.Fatalf("got[0] = %#v, want clean target with nil Err", got[0])
	}
	if !errors.Is(got[1].Err, channelappend.ErrRouteNotReady) || got[1].Target != (channelappend.RecipientAuthorityTarget{}) {
		t.Fatalf("got[1] = %#v, want zero Target and ErrRouteNotReady", got[1])
	}
	if !errors.Is(got[2].Err, channelappend.ErrRouteNotReady) || got[2].Target != (channelappend.RecipientAuthorityTarget{}) {
		t.Fatalf("got[2] = %#v, want zero Target and ErrRouteNotReady for leader=0", got[2])
	}
	if mixedNode.allocCalls.Load() != 0 || mixedNode.intoCalls.Load() != 1 {
		t.Fatalf("calls = (into:%d, alloc:%d), want (1, 0)", mixedNode.intoCalls.Load(), mixedNode.allocCalls.Load())
	}

	// Failure mode 2: small (inline <=8) and large (pooled 512) paths must allocate 0 with metrics enabled!
	uids2 := uids512[:2]
	buf2 := make([]channelappend.RecipientAuthorityResult, 0, 2)
	buf512 := make([]channelappend.RecipientAuthorityResult, 0, 512)
	// Warm up observer metric series and pool once.
	buf2, err = resolver.ResolveRecipientAuthoritiesInto(context.Background(), uids2, buf2[:0])
	if err != nil || len(buf2) != 2 {
		t.Fatalf("warmup 2 err = %v", err)
	}
	buf512, err = resolver.ResolveRecipientAuthoritiesInto(context.Background(), uids512, buf512[:0])
	if err != nil || len(buf512) != 512 {
		t.Fatalf("warmup 512 err = %v", err)
	}

	allocs2 := testing.AllocsPerRun(200, func() {
		var rerr error
		buf2, rerr = resolver.ResolveRecipientAuthoritiesInto(context.Background(), uids2, buf2[:0])
		if rerr != nil || len(buf2) != 2 {
			t.Fatalf("into(2) err = %v", rerr)
		}
	})
	if allocs2 != 0 {
		t.Fatalf("ResolveRecipientAuthoritiesInto(2) allocs/op = %.1f, want 0", allocs2)
	}

	if !raceEnabled {
		allocs512 := testing.AllocsPerRun(200, func() {
			var rerr error
			buf512, rerr = resolver.ResolveRecipientAuthoritiesInto(context.Background(), uids512, buf512[:0])
			if rerr != nil || len(buf512) != 512 {
				t.Fatalf("into(512) err = %v", rerr)
			}
		})
		if allocs512 != 0 {
			t.Fatalf("ResolveRecipientAuthoritiesInto(512) allocs/op = %.1f, want 0", allocs512)
		}
	}

	// Failure mode 3: concurrent pooled calls must be race-free.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			localBuf := make([]channelappend.RecipientAuthorityResult, 0, 512)
			for i := 0; i < 50; i++ {
				var rerr error
				localBuf, rerr = resolver.ResolveRecipientAuthoritiesInto(context.Background(), uids512, localBuf[:0])
				if rerr != nil || len(localBuf) != 512 {
					t.Errorf("concurrent into(512) err = %v", rerr)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestLargeRouteAuthorityScratchFreelistSurvivesGCAndBoundsOversized(t *testing.T) {
	baseResults := make([]pkgcluster.RouteAuthorityResult, 256)
	for i := range baseResults {
		hs := uint16(i)
		baseResults[i].Authority = pkgcluster.RouteAuthority{
			HashSlot: hs, SlotID: uint32(hs%10 + 1), LeaderNodeID: 1,
			LeaderTerm: 3, ConfigEpoch: 2, RouteRevision: 5, AuthorityEpoch: 7,
		}
	}
	uids8k := make([]string, 8192)
	for i := range uids8k {
		uids8k[i] = "u-" + strconv.Itoa(i)
	}
	node := &partialIntoRecipientAuthorityNode{results: baseResults}
	obs := recipientAuthorityMetricsObserver{metrics: obsmetrics.New(1, "node-1")}
	resolver := NewRecipientAuthorityResolver(node, obs)

	// Failure mode 1: 8192-UID route scratch must survive GC with 0 allocs/op.
	dst8k := make([]channelappend.RecipientAuthorityResult, 0, 8192)
	var err error
	dst8k, err = resolver.ResolveRecipientAuthoritiesInto(context.Background(), uids8k, dst8k[:0])
	if err != nil || len(dst8k) != 8192 {
		t.Fatalf("warmup 8192 err = %v len = %d", err, len(dst8k))
	}
	runtime.GC()
	runtime.GC()
	if !raceEnabled {
		allocs := testing.AllocsPerRun(50, func() {
			var rerr error
			dst8k, rerr = resolver.ResolveRecipientAuthoritiesInto(context.Background(), uids8k, dst8k[:0])
			if rerr != nil || len(dst8k) != 8192 {
				t.Fatalf("into(8192) err = %v", rerr)
			}
		})
		if allocs != 0 {
			t.Fatalf("ResolveRecipientAuthoritiesInto(8192) after GC allocs/op = %.1f, want 0", allocs)
		}
	}

	// Failure mode 2: stale error entries must be cleared on large freelist release.
	errNode := &partialIntoRecipientAuthorityNode{
		results: []pkgcluster.RouteAuthorityResult{{Err: pkgcluster.ErrNoSlotLeader}},
	}
	errResolver := NewRecipientAuthorityResolver(errNode, nil)
	dstErr, err := errResolver.ResolveRecipientAuthoritiesInto(context.Background(), uids8k, dst8k[:0])
	if err != nil || len(dstErr) != 8192 || !errors.Is(dstErr[0].Err, channelappend.ErrRouteNotReady) {
		t.Fatalf("error batch err = %v res[0] = %#v", err, dstErr[0])
	}
	dstClean, err := resolver.ResolveRecipientAuthoritiesInto(context.Background(), uids8k[:6000], dst8k[:0])
	if err != nil || len(dstClean) != 6000 {
		t.Fatalf("clean 6000 err = %v len = %d", err, len(dstClean))
	}
	for i, res := range dstClean {
		if res.Err != nil || res.Target.LeaderNodeID != 1 {
			t.Fatalf("stale error at %d: %#v", i, res)
		}
	}

	// Failure mode 3: oversized (>16384) batch succeeds cleanly without pinning oversized backing array.
	uidsOver := make([]string, 17000)
	for i := range uidsOver {
		uidsOver[i] = "o-" + strconv.Itoa(i)
	}
	dstOver, err := resolver.ResolveRecipientAuthoritiesInto(context.Background(), uidsOver, nil)
	if err != nil || len(dstOver) != 17000 {
		t.Fatalf("oversized 17000 err = %v len = %d", err, len(dstOver))
	}

	// Failure mode 4: concurrent burst exceeding freelist slot count must be race-free.
	var wg sync.WaitGroup
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			localDst := make([]channelappend.RecipientAuthorityResult, 0, 5000)
			for i := 0; i < 10; i++ {
				var rerr error
				localDst, rerr = resolver.ResolveRecipientAuthoritiesInto(context.Background(), uids8k[:5000], localDst[:0])
				if rerr != nil || len(localDst) != 5000 {
					t.Errorf("concurrent into(5000) err = %v", rerr)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func BenchmarkRecipientAuthorityResolveInto(b *testing.B) {
	baseResults := make([]pkgcluster.RouteAuthorityResult, 8192)
	uids := make([]string, 8192)
	for i := range baseResults {
		uids[i] = "u-" + strconv.Itoa(i)
		hs := uint16(i % 221)
		baseResults[i].Authority = pkgcluster.RouteAuthority{
			HashSlot: hs, SlotID: uint32(hs%10 + 1), LeaderNodeID: 1,
			LeaderTerm: 3, ConfigEpoch: 2, RouteRevision: 5, AuthorityEpoch: 7,
		}
	}
	node := &partialIntoRecipientAuthorityNode{results: baseResults}
	resolver := NewRecipientAuthorityResolver(node, recipientAuthorityMetricsObserver{metrics: obsmetrics.New(1, "bench")})

	for _, n := range []int{2, 512, 8192} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			in := uids[:n]
			dst := make([]channelappend.RecipientAuthorityResult, 0, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				var err error
				dst, err = resolver.ResolveRecipientAuthoritiesInto(context.Background(), in, dst[:0])
				if err != nil || len(dst) != n {
					b.Fatal(err)
				}
			}
		})
	}
}
