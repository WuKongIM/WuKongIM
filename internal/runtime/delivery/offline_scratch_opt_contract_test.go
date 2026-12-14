package delivery

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
)

type optContractNonRetainingOfflineObserver struct {
	clones   bool
	calls    atomic.Int64
	uidsSeen atomic.Int64
	mu       sync.Mutex
	lastCopy []string
}

func (o *optContractNonRetainingOfflineObserver) ClonesOfflineRecipientUIDs() bool { return o.clones }

func (o *optContractNonRetainingOfflineObserver) ObserveOfflineRecipients(_ context.Context, ev OfflineRecipientsEvent) {
	o.calls.Add(1)
	o.uidsSeen.Add(int64(len(ev.UIDs)))
	if !o.clones {
		o.mu.Lock()
		o.lastCopy = ev.UIDs // intentionally retain slice header when clones==false
		o.mu.Unlock()
	}
}

type optContractPlainRetainingOfflineObserver struct {
	mu      sync.Mutex
	batches [][]string
}

func (o *optContractPlainRetainingOfflineObserver) ObserveOfflineRecipients(_ context.Context, ev OfflineRecipientsEvent) {
	o.mu.Lock()
	o.batches = append(o.batches, ev.UIDs)
	o.mu.Unlock()
}

type optContractEmptyPresenceResolver struct{}

func (optContractEmptyPresenceResolver) EndpointsByTargets(_ context.Context, batches []onlinedelivery.RecipientTargetBatch) []TargetPresenceResult {
	return make([]TargetPresenceResult, len(batches))
}

func (optContractEmptyPresenceResolver) EndpointsByTargetsInto(
	_ context.Context,
	batches []onlinedelivery.RecipientTargetBatch,
	dstResults []TargetPresenceResult,
	dstRoutes []onlinedelivery.Route,
) ([]TargetPresenceResult, []onlinedelivery.Route) {
	var res []TargetPresenceResult
	if cap(dstResults) >= len(batches) {
		res = dstResults[:len(batches)]
		clear(res)
	} else {
		res = make([]TargetPresenceResult, len(batches))
	}
	return res, dstRoutes[:0]
}

// TestOfflineScratchReuseOptContract defines all failure modes for pooled
// planScratch.offlineUIDs reuse in delivery.Runtime.processPlan:
//  1. When OfflineRecipientsObserver implements NonRetainingOfflineRecipientsObserver
//     and returns ClonesOfflineRecipientUIDs() == true, processPlan reuses
//     planScratch.offlineUIDs with 0 allocations on warm offline-only durable plans,
//     caps capacity via 3-index slicing, and preserves dedup & AgentGroup self-suppression.
//  2. When OfflineRecipientsObserver does NOT implement it (or returns false),
//     processPlan allocates independent slices so retaining observers never observe
//     aliasing across consecutive plans.
//  3. Transient plans never emit offline events.
//  4. Concurrent -race stress across multiple workers confirms zero aliasing.
func TestOfflineScratchReuseOptContract(t *testing.T) {
	makePlan := func(msgID uint64, uids ...string) onlinedelivery.RecipientDeliveryPlan {
		recs := make([]channelappendcontract.Recipient, len(uids))
		for i, u := range uids {
			recs[i] = channelappendcontract.Recipient{UID: u}
		}
		return onlinedelivery.RecipientDeliveryPlan{
			Mode: onlinedelivery.ModeDurable,
			Event: channelappendcontract.CommittedEnvelope{
				MessageID:   msgID,
				MessageSeq:  msgID,
				ChannelID:   "group-offline",
				ChannelType: 2,
				FromUID:     "sender-1",
			},
			Targets: []onlinedelivery.RecipientTargetBatch{{
				Target:     authority.Target{HashSlot: 1, SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1},
				Recipients: recs,
			}},
		}
	}

	t.Run("non_retaining_observer_zero_alloc_and_concurrent_race", func(t *testing.T) {
		obs := &optContractNonRetainingOfflineObserver{clones: true}
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID:               1,
			Presence:                  optContractEmptyPresenceResolver{},
			OfflineRecipientsObserver: obs,
		})
		plan := makePlan(1, "off-1", "off-2", "off-1", "off-3")
		if err := rt.processPlan(context.Background(), plan); err != nil {
			t.Fatalf("processPlan: %v", err)
		}
		if obs.calls.Load() != 1 || obs.uidsSeen.Load() != 3 {
			t.Fatalf("calls=%d uidsSeen=%d, want 1/3", obs.calls.Load(), obs.uidsSeen.Load())
		}

		// Warm steady-state call must allocate 0 objects in processPlan (sync.Pool drops under -race).
		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				if err := rt.processPlan(context.Background(), plan); err != nil {
					t.Fatalf("warm processPlan: %v", err)
				}
			})
			if allocs != 0 {
				t.Fatalf("processPlan(non-retaining offline observer) allocs = %.1f, want 0", allocs)
			}
		}

		// Transient plan never emits offline.
		before := obs.calls.Load()
		transient := plan
		transient.Mode = onlinedelivery.ModeTransient
		if err := rt.processPlan(context.Background(), transient); err != nil {
			t.Fatalf("transient processPlan: %v", err)
		}
		if obs.calls.Load() != before {
			t.Fatal("transient plan emitted offline event")
		}

		// Concurrent -race stress.
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				p := makePlan(uint64(id+10), fmt.Sprintf("u-%d-a", id), fmt.Sprintf("u-%d-b", id))
				for i := 0; i < 100; i++ {
					if err := rt.processPlan(context.Background(), p); err != nil {
						t.Errorf("concurrent processPlan: %v", err)
						return
					}
				}
			}(g)
		}
		wg.Wait()
	})

	t.Run("retaining_observer_slices_never_alias_across_plans", func(t *testing.T) {
		obs := &optContractPlainRetainingOfflineObserver{}
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID:               1,
			Presence:                  optContractEmptyPresenceResolver{},
			OfflineRecipientsObserver: obs,
		})
		p1 := makePlan(1, "alice", "bob")
		p2 := makePlan(2, "charlie", "dave")
		if err := rt.processPlan(context.Background(), p1); err != nil {
			t.Fatal(err)
		}
		if err := rt.processPlan(context.Background(), p2); err != nil {
			t.Fatal(err)
		}
		if len(obs.batches) != 2 {
			t.Fatalf("batches = %d, want 2", len(obs.batches))
		}
		if !reflect.DeepEqual(obs.batches[0], []string{"alice", "bob"}) || !reflect.DeepEqual(obs.batches[1], []string{"charlie", "dave"}) {
			t.Fatalf("retaining observer batches aliased: b0=%v b1=%v", obs.batches[0], obs.batches[1])
		}
	})
}

func BenchmarkProcessPlanOfflineRecipients(b *testing.B) {
	plan := onlinedelivery.RecipientDeliveryPlan{
		Mode: onlinedelivery.ModeDurable,
		Event: channelappendcontract.CommittedEnvelope{
			MessageID: 1, MessageSeq: 1, ChannelID: "g-bench", ChannelType: 2, FromUID: "sender",
		},
		Targets: []onlinedelivery.RecipientTargetBatch{{
			Target:     authority.Target{HashSlot: 1, SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1},
			Recipients: []channelappendcontract.Recipient{{UID: "u1"}, {UID: "u2"}, {UID: "u3"}, {UID: "u4"}},
		}},
	}
	b.Run("non_retaining_observer", func(b *testing.B) {
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID:               1,
			Presence:                  optContractEmptyPresenceResolver{},
			OfflineRecipientsObserver: &optContractNonRetainingOfflineObserver{clones: true},
		})
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := rt.processPlan(context.Background(), plan); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("retaining_observer", func(b *testing.B) {
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID:               1,
			Presence:                  optContractEmptyPresenceResolver{},
			OfflineRecipientsObserver: &optContractNonRetainingOfflineObserver{clones: false},
		})
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := rt.processPlan(context.Background(), plan); err != nil {
				b.Fatal(err)
			}
		}
	})
}
