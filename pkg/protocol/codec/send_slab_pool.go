package codec

import (
	"sync"
	"sync/atomic"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

// SendPacketSlabReleaser returns a pooled SendPacket+payload slab back to its
// bounded size-class freelist once the caller proves neither the SendPacket nor
// its Payload slice is retained anywhere. ReleaseFrame is strictly idempotent.
type SendPacketSlabReleaser interface {
	ReleaseFrame()
}

type sendSlabBucket[T any] struct {
	mu   sync.Mutex
	free []*T
	max  int
}

func (b *sendSlabBucket[T]) acquire() *T {
	b.mu.Lock()
	if n := len(b.free); n > 0 {
		h := b.free[n-1]
		b.free[n-1] = nil
		b.free = b.free[:n-1]
		b.mu.Unlock()
		return h
	}
	b.mu.Unlock()
	return new(T)
}

func (b *sendSlabBucket[T]) release(h *T) {
	b.mu.Lock()
	if len(b.free) < b.max {
		b.free = append(b.free, h)
	}
	b.mu.Unlock()
}

// Pooled size-classed SendPacket+payload slabs sized 1 byte shorter than their
// detached counterparts so adding the 1-byte atomic.Bool inUse guard keeps every
// struct in the exact same Go 64-bit mallocgc size class.
type (
	pooledSend39 struct {
		pkt     frame.SendPacket
		payload [39]byte
		inUse   atomic.Bool
	}
	pooledSend119 struct {
		pkt     frame.SendPacket
		payload [119]byte
		inUse   atomic.Bool
	}
	pooledSend247 struct {
		pkt     frame.SendPacket
		payload [247]byte
		inUse   atomic.Bool
	}
	pooledSend279 struct {
		pkt     frame.SendPacket
		payload [279]byte
		inUse   atomic.Bool
	}
	pooledSend343 struct {
		pkt     frame.SendPacket
		payload [343]byte
		inUse   atomic.Bool
	}
	pooledSend399 struct {
		pkt     frame.SendPacket
		payload [399]byte
		inUse   atomic.Bool
	}
	pooledSend527 struct {
		pkt     frame.SendPacket
		payload [527]byte
		inUse   atomic.Bool
	}
	pooledSend719 struct {
		pkt     frame.SendPacket
		payload [719]byte
		inUse   atomic.Bool
	}
	pooledSend847 struct {
		pkt     frame.SendPacket
		payload [847]byte
		inUse   atomic.Bool
	}
	pooledSend1103 struct {
		pkt     frame.SendPacket
		payload [1103]byte
		inUse   atomic.Bool
	}
	pooledSend1231 struct {
		pkt     frame.SendPacket
		payload [1231]byte
		inUse   atomic.Bool
	}
	pooledSend1615 struct {
		pkt     frame.SendPacket
		payload [1615]byte
		inUse   atomic.Bool
	}
	pooledSend2127 struct {
		pkt     frame.SendPacket
		payload [2127]byte
		inUse   atomic.Bool
	}
	pooledSend2895 struct {
		pkt     frame.SendPacket
		payload [2895]byte
		inUse   atomic.Bool
	}
	pooledSend3919 struct {
		pkt     frame.SendPacket
		payload [3919]byte
		inUse   atomic.Bool
	}
	pooledSend4687 struct {
		pkt     frame.SendPacket
		payload [4687]byte
		inUse   atomic.Bool
	}
	pooledSend5967 struct {
		pkt     frame.SendPacket
		payload [5967]byte
		inUse   atomic.Bool
	}
	pooledSend8015 struct {
		pkt     frame.SendPacket
		payload [8015]byte
		inUse   atomic.Bool
	}
	pooledSend9295 struct {
		pkt     frame.SendPacket
		payload [9295]byte
		inUse   atomic.Bool
	}
	pooledSend12111 struct {
		pkt     frame.SendPacket
		payload [12111]byte
		inUse   atomic.Bool
	}
	pooledSend16207 struct {
		pkt     frame.SendPacket
		payload [16207]byte
		inUse   atomic.Bool
	}
	pooledSend18255 struct {
		pkt     frame.SendPacket
		payload [18255]byte
		inUse   atomic.Bool
	}
	pooledSend20303 struct {
		pkt     frame.SendPacket
		payload [20303]byte
		inUse   atomic.Bool
	}
)

var (
	sendSlabPool39    = sendSlabBucket[pooledSend39]{max: 64}
	sendSlabPool119   = sendSlabBucket[pooledSend119]{max: 64}
	sendSlabPool247   = sendSlabBucket[pooledSend247]{max: 64}
	sendSlabPool279   = sendSlabBucket[pooledSend279]{max: 128}
	sendSlabPool343   = sendSlabBucket[pooledSend343]{max: 64}
	sendSlabPool399   = sendSlabBucket[pooledSend399]{max: 64}
	sendSlabPool527   = sendSlabBucket[pooledSend527]{max: 64}
	sendSlabPool719   = sendSlabBucket[pooledSend719]{max: 64}
	sendSlabPool847   = sendSlabBucket[pooledSend847]{max: 64}
	sendSlabPool1103  = sendSlabBucket[pooledSend1103]{max: 128}
	sendSlabPool1231  = sendSlabBucket[pooledSend1231]{max: 64}
	sendSlabPool1615  = sendSlabBucket[pooledSend1615]{max: 64}
	sendSlabPool2127  = sendSlabBucket[pooledSend2127]{max: 64}
	sendSlabPool2895  = sendSlabBucket[pooledSend2895]{max: 32}
	sendSlabPool3919  = sendSlabBucket[pooledSend3919]{max: 32}
	sendSlabPool4687  = sendSlabBucket[pooledSend4687]{max: 64}
	sendSlabPool5967  = sendSlabBucket[pooledSend5967]{max: 32}
	sendSlabPool8015  = sendSlabBucket[pooledSend8015]{max: 32}
	sendSlabPool9295  = sendSlabBucket[pooledSend9295]{max: 16}
	sendSlabPool12111 = sendSlabBucket[pooledSend12111]{max: 16}
	sendSlabPool16207 = sendSlabBucket[pooledSend16207]{max: 16}
	sendSlabPool18255 = sendSlabBucket[pooledSend18255]{max: 32}
	sendSlabPool20303 = sendSlabBucket[pooledSend20303]{max: 8}
)

func (h *pooledSend39) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool39.release(h)
	}
}
func (h *pooledSend119) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool119.release(h)
	}
}
func (h *pooledSend247) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool247.release(h)
	}
}
func (h *pooledSend279) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool279.release(h)
	}
}
func (h *pooledSend343) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool343.release(h)
	}
}
func (h *pooledSend399) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool399.release(h)
	}
}
func (h *pooledSend527) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool527.release(h)
	}
}
func (h *pooledSend719) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool719.release(h)
	}
}
func (h *pooledSend847) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool847.release(h)
	}
}
func (h *pooledSend1103) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool1103.release(h)
	}
}
func (h *pooledSend1231) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool1231.release(h)
	}
}
func (h *pooledSend1615) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool1615.release(h)
	}
}
func (h *pooledSend2127) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool2127.release(h)
	}
}
func (h *pooledSend2895) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool2895.release(h)
	}
}
func (h *pooledSend3919) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool3919.release(h)
	}
}
func (h *pooledSend4687) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool4687.release(h)
	}
}
func (h *pooledSend5967) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool5967.release(h)
	}
}
func (h *pooledSend8015) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool8015.release(h)
	}
}
func (h *pooledSend9295) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool9295.release(h)
	}
}
func (h *pooledSend12111) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool12111.release(h)
	}
}
func (h *pooledSend16207) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool16207.release(h)
	}
}
func (h *pooledSend18255) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool18255.release(h)
	}
}
func (h *pooledSend20303) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.SendPacket{}
		sendSlabPool20303.release(h)
	}
}

// AcquirePooledSendPacketSlab acquires a SendPacket paired with a contiguous
// payload backing slice up to 18,256 bytes from a bounded GC-surviving
// size-classed freelist. Callers that never invoke ReleaseFrame leave the slab
// safely owned by GC with no leaks; callers that prove the SendPacket and its
// Payload slice are no longer retained may call ReleaseFrame() to recycle it.
func AcquirePooledSendPacketSlab(payloadCap int) (*frame.SendPacket, []byte, SendPacketSlabReleaser) {
	switch {
	case payloadCap <= 0 || payloadCap > 18256:
		return &frame.SendPacket{}, nil, nil
	case payloadCap <= 39:
		h := sendSlabPool39.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 119:
		h := sendSlabPool119.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 247:
		h := sendSlabPool247.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 279:
		h := sendSlabPool279.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 343:
		h := sendSlabPool343.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 399:
		h := sendSlabPool399.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 527:
		h := sendSlabPool527.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 719:
		h := sendSlabPool719.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 847:
		h := sendSlabPool847.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 1103:
		h := sendSlabPool1103.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 1231:
		h := sendSlabPool1231.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 1615:
		h := sendSlabPool1615.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 2127:
		h := sendSlabPool2127.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 2895:
		h := sendSlabPool2895.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 3919:
		h := sendSlabPool3919.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 4687:
		h := sendSlabPool4687.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 5967:
		h := sendSlabPool5967.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 8015:
		h := sendSlabPool8015.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 9295:
		h := sendSlabPool9295.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 12111:
		h := sendSlabPool12111.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 16207:
		h := sendSlabPool16207.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 18255:
		h := sendSlabPool18255.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	default:
		h := sendSlabPool20303.acquire()
		h.inUse.Store(true)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	}
}

// MaterializePooled allocates a pooled SendPacket with a detached copy of
// PayloadRaw and populates all header and string fields, returning an optional
// releaser that recycles the slab once the caller proves the payload is not retained.
func (r *RawSendFrame) MaterializePooled() (*frame.SendPacket, SendPacketSlabReleaser) {
	n := len(r.PayloadRaw)
	if n == 0 {
		pkt := &frame.SendPacket{}
		r.PopulateSendPacket(pkt, nil)
		return pkt, nil
	}
	pkt, dst, rel := AcquirePooledSendPacketSlab(n)
	if dst != nil {
		copy(dst, r.PayloadRaw)
		r.PopulateSendPacket(pkt, dst[:n:n])
		return pkt, rel
	}
	p := make([]byte, n)
	copy(p, r.PayloadRaw)
	r.PopulateSendPacket(pkt, p)
	return pkt, nil
}
