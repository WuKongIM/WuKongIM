package cluster

import (
	"bytes"
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/propose"
	metafsm "github.com/WuKongIM/WuKongIM/pkg/slot/fsm"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

type optContractDirectProposeRuntime struct {
	lastSlot    multiraft.SlotID
	lastPayload []byte
}

var optContractOKFuture multiraft.Future = optContractImmediateFuture{res: multiraft.Result{Data: []byte("ok")}}

func (r *optContractDirectProposeRuntime) Propose(_ context.Context, slotID multiraft.SlotID, data []byte) (multiraft.Future, error) {
	r.lastSlot = slotID
	r.lastPayload = data
	return optContractOKFuture, nil
}

func (r *optContractDirectProposeRuntime) Status(multiraft.SlotID) (multiraft.Status, error) {
	return multiraft.Status{Role: multiraft.RoleLeader}, nil
}

type optContractImmediateFuture struct {
	res multiraft.Result
}

func (f optContractImmediateFuture) Wait(context.Context) (multiraft.Result, error) {
	return f.res, nil
}

// TestDefaultSlotProposerDirectOptContract verifies that defaultSlotProposer:
//  1. Implements propose.DirectSlotRuntime so local proposals skip propose.EncodePayload.
//  2. Decodes legacy propose envelopes via DecodePayloadView (zero extra command copies)
//     even when leaderCoalescer is attached.
func TestDefaultSlotProposerDirectOptContract(t *testing.T) {
	rt := &optContractDirectProposeRuntime{}
	p := defaultSlotProposer{runtime: rt}
	if _, ok := any(p).(propose.DirectSlotRuntime); !ok {
		t.Fatal("defaultSlotProposer must implement propose.DirectSlotRuntime")
	}

	cmd := metafsm.EncodeNoopCommand()
	if err := p.ProposeCommand(context.Background(), 3, 19, cmd); err != nil {
		t.Fatalf("ProposeCommand: %v", err)
	}
	if rt.lastSlot != 3 || len(rt.lastPayload) != slotProposalEnvelopeSize+len(cmd) || !bytes.Equal(rt.lastPayload[slotProposalEnvelopeSize:], cmd) {
		t.Fatalf("unexpected multiraft payload after ProposeCommand")
	}

	// Legacy Propose with leaderCoalescer attached must not double-clone payload[3:].
	pWithCoalescer := defaultSlotProposer{
		runtime:         rt,
		leaderCoalescer: newPersonDirectorySlotCoalescer(nil),
	}
	envelope := propose.EncodePayload(19, cmd)
	if err := pWithCoalescer.Propose(context.Background(), 3, envelope); err != nil {
		t.Fatalf("Propose(envelope): %v", err)
	}
	if !raceEnabled {
		ctx := context.Background()
		bigCmd := bytes.Repeat([]byte{0x42}, 512)
		bigEnvelope := propose.EncodePayload(19, bigCmd)
		envAllocs := testing.AllocsPerRun(200, func() {
			if err := pWithCoalescer.Propose(ctx, 3, bigEnvelope); err != nil {
				t.Fatalf("Propose: %v", err)
			}
		})
		// Only 1 allocation for multiraftPayload (before DecodePayloadView,
		// Propose + propose cloned bigCmd twice -> 3 allocs/op).
		if envAllocs > 1 {
			t.Fatalf("defaultSlotProposer.Propose(with coalescer) allocs = %.1f, want <= 1", envAllocs)
		}
	}
}
