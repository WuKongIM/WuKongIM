package message

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestMessageEngineWALMinSyncIntervalOptContract ensures writable durable
// MessageDB engines configure a bounded post-sync Pebble WALMinSyncInterval
// (500 µs) so multiple commit-coordinator shards woken on sync completion
// coalesce their built batches into the next single OS WAL fsync while keeping
// idle writes at zero pre-sync delay.
func TestMessageEngineWALMinSyncIntervalOptContract(t *testing.T) {
	opts := messageEngineOptions(nil)
	require.Equal(t, 500*time.Microsecond, opts.WALMinSyncInterval,
		"MessageDB engine options must set 500µs post-sync WALMinSyncInterval")

	eng, err := OpenWithOptions(t.TempDir(), OpenOptions{})
	require.NoError(t, err)
	defer func() {
		require.NoError(t, eng.Close())
	}()
}
