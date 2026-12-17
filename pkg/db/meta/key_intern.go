package meta

import "sync"

const (
	metaKeyInternSetBits    = 13 // 8192 sets * 4 ways = 32,768 slots
	metaKeyInternSetCount   = 1 << metaKeyInternSetBits
	metaKeyInternSetMask    = metaKeyInternSetCount - 1
	metaKeyInternWayCount   = 4
	metaKeyInternMaxLen     = 96
	metaKeyInternShardCount = 64
	metaKeyInternShardMask  = metaKeyInternShardCount - 1
)

type metaKeyInternSet struct {
	entries [metaKeyInternWayCount]string
	seen    [metaKeyInternWayCount]uint64
	next    uint8
	seenPos uint8
}

// metaKeyStringInternTable is a bounded 4-way 2-hit string interner for hot
// metadata primary/index key strings (ChannelID, UID) decoded during periodic
// scans. Strings longer than metaKeyInternMaxLen bypass the table.
type metaKeyStringInternTable struct {
	locks [metaKeyInternShardCount]sync.RWMutex
	sets  [metaKeyInternSetCount]metaKeyInternSet
}

var metaKeyStringInterner metaKeyStringInternTable

func hashMetaKeyBytes(raw []byte) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for _, b := range raw {
		h ^= uint64(b)
		h *= prime64
	}
	// Murmur3 fmix64 avalanche for uniform set distribution across sequential IDs.
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	h *= 0xc4ceb9fe1a85ec53
	h ^= h >> 33
	return h
}

func (t *metaKeyStringInternTable) intern(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if len(raw) > metaKeyInternMaxLen {
		return string(raw)
	}
	h := hashMetaKeyBytes(raw)
	setIdx := h & metaKeyInternSetMask
	mu := &t.locks[setIdx&metaKeyInternShardMask]

	mu.RLock()
	set := &t.sets[setIdx]
	for i := 0; i < metaKeyInternWayCount; i++ {
		s := set.entries[i]
		if len(s) == len(raw) && s == string(raw) {
			mu.RUnlock()
			return s
		}
	}
	mu.RUnlock()

	mu.Lock()
	set = &t.sets[setIdx]
	for i := 0; i < metaKeyInternWayCount; i++ {
		s := set.entries[i]
		if len(s) == len(raw) && s == string(raw) {
			mu.Unlock()
			return s
		}
	}
	admit := false
	for i := 0; i < metaKeyInternWayCount; i++ {
		if set.seen[i] == h {
			admit = true
			set.seen[i] = 0
			break
		}
	}
	if !admit {
		set.seen[set.seenPos] = h
		set.seenPos = (set.seenPos + 1) & (metaKeyInternWayCount - 1)
		mu.Unlock()
		return string(raw)
	}
	s := string(raw)
	set.entries[set.next] = s
	set.next = (set.next + 1) & (metaKeyInternWayCount - 1)
	mu.Unlock()
	return s
}
