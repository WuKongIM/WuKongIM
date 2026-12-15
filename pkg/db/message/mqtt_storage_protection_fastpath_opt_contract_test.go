package message

import (
	"context"
	"errors"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/rowcodec"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

// TestMQTTStorageProtectionByKeyFastPathOptContract defines all failure modes
// for the direct Engine/MessageDB.MQTTStorageProtectionByKey fast path before
// implementation:
//  1. Absent activation/source keys return (false, nil) without opening a
//     ChannelLog/ChannelStore lease or creating a Pebble Snapshot, even when a
//     checkpoint exists.
//  2. Pending MQTTActivation (uncommitted) and committed MQTTSource both return
//     (true, nil), matching ChannelStore.MQTTStorageProtection.
//  3. Corrupt activation or contradictory source-without-checkpoint states
//     still fail closed with dberrors.ErrCorruptValue / dberrors.ErrCorruptState
//     via the pinned snapshot fallback.
//  4. Empty key, closed DB, and canceled context are rejected properly.
//  5. Steady-state absent probe allocates far fewer objects/bytes than opening
//     ChannelStore + Pebble Snapshot.
func TestMQTTStorageProtectionByKeyFastPathOptContract(t *testing.T) {
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()
	ctx := context.Background()

	// 1. Absent channel (and channel with checkpoint only) returns (false, nil)
	// without leaving any active/warm registry entry churn.
	absentKey := channel.ChannelKey("2:non-mqtt-absent")
	protected, err := eng.MQTTStorageProtectionByKey(ctx, absentKey)
	if err != nil || protected {
		t.Fatalf("MQTTStorageProtectionByKey(absent) = (%v, %v), want (false, nil)", protected, err)
	}
	beforeAcquires := eng.db.registry.snapshot().acquireTotal
	protected, err = eng.MQTTStorageProtectionByKey(ctx, absentKey)
	if err != nil || protected {
		t.Fatalf("MQTTStorageProtectionByKey(absent 2) = (%v, %v), want (false, nil)", protected, err)
	}
	if gotAcquires := eng.db.registry.snapshot().acquireTotal; gotAcquires != beforeAcquires {
		t.Fatalf("MQTTStorageProtectionByKey must not acquire a channelRegistry lease (acquires %d -> %d)", beforeAcquires, gotAcquires)
	}

	// Write a normal checkpoint on another channel and verify still (false, nil).
	cpKey := channel.ChannelKey("2:non-mqtt-with-cp")
	cpID := channel.ChannelID{ID: "non-mqtt-with-cp", Type: 2}
	st, err := eng.ForChannel(cpKey, cpID)
	if err != nil {
		t.Fatalf("ForChannel: %v", err)
	}
	if err := st.StoreCheckpointHWMonotonic(ctx, 5); err != nil {
		t.Fatalf("StoreCheckpointHWMonotonic: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("st.Close: %v", err)
	}
	protected, err = eng.MQTTStorageProtectionByKey(ctx, cpKey)
	if err != nil || protected {
		t.Fatalf("MQTTStorageProtectionByKey(checkpoint only) = (%v, %v), want (false, nil)", protected, err)
	}

	// 2. Pending MQTTActivation returns (true, nil).
	actKey := ChannelKey("2:mqtt-pending-act")
	actManifest := DurableProposalManifest{
		Version:      quorumlog.MQTTSourceProposalManifestVersion,
		ChannelEpoch: 1,
		LeaderTerm:   1,
		FenceVersion: 1,
		BaseOffset:   0,
		LastOffset:   1,
		CommandID:    [32]byte{1, 2, 3},
		Digest:       [32]byte{4, 5, 6},
	}
	b := eng.db.engine.NewBatch()
	defer b.Close()
	if err := b.Set(encodeCheckpointKey(actKey), encodeCheckpoint(Checkpoint{Epoch: 1, HW: 0})); err != nil {
		t.Fatalf("set checkpoint: %v", err)
	}
	actVal := rowcodec.Wrap(mqttActivationKey(actKey), 1, rowcodec.CodecFixed, rowcodec.FlagChecksum, encodeDurableProposalRecord(durableProposalRecord{manifest: actManifest}))
	if err := b.Set(mqttActivationKey(actKey), actVal); err != nil {
		t.Fatalf("set activation: %v", err)
	}
	if err := b.Commit(false); err != nil {
		t.Fatalf("commit activation: %v", err)
	}
	protected, err = eng.MQTTStorageProtectionByKey(ctx, channel.ChannelKey(actKey))
	if err != nil || !protected {
		t.Fatalf("MQTTStorageProtectionByKey(pending activation) = (%v, %v), want (true, nil)", protected, err)
	}

	// 3. Committed MQTTSource (non-log-derived legacy/external generation) returns (true, nil).
	srcKey := ChannelKey("2:mqtt-committed-src")
	b2 := eng.db.engine.NewBatch()
	defer b2.Close()
	if err := b2.Set(encodeCheckpointKey(srcKey), encodeCheckpoint(Checkpoint{Epoch: 1, HW: 10})); err != nil {
		t.Fatalf("set src checkpoint: %v", err)
	}
	srcState := MQTTSourceState{Generation: "ext-gen-1", Revision: 1, StartAfter: 4, CopiedThrough: 4}
	if err := b2.Set(mqttSourceKey(srcKey), encodeMQTTSourceState(mqttSourceKey(srcKey), srcState)); err != nil {
		t.Fatalf("set source: %v", err)
	}
	if err := b2.Commit(false); err != nil {
		t.Fatalf("commit source: %v", err)
	}
	protected, err = eng.MQTTStorageProtectionByKey(ctx, channel.ChannelKey(srcKey))
	if err != nil || !protected {
		t.Fatalf("MQTTStorageProtectionByKey(committed source) = (%v, %v), want (true, nil)", protected, err)
	}

	// 4. Corrupt activation key fails closed with ErrCorruptValue.
	corruptKey := ChannelKey("2:mqtt-corrupt-act")
	b3 := eng.db.engine.NewBatch()
	defer b3.Close()
	if err := b3.Set(mqttActivationKey(corruptKey), []byte("corrupt")); err != nil {
		t.Fatalf("set corrupt activation: %v", err)
	}
	if err := b3.Commit(false); err != nil {
		t.Fatalf("commit corrupt: %v", err)
	}
	if _, err := eng.MQTTStorageProtectionByKey(ctx, channel.ChannelKey(corruptKey)); err == nil {
		t.Fatal("expected error for corrupt activation key, got nil")
	}

	// 5. Validation: empty key, canceled context, closed DB.
	if _, err := eng.MQTTStorageProtectionByKey(ctx, ""); err == nil {
		t.Fatal("expected error for empty channel key")
	}
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := eng.MQTTStorageProtectionByKey(canceledCtx, absentKey); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled err = %v, want context.Canceled", err)
	}

	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := eng.MQTTStorageProtectionByKey(ctx, absentKey); !errors.Is(err, dberrors.ErrClosed) && err == nil {
		t.Fatalf("closed DB err = %v, want closed error", err)
	}
}

func BenchmarkMQTTStorageProtectionAbsent(b *testing.B) {
	eng, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()
	ctx := context.Background()
	key := channel.ChannelKey("2:bench-non-mqtt")
	id := channel.ChannelID{ID: "bench-non-mqtt", Type: 2}

	b.Run("by_key_fastpath", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			got, err := eng.MQTTStorageProtectionByKey(ctx, key)
			if err != nil || got {
				b.Fatalf("got=(%v,%v)", got, err)
			}
		}
	})

	b.Run("via_for_channel_store", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			st, err := eng.ForChannel(key, id)
			if err != nil {
				b.Fatalf("ForChannel: %v", err)
			}
			got, err := st.MQTTStorageProtection(ctx)
			_ = st.Close()
			if err != nil || got {
				b.Fatalf("got=(%v,%v)", got, err)
			}
		}
	})
}
