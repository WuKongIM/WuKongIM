package message

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	channelmembers "github.com/WuKongIM/WuKongIM/internal/contracts/channelmembers"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const (
	permissionCacheMaxEntries  = 65536
	memberListIDCacheShards    = 16
	memberListIDCacheShardCap  = permissionCacheMaxEntries / memberListIDCacheShards
	memberListIDCacheMaxKeyLen = 256
)

type memberListIDPair struct {
	deny  string
	allow string
}

type memberListIDShard struct {
	mu      sync.RWMutex
	entries map[channelmembers.ChannelKey]memberListIDPair
}

// memberListIDCache is a bounded sharded cache of pure deterministic
// DenylistChannelID / AllowlistChannelID strings to avoid repeated base64
// encoding allocations during SEND permission planning and evaluation.
type memberListIDCache struct {
	shards [memberListIDCacheShards]memberListIDShard
}

func newMemberListIDCache() *memberListIDCache {
	c := &memberListIDCache{}
	for i := range c.shards {
		c.shards[i].entries = make(map[channelmembers.ChannelKey]memberListIDPair, 64)
	}
	return c
}

func (c *memberListIDCache) shardFor(key channelmembers.ChannelKey) *memberListIDShard {
	// FNV-1a over ChannelType + ChannelID; zero allocations.
	var h uint32 = 2166136261
	h ^= uint32(key.ChannelType)
	h *= 16777619
	for i := 0; i < len(key.ChannelID); i++ {
		h ^= uint32(key.ChannelID[i])
		h *= 16777619
	}
	return &c.shards[h&(memberListIDCacheShards-1)]
}

func (c *memberListIDCache) denyID(key channelmembers.ChannelKey) string {
	if c == nil || len(key.ChannelID) > memberListIDCacheMaxKeyLen {
		return channelmembers.DenylistChannelID(key)
	}
	sh := c.shardFor(key)
	sh.mu.RLock()
	pair := sh.entries[key]
	sh.mu.RUnlock()
	if pair.deny != "" {
		return pair.deny
	}
	id := channelmembers.DenylistChannelID(key)
	sh.mu.Lock()
	if cur := sh.entries[key]; cur.deny != "" {
		id = cur.deny
	} else {
		if len(sh.entries) >= memberListIDCacheShardCap {
			clear(sh.entries)
		}
		cur.deny = id
		ownedKey := channelmembers.ChannelKey{ChannelID: strings.Clone(key.ChannelID), ChannelType: key.ChannelType}
		sh.entries[ownedKey] = cur
	}
	sh.mu.Unlock()
	return id
}

func (c *memberListIDCache) allowID(key channelmembers.ChannelKey) string {
	if c == nil || len(key.ChannelID) > memberListIDCacheMaxKeyLen {
		return channelmembers.AllowlistChannelID(key)
	}
	sh := c.shardFor(key)
	sh.mu.RLock()
	pair := sh.entries[key]
	sh.mu.RUnlock()
	if pair.allow != "" {
		return pair.allow
	}
	id := channelmembers.AllowlistChannelID(key)
	sh.mu.Lock()
	if cur := sh.entries[key]; cur.allow != "" {
		id = cur.allow
	} else {
		if len(sh.entries) >= memberListIDCacheShardCap {
			clear(sh.entries)
		}
		cur.allow = id
		ownedKey := channelmembers.ChannelKey{ChannelID: strings.Clone(key.ChannelID), ChannelType: key.ChannelType}
		sh.entries[ownedKey] = cur
	}
	sh.mu.Unlock()
	return id
}

func (a *App) denylistChannelID(key channelmembers.ChannelKey) string {
	if a == nil || a.memberListIDs == nil {
		return channelmembers.DenylistChannelID(key)
	}
	return a.memberListIDs.denyID(key)
}

func (a *App) allowlistChannelID(key channelmembers.ChannelKey) string {
	if a == nil || a.memberListIDs == nil {
		return channelmembers.AllowlistChannelID(key)
	}
	return a.memberListIDs.allowID(key)
}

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

// readBatchMissIndexes populates cached subscriber facts in out under a single
// shared RLock and appends cache-miss positions to indexesBuf. The result slice
// is allocated lazily only when at least one cache hit occurs.
func (c *permissionCache) readBatchMissIndexes(reads []PermissionRead, now time.Time, indexesBuf []int) ([]PermissionReadResult, []int, uint64) {
	return c.readBatchMissIndexesInto(reads, now, indexesBuf, nil)
}

// readBatchMissIndexesInto reuses dst when it has sufficient capacity, avoiding
// a per-SEND result-slice allocation on cached auxiliary permission hits.
func (c *permissionCache) readBatchMissIndexesInto(reads []PermissionRead, now time.Time, indexesBuf []int, dst []PermissionReadResult) ([]PermissionReadResult, []int, uint64) {
	var out []PermissionReadResult
	indexes := indexesBuf[:0]
	c.mu.RLock()
	generation := c.generation
	for i, q := range reads {
		hit := false
		var res PermissionReadResult
		switch q.Kind {
		case PermissionReadSubscriberContains:
			entry, ok := c.contains[permissionCacheContainsKey{q.ChannelID, q.ChannelType, q.UID}]
			if ok && now.Before(entry.expiresAt) {
				res = PermissionReadResult{Value: entry.value, Err: entry.err}
				hit = true
			}
		case PermissionReadSubscriberHasAny:
			entry, ok := c.hasAny[permissionCacheChannelKey{q.ChannelID, q.ChannelType}]
			if ok && now.Before(entry.expiresAt) {
				res = PermissionReadResult{Value: entry.value, Err: entry.err}
				hit = true
			}
		}
		if hit {
			if out == nil {
				if cap(dst) >= len(reads) {
					out = dst[:len(reads)]
					clear(out)
				} else {
					out = make([]PermissionReadResult, len(reads))
				}
			}
			out[i] = res
			continue
		}
		indexes = append(indexes, i)
	}
	c.mu.RUnlock()
	return out, indexes, generation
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
