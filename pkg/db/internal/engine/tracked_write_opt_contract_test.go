package engine

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestUntrackedWriteGenOptContract verifies that raw (untracked) Batch commits
// advance UntrackedWriteGen before and after commit, while MarkTracked batches
// do not spuriously advance UntrackedWriteGen (yet still advance QuiescentWriteEpoch).
func TestUntrackedWriteGenOptContract(t *testing.T) {
	db, err := Open(t.TempDir(), Options{})
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	gen0 := db.UntrackedWriteGen()
	ep0, ok0 := db.QuiescentWriteEpoch()
	require.True(t, ok0)

	// Tracked batch advances QuiescentWriteEpoch but NOT UntrackedWriteGen.
	tb := db.NewBatch()
	tb.MarkTracked()
	require.NoError(t, tb.Set([]byte("k1"), []byte("v1")))
	require.NoError(t, tb.Commit(false))
	require.NoError(t, tb.Close())

	require.Equal(t, gen0, db.UntrackedWriteGen(), "tracked commit must not bump UntrackedWriteGen")
	ep1, ok1 := db.QuiescentWriteEpoch()
	require.True(t, ok1)
	require.Greater(t, ep1, ep0, "tracked commit must still bump QuiescentWriteEpoch")

	// Untracked (raw) batch advances BOTH UntrackedWriteGen and QuiescentWriteEpoch.
	ub := db.NewBatch()
	require.NoError(t, ub.Set([]byte("k2"), []byte("v2")))
	require.NoError(t, ub.Commit(false))
	require.NoError(t, ub.Close())

	require.Greater(t, db.UntrackedWriteGen(), gen0, "untracked commit must bump UntrackedWriteGen")
	ep2, ok2 := db.QuiescentWriteEpoch()
	require.True(t, ok2)
	require.Greater(t, ep2, ep1)
}
