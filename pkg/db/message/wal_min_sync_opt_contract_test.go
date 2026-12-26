package message

import (
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/stretchr/testify/require"
)

// TestMessageEngineWALMinSyncIntervalOptContract ensures writable durable
// MessageDB engines configure a 1ms post-sync Pebble WALMinSyncInterval (wide
// enough to cover the 500µs coordinator FlushWindow plus ~125µs batch Build so
// all 4 shards coalesce into one OS WAL fsync while keeping idle writes at zero
// pre-sync delay) and right-sized isolated background scratch freelists (>= 16).
func TestMessageEngineWALMinSyncIntervalOptContract(t *testing.T) {
	opts := messageEngineOptions(nil)
	require.Equal(t, 1*time.Millisecond, opts.WALMinSyncInterval,
		"MessageDB engine options must set 1ms post-sync WALMinSyncInterval")

	require.GreaterOrEqual(t, maxPooledByKeyAppendBgFree, 16,
		"Engine background by-key scratch freelist must retain >= 16 entries")
	require.GreaterOrEqual(t, maxPooledAppendBgFreelist, 16,
		"MessageDB background append scratch/slab freelists must retain >= 16 entries")

	// Durable engine (explicit DiskSlowThreshold bypasses unit-test fast-storage noSync)
	// must report effective WALMinSyncInterval == 1ms, whereas MemFS/DisableSync report 0.
	durableEng, err := OpenWithOptions(t.TempDir(), OpenOptions{
		DiskSlowThreshold: 5 * time.Second,
	})
	require.NoError(t, err)
	defer func() {
		require.NoError(t, durableEng.Close())
	}()
	require.Equal(t, 1*time.Millisecond, durableEng.engine.WALMinSyncInterval(),
		"durable writable engine must expose 1ms WALMinSyncInterval")

	memDB, err := engine.Open(t.TempDir(), engine.Options{
		WALMinSyncInterval: 1 * time.Millisecond,
		MemFS:              engine.NewMemFS(),
	})
	require.NoError(t, err)
	defer func() {
		require.NoError(t, memDB.Close())
	}()
	require.Zero(t, memDB.WALMinSyncInterval(),
		"MemFS/no-sync engine must report zero effective WALMinSyncInterval")
}
