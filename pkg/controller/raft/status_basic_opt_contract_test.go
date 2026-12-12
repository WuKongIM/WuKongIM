package raft

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.etcd.io/raft/v3/raftpb"
)

// TestBasicStatusUpdateOptContract verifies all failure modes for splitting
// fast BasicStatus updates from membership-refreshing Status updates:
//  1. Startup populates initial Voters and Learners accurately.
//  2. Steady-state step/tick/Ready transitions update Role, LeaderID, Term,
//     CommitIndex, and AppliedIndex while preserving Voters and Learners.
//  3. ConfChange mutations refresh Voters and Learners accurately.
//  4. Returned Status slices cannot be mutated across calls to corrupt Service.
func TestBasicStatusUpdateOptContract(t *testing.T) {
	dir := t.TempDir()
	svc, err := NewService(Config{
		NodeID:         1,
		Peers:          []Peer{{NodeID: 1, Addr: "127.0.0.1:1"}},
		AllowBootstrap: true,
		RaftDir:        filepath.Join(dir, "controller-raft"),
		StateMachine:   newTestStateMachine(t, filepath.Join(dir, "cluster-state.json")),
		Transport:      discardRecoveryTransport{},
		TickInterval:   20 * time.Millisecond,
	})
	require.NoError(t, err)
	require.NoError(t, svc.Start(context.Background()))
	t.Cleanup(func() { _ = svc.Stop() })

	require.Eventually(t, func() bool {
		return svc.Status().Role == RoleLeader
	}, 3*time.Second, 10*time.Millisecond)

	st := svc.Status()
	require.Equal(t, uint64(1), st.LeaderID)
	require.Equal(t, []uint64{1}, st.Voters)
	require.Empty(t, st.Learners)

	// Mutating caller-visible slice must not corrupt internal cached membership.
	st.Voters[0] = 999
	require.Equal(t, []uint64{1}, svc.Status().Voters)

	// Steady-state normal proposals advance CommitIndex/AppliedIndex and preserve Voters.
	beforeCommit := svc.Status().CommitIndex
	for i := 0; i < 5; i++ {
		require.NoError(t, svc.ProbePropose(context.Background()))
	}
	after := svc.Status()
	require.GreaterOrEqual(t, after.CommitIndex, beforeCommit+5)
	require.GreaterOrEqual(t, after.AppliedIndex, beforeCommit+5)
	require.Equal(t, RoleLeader, after.Role)
	require.Equal(t, []uint64{1}, after.Voters)
	require.Empty(t, after.Learners)

	// ConfChange adding a learner must refresh Learners immediately.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = svc.AddLearner(ctx, 2)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		cur := svc.Status()
		return len(cur.Voters) == 1 && cur.Voters[0] == 1 && len(cur.Learners) == 1 && cur.Learners[0] == 2
	}, 3*time.Second, 10*time.Millisecond)

	// Removing learner via membership ConfChange must refresh Learners back to empty.
	_, err = svc.submitMembershipChange(ctx, raftpb.ConfChange{
		Type:   raftpb.ConfChangeRemoveNode,
		NodeID: 2,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		cur := svc.Status()
		return len(cur.Voters) == 1 && cur.Voters[0] == 1 && len(cur.Learners) == 0
	}, 3*time.Second, 10*time.Millisecond)
}
