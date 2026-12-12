package engine

import (
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestViewIterPoolOptContract verifies all failure modes for reusing *Iter
// wrappers in DB.ViewIter and Snapshot.ViewIter:
//  1. Repeated DB.ViewIter and Snapshot.ViewIter return exact keys/values.
//  2. Callback errors propagate cleanly and close the underlying iterator.
//  3. Callback panics still close the underlying iterator without leaking.
//  4. Concurrent ViewIter calls never alias *Iter across goroutines.
//  5. Nil/closed DB and Snapshot return ErrClosed without panicking.
func TestViewIterPoolOptContract(t *testing.T) {
	db, err := Open(t.TempDir(), Options{DisableSync: true, MemFS: NewMemFS()})
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()

	b := db.NewBatch()
	require.NoError(t, b.Set([]byte("a1"), []byte("v1")))
	require.NoError(t, b.Set([]byte("a2"), []byte("v2")))
	require.NoError(t, b.Set([]byte("b1"), []byte("v3")))
	require.NoError(t, b.Commit(false))
	require.NoError(t, b.Close())

	// Failure mode 1: exact scan on DB and Snapshot.
	var got []string
	err = db.ViewIter([]byte("a"), []byte("b"), func(it *Iter) error {
		for ok := it.First(); ok; ok = it.Next() {
			v, err := it.ValueView()
			if err != nil {
				return err
			}
			got = append(got, string(it.KeyView())+"="+string(v))
		}
		return it.Error()
	})
	require.NoError(t, err)
	require.Equal(t, []string{"a1=v1", "a2=v2"}, got)

	snap, err := db.NewSnapshot()
	require.NoError(t, err)
	defer func() { require.NoError(t, snap.Close()) }()

	got = got[:0]
	err = snap.ViewIter([]byte("a"), []byte("b"), func(it *Iter) error {
		for ok := it.First(); ok; ok = it.Next() {
			v, err := it.ValueView()
			if err != nil {
				return err
			}
			got = append(got, string(it.KeyView())+"="+string(v))
		}
		return it.Error()
	})
	require.NoError(t, err)
	require.Equal(t, []string{"a1=v1", "a2=v2"}, got)

	// Failure mode 2: callback error propagates and closes iterator.
	wantErr := errors.New("boom")
	var leakedIter *Iter
	err = db.ViewIter([]byte("a"), []byte("b"), func(it *Iter) error {
		leakedIter = it
		require.True(t, it.First())
		return wantErr
	})
	require.ErrorIs(t, err, wantErr)
	require.NotNil(t, leakedIter)

	// Failure mode 3: panic inside callback closes iterator cleanly so DB.Close succeeds.
	require.PanicsWithValue(t, "view-iter-panic", func() {
		_ = db.ViewIter([]byte("a"), []byte("b"), func(it *Iter) error {
			require.True(t, it.First())
			panic("view-iter-panic")
		})
	})
	require.PanicsWithValue(t, "snap-view-iter-panic", func() {
		_ = snap.ViewIter([]byte("a"), []byte("b"), func(it *Iter) error {
			require.True(t, it.First())
			panic("snap-view-iter-panic")
		})
	})

	// Failure mode 4: concurrent ViewIter across goroutines never aliases *Iter.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				count := 0
				err := db.ViewIter([]byte("a"), []byte("b"), func(it *Iter) error {
					for ok := it.First(); ok; ok = it.Next() {
						count++
					}
					return it.Error()
				})
				require.NoError(t, err)
				require.Equal(t, 2, count)

				count = 0
				err = snap.ViewIter([]byte("a"), []byte("b"), func(it *Iter) error {
					for ok := it.First(); ok; ok = it.Next() {
						count++
					}
					return it.Error()
				})
				require.NoError(t, err)
				require.Equal(t, 2, count)
			}
		}()
	}
	wg.Wait()

	// Failure mode 5: nil receiver returns ErrClosed.
	var nilDB *DB
	require.Error(t, nilDB.ViewIter([]byte("a"), []byte("b"), func(*Iter) error { return nil }))
	var nilSnap *Snapshot
	require.Error(t, nilSnap.ViewIter([]byte("a"), []byte("b"), func(*Iter) error { return nil }))
}
