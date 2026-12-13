package message

import (
	"hash/maphash"
	"math/bits"
)

const (
	idempotencyMembershipPrimaryWords     = 64
	idempotencyMembershipOverflowWords    = 128
	idempotencyMembershipPrimaryCapacity  = 384
	idempotencyMembershipOverflowCapacity = 640
	idempotencyMembershipHashCount        = 7
	idempotencyMembershipExtraHashCount   = 8
	idempotencyMembershipSparseKeys       = 8
	// Cap geometric extra layers at 7 (2 KiB .. 128 KiB), covering ~163,584
	// distinct keys per hot channel at low false-positive rate while bounding
	// per-channel retained memory to ~256 KiB.
	idempotencyMembershipMaxExtraLayers = 7
	// idempotencyMembershipMaxRetainedBytes is the strict upper bound on
	// retained backing bytes for one saturated channel filter (512 B primary +
	// 1 KiB overflow + 254 KiB extra layers + slice header backing).
	idempotencyMembershipMaxRetainedBytes = (idempotencyMembershipPrimaryWords+
		idempotencyMembershipOverflowWords+
		(idempotencyMembershipOverflowWords<<1)*((1<<idempotencyMembershipMaxExtraLayers)-1))*8 +
		(idempotencyMembershipMaxExtraLayers+1)*24
)

var (
	idempotencyMembershipSeed1 = maphash.MakeSeed()
	idempotencyMembershipSeed2 = maphash.MakeSeed()
)

// idempotencyMembershipFilter is a bounded negative-lookup accelerator. A
// possible hit must still be verified against durable storage; saturation can
// therefore increase point reads but cannot admit a duplicate message.
type idempotencyMembershipFilter struct {
	// primary starts as hash pairs for sparse Channels. At the ninth distinct
	// key it becomes the usual fixed-size Bloom layer.
	primary      []uint64
	overflowBits []uint64
	// extraLayers holds bounded geometric Bloom layers (2 KiB .. 128 KiB)
	// appended only after primary and overflowBits reach target capacity.
	extraLayers  [][]uint64
	primaryAdds  uint32
	overflowAdds uint32
}

func (f *idempotencyMembershipFilter) mayContain(key []byte) bool {
	if f == nil || len(f.primary) == 0 {
		return false
	}
	h1, h2 := idempotencyMembershipHashes(key)
	return f.mayContainHashes(h1, h2)
}

// checkAndAdd tests membership and inserts key in a single hash pass when
// absent. Returning false guarantees the key was not previously present and is
// now recorded in the filter; returning true means the caller must verify
// durable storage.
func (f *idempotencyMembershipFilter) checkAndAdd(key []byte) bool {
	if f == nil {
		return false
	}
	h1, h2 := idempotencyMembershipHashes(key)
	if f.mayContainHashes(h1, h2) {
		return true
	}
	f.addHashes(h1, h2)
	return false
}

func (f *idempotencyMembershipFilter) add(key []byte) {
	_ = f.checkAndAdd(key)
}

func (f *idempotencyMembershipFilter) mayContainHashes(h1, h2 uint64) bool {
	if len(f.primary) == 0 {
		return false
	}
	if f.primaryMayContain(h1, h2) {
		return true
	}
	if len(f.overflowBits) > 0 {
		lh1, lh2 := idempotencyMembershipLayerHashes(h1, h2, 1)
		if idempotencyMembershipLayerMayContain(f.overflowBits, lh1, lh2, idempotencyMembershipHashCount) {
			return true
		}
	}
	for i, layer := range f.extraLayers {
		lh1, lh2 := idempotencyMembershipLayerHashes(h1, h2, uint64(i+2))
		if idempotencyMembershipLayerMayContain(layer, lh1, lh2, idempotencyMembershipExtraHashCount) {
			return true
		}
	}
	return false
}

func (f *idempotencyMembershipFilter) addHashes(h1, h2 uint64) {
	if f.primaryAdds < idempotencyMembershipSparseKeys {
		if f.primary == nil {
			f.primary = make([]uint64, 0, idempotencyMembershipSparseKeys*2)
		}
		f.primary = append(f.primary, h1, h2)
		f.primaryAdds++
		return
	}
	if f.primaryAdds < idempotencyMembershipPrimaryCapacity {
		if len(f.primary) != idempotencyMembershipPrimaryWords {
			bitsBuf := make([]uint64, idempotencyMembershipPrimaryWords)
			for i := 0; i < len(f.primary); i += 2 {
				idempotencyMembershipLayerAdd(bitsBuf, f.primary[i], f.primary[i+1], idempotencyMembershipHashCount)
			}
			f.primary = bitsBuf
		}
		idempotencyMembershipLayerAdd(f.primary, h1, h2, idempotencyMembershipHashCount)
		f.primaryAdds++
		return
	}
	if f.overflowBits == nil {
		f.overflowBits = make([]uint64, idempotencyMembershipOverflowWords)
	}
	if len(f.extraLayers) == 0 && f.overflowAdds < idempotencyMembershipOverflowCapacity {
		lh1, lh2 := idempotencyMembershipLayerHashes(h1, h2, 1)
		idempotencyMembershipLayerAdd(f.overflowBits, lh1, lh2, idempotencyMembershipHashCount)
		f.overflowAdds++
		return
	}
	idx := len(f.extraLayers) - 1
	needNewLayer := idx < 0
	if !needNewLayer && len(f.extraLayers) < idempotencyMembershipMaxExtraLayers {
		layerCap := uint32(idempotencyMembershipOverflowCapacity) << (idx + 1)
		needNewLayer = f.overflowAdds >= layerCap
	}
	if needNewLayer {
		nextIdx := len(f.extraLayers)
		words := idempotencyMembershipOverflowWords << (nextIdx + 1)
		f.extraLayers = append(f.extraLayers, make([]uint64, words))
		f.overflowAdds = 0
		idx = nextIdx
	}
	lh1, lh2 := idempotencyMembershipLayerHashes(h1, h2, uint64(idx+2))
	idempotencyMembershipLayerAdd(f.extraLayers[idx], lh1, lh2, idempotencyMembershipExtraHashCount)
	if f.overflowAdds < ^uint32(0) {
		f.overflowAdds++
	}
}

// retainedBytes returns the heap backing bytes held by this filter so
// channelRegistry can bound total warm-cache filter memory.
func (f *idempotencyMembershipFilter) retainedBytes() int {
	if f == nil {
		return 0
	}
	total := cap(f.primary)*8 + cap(f.overflowBits)*8 + cap(f.extraLayers)*24
	for _, layer := range f.extraLayers {
		total += cap(layer) * 8
	}
	return total
}

func (f *idempotencyMembershipFilter) primaryMayContain(h1, h2 uint64) bool {
	if len(f.primary) == idempotencyMembershipPrimaryWords {
		return idempotencyMembershipLayerMayContain(f.primary, h1, h2, idempotencyMembershipHashCount)
	}
	for i := 0; i < len(f.primary); i += 2 {
		if f.primary[i] == h1 && f.primary[i+1] == h2 {
			return true
		}
	}
	return false
}

func idempotencyMembershipHashes(key []byte) (uint64, uint64) {
	h1 := maphash.Bytes(idempotencyMembershipSeed1, key)
	// An odd step visits the complete power-of-two bit range.
	h2 := maphash.Bytes(idempotencyMembershipSeed2, key) | 1
	return h1, h2
}

// idempotencyMembershipLayerHashes derives an independent (lh1, lh2) pair for
// each overflow layer so power-of-two layers probe decorrelated bit positions.
func idempotencyMembershipLayerHashes(h1, h2, layer uint64) (uint64, uint64) {
	salt := layer * 0x9e3779b97f4a7c15
	lh1 := bits.RotateLeft64(h1^salt, int((layer*17)&63)) + h2*0xbf58476d1ce4e5b9
	lh2 := (bits.RotateLeft64(h2+salt, int((layer*31)&63)) ^ (h1 * 0x94d049bb133111eb)) | 1
	return lh1, lh2
}

func idempotencyMembershipLayerMayContain(bitsBuf []uint64, h1, h2, hashCount uint64) bool {
	if len(bitsBuf) == 0 {
		return false
	}
	mask := uint64(len(bitsBuf)*64 - 1)
	for i := uint64(0); i < hashCount; i++ {
		bit := (h1 + i*h2) & mask
		if bitsBuf[bit>>6]&(uint64(1)<<(bit&63)) == 0 {
			return false
		}
	}
	return true
}

func idempotencyMembershipLayerAdd(bitsBuf []uint64, h1, h2, hashCount uint64) {
	mask := uint64(len(bitsBuf)*64 - 1)
	for i := uint64(0); i < hashCount; i++ {
		bit := (h1 + i*h2) & mask
		bitsBuf[bit>>6] |= uint64(1) << (bit & 63)
	}
}
