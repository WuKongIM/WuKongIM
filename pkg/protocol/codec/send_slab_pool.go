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

const (
	// sendSlabFrameHeld occupies bit 31 of each pooled slab's atomic state while
	// the gateway frame owner holds its reference (cleared idempotently by
	// ReleaseFrame). Bits 0..30 hold active PayloadLease references.
	sendSlabFrameHeld uint32 = 1 << 31
	sendSlabRefMask   uint32 = sendSlabFrameHeld - 1
)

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

func releaseSendSlabFrame[T any](state *atomic.Uint32, pkt *frame.SendPacket, pool *sendSlabBucket[T], h *T) {
	for {
		cur := state.Load()
		if cur&sendSlabFrameHeld == 0 {
			return
		}
		next := cur &^ sendSlabFrameHeld
		if state.CompareAndSwap(cur, next) {
			if next == 0 {
				*pkt = frame.SendPacket{}
				pool.release(h)
			}
			return
		}
	}
}

func retainSendSlabPayload(state *atomic.Uint32) bool {
	for {
		cur := state.Load()
		if cur == 0 || (cur&sendSlabRefMask) == sendSlabRefMask {
			return false
		}
		if state.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func releaseSendSlabPayload[T any](state *atomic.Uint32, pkt *frame.SendPacket, pool *sendSlabBucket[T], h *T) {
	for {
		cur := state.Load()
		if cur&sendSlabRefMask == 0 {
			return
		}
		next := cur - 1
		if state.CompareAndSwap(cur, next) {
			if next == 0 {
				*pkt = frame.SendPacket{}
				pool.release(h)
			}
			return
		}
	}
}

// Pooled size-classed SendPacket+payload slabs sized 4 bytes shorter than their
// detached counterparts so embedding the 4-byte atomic.Uint32 state keeps every
// struct in the exact same Go 64-bit mallocgc size class while supporting both
// idempotent ReleaseFrame() and ref-counted PayloadLease sharing.
type (
	pooledSend36 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [36]byte
	}
	pooledSend116 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [116]byte
	}
	pooledSend244 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [244]byte
	}
	pooledSend276 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [276]byte
	}
	pooledSend340 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [340]byte
	}
	pooledSend396 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [396]byte
	}
	pooledSend524 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [524]byte
	}
	pooledSend716 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [716]byte
	}
	pooledSend844 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [844]byte
	}
	pooledSend1100 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [1100]byte
	}
	pooledSend1228 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [1228]byte
	}
	pooledSend1612 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [1612]byte
	}
	pooledSend2124 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [2124]byte
	}
	pooledSend2892 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [2892]byte
	}
	pooledSend3916 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [3916]byte
	}
	pooledSend4684 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [4684]byte
	}
	pooledSend5964 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [5964]byte
	}
	pooledSend8012 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [8012]byte
	}
	pooledSend9292 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [9292]byte
	}
	pooledSend12108 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [12108]byte
	}
	pooledSend16204 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [16204]byte
	}
	pooledSend18252 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [18252]byte
	}
	pooledSend20300 struct {
		pkt     frame.SendPacket
		state   atomic.Uint32
		payload [20300]byte
	}
)

var (
	sendSlabPool36    = sendSlabBucket[pooledSend36]{max: 128}
	sendSlabPool116   = sendSlabBucket[pooledSend116]{max: 128}
	sendSlabPool244   = sendSlabBucket[pooledSend244]{max: 128}
	sendSlabPool276   = sendSlabBucket[pooledSend276]{max: 256}
	sendSlabPool340   = sendSlabBucket[pooledSend340]{max: 128}
	sendSlabPool396   = sendSlabBucket[pooledSend396]{max: 128}
	sendSlabPool524   = sendSlabBucket[pooledSend524]{max: 128}
	sendSlabPool716   = sendSlabBucket[pooledSend716]{max: 128}
	sendSlabPool844   = sendSlabBucket[pooledSend844]{max: 128}
	sendSlabPool1100  = sendSlabBucket[pooledSend1100]{max: 256}
	sendSlabPool1228  = sendSlabBucket[pooledSend1228]{max: 128}
	sendSlabPool1612  = sendSlabBucket[pooledSend1612]{max: 128}
	sendSlabPool2124  = sendSlabBucket[pooledSend2124]{max: 128}
	sendSlabPool2892  = sendSlabBucket[pooledSend2892]{max: 64}
	sendSlabPool3916  = sendSlabBucket[pooledSend3916]{max: 64}
	sendSlabPool4684  = sendSlabBucket[pooledSend4684]{max: 128}
	sendSlabPool5964  = sendSlabBucket[pooledSend5964]{max: 64}
	sendSlabPool8012  = sendSlabBucket[pooledSend8012]{max: 64}
	sendSlabPool9292  = sendSlabBucket[pooledSend9292]{max: 32}
	sendSlabPool12108 = sendSlabBucket[pooledSend12108]{max: 32}
	sendSlabPool16204 = sendSlabBucket[pooledSend16204]{max: 32}
	sendSlabPool18252 = sendSlabBucket[pooledSend18252]{max: 64}
	sendSlabPool20300 = sendSlabBucket[pooledSend20300]{max: 16}
)

func (h *pooledSend36) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool36, h) }
func (h *pooledSend36) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend36) ReleasePayload()     { releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool36, h) }

func (h *pooledSend116) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool116, h) }
func (h *pooledSend116) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend116) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool116, h)
}

func (h *pooledSend244) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool244, h) }
func (h *pooledSend244) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend244) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool244, h)
}

func (h *pooledSend276) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool276, h) }
func (h *pooledSend276) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend276) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool276, h)
}

func (h *pooledSend340) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool340, h) }
func (h *pooledSend340) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend340) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool340, h)
}

func (h *pooledSend396) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool396, h) }
func (h *pooledSend396) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend396) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool396, h)
}

func (h *pooledSend524) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool524, h) }
func (h *pooledSend524) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend524) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool524, h)
}

func (h *pooledSend716) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool716, h) }
func (h *pooledSend716) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend716) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool716, h)
}

func (h *pooledSend844) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool844, h) }
func (h *pooledSend844) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend844) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool844, h)
}

func (h *pooledSend1100) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool1100, h) }
func (h *pooledSend1100) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend1100) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool1100, h)
}

func (h *pooledSend1228) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool1228, h) }
func (h *pooledSend1228) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend1228) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool1228, h)
}

func (h *pooledSend1612) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool1612, h) }
func (h *pooledSend1612) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend1612) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool1612, h)
}

func (h *pooledSend2124) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool2124, h) }
func (h *pooledSend2124) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend2124) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool2124, h)
}

func (h *pooledSend2892) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool2892, h) }
func (h *pooledSend2892) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend2892) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool2892, h)
}

func (h *pooledSend3916) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool3916, h) }
func (h *pooledSend3916) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend3916) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool3916, h)
}

func (h *pooledSend4684) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool4684, h) }
func (h *pooledSend4684) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend4684) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool4684, h)
}

func (h *pooledSend5964) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool5964, h) }
func (h *pooledSend5964) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend5964) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool5964, h)
}

func (h *pooledSend8012) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool8012, h) }
func (h *pooledSend8012) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend8012) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool8012, h)
}

func (h *pooledSend9292) ReleaseFrame()       { releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool9292, h) }
func (h *pooledSend9292) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend9292) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool9292, h)
}

func (h *pooledSend12108) ReleaseFrame() {
	releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool12108, h)
}
func (h *pooledSend12108) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend12108) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool12108, h)
}

func (h *pooledSend16204) ReleaseFrame() {
	releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool16204, h)
}
func (h *pooledSend16204) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend16204) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool16204, h)
}

func (h *pooledSend18252) ReleaseFrame() {
	releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool18252, h)
}
func (h *pooledSend18252) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend18252) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool18252, h)
}

func (h *pooledSend20300) ReleaseFrame() {
	releaseSendSlabFrame(&h.state, &h.pkt, &sendSlabPool20300, h)
}
func (h *pooledSend20300) RetainPayload() bool { return retainSendSlabPayload(&h.state) }
func (h *pooledSend20300) ReleasePayload() {
	releaseSendSlabPayload(&h.state, &h.pkt, &sendSlabPool20300, h)
}

// AcquirePooledSendPacketSlab acquires a SendPacket paired with a contiguous
// payload backing slice up to 18,256 bytes from a bounded GC-surviving
// size-classed freelist. Callers that never invoke ReleaseFrame leave the slab
// safely owned by GC with no leaks; callers that prove the SendPacket and its
// Payload slice are no longer retained may call ReleaseFrame() (and share
// Payload across concurrent owners via RetainPayload/ReleasePayload).
func AcquirePooledSendPacketSlab(payloadCap int) (*frame.SendPacket, []byte, SendPacketSlabReleaser) {
	switch {
	case payloadCap <= 0 || payloadCap > 18256:
		return &frame.SendPacket{}, nil, nil
	case payloadCap <= 36:
		h := sendSlabPool36.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 116:
		h := sendSlabPool116.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 244:
		h := sendSlabPool244.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 276:
		h := sendSlabPool276.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 340:
		h := sendSlabPool340.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 396:
		h := sendSlabPool396.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 524:
		h := sendSlabPool524.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 716:
		h := sendSlabPool716.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 844:
		h := sendSlabPool844.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 1100:
		h := sendSlabPool1100.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 1228:
		h := sendSlabPool1228.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 1612:
		h := sendSlabPool1612.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 2124:
		h := sendSlabPool2124.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 2892:
		h := sendSlabPool2892.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 3916:
		h := sendSlabPool3916.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 4684:
		h := sendSlabPool4684.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 5964:
		h := sendSlabPool5964.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 8012:
		h := sendSlabPool8012.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 9292:
		h := sendSlabPool9292.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 12108:
		h := sendSlabPool12108.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 16204:
		h := sendSlabPool16204.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	case payloadCap <= 18252:
		h := sendSlabPool18252.acquire()
		h.state.Store(sendSlabFrameHeld)
		return &h.pkt, h.payload[:payloadCap:payloadCap], h
	default:
		h := sendSlabPool20300.acquire()
		h.state.Store(sendSlabFrameHeld)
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
