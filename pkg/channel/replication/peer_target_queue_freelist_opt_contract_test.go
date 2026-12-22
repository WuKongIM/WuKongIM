package replication

import (
	"context"
	"runtime"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// TestPeerTargetQueueFreelistOptContract defines all failure modes for
// replacing global peerTargetQueuePool with an instance-scoped bounded free
// list and aligning drain scratch capacities:
//  1. Repeated acquire/release cycles reuse the exact same *peerTargetQueue
//     across runtime.GC() cycles instead of falling back to sync.Pool eviction.
//  2. Slice capacity up to maxRetainedPeerQueueCap (512) is preserved across
//     releases, while oversized (> 512) slices drop to nil so idle memory stays
//     bounded.
//  3. targetFree is bounded at maxRetainedPeerTargetFree (16) and cleared to
//     nil once drainAccepted() finishes after stopAdmission().
//  4. nextPooledResultCap starts at >= 8 (avoiding 2->4->8 churn) and
//     releaseDrainScratch retains at least max(16, MaxTargetFlight*8) entries.
func TestPeerTargetQueueFreelistOptContract(t *testing.T) {
	if maxRetainedPeerQueueCap != MaxExchangeBatchItems*2 {
		t.Fatalf("maxRetainedPeerQueueCap = %d, want %d", maxRetainedPeerQueueCap, MaxExchangeBatchItems*2)
	}
	if got := nextPooledResultCap(1); got < 8 {
		t.Fatalf("nextPooledResultCap(1) = %d, want >= 8", got)
	}

	executor := &manualPeerExecutor{}
	cbExec := &manualPeerExecutor{}
	link := &recordingPeerLink{}
	batcher, err := newManualPeerBatcher(peerBatcherConfig{
		Link:                 link,
		Executor:             executor,
		CallbackExecutor:     cbExec,
		CallbackWorkers:      4,
		OwnerContext:         context.Background(),
		ExchangeTimeout:      time.Minute,
		MaxTargetFlight:      4,
		MaxBatchItems:        64,
		MaxBatchBytes:        1 << 20,
		MaxQueuedItems:       512,
		MaxQueuedBytes:       4 << 20,
		MaxTargetQueuedItems: 256,
		MaxTargetQueuedBytes: 2 << 20,
	})
	if err != nil {
		t.Fatalf("newManualPeerBatcher: %v", err)
	}

	// 1. Instance-scoped targetFree survives GC and retains 257..512 slice caps.
	batcher.mu.Lock()
	q1 := batcher.borrowTargetLocked()
	q1.owner = batcher
	q1.node = 2
	q1.urgent = make([]queuedPeerItem, 0, 300)
	q1.deferred = make([]queuedPeerItem, 0, 300)
	batcher.targets[2] = q1
	batcher.releaseTargetLocked(2, q1)
	batcher.mu.Unlock()

	runtime.GC()
	runtime.GC()

	batcher.mu.Lock()
	q2 := batcher.borrowTargetLocked()
	if q2 != q1 {
		batcher.mu.Unlock()
		t.Fatalf("borrowTargetLocked after GC returned new queue %p, want reused %p", q2, q1)
	}
	if cap(q2.urgent) != 300 || cap(q2.deferred) != 300 {
		batcher.mu.Unlock()
		t.Fatalf("retained urgent/deferred cap = %d/%d, want 300/300", cap(q2.urgent), cap(q2.deferred))
	}
	// 2. Oversized slices (> maxRetainedPeerQueueCap) must drop on release.
	q2.urgent = make([]queuedPeerItem, 0, maxRetainedPeerQueueCap+32)
	q2.deferred = make([]queuedPeerItem, 0, maxRetainedPeerQueueCap+32)
	batcher.targets[2] = q2
	batcher.releaseTargetLocked(2, q2)
	q3 := batcher.borrowTargetLocked()
	if cap(q3.urgent) > maxRetainedPeerQueueCap || cap(q3.deferred) > maxRetainedPeerQueueCap {
		batcher.mu.Unlock()
		t.Fatalf("oversized slices retained cap=%d/%d > %d", cap(q3.urgent), cap(q3.deferred), maxRetainedPeerQueueCap)
	}
	// 3. targetFree stays bounded at maxRetainedPeerTargetFree.
	batcher.targets[2] = q3
	batcher.releaseTargetLocked(2, q3)
	for i := 0; i < maxRetainedPeerTargetFree+8; i++ {
		node := ch.NodeID(100 + i)
		extra := &peerTargetQueue{owner: batcher, node: node}
		batcher.targets[node] = extra
		batcher.releaseTargetLocked(node, extra)
	}
	if len(batcher.targetFree) != maxRetainedPeerTargetFree {
		got := len(batcher.targetFree)
		batcher.mu.Unlock()
		t.Fatalf("len(targetFree) = %d, want bound %d", got, maxRetainedPeerTargetFree)
	}
	batcher.mu.Unlock()

	// 4. releaseDrainScratch retains max(16, MaxTargetFlight*8) = 32 scratch entries.
	wantScratchBound := max(16, batcher.cfg.MaxTargetFlight*8)
	for i := 0; i < wantScratchBound+4; i++ {
		batcher.releaseDrainScratch(&peerDrainScratch{})
	}
	batcher.scratchMu.Lock()
	gotScratchFree := len(batcher.scratchFree)
	batcher.scratchMu.Unlock()
	if gotScratchFree != wantScratchBound {
		t.Fatalf("len(scratchFree) = %d, want %d", gotScratchFree, wantScratchBound)
	}

	// 5. stopAdmission + drainAccepted clears targetFree so closed batchers retain nothing.
	batcher.stopAdmission()
	if !batcher.drainAccepted() {
		t.Fatal("drainAccepted() = false on idle batcher")
	}
	batcher.mu.Lock()
	afterStopLen := len(batcher.targetFree)
	batcher.mu.Unlock()
	if afterStopLen != 0 {
		t.Fatalf("len(targetFree) after drainAccepted = %d, want 0", afterStopLen)
	}
}
