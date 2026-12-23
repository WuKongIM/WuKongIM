package node

import (
	"context"
	"runtime"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
)

// TestDeliveryPeerBatchFreelistOptContract defines all failure modes for the
// bounded GC-surviving freelist on deliveryPeerCoalescer before implementation:
//  1. Survives runtime.GC(): releasing a batch via releaseRef(), forcing GC,
//     and acquiring again MUST return the exact same *deliveryPushCoalesceBatch
//     pointer with 0 heap allocations.
//  2. Bounded capacity: releasing more than maxDeliveryPeerFreeBatches batches
//     MUST cap len(peer.freeBatches) at maxDeliveryPeerFreeBatches (8).
//  3. Close drains freelist: Close() MUST empty peer.freeBatches so closed peers
//     retain zero batch references, and late releaseRef() after Close() MUST NOT
//     re-insert into peer.freeBatches.
//  4. Clean reset: recycled batches have zeroed members, ctx, outcomes, itemErrs,
//     drained sealEarlyCh, and capped itemsBuf.
func TestDeliveryPeerBatchFreelistOptContract(t *testing.T) {
	t.Run("survives_gc_with_same_pointer_and_zero_allocs", func(t *testing.T) {
		peer := &deliveryPeerCoalescer{ownerNodeID: 2}

		peer.mu.Lock()
		b1 := peer.acquireBatch(2)
		b1.refs.Store(1)
		cmd := onlinedelivery.OwnerPush{
			OwnerNodeID: 2,
			Event: channelappend.CommittedEnvelope{
				ChannelID:   "grp-1",
				ChannelType: 2,
				MessageID:   100,
				MessageSeq:  1,
				FromUID:     "u1",
				Payload:     []byte("hi"),
			},
			Routes: []onlinedelivery.Route{{UID: "u2", SessionID: 1, OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 1}},
		}
		magic, size, err := onlineDeliveryPushRequestMagicAndSize(cmd)
		if err != nil {
			peer.mu.Unlock()
			t.Fatalf("size: %v", err)
		}
		b1.appendMember(context.Background(), cmd, magic, size)
		b1.sealEarlyCh <- struct{}{}
		b1.outcomes = append(b1.outcomes, deliveryBatchCountOutcome{status: deliveryBatchStatusOK, accepted: 1})
		b1.itemErrs = append(b1.itemErrs, context.Canceled)
		peer.mu.Unlock()

		b1.releaseRef()

		// Force two full GC cycles to clear sync.Pool; GC-surviving freelist must retain b1.
		runtime.GC()
		runtime.GC()

		peer.mu.Lock()
		b2 := peer.acquireBatch(2)
		peer.mu.Unlock()
		if b2 != b1 {
			t.Fatalf("expected GC-surviving freelist to return same batch pointer (%p), got %p", b1, b2)
		}
		if len(b2.members) != 0 || len(b2.outcomes) != 0 || len(b2.itemErrs) != 0 || len(b2.itemsBuf) != 0 {
			t.Fatalf("recycled batch not cleanly reset: members=%d outcomes=%d itemErrs=%d itemsBuf=%d",
				len(b2.members), len(b2.outcomes), len(b2.itemErrs), len(b2.itemsBuf))
		}
		select {
		case <-b2.sealEarlyCh:
			t.Fatal("recycled batch sealEarlyCh was not drained")
		default:
		}
		b2.refs.Store(1)
		b2.releaseRef()

		allocs := testing.AllocsPerRun(50, func() {
			peer.mu.Lock()
			b := peer.acquireBatch(2)
			b.refs.Store(1)
			peer.mu.Unlock()
			b.releaseRef()
		})
		if allocs != 0 {
			t.Fatalf("warm acquireBatch+releaseRef allocs/op = %.2f, want 0", allocs)
		}
	})

	t.Run("bounded_capacity_and_close_drains_freelist", func(t *testing.T) {
		client := NewDeliveryPushBatchClient(&fakeDeliveryRPCNode{}, DeliveryPushBatchOptions{})
		peer, closed := client.peerCoalescer(2)
		if closed || peer == nil {
			t.Fatalf("peerCoalescer = (%v, %v)", peer, closed)
		}

		// Acquire 16 distinct batches simultaneously, then release all 16.
		batches := make([]*deliveryPushCoalesceBatch, 16)
		for i := range batches {
			peer.mu.Lock()
			b := peer.acquireBatch(2)
			b.refs.Store(1)
			peer.mu.Unlock()
			batches[i] = b
		}
		for _, b := range batches {
			b.releaseRef()
		}

		peer.mu.Lock()
		gotFree := len(peer.freeBatches)
		peer.mu.Unlock()
		if gotFree != maxDeliveryPeerFreeBatches {
			t.Fatalf("len(peer.freeBatches) = %d, want %d", gotFree, maxDeliveryPeerFreeBatches)
		}

		// Hold one batch past Close() to verify late releaseRef never re-inserts.
		peer.mu.Lock()
		late := peer.acquireBatch(2)
		late.refs.Store(1)
		peer.mu.Unlock()

		client.Close()

		peer.mu.Lock()
		afterClose := len(peer.freeBatches)
		peer.mu.Unlock()
		if afterClose != 0 {
			t.Fatalf("len(peer.freeBatches) after Close = %d, want 0", afterClose)
		}

		late.releaseRef()

		peer.mu.Lock()
		afterLate := len(peer.freeBatches)
		peer.mu.Unlock()
		if afterLate != 0 {
			t.Fatalf("len(peer.freeBatches) after late releaseRef = %d, want 0", afterLate)
		}
	})
}
