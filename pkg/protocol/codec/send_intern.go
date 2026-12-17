package codec

import "sync"

const (
	sendInternSetBits    = 13 // 8192 sets * 4 ways = 32,768 slots
	sendInternSetCount   = 1 << sendInternSetBits
	sendInternSetMask    = sendInternSetCount - 1
	sendInternWayCount   = 4
	sendInternMaxLen     = 96
	sendInternShardCount = 64
	sendInternShardMask  = sendInternShardCount - 1
)

type sendStringInternSet struct {
	entries [sendInternWayCount]string
	seen    [sendInternWayCount]uint64
	next    uint8
	seenPos uint8
}

// sendStringInternTable is a bounded 4-way 2-hit interner for repeated
// ChannelID and Topic byte slices decoded on inbound SEND frames.
type sendStringInternTable struct {
	locks [sendInternShardCount]sync.RWMutex
	sets  [sendInternSetCount]sendStringInternSet
}

var sendPacketStringInterner sendStringInternTable

func hashSendStringBytes(raw []byte) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for _, b := range raw {
		h ^= uint64(b)
		h *= prime64
	}
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	h *= 0xc4ceb9fe1a85ec53
	h ^= h >> 33
	return h
}

// lookupOrAdmit checks the bounded table for raw. On hit it returns the
// interned string and true without allocating. On miss it updates the 2-hit
// filter and returns ("", false) when the caller should pack raw into a single
// string arena, or admits and returns (s, true) on the second observation.
func (t *sendStringInternTable) lookupOrAdmit(raw []byte) (string, bool) {
	if len(raw) == 0 {
		return "", true
	}
	if len(raw) > sendInternMaxLen {
		return "", false
	}
	h := hashSendStringBytes(raw)
	setIdx := h & sendInternSetMask
	mu := &t.locks[setIdx&sendInternShardMask]

	mu.RLock()
	set := &t.sets[setIdx]
	for i := 0; i < sendInternWayCount; i++ {
		s := set.entries[i]
		if len(s) == len(raw) && s == string(raw) {
			mu.RUnlock()
			return s, true
		}
	}
	mu.RUnlock()

	mu.Lock()
	set = &t.sets[setIdx]
	for i := 0; i < sendInternWayCount; i++ {
		s := set.entries[i]
		if len(s) == len(raw) && s == string(raw) {
			mu.Unlock()
			return s, true
		}
	}
	admit := false
	for i := 0; i < sendInternWayCount; i++ {
		if set.seen[i] == h {
			admit = true
			set.seen[i] = 0
			break
		}
	}
	if !admit {
		set.seen[set.seenPos] = h
		set.seenPos = (set.seenPos + 1) & (sendInternWayCount - 1)
		mu.Unlock()
		return "", false
	}
	s := string(raw)
	set.entries[set.next] = s
	set.next = (set.next + 1) & (sendInternWayCount - 1)
	mu.Unlock()
	return s, true
}
