package cluster

import (
	"testing"

	authority "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/WuKongIM/WuKongIM/pkg/controller"
	"github.com/stretchr/testify/require"
)

type claimFastPathPresenceNode struct {
	PresenceNode
	claim         controller.PresenceGeneration
	ownerSetEpoch uint64
	claimErr      error
	claimCalls    int
	snapshotCalls int
}

func (n *claimFastPathPresenceNode) GetLocalPresenceGeneration(hashSlot uint16) (controller.PresenceGenerationSnapshot, error) {
	n.snapshotCalls++
	if n.claimErr != nil {
		return controller.PresenceGenerationSnapshot{}, n.claimErr
	}
	return controller.PresenceGenerationSnapshot{
		Generation: n.claim,
		OwnerSet:   controller.PresenceOwnerSet{Epoch: n.ownerSetEpoch},
	}, nil
}

func (n *claimFastPathPresenceNode) GetLocalPresenceGenerationClaim(hashSlot uint16) (controller.PresenceGeneration, uint64, error) {
	n.claimCalls++
	if n.claimErr != nil {
		return controller.PresenceGeneration{}, 0, n.claimErr
	}
	return n.claim, n.ownerSetEpoch, nil
}

func TestPresenceAuthorityObservedGenerationUsesZeroCloneClaimFastPath(t *testing.T) {
	target := presence.RouteTarget{
		HashSlot:       5,
		SlotID:         1,
		LeaderNodeID:   1,
		LeaderTerm:     3,
		ConfigEpoch:    4,
		RouteRevision:  5,
		AuthorityEpoch: 6,
	}
	validClaim := controller.PresenceGeneration{
		Fence: controller.PresenceFence{
			HashSlot:     5,
			SlotID:       1,
			LeaderNodeID: 1,
			LeaderTerm:   3,
			ConfigEpoch:  4,
		},
		OwnerSetEpoch:    7,
		ServingBoot:      9,
		Generation:       11,
		AppliedRaftIndex: 13,
	}
	node := &claimFastPathPresenceNode{
		PresenceNode:  &fakePresenceCluster{nodeID: 1},
		claim:         validClaim,
		ownerSetEpoch: 7,
	}
	client := NewPresenceAuthorityClient(node, nil)

	got, err := client.observedGeneration(target)
	require.NoError(t, err)
	require.Equal(t, uint64(11), got.Generation)
	require.Equal(t, 1, node.claimCalls)
	require.Equal(t, 0, node.snapshotCalls)

	// OwnerSetEpoch mismatch must still fail closed with ErrStaleGeneration.
	node.ownerSetEpoch = 8
	_, err = client.observedGeneration(target)
	require.ErrorIs(t, err, authority.ErrStaleGeneration)

	// Target mismatch must fail closed with ErrStaleGeneration.
	node.ownerSetEpoch = 7
	wrongTarget := target
	wrongTarget.LeaderTerm = 99
	_, err = client.observedGeneration(wrongTarget)
	require.ErrorIs(t, err, authority.ErrStaleGeneration)

	// Not-ready error propagates accurately through generationPortError.
	node.claimErr = controller.ErrPresenceGenerationNotReady
	_, err = client.observedGeneration(target)
	require.ErrorIs(t, err, authority.ErrStaleGeneration)
	require.ErrorIs(t, err, controller.ErrPresenceGenerationNotReady)
}
