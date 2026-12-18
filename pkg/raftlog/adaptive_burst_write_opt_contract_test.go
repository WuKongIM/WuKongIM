package raftlog

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
	"go.etcd.io/raft/v3/raftpb"
)

// TestRaftLogAdaptiveBurstWriteOptContract defines all failure modes for
// multi-Slot adaptive burst write coalescing in raftlog before implementation:
//  1. Default Open(path, Options{}) preserves WriteBatchMaxWait == 5ms and
//     WriteBatchMaxItems == 128, enables default AdaptiveBurstWriteBatchMaxWait
//     (12ms) and AdaptiveBurstIdleWindow (25ms), and rejects negative values.
//  2. Single-Slot sequential traffic (lastBatchLen == 1 and empty writeCh)
//     MUST NOT widen to AdaptiveBurstWriteBatchMaxWait even when arriving within
//     AdaptiveBurstIdleWindow.
//  3. Multi-Slot concurrent burst (lastBatchLen >= 2 or queued siblings) widens
//     the next arrival's collection window to AdaptiveBurstWriteBatchMaxWait so
//     staggered sibling Slot writes (> WriteBatchMaxWait apart,
//     < AdaptiveBurstWriteBatchMaxWait) coalesce into ONE single Pebble commit.
//  4. Reaching WriteBatchMaxItems during an active widened burst flushes
//     immediately without waiting for the full widened timer.
//  5. Returning to idle (> AdaptiveBurstIdleWindow) resets back to base
//     WriteBatchMaxWait.
func TestRaftLogAdaptiveBurstWriteOptContract(t *testing.T) {
	t.Run("defaults_and_negative_validation", func(t *testing.T) {
		db, err := Open(filepath.Join(t.TempDir(), "raft"), Options{})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })

		require.Equal(t, 5*time.Millisecond, db.options.WriteBatchMaxWait)
		require.Equal(t, 128, db.options.WriteBatchMaxItems)
		require.Equal(t, 12*time.Millisecond, db.options.AdaptiveBurstWriteBatchMaxWait)
		require.Equal(t, 25*time.Millisecond, db.options.AdaptiveBurstIdleWindow)

		for _, bad := range []Options{
			{AdaptiveBurstWriteBatchMaxWait: -time.Nanosecond},
			{AdaptiveBurstIdleWindow: -time.Nanosecond},
		} {
			got, err := Open(filepath.Join(t.TempDir(), "bad"), bad)
			if got != nil {
				_ = got.Close()
			}
			require.Error(t, err, "Open(%+v) must reject negative adaptive burst options", bad)
		}
	})

	t.Run("window_selection_policy_is_deterministic", func(t *testing.T) {
		db := &DB{
			options: Options{
				WriteBatchMaxWait:              5 * time.Millisecond,
				AdaptiveBurstWriteBatchMaxWait: 12 * time.Millisecond,
				AdaptiveBurstIdleWindow:        25 * time.Millisecond,
			},
			writeCh: make(chan *writeRequest, 4),
		}
		now := time.Unix(1000, 0)

		// Idle (zero lastFlushFinishedAt) -> base wait.
		require.Equal(t, 5*time.Millisecond, db.writeBatchWaitFor(now, time.Time{}, 0))
		// Single-Slot sequential write within idle window -> base wait (no widening).
		require.Equal(t, 5*time.Millisecond, db.writeBatchWaitFor(now, now.Add(-2*time.Millisecond), 1))
		// Multi-Slot burst (lastBatchLen >= 2) within idle window -> widened wait.
		require.Equal(t, 12*time.Millisecond, db.writeBatchWaitFor(now, now.Add(-10*time.Millisecond), 2))
		// Queued sibling already waiting in writeCh within idle window -> widened wait.
		db.writeCh <- &writeRequest{}
		require.Equal(t, 12*time.Millisecond, db.writeBatchWaitFor(now, now.Add(-10*time.Millisecond), 1))
		<-db.writeCh
		// Past AdaptiveBurstIdleWindow -> resets back to base wait.
		require.Equal(t, 5*time.Millisecond, db.writeBatchWaitFor(now, now.Add(-30*time.Millisecond), 4))
	})

	t.Run("end_to_end_multi_slot_burst_coalesces_and_early_flushes", func(t *testing.T) {
		db, err := Open(filepath.Join(t.TempDir(), "raft"), Options{
			WriteBatchMaxWait:              4 * time.Millisecond,
			AdaptiveBurstWriteBatchMaxWait: 120 * time.Millisecond,
			AdaptiveBurstIdleWindow:        250 * time.Millisecond,
			WriteBatchMaxItems:             8,
		})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })

		var commits atomic.Int64
		db.writeCommitTestHook = func() error {
			commits.Add(1)
			return nil
		}

		ctx := context.Background()
		saveEntry := func(slot uint64, idx uint64) error {
			return db.ForSlot(slot).Save(ctx, multiraft.PersistentState{
				Entries: []raftpb.Entry{{Term: 1, Index: idx, Type: raftpb.EntryNormal, Data: []byte("x")}},
			})
		}

		// 1. Two sequential single-Slot writes: batch 1 had len == 1 so batch 2
		// stays on base 4ms wait (well below 120ms widened window).
		require.NoError(t, saveEntry(1, 1))
		require.Equal(t, int64(1), commits.Load())

		tSeq := time.Now()
		require.NoError(t, saveEntry(1, 2))
		require.Less(t, time.Since(tSeq), 90*time.Millisecond, "sequential single-item write must NOT widen to 120ms burst window")
		require.Equal(t, int64(2), commits.Load())

		// 2. Multi-Slot concurrent burst (>= 2 items in one batch) activates burst mode.
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); require.NoError(t, saveEntry(2, 1)) }()
		go func() { defer wg.Done(); require.NoError(t, saveEntry(3, 1)) }()
		wg.Wait()
		beforeStaggered := commits.Load()

		// 3. Staggered multi-Slot arrivals separated by 20ms (> base 4ms, < widened 120ms)
		// MUST coalesce into 1 single commit under widened window.
		var burstWG sync.WaitGroup
		burstWG.Add(3)
		go func() { defer burstWG.Done(); require.NoError(t, saveEntry(4, 1)) }()
		time.Sleep(20 * time.Millisecond)
		go func() { defer burstWG.Done(); require.NoError(t, saveEntry(5, 1)) }()
		time.Sleep(20 * time.Millisecond)
		go func() { defer burstWG.Done(); require.NoError(t, saveEntry(6, 1)) }()
		burstWG.Wait()
		require.Equal(t, int64(1), commits.Load()-beforeStaggered, "staggered multi-Slot burst must coalesce into 1 commit under widened window")

		// 4. Hitting WriteBatchMaxItems (8) during active burst flushes early (< 90ms).
		beforeEarly := commits.Load()
		tEarly := time.Now()
		var earlyWG sync.WaitGroup
		earlyWG.Add(8)
		for s := uint64(10); s < 18; s++ {
			go func(slotID uint64) {
				defer earlyWG.Done()
				require.NoError(t, saveEntry(slotID, 1))
			}(s)
		}
		earlyWG.Wait()
		require.Less(t, time.Since(tEarly), 90*time.Millisecond, "hitting WriteBatchMaxItems must flush early")
		require.Equal(t, int64(1), commits.Load()-beforeEarly)
	})
}
