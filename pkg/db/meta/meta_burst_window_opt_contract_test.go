package meta

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/stretchr/testify/require"
)

// TestMetaDBAdaptiveBurstWindowConfigOptContract verifies that MetaDB's commit
// coordinator preserves the 500us idle fast path while widening to 12ms
// during multi-Slot bursts so staggered ApplyBatch writes (e.g., 6ms apart,
// wider than the previous 4ms cap) coalesce into ONE physical WAL commit.
func TestMetaDBAdaptiveBurstWindowConfigOptContract(t *testing.T) {
	require.Equal(t, 500*time.Microsecond, metaCommitFlushWindow)
	require.Equal(t, 12*time.Millisecond, metaCommitAdaptiveBurstFlushWindow)
	require.Equal(t, 25*time.Millisecond, metaCommitAdaptiveBurstIdleWindow)

	// Disable unit-test fast storage for this test so NewDB wires the production
	// commit.Coordinator burst window (500us base / 12ms adaptive burst) rather
	// than the TestNoSync immediate-flush shortcut.
	prev := engine.TestFastStorageEnabled()
	engine.SetTestFastStorage(false)
	t.Cleanup(func() { engine.SetTestFastStorage(prev) })

	store, err := Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	var commits atomic.Int64
	store.meta.committer.SetCommitFunc(func(batch *engine.Batch) error {
		commits.Add(1)
		return batch.Commit(false)
	})

	ctx := context.Background()
	commitUser := func(hs HashSlot, uid string) error {
		b := store.meta.NewBatch()
		if err := b.CreateUser(hs, User{UID: uid}); err != nil {
			return err
		}
		return b.Commit(ctx)
	}

	// 1. Prime burst activity with an idle write.
	require.NoError(t, commitUser(1, "meta-burst-prime"))
	require.Equal(t, int64(1), commits.Load())

	// 2. Submit two concurrent Slot writes staggered by 6ms (> old 4ms cap,
	// < 12ms burst window). They must coalesce into ONE physical commit.
	before := commits.Load()
	var wg sync.WaitGroup
	wg.Add(2)
	errs := make([]error, 2)
	go func() {
		defer wg.Done()
		errs[0] = commitUser(2, fmt.Sprintf("meta-burst-%d", 0))
	}()
	time.Sleep(6 * time.Millisecond)
	go func() {
		defer wg.Done()
		errs[1] = commitUser(3, fmt.Sprintf("meta-burst-%d", 1))
	}()
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	require.Equal(t, int64(1), commits.Load()-before,
		"staggered 6ms multi-Slot MetaDB writes during burst must coalesce into 1 commit under 12ms AdaptiveBurstFlushWindow")
}
