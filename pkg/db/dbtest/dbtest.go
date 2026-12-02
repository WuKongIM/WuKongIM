package dbtest

import (
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const (
	testCacheSize    = 4 << 20
	testMemTableSize = 1 << 20
)

// EnableFastUnitStorage enables unit-test-only no-sync and small Pebble budgets
// for the duration of m.Run, restoring production defaults before returning.
func EnableFastUnitStorage(m *testing.M) int {
	engine.SetTestFastStorage(true)
	defer engine.SetTestFastStorage(false)
	return m.Run()
}

// OpenMetaDB opens an isolated in-memory MetaDB for fast unit tests and closes
// both the MetaDB coordinator and backing engine during test cleanup.
func OpenMetaDB(tb testing.TB) *meta.MetaDB {
	tb.Helper()
	eng, err := engine.Open("/mem", engine.Options{
		MemFS:        engine.NewMemFS(),
		CacheSize:    testCacheSize,
		MemTableSize: testMemTableSize,
	})
	if err != nil {
		tb.Fatalf("dbtest.OpenMetaDB: engine.Open: %v", err)
	}
	mdb := meta.NewDB(eng)
	tb.Cleanup(func() {
		mdb.Close()
		if err := eng.Close(); err != nil {
			tb.Fatalf("dbtest.OpenMetaDB: engine.Close: %v", err)
		}
	})
	return mdb
}
