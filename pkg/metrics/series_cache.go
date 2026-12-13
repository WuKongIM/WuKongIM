package metrics

import (
	"sync"
	"sync/atomic"
)

const defaultSeriesCacheMaxEntries = 1024

// cowSeriesCache caches bound Prometheus metric series behind a copy-on-write
// immutable map so steady-state hot-path lookups are lock-free and allocate
// zero bytes. Unseen label tuples lazily bind on first observation without
// pre-materializing unused series, and cache growth is strictly bounded.
type cowSeriesCache[K comparable, V any] struct {
	mu  sync.Mutex
	ptr atomic.Pointer[map[K]*V]
}

// get performs a lock-free cache lookup designed to inline at hot call sites.
func (c *cowSeriesCache[K, V]) get(key K) (*V, bool) {
	if m := c.ptr.Load(); m != nil {
		v, ok := (*m)[key]
		return v, ok
	}
	return nil, false
}

// getOrCreateSlow binds and publishes an unseen series under the write mutex.
// Once the cache reaches defaultSeriesCacheMaxEntries, it returns the built
// series without growing the map.
func (c *cowSeriesCache[K, V]) getOrCreateSlow(key K, build func() *V) *V {
	c.mu.Lock()
	defer c.mu.Unlock()

	old := c.ptr.Load()
	if old != nil {
		if v, ok := (*old)[key]; ok {
			return v
		}
		if len(*old) >= defaultSeriesCacheMaxEntries {
			return build()
		}
	}

	v := build()
	nextCap := 1
	if old != nil {
		nextCap = len(*old) + 1
	}
	next := make(map[K]*V, nextCap)
	if old != nil {
		for k, existing := range *old {
			next[k] = existing
		}
	}
	next[key] = v
	c.ptr.Store(&next)
	return v
}

func (c *cowSeriesCache[K, V]) len() int {
	if m := c.ptr.Load(); m != nil {
		return len(*m)
	}
	return 0
}
