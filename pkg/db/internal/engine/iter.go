package engine

import (
	"sync"

	"github.com/cockroachdb/pebble/v2"
)

var viewIterPool = sync.Pool{
	New: func() any {
		return &Iter{}
	},
}

// runViewIter binds a pooled *Iter wrapper to iter for the duration of fn and
// guarantees closing and zeroing the wrapper before returning it to the pool.
func runViewIter(iter *pebble.Iterator, fn func(*Iter) error) error {
	wrapped := viewIterPool.Get().(*Iter)
	wrapped.iter = iter
	closed := false
	defer func() {
		if !closed {
			_ = wrapped.Close()
			viewIterPool.Put(wrapped)
		}
	}()
	fnErr := fn(wrapped)
	closeErr := wrapped.Close()
	closed = true
	viewIterPool.Put(wrapped)
	if fnErr != nil {
		return fnErr
	}
	return closeErr
}

// Iter wraps a Pebble iterator and returns copied keys and values.
type Iter struct {
	iter *pebble.Iterator
}

// SetBounds updates the iterator bounds in place without allocating a new
// Pebble iterator. Callers must reposition the iterator before reading.
func (it *Iter) SetBounds(lower, upper []byte) {
	if it == nil || it.iter == nil {
		return
	}
	it.iter.SetBounds(lower, upper)
}

// First positions the iterator at the first key in bounds.
func (it *Iter) First() bool {
	return it != nil && it.iter != nil && it.iter.First()
}

// SeekGE positions the iterator at the first key greater than or equal to key.
func (it *Iter) SeekGE(key []byte) bool {
	return it != nil && it.iter != nil && it.iter.SeekGE(key)
}

// Last positions the iterator at the last key in bounds.
func (it *Iter) Last() bool {
	return it != nil && it.iter != nil && it.iter.Last()
}

// SeekLT positions the iterator at the last key strictly less than key.
func (it *Iter) SeekLT(key []byte) bool {
	return it != nil && it.iter != nil && it.iter.SeekLT(key)
}

// Next advances the iterator.
func (it *Iter) Next() bool {
	return it != nil && it.iter != nil && it.iter.Next()
}

// Prev moves the iterator to the previous key.
func (it *Iter) Prev() bool {
	return it != nil && it.iter != nil && it.iter.Prev()
}

// Key returns a copy of the current key.
func (it *Iter) Key() []byte {
	if it == nil || it.iter == nil {
		return nil
	}
	return append([]byte(nil), it.iter.Key()...)
}

// KeyView returns a borrowed view of the current key valid until the next
// iterator positioning call or Close. Callers must not mutate or retain it.
func (it *Iter) KeyView() []byte {
	if it == nil || it.iter == nil {
		return nil
	}
	return it.iter.Key()
}

// Value returns a copy of the current value.
func (it *Iter) Value() ([]byte, error) {
	if it == nil || it.iter == nil {
		return nil, nil
	}
	value, err := it.iter.ValueAndErr()
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), value...), nil
}

// ValueView returns a borrowed view of the current value valid until the next
// iterator positioning call or Close. Callers must not mutate or retain it.
func (it *Iter) ValueView() ([]byte, error) {
	if it == nil || it.iter == nil {
		return nil, nil
	}
	return it.iter.ValueAndErr()
}

// Error returns any accumulated iterator error.
func (it *Iter) Error() error {
	if it == nil || it.iter == nil {
		return nil
	}
	return it.iter.Error()
}

// Close releases iterator resources.
func (it *Iter) Close() error {
	if it == nil || it.iter == nil {
		return nil
	}
	iter := it.iter
	it.iter = nil
	return iter.Close()
}
