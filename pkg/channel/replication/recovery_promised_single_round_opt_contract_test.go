package replication

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

// TestRecoveryPromisedSingleRoundOptContract defines failure modes for skipping
// the redundant Round-2 identity page probe in recoverQuorumPrefix when a
// promised frontier round ALREADY proves an exact committed quorum tail:
//  1. When Promise != zero, Continuation == nil, quorumLEO > 0,
//     certifiedCommitted == quorumLEO, no voter reports a longer tail
//     (NeedsConvergence == false), and a quorum reports identical
//     (LEO == quorumLEO, Committed == quorumLEO, TailIdentity == id),
//     recoverQuorumPrefix completes in EXACTLY 1 probe round per voter with
//     exact selection and supporter parity.
//  2. Minority longer tail (NeedsConvergence == true), uncommitted tail
//     (certifiedCommitted < quorumLEO), conflicting TailIdentity across voters,
//     zero Promise (legacy promise-less recovery), and Continuation != nil all
//     MUST continue executing the full multi-round page probe without skipping.
func TestRecoveryPromisedSingleRoundOptContract(t *testing.T) {
	promise := AuthorityID{ChannelEpoch: 3, LeaderTerm: 2, FenceVersion: 1}

	t.Run("promised_clean_committed_tail_completes_in_one_round", func(t *testing.T) {
		tail := recoveryIdentity(5, 5)
		dispatcher := &scriptedRecoveryProbeDispatcher{results: map[ch.NodeID]ProbeResult{
			1: recoveryReport(1, 5, 5, []EntryProbe{{Index: 5, Present: true, Identity: tail}}).Result,
			2: recoveryReport(2, 5, 5, []EntryProbe{{Index: 5, Present: true, Identity: tail}}).Result,
			3: recoveryReport(3, 5, 5, []EntryProbe{{Index: 5, Present: true, Identity: tail}}).Result,
		}}

		selected, err := recoverQuorumPrefix(context.Background(), recoveryProbeRequest{
			ChannelKey: "1:clean-promised", ChannelID: ch.ChannelID{ID: "clean-promised", Type: 1},
			Leader: 1, Voters: []ch.NodeID{1, 2, 3}, Quorum: 2, Timeout: time.Minute,
			Promise: promise,
		}, dispatcher)
		require.NoError(t, err)
		require.False(t, selected.NeedsConvergence)
		require.EqualValues(t, 5, selected.Index)
		require.Equal(t, tail, selected.Identity)
		require.EqualValues(t, 5, selected.CertifiedCommitted)
		require.Equal(t, tail, selected.CertifiedIdentity)
		require.Nil(t, selected.Continuation)
		wantSupporters := []recoverySupporter{
			{Voter: 1, State: dispatcher.results[1].State},
			{Voter: 2, State: dispatcher.results[2].State},
			{Voter: 3, State: dispatcher.results[3].State},
		}
		require.Equal(t, wantSupporters, selected.Supporters)

		// Must complete in exactly 1 probe round (frontier nil) without issuing a redundant Round-2 {5} page!
		wantIndexes := [][]uint64{nil}
		for voter := ch.NodeID(1); voter <= 3; voter++ {
			require.True(t, reflect.DeepEqual(dispatcher.indexes[voter], wantIndexes),
				"voter %d probe indexes = %v, want single frontier round %v", voter, dispatcher.indexes[voter], wantIndexes)
		}
	})

	t.Run("promised_quorum_clean_with_lagging_third_voter_completes_in_one_round", func(t *testing.T) {
		tail := recoveryIdentity(5, 5)
		lagging := recoveryIdentity(3, 3)
		dispatcher := &scriptedRecoveryProbeDispatcher{results: map[ch.NodeID]ProbeResult{
			1: recoveryReport(1, 5, 5, []EntryProbe{{Index: 5, Present: true, Identity: tail}}).Result,
			2: recoveryReport(2, 5, 5, []EntryProbe{{Index: 5, Present: true, Identity: tail}}).Result,
			3: recoveryReport(3, 3, 3, []EntryProbe{{Index: 3, Present: true, Identity: lagging}}).Result,
		}}

		selected, err := recoverQuorumPrefix(context.Background(), recoveryProbeRequest{
			ChannelKey: "1:lagging-third", ChannelID: ch.ChannelID{ID: "lagging-third", Type: 1},
			Leader: 1, Voters: []ch.NodeID{1, 2, 3}, Quorum: 2, Timeout: time.Minute,
			Promise: promise,
		}, dispatcher)
		require.NoError(t, err)
		require.False(t, selected.NeedsConvergence)
		require.EqualValues(t, 5, selected.Index)
		require.Equal(t, tail, selected.Identity)
		require.EqualValues(t, 5, selected.CertifiedCommitted)
		require.Equal(t, tail, selected.CertifiedIdentity)
		// Only voters 1 and 2 match exact tail 5; lagging voter 3 must NOT be listed as supporter of 5.
		wantSupporters := []recoverySupporter{
			{Voter: 1, State: dispatcher.results[1].State},
			{Voter: 2, State: dispatcher.results[2].State},
		}
		require.Equal(t, wantSupporters, selected.Supporters)
		for voter := ch.NodeID(1); voter <= 3; voter++ {
			require.Len(t, dispatcher.indexes[voter], 1, "voter %d should only receive 1 probe round", voter)
		}
	})

	t.Run("minority_longer_tail_still_runs_round_two_and_flags_convergence", func(t *testing.T) {
		prefix := recoveryIdentity(5, 5)
		longer := recoveryIdentityAfter(prefix, 6, 6)
		dispatcher := &scriptedRecoveryProbeDispatcher{results: map[ch.NodeID]ProbeResult{
			1: recoveryReport(1, 5, 5, []EntryProbe{{Index: 5, Present: true, Identity: prefix}}).Result,
			2: recoveryReport(2, 5, 5, []EntryProbe{{Index: 5, Present: true, Identity: prefix}}).Result,
			3: recoveryReport(3, 6, 0, []EntryProbe{{Index: 6, Present: true, Identity: longer}, {Index: 5, Present: true, Identity: prefix}}).Result,
		}}

		selected, err := recoverQuorumPrefix(context.Background(), recoveryProbeRequest{
			ChannelKey: "1:longer-tail", ChannelID: ch.ChannelID{ID: "longer-tail", Type: 1},
			Leader: 1, Voters: []ch.NodeID{1, 2, 3}, Quorum: 2, Timeout: time.Minute,
			Promise: promise,
		}, dispatcher)
		require.NoError(t, err)
		require.True(t, selected.NeedsConvergence)
		require.EqualValues(t, 5, selected.Index)
		require.Len(t, dispatcher.indexes[1], 2, "longer minority tail must still run Round 2")
	})

	t.Run("uncommitted_tail_or_conflicting_tail_identity_still_runs_full_probe", func(t *testing.T) {
		id4 := recoveryIdentity(4, 4)
		id5 := recoveryIdentityAfter(id4, 5, 5)
		uncommitted := &scriptedRecoveryProbeDispatcher{results: map[ch.NodeID]ProbeResult{
			1: recoveryReport(1, 5, 4, []EntryProbe{{Index: 5, Present: true, Identity: id5}, {Index: 4, Present: true, Identity: id4}}).Result,
			2: recoveryReport(2, 5, 4, []EntryProbe{{Index: 5, Present: true, Identity: id5}, {Index: 4, Present: true, Identity: id4}}).Result,
			3: recoveryReport(3, 5, 4, []EntryProbe{{Index: 5, Present: true, Identity: id5}, {Index: 4, Present: true, Identity: id4}}).Result,
		}}
		selected, err := recoverQuorumPrefix(context.Background(), recoveryProbeRequest{
			ChannelKey: "1:uncommitted", ChannelID: ch.ChannelID{ID: "uncommitted", Type: 1},
			Leader: 1, Voters: []ch.NodeID{1, 2, 3}, Quorum: 2, Timeout: time.Minute,
			Promise: promise,
		}, uncommitted)
		require.NoError(t, err)
		require.EqualValues(t, 5, selected.Index)
		require.Len(t, uncommitted.indexes[1], 2, "uncommitted suffix must still verify full chain")

		// Conflicting tail identities across voters at LEO == Committed == 5 must fail closed.
		conflictA := recoveryIdentity(5, 5)
		conflictB := recoveryIdentity(5, 6)
		conflictC := recoveryIdentity(5, 7)
		conflicting := &scriptedRecoveryProbeDispatcher{results: map[ch.NodeID]ProbeResult{
			1: recoveryReport(1, 5, 5, []EntryProbe{{Index: 5, Present: true, Identity: conflictA}}).Result,
			2: recoveryReport(2, 5, 5, []EntryProbe{{Index: 5, Present: true, Identity: conflictB}}).Result,
			3: recoveryReport(3, 5, 5, []EntryProbe{{Index: 5, Present: true, Identity: conflictC}}).Result,
		}}
		_, err = recoverQuorumPrefix(context.Background(), recoveryProbeRequest{
			ChannelKey: "1:conflict", ChannelID: ch.ChannelID{ID: "conflict", Type: 1},
			Leader: 1, Voters: []ch.NodeID{1, 2, 3}, Quorum: 2, Timeout: time.Minute,
			Promise: promise,
		}, conflicting)
		require.True(t, errors.Is(err, ch.ErrLogConflict), "conflicting committed tails must return ErrLogConflict, got %v", err)
	})

	t.Run("zero_promise_keeps_two_round_proof", func(t *testing.T) {
		tail := recoveryIdentity(5, 5)
		dispatcher := &scriptedRecoveryProbeDispatcher{results: map[ch.NodeID]ProbeResult{
			1: recoveryReport(1, 5, 5, []EntryProbe{{Index: 5, Present: true, Identity: tail}}).Result,
			2: recoveryReport(2, 5, 5, []EntryProbe{{Index: 5, Present: true, Identity: tail}}).Result,
			3: recoveryReport(3, 5, 5, []EntryProbe{{Index: 5, Present: true, Identity: tail}}).Result,
		}}
		selected, err := recoverQuorumPrefix(context.Background(), recoveryProbeRequest{
			ChannelKey: "1:no-promise", ChannelID: ch.ChannelID{ID: "no-promise", Type: 1},
			Leader: 1, Voters: []ch.NodeID{1, 2, 3}, Quorum: 2, Timeout: time.Minute,
		}, dispatcher)
		require.NoError(t, err)
		require.EqualValues(t, 5, selected.Index)
		require.Len(t, dispatcher.indexes[1], 2, "promise-less recovery must retain 2-round verification")
	})
}
