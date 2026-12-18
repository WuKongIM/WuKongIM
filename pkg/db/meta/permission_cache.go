package meta

import (
	"strings"
	"sync"
	"sync/atomic"
)

const (
	// Bit layout of slotEmptyWitness entries (one atomic.Uint64 per standard 0..255 HashSlot):
	//   bit 0:       cleanBit (1 = slot proved empty at current gen with writers == 0)
	//   bits 1..15:  active writers count (max 32,767 concurrent writers)
	//   bits 16..63: monotonic generation counter (48 bits)
	witnessCleanBit   uint64 = 1
	witnessWriterStep uint64 = 1 << 1
	witnessWriterMask uint64 = 0x7FFF << 1
	witnessGenShift          = 16
	witnessGenStep    uint64 = 1 << witnessGenShift

	permCacheShards      = 64
	permCacheShardMask   = permCacheShards - 1
	permSubSetsPerShard  = 128 // 64 * 128 * 4 = 32,768 subscriber entries
	permHasSetsPerShard  = 32  // 64 * 32 * 4  =  8,192 has-subscribers entries
	permChanSetsPerShard = 32  // 64 * 32 * 4  =  8,192 channel policy entries
	permCacheWays        = 4
)

// slotEmptyWitness tracks per-HashSlot mutation generations and self-healing
// emptiness proofs for standard 0..255 HashSlots. Writers call beginWrite before
// committing and endWrite in defer after committing, preventing any concurrent
// probe from caching stale emptiness across an in-flight write.
type slotEmptyWitness struct {
	slots         [fastHashSlotCount]atomic.Uint64
	untrackedMu   sync.Mutex
	lastUntracked atomic.Uint64
}

func (w *slotEmptyWitness) beginWrite(hs HashSlot) {
	if w == nil || int(hs) >= len(w.slots) {
		return
	}
	slot := &w.slots[hs]
	for {
		old := slot.Load()
		next := ((old &^ witnessCleanBit) + witnessGenStep) + witnessWriterStep
		if slot.CompareAndSwap(old, next) {
			return
		}
	}
}

func (w *slotEmptyWitness) endWrite(hs HashSlot) {
	if w == nil || int(hs) >= len(w.slots) {
		return
	}
	slot := &w.slots[hs]
	for {
		old := slot.Load()
		next := ((old &^ witnessCleanBit) + witnessGenStep) - witnessWriterStep
		if slot.CompareAndSwap(old, next) {
			return
		}
	}
}

func (w *slotEmptyWitness) beginBulk(slots []HashSlot) {
	if w == nil {
		return
	}
	if len(slots) == 0 {
		for i := 0; i < len(w.slots); i++ {
			w.beginWrite(HashSlot(i))
		}
		return
	}
	for _, hs := range slots {
		w.beginWrite(hs)
	}
}

func (w *slotEmptyWitness) endBulk(slots []HashSlot) {
	if w == nil {
		return
	}
	if len(slots) == 0 {
		for i := 0; i < len(w.slots); i++ {
			w.endWrite(HashSlot(i))
		}
		return
	}
	for _, hs := range slots {
		w.endWrite(hs)
	}
}

// syncUntracked invalidates all slots whenever a direct untracked engine.Batch
// commit bypassed MetaDB's typed mutation hooks.
func (w *slotEmptyWitness) syncUntracked(untrackedNow uint64) {
	if w.lastUntracked.Load() == untrackedNow {
		return
	}
	w.untrackedMu.Lock()
	if w.lastUntracked.Load() != untrackedNow {
		for i := 0; i < len(w.slots); i++ {
			slot := &w.slots[i]
			for {
				old := slot.Load()
				next := (old &^ witnessCleanBit) + witnessGenStep
				if slot.CompareAndSwap(old, next) {
					break
				}
			}
		}
		w.lastUntracked.Store(untrackedNow)
	}
	w.untrackedMu.Unlock()
}

func (w *slotEmptyWitness) isClean(hs HashSlot, importCount *atomic.Int32, untrackedNow uint64) bool {
	if w == nil || int(hs) >= len(w.slots) || importCount.Load() != 0 {
		return false
	}
	w.syncUntracked(untrackedNow)
	state := w.slots[hs].Load()
	return (state&witnessCleanBit) != 0 &&
		(state&witnessWriterMask) == 0 &&
		importCount.Load() == 0 &&
		w.lastUntracked.Load() == untrackedNow
}

func (w *slotEmptyWitness) captureProbe(hs HashSlot, importCount *atomic.Int32, untrackedNow uint64) (uint64, bool) {
	if w == nil || int(hs) >= len(w.slots) || importCount.Load() != 0 {
		return 0, false
	}
	w.syncUntracked(untrackedNow)
	state := w.slots[hs].Load()
	if (state&witnessWriterMask) != 0 || (state&witnessCleanBit) != 0 {
		return 0, false
	}
	return state, true
}

func (w *slotEmptyWitness) proveEmpty(hs HashSlot, state0 uint64, importCount *atomic.Int32, untracked0, untrackedNow uint64) {
	if w == nil || int(hs) >= len(w.slots) || importCount.Load() != 0 || untrackedNow != untracked0 {
		return
	}
	if w.lastUntracked.Load() != untrackedNow {
		return
	}
	w.slots[hs].CompareAndSwap(state0, state0|witnessCleanBit)
}

func (w *slotEmptyWitness) captureReadGen(hs HashSlot, importCount *atomic.Int32) (uint64, bool) {
	if w == nil || int(hs) >= len(w.slots) || importCount.Load() != 0 {
		return 0, false
	}
	state := w.slots[hs].Load()
	if (state & witnessWriterMask) != 0 {
		return 0, false
	}
	return state >> witnessGenShift, true
}

func (w *slotEmptyWitness) stillAtReadGen(hs HashSlot, gen uint64, importCount *atomic.Int32) bool {
	if w == nil || int(hs) >= len(w.slots) || importCount.Load() != 0 {
		return false
	}
	state := w.slots[hs].Load()
	return (state&witnessWriterMask) == 0 && (state>>witnessGenShift) == gen
}

type permSubEntry struct {
	hash      uint64
	gen       uint64
	untracked uint64
	chType    int64
	chID      string
	uid       string
	slot      uint16
	exists    bool
	valid     bool
}

type permHasSubEntry struct {
	hash      uint64
	gen       uint64
	untracked uint64
	chType    int64
	chID      string
	slot      uint16
	has       bool
	valid     bool
}

type permChanEntry struct {
	hash      uint64
	gen       uint64
	untracked uint64
	rtGen     uint64
	chType    int64
	chID      string
	ch        Channel
	fence     PersonDirectoryAppendFence
	slot      uint16
	found     bool
	fenceSet  bool
	valid     bool
}

type permCacheShard struct {
	mu           sync.Mutex
	subSets      [permSubSetsPerShard][permCacheWays]permSubEntry
	subVictim    [permSubSetsPerShard]uint8
	hasSubSets   [permHasSetsPerShard][permCacheWays]permHasSubEntry
	hasSubVictim [permHasSetsPerShard]uint8
	chanSets     [permChanSetsPerShard][permCacheWays]permChanEntry
	chanVictim   [permChanSetsPerShard]uint8
}

// permissionReadCache is a fixed-memory, 64-way sharded, 4-way set-associative
// read cache for quiescent ReadPermissionSnapshotInto facts. Every entry is
// fenced by its HashSlot table mutation generation and engine.UntrackedWriteGen
// so reads never serve stale rows across typed mutations or raw engine writes.
type permissionReadCache struct {
	shards [permCacheShards]permCacheShard
}

func hashPermChannelKey(slot uint16, chType int64, chID string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	h = (h ^ uint64(slot)) * prime64
	h = (h ^ uint64(chType)) * prime64
	for i := 0; i < len(chID); i++ {
		h = (h ^ uint64(chID[i])) * prime64
	}
	return h
}

func hashPermSubKey(slot uint16, chType int64, chID, uid string) uint64 {
	const prime64 = 1099511628211
	h := hashPermChannelKey(slot, chType, chID)
	h = (h ^ 0xFF) * prime64
	for i := 0; i < len(uid); i++ {
		h = (h ^ uint64(uid[i])) * prime64
	}
	return h
}

func (c *permissionReadCache) getSub(slot uint16, chType int64, chID, uid string, gen, untracked uint64) (bool, bool) {
	if c == nil {
		return false, false
	}
	h := hashPermSubKey(slot, chType, chID, uid)
	shard := &c.shards[h&permCacheShardMask]
	setIdx := (h >> 6) & (permSubSetsPerShard - 1)
	shard.mu.Lock()
	set := &shard.subSets[setIdx]
	for i := range set {
		e := &set[i]
		if e.valid && e.hash == h && e.slot == slot && e.chType == chType &&
			e.gen == gen && e.untracked == untracked && e.chID == chID && e.uid == uid {
			exists := e.exists
			shard.mu.Unlock()
			return exists, true
		}
	}
	shard.mu.Unlock()
	return false, false
}

func (c *permissionReadCache) putSub(slot uint16, chType int64, chID, uid string, gen, untracked uint64, exists bool) {
	if c == nil || len(chID) > 512 || len(uid) > 512 {
		return
	}
	h := hashPermSubKey(slot, chType, chID, uid)
	shard := &c.shards[h&permCacheShardMask]
	setIdx := (h >> 6) & (permSubSetsPerShard - 1)
	shard.mu.Lock()
	set := &shard.subSets[setIdx]
	emptyWay := -1
	for i := range set {
		e := &set[i]
		if !e.valid {
			if emptyWay < 0 {
				emptyWay = i
			}
			continue
		}
		if e.hash == h && e.slot == slot && e.chType == chType && e.chID == chID && e.uid == uid {
			e.gen = gen
			e.untracked = untracked
			e.exists = exists
			shard.mu.Unlock()
			return
		}
	}
	way := emptyWay
	if way < 0 {
		way = int(shard.subVictim[setIdx] & (permCacheWays - 1))
		shard.subVictim[setIdx] = uint8(way + 1)
	}
	set[way] = permSubEntry{
		hash:      h,
		gen:       gen,
		untracked: untracked,
		chType:    chType,
		chID:      strings.Clone(chID),
		uid:       strings.Clone(uid),
		slot:      slot,
		exists:    exists,
		valid:     true,
	}
	shard.mu.Unlock()
}

func (c *permissionReadCache) getHasSub(slot uint16, chType int64, chID string, gen, untracked uint64) (bool, bool) {
	if c == nil {
		return false, false
	}
	h := hashPermChannelKey(slot, chType, chID)
	shard := &c.shards[h&permCacheShardMask]
	setIdx := (h >> 6) & (permHasSetsPerShard - 1)
	shard.mu.Lock()
	set := &shard.hasSubSets[setIdx]
	for i := range set {
		e := &set[i]
		if e.valid && e.hash == h && e.slot == slot && e.chType == chType &&
			e.gen == gen && e.untracked == untracked && e.chID == chID {
			has := e.has
			shard.mu.Unlock()
			return has, true
		}
	}
	shard.mu.Unlock()
	return false, false
}

func (c *permissionReadCache) putHasSub(slot uint16, chType int64, chID string, gen, untracked uint64, has bool) {
	if c == nil || len(chID) > 512 {
		return
	}
	h := hashPermChannelKey(slot, chType, chID)
	shard := &c.shards[h&permCacheShardMask]
	setIdx := (h >> 6) & (permHasSetsPerShard - 1)
	shard.mu.Lock()
	set := &shard.hasSubSets[setIdx]
	emptyWay := -1
	for i := range set {
		e := &set[i]
		if !e.valid {
			if emptyWay < 0 {
				emptyWay = i
			}
			continue
		}
		if e.hash == h && e.slot == slot && e.chType == chType && e.chID == chID {
			e.gen = gen
			e.untracked = untracked
			e.has = has
			shard.mu.Unlock()
			return
		}
	}
	way := emptyWay
	if way < 0 {
		way = int(shard.hasSubVictim[setIdx] & (permCacheWays - 1))
		shard.hasSubVictim[setIdx] = uint8(way + 1)
	}
	set[way] = permHasSubEntry{
		hash:      h,
		gen:       gen,
		untracked: untracked,
		chType:    chType,
		chID:      strings.Clone(chID),
		slot:      slot,
		has:       has,
		valid:     true,
	}
	shard.mu.Unlock()
}

func (c *permissionReadCache) getChannel(slot uint16, chType int64, chID string, gen, rtGen, untracked uint64) (ch Channel, found bool, fence PersonDirectoryAppendFence, fenceValid bool, hit bool) {
	if c == nil {
		return Channel{}, false, PersonDirectoryAppendFence{}, false, false
	}
	h := hashPermChannelKey(slot, chType, chID)
	shard := &c.shards[h&permCacheShardMask]
	setIdx := (h >> 6) & (permChanSetsPerShard - 1)
	shard.mu.Lock()
	set := &shard.chanSets[setIdx]
	for i := range set {
		e := &set[i]
		if e.valid && e.hash == h && e.slot == slot && e.chType == chType &&
			e.gen == gen && e.untracked == untracked && e.chID == chID {
			found = e.found
			if found {
				ch = e.ch
				if e.fenceSet && e.rtGen == rtGen {
					fence = e.fence
					fenceValid = true
				}
			}
			shard.mu.Unlock()
			return ch, found, fence, fenceValid, true
		}
	}
	shard.mu.Unlock()
	return Channel{}, false, PersonDirectoryAppendFence{}, false, false
}

func (c *permissionReadCache) putChannel(slot uint16, chType int64, chID string, gen, rtGen, untracked uint64, found bool, ch Channel, fenceSet bool, fence PersonDirectoryAppendFence) {
	if c == nil || len(chID) > 512 {
		return
	}
	if !found {
		ch = Channel{}
		fenceSet = false
		fence = PersonDirectoryAppendFence{}
	}
	h := hashPermChannelKey(slot, chType, chID)
	shard := &c.shards[h&permCacheShardMask]
	setIdx := (h >> 6) & (permChanSetsPerShard - 1)
	shard.mu.Lock()
	set := &shard.chanSets[setIdx]
	emptyWay := -1
	for i := range set {
		e := &set[i]
		if !e.valid {
			if emptyWay < 0 {
				emptyWay = i
			}
			continue
		}
		if e.hash == h && e.slot == slot && e.chType == chType && e.chID == chID {
			e.gen = gen
			e.untracked = untracked
			e.found = found
			if found {
				ch.ChannelID = e.chID
				e.ch = ch
			} else {
				e.ch = Channel{}
			}
			if fenceSet {
				e.rtGen = rtGen
				e.fence = fence
				e.fenceSet = true
			} else {
				e.fenceSet = false
				e.fence = PersonDirectoryAppendFence{}
			}
			shard.mu.Unlock()
			return
		}
	}
	way := emptyWay
	if way < 0 {
		way = int(shard.chanVictim[setIdx] & (permCacheWays - 1))
		shard.chanVictim[setIdx] = uint8(way + 1)
	}
	clonedID := strings.Clone(chID)
	if found {
		ch.ChannelID = clonedID
	}
	set[way] = permChanEntry{
		hash:      h,
		gen:       gen,
		untracked: untracked,
		rtGen:     rtGen,
		chType:    chType,
		chID:      clonedID,
		ch:        ch,
		fence:     fence,
		slot:      slot,
		found:     found,
		fenceSet:  fenceSet,
		valid:     true,
	}
	shard.mu.Unlock()
}
