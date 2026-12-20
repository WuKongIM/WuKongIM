package fsm

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/raftlog"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

type pausablePinnedSM struct {
	multiraft.StateMachine
	pinnedSM     multiraft.PinnedSnapshotStateMachine
	batchSM      multiraft.BatchStateMachine
	durableSM    multiraft.DurableAppliedStateMachine
	checkpointSM multiraft.CheckpointStateMachine

	pauseOnce    sync.Once
	started      chan struct{}
	release      <-chan struct{}
	pinCalls     atomic.Int32
	persistCalls atomic.Int32
}

type pausablePinnedHandle struct {
	inner     multiraft.PinnedSnapshot
	pauseOnce *sync.Once
	started   chan struct{}
	release   <-chan struct{}
}

func (h *pausablePinnedHandle) MaterializeWithPrefix(ctx context.Context, prefixLen int) (multiraft.Snapshot, error) {
	if h.pauseOnce != nil {
		h.pauseOnce.Do(func() {
			close(h.started)
			select {
			case <-h.release:
			case <-ctx.Done():
			}
		})
	}
	return h.inner.MaterializeWithPrefix(ctx, prefixLen)
}

func (h *pausablePinnedHandle) Close() error { return h.inner.Close() }

func (w *pausablePinnedSM) ApplyBatch(ctx context.Context, cmds []multiraft.Command) ([][]byte, error) {
	return w.batchSM.ApplyBatch(ctx, cmds)
}
func (w *pausablePinnedSM) DurableAppliedIndex(ctx context.Context) (uint64, error) {
	return w.durableSM.DurableAppliedIndex(ctx)
}
func (w *pausablePinnedSM) RecoveryState(ctx context.Context) (multiraft.CheckpointState, error) {
	return w.checkpointSM.RecoveryState(ctx)
}
func (w *pausablePinnedSM) PersistRecoveryCheckpoint(ctx context.Context, p multiraft.RecoveryCheckpoint) error {
	err := w.checkpointSM.PersistRecoveryCheckpoint(ctx, p)
	if err == nil {
		w.persistCalls.Add(1)
	}
	return err
}
func (w *pausablePinnedSM) PinSnapshot(ctx context.Context) (multiraft.PinnedSnapshot, error) {
	inner, err := w.pinnedSM.PinSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	w.pinCalls.Add(1)
	return &pausablePinnedHandle{
		inner:     inner,
		pauseOnce: &w.pauseOnce,
		started:   w.started,
		release:   w.release,
	}, nil
}

type noopTransport struct{}

func (noopTransport) Send(context.Context, []multiraft.Envelope) error { return nil }

func encodeEnvelopeForTest(hashSlot uint16, cmd []byte) []byte {
	out := make([]byte, 10+len(cmd))
	binary.BigEndian.PutUint16(out[:2], hashSlot)
	copy(out[10:], cmd)
	return out
}

// TestAsyncCompactionReanchorsRecoveryCheckpointAcrossConcurrentApplies verifies
// end-to-end across MetaDB + Slot FSM + raftlog + multiraft that:
//  1. fsm.stateMachine implements multiraft.PinnedSnapshotStateMachine.
//  2. Entries committed and applied WHILE automatic compaction is materializing
//     a pinned snapshot succeed immediately without blocking on compaction.
//  3. After snapshot publication, multiraft re-anchors RecoveryCheckpoint from
//     the published snapshot across the concurrent tail entries and persists it
//     on the serialized apply lane without regressing AppliedIndex.
//  4. Reopening with StartupRecovery=true verifies the cryptographic proof and
//     achieves "checkpoint_reuse" with all pre- and post-pin rows intact.
func TestAsyncCompactionReanchorsRecoveryCheckpointAcrossConcurrentApplies(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	metaDir := filepath.Join(tmpDir, "meta")
	raftDir := filepath.Join(tmpDir, "raft")
	snapDir := filepath.Join(tmpDir, "snapshots")

	mdb, err := metadb.Open(metaDir)
	require.NoError(t, err)
	require.NoError(t, mdb.MetaDB().EnableRecoveryCheckpoints())

	rdb, err := raftlog.Open(raftDir, raftlog.Options{SnapshotPath: snapDir})
	require.NoError(t, err)

	baseSM, err := NewStateMachineWithHashSlots(mdb, 1, []uint16{5})
	require.NoError(t, err)
	pinnedSM, ok := baseSM.(multiraft.PinnedSnapshotStateMachine)
	require.True(t, ok, "fsm.stateMachine must implement multiraft.PinnedSnapshotStateMachine")

	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }

	wrapped := &pausablePinnedSM{
		StateMachine: baseSM,
		pinnedSM:     pinnedSM,
		batchSM:      baseSM.(multiraft.BatchStateMachine),
		durableSM:    baseSM.(multiraft.DurableAppliedStateMachine),
		checkpointSM: baseSM.(multiraft.CheckpointStateMachine),
		started:      started,
		release:      release,
	}

	rt, err := multiraft.New(multiraft.Options{
		NodeID:       1,
		TickInterval: 10 * time.Millisecond,
		Workers:      2,
		Transport:    noopTransport{},
		Raft: multiraft.RaftOptions{
			ElectionTick:  10,
			HeartbeatTick: 1,
			LogCompaction: multiraft.LogCompactionConfig{
				Enabled:        true,
				EnabledSet:     true,
				TriggerEntries: 4, // bootstrap(1) + noop(2) + ch-before-1(3) + ch-before-2(4)
				CheckInterval:  time.Nanosecond,
			},
		},
	})
	require.NoError(t, err)
	cleanedUp := false
	t.Cleanup(func() {
		if !cleanedUp {
			unblock()
			_ = rt.Close()
			_ = rdb.Close()
			_ = mdb.Close()
		}
	})
	t.Cleanup(unblock)

	require.NoError(t, rt.BootstrapSlot(ctx, multiraft.BootstrapSlotRequest{
		Slot: multiraft.SlotOptions{
			ClusterID:    "test-cluster",
			ID:           1,
			Storage:      rdb.ForSlot(1),
			StateMachine: wrapped,
		},
		Voters:   []multiraft.NodeID{1},
		Campaign: true,
	}))

	require.Eventually(t, func() bool {
		st, err := rt.Status(1)
		return err == nil && st.Role == multiraft.RoleLeader
	}, 3*time.Second, 10*time.Millisecond)

	// Propose initial channel creation to trigger async compaction pinned at pinIdx.
	proposeChannel := func(name string) multiraft.Result {
		cmdData := EncodeUpsertChannelCommand(metadb.Channel{
			ChannelID:   name,
			ChannelType: 2,
			SendBan:     1,
		})
		fut, pErr := rt.Propose(ctx, 1, encodeEnvelopeForTest(5, cmdData))
		require.NoError(t, pErr)
		res, wErr := fut.Wait(ctx)
		require.NoError(t, wErr)
		return res
	}

	_ = proposeChannel("ch-before-1")
	resBefore2 := proposeChannel("ch-before-2")

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("async compaction did not start MaterializeWithPrefix")
	}

	// While compaction is paused in MaterializeWithPrefix, propose two MORE
	// entries so applied index advances beyond the pinned snapshot index!
	_ = proposeChannel("ch-during-1")
	resDuring2 := proposeChannel("ch-during-2")
	require.Greater(t, resDuring2.Index, resBefore2.Index)

	// Unblock compaction and wait until BOTH the durable snapshot at
	// resBefore2.Index AND the async Phase 3 PersistRecoveryCheckpoint commit
	// on the apply lane have completed before closing.
	persistsBeforeUnblock := wrapped.persistCalls.Load()
	unblock()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap, sErr := rdb.ForSlot(1).Snapshot(ctx)
		if sErr == nil && snap.Metadata.Index == resBefore2.Index &&
			wrapped.persistCalls.Load() > persistsBeforeUnblock {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	snap1, err := rdb.ForSlot(1).Snapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, resBefore2.Index, snap1.Metadata.Index, "expected durable snapshot at pre-pin index %d", resBefore2.Index)
	require.Greater(t, wrapped.persistCalls.Load(), persistsBeforeUnblock, "expected Phase 3 re-anchored checkpoint persistence")

	// Close everything cleanly, reopen from disk with StartupRecovery=true, and
	// prove that the re-anchored recovery checkpoint passes cryptographic
	// verification ("checkpoint_reuse")!
	require.NoError(t, rt.Close())
	require.NoError(t, rdb.Close())
	require.NoError(t, mdb.Close())
	cleanedUp = true

	mdb2, err := metadb.Open(metaDir)
	require.NoError(t, err)
	defer func() { _ = mdb2.Close() }()
	require.NoError(t, mdb2.MetaDB().EnableRecoveryCheckpoints())

	rdb2, err := raftlog.Open(raftDir, raftlog.Options{SnapshotPath: snapDir})
	require.NoError(t, err)
	defer func() { _ = rdb2.Close() }()

	sm2, err := NewStateMachineWithHashSlots(mdb2, 1, []uint16{5})
	require.NoError(t, err)
	spySM2 := &restoreSpySM{
		StateMachine: sm2,
		batchSM:      sm2.(multiraft.BatchStateMachine),
		durableSM:    sm2.(multiraft.DurableAppliedStateMachine),
		checkpointSM: sm2.(multiraft.CheckpointStateMachine),
		startupSM:    sm2.(multiraft.StartupSnapshotRestorer),
	}

	rt2, err := multiraft.New(multiraft.Options{
		NodeID:       1,
		TickInterval: 10 * time.Millisecond,
		Workers:      2,
		Transport:    noopTransport{},
		Raft: multiraft.RaftOptions{
			ElectionTick:  10,
			HeartbeatTick: 1,
			LogCompaction: multiraft.LogCompactionConfig{Enabled: false, EnabledSet: true},
		},
	})
	require.NoError(t, err)
	defer func() { _ = rt2.Close() }()

	require.NoError(t, rt2.OpenSlot(ctx, multiraft.SlotOptions{
		ClusterID:       "test-cluster",
		ID:              1,
		Storage:         rdb2.ForSlot(1),
		StateMachine:    spySM2,
		StartupRecovery: true,
	}))

	require.Zero(t, spySM2.restoreCalls.Load(), "expected checkpoint_reuse without Restore/RestoreStartupSnapshot rewrite")
	require.Zero(t, spySM2.applyCalls.Load(), "expected checkpoint_reuse without replaying already-certified entries")

	st2, err := rt2.Status(1)
	require.NoError(t, err)
	require.Equal(t, resDuring2.Index, st2.AppliedIndex)

	for _, name := range []string{"ch-before-1", "ch-before-2", "ch-during-1", "ch-during-2"} {
		ch, gErr := mdb2.ForHashSlot(5).GetChannel(ctx, name, 2)
		require.NoError(t, gErr, fmt.Sprintf("channel %s missing after checkpoint_reuse recovery", name))
		require.EqualValues(t, 1, ch.SendBan)
	}
}

type restoreSpySM struct {
	multiraft.StateMachine
	batchSM      multiraft.BatchStateMachine
	durableSM    multiraft.DurableAppliedStateMachine
	checkpointSM multiraft.CheckpointStateMachine
	startupSM    multiraft.StartupSnapshotRestorer
	restoreCalls atomic.Int32
	applyCalls   atomic.Int32
}

func (s *restoreSpySM) Apply(ctx context.Context, cmd multiraft.Command) ([]byte, error) {
	s.applyCalls.Add(1)
	return s.StateMachine.Apply(ctx, cmd)
}
func (s *restoreSpySM) ApplyBatch(ctx context.Context, cmds []multiraft.Command) ([][]byte, error) {
	s.applyCalls.Add(int32(len(cmds)))
	return s.batchSM.ApplyBatch(ctx, cmds)
}
func (s *restoreSpySM) Restore(ctx context.Context, snap multiraft.Snapshot) error {
	s.restoreCalls.Add(1)
	return s.StateMachine.Restore(ctx, snap)
}
func (s *restoreSpySM) RestoreStartupSnapshot(ctx context.Context, snap multiraft.Snapshot, r io.ReadSeeker, size int64, report func(multiraft.RecoveryProgress)) error {
	s.restoreCalls.Add(1)
	return s.startupSM.RestoreStartupSnapshot(ctx, snap, r, size, report)
}
func (s *restoreSpySM) DurableAppliedIndex(ctx context.Context) (uint64, error) {
	return s.durableSM.DurableAppliedIndex(ctx)
}
func (s *restoreSpySM) RecoveryState(ctx context.Context) (multiraft.CheckpointState, error) {
	return s.checkpointSM.RecoveryState(ctx)
}
func (s *restoreSpySM) PersistRecoveryCheckpoint(ctx context.Context, p multiraft.RecoveryCheckpoint) error {
	return s.checkpointSM.PersistRecoveryCheckpoint(ctx, p)
}
