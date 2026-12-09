package wire

import (
	"encoding/binary"
	"fmt"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

const (
	// HeaderSize is the fixed byte size of every transport frame header.
	HeaderSize = 24

	// Magic identifies transport wire frames.
	Magic uint16 = 0x574b

	// Version is the supported transport wire version.
	Version uint8 = 1
	// BudgetVersion is used only after a version-1 capability exchange.
	BudgetVersion uint8 = 2
	// CapabilityServiceID is reserved by the transport, outside cluster service IDs.
	CapabilityServiceID uint16 = 65535
	// TraceCapabilityServiceID negotiates request observation independently of budgets.
	TraceCapabilityServiceID uint16 = 65534
	CapabilityRPCTrace              = "wukongim/rpc-trace/1"
	CapabilityRequestBudgets        = "wukongim/request-budgets/1"

	// ResponseOK marks a successful RPC response payload.
	ResponseOK uint8 = 0

	// ResponseErr marks an errored RPC response payload.
	ResponseErr uint8 = 1

	// ResponseServiceNotFound marks an RPC service absent on the remote node.
	ResponseServiceNotFound uint8 = 2

	// Typed failures extend the v1 response status byte. Older readers preserve
	// unknown nonzero statuses as generic remote errors, without retrying work.
	ResponseTimeout  uint8 = 3
	ResponseCanceled uint8 = 4
	ResponseBusy     uint8 = 5
	ResponseStopped  uint8 = 6
)

const (
	headerMagicOffset     = 0
	headerVersionOffset   = 2
	headerFlagsOffset     = 3
	headerKindOffset      = 4
	headerPriorityOffset  = 5
	headerServiceIDOffset = 6
	headerRequestIDOffset = 8
	headerBodyLenOffset   = 16
	headerReservedOffset  = 20
)

// Header is the fixed metadata prefix carried by every transport frame.
type Header struct {
	// BudgetMillis bounds remaining receiver work; zero uses receiver policy.
	// It occupies version-1 reserved bytes only for a version-2 budget request.
	BudgetMillis uint32
	// Kind identifies how the receiver should interpret the frame.
	Kind core.FrameKind
	// Priority selects the receiver scheduling lane.
	Priority core.Priority
	// ServiceID identifies the logical service for RPC and control frames.
	ServiceID uint16
	// RequestID correlates RPC requests with responses.
	RequestID uint64
	// BodyLen is the payload byte count that follows the header.
	BodyLen uint32
}

// Frame is a decoded transport wire frame and its owned payload. Writers borrow Body.Bytes()
// until net.Buffers.WriteTo returns; callers must release or mutate Body only after the write completes.
type Frame struct {
	// Header contains validated frame metadata.
	Header Header
	// Body owns the frame payload bytes.
	Body core.OwnedBuffer
}

// EncodeHeader serializes header as a fixed 24-byte big-endian prefix.
func EncodeHeader(header Header) [HeaderSize]byte {
	var encoded [HeaderSize]byte
	EncodeHeaderInto(&encoded, header)
	return encoded
}

// EncodeHeaderInto serializes header into caller-owned dst without allocating.
func EncodeHeaderInto(dst *[HeaderSize]byte, header Header) {
	binary.BigEndian.PutUint16(dst[headerMagicOffset:], Magic)
	dst[headerVersionOffset] = Version
	if header.Kind == core.FrameKindRPCBudgetRequest || header.Kind == core.FrameKindRPCCancel {
		dst[headerVersionOffset] = BudgetVersion
	}
	dst[headerFlagsOffset] = 0
	dst[headerKindOffset] = uint8(header.Kind)
	dst[headerPriorityOffset] = uint8(header.Priority)
	binary.BigEndian.PutUint16(dst[headerServiceIDOffset:], header.ServiceID)
	binary.BigEndian.PutUint64(dst[headerRequestIDOffset:], header.RequestID)
	binary.BigEndian.PutUint32(dst[headerBodyLenOffset:], header.BodyLen)
	binary.BigEndian.PutUint32(dst[headerReservedOffset:], header.BudgetMillis)
}

// DecodeHeader validates and decodes a fixed transport wire header.
func DecodeHeader(encoded []byte, maxBodyBytes int) (Header, error) {
	if len(encoded) < HeaderSize {
		return Header{}, fmt.Errorf("%w: short header %d/%d", core.ErrInvalidFrame, len(encoded), HeaderSize)
	}
	if magic := binary.BigEndian.Uint16(encoded[headerMagicOffset:]); magic != Magic {
		return Header{}, fmt.Errorf("%w: magic 0x%04x", core.ErrInvalidFrame, magic)
	}
	version := encoded[headerVersionOffset]
	kind := core.FrameKind(encoded[headerKindOffset])
	budgetKind := kind == core.FrameKindRPCBudgetRequest || kind == core.FrameKindRPCCancel
	if (version != Version && version != BudgetVersion) || (version == BudgetVersion) != budgetKind {
		return Header{}, fmt.Errorf("%w: version %d kind %d", core.ErrInvalidFrame, version, kind)
	}
	if flags := encoded[headerFlagsOffset]; flags != 0 {
		return Header{}, fmt.Errorf("%w: flags %d", core.ErrInvalidFrame, flags)
	}
	budget := binary.BigEndian.Uint32(encoded[headerReservedOffset:])
	if kind != core.FrameKindRPCBudgetRequest && budget != 0 {
		return Header{}, fmt.Errorf("%w: unexpected budget", core.ErrInvalidFrame)
	}

	header := Header{
		BudgetMillis: budget,
		Kind:         core.FrameKind(encoded[headerKindOffset]),
		Priority:     core.Priority(encoded[headerPriorityOffset]),
		ServiceID:    binary.BigEndian.Uint16(encoded[headerServiceIDOffset:]),
		RequestID:    binary.BigEndian.Uint64(encoded[headerRequestIDOffset:]),
		BodyLen:      binary.BigEndian.Uint32(encoded[headerBodyLenOffset:]),
	}
	if header.Kind == core.FrameKindRPCCancel && header.BodyLen != 0 {
		return Header{}, fmt.Errorf("%w: cancel body", core.ErrInvalidFrame)
	}
	if !header.Kind.Valid() {
		return Header{}, fmt.Errorf("%w: kind %d", core.ErrInvalidFrame, header.Kind)
	}
	if err := header.Priority.Validate(); err != nil {
		return Header{}, err
	}
	if bodyExceedsMax(header.BodyLen, maxBodyBytes) {
		return Header{}, fmt.Errorf("%w: body %d > max %d", core.ErrMsgTooLarge, header.BodyLen, maxBodyBytes)
	}
	return header, nil
}

func bodyExceedsMax(bodyLen uint32, maxBodyBytes int) bool {
	if maxBodyBytes < 0 {
		return true
	}
	return uint64(bodyLen) > uint64(maxBodyBytes)
}

func bodyLenToInt(bodyLen uint32) (int, error) {
	if uint64(bodyLen) > uint64(^uint(0)>>1) {
		return 0, fmt.Errorf("%w: body %d > int max", core.ErrMsgTooLarge, bodyLen)
	}
	return int(bodyLen), nil
}
