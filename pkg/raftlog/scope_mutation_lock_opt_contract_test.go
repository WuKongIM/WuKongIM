package raftlog

import (
	"sync"
	"sync/atomic"
	"testing"
)

// TestLockScopeMutationPreboundFailureModes verifies:
//  1. Concurrent callers on the same Scope are strictly mutually excluded.
//  2. Independent Scopes do not serialize against one another.
//  3. Steady-state lockScopeMutation + unlock allocates 0 objects.
func TestLockScopeMutationPreboundFailureModes(t *testing.T) {
	db := &DB{}
	scopeA := Scope{Kind: ScopeSlot, ID: 1}
	scopeB := Scope{Kind: ScopeSlot, ID: 2}

	t.Run("same_scope_mutual_exclusion_and_cross_scope_parallelism", func(t *testing.T) {
		var inCritical atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 200 {
					unlock := db.lockScopeMutation(scopeA)
					if inCritical.Add(1) != 1 {
						t.Errorf("concurrent entry into same scope lock")
					}
					inCritical.Add(-1)
					unlock()
				}
			}()
		}
		// Hold scopeB while scopeA goroutines make full progress.
		unlockB := db.lockScopeMutation(scopeB)
		wg.Wait()
		unlockB()
	})

	t.Run("steady_state_zero_allocs", func(t *testing.T) {
		// Prime scope entry once.
		db.lockScopeMutation(scopeA)()
		allocs := testing.AllocsPerRun(100, func() {
			unlock := db.lockScopeMutation(scopeA)
			unlock()
		})
		if allocs != 0 {
			t.Fatalf("lockScopeMutation steady-state allocs = %v, want 0", allocs)
		}
	})
}
