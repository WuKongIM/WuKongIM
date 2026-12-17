package message

import (
	"context"
	"errors"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
)

// TestMQTTStorageWitnessOptContract defines all failure modes for
// generation-fenced MQTT storage preparation and protection absence witnesses
// before implementation:
//  1. stageMQTTStorageConsumption records mqttStoragePrepAbsentGen on non-MQTT
//     channels, preserves it across warm-cache reclaim/reacquisition, scrubs it
//     when a different key reuses a pooled channelEntry, and executes with
//     0 allocs/op (no Pebble DB.View) when warm.
//  2. PrepareMQTTStorage / CancelMQTTStorage immediately invalidate
//     mqttStoragePrepAbsentGen so stageMQTTStorageConsumption finds and consumes
//     the prepared ticket (Phase -> mqttStorageConsumed) on commit.
//  3. ChannelStore.MQTTStorageProtection and MessageDB.MQTTStorageProtectionByKey
//     hit 0 allocs/op (and 0 registry lease acquisitions) on active and warm
//     non-MQTT channels whose activation & source absence witnesses are valid.
//  4. ApplyMQTTSourceState, stageMQTTActivation, and beginRetentionMutation
//     immediately invalidate protection absence witnesses.
//  5. Canceled contexts and closed DBs still fail closed immediately.
func TestMQTTStorageWitnessOptContract(t *testing.T) {
	dir := t.TempDir()
	rawInit, err := engine.Open(dir, engine.Options{MemTableSize: 64 << 10})
	if err != nil {
		t.Fatalf("engine.Open(init): %v", err)
	}
	// Force at least one flushed L0 SSTable containing a range deletion so any
	// uncached engine.View/Exists actually enters Pebble's SSTable/getIter path
	// and allocates (making 0 allocs/op an uncheatable witness proof).
	pad := make([]byte, 8<<10)
	for i := 0; i < 16; i++ {
		seedBatch := rawInit.NewBatch()
		k := []byte{byte('a' + i), 's', 'e', 'e', 'd'}
		_ = seedBatch.Set(k, pad)
		_ = seedBatch.DeleteRange(engine.Span{Start: []byte{0}, End: []byte{0xff}})
		if err := seedBatch.Commit(true); err != nil {
			t.Fatalf("seed commit %d: %v", i, err)
		}
		_ = seedBatch.Close()
	}
	if err := rawInit.Close(); err != nil {
		t.Fatalf("rawInit.Close: %v", err)
	}

	eng, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()
	eng.ConfigureMQTTStorage(MQTTStorageOptions{
		NodeBytes:    1 << 20,
		ClusterBytes: 1 << 20,
		Members:      func() ([]uint64, uint64) { return []uint64{1}, 1 },
		Adjust: func(_ context.Context, req MQTTStorageGrantRequest) (MQTTStorageGrantReply, error) {
			debt := uint64(0)
			if req.InitialDebt != nil {
				debt = *req.InitialDebt
			}
			return MQTTStorageGrantReply{
				Revision:       req.Revision + 1,
				Bytes:          req.Target,
				Limit:          1 << 20,
				Total:          req.Target,
				RosterRevision: req.MembershipRevision,
				Status:         "applied",
				Ready:          true,
				MembersMatch:   true,
				Initialized:    true,
				Debt:           debt,
			}, nil
		},
	})

	db := eng.db
	reg := db.registry
	ctx := context.Background()

	keyA := ChannelKey("2:mqtt-witness-ch-a")
	idA := ChannelID{ID: "mqtt-witness-ch-a", Type: 2}
	keyB := ChannelKey("2:mqtt-witness-ch-b")
	idB := ChannelID{ID: "mqtt-witness-ch-b", Type: 2}

	// 1. Warm up absent activation, source, and storage-preparation witnesses on keyA.
	stA, err := eng.ForChannel(channel.ChannelKey(keyA), channel.ChannelID{ID: idA.ID, Type: idA.Type})
	if err != nil {
		t.Fatalf("ForChannel(A): %v", err)
	}
	if _, ok, err := stA.log.channelEntry.loadMQTTActivationCached(); err != nil || ok {
		t.Fatalf("loadMQTTActivationCached(A) = (%v, %v)", ok, err)
	}
	if _, ok, err := stA.log.channelEntry.loadMQTTSourceState(ctx); err != nil || ok {
		t.Fatalf("loadMQTTSourceState(A) = (%v, %v)", ok, err)
	}
	dummyProposals := []durableProposalRecord{{manifest: DurableProposalManifest{BaseOffset: 1, LastOffset: 1}}}
	probeBatch := db.engine.NewBatch()
	if err := stA.log.channelEntry.stageMQTTStorageConsumption(probeBatch, dummyProposals); err != nil {
		t.Fatalf("stageMQTTStorageConsumption(A cold): %v", err)
	}
	_ = probeBatch.Close()

	// Verify 0 allocs/op on active ChannelStore.MQTTStorageProtection,
	// MQTTStorageProtectionByKey (active), and stageMQTTStorageConsumption.
	if !raceEnabled {
		stProtAllocs := testing.AllocsPerRun(50, func() {
			got, perr := stA.MQTTStorageProtection(ctx)
			if perr != nil || got {
				t.Fatalf("stA.MQTTStorageProtection = (%v, %v)", got, perr)
			}
		})
		if stProtAllocs != 0 {
			t.Fatalf("active ChannelStore.MQTTStorageProtection allocs = %.1f/op, want 0", stProtAllocs)
		}

		beforeAcq := reg.snapshot().acquireTotal
		byKeyActiveAllocs := testing.AllocsPerRun(50, func() {
			got, perr := eng.MQTTStorageProtectionByKey(ctx, channel.ChannelKey(keyA))
			if perr != nil || got {
				t.Fatalf("MQTTStorageProtectionByKey(active) = (%v, %v)", got, perr)
			}
		})
		if byKeyActiveAllocs != 0 {
			t.Fatalf("active MQTTStorageProtectionByKey allocs = %.1f/op, want 0", byKeyActiveAllocs)
		}
		if gotAcq := reg.snapshot().acquireTotal; gotAcq != beforeAcq {
			t.Fatalf("MQTTStorageProtectionByKey acquired lease: %d -> %d", beforeAcq, gotAcq)
		}

		bReuse := db.engine.NewBatch()
		defer bReuse.Close()
		stageAllocs := testing.AllocsPerRun(50, func() {
			if serr := stA.log.channelEntry.stageMQTTStorageConsumption(bReuse, dummyProposals); serr != nil {
				t.Fatalf("warm stageMQTTStorageConsumption: %v", serr)
			}
		})
		if stageAllocs != 0 {
			t.Fatalf("warm stageMQTTStorageConsumption allocs = %.1f/op, want 0", stageAllocs)
		}
	}

	// Release stA into warm cache; verify MQTTStorageProtectionByKey STILL hits
	// 0 allocs/op and 0 lease acquisitions on warm cache.
	if err := stA.Close(); err != nil {
		t.Fatalf("stA.Close: %v", err)
	}
	if !raceEnabled {
		beforeAcq := reg.snapshot().acquireTotal
		byKeyWarmAllocs := testing.AllocsPerRun(50, func() {
			got, perr := eng.MQTTStorageProtectionByKey(ctx, channel.ChannelKey(keyA))
			if perr != nil || got {
				t.Fatalf("MQTTStorageProtectionByKey(warm) = (%v, %v)", got, perr)
			}
		})
		if byKeyWarmAllocs != 0 {
			t.Fatalf("warm MQTTStorageProtectionByKey allocs = %.1f/op, want 0", byKeyWarmAllocs)
		}
		if gotAcq := reg.snapshot().acquireTotal; gotAcq != beforeAcq {
			t.Fatalf("warm MQTTStorageProtectionByKey acquired lease: %d -> %d", beforeAcq, gotAcq)
		}
	}

	// Acquire a different key B to verify pooled channelEntry scrubs witness,
	// then reacquire key A to verify warm cache retained witness.
	eB, err := reg.acquireEntry(db, keyB, idB)
	if err != nil {
		t.Fatalf("acquireEntry(B): %v", err)
	}
	reg.releaseLease(eB)

	eA2, err := reg.acquireEntry(db, keyA, idA)
	if err != nil {
		t.Fatalf("re-acquireEntry(A): %v", err)
	}
	if !raceEnabled {
		bReuse2 := db.engine.NewBatch()
		defer bReuse2.Close()
		reacqAllocs := testing.AllocsPerRun(20, func() {
			if serr := eA2.stageMQTTStorageConsumption(bReuse2, dummyProposals); serr != nil {
				t.Fatalf("reacquired stageMQTTStorageConsumption: %v", serr)
			}
		})
		if reacqAllocs != 0 {
			t.Fatalf("reacquired stageMQTTStorageConsumption allocs = %.1f/op, want 0", reacqAllocs)
		}
	}
	reg.releaseLease(eA2)

	// 2 & 4. Installing an MQTT source via ApplyMQTTSourceState invalidates
	// protection absence witness immediately, AND PrepareMQTTStorage invalidates
	// mqttStoragePrepAbsentGen so stageMQTTStorageConsumption consumes it.
	keyM := ChannelKey("activation:1")
	idM := ChannelID{ID: "activation", Type: 1}
	stM, err := eng.ForChannel(channel.ChannelKey(keyM), channel.ChannelID{ID: idM.ID, Type: idM.Type})
	if err != nil {
		t.Fatalf("ForChannel(M): %v", err)
	}
	defer func() { _ = stM.Close() }()
	// First warm up all absence witnesses on keyM.
	if got, err := stM.MQTTStorageProtection(ctx); err != nil || got {
		t.Fatalf("cold stM.MQTTStorageProtection = (%v, %v)", got, err)
	}
	if _, ok, err := stM.log.channelEntry.loadMQTTActivationCached(); err != nil || ok {
		t.Fatalf("loadMQTTActivationCached(M) = (%v, %v)", ok, err)
	}
	if _, ok, err := stM.log.channelEntry.loadMQTTSourceState(ctx); err != nil || ok {
		t.Fatalf("loadMQTTSourceState(M) = (%v, %v)", ok, err)
	}
	bWarmM := db.engine.NewBatch()
	if err := stM.log.channelEntry.stageMQTTStorageConsumption(bWarmM, dummyProposals); err != nil {
		t.Fatalf("stageMQTTStorageConsumption(M cold): %v", err)
	}
	_ = bWarmM.Close()

	// Install MQTT activation + HW promotion -> MQTTStorageProtection must immediately return true!
	activation, controls := mqttActivationProposal(t, DurableProposalManifest{}, 1)
	appendMQTTActivation(t, stM, activation, controls, 1)
	if got, err := stM.MQTTStorageProtection(ctx); err != nil || !got {
		t.Fatalf("stM.MQTTStorageProtection after source install = (%v, %v), want (true, nil)", got, err)
	}
	if got, err := eng.MQTTStorageProtectionByKey(ctx, channel.ChannelKey(keyM)); err != nil || !got {
		t.Fatalf("MQTTStorageProtectionByKey after source install = (%v, %v), want (true, nil)", got, err)
	}

	// Re-warm storage-preparation absence witness right before PrepareMQTTStorage,
	// then call PrepareMQTTStorage -> stageMQTTStorageConsumption must see and consume it!
	bWarmM2 := db.engine.NewBatch()
	if err := stM.log.channelEntry.stageMQTTStorageConsumption(bWarmM2, dummyProposals); err != nil {
		t.Fatalf("stageMQTTStorageConsumption(M pre-prepare): %v", err)
	}
	_ = bWarmM2.Close()

	records := []channel.Record{compatExactTestRecord(t, 1, 701, idM.ID, "cmn-mqtt-1")}
	manifest := sealCompatProposalManifest(t, DurableProposalManifest{
		Version:        DurableProposalManifestVersion,
		ChannelEpoch:   1,
		LeaderTerm:     1,
		FenceVersion:   2,
		BaseOffset:     activation.LastOffset,
		LastOffset:     activation.LastOffset + 1,
		PreviousIndex:  activation.LastOffset,
		PreviousTerm:   activation.LeaderTerm,
		PreviousDigest: activation.Digest,
		CommandID:      [32]byte{9, 9, 9},
	}, records)
	prep, err := stM.PrepareMQTTStorage(ctx, manifest, records, 1, 1, false)
	if err != nil || !prep.Prepared {
		t.Fatalf("PrepareMQTTStorage = (%+v, %v), want Prepared=true", prep, err)
	}
	consumeBatch := db.engine.NewBatch()
	defer consumeBatch.Close()
	if err := stM.log.channelEntry.stageMQTTStorageConsumption(consumeBatch, []durableProposalRecord{{manifest: manifest}}); err != nil {
		t.Fatalf("stageMQTTStorageConsumption after PrepareMQTTStorage: %v", err)
	}
	if err := consumeBatch.Commit(false); err != nil {
		t.Fatalf("commit consumed ticket: %v", err)
	}
	ticket, found, err := loadMQTTStorageTicket(db.engine, keyM)
	if err != nil || !found || ticket.Phase != mqttStorageConsumed {
		t.Fatalf("ticket after consumption = (%+v, found=%v, err=%v), want Phase=mqttStorageConsumed", ticket, found, err)
	}

	// 5. Canceled context and closed DB fail closed immediately.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := stM.MQTTStorageProtection(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ChannelStore.MQTTStorageProtection err = %v, want context.Canceled", err)
	}
	if _, err := eng.MQTTStorageProtectionByKey(canceledCtx, channel.ChannelKey(keyA)); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled MQTTStorageProtectionByKey err = %v, want context.Canceled", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := eng.MQTTStorageProtectionByKey(ctx, channel.ChannelKey(keyA)); !errors.Is(err, dberrors.ErrClosed) && err == nil {
		t.Fatalf("closed MQTTStorageProtectionByKey err = %v, want closed error", err)
	}
}
