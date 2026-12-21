package propose

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
)

const (
	stageMetaCreateProposeLocal   = "meta_create_propose_local"
	stageMetaCreateProposeForward = "meta_create_propose_forward"
	leaderChangeRetryAttempts     = 100
	leaderChangeRetryBackoff      = 10 * time.Millisecond
)

// Config wires a Service.
type Config struct {
	// LocalNode is this node's stable cluster identity.
	LocalNode uint64
	// Router resolves request targets.
	Router Router
	// Slots proposes to local Slot leaders.
	Slots SlotRuntime
	// Forward forwards requests to remote leaders.
	Forward ForwardClient
}

// Service routes Slot metadata proposals to local or remote leaders.
type Service struct {
	localNode uint64
	router    Router
	slots     SlotRuntime
	forward   ForwardClient
}

// NewService creates a Service from cfg.
func NewService(cfg Config) *Service {
	return &Service{localNode: cfg.LocalNode, router: cfg.Router, slots: cfg.Slots, forward: cfg.Forward}
}

// Propose submits req to the current Slot leader.
func (s *Service) Propose(ctx context.Context, req Request) error {
	_, err := s.propose(ctx, req, false)
	return err
}

// ProposeResult submits req to the current Slot leader and returns apply bytes when supported.
func (s *Service) ProposeResult(ctx context.Context, req Request) ([]byte, error) {
	return s.propose(ctx, req, true)
}

func (s *Service) propose(ctx context.Context, req Request, wantResult bool) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateRequest(req); err != nil {
		return nil, err
	}
	if s == nil || s.router == nil || s.slots == nil {
		return nil, ErrInvalidRequest
	}
	var lastErr error
	for attempt := 0; attempt < leaderChangeRetryAttempts; attempt++ {
		result, err := s.proposeOnceInternal(ctx, req, wantResult)
		if !isLeaderChangeRetryable(err) {
			return result, err
		}
		lastErr = err
		if attempt == leaderChangeRetryAttempts-1 {
			break
		}
		if err := waitLeaderChangeRetry(ctx); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func (s *Service) proposeOnceInternal(ctx context.Context, req Request, wantResult bool) ([]byte, error) {
	route, err := s.route(req)
	if err != nil {
		return nil, err
	}
	var payload []byte
	var lastNotLeader error
	if route.Leader != 0 {
		var result []byte
		result, payload, err = s.proposeToLeaderInternal(ctx, route, route.Leader, req.Command, payload, wantResult)
		if !errors.Is(err, ErrNotLeader) {
			return result, err
		}
		lastNotLeader = err
	}
	for i, peer := range route.Peers {
		if peer == 0 || peer == route.Leader {
			continue
		}
		dup := false
		for j := 0; j < i; j++ {
			if route.Peers[j] == peer {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		var result []byte
		result, payload, err = s.proposeToLeaderInternal(ctx, route, peer, req.Command, payload, wantResult)
		if !errors.Is(err, ErrNotLeader) {
			return result, err
		}
		lastNotLeader = err
	}
	if lastNotLeader != nil {
		return nil, lastNotLeader
	}
	return nil, ErrNotLeader
}

func (s *Service) proposeToLeaderInternal(ctx context.Context, route routing.Route, leader uint64, command []byte, payload []byte, wantResult bool) ([]byte, []byte, error) {
	if leader == s.localNode || s.slots.IsLocalLeader(route.SlotID) {
		started := time.Now()
		var result []byte
		var err error
		if direct, ok := s.slots.(DirectSlotRuntime); ok {
			if wantResult {
				result, err = direct.ProposeCommandResult(ctx, route.SlotID, route.HashSlot, command)
			} else {
				err = direct.ProposeCommand(ctx, route.SlotID, route.HashSlot, command)
			}
		} else {
			if payload == nil {
				payload = EncodePayload(route.HashSlot, command)
			}
			if wantResult {
				if slots, ok := s.slots.(ResultSlotRuntime); ok {
					result, err = slots.ProposeResult(ctx, route.SlotID, payload)
				} else {
					err = s.slots.Propose(ctx, route.SlotID, payload)
				}
			} else {
				err = s.slots.Propose(ctx, route.SlotID, payload)
			}
		}
		ObserveStage(ctx, stageMetaCreateProposeLocal, err, time.Since(started))
		return result, payload, err
	}
	if s.forward == nil {
		return nil, payload, fmt.Errorf("%w: missing forward client", ErrInvalidRequest)
	}
	started := time.Now()
	var result []byte
	var err error
	if direct, ok := s.forward.(DirectForwardClient); ok {
		cmdReq := ForwardCommandRequest{
			SlotID:     route.SlotID,
			HashSlot:   route.HashSlot,
			Class:      ProposalClassFromContext(ctx),
			WantResult: wantResult,
			Command:    command,
		}
		if wantResult {
			result, err = direct.ForwardProposeCommandResult(ctx, leader, cmdReq)
		} else {
			err = direct.ForwardProposeCommand(ctx, leader, cmdReq)
		}
	} else {
		if payload == nil {
			payload = EncodePayload(route.HashSlot, command)
		}
		req := ForwardRequest{
			SlotID:     route.SlotID,
			HashSlot:   route.HashSlot,
			Class:      ProposalClassFromContext(ctx),
			WantResult: wantResult,
			Payload:    payload,
		}
		if wantResult {
			if forward, ok := s.forward.(ResultForwardClient); ok {
				result, err = forward.ForwardProposeResult(ctx, leader, req)
			} else {
				err = s.forward.ForwardPropose(ctx, leader, req)
			}
		} else {
			err = s.forward.ForwardPropose(ctx, leader, req)
		}
	}
	ObserveStage(ctx, stageMetaCreateProposeForward, err, time.Since(started))
	return result, payload, err
}

func isLeaderChangeRetryable(err error) bool {
	return errors.Is(err, ErrNotLeader)
}

func waitLeaderChangeRetry(ctx context.Context) error {
	timer := time.NewTimer(leaderChangeRetryBackoff)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *Service) route(req Request) (routing.Route, error) {
	if req.Target.HasSlotID {
		return s.router.RouteSlot(req.Target.SlotID, req.Target.HashSlot)
	}
	if req.Target.HasHashSlot {
		return s.router.RouteHashSlot(req.Target.HashSlot)
	}
	return s.router.RouteKey(req.Key)
}

func validateRequest(req Request) error {
	if len(req.Command) == 0 {
		return ErrInvalidRequest
	}
	if req.Target.HasSlotID && !req.Target.HasHashSlot {
		return ErrInvalidRequest
	}
	if !req.Target.HasHashSlot && req.Key == "" {
		return ErrInvalidRequest
	}
	return nil
}
