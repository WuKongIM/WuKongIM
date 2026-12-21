package presence

import (
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultShardCount = 32
	deviceLevelSlave  = 0
	deviceLevelMaster = 1
)

// Directory stores authoritative presence routes for locally led hash slots.
type Directory struct {
	// localNodeID optionally verifies that incoming RouteTarget values point here.
	localNodeID uint64
	// requireRecovery prevents empty newly installed authority state from proving offline.
	requireRecovery bool
	// shards spreads hash-slot authority state across independent locks.
	shards []directoryShard
	// touchRoutesTotal counts route touch entries accepted by the target fence.
	touchRoutesTotal atomic.Uint64
	// expiredRoutesTotal counts routes removed by TTL expiry.
	expiredRoutesTotal atomic.Uint64
	// suspects bounds persistent TTL uncertainty independently of request credits.
	suspects suspectLedger
}

type directoryShard struct {
	// mu protects all authority slots assigned to this shard.
	mu sync.RWMutex
	// slots holds per-hash-slot authority identities installed on this node.
	slots map[uint16]*authoritySlot
	// highWater survives LoseAuthority; an aborted/rebuilt G cannot be reused.
	highWater map[uint16]GenerationClaim
}

type authoritySlot struct {
	// target is the exact fencing token accepted by this authority identity.
	target RouteTarget
	// recoveryGeneration invalidates caller-local proofs when this instance is replaced.
	// Its separate allocation must not retain a retired slot's route maps.
	recoveryGeneration *recoveryGeneration
	// active contains committed routes by exact owner route identity.
	active map[identityKey]Route
	// byUID indexes active route identities for UID endpoint lookups.
	byUID map[string]map[identityKey]struct{}
	// pending contains conflict candidates waiting for action commit or abort.
	pending map[PendingRouteToken]pendingRoute
	// ownerSeq stores the latest owner sequence seen for each route identity.
	ownerSeq map[identityKey]uint64
	// tombstoneSeq stores explicit unregister fences for exact route identities.
	tombstoneSeq map[identityKey]uint64
	// expiryHeap orders non-empty activity-second buckets by oldest activity.
	expiryHeap expiryBucketHeap
	// expiryBySeen locates the unique bucket for each indexed activity second.
	expiryBySeen map[int64]*expiryBucket
	// expiryByKey locates the exact bucket membership for each indexed route.
	expiryByKey map[identityKey]*expiryBucket
	// expiryBucketFree caches cleared activity-second buckets to avoid per-second
	// struct and map allocations during steady-state route touches.
	expiryBucketFree []*expiryBucket
	// nextID allocates shard-local pending route tokens.
	nextID uint64
	// recovered and recoveryOrder bound positive and negative UID reconstruction proofs.
	recovered     map[string]struct{}
	recoveryOrder []string
	recoveryNext  int
	// generation is nonnil only for the explicit complete-slot protocol.
	generation *slotGeneration
}

// recoveryGeneration is nonzero-sized so distinct live instances cannot alias.
type recoveryGeneration struct{ marker byte }

type pendingRoute struct {
	// route is the candidate that will become active on commit.
	route Route
	// conflicts are active route identities acknowledged by the caller.
	conflicts []identityKey
}

type identityKey struct {
	// uid is part of the exact route identity carried by authority RPCs.
	uid string
	// ownerNodeID is the gateway node that owns the route identity.
	ownerNodeID uint64
	// ownerBootID identifies the owner's process generation.
	ownerBootID uint64
	// sessionID is unique within one owner boot generation.
	sessionID uint64
}

// NewDirectory creates a sharded in-memory authority directory.
func NewDirectory(opts DirectoryOptions) *Directory {
	shardCount := opts.ShardCount
	if shardCount <= 0 {
		shardCount = defaultShardCount
	}
	d := &Directory{
		localNodeID:     opts.LocalNodeID,
		requireRecovery: opts.RequireRecovery,
		shards:          make([]directoryShard, shardCount),
	}
	for i := range d.shards {
		d.shards[i].slots = make(map[uint16]*authoritySlot)
		d.shards[i].highWater = make(map[uint16]GenerationClaim)
	}
	return d
}

// BecomeAuthority installs a fresh authority identity for one hash slot.
func (d *Directory) BecomeAuthority(target RouteTarget) {
	shard := d.shard(target.HashSlot)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	current := shard.slots[target.HashSlot]
	if current != nil {
		if sameAuthorityIdentity(current.target, target) {
			if target.RouteRevision >= current.target.RouteRevision {
				current.target = target
			}
			return
		}
	}
	if current != nil {
		d.dropGenerationLocked(current)
	}
	shard.slots[target.HashSlot] = newAuthoritySlot(target)
}

// LoseAuthority clears authority state for one hash slot.
func (d *Directory) LoseAuthority(hashSlot uint16) {
	shard := d.shard(hashSlot)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	d.dropGenerationLocked(shard.slots[hashSlot])
	delete(shard.slots, hashSlot)
}

// RegisterRoute registers a route or stores it as pending when conflicts exist.
func (d *Directory) RegisterRoute(target RouteTarget, route Route) (RegisterResult, error) {
	shard := d.shard(target.HashSlot)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	slot, err := d.validateTargetLocked(shard, target)
	if err != nil {
		return RegisterResult{}, err
	}
	if slot.generation != nil || shard.highWater[target.HashSlot].Generation != 0 {
		return RegisterResult{}, ErrSlotIncomplete
	}
	return slot.registerLocked(route)
}

// CommitRoute promotes a pending conflict candidate and removes acknowledged conflicts.
func (d *Directory) CommitRoute(target RouteTarget, token PendingRouteToken) error {
	shard := d.shard(target.HashSlot)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	slot, err := d.validateTargetLocked(shard, target)
	if err != nil {
		return err
	}
	if slot.generation != nil || shard.highWater[target.HashSlot].Generation != 0 {
		return ErrSlotIncomplete
	}
	return slot.commitRouteLocked(token)
}

// AbortRoute drops a pending conflict candidate without touching active routes.
func (d *Directory) AbortRoute(target RouteTarget, token PendingRouteToken) error {
	shard := d.shard(target.HashSlot)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	slot, err := d.validateTargetLocked(shard, target)
	if err != nil {
		return err
	}
	if _, ok := slot.pending[token]; !ok {
		return ErrRouteNotReady
	}
	if slot.generation != nil {
		return ErrSlotIncomplete
	}
	delete(slot.pending, token)
	return nil
}

// UnregisterRoute tombstones and removes one exact route identity.
func (d *Directory) UnregisterRoute(target RouteTarget, identity RouteIdentity, ownerSeq uint64) error {
	shard := d.shard(target.HashSlot)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	slot, err := d.validateTargetLocked(shard, target)
	if err != nil {
		return err
	}
	return d.unregisterLocked(slot, identity, ownerSeq)
}

func (d *Directory) unregisterLocked(slot *authoritySlot, identity RouteIdentity, ownerSeq uint64) error {
	key := makeIdentityKey(identity)
	if g := slot.generation; g != nil {
		if suspect, ok := g.suspects[key]; ok && suspect.OwnerSeq <= ownerSeq {
			d.removeSuspectLocked(g, key)
			d.retireEmptySuspectBackingLocked(g)
		}
	}
	if ownerSeq > slot.tombstoneSeq[key] {
		slot.tombstoneSeq[key] = ownerSeq
	}
	if ownerSeq > slot.ownerSeq[key] {
		slot.ownerSeq[key] = ownerSeq
	}
	if existing, ok := slot.active[key]; ok && existing.OwnerSeq <= ownerSeq {
		slot.removeActiveLocked(key, existing)
	}
	for token, pending := range slot.pending {
		if makeRouteIdentityKey(pending.route) == key && pending.route.OwnerSeq <= ownerSeq {
			delete(slot.pending, token)
		}
	}
	return nil
}

// TouchRoutes refreshes active owner activity and recreates non-conflicting missing routes.
func (d *Directory) TouchRoutes(target RouteTarget, routes []Route) error {
	shard := d.shard(target.HashSlot)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	slot, err := d.validateTargetLocked(shard, target)
	if err != nil {
		return err
	}
	if slot.generation != nil {
		return ErrSlotIncomplete
	}
	d.touchLocked(slot, routes)
	return nil
}

func (d *Directory) touchLocked(slot *authoritySlot, routes []Route) {
	g := slot.generation
	for _, route := range routes {
		if g != nil {
			cut, ok := g.owners[route.OwnerNodeID]
			if !ok || cut.cut.BootID != route.OwnerBootID {
				continue
			}
			if len(g.suspects) > 0 {
				key := makeRouteIdentityKey(route)
				if old, ok := g.suspects[key]; ok {
					if route.OwnerSeq < old.OwnerSeq || route.LastSeenUnix <= old.LastSeenUnix {
						continue
					}
					d.removeSuspectLocked(g, key)
					d.retireEmptySuspectBackingLocked(g)
				}
			}
		}
		slot.touchLocked(route)
	}
	d.touchRoutesTotal.Add(uint64(len(routes)))
}

// ExpireRoutesDetailed removes due active routes and reports bounded index diagnostics.
func (d *Directory) ExpireRoutesDetailed(now time.Time, ttl time.Duration) ExpireResult {
	result := ExpireResult{}
	for i := range d.shards {
		shard := &d.shards[i]
		shard.mu.Lock()
		for _, slot := range shard.slots {
			slotResult := slot.expireLocked(now, ttl, d)
			result.Expired += slotResult.Expired
			result.DueBuckets += slotResult.DueBuckets
			result.Examined += slotResult.Examined
			result.IndexRoutes += slotResult.IndexRoutes
			result.IndexBuckets += slotResult.IndexBuckets
		}
		shard.mu.Unlock()
	}
	if result.Expired > 0 {
		d.expiredRoutesTotal.Add(uint64(result.Expired))
	}
	return result
}

// ExpireRoutes removes active routes whose last observed activity is older than ttl.
func (d *Directory) ExpireRoutes(now time.Time, ttl time.Duration) int {
	return d.ExpireRoutesDetailed(now, ttl).Expired
}

// Snapshot returns aggregate authority route counts for bench diagnostics.
func (d *Directory) Snapshot() Snapshot {
	if d == nil {
		return Snapshot{ByHashSlot: map[uint16]int{}}
	}
	snap := Snapshot{
		ByHashSlot:         make(map[uint16]int),
		TouchRoutesTotal:   d.touchRoutesTotal.Load(),
		ExpiredRoutesTotal: d.expiredRoutesTotal.Load(),
	}
	for i := range d.shards {
		shard := &d.shards[i]
		shard.mu.RLock()
		for hashSlot, slot := range shard.slots {
			count := len(slot.active)
			if count > 0 {
				snap.ByHashSlot[hashSlot] = count
				snap.Active += count
			}
			snap.ExpiryIndexRoutes += len(slot.expiryByKey)
			snap.ExpiryIndexBuckets += len(slot.expiryHeap)
		}
		shard.mu.RUnlock()
	}
	return snap
}

// EndpointsByUID returns active authoritative routes for one UID.
func (d *Directory) EndpointsByUID(target RouteTarget, uid string) ([]Route, error) {
	shard := d.shard(target.HashSlot)
	shard.mu.RLock()
	defer shard.mu.RUnlock()

	slot, err := d.validateTargetLocked(shard, target)
	if err != nil {
		return nil, err
	}
	if (d.requireRecovery || slot.generation != nil) && !slot.recoveryReady([]string{uid}) {
		return nil, ErrRouteNotReady
	}
	return slot.endpointsByUIDLocked(uid), nil
}

// EndpointsByUIDs returns active routes for one exact authority target in UID input order.
func (d *Directory) EndpointsByUIDs(target RouteTarget, uids []string) ([]Route, error) {
	shard := d.shard(target.HashSlot)
	shard.mu.RLock()
	defer shard.mu.RUnlock()

	slot, err := d.validateTargetLocked(shard, target)
	if err != nil {
		return nil, err
	}
	if (d.requireRecovery || slot.generation != nil) && !slot.recoveryReady(uids) {
		return nil, ErrRouteNotReady
	}
	return slot.endpointsByUIDsLocked(uids), nil
}

func (s *authoritySlot) endpointsByUIDsLocked(uids []string) []Route {
	routeCount := 0
	for _, uid := range uids {
		routeCount += len(s.byUID[uid])
	}
	if routeCount == 0 {
		return nil
	}
	return s.appendEndpointsByUIDsLocked(make([]Route, 0, routeCount), uids)
}

// appendEndpointsByUIDsLocked fills call-owned backing in UID input order.
// The caller holds the shard read lock and reserves capacity for all routes;
// sorting each UID segment needs no per-recipient temporary slice.
func (s *authoritySlot) appendEndpointsByUIDsLocked(routes []Route, uids []string) []Route {
	for _, uid := range uids {
		start := len(routes)
		for key := range s.byUID[uid] {
			if route, ok := s.active[key]; ok {
				routes = append(routes, route)
			}
		}
		sortRoutes(routes[start:])
	}
	return routes
}

// appendEndpointsByUIDBytesLocked mirrors appendEndpointsByUIDsLocked while
// relying on Go's zero-allocation map[string]V lookup with string(byteSlice).
func (s *authoritySlot) appendEndpointsByUIDBytesLocked(routes []Route, uids [][]byte) []Route {
	for _, uid := range uids {
		start := len(routes)
		for key := range s.byUID[string(uid)] {
			if route, ok := s.active[key]; ok {
				routes = append(routes, route)
			}
		}
		sortRoutes(routes[start:])
	}
	return routes
}

// EndpointsByTargets resolves exact-target groups while acquiring each directory shard once.
func (d *Directory) EndpointsByTargets(groups []EndpointLookupGroup) []EndpointLookupResult {
	results, _ := d.EndpointsByTargetsInto(groups, nil, nil)
	return results
}

// EndpointsByTargetsInto resolves exact-target groups into caller-provided result
// and route backing slices when they have sufficient capacity. Each group's Routes
// view is capacity-capped via 3-index slicing so later appends cannot alias it.
func (d *Directory) EndpointsByTargetsInto(
	groups []EndpointLookupGroup,
	dstResults []EndpointLookupResult,
	dstRoutes []Route,
) ([]EndpointLookupResult, []Route) {
	var results []EndpointLookupResult
	if cap(dstResults) >= len(groups) {
		results = dstResults[:len(groups)]
		clear(results)
	} else {
		results = make([]EndpointLookupResult, len(groups))
	}
	if len(groups) == 0 {
		return results, dstRoutes[:0]
	}
	if d == nil || len(d.shards) == 0 {
		for i := range results {
			results[i].Err = ErrNotLeader
		}
		return results, dstRoutes[:0]
	}

	shardCount := len(d.shards)
	if len(groups) == 1 {
		group := groups[0]
		shard := &d.shards[int(group.Target.HashSlot)%shardCount]
		shard.mu.RLock()
		slot, err := d.validateTargetLocked(shard, group.Target)
		if err != nil {
			results[0].Err = err
		} else if (d.requireRecovery || slot.generation != nil) && !slot.recoveryReady(group.UIDs) {
			results[0].Err = ErrRouteNotReady
		} else {
			routeCount := 0
			for _, uid := range group.UIDs {
				routeCount += len(slot.byUID[uid])
			}
			if routeCount > 0 {
				var routes []Route
				if cap(dstRoutes) >= routeCount {
					routes = dstRoutes[:0]
				} else {
					routes = make([]Route, 0, routeCount)
				}
				routes = slot.appendEndpointsByUIDsLocked(routes, group.UIDs)
				if len(routes) > 0 {
					results[0].Routes = routes[:len(routes):len(routes)]
				}
				dstRoutes = routes
			}
		}
		shard.mu.RUnlock()
		return results, dstRoutes
	}

	const stackDirectoryShards = 64
	const stackDirectoryGroups = 512
	var scratchStack [stackDirectoryShards*3 + 1]int
	var scratch []int
	if shardCount <= stackDirectoryShards {
		scratch = scratchStack[:shardCount*3+1]
	} else {
		scratch = make([]int, shardCount*3+1)
	}
	counts := scratch[:shardCount]
	offsets := scratch[shardCount : shardCount*2+1]
	next := scratch[shardCount*2+1:]
	for _, group := range groups {
		counts[int(group.Target.HashSlot)%shardCount]++
	}
	for shardIndex, count := range counts {
		offsets[shardIndex+1] = offsets[shardIndex] + count
	}
	copy(next, offsets[:shardCount])
	var orderStack [stackDirectoryGroups]int
	var order []int
	if len(groups) <= len(orderStack) {
		order = orderStack[:len(groups)]
	} else {
		order = make([]int, len(groups))
	}
	for groupIndex, group := range groups {
		shardIndex := int(group.Target.HashSlot) % shardCount
		order[next[shardIndex]] = groupIndex
		next[shardIndex]++
	}

	// Share one growing backing buffer across shards so multi-shard lookups
	// avoid allocating one small slice per shard. Each group's view is
	// capacity-capped via 3-index slicing so later appends cannot alias it.
	allRoutes := dstRoutes[:0]
	for shardIndex, count := range counts {
		if count == 0 {
			continue
		}
		shard := &d.shards[shardIndex]
		shard.mu.RLock()
		groupIndexes := order[offsets[shardIndex]:offsets[shardIndex+1]]
		routeCount := 0
		for _, groupIndex := range groupIndexes {
			group := groups[groupIndex]
			slot, err := d.validateTargetLocked(shard, group.Target)
			if err != nil {
				results[groupIndex].Err = err
				continue
			}
			if (d.requireRecovery || slot.generation != nil) && !slot.recoveryReady(group.UIDs) {
				results[groupIndex].Err = ErrRouteNotReady
				continue
			}
			for _, uid := range group.UIDs {
				routeCount += len(slot.byUID[uid])
			}
		}
		if routeCount == 0 {
			shard.mu.RUnlock()
			continue
		}

		if cap(allRoutes)-len(allRoutes) < routeCount {
			nextCap := max(routeCount, min(len(groups), 64))
			if double := cap(allRoutes) * 2; double > nextCap {
				nextCap = double
			}
			allRoutes = make([]Route, 0, nextCap)
		}
		for _, groupIndex := range groupIndexes {
			if results[groupIndex].Err != nil {
				continue
			}
			group := groups[groupIndex]
			slot := shard.slots[group.Target.HashSlot]
			groupStart := len(allRoutes)
			allRoutes = slot.appendEndpointsByUIDsLocked(allRoutes, group.UIDs)
			if groupEnd := len(allRoutes); groupEnd > groupStart {
				results[groupIndex].Routes = allRoutes[groupStart:groupEnd:groupEnd]
			}
		}
		shard.mu.RUnlock()
	}
	return results, allRoutes
}

// EndpointsByByteTargetsInto resolves exact-target byte-slice UID groups into
// caller-provided result and route backing slices without converting UID bytes
// into heap-allocated Go strings. Returned Route fields come from the stored
// immutable authority map entries and never alias input byte slices.
func (d *Directory) EndpointsByByteTargetsInto(
	groups []EndpointLookupByteGroup,
	dstResults []EndpointLookupResult,
	dstRoutes []Route,
) ([]EndpointLookupResult, []Route) {
	var results []EndpointLookupResult
	if cap(dstResults) >= len(groups) {
		results = dstResults[:len(groups)]
		clear(results)
	} else {
		results = make([]EndpointLookupResult, len(groups))
	}
	if len(groups) == 0 {
		return results, dstRoutes[:0]
	}
	if d == nil || len(d.shards) == 0 {
		for i := range results {
			results[i].Err = ErrNotLeader
		}
		return results, dstRoutes[:0]
	}

	shardCount := len(d.shards)
	if len(groups) == 1 {
		group := groups[0]
		shard := &d.shards[int(group.Target.HashSlot)%shardCount]
		shard.mu.RLock()
		slot, err := d.validateTargetLocked(shard, group.Target)
		if err != nil {
			results[0].Err = err
		} else if (d.requireRecovery || slot.generation != nil) && !slot.recoveryReadyBytes(group.UIDs) {
			results[0].Err = ErrRouteNotReady
		} else {
			routeCount := 0
			for _, uid := range group.UIDs {
				routeCount += len(slot.byUID[string(uid)])
			}
			if routeCount > 0 {
				var routes []Route
				if cap(dstRoutes) >= routeCount {
					routes = dstRoutes[:0]
				} else {
					routes = make([]Route, 0, routeCount)
				}
				routes = slot.appendEndpointsByUIDBytesLocked(routes, group.UIDs)
				if len(routes) > 0 {
					results[0].Routes = routes[:len(routes):len(routes)]
				}
				dstRoutes = routes
			}
		}
		shard.mu.RUnlock()
		return results, dstRoutes
	}

	const stackDirectoryShards = 64
	const stackDirectoryGroups = 512
	var scratchStack [stackDirectoryShards*3 + 1]int
	var scratch []int
	if shardCount <= stackDirectoryShards {
		scratch = scratchStack[:shardCount*3+1]
	} else {
		scratch = make([]int, shardCount*3+1)
	}
	counts := scratch[:shardCount]
	offsets := scratch[shardCount : shardCount*2+1]
	next := scratch[shardCount*2+1:]
	for _, group := range groups {
		counts[int(group.Target.HashSlot)%shardCount]++
	}
	for shardIndex, count := range counts {
		offsets[shardIndex+1] = offsets[shardIndex] + count
	}
	copy(next, offsets[:shardCount])
	var orderStack [stackDirectoryGroups]int
	var order []int
	if len(groups) <= len(orderStack) {
		order = orderStack[:len(groups)]
	} else {
		order = make([]int, len(groups))
	}
	for groupIndex, group := range groups {
		shardIndex := int(group.Target.HashSlot) % shardCount
		order[next[shardIndex]] = groupIndex
		next[shardIndex]++
	}

	allRoutes := dstRoutes[:0]
	for shardIndex, count := range counts {
		if count == 0 {
			continue
		}
		shard := &d.shards[shardIndex]
		shard.mu.RLock()
		groupIndexes := order[offsets[shardIndex]:offsets[shardIndex+1]]
		routeCount := 0
		for _, groupIndex := range groupIndexes {
			group := groups[groupIndex]
			slot, err := d.validateTargetLocked(shard, group.Target)
			if err != nil {
				results[groupIndex].Err = err
				continue
			}
			if (d.requireRecovery || slot.generation != nil) && !slot.recoveryReadyBytes(group.UIDs) {
				results[groupIndex].Err = ErrRouteNotReady
				continue
			}
			for _, uid := range group.UIDs {
				routeCount += len(slot.byUID[string(uid)])
			}
		}
		if routeCount == 0 {
			shard.mu.RUnlock()
			continue
		}

		if cap(allRoutes)-len(allRoutes) < routeCount {
			nextCap := max(routeCount, min(len(groups), 64))
			if double := cap(allRoutes) * 2; double > nextCap {
				nextCap = double
			}
			allRoutes = make([]Route, 0, nextCap)
		}
		for _, groupIndex := range groupIndexes {
			if results[groupIndex].Err != nil {
				continue
			}
			group := groups[groupIndex]
			slot := shard.slots[group.Target.HashSlot]
			groupStart := len(allRoutes)
			allRoutes = slot.appendEndpointsByUIDBytesLocked(allRoutes, group.UIDs)
			if groupEnd := len(allRoutes); groupEnd > groupStart {
				results[groupIndex].Routes = allRoutes[groupStart:groupEnd:groupEnd]
			}
		}
		shard.mu.RUnlock()
	}
	return results, allRoutes
}

func (s *authoritySlot) endpointsByUIDLocked(uid string) []Route {
	return s.endpointsByUIDsLocked([]string{uid})
}

// Identity returns the immutable identity fields for this route.
func (r Route) Identity() RouteIdentity {
	return RouteIdentity{
		UID:         r.UID,
		OwnerNodeID: r.OwnerNodeID,
		OwnerBootID: r.OwnerBootID,
		SessionID:   r.SessionID,
	}
}

func (d *Directory) validateTarget(target RouteTarget) error {
	shard := d.shard(target.HashSlot)
	shard.mu.RLock()
	defer shard.mu.RUnlock()

	_, err := d.validateTargetLocked(shard, target)
	return err
}

func (d *Directory) validateTargetLocked(shard *directoryShard, target RouteTarget) (*authoritySlot, error) {
	if d.localNodeID != 0 && target.LeaderNodeID != d.localNodeID {
		return nil, ErrNotLeader
	}
	slot := shard.slots[target.HashSlot]
	if slot == nil || !sameAuthorityIdentity(slot.target, target) {
		return nil, ErrNotLeader
	}
	return slot, nil
}

func (d *Directory) shard(hashSlot uint16) *directoryShard {
	return &d.shards[int(hashSlot)%len(d.shards)]
}

func newAuthoritySlot(target RouteTarget) *authoritySlot {
	return &authoritySlot{
		target:             target,
		recoveryGeneration: &recoveryGeneration{},
		active:             make(map[identityKey]Route),
		byUID:              make(map[string]map[identityKey]struct{}),
		pending:            make(map[PendingRouteToken]pendingRoute),
		ownerSeq:           make(map[identityKey]uint64),
		tombstoneSeq:       make(map[identityKey]uint64),
		expiryHeap:         make(expiryBucketHeap, 0),
		expiryBySeen:       make(map[int64]*expiryBucket),
		expiryByKey:        make(map[identityKey]*expiryBucket),
	}
}

func (s *authoritySlot) registerLocked(route Route) (RegisterResult, error) {
	key := makeRouteIdentityKey(route)
	if tombstone, ok := s.tombstoneSeq[key]; ok && route.OwnerSeq <= tombstone {
		return RegisterResult{}, ErrStaleRoute
	}
	if route.OwnerSeq < s.ownerSeq[key] {
		return RegisterResult{}, ErrStaleRoute
	}
	s.ownerSeq[key] = route.OwnerSeq
	route = normalizeRouteSeen(route)

	conflictKeys := s.conflictsLocked(route)
	if len(conflictKeys) == 0 {
		s.upsertActiveLocked(route)
		return RegisterResult{}, nil
	}

	token := s.nextPendingToken()
	s.pending[token] = pendingRoute{
		route:     route,
		conflicts: conflictKeys,
	}
	actions := make([]RouteAction, 0, len(conflictKeys))
	for _, conflictKey := range conflictKeys {
		actions = append(actions, actionForReplacement(route, s.active[conflictKey]))
	}
	return RegisterResult{
		PendingToken: token,
		Actions:      actions,
	}, nil
}

func (s *authoritySlot) commitRouteLocked(token PendingRouteToken) error {
	pending, ok := s.pending[token]
	if !ok {
		return ErrRouteNotReady
	}
	key := makeRouteIdentityKey(pending.route)
	if tombstone, ok := s.tombstoneSeq[key]; ok && pending.route.OwnerSeq <= tombstone {
		delete(s.pending, token)
		return ErrStaleRoute
	}
	if pending.route.OwnerSeq < s.ownerSeq[key] {
		delete(s.pending, token)
		return ErrStaleRoute
	}
	acknowledged := make(map[identityKey]struct{}, len(pending.conflicts))
	for _, key := range pending.conflicts {
		acknowledged[key] = struct{}{}
	}
	for _, key := range s.conflictsLocked(pending.route) {
		if _, ok := acknowledged[key]; !ok {
			return ErrRouteNotReady
		}
	}
	for _, key := range pending.conflicts {
		if existing, ok := s.active[key]; ok {
			s.removeActiveLocked(key, existing)
		}
	}
	s.upsertActiveLocked(pending.route)
	delete(s.pending, token)
	return nil
}

func (s *authoritySlot) touchLocked(route Route) {
	if route.UID == "" {
		return
	}
	key := makeRouteIdentityKey(route)
	if tombstone, ok := s.tombstoneSeq[key]; ok && route.OwnerSeq <= tombstone {
		return
	}
	if route.OwnerSeq < s.ownerSeq[key] {
		return
	}
	s.ownerSeq[key] = route.OwnerSeq
	route = normalizeRouteSeen(route)
	if existing, ok := s.active[key]; ok {
		if route.LastSeenUnix < existing.LastSeenUnix {
			route.LastSeenUnix = existing.LastSeenUnix
		}
		s.active[key] = route
		s.scheduleExpiryLocked(key, route)
		return
	}
	if len(s.conflictsLocked(route)) != 0 {
		return
	}
	s.upsertActiveLocked(route)
}

func (s *authoritySlot) conflictsLocked(route Route) []identityKey {
	keys := s.byUID[route.UID]
	if len(keys) == 0 {
		return nil
	}
	incomingKey := makeRouteIdentityKey(route)
	var conflictKeys []identityKey
	for key := range keys {
		if key == incomingKey {
			continue
		}
		existing := s.active[key]
		if conflicts(route, existing) {
			conflictKeys = append(conflictKeys, key)
		}
	}
	if len(conflictKeys) > 1 {
		slices.SortFunc(conflictKeys, compareIdentityKey)
	}
	return conflictKeys
}

func (s *authoritySlot) upsertActiveLocked(route Route) {
	route = normalizeRouteSeen(route)
	key := makeRouteIdentityKey(route)
	if _, ok := s.active[key]; ok {
		s.active[key] = route
		s.scheduleExpiryLocked(key, route)
		return
	}
	s.active[key] = route
	routes := s.byUID[route.UID]
	if routes == nil {
		routes = make(map[identityKey]struct{}, 1)
		s.byUID[route.UID] = routes
	}
	routes[key] = struct{}{}
	s.scheduleExpiryLocked(key, route)
}

func (s *authoritySlot) removeActiveLocked(key identityKey, route Route) {
	s.unscheduleExpiryLocked(key)
	s.removeActiveWithoutExpiryLocked(key, route)
}

func (s *authoritySlot) removeActiveWithoutExpiryLocked(key identityKey, route Route) {
	delete(s.active, key)
	if routes := s.byUID[route.UID]; routes != nil {
		delete(routes, key)
		if len(routes) == 0 {
			delete(s.byUID, route.UID)
		}
	}
}

func (s *authoritySlot) nextPendingToken() PendingRouteToken {
	s.nextID++
	return PendingRouteToken(strconv.FormatUint(s.nextID, 10))
}

func sameAuthorityIdentity(left, right RouteTarget) bool {
	return left.HashSlot == right.HashSlot &&
		left.SlotID == right.SlotID &&
		left.LeaderNodeID == right.LeaderNodeID &&
		left.LeaderTerm == right.LeaderTerm &&
		left.ConfigEpoch == right.ConfigEpoch
}

func conflicts(incoming, existing Route) bool {
	if incoming.UID != existing.UID || incoming.DeviceFlag != existing.DeviceFlag {
		return false
	}
	switch incoming.DeviceLevel {
	case deviceLevelMaster:
		return true
	case deviceLevelSlave:
		return incoming.DeviceID == existing.DeviceID
	default:
		return false
	}
}

func actionForReplacement(incoming, existing Route) RouteAction {
	kind := ActionKindClose
	if incoming.DeviceLevel == deviceLevelMaster && incoming.DeviceID != existing.DeviceID {
		kind = ActionKindKickThenClose
	}
	return RouteAction{
		UID:         existing.UID,
		OwnerNodeID: existing.OwnerNodeID,
		OwnerBootID: existing.OwnerBootID,
		SessionID:   existing.SessionID,
		Kind:        kind,
		Reason:      "presence_conflict",
	}
}

func normalizeRouteSeen(route Route) Route {
	if route.LastSeenUnix == 0 {
		route.LastSeenUnix = route.ConnectedUnix
	}
	return route
}

func makeRouteIdentityKey(route Route) identityKey {
	return identityKey{
		uid:         route.UID,
		ownerNodeID: route.OwnerNodeID,
		ownerBootID: route.OwnerBootID,
		sessionID:   route.SessionID,
	}
}

func makeIdentityKey(identity RouteIdentity) identityKey {
	return identityKey{
		uid:         identity.UID,
		ownerNodeID: identity.OwnerNodeID,
		ownerBootID: identity.OwnerBootID,
		sessionID:   identity.SessionID,
	}
}

func sortRoutes(routes []Route) {
	if len(routes) < 2 {
		return
	}
	slices.SortFunc(routes, func(left, right Route) int {
		leftKey, rightKey := makeRouteIdentityKey(left), makeRouteIdentityKey(right)
		if lessIdentityKey(leftKey, rightKey) {
			return -1
		}
		if lessIdentityKey(rightKey, leftKey) {
			return 1
		}
		return 0
	})
}

func compareIdentityKey(left, right identityKey) int {
	if lessIdentityKey(left, right) {
		return -1
	}
	if lessIdentityKey(right, left) {
		return 1
	}
	return 0
}

func lessIdentityKey(left, right identityKey) bool {
	if left.uid != right.uid {
		return left.uid < right.uid
	}
	if left.sessionID != right.sessionID {
		return left.sessionID < right.sessionID
	}
	if left.ownerNodeID != right.ownerNodeID {
		return left.ownerNodeID < right.ownerNodeID
	}
	if left.ownerBootID != right.ownerBootID {
		return left.ownerBootID < right.ownerBootID
	}
	return false
}
