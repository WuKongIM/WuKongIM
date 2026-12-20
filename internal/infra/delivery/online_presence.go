package delivery

import (
	"context"
	"sync"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	presenceusecase "github.com/WuKongIM/WuKongIM/internal/usecase/presence"
)

const (
	maxPooledPresenceGroups      = 1024
	maxPooledPresenceItems       = 2048
	maxPooledPresenceScratchFree = 256
	minPooledPresenceScratchCap  = 16
)

func nextPresenceScratchCap(want, minCap, maxCap int) int {
	if want > maxCap {
		return want
	}
	n := minCap
	for n < want {
		n *= 2
	}
	if n > maxCap {
		return maxCap
	}
	return n
}

type presenceLookupScratch struct {
	groups          []presenceusecase.EndpointLookupGroup
	uidBacking      []string
	presenceResults []presenceusecase.EndpointLookupResult
	presenceRoutes  []presenceusecase.Route
}

func resetPresenceLookupScratch(s *presenceLookupScratch) {
	if cap(s.groups) > maxPooledPresenceGroups {
		s.groups = nil
	} else {
		clear(s.groups)
		s.groups = s.groups[:0]
	}
	if cap(s.uidBacking) > maxPooledPresenceItems {
		s.uidBacking = nil
	} else {
		clear(s.uidBacking)
		s.uidBacking = s.uidBacking[:0]
	}
	if cap(s.presenceResults) > maxPooledPresenceGroups {
		s.presenceResults = nil
	} else {
		clear(s.presenceResults)
		s.presenceResults = s.presenceResults[:0]
	}
	if cap(s.presenceRoutes) > maxPooledPresenceItems {
		s.presenceRoutes = nil
	} else {
		clear(s.presenceRoutes)
		s.presenceRoutes = s.presenceRoutes[:0]
	}
}

// PresenceResolver adapts exact-target presence lookups to Online Delivery.
type PresenceResolver struct {
	// presence performs entry-agnostic exact-target authority lookups.
	presence *presenceusecase.App
	// scratchMu guards the bounded GC-surviving lookup scratch freelist.
	scratchMu   sync.Mutex
	scratchFree []*presenceLookupScratch
}

func (r *PresenceResolver) borrowLookupScratch() *presenceLookupScratch {
	if r != nil {
		r.scratchMu.Lock()
		if n := len(r.scratchFree); n > 0 {
			s := r.scratchFree[n-1]
			r.scratchFree[n-1] = nil
			r.scratchFree = r.scratchFree[:n-1]
			r.scratchMu.Unlock()
			return s
		}
		r.scratchMu.Unlock()
	}
	return &presenceLookupScratch{}
}

func (r *PresenceResolver) releaseLookupScratch(s *presenceLookupScratch) {
	if s == nil {
		return
	}
	resetPresenceLookupScratch(s)
	if r == nil {
		return
	}
	r.scratchMu.Lock()
	if len(r.scratchFree) < maxPooledPresenceScratchFree {
		r.scratchFree = append(r.scratchFree, s)
	}
	r.scratchMu.Unlock()
}

var _ runtimedelivery.PlanPresenceResolver = (*PresenceResolver)(nil)
var _ runtimedelivery.TargetPresenceBufferResolver = (*PresenceResolver)(nil)

// NewPresenceResolver creates the exact-target Online Delivery presence adapter.
func NewPresenceResolver(presence *presenceusecase.App) *PresenceResolver {
	return &PresenceResolver{presence: presence}
}

// EndpointsByTargets preserves input alignment and exact authority fences.
func (r *PresenceResolver) EndpointsByTargets(ctx context.Context, batches []onlinedelivery.RecipientTargetBatch) []runtimedelivery.TargetPresenceResult {
	results, _ := r.EndpointsByTargetsInto(ctx, batches, nil, nil)
	return results
}

// EndpointsByTargetsInto resolves exact-target presence groups into caller-provided
// result and route backing buffers while pooling temporary lookup conversion slices.
func (r *PresenceResolver) EndpointsByTargetsInto(
	ctx context.Context,
	batches []onlinedelivery.RecipientTargetBatch,
	dstResults []runtimedelivery.TargetPresenceResult,
	dstRoutes []onlinedelivery.Route,
) ([]runtimedelivery.TargetPresenceResult, []onlinedelivery.Route) {
	var results []runtimedelivery.TargetPresenceResult
	if cap(dstResults) >= len(batches) {
		results = dstResults[:len(batches)]
		clear(results)
	} else {
		allocCap := len(batches)
		if dstResults != nil {
			allocCap = nextPresenceScratchCap(len(batches), minPooledPresenceScratchCap, maxPooledPresenceGroups)
		}
		results = make([]runtimedelivery.TargetPresenceResult, len(batches), allocCap)
	}
	if len(batches) == 0 {
		return results, dstRoutes[:0]
	}
	if r == nil || r.presence == nil {
		for i := range results {
			results[i].Err = presenceusecase.ErrAuthorityUnavailable
		}
		return results, dstRoutes[:0]
	}

	scratch := r.borrowLookupScratch()
	panicked := true
	defer func() {
		if !panicked {
			r.releaseLookupScratch(scratch)
		}
	}()

	if cap(scratch.groups) < len(batches) {
		allocCap := nextPresenceScratchCap(len(batches), minPooledPresenceScratchCap, maxPooledPresenceGroups)
		scratch.groups = make([]presenceusecase.EndpointLookupGroup, len(batches), allocCap)
	} else {
		scratch.groups = scratch.groups[:len(batches)]
	}
	groups := scratch.groups
	totalUIDs := 0
	for _, batch := range batches {
		totalUIDs += len(batch.Recipients)
	}
	var uidBacking []string
	if totalUIDs > 0 {
		if cap(scratch.uidBacking) < totalUIDs {
			allocCap := nextPresenceScratchCap(totalUIDs, minPooledPresenceScratchCap, maxPooledPresenceItems)
			scratch.uidBacking = make([]string, totalUIDs, allocCap)
		} else {
			scratch.uidBacking = scratch.uidBacking[:totalUIDs]
		}
		uidBacking = scratch.uidBacking
	}
	uidOffset := 0
	for i, batch := range batches {
		groups[i].Target = presenceTargetFromOnlineDeliveryTarget(batch.Target)
		n := len(batch.Recipients)
		if n == 0 {
			groups[i].UIDs = []string{}
			continue
		}
		uids := uidBacking[uidOffset : uidOffset+n : uidOffset+n]
		for j, recipient := range batch.Recipients {
			uids[j] = recipient.UID
		}
		groups[i].UIDs = uids
		uidOffset += n
	}

	resolved, presenceRoutes := r.presence.EndpointsByTargetsInto(ctx, groups, scratch.presenceResults[:0], scratch.presenceRoutes[:0])
	scratch.presenceResults = resolved
	scratch.presenceRoutes = presenceRoutes

	totalRoutes := 0
	limit := len(results)
	if len(resolved) < limit {
		limit = len(resolved)
	}
	for i := 0; i < limit; i++ {
		totalRoutes += len(resolved[i].Routes)
	}
	var routeBacking []onlinedelivery.Route
	if totalRoutes > 0 {
		if cap(dstRoutes) >= totalRoutes {
			routeBacking = dstRoutes[:totalRoutes]
		} else {
			allocCap := totalRoutes
			if dstRoutes != nil {
				allocCap = nextPresenceScratchCap(totalRoutes, minPooledPresenceScratchCap, maxPooledPresenceItems)
			}
			routeBacking = make([]onlinedelivery.Route, totalRoutes, allocCap)
		}
	} else {
		routeBacking = dstRoutes[:0]
	}
	routeOffset := 0
	for i := range results {
		if i >= len(resolved) {
			results[i].Err = runtimedelivery.ErrPresenceResultMissing
			continue
		}
		results[i].Err = resolved[i].Err
		routes := resolved[i].Routes
		if routes == nil {
			continue
		}
		if len(routes) == 0 {
			results[i].Routes = []onlinedelivery.Route{}
			continue
		}
		dst := routeBacking[routeOffset : routeOffset+len(routes) : routeOffset+len(routes)]
		for j, route := range routes {
			dst[j] = onlinedelivery.Route{
				UID: route.UID, OwnerNodeID: route.OwnerNodeID, OwnerBootID: route.OwnerBootID,
				OwnerSeq: route.OwnerSeq, SessionID: route.SessionID, DeviceID: route.DeviceID,
				DeviceFlag: route.DeviceFlag, DeviceLevel: route.DeviceLevel,
			}
		}
		results[i].Routes = dst
		routeOffset += len(routes)
	}
	panicked = false
	return results, routeBacking
}

func presenceTargetFromOnlineDeliveryTarget(target authority.Target) presenceusecase.RouteTarget {
	return presenceusecase.RouteTarget{
		HashSlot: target.HashSlot, SlotID: target.SlotID, LeaderNodeID: target.LeaderNodeID,
		LeaderTerm: target.LeaderTerm, ConfigEpoch: target.ConfigEpoch,
		RouteRevision: target.RouteRevision, AuthorityEpoch: target.AuthorityEpoch,
	}
}
