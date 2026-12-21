package node

import (
	"sync"
	"sync/atomic"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
)

const maxPooledNodePayloadBytes = 18432

type nodePayloadBucket[T any] struct {
	mu   sync.Mutex
	free []*T
	max  int
}

func (b *nodePayloadBucket[T]) acquire() *T {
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

func (b *nodePayloadBucket[T]) release(h *T) {
	b.mu.Lock()
	if len(b.free) < b.max {
		b.free = append(b.free, h)
	}
	b.mu.Unlock()
}

func retainNodePayloadRefs(refs *atomic.Int32) bool {
	for {
		cur := refs.Load()
		if cur <= 0 {
			return false
		}
		if refs.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func releaseNodePayloadRefs[T any](refs *atomic.Int32, pool *nodePayloadBucket[T], h *T) {
	for {
		cur := refs.Load()
		if cur <= 0 {
			return
		}
		if refs.CompareAndSwap(cur, cur-1) {
			if cur == 1 {
				pool.release(h)
			}
			return
		}
	}
}

// Size-classed GC-surviving payload slabs for inbound ChannelAppend RPC frames.
// Each struct embeds its refcount alongside its byte array so allocating and
// leasing a payload buffer requires zero secondary allocations.
type (
	nodePayloadSlab48 struct {
		refs atomic.Int32
		buf  [48]byte
	}
	nodePayloadSlab128 struct {
		refs atomic.Int32
		buf  [128]byte
	}
	nodePayloadSlab272 struct {
		refs atomic.Int32
		buf  [272]byte
	}
	nodePayloadSlab336 struct {
		refs atomic.Int32
		buf  [336]byte
	}
	nodePayloadSlab512 struct {
		refs atomic.Int32
		buf  [512]byte
	}
	nodePayloadSlab1024 struct {
		refs atomic.Int32
		buf  [1024]byte
	}
	nodePayloadSlab1280 struct {
		refs atomic.Int32
		buf  [1280]byte
	}
	nodePayloadSlab2048 struct {
		refs atomic.Int32
		buf  [2048]byte
	}
	nodePayloadSlab4096 struct {
		refs atomic.Int32
		buf  [4096]byte
	}
	nodePayloadSlab4864 struct {
		refs atomic.Int32
		buf  [4864]byte
	}
	nodePayloadSlab8192 struct {
		refs atomic.Int32
		buf  [8192]byte
	}
	nodePayloadSlab12288 struct {
		refs atomic.Int32
		buf  [12288]byte
	}
	nodePayloadSlab16384 struct {
		refs atomic.Int32
		buf  [16384]byte
	}
	nodePayloadSlab18432 struct {
		refs atomic.Int32
		buf  [18432]byte
	}
)

var (
	nodePayloadPool48    = nodePayloadBucket[nodePayloadSlab48]{max: 256}
	nodePayloadPool128   = nodePayloadBucket[nodePayloadSlab128]{max: 256}
	nodePayloadPool272   = nodePayloadBucket[nodePayloadSlab272]{max: 256}
	nodePayloadPool336   = nodePayloadBucket[nodePayloadSlab336]{max: 256}
	nodePayloadPool512   = nodePayloadBucket[nodePayloadSlab512]{max: 256}
	nodePayloadPool1024  = nodePayloadBucket[nodePayloadSlab1024]{max: 256}
	nodePayloadPool1280  = nodePayloadBucket[nodePayloadSlab1280]{max: 256}
	nodePayloadPool2048  = nodePayloadBucket[nodePayloadSlab2048]{max: 128}
	nodePayloadPool4096  = nodePayloadBucket[nodePayloadSlab4096]{max: 128}
	nodePayloadPool4864  = nodePayloadBucket[nodePayloadSlab4864]{max: 128}
	nodePayloadPool8192  = nodePayloadBucket[nodePayloadSlab8192]{max: 64}
	nodePayloadPool12288 = nodePayloadBucket[nodePayloadSlab12288]{max: 64}
	nodePayloadPool16384 = nodePayloadBucket[nodePayloadSlab16384]{max: 64}
	nodePayloadPool18432 = nodePayloadBucket[nodePayloadSlab18432]{max: 64}
)

func (h *nodePayloadSlab48) RetainPayload() bool    { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab48) ReleasePayload()        { releaseNodePayloadRefs(&h.refs, &nodePayloadPool48, h) }
func (h *nodePayloadSlab128) RetainPayload() bool   { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab128) ReleasePayload()       { releaseNodePayloadRefs(&h.refs, &nodePayloadPool128, h) }
func (h *nodePayloadSlab272) RetainPayload() bool   { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab272) ReleasePayload()       { releaseNodePayloadRefs(&h.refs, &nodePayloadPool272, h) }
func (h *nodePayloadSlab336) RetainPayload() bool   { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab336) ReleasePayload()       { releaseNodePayloadRefs(&h.refs, &nodePayloadPool336, h) }
func (h *nodePayloadSlab512) RetainPayload() bool   { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab512) ReleasePayload()       { releaseNodePayloadRefs(&h.refs, &nodePayloadPool512, h) }
func (h *nodePayloadSlab1024) RetainPayload() bool  { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab1024) ReleasePayload()      { releaseNodePayloadRefs(&h.refs, &nodePayloadPool1024, h) }
func (h *nodePayloadSlab1280) RetainPayload() bool  { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab1280) ReleasePayload()      { releaseNodePayloadRefs(&h.refs, &nodePayloadPool1280, h) }
func (h *nodePayloadSlab2048) RetainPayload() bool  { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab2048) ReleasePayload()      { releaseNodePayloadRefs(&h.refs, &nodePayloadPool2048, h) }
func (h *nodePayloadSlab4096) RetainPayload() bool  { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab4096) ReleasePayload()      { releaseNodePayloadRefs(&h.refs, &nodePayloadPool4096, h) }
func (h *nodePayloadSlab4864) RetainPayload() bool  { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab4864) ReleasePayload()      { releaseNodePayloadRefs(&h.refs, &nodePayloadPool4864, h) }
func (h *nodePayloadSlab8192) RetainPayload() bool  { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab8192) ReleasePayload()      { releaseNodePayloadRefs(&h.refs, &nodePayloadPool8192, h) }
func (h *nodePayloadSlab12288) RetainPayload() bool { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab12288) ReleasePayload() {
	releaseNodePayloadRefs(&h.refs, &nodePayloadPool12288, h)
}
func (h *nodePayloadSlab16384) RetainPayload() bool { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab16384) ReleasePayload() {
	releaseNodePayloadRefs(&h.refs, &nodePayloadPool16384, h)
}
func (h *nodePayloadSlab18432) RetainPayload() bool { return retainNodePayloadRefs(&h.refs) }
func (h *nodePayloadSlab18432) ReleasePayload() {
	releaseNodePayloadRefs(&h.refs, &nodePayloadPool18432, h)
}

// AcquireNodePayloadSlab acquires a capacity-isolated payload slice of length n
// backed by a bounded GC-surviving size-classed slab and returns its initial
// ref-counted PayloadLease (refs=1). Requests with n <= 0 or n > 18432 return
// (nil, nil).
func AcquireNodePayloadSlab(n int) ([]byte, channelappend.PayloadLease) {
	switch {
	case n <= 0 || n > maxPooledNodePayloadBytes:
		return nil, nil
	case n <= 48:
		h := nodePayloadPool48.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	case n <= 128:
		h := nodePayloadPool128.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	case n <= 272:
		h := nodePayloadPool272.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	case n <= 336:
		h := nodePayloadPool336.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	case n <= 512:
		h := nodePayloadPool512.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	case n <= 1024:
		h := nodePayloadPool1024.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	case n <= 1280:
		h := nodePayloadPool1280.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	case n <= 2048:
		h := nodePayloadPool2048.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	case n <= 4096:
		h := nodePayloadPool4096.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	case n <= 4864:
		h := nodePayloadPool4864.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	case n <= 8192:
		h := nodePayloadPool8192.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	case n <= 12288:
		h := nodePayloadPool12288.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	case n <= 16384:
		h := nodePayloadPool16384.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	default:
		h := nodePayloadPool18432.acquire()
		h.refs.Store(1)
		return h.buf[:n:n], h
	}
}
