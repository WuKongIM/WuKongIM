package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/controller"
)

const presenceControlMaxBytes = 512 << 10

// PresenceControl is a rare control-plane protocol, separate from hot UID RPCs.
type PresenceControl interface {
	PresenceCapabilities() controller.PresenceCapabilities
	EnsurePresenceOwnerSet(context.Context) (controller.PresenceOwnerSet, error)
	ClaimPresenceGeneration(context.Context, controller.ClaimPresenceGenerationRequest) (controller.PresenceGeneration, error)
	GetPresenceGeneration(context.Context, uint16) (controller.PresenceGenerationSnapshot, error)
}

type presenceControlRequest struct {
	Version   uint32                                     `json:"version"`
	Operation string                                     `json:"operation"`
	HashSlot  uint16                                     `json:"hash_slot,omitempty"`
	Claim     *controller.ClaimPresenceGenerationRequest `json:"claim,omitempty"`
}
type presenceControlResponse struct {
	Version      uint32                                `json:"version"`
	Error        string                                `json:"error,omitempty"`
	Capabilities controller.PresenceCapabilities       `json:"capabilities,omitempty"`
	Owners       controller.PresenceOwnerSet           `json:"owners,omitempty"`
	Generation   controller.PresenceGeneration         `json:"generation,omitempty"`
	Snapshot     controller.PresenceGenerationSnapshot `json:"snapshot,omitempty"`
}

// PresenceControlClient never silently falls back to legacy presence semantics.
type PresenceControlClient struct{ caller clusternet.Caller }

func NewPresenceControlClient(caller clusternet.Caller) *PresenceControlClient {
	return &PresenceControlClient{caller: caller}
}
func (c *PresenceControlClient) Capabilities(ctx context.Context, nodeID uint64) (controller.PresenceCapabilities, error) {
	r, e := c.call(ctx, nodeID, presenceControlRequest{Operation: "capabilities"})
	return r.Capabilities, e
}
func (c *PresenceControlClient) Ensure(ctx context.Context, nodeID uint64) (controller.PresenceOwnerSet, error) {
	r, e := c.call(ctx, nodeID, presenceControlRequest{Operation: "ensure"})
	return r.Owners, e
}
func (c *PresenceControlClient) Claim(ctx context.Context, nodeID uint64, req controller.ClaimPresenceGenerationRequest) (controller.PresenceGeneration, error) {
	r, e := c.call(ctx, nodeID, presenceControlRequest{Operation: "claim", Claim: &req})
	return r.Generation, e
}
func (c *PresenceControlClient) Get(ctx context.Context, nodeID uint64, hashSlot uint16) (controller.PresenceGenerationSnapshot, error) {
	r, e := c.call(ctx, nodeID, presenceControlRequest{Operation: "get", HashSlot: hashSlot})
	return r.Snapshot, e
}
func (c *PresenceControlClient) call(ctx context.Context, nodeID uint64, req presenceControlRequest) (presenceControlResponse, error) {
	var out presenceControlResponse
	if c == nil || c.caller == nil || nodeID == 0 {
		return out, controller.ErrPresenceGenerationNotReady
	}
	req.Version = 1
	payload, err := json.Marshal(req)
	if err != nil {
		return out, err
	}
	response, err := clusternet.CallOwnedPayload(ctx, c.caller, nodeID, clusternet.RPCPresenceControl, payload)
	if err != nil {
		return out, err
	}
	if err = decodePresenceControl(response, &out); err != nil {
		return out, err
	}
	if out.Version != 1 {
		return out, controller.ErrPresenceGenerationNotReady
	}
	switch out.Error {
	case "":
		return out, nil
	case "conflict":
		return out, controller.ErrPresenceGenerationConflict
	case "not_leader":
		return out, controller.ErrNotLeader
	default:
		// "not_ready:<reason>" keeps a closed Controller reason; any other
		// or unknown value stays a plain not-ready, as older peers decode it.
		if name, ok := strings.CutPrefix(out.Error, presenceNotReadyReasonPrefix); ok {
			if reason, known := controller.ParsePresenceRejectReason(name); known {
				return out, controller.PresenceRejection(reason)
			}
		}
		return out, controller.ErrPresenceGenerationNotReady
	}
}

// presenceNotReadyReasonPrefix marks a not-ready reply carrying a closed reason.
const presenceNotReadyReasonPrefix = "not_ready:"

// NewPresenceControlHandler retains caller cancellation for committed reads,
// while admitted durable Ensure/Claim mutations keep their execution ownership.
func NewPresenceControlHandler(backend PresenceControl) clusternet.Handler {
	return presenceControlHandler{backend: backend}
}

type presenceControlHandler struct{ backend PresenceControl }

// CancelRunningFor uses the same bounded request decoder as dispatch. Unknown
// versions, fields, shapes and operations never acquire read cancellation policy.
func (h presenceControlHandler) CancelRunningFor(payload []byte) bool {
	if h.backend == nil {
		return false
	}
	if ok, handled := classifyPresenceControlReadFast(payload); handled {
		return ok
	}
	var req presenceControlRequest
	if decodePresenceControl(payload, &req) != nil || req.Version != 1 || req.Claim != nil {
		return false
	}
	switch req.Operation {
	case "capabilities":
		return req.HashSlot == 0
	case "get":
		return true
	default:
		return false
	}
}

// classifyPresenceControlReadFast performs zero-allocation strict classification
// for canonical presenceControlRequest JSON payloads without escapes or Claim
// bodies, falling back to decodePresenceControl on any complex token.
func classifyPresenceControlReadFast(data []byte) (result bool, handled bool) {
	if len(data) == 0 || len(data) > presenceControlMaxBytes {
		return false, true
	}
	i := skipJSONSpace(data, 0)
	if i >= len(data) || data[i] != '{' {
		return false, true
	}
	i = skipJSONSpace(data, i+1)
	if i >= len(data) {
		return false, true
	}
	var (
		version  uint32
		hashSlot uint16
		op       []byte
		hasClaim bool
	)
	if data[i] != '}' {
		for {
			key, next, ok := readPlainJSONString(data, i)
			if !ok {
				return false, false
			}
			i = skipJSONSpace(data, next)
			if i >= len(data) || data[i] != ':' {
				return false, true
			}
			i = skipJSONSpace(data, i+1)
			if i >= len(data) {
				return false, true
			}
			switch string(key) {
			case "version":
				v, nextPos, valid := readPlainJSONUint(data, i, 1<<32-1)
				if !valid {
					return false, false
				}
				version = uint32(v)
				i = nextPos
			case "hash_slot":
				v, nextPos, valid := readPlainJSONUint(data, i, 1<<16-1)
				if !valid {
					return false, false
				}
				hashSlot = uint16(v)
				i = nextPos
			case "operation":
				val, nextPos, valid := readPlainJSONString(data, i)
				if !valid {
					return false, false
				}
				op = val
				i = nextPos
			case "claim":
				if i+4 <= len(data) && string(data[i:i+4]) == "null" {
					hasClaim = false
					i += 4
				} else {
					return false, false
				}
			default:
				// DisallowUnknownFields rejects any unrecognized key.
				return false, true
			}
			i = skipJSONSpace(data, i)
			if i >= len(data) {
				return false, true
			}
			if data[i] == ',' {
				i = skipJSONSpace(data, i+1)
				if i >= len(data) {
					return false, true
				}
				continue
			}
			if data[i] == '}' {
				break
			}
			return false, true
		}
	}
	i = skipJSONSpace(data, i+1)
	if i != len(data) {
		return false, true
	}
	if version != 1 || hasClaim {
		return false, true
	}
	switch string(op) {
	case "capabilities":
		return hashSlot == 0, true
	case "get":
		return true, true
	default:
		return false, true
	}
}

func skipJSONSpace(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

func readPlainJSONString(data []byte, i int) ([]byte, int, bool) {
	if i >= len(data) || data[i] != '"' {
		return nil, i, false
	}
	start := i + 1
	for j := start; j < len(data); j++ {
		c := data[j]
		if c == '"' {
			return data[start:j], j + 1, true
		}
		if c == '\\' || c < 0x20 || c >= 0x80 {
			return nil, i, false
		}
	}
	return nil, i, false
}

func readPlainJSONUint(data []byte, i int, maxVal uint64) (uint64, int, bool) {
	if i >= len(data) || data[i] < '0' || data[i] > '9' {
		return 0, i, false
	}
	if data[i] == '0' {
		if i+1 < len(data) && ((data[i+1] >= '0' && data[i+1] <= '9') || data[i+1] == '.' || data[i+1] == 'e' || data[i+1] == 'E') {
			return 0, i, false
		}
		return 0, i + 1, true
	}
	var v uint64
	j := i
	for j < len(data) && data[j] >= '0' && data[j] <= '9' {
		d := uint64(data[j] - '0')
		if v > (maxVal-d)/10 {
			return 0, i, false
		}
		v = v*10 + d
		j++
	}
	if j < len(data) && (data[j] == '.' || data[j] == 'e' || data[j] == 'E') {
		return 0, i, false
	}
	return v, j, true
}

func (h presenceControlHandler) HandleRPC(ctx context.Context, payload []byte) ([]byte, error) {
	backend := h.backend
	var req presenceControlRequest
	if err := decodePresenceControl(payload, &req); err != nil {
		return nil, err
	}
	if req.Version != 1 || backend == nil {
		return nil, controller.ErrPresenceGenerationNotReady
	}
	var out presenceControlResponse
	out.Version = 1
	var err error
	switch req.Operation {
	case "capabilities":
		if req.Claim != nil || req.HashSlot != 0 {
			return nil, controller.ErrPresenceGenerationNotReady
		}
		out.Capabilities = backend.PresenceCapabilities()
	case "ensure":
		if req.Claim != nil || req.HashSlot != 0 {
			return nil, controller.ErrPresenceGenerationNotReady
		}
		out.Owners, err = backend.EnsurePresenceOwnerSet(ctx)
	case "claim":
		if req.Claim == nil || req.HashSlot != 0 {
			return nil, controller.ErrPresenceGenerationNotReady
		}
		out.Generation, err = backend.ClaimPresenceGeneration(ctx, *req.Claim)
	case "get":
		if req.Claim != nil {
			return nil, controller.ErrPresenceGenerationNotReady
		}
		out.Snapshot, err = backend.GetPresenceGeneration(ctx, req.HashSlot)
	default:
		return nil, controller.ErrPresenceGenerationNotReady
	}
	if err != nil {
		switch {
		case errors.Is(err, controller.ErrPresenceGenerationConflict):
			out.Error = "conflict"
		case errors.Is(err, controller.ErrNotLeader):
			out.Error = "not_leader"
		default:
			out.Error = "not_ready"
			if reason := controller.PresenceRejectReasonOf(err); reason != controller.PresenceRejectUnknown {
				out.Error = presenceNotReadyReasonPrefix + reason.String()
			}
		}
	}
	result, err := json.Marshal(out)
	if len(result) > presenceControlMaxBytes {
		return nil, controller.ErrPresenceGenerationNotReady
	}
	return result, err
}
func decodePresenceControl(data []byte, out any) error {
	if len(data) == 0 || len(data) > presenceControlMaxBytes {
		return fmt.Errorf("presence control: invalid payload size")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("presence control: trailing payload")
	}
	return nil
}

// These facade calls are local-leader only; Node owns exact-leader forwarding.
func (r *Runtime) EnsurePresenceOwnerSet(ctx context.Context) (controller.PresenceOwnerSet, error) {
	if r == nil || r.backend == nil {
		return controller.PresenceOwnerSet{}, controller.ErrNotStarted
	}
	return r.backend.EnsurePresenceOwnerSet(ctx)
}
func (r *Runtime) ClaimPresenceGeneration(ctx context.Context, req controller.ClaimPresenceGenerationRequest) (controller.PresenceGeneration, error) {
	if r == nil || r.backend == nil {
		return controller.PresenceGeneration{}, controller.ErrNotStarted
	}
	return r.backend.ClaimPresenceGeneration(ctx, req)
}
func (r *Runtime) GetPresenceGeneration(ctx context.Context, slot uint16) (controller.PresenceGenerationSnapshot, error) {
	if r == nil || r.backend == nil {
		return controller.PresenceGenerationSnapshot{}, controller.ErrNotStarted
	}
	return r.backend.GetPresenceGeneration(ctx, slot)
}
