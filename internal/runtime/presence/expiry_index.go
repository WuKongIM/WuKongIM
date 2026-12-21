package presence

import "time"

// expiryBucket groups active route identities by their last observed activity second.
type expiryBucket struct {
	// seenUnix is the shared route activity second for every key in this bucket.
	seenUnix int64
	// heapIndex is this bucket's exact position in the authority slot heap.
	heapIndex int
	// keys contains the exact active route identities scheduled in this bucket.
	keys map[identityKey]struct{}
}

// expiryBucketHeap orders activity buckets from oldest to newest without interface boxing.
type expiryBucketHeap []*expiryBucket

func (h expiryBucketHeap) less(i, j int) bool {
	return h[i].seenUnix < h[j].seenUnix
}

func (h expiryBucketHeap) swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].heapIndex = i
	h[j].heapIndex = j
}

func (h *expiryBucketHeap) push(bucket *expiryBucket) {
	idx := len(*h)
	bucket.heapIndex = idx
	*h = append(*h, bucket)
	h.up(idx)
}

func (h *expiryBucketHeap) pop() *expiryBucket {
	return h.removeAt(0)
}

func (h *expiryBucketHeap) removeAt(idx int) *expiryBucket {
	old := *h
	last := len(old) - 1
	bucket := old[idx]
	if idx != last {
		old.swap(idx, last)
	}
	old[last] = nil
	bucket.heapIndex = -1
	*h = old[:last]
	if idx < last {
		if !h.down(idx) {
			h.up(idx)
		}
	}
	return bucket
}

func (h expiryBucketHeap) up(idx int) {
	for {
		parent := (idx - 1) / 2
		if parent == idx || !h.less(idx, parent) {
			return
		}
		h.swap(parent, idx)
		idx = parent
	}
}

func (h expiryBucketHeap) down(idx int) bool {
	start := idx
	n := len(h)
	for {
		left := 2*idx + 1
		if left >= n || left < 0 {
			break
		}
		smallest := left
		if right := left + 1; right < n && h.less(right, left) {
			smallest = right
		}
		if !h.less(smallest, idx) {
			break
		}
		h.swap(idx, smallest)
		idx = smallest
	}
	return idx > start
}

func routeSeenUnix(route Route) int64 {
	if route.LastSeenUnix != 0 {
		return route.LastSeenUnix
	}
	return route.ConnectedUnix
}

const (
	maxPooledExpiryBuckets    = 16
	maxPooledExpiryBucketKeys = 512
)

func (s *authoritySlot) acquireExpiryBucketLocked(seenUnix int64) *expiryBucket {
	if n := len(s.expiryBucketFree); n > 0 {
		bucket := s.expiryBucketFree[n-1]
		s.expiryBucketFree[n-1] = nil
		s.expiryBucketFree = s.expiryBucketFree[:n-1]
		bucket.seenUnix = seenUnix
		bucket.heapIndex = -1
		return bucket
	}
	return &expiryBucket{
		seenUnix:  seenUnix,
		heapIndex: -1,
		keys:      make(map[identityKey]struct{}, 1),
	}
}

func (s *authoritySlot) releaseExpiryBucketLocked(bucket *expiryBucket) {
	if bucket == nil || len(s.expiryBucketFree) >= maxPooledExpiryBuckets {
		return
	}
	if len(bucket.keys) > maxPooledExpiryBucketKeys {
		return
	}
	clear(bucket.keys)
	bucket.seenUnix = 0
	bucket.heapIndex = -1
	s.expiryBucketFree = append(s.expiryBucketFree, bucket)
}

func (s *authoritySlot) scheduleExpiryLocked(key identityKey, route Route) {
	seenUnix := routeSeenUnix(route)
	existing := s.expiryByKey[key]
	if seenUnix == 0 {
		if existing != nil {
			delete(s.expiryByKey, key)
			s.detachKeyFromExpiryBucketLocked(key, existing)
		}
		return
	}
	if existing != nil {
		if existing.seenUnix == seenUnix {
			return
		}
		s.detachKeyFromExpiryBucketLocked(key, existing)
	}
	bucket := s.expiryBySeen[seenUnix]
	if bucket == nil {
		bucket = s.acquireExpiryBucketLocked(seenUnix)
		s.expiryBySeen[seenUnix] = bucket
		s.expiryHeap.push(bucket)
	}
	bucket.keys[key] = struct{}{}
	s.expiryByKey[key] = bucket
}

func (s *authoritySlot) unscheduleExpiryLocked(key identityKey) {
	bucket := s.expiryByKey[key]
	if bucket == nil {
		return
	}
	delete(s.expiryByKey, key)
	s.detachKeyFromExpiryBucketLocked(key, bucket)
}

func (s *authoritySlot) detachKeyFromExpiryBucketLocked(key identityKey, bucket *expiryBucket) {
	delete(bucket.keys, key)
	if len(bucket.keys) != 0 {
		return
	}
	if current := s.expiryBySeen[bucket.seenUnix]; current == bucket {
		delete(s.expiryBySeen, bucket.seenUnix)
	}
	if bucket.heapIndex >= 0 {
		s.expiryHeap.removeAt(bucket.heapIndex)
	}
	s.releaseExpiryBucketLocked(bucket)
}

func (s *authoritySlot) expireLocked(now time.Time, ttl time.Duration, dir *Directory) ExpireResult {
	result := ExpireResult{}
	if ttl > 0 && !now.IsZero() {
		hasGenHook := dir != nil && (s.generation != nil || len(s.recovered) > 0)
		for len(s.expiryHeap) > 0 {
			bucket := s.expiryHeap[0]
			if !time.Unix(bucket.seenUnix, 0).Add(ttl).Before(now) {
				break
			}
			s.expiryHeap.pop()
			if current := s.expiryBySeen[bucket.seenUnix]; current == bucket {
				delete(s.expiryBySeen, bucket.seenUnix)
			}
			result.DueBuckets++
			for key := range bucket.keys {
				result.Examined++
				if s.expiryByKey[key] != bucket {
					continue
				}
				delete(s.expiryByKey, key)
				route, ok := s.active[key]
				if !ok {
					continue
				}
				if hasGenHook {
					dir.expireGenerationLocked(s, route)
				}
				s.removeActiveWithoutExpiryLocked(key, route)
				result.Expired++
			}
			s.releaseExpiryBucketLocked(bucket)
		}
		if result.Expired > 0 && s.generation == nil {
			// Rotate legacy recovery proof generation once for the whole expiry pass
			// held under the shard write lock instead of allocating per expired route.
			s.recoveryGeneration = &recoveryGeneration{}
		}
	}
	result.IndexRoutes = len(s.expiryByKey)
	result.IndexBuckets = len(s.expiryHeap)
	return result
}
