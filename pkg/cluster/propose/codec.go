package propose

import (
	"encoding/binary"
	"fmt"
)

const (
	payloadVersion        = uint8(1)
	forwardVersionLegacy  = uint8(1)
	forwardVersionClass   = uint8(2)
	forwardVersion        = uint8(3)
	forwardFlagWantResult = uint8(1)
)

// EncodePayload prefixes command with the cluster Slot propose envelope.
func EncodePayload(hashSlot uint16, command []byte) []byte {
	out := make([]byte, 3+len(command))
	out[0] = payloadVersion
	binary.BigEndian.PutUint16(out[1:3], hashSlot)
	copy(out[3:], command)
	return out
}

// DecodePayload decodes a cluster Slot propose envelope and returns an owned command copy.
func DecodePayload(payload []byte) (uint16, []byte, error) {
	hashSlot, view, err := DecodePayloadView(payload)
	if err != nil {
		return 0, nil, err
	}
	return hashSlot, append([]byte(nil), view...), nil
}

// DecodePayloadView decodes a cluster Slot propose envelope returning a read-only
// sub-slice of payload without allocating. Callers must not mutate the returned
// slice and must clone it before retaining it beyond payload's lifetime.
func DecodePayloadView(payload []byte) (uint16, []byte, error) {
	if len(payload) < 3 || payload[0] != payloadVersion {
		return 0, nil, fmt.Errorf("%w: propose payload", ErrInvalidPayload)
	}
	return binary.BigEndian.Uint16(payload[1:3]), payload[3:], nil
}

// EncodeForwardCommandRequest encodes req directly into the standard v3
// forward-propose wire format in a single buffer allocation without first
// allocating an intermediate EncodePayload slice.
func EncodeForwardCommandRequest(req ForwardCommandRequest) ([]byte, error) {
	if req.SlotID == 0 || len(req.Command) == 0 {
		return nil, ErrInvalidRequest
	}
	req.Class = normalizeProposalClass(req.Class)
	payloadLen := 3 + len(req.Command)
	out := make([]byte, 13+payloadLen)
	out[0] = forwardVersion
	out[1] = byte(req.Class)
	if req.WantResult {
		out[2] = forwardFlagWantResult
	}
	binary.BigEndian.PutUint32(out[3:7], req.SlotID)
	binary.BigEndian.PutUint16(out[7:9], req.HashSlot)
	binary.BigEndian.PutUint32(out[9:13], uint32(payloadLen))
	out[13] = payloadVersion
	binary.BigEndian.PutUint16(out[14:16], req.HashSlot)
	copy(out[16:], req.Command)
	return out, nil
}

// EncodeForwardRequest encodes req for remote forwarding.
func EncodeForwardRequest(req ForwardRequest) ([]byte, error) {
	if req.SlotID == 0 || len(req.Payload) == 0 {
		return nil, ErrInvalidRequest
	}
	req.Class = normalizeProposalClass(req.Class)
	out := make([]byte, 13+len(req.Payload))
	out[0] = forwardVersion
	out[1] = byte(req.Class)
	if req.WantResult {
		out[2] = forwardFlagWantResult
	}
	binary.BigEndian.PutUint32(out[3:7], req.SlotID)
	binary.BigEndian.PutUint16(out[7:9], req.HashSlot)
	binary.BigEndian.PutUint32(out[9:13], uint32(len(req.Payload)))
	copy(out[13:], req.Payload)
	return out, nil
}

// DecodeForwardRequest decodes a remote forwarding request.
func DecodeForwardRequest(data []byte) (ForwardRequest, error) {
	if len(data) < 11 {
		return ForwardRequest{}, fmt.Errorf("%w: forward payload", ErrInvalidPayload)
	}
	switch data[0] {
	case forwardVersionLegacy:
		payloadLen := binary.BigEndian.Uint32(data[7:11])
		if int(payloadLen) != len(data)-11 {
			return ForwardRequest{}, fmt.Errorf("%w: forward payload length", ErrInvalidPayload)
		}
		return ForwardRequest{
			SlotID:   binary.BigEndian.Uint32(data[1:5]),
			HashSlot: binary.BigEndian.Uint16(data[5:7]),
			Class:    ProposalClassForeground,
			Payload:  append([]byte(nil), data[11:]...),
		}, nil
	case forwardVersionClass:
		if len(data) < 12 {
			return ForwardRequest{}, fmt.Errorf("%w: forward payload", ErrInvalidPayload)
		}
		payloadLen := binary.BigEndian.Uint32(data[8:12])
		if int(payloadLen) != len(data)-12 {
			return ForwardRequest{}, fmt.Errorf("%w: forward payload length", ErrInvalidPayload)
		}
		return ForwardRequest{
			SlotID:   binary.BigEndian.Uint32(data[2:6]),
			HashSlot: binary.BigEndian.Uint16(data[6:8]),
			Class:    normalizeProposalClass(ProposalClass(data[1])),
			Payload:  append([]byte(nil), data[12:]...),
		}, nil
	case forwardVersion:
		if len(data) < 13 {
			return ForwardRequest{}, fmt.Errorf("%w: forward payload", ErrInvalidPayload)
		}
		payloadLen := binary.BigEndian.Uint32(data[9:13])
		if int(payloadLen) != len(data)-13 {
			return ForwardRequest{}, fmt.Errorf("%w: forward payload length", ErrInvalidPayload)
		}
		return ForwardRequest{
			SlotID:     binary.BigEndian.Uint32(data[3:7]),
			HashSlot:   binary.BigEndian.Uint16(data[7:9]),
			Class:      normalizeProposalClass(ProposalClass(data[1])),
			WantResult: data[2]&forwardFlagWantResult != 0,
			Payload:    append([]byte(nil), data[13:]...),
		}, nil
	default:
		return ForwardRequest{}, fmt.Errorf("%w: forward payload", ErrInvalidPayload)
	}
}
