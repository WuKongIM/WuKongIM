package transport

import (
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/buffer"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
	"github.com/WuKongIM/WuKongIM/pkg/transport/wire"
)

type NodeID = core.NodeID
type Priority = core.Priority
type FrameKind = core.FrameKind
type Discovery = core.Discovery
type Handler = core.Handler
type OwnedResponseHandler = core.OwnedResponseHandler
type Observer = core.Observer
type Event = core.Event
type DurationSamples = core.DurationSamples
type Stats = core.Stats
type Limits = core.Limits
type ServiceOptions = core.ServiceOptions
type OwnedBuffer = core.OwnedBuffer
type EncodedRPCResponse = core.EncodedRPCResponse

const (
	PriorityRaft    = core.PriorityRaft
	PriorityControl = core.PriorityControl
	PriorityRPC     = core.PriorityRPC
	PriorityBulk    = core.PriorityBulk

	FrameKindData             = core.FrameKindData
	FrameKindNotify           = core.FrameKindNotify
	FrameKindRPCRequest       = core.FrameKindRPCRequest
	FrameKindRPCResponse      = core.FrameKindRPCResponse
	FrameKindControl          = core.FrameKindControl
	FrameKindRPCBudgetRequest = core.FrameKindRPCBudgetRequest
	FrameKindRPCCancel        = core.FrameKindRPCCancel
)

// NewOwnedBuffer wraps caller-owned bytes with an optional release callback.
func NewOwnedBuffer(data []byte, release func([]byte)) OwnedBuffer {
	return core.NewOwnedBuffer(data, release)
}

// CopyOwnedBuffer copies bytes into a new owned buffer.
func CopyOwnedBuffer(data []byte) OwnedBuffer {
	return core.CopyOwnedBuffer(data)
}

// RPCResponseBuffer owns a pooled transport slab pre-framed with wire.ResponseOK
// so an OwnedResponseHandler can encode directly into wire memory without an
// intermediate heap allocation or copy.
type RPCResponseBuffer struct {
	buf        OwnedBuffer
	payloadCap int
}

// AcquireRPCResponseBuffer borrows a pooled slab sized for 1 status byte plus
// payloadCap payload bytes and returns the buffer handle along with an empty
// append target slice backed by bytes [1 : 1+payloadCap].
func AcquireRPCResponseBuffer(payloadCap int) (RPCResponseBuffer, []byte) {
	if payloadCap < 0 {
		payloadCap = 0
	}
	buf := buffer.DefaultSlabPool.Get(1 + payloadCap)
	raw := buf.Bytes()
	raw[0] = wire.ResponseOK
	return RPCResponseBuffer{buf: buf, payloadCap: payloadCap}, raw[1 : 1 : 1+payloadCap]
}

// PayloadCap returns the maximum payload byte length that fits without reallocation.
func (b RPCResponseBuffer) PayloadCap() int { return b.payloadCap }

// TryFinalize commits encoded if it remained backed by the borrowed slab without
// reallocating; otherwise it releases the slab and returns false so callers can
// fall back to returning encoded normally.
func (b *RPCResponseBuffer) TryFinalize(encoded []byte) (EncodedRPCResponse, bool) {
	raw := b.buf.Bytes()
	if len(raw) == 0 || cap(encoded) != b.payloadCap || len(encoded) > b.payloadCap {
		b.Release()
		return EncodedRPCResponse{}, false
	}
	if len(encoded) > 0 && &encoded[0] != &raw[1] {
		b.Release()
		return EncodedRPCResponse{}, false
	}
	framed := b.buf.TakeSlice(0, 1+len(encoded))
	b.payloadCap = 0
	return core.NewEncodedRPCResponse(framed), true
}

// Release returns the underlying pooled slab if it has not been finalized.
func (b *RPCResponseBuffer) Release() {
	b.buf.Release()
	b.payloadCap = 0
}

// RPCRequestBuffer owns a pooled transport slab so RPC clients can encode
// request frames directly into wire memory without an intermediate heap
// allocation before transferring OwnedBuffer ownership to Client.CallOwned*.
type RPCRequestBuffer struct {
	buf        OwnedBuffer
	payloadCap int
}

// AcquireRPCRequestBuffer borrows a pooled slab with at least payloadCap bytes
// and returns the handle along with an empty append target slice backed by it.
func AcquireRPCRequestBuffer(payloadCap int) (RPCRequestBuffer, []byte) {
	if payloadCap < 0 {
		payloadCap = 0
	}
	buf := buffer.DefaultSlabPool.Get(payloadCap)
	raw := buf.Bytes()
	return RPCRequestBuffer{buf: buf, payloadCap: len(raw)}, raw[:0:len(raw)]
}

// Finalize converts encoded into an OwnedBuffer. When encoded stayed backed by
// the borrowed slab without reallocating, it transfers zero-copy slab ownership;
// otherwise it releases the unused slab and wraps encoded as a plain buffer.
func (b *RPCRequestBuffer) Finalize(encoded []byte) OwnedBuffer {
	raw := b.buf.Bytes()
	if len(raw) == 0 || cap(encoded) != b.payloadCap || len(encoded) > b.payloadCap {
		b.Release()
		return core.NewOwnedBuffer(encoded, nil)
	}
	if len(encoded) > 0 && &encoded[0] != &raw[0] {
		b.Release()
		return core.NewOwnedBuffer(encoded, nil)
	}
	framed := b.buf.TakeSlice(0, len(encoded))
	b.payloadCap = 0
	return framed
}

// Release returns the underlying pooled slab if it has not been finalized.
func (b *RPCRequestBuffer) Release() {
	b.buf.Release()
	b.payloadCap = 0
}
