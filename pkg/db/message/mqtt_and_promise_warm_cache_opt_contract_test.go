package message

import (
	"context"
	"errors"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

// TestMQTTAndPromiseWarmCacheOptContract defines all failure modes for
// warm-retained authorityPromise caching and generation-fenced MQTT absence
// witnesses before implementation:
//  1. authorityPromiseCache (both absent and present) survives warm-cache
//     reclaim and reacquisition for the same (key, id), while a different key
//     reusing the pooled channelEntry or a different ChannelID starts clean.
//  2. Non-MQTT channels record generation-fenced absence witnesses for
//     messageSystemIDMQTTActivation and messageSystemIDMQTTSource and retain
//     them across warm-cache reclaim/reacquisition, eliminating repeated
//     Pebble lookups (verified via 0 allocs/op on warm hits).
//  3. Canceled contexts on loadMQTTSourceState still return context.Canceled
//     even when the absence witness is hot.
//  4. Installing an MQTT source via ApplyMQTTSourceState or staging a format-4
//     activation / HW-triggered source promotion via stageMQTTActivation
//     invalidates absence witnesses across both active and warm entries.
//  5. Present MQTT activation/source rows are NEVER cached as absent or
//     present: physical tampering/deletion still fails closed immediately.
//  6. beginRetentionMutation() fences active mutations (disabling hits and
//     late fills while in flight) and invalidates all cached state on exit.
func TestMQTTAndPromiseWarmCacheOptContract(t *testing.T) {
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()
	db := eng.db
	reg := db.registry
	ctx := context.Background()

	keyA := ChannelKey("2:warm-cache-ch-a")
	idA := ChannelID{ID: "warm-cache-ch-a", Type: 2}
	keyB := ChannelKey("2:warm-cache-ch-b")
	idB := ChannelID{ID: "warm-cache-ch-b", Type: 2}

	// 1. Load absent authorityPromise + absent MQTT activation/source on keyA,
	// release to warm cache, reacquire keyA and verify warm retention.
	e1, err := reg.acquireEntry(db, keyA, idA)
	if err != nil {
		t.Fatalf("acquireEntry(A): %v", err)
	}
	e1.appendMu.Lock()
	_, present, err := e1.loadAuthorityPromiseLocked()
	e1.appendMu.Unlock()
	if err != nil || present {
		t.Fatalf("loadAuthorityPromiseLocked(A absent) = (%v, %v), want (false, nil)", present, err)
	}
	if _, ok, err := e1.loadMQTTActivationCached(); err != nil || ok {
		t.Fatalf("loadMQTTActivationCached(A absent) = (%v, %v), want (false, nil)", ok, err)
	}
	if _, ok, err := e1.loadMQTTSourceState(ctx); err != nil || ok {
		t.Fatalf("loadMQTTSourceState(A absent) = (%v, %v), want (false, nil)", ok, err)
	}
	reg.releaseLease(e1)

	// Reacquire a DIFFERENT key first to prove pooled channelEntry scrubs all
	// fields and never leaks keyA's warm caches.
	eOther, err := reg.acquireEntry(db, keyB, idB)
	if err != nil {
		t.Fatalf("acquireEntry(B): %v", err)
	}
	if eOther.authorityPromise.loaded {
		t.Fatalf("different key B inherited authorityPromise: %+v", eOther.authorityPromise)
	}
	if eOther.mqttActivationAbsentGen.Load() != 0 || eOther.mqttSourceAbsentGen.Load() != 0 {
		t.Fatalf("different key B inherited MQTT absence witnesses: act=%d src=%d",
			eOther.mqttActivationAbsentGen.Load(), eOther.mqttSourceAbsentGen.Load())
	}
	reg.releaseLease(eOther)

	// Reacquire keyA: warm cache must restore authorityPromise AND both MQTT
	// absence witnesses!
	eA2, err := reg.acquireEntry(db, keyA, idA)
	if err != nil {
		t.Fatalf("re-acquireEntry(A): %v", err)
	}
	if !eA2.authorityPromise.loaded || eA2.authorityPromise.present {
		t.Fatalf("reacquired A authorityPromise = %+v, want loaded=true present=false", eA2.authorityPromise)
	}
	gen, stable := db.retentionReadGeneration()
	if !stable {
		t.Fatal("expected stable retentionReadGeneration")
	}
	if got := eA2.mqttActivationAbsentGen.Load(); got != gen+1 {
		t.Fatalf("reacquired A mqttActivationAbsentGen = %d, want %d", got, gen+1)
	}
	if got := eA2.mqttSourceAbsentGen.Load(); got != gen+1 {
		t.Fatalf("reacquired A mqttSourceAbsentGen = %d, want %d", got, gen+1)
	}

	// 2. Warm hits must allocate 0 bytes/objects (no engine.View / Pebble Get).
	actAllocs := testing.AllocsPerRun(20, func() {
		_, ok, err := eA2.loadMQTTActivationCached()
		if err != nil || ok {
			t.Fatalf("warm loadMQTTActivationCached = (%v, %v)", ok, err)
		}
	})
	if actAllocs != 0 {
		t.Fatalf("warm loadMQTTActivationCached allocs = %.1f, want 0", actAllocs)
	}
	srcAllocs := testing.AllocsPerRun(20, func() {
		_, ok, err := eA2.loadMQTTSourceState(ctx)
		if err != nil || ok {
			t.Fatalf("warm loadMQTTSourceState = (%v, %v)", ok, err)
		}
	})
	if srcAllocs != 0 {
		t.Fatalf("warm loadMQTTSourceState allocs = %.1f, want 0", srcAllocs)
	}
	eA2.appendMu.Lock()
	promAllocs := testing.AllocsPerRun(20, func() {
		_, ok, err := eA2.loadAuthorityPromiseLocked()
		if err != nil || ok {
			t.Fatalf("warm loadAuthorityPromiseLocked = (%v, %v)", ok, err)
		}
	})
	eA2.appendMu.Unlock()
	if promAllocs != 0 {
		t.Fatalf("warm loadAuthorityPromiseLocked allocs = %.1f, want 0", promAllocs)
	}

	// 3. Canceled context on loadMQTTSourceState still fails closed immediately.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := eA2.loadMQTTSourceState(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled loadMQTTSourceState err = %v, want context.Canceled", err)
	}

	// 6. beginRetentionMutation disables hits and prevents late fills while in flight,
	// and invalidates cached generations on exit.
	finishMut := db.beginRetentionMutation()
	if _, ok, err := eA2.loadMQTTActivationCached(); err != nil || ok {
		t.Fatalf("loadMQTTActivationCached during mutation = (%v, %v)", ok, err)
	}
	finishMut()
	newGen, stable := db.retentionReadGeneration()
	if !stable || newGen <= gen {
		t.Fatalf("expected retentionReadGeneration to advance past %d, got %d (stable=%v)", gen, newGen, stable)
	}
	if eA2.mqttActivationAbsentGen.Load() == newGen+1 {
		t.Fatal("stale mqttActivationAbsentGen must not match post-mutation generation")
	}
	reg.releaseLease(eA2)

	// Verify present authorityPromise survives warm reclaim/reacquisition.
	stA, err := eng.ForChannel(channel.ChannelKey(keyA), channel.ChannelID{ID: idA.ID, Type: idA.Type})
	if err != nil {
		t.Fatalf("ForChannel(A): %v", err)
	}
	wantPromise := AuthorityPromise{ChannelEpoch: 2, LeaderTerm: 3, FenceVersion: 4}
	if err := stA.PromiseAuthority(ctx, wantPromise); err != nil {
		t.Fatalf("PromiseAuthority(A): %v", err)
	}
	if err := stA.Close(); err != nil {
		t.Fatalf("stA.Close: %v", err)
	}
	eA3, err := reg.acquireEntry(db, keyA, idA)
	if err != nil {
		t.Fatalf("acquireEntry(A after promise): %v", err)
	}
	if !eA3.authorityPromise.loaded || !eA3.authorityPromise.present || eA3.authorityPromise.promise != wantPromise {
		t.Fatalf("warm present authorityPromise = %+v, want present %+v", eA3.authorityPromise, wantPromise)
	}
	reg.releaseLease(eA3)

	// 4. Installing an MQTT source via ApplyMQTTSourceState invalidates cached absence.
	keyC := ChannelKey("2:warm-cache-ch-c")
	idC := ChannelID{ID: "warm-cache-ch-c", Type: 2}
	stC, err := eng.ForChannel(channel.ChannelKey(keyC), channel.ChannelID{ID: idC.ID, Type: idC.Type})
	if err != nil {
		t.Fatalf("ForChannel(C): %v", err)
	}
	// Prime absence witness on C.
	if _, present, err := stC.log.loadMQTTSourceState(ctx); err != nil || present {
		t.Fatalf("initial loadMQTTSourceState(C) = (%v, %v), want (false, nil)", present, err)
	}
	srcState := MQTTSourceState{Generation: "ext-warm-1", Revision: 1, StartAfter: 0, CopiedThrough: 0}
	if err := stC.log.ApplyMQTTSourceState(ctx, 0, srcState); err != nil {
		t.Fatalf("ApplyMQTTSourceState(C): %v", err)
	}
	gotSrc, present, err := stC.log.loadMQTTSourceState(ctx)
	if err != nil || !present || gotSrc != srcState {
		t.Fatalf("post-apply loadMQTTSourceState(C) = (%+v, %v, %v), want (%+v, true, nil)", gotSrc, present, err, srcState)
	}

	// 5. Present MQTT source is NEVER cached: deleting its physical key must
	// be observed immediately without stale cached presence.
	delBatch := db.engine.NewBatch()
	if err := delBatch.Delete(mqttSourceKey(keyC)); err != nil {
		t.Fatalf("Delete mqttSourceKey: %v", err)
	}
	if err := delBatch.Commit(false); err != nil {
		t.Fatalf("Commit delete: %v", err)
	}
	delBatch.Close()
	if _, present, err := stC.log.loadMQTTSourceState(ctx); err != nil || present {
		t.Fatalf("post-delete loadMQTTSourceState(C) = (%v, %v), want (false, nil)", present, err)
	}
	if err := stC.Close(); err != nil {
		t.Fatalf("stC.Close: %v", err)
	}

	// 4b. Staging a format-4 MQTT activation and then promoting HW invalidates
	// both activation and source absence witnesses across commits.
	keyD := ChannelKey("2:warm-cache-ch-d")
	idD := ChannelID{ID: "warm-cache-ch-d", Type: 2}
	stD, err := eng.ForChannel(channel.ChannelKey(keyD), channel.ChannelID{ID: idD.ID, Type: idD.Type})
	if err != nil {
		t.Fatalf("ForChannel(D): %v", err)
	}
	defer func() { _ = stD.Close() }()
	// Prime both absence witnesses on D.
	if _, ok, err := stD.log.loadMQTTActivationCached(); err != nil || ok {
		t.Fatalf("initial loadMQTTActivationCached(D) = (%v, %v)", ok, err)
	}
	if _, ok, err := stD.log.loadMQTTSourceState(ctx); err != nil || ok {
		t.Fatalf("initial loadMQTTSourceState(D) = (%v, %v)", ok, err)
	}
	actManifest := DurableProposalManifest{
		Version:      quorumlog.MQTTSourceProposalManifestVersion,
		ChannelEpoch: 1,
		LeaderTerm:   1,
		FenceVersion: 1,
		BaseOffset:   0,
		LastOffset:   1,
		CommandID:    [32]byte{9, 8, 7},
		Digest:       [32]byte{6, 5, 4},
	}
	cp0 := Checkpoint{Epoch: 1, HW: 0}
	b1 := db.engine.NewBatch()
	finish1, err := stD.log.channelEntry.stageMQTTActivation(b1, &cp0, []durableProposalRecord{{manifest: actManifest}}, ^uint64(0))
	if err != nil {
		b1.Close()
		t.Fatalf("stageMQTTActivation(control): %v", err)
	}
	if err := b1.Set(encodeCheckpointKey(keyD), encodeCheckpoint(cp0)); err != nil {
		if finish1 != nil {
			finish1()
		}
		b1.Close()
		t.Fatalf("set cp0: %v", err)
	}
	if err := b1.Commit(false); err != nil {
		if finish1 != nil {
			finish1()
		}
		b1.Close()
		t.Fatalf("commit act: %v", err)
	}
	if finish1 != nil {
		finish1()
	}
	b1.Close()

	gotAct, ok, err := stD.log.loadMQTTActivationCached()
	if err != nil || !ok || gotAct != actManifest {
		t.Fatalf("post-control loadMQTTActivationCached(D) = (%+v, %v, %v), want (%+v, true, nil)", gotAct, ok, err, actManifest)
	}
	// Source is still absent at HW=0; prime source absence witness.
	if _, ok, err := stD.log.loadMQTTSourceState(ctx); err != nil || ok {
		t.Fatalf("HW=0 loadMQTTSourceState(D) = (%v, %v), want (false, nil)", ok, err)
	}
	// Now promote HW to 1 via StoreCheckpoint -> must materialize mqttSourceKey
	// AND invalidate source absence witness!
	if err := stD.log.StoreCheckpoint(ctx, Checkpoint{Epoch: 1, HW: 1}); err != nil {
		t.Fatalf("StoreCheckpoint(HW=1): %v", err)
	}
	gotSrcD, ok, err := stD.log.loadMQTTSourceState(ctx)
	if err != nil || !ok || gotSrcD.Generation != quorumlog.MQTTSourceGeneration(actManifest.CommandID) {
		t.Fatalf("post-HW=1 loadMQTTSourceState(D) = (%+v, %v, %v), want committed source", gotSrcD, ok, err)
	}

	// Corrupting the physical activation key on an active MQTT channel still fails closed.
	bCorrupt := db.engine.NewBatch()
	if err := bCorrupt.Set(mqttActivationKey(keyD), []byte("bad")); err != nil {
		t.Fatalf("set corrupt act: %v", err)
	}
	if err := bCorrupt.Commit(false); err != nil {
		t.Fatalf("commit corrupt act: %v", err)
	}
	bCorrupt.Close()
	if _, _, err := stD.log.loadMQTTActivationCached(); !errors.Is(err, dberrors.ErrCorruptValue) && err == nil {
		t.Fatalf("corrupt loadMQTTActivationCached(D) err = %v, want corruption error", err)
	}
}
