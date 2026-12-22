package replication

import (
	"context"
	"fmt"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// TestPeerBatcherPublishKeysReuseOptContract defines all failure modes for
// reusing b.publishKeys on >16-item batches in peerBatcher.publishCallbacks:
//  1. >16-item batches (e.g., 32 items) delete every inflight channel key and
//     retain zero non-zero ChannelKey entries inside b.publishKeys after return.
//  2. Warm >16-item publishCallbacks reuses b.publishKeys backing array rather
//     than allocating a fresh []ch.ChannelKey slice per batch.
//  3. Oversized >1024-item batches drop b.publishKeys so idle memory stays bounded.
func TestPeerBatcherPublishKeysReuseOptContract(t *testing.T) {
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
	const targetNode ch.NodeID = 2
	batcher.mu.Lock()
	batcher.targets[targetNode] = &peerTargetQueue{
		inflight:  make(map[ch.ChannelKey]struct{}),
		callbacks: make(map[ch.ChannelKey]*peerCallbackQueue),
	}
	batcher.mu.Unlock()

	makeBatch := func(n int) ([]queuedPeerItem, []peerExchangeResult, []error) {
		items := make([]queuedPeerItem, n)
		results := make([]peerExchangeResult, n)
		errs := make([]error, n)
		for i := range n {
			key := ch.ChannelKey(fmt.Sprintf("2:grp-%04d", i))
			items[i] = queuedPeerItem{
				kind: ExchangeReplicate,
				replicate: ReplicateRequest{
					ChannelKey: key,
				},
				completeReplicate: func(ReplicateResult, error) {},
			}
		}
		return items, results, errs
	}

	runOne := func(n int) {
		items, results, errs := makeBatch(n)
		batcher.mu.Lock()
		target := batcher.targets[targetNode]
		for i := range items {
			key := items[i].channelKey()
			target.inflight[key] = struct{}{}
			batcher.ownedItems++
			batcher.ownedByChannel[key]++
		}
		batcher.mu.Unlock()

		batcher.publishCallbacks(targetNode, items, results, errs)

		batcher.mu.Lock()
		inflightLeft := len(target.inflight)
		batcher.mu.Unlock()
		if inflightLeft != 0 {
			t.Fatalf("inflight remaining = %d, want 0", inflightLeft)
		}
		// Drain submitted callbacks cleanly so pools reset.
		for range n {
			cbExec.RunNext()
		}
	}

	// Warm 32-item batch and capture retained b.publishKeys backing pointer.
	runOne(32)
	batcher.mu.Lock()
	if cap(batcher.publishKeys) < 32 {
		batcher.mu.Unlock()
		t.Fatalf("cap(batcher.publishKeys) = %d, want >= 32 after warm batch", cap(batcher.publishKeys))
	}
	backingPtr := &batcher.publishKeys[:cap(batcher.publishKeys)][0]
	for i, k := range batcher.publishKeys[:cap(batcher.publishKeys)] {
		if k != "" {
			batcher.mu.Unlock()
			t.Fatalf("publishKeys[%d] = %q not cleared after publishCallbacks", i, k)
		}
	}
	batcher.mu.Unlock()

	// Second 32-item batch must reuse the exact same backing array.
	runOne(32)
	batcher.mu.Lock()
	if cap(batcher.publishKeys) < 32 || &batcher.publishKeys[:cap(batcher.publishKeys)][0] != backingPtr {
		batcher.mu.Unlock()
		t.Fatal("publishCallbacks did not reuse b.publishKeys backing array")
	}
	batcher.mu.Unlock()

	// Oversized >1024-item batch must drop b.publishKeys after publish.
	runOne(1050)
	batcher.mu.Lock()
	oversizedCap := cap(batcher.publishKeys)
	batcher.mu.Unlock()
	if oversizedCap > 1024 {
		t.Fatalf("oversized publishKeys cap = %d retained, want <= 1024 (nil)", oversizedCap)
	}
}
