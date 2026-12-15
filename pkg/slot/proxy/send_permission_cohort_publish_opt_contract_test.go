package proxy

import (
	"context"
	"testing"
)

// TestSendPermCohortRunScratchPublishFnOptContract defines failure modes for
// binding the cohort progress publisher on sendPermCohortRunScratch before
// implementation:
//  1. A pooled sendPermCohortRunScratch delivers facts to all deduplicated
//     members, marks members published once pending reaches 0, and skips
//     returned or canceled members identically to the inline closure.
//  2. Calling sc.publishFn across repeated borrow/release cycles allocates 0
//     objects (eliminating the per-cohort closure + escaped slice headers) and
//     clears sc.store on release so no *Store pointer leaks in sync.Pool.
func TestSendPermCohortRunScratchPublishFnOptContract(t *testing.T) {
	store := &Store{}

	// 1. Multi-member deduplication + returned/canceled skip semantics.
	sc := borrowSendPermCohortRunScratch(4, 3)
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	m1 := &sendPermissionCohortMember{
		ctx:     context.Background(),
		done:    make(chan struct{}, 1),
		results: make([]PermissionMetadataReadResult, 2),
		pending: 2,
	}
	m2 := &sendPermissionCohortMember{
		ctx:     context.Background(),
		done:    make(chan struct{}, 1),
		results: make([]PermissionMetadataReadResult, 1),
		pending: 1,
	}
	mCanceled := &sendPermissionCohortMember{
		ctx:     canceledCtx,
		done:    make(chan struct{}, 1),
		results: make([]PermissionMetadataReadResult, 1),
		pending: 1,
	}

	// Fact 0 fans out to m1[0], m2[0], and mCanceled[0].
	// Fact 1 fans out to m1[1].
	sc.destHeads = append(sc.destHeads, 2, 3)
	sc.destNodes = append(sc.destNodes,
		cohortDestNode{dest: cohortDest{member: m1, index: 0}, next: -1},
		cohortDestNode{dest: cohortDest{member: m2, index: 0}, next: 0},
		cohortDestNode{dest: cohortDest{member: mCanceled, index: 0}, next: 1},
		cohortDestNode{dest: cohortDest{member: m1, index: 1}, next: -1},
	)
	sc.store = store
	if sc.publishFn == nil {
		t.Fatal("expected pre-bound sc.publishFn on sendPermCohortRunScratch")
	}

	fact0 := PermissionMetadataReadResult{Found: true, Value: true}
	fact1 := PermissionMetadataReadResult{Found: true, Value: false}
	sc.publishFn(0, fact0)
	if m1.published || m1.pending != 1 {
		t.Fatalf("m1 after fact0: published=%v pending=%d, want false/1", m1.published, m1.pending)
	}
	if !m2.published || m2.pending != 0 || !m2.results[0].Found || !m2.results[0].Value {
		t.Fatalf("m2 after fact0: published=%v pending=%d res=%+v", m2.published, m2.pending, m2.results[0])
	}
	if mCanceled.published || mCanceled.results[0].Found {
		t.Fatalf("canceled member should not receive published fact: %+v", mCanceled)
	}

	sc.publishFn(1, fact1)
	if !m1.published || m1.pending != 0 || !m1.results[1].Found || m1.results[1].Value {
		t.Fatalf("m1 after fact1: published=%v pending=%d res=%+v", m1.published, m1.pending, m1.results[1])
	}

	releaseSendPermCohortRunScratch(sc)
	if sc.store != nil {
		t.Fatal("releaseSendPermCohortRunScratch must clear sc.store")
	}

	// 2. Repeated publishFn calls on a borrowed scratch must allocate 0 objects
	// (no per-cohort closure or escaped destNodes/destHeads slice headers).
	mBench := &sendPermissionCohortMember{
		ctx:     context.Background(),
		done:    make(chan struct{}, 1),
		results: make([]PermissionMetadataReadResult, 1),
	}
	s := borrowSendPermCohortRunScratch(1, 1)
	defer releaseSendPermCohortRunScratch(s)
	s.store = store
	s.destHeads = append(s.destHeads, 0)
	s.destNodes = append(s.destNodes, cohortDestNode{dest: cohortDest{member: mBench, index: 0}, next: -1})
	allocs := testing.AllocsPerRun(100, func() {
		mBench.published = false
		mBench.pending = 1
		select {
		case <-mBench.done:
		default:
		}
		s.publishFn(0, fact0)
	})
	if allocs != 0 {
		t.Fatalf("sendPermCohortRunScratch publishFn allocs = %.1f, want 0", allocs)
	}
}
