package propose

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
)

type optContractDirectSlotRuntime struct {
	leader            bool
	directCalls       int
	directResultCalls int
	legacyCalls       int
	lastSlotID        uint32
	lastHashSlot      uint16
	lastCommand       []byte
	returnResult      []byte
	returnErr         error
}

func (s *optContractDirectSlotRuntime) IsLocalLeader(uint32) bool { return s.leader }
func (s *optContractDirectSlotRuntime) Propose(context.Context, uint32, []byte) error {
	s.legacyCalls++
	return s.returnErr
}
func (s *optContractDirectSlotRuntime) ProposeCommand(_ context.Context, slotID uint32, hashSlot uint16, command []byte) error {
	s.directCalls++
	s.lastSlotID = slotID
	s.lastHashSlot = hashSlot
	s.lastCommand = command
	return s.returnErr
}
func (s *optContractDirectSlotRuntime) ProposeCommandResult(_ context.Context, slotID uint32, hashSlot uint16, command []byte) ([]byte, error) {
	s.directResultCalls++
	s.lastSlotID = slotID
	s.lastHashSlot = hashSlot
	s.lastCommand = command
	return s.returnResult, s.returnErr
}

type optContractStubRouter struct {
	route routing.Route
}

func (r *optContractStubRouter) RouteKey(string) (routing.Route, error) { return r.route, nil }
func (r *optContractStubRouter) RouteHashSlot(uint16) (routing.Route, error) {
	return r.route, nil
}
func (r *optContractStubRouter) RouteSlot(uint32, uint16) (routing.Route, error) {
	return r.route, nil
}

type optContractRecordingCaller struct {
	lastNode    uint64
	lastService uint8
	lastPayload []byte
	resp        []byte
}

func (c *optContractRecordingCaller) Call(_ context.Context, nodeID uint64, serviceID uint8, payload []byte) ([]byte, error) {
	c.lastNode = nodeID
	c.lastService = serviceID
	c.lastPayload = payload
	return c.resp, nil
}

// TestDirectProposeAndDecodePayloadViewOptContract defines failure modes for
// DecodePayloadView, DirectSlotRuntime, and DirectForwardClient before implementation:
//  1. DecodePayloadView returns exact (hashSlot, payload[3:], nil) with 0 allocs/op
//     and rejects short or invalid-version envelopes with ErrInvalidPayload.
//  2. Service uses DirectSlotRuntime on local leaders without calling EncodePayload
//     (0 allocs/op on warm local Propose/ProposeResult).
//  3. NetworkForwardClient implements DirectForwardClient and encodes the remote
//     forward frame bit-for-bit identically to EncodeForwardRequest(EncodePayload(...))
//     in a single wire buffer allocation (eliminating intermediate EncodePayload).
func TestDirectProposeAndDecodePayloadViewOptContract(t *testing.T) {
	cmd := bytes.Repeat([]byte("cmd-payload-"), 64)
	enc := EncodePayload(42, cmd)

	hs, view, err := DecodePayloadView(enc)
	if err != nil || hs != 42 || !bytes.Equal(view, cmd) {
		t.Fatalf("DecodePayloadView = (%d, %dB, %v), want (42, %dB, nil)", hs, len(view), err, len(cmd))
	}
	if _, _, err := DecodePayloadView([]byte{1, 0}); !errors.Is(err, ErrInvalidPayload) {
		t.Fatalf("DecodePayloadView(short) err = %v, want ErrInvalidPayload", err)
	}
	if _, _, err := DecodePayloadView([]byte{9, 0, 1, 2}); !errors.Is(err, ErrInvalidPayload) {
		t.Fatalf("DecodePayloadView(bad version) err = %v, want ErrInvalidPayload", err)
	}

	if !raceEnabled {
		allocs := testing.AllocsPerRun(200, func() {
			gotHS, gotView, gotErr := DecodePayloadView(enc)
			if gotErr != nil || gotHS != 42 || len(gotView) != len(cmd) {
				t.Fatalf("unexpected view decode: %d %d %v", gotHS, len(gotView), gotErr)
			}
		})
		if allocs != 0 {
			t.Fatalf("DecodePayloadView allocs = %.1f, want 0", allocs)
		}
	}

	// Local leader with DirectSlotRuntime bypasses EncodePayload completely.
	directSlots := &optContractDirectSlotRuntime{leader: true, returnResult: []byte("ok")}
	router := &optContractStubRouter{route: routing.Route{SlotID: 5, HashSlot: 17, Leader: 1, Peers: []uint64{1, 2}}}
	svc := NewService(Config{LocalNode: 1, Router: router, Slots: directSlots})
	req := Request{
		Target:  Target{HasSlotID: true, SlotID: 5, HasHashSlot: true, HashSlot: 17},
		Command: cmd,
	}
	if err := svc.Propose(context.Background(), req); err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if directSlots.directCalls != 1 || directSlots.legacyCalls != 0 || directSlots.lastHashSlot != 17 || !bytes.Equal(directSlots.lastCommand, cmd) {
		t.Fatalf("direct local Propose mismatch: direct=%d legacy=%d hs=%d", directSlots.directCalls, directSlots.legacyCalls, directSlots.lastHashSlot)
	}
	res, err := svc.ProposeResult(context.Background(), req)
	if err != nil || string(res) != "ok" || directSlots.directResultCalls != 1 {
		t.Fatalf("direct local ProposeResult = (%q, %v, calls=%d)", res, err, directSlots.directResultCalls)
	}
	if !raceEnabled {
		ctx := context.Background()
		localAllocs := testing.AllocsPerRun(200, func() {
			if err := svc.Propose(ctx, req); err != nil {
				t.Fatalf("Propose: %v", err)
			}
		})
		if localAllocs != 0 {
			t.Fatalf("Service.Propose(DirectSlotRuntime) allocs = %.1f, want 0", localAllocs)
		}
	}

	// Remote forward via NetworkForwardClient uses DirectForwardClient and produces
	// bit-for-bit identical wire bytes in 1 buffer allocation (no intermediate EncodePayload).
	caller := &optContractRecordingCaller{resp: []byte("res")}
	fwd := NewNetworkForwardClient(caller)
	if _, ok := any(fwd).(DirectForwardClient); !ok {
		t.Fatal("NetworkForwardClient must implement DirectForwardClient")
	}
	remoteRouter := &optContractStubRouter{route: routing.Route{SlotID: 7, HashSlot: 23, Leader: 2, Peers: []uint64{1, 2}}}
	remoteSvc := NewService(Config{LocalNode: 1, Router: remoteRouter, Slots: &optContractDirectSlotRuntime{leader: false}, Forward: fwd})
	remoteReq := Request{
		Target:  Target{HasSlotID: true, SlotID: 7, HasHashSlot: true, HashSlot: 23},
		Command: cmd,
	}
	ctxBg := WithProposalClass(context.Background(), ProposalClassBackground)
	gotRes, err := remoteSvc.ProposeResult(ctxBg, remoteReq)
	if err != nil || string(gotRes) != "res" {
		t.Fatalf("remote ProposeResult = (%q, %v)", gotRes, err)
	}
	wantWire, err := EncodeForwardRequest(ForwardRequest{
		SlotID:     7,
		HashSlot:   23,
		Class:      ProposalClassBackground,
		WantResult: true,
		Payload:    EncodePayload(23, cmd),
	})
	if err != nil {
		t.Fatalf("EncodeForwardRequest: %v", err)
	}
	if !bytes.Equal(caller.lastPayload, wantWire) {
		t.Fatalf("DirectForwardClient wire bytes differ from EncodeForwardRequest(EncodePayload)")
	}
	if !raceEnabled {
		fwdAllocs := testing.AllocsPerRun(200, func() {
			if _, err := remoteSvc.ProposeResult(ctxBg, remoteReq); err != nil {
				t.Fatalf("remote ProposeResult: %v", err)
			}
		})
		// Only 1 allocation for the encoded forward wire frame (previously 2: EncodePayload + EncodeForwardRequest).
		if fwdAllocs > 1 {
			t.Fatalf("remote Service.ProposeResult(DirectForwardClient) allocs = %.1f, want <= 1", fwdAllocs)
		}
	}
}
