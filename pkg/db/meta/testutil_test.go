package meta

import (
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

type testMetaStore struct {
	engine *engine.DB
	db     *MetaDB
}

func openTestMetaStore(tb testing.TB) *testMetaStore {
	tb.Helper()
	opts := engine.Options{}
	path := tb.TempDir()
	if engine.TestFastStorageEnabled() {
		path = "/mem"
		opts = engine.Options{
			MemFS:        engine.NewMemFS(),
			CacheSize:    4 << 20,
			MemTableSize: 1 << 20,
		}
	}
	eng, err := engine.Open(path, opts)
	if err != nil {
		tb.Fatalf("engine.Open(): %v", err)
	}
	return &testMetaStore{engine: eng, db: NewDB(eng)}
}

func (s *testMetaStore) close(tb testing.TB) {
	tb.Helper()
	if s == nil || s.engine == nil {
		return
	}
	if s.db != nil {
		s.db.close()
	}
	if err := s.engine.Close(); err != nil {
		tb.Fatalf("engine.Close(): %v", err)
	}
}
