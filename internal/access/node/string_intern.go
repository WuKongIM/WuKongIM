package node

import "sync/atomic"

const (
	// nodeRPCStringInternSets and nodeRPCStringInternWays size a bounded 65,536-slot
	// 4-way set-associative cache of hot detached identity strings (ChannelID,
	// ChannelKey, UID, DeviceID, Topic) decoded from internal node RPC frames.
	// nodeRPCStringInternMaxBytes = 256 covers derived member-list allow/deny
	// ChannelIDs (__wk_internal_memberlist__/{allow,deny}/<type>/<base64(channelID)>)
	// while still rejecting oversized payloads.
	nodeRPCStringInternSets     = 16384
	nodeRPCStringInternWays     = 4
	nodeRPCStringInternMaxBytes = 256
)

type nodeRPCInternSet struct {
	ways   [nodeRPCStringInternWays]atomic.Pointer[string]
	seen   [nodeRPCStringInternWays]atomic.Uint64
	victim atomic.Uint32
}

var nodeRPCStringInternTable [nodeRPCStringInternSets]nodeRPCInternSet

// internNodeRPCBytes looks up or promotes (via 2-hit admission) a detached
// immutable identity string from raw wire bytes without aliasing the caller's
// buffer. Warm hits incur zero allocations; one-shot cold or oversized values
// return ("", false) so they pack into the caller's request arena without
// evicting warm entries.
func internNodeRPCBytes(b []byte) (string, bool) {
	if len(b) == 0 || len(b) > nodeRPCStringInternMaxBytes {
		return "", false
	}
	var h uint64 = 14695981039346656037
	for _, c := range b {
		h ^= uint64(c)
		h *= 1099511628211
	}
	// Murmur3 64-bit finalizer avalanches sequential ASCII suffixes across sets.
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	if h == 0 {
		h = 1
	}
	set := &nodeRPCStringInternTable[h&(nodeRPCStringInternSets-1)]
	emptyWay := -1
	for i := 0; i < nodeRPCStringInternWays; i++ {
		p := set.ways[i].Load()
		if p == nil {
			if emptyWay < 0 {
				emptyWay = i
			}
			continue
		}
		if *p == string(b) {
			return *p, true
		}
	}
	seenHit := false
	emptySeen := -1
	for i := 0; i < nodeRPCStringInternWays; i++ {
		v := set.seen[i].Load()
		if v == h {
			seenHit = true
			break
		}
		if v == 0 && emptySeen < 0 {
			emptySeen = i
		}
	}
	if !seenHit {
		slot := emptySeen
		if slot < 0 {
			slot = int(set.victim.Add(1) & (nodeRPCStringInternWays - 1))
		}
		set.seen[slot].Store(h)
		return "", false
	}
	detached := string(b)
	way := emptyWay
	if way < 0 {
		way = int(set.victim.Add(1) & (nodeRPCStringInternWays - 1))
	}
	set.ways[way].Store(&detached)
	return detached, true
}
