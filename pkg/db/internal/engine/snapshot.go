package engine

import (
	"errors"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/cockroachdb/pebble/v2"
)

// Snapshot is a stable read-only engine view that does not block later writes.
type Snapshot struct {
	snapshot *pebble.Snapshot
}

// NewSnapshot pins the current engine view until the returned snapshot is closed.
func (e *DB) NewSnapshot() (*Snapshot, error) {
	if e == nil || e.pdb == nil {
		return nil, dberrors.ErrClosed
	}
	return &Snapshot{snapshot: e.pdb.NewSnapshot()}, nil
}

// NewIter creates an iterator over span in the pinned view.
func (s *Snapshot) NewIter(span Span, opts IterOptions) (*Iter, error) {
	if s == nil || s.snapshot == nil {
		return nil, dberrors.ErrClosed
	}
	var iterOpts pebble.IterOptions
	var iterOptsPtr *pebble.IterOptions
	if len(span.Start) > 0 || len(span.End) > 0 {
		iterOpts = pebbleIterOptions(span, opts)
		iterOptsPtr = &iterOpts
	}
	iter, err := s.snapshot.NewIter(iterOptsPtr)
	if err != nil {
		return nil, err
	}
	return &Iter{iter: iter}, nil
}

// NewBorrowedIter creates an iterator over caller-pinned bounds [start, end)
// without cloning bound slices. Callers must keep start/end immutable until
// SetBounds replaces them or the iterator is closed.
func (s *Snapshot) NewBorrowedIter(start, end []byte) (*Iter, error) {
	if s == nil || s.snapshot == nil {
		return nil, dberrors.ErrClosed
	}
	opts := pebble.IterOptions{LowerBound: start, UpperBound: end}
	iter, err := s.snapshot.NewIter(&opts)
	if err != nil {
		return nil, err
	}
	return &Iter{iter: iter}, nil
}

// AcquireViewIter opens an iterator over caller-pinned bounds [start, end) in
// the pinned snapshot using a pooled *Iter wrapper without a closure callback.
// Callers must keep start/end immutable until ReleaseViewIter(iter) returns.
func (s *Snapshot) AcquireViewIter(start, end []byte) (*Iter, error) {
	if s == nil || s.snapshot == nil {
		return nil, dberrors.ErrClosed
	}
	opts := pebble.IterOptions{LowerBound: start, UpperBound: end}
	iter, err := s.snapshot.NewIter(&opts)
	if err != nil {
		return nil, err
	}
	return acquireViewIter(iter), nil
}

// ViewIter opens an iterator over caller-pinned bounds [start, end) in the
// pinned snapshot without cloning bound slices, closing it before return.
func (s *Snapshot) ViewIter(start, end []byte, fn func(*Iter) error) error {
	if s == nil || s.snapshot == nil {
		return dberrors.ErrClosed
	}
	opts := pebble.IterOptions{LowerBound: start, UpperBound: end}
	iter, err := s.snapshot.NewIter(&opts)
	if err != nil {
		return err
	}
	return runViewIter(iter, fn)
}

// Get returns a copied value from the pinned view.
func (s *Snapshot) Get(key []byte) ([]byte, bool, error) {
	if s == nil || s.snapshot == nil {
		return nil, false, dberrors.ErrClosed
	}
	value, closer, err := s.snapshot.Get(key)
	if err != nil {
		if errors.Is(err, pebble.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer closer.Close()
	return append([]byte(nil), value...), true, nil
}

// GetInto reads key from the pinned view into dst[:0], growing dst only when
// its capacity is smaller than the stored value, and releases Pebble's closer.
func (s *Snapshot) GetInto(key, dst []byte) ([]byte, bool, error) {
	if s == nil || s.snapshot == nil {
		return dst[:0], false, dberrors.ErrClosed
	}
	value, closer, err := s.snapshot.Get(key)
	if err != nil {
		if errors.Is(err, pebble.ErrNotFound) {
			return dst[:0], false, nil
		}
		return dst[:0], false, err
	}
	out := append(dst[:0], value...)
	if err := closer.Close(); err != nil {
		return dst[:0], false, err
	}
	return out, true, nil
}

// View passes Pebble's borrowed value slice from the pinned snapshot to fn
// while its closer is pinned. Callers must copy any bytes retained after fn returns.
func (s *Snapshot) View(key []byte, fn func(value []byte) error) (bool, error) {
	if s == nil || s.snapshot == nil {
		return false, dberrors.ErrClosed
	}
	value, closer, err := s.snapshot.Get(key)
	if err != nil {
		if errors.Is(err, pebble.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	fnErr := fn(value)
	closeErr := closer.Close()
	if fnErr != nil {
		return true, fnErr
	}
	return true, closeErr
}

// ViewKeyValue passes key and Pebble's borrowed value slice from the pinned
// snapshot to fn while its closer is pinned.
func (s *Snapshot) ViewKeyValue(key []byte, fn func(key, value []byte) error) (bool, error) {
	if s == nil || s.snapshot == nil {
		return false, dberrors.ErrClosed
	}
	value, closer, err := s.snapshot.Get(key)
	if err != nil {
		if errors.Is(err, pebble.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	fnErr := fn(key, value)
	closeErr := closer.Close()
	if fnErr != nil {
		return true, fnErr
	}
	return true, closeErr
}

// Close releases the pinned engine view.
func (s *Snapshot) Close() error {
	if s == nil || s.snapshot == nil {
		return nil
	}
	snapshot := s.snapshot
	s.snapshot = nil
	return snapshot.Close()
}
