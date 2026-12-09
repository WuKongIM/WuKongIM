package delivery

import (
	"context"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	presenceusecase "github.com/WuKongIM/WuKongIM/internal/usecase/presence"
)

// PresenceResolver adapts exact-target presence lookups to Online Delivery.
type PresenceResolver struct {
	// presence performs entry-agnostic exact-target authority lookups.
	presence *presenceusecase.App
}

var _ runtimedelivery.PlanPresenceResolver = (*PresenceResolver)(nil)

// NewPresenceResolver creates the exact-target Online Delivery presence adapter.
func NewPresenceResolver(presence *presenceusecase.App) *PresenceResolver {
	return &PresenceResolver{presence: presence}
}

// EndpointsByTargets preserves input alignment and exact authority fences.
func (r *PresenceResolver) EndpointsByTargets(ctx context.Context, batches []onlinedelivery.RecipientTargetBatch) []runtimedelivery.TargetPresenceResult {
	results := make([]runtimedelivery.TargetPresenceResult, len(batches))
	if len(batches) == 0 {
		return results
	}
	if r == nil || r.presence == nil {
		for i := range results {
			results[i].Err = presenceusecase.ErrAuthorityUnavailable
		}
		return results
	}
	groups := make([]presenceusecase.EndpointLookupGroup, len(batches))
	totalUIDs := 0
	for _, batch := range batches {
		totalUIDs += len(batch.Recipients)
	}
	var uidBacking []string
	if totalUIDs > 0 {
		uidBacking = make([]string, totalUIDs)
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
	resolved := r.presence.EndpointsByTargets(ctx, groups)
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
		routeBacking = make([]onlinedelivery.Route, totalRoutes)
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
	return results
}

func presenceTargetFromOnlineDeliveryTarget(target authority.Target) presenceusecase.RouteTarget {
	return presenceusecase.RouteTarget{
		HashSlot: target.HashSlot, SlotID: target.SlotID, LeaderNodeID: target.LeaderNodeID,
		LeaderTerm: target.LeaderTerm, ConfigEpoch: target.ConfigEpoch,
		RouteRevision: target.RouteRevision, AuthorityEpoch: target.AuthorityEpoch,
	}
}
