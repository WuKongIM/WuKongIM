package message

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const permissionCacheMaxEntries = 65536

type permissionCache struct {
	next PermissionStore
	ttl  time.Duration
	now  func() time.Time

	mu         sync.RWMutex
	generation uint64
	channels   map[permissionCacheChannelKey]permissionCacheEntry[metadb.Channel]
	contains   map[permissionCacheContainsKey]permissionCacheEntry[bool]
	hasAny     map[permissionCacheChannelKey]permissionCacheEntry[bool]
}

type permissionCacheChannelKey struct {
	channelID   string
	channelType int64
}

func (k permissionCacheChannelKey) String() string {
	return k.channelID + "#" + strconv.FormatInt(k.channelType, 10)
}

type permissionCacheContainsKey struct {
	channelID   string
	channelType int64
	uid         string
}

func (k permissionCacheContainsKey) String() string {
	return permissionCacheChannelKey{channelID: k.channelID, channelType: k.channelType}.String() + "#" + k.uid
}

type permissionCacheEntry[T any] struct {
	value     T
	err       error
	expiresAt time.Time
}

func (c *permissionCache) resetAfterRestore() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	clear(c.channels)
	clear(c.contains)
	clear(c.hasAny)
}

func newPermissionCache(next PermissionStore, ttl time.Duration, now func() time.Time) PermissionStore {
	if next == nil || ttl <= 0 {
		return next
	}
	if now == nil {
		now = time.Now
	}
	return &permissionCache{
		next:     next,
		ttl:      ttl,
		now:      now,
		channels: make(map[permissionCacheChannelKey]permissionCacheEntry[metadb.Channel]),
		contains: make(map[permissionCacheContainsKey]permissionCacheEntry[bool]),
		hasAny:   make(map[permissionCacheChannelKey]permissionCacheEntry[bool]),
	}
}

func (c *permissionCache) GetChannelForPermission(ctx context.Context, channelID string, channelType int64) (metadb.Channel, error) {
	key := permissionCacheChannelKey{channelID: channelID, channelType: channelType}
	now := c.now()
	if value, err, ok, generation := permissionCacheGet(c, c.channels, key, now); ok {
		return value, err
	} else {
		value, err := c.next.GetChannelForPermission(ctx, channelID, channelType)
		if errors.Is(err, metadb.ErrNotFound) {
			permissionCachePut(c, c.channels, key, metadb.Channel{}, err, now.Add(c.ttl), generation)
			return metadb.Channel{}, err
		}
		if err != nil {
			return metadb.Channel{}, err
		}
		permissionCachePut(c, c.channels, key, value, nil, now.Add(c.ttl), generation)
		return value, nil
	}
}

func (c *permissionCache) ContainsChannelSubscriber(ctx context.Context, channelID string, channelType int64, uid string) (bool, error) {
	key := permissionCacheContainsKey{channelID: channelID, channelType: channelType, uid: uid}
	now := c.now()
	if value, _, ok, generation := permissionCacheGet(c, c.contains, key, now); ok {
		return value, nil
	} else {
		value, err := c.next.ContainsChannelSubscriber(ctx, channelID, channelType, uid)
		if err != nil {
			return false, err
		}
		permissionCachePut(c, c.contains, key, value, nil, now.Add(c.ttl), generation)
		return value, nil
	}
}

func (c *permissionCache) HasChannelSubscribers(ctx context.Context, channelID string, channelType int64) (bool, error) {
	key := permissionCacheChannelKey{channelID: channelID, channelType: channelType}
	now := c.now()
	if value, _, ok, generation := permissionCacheGet(c, c.hasAny, key, now); ok {
		return value, nil
	} else {
		value, err := c.next.HasChannelSubscribers(ctx, channelID, channelType)
		if err != nil {
			return false, err
		}
		permissionCachePut(c, c.hasAny, key, value, nil, now.Add(c.ttl), generation)
		return value, nil
	}
}

func permissionCacheGet[K comparable, V any](c *permissionCache, values map[K]permissionCacheEntry[V], key K, now time.Time) (V, error, bool, uint64) {
	c.mu.RLock()
	generation := c.generation
	entry, ok := values[key]
	c.mu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		var zero V
		return zero, nil, false, generation
	}
	return entry.value, entry.err, true, generation
}

// readBatch populates cached subscriber facts in out under a single shared RLock
// and returns the remaining misses along with their positions and cache generation.
func (c *permissionCache) readBatch(reads []PermissionRead, out []PermissionReadResult, now time.Time) ([]PermissionRead, []int, uint64) {
	var (
		misses  []PermissionRead
		indexes []int
	)
	c.mu.RLock()
	generation := c.generation
	for i, q := range reads {
		hit := false
		switch q.Kind {
		case PermissionReadSubscriberContains:
			entry, ok := c.contains[permissionCacheContainsKey{q.ChannelID, q.ChannelType, q.UID}]
			if ok && now.Before(entry.expiresAt) {
				out[i] = PermissionReadResult{Value: entry.value, Err: entry.err}
				hit = true
			}
		case PermissionReadSubscriberHasAny:
			entry, ok := c.hasAny[permissionCacheChannelKey{q.ChannelID, q.ChannelType}]
			if ok && now.Before(entry.expiresAt) {
				out[i] = PermissionReadResult{Value: entry.value, Err: entry.err}
				hit = true
			}
		}
		if !hit {
			if misses == nil {
				rem := len(reads) - i
				capHint := rem/2 + 1
				if capHint > rem {
					capHint = rem
				}
				misses = make([]PermissionRead, 0, capHint)
				indexes = make([]int, 0, capHint)
			}
			indexes = append(indexes, i)
			misses = append(misses, q)
		}
	}
	c.mu.RUnlock()
	return misses, indexes, generation
}

// putBatch writes cacheable batch misses under a single Lock, skipping the lock
// altogether when no cacheable subscriber facts missed.
func (c *permissionCache) putBatch(reads []PermissionRead, indexes []int, out []PermissionReadResult, expiresAt time.Time, generation uint64) {
	hasCacheable := false
	for _, i := range indexes {
		if out[i].Err != nil {
			continue
		}
		switch reads[i].Kind {
		case PermissionReadSubscriberContains, PermissionReadSubscriberHasAny:
			hasCacheable = true
		}
		if hasCacheable {
			break
		}
	}
	if !hasCacheable {
		return
	}

	c.mu.Lock()
	if c.generation != generation {
		c.mu.Unlock()
		return
	}
	for _, i := range indexes {
		if out[i].Err != nil {
			continue
		}
		q := reads[i]
		switch q.Kind {
		case PermissionReadSubscriberContains:
			if len(c.contains) >= permissionCacheMaxEntries {
				clear(c.contains)
			}
			c.contains[permissionCacheContainsKey{q.ChannelID, q.ChannelType, q.UID}] = permissionCacheEntry[bool]{
				value:     out[i].Value,
				expiresAt: expiresAt,
			}
		case PermissionReadSubscriberHasAny:
			if len(c.hasAny) >= permissionCacheMaxEntries {
				clear(c.hasAny)
			}
			c.hasAny[permissionCacheChannelKey{q.ChannelID, q.ChannelType}] = permissionCacheEntry[bool]{
				value:     out[i].Value,
				expiresAt: expiresAt,
			}
		}
	}
	c.mu.Unlock()
}

func permissionCachePut[K comparable, V any](c *permissionCache, values map[K]permissionCacheEntry[V], key K, value V, err error, expiresAt time.Time, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.generation != generation {
		return
	}
	if len(values) >= permissionCacheMaxEntries {
		clear(values)
	}
	values[key] = permissionCacheEntry[V]{value: value, err: err, expiresAt: expiresAt}
}
