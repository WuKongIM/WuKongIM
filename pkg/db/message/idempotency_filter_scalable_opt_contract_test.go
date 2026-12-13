package message

import (
	"context"
	"fmt"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/stretchr/testify/require"
)

// TestIdempotencyMembershipFilterScalableOptContract verifies all failure modes
// for the bounded scalable idempotency negative filter and warm-cache filter
// byte budget:
//  1. Sustained hot-channel growth (5,000 / 20,000 / 100,000 distinct keys)
//     keeps false-positive rates low (<3%) instead of saturating at 1 KiB.
//  2. Zero false negatives across sparse, primary, overflow, extra geometric
//     layers, and beyond the final per-channel cap.
//  3. Per-channel retained memory stays bounded even well past layer capacity.
//  4. Single-hash checkAndAdd matches mayContain+add identically with zero
//     steady-state allocations and does not double-count duplicate inserts.
//  5. channelRegistry warmFilterBytes accounting stays exact across retain,
//     reacquire, invalidation, LRU eviction, over-budget drop, and detach.
//  6. Real MessageDB hot-channel appends (5,000 fresh messages + reopen)
//     preserve <2.5% point reads while rejecting duplicates from every layer.
func TestIdempotencyMembershipFilterScalableOptContract(t *testing.T) {
	t.Run("high_cardinality_fpr_stays_low_and_zero_false_negatives", func(t *testing.T) {
		var filter idempotencyMembershipFilter
		const totalKeys = 100_000
		const probeCount = 10_000

		checkpoints := []struct {
			count  int
			maxFPR float64
		}{
			{5_000, 0.020},
			{20_000, 0.025},
			{100_000, 0.030},
		}
		inserted := make([][]byte, totalKeys)
		cpIdx := 0
		for i := 0; i < totalKeys; i++ {
			key := []byte(fmt.Sprintf("hot-ch:u%d:cmn-%08d", i%64, i))
			inserted[i] = key
			filter.add(key)
			if cpIdx < len(checkpoints) && i+1 == checkpoints[cpIdx].count {
				fp := 0
				for p := 0; p < probeCount; p++ {
					probe := []byte(fmt.Sprintf("unseen-%d-probe-%08d", i+1, p))
					if filter.mayContain(probe) {
						fp++
					}
				}
				fpr := float64(fp) / float64(probeCount)
				require.Lessf(t, fpr, checkpoints[cpIdx].maxFPR,
					"false-positive rate at %d keys = %.4f (%d/%d), want < %.4f",
					checkpoints[cpIdx].count, fpr, fp, probeCount, checkpoints[cpIdx].maxFPR)
				cpIdx++
			}
		}

		// Zero false negatives for every committed key across all layers.
		for i, key := range inserted {
			if !filter.mayContain(key) {
				t.Fatalf("false negative for committed key %d after %d inserts", i, totalKeys)
			}
		}
	})

	t.Run("real_message_db_hot_channel_high_cardinality_and_reopen", func(t *testing.T) {
		path := t.TempDir()
		store := openTestMessageStoreAt(t, path)
		log := testChannelLog(store)

		const total = 5_000
		batchSize := 50
		for base := 0; base < total; base += batchSize {
			records := make([]Record, batchSize)
			for j := 0; j < batchSize; j++ {
				seq := base + j + 1
				records[j] = Record{
					ID:          uint64(100_000 + seq),
					ClientMsgNo: fmt.Sprintf("hot-cmn-%06d", seq),
					FromUID:     fmt.Sprintf("u-%d", seq%16),
					Payload:     []byte("payload"),
				}
			}
			_, err := log.Append(context.Background(), records, AppendOptions{Mode: AppendServerAllocatedMessageID})
			require.NoError(t, err)
		}

		skips := store.db.idempotencyNegativeFilterSkips.Load()
		pointReads := store.db.idempotencyPointReads.Load()
		require.EqualValues(t, total, skips+pointReads)
		maxPointReads := uint64(total * 25 / 1000) // < 2.5%
		require.LessOrEqualf(t, pointReads, maxPointReads,
			"hot-channel 5000 fresh appends caused %d Pebble point reads (skips=%d), want <= %d",
			pointReads, skips, maxPointReads)

		// Duplicates across sparse, primary, overflow, and extra layers must still conflict.
		for _, dupSeq := range []int{1, 8, 9, 384, 385, 1024, 1025, 2500, total} {
			_, err := log.Append(context.Background(), []Record{{
				ID:          uint64(900_000 + dupSeq),
				ClientMsgNo: fmt.Sprintf("hot-cmn-%06d", dupSeq),
				FromUID:     fmt.Sprintf("u-%d", dupSeq%16),
				Payload:     []byte("dup"),
			}}, AppendOptions{Mode: AppendServerAllocatedMessageID})
			require.ErrorIs(t, err, dberrors.ErrConflict, "duplicate seq=%d must conflict", dupSeq)
		}

		require.NoError(t, log.Close())
		store.close(t)

		// Reopen from disk: ensureIdempotencyMembershipLoaded rebuilds scalable layers.
		reopened := openTestMessageStoreAt(t, path)
		defer reopened.close(t)
		reopenedLog := testChannelLog(reopened)
		defer reopenedLog.Close()

		for j := 0; j < 200; j++ {
			seq := total + j + 1
			_, err := reopenedLog.Append(context.Background(), []Record{{
				ID:          uint64(200_000 + seq),
				ClientMsgNo: fmt.Sprintf("hot-cmn-%06d", seq),
				FromUID:     fmt.Sprintf("u-%d", seq%16),
				Payload:     []byte("after-reopen"),
			}}, AppendOptions{Mode: AppendServerAllocatedMessageID})
			require.NoError(t, err)
		}
		reopenReads := reopened.db.idempotencyPointReads.Load()
		require.LessOrEqualf(t, reopenReads, uint64(10),
			"post-reopen 200 fresh appends caused %d point reads, want <= 10", reopenReads)

		// Pre-reopen duplicate must still be rejected.
		_, err := reopenedLog.Append(context.Background(), []Record{{
			ID:          999_999,
			ClientMsgNo: "hot-cmn-002500",
			FromUID:     fmt.Sprintf("u-%d", 2500%16),
			Payload:     []byte("dup-after-reopen"),
		}}, AppendOptions{Mode: AppendServerAllocatedMessageID})
		require.ErrorIs(t, err, dberrors.ErrConflict)
	})

	t.Run("cap_bounded_past_final_layer_and_zero_false_negatives", func(t *testing.T) {
		var filter idempotencyMembershipFilter
		// Exceed total scalable capacity (163,584) to verify hard memory cap and zero false negatives.
		const overCap = 170_000
		sampled := make([][]byte, 0, 2048)
		for i := 0; i < overCap; i++ {
			key := []byte(fmt.Sprintf("cap-ch:u%d:m-%08d", i%32, i))
			filter.add(key)
			if i < 20 || i%100 == 0 || i >= overCap-20 {
				sampled = append(sampled, key)
			}
		}
		require.LessOrEqual(t, filter.retainedBytes(), idempotencyMembershipMaxRetainedBytes)
		for i, key := range sampled {
			require.Truef(t, filter.mayContain(key), "sampled key %d lost past layer cap", i)
		}
	})

	t.Run("check_and_add_equivalence_idempotency_and_zero_steady_allocs", func(t *testing.T) {
		var f idempotencyMembershipFilter
		// Exercise sparse -> primary -> overflow -> extra layer transitions via checkAndAdd.
		const n = 2_500
		keys := make([][]byte, n)
		for i := 0; i < n; i++ {
			keys[i] = []byte(fmt.Sprintf("caa-u%d-m%06d", i%17, i))
			mayExist := f.checkAndAdd(keys[i])
			if i < idempotencyMembershipSparseKeys {
				require.Falsef(t, mayExist, "sparse distinct key %d unexpectedly matched", i)
			}
			// Second checkAndAdd on the same key must always report mayExist == true and not grow adds.
			addsBefore := f.overflowAdds
			layersBefore := len(f.extraLayers)
			require.Truef(t, f.checkAndAdd(keys[i]), "key %d missing immediately after checkAndAdd", i)
			require.Equal(t, addsBefore, f.overflowAdds)
			require.Equal(t, layersBefore, len(f.extraLayers))
		}
		for i, key := range keys {
			require.Truef(t, f.mayContain(key), "key %d lost after checkAndAdd sequence", i)
		}
		// Steady-state checkAndAdd within an allocated layer must allocate 0.
		probe := []byte("steady-probe-within-extra-layer")
		allocs := testing.AllocsPerRun(200, func() {
			_ = f.checkAndAdd(probe)
		})
		require.Zero(t, allocs)
	})

	t.Run("warm_cache_filter_byte_budget_accounting_and_eviction", func(t *testing.T) {
		store := openTestMessageStore(t)
		defer store.close(t)
		r := store.db.registry

		// Seed a channel past overflow into extraLayers so retainedBytes > 2 KiB.
		seedChannel := func(key ChannelKey, id ChannelID, count int) int {
			log := mustAcquireChannel(t, store.db, key, id)
			for i := 0; i < count; i++ {
				log.idempotencyMembership.add([]byte(fmt.Sprintf("%s:m-%06d", key, i)))
			}
			log.idempotencyMembershipLoaded = true
			retained := log.idempotencyMembership.retainedBytes()
			require.NoError(t, log.Close())
			return retained
		}

		bytesA := seedChannel("warm-filter-a:2", ChannelID{ID: "warm-filter-a", Type: 2}, 1500)
		require.Greater(t, bytesA, 2048)
		require.Equal(t, bytesA, r.warmFilterBytes)

		// Reacquire transfers filter out of warm cache and decrements warmFilterBytes to 0.
		reA := mustAcquireChannel(t, store.db, "warm-filter-a:2", ChannelID{ID: "warm-filter-a", Type: 2})
		require.Equal(t, 0, r.warmFilterBytes)
		require.True(t, reA.idempotencyMembershipLoaded)
		require.Equal(t, bytesA, reA.idempotencyMembership.retainedBytes())
		require.True(t, reA.idempotencyMembership.mayContain([]byte("warm-filter-a:2:m-001499")))
		require.NoError(t, reA.Close())
		require.Equal(t, bytesA, r.warmFilterBytes)

		// Invalidate decrements warmFilterBytes to 0.
		r.invalidateWarm("warm-filter-a:2")
		require.Equal(t, 0, r.warmFilterBytes)

		// Set tight maxWarmFilterBytes so retaining B evicts A in LRU order.
		bytesA = seedChannel("warm-filter-a:2", ChannelID{ID: "warm-filter-a", Type: 2}, 1500)
		r.maxWarmFilterBytes = bytesA
		bytesB := seedChannel("warm-filter-b:2", ChannelID{ID: "warm-filter-b", Type: 2}, 1500)
		require.Equal(t, bytesB, r.warmFilterBytes)
		require.Nil(t, r.warmEntries["warm-filter-a:2"])
		require.NotNil(t, r.warmEntries["warm-filter-b:2"])

		// A single channel whose filter alone exceeds maxWarmFilterBytes must not survive eviction.
		_ = seedChannel("warm-filter-huge:2", ChannelID{ID: "warm-filter-huge", Type: 2}, 4000)
		require.Equal(t, 0, r.warmFilterBytes)
		require.Empty(t, r.warmEntries)

		// Detach resets warmFilterBytes cleanly.
		r.maxWarmFilterBytes = defaultChannelWarmFilterBytes
		_ = seedChannel("warm-filter-c:2", ChannelID{ID: "warm-filter-c", Type: 2}, 1500)
		require.Greater(t, r.warmFilterBytes, 0)
		r.detachEntries()
		require.Equal(t, 0, r.warmFilterBytes)
	})
}

// BenchmarkChannelLogAppendHotChannelHighCardinality benchmarks fresh appends
// on a single hot channel after pre-seeding 5,000 committed messages so it
// directly reproduces the 2-hour 2,000 QPS soak Bloom saturation regime.
func BenchmarkChannelLogAppendHotChannelHighCardinality(b *testing.B) {
	store := openTestMessageStore(b)
	defer store.close(b)
	db := store.db

	id := ChannelID{ID: "hot-group-1", Type: 2}
	log, err := db.Channel("hot-group-1:2", id)
	if err != nil {
		b.Fatal(err)
	}
	defer log.Close()

	// Pre-seed 5,000 messages to match a 2-hour hot channel working set.
	const preseed = 5_000
	for base := 0; base < preseed; base += 100 {
		batch := make([]Record, 100)
		for j := range batch {
			n := base + j + 1
			batch[j] = Record{
				ID:          uint64(n),
				ClientMsgNo: fmt.Sprintf("seed-%08d", n),
				FromUID:     fmt.Sprintf("u-%d", n%32),
				Payload:     []byte("steady-state-hot-channel-payload"),
			}
		}
		if _, err := log.Append(context.Background(), batch, AppendOptions{Mode: AppendServerAllocatedMessageID}); err != nil {
			b.Fatal(err)
		}
	}

	keys := make([]string, b.N)
	for i := range keys {
		keys[i] = fmt.Sprintf("bench-%010d", i)
	}
	payload := []byte("steady-state-hot-channel-payload")
	readsBefore := db.idempotencyPointReads.Load()
	skipsBefore := db.idempotencyNegativeFilterSkips.Load()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := log.Append(context.Background(), []Record{{
			ID:          uint64(preseed + i + 1),
			ClientMsgNo: keys[i],
			FromUID:     "u-0",
			Payload:     payload,
		}}, AppendOptions{Mode: AppendServerAllocatedMessageID})
		if err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	readsDelta := db.idempotencyPointReads.Load() - readsBefore
	skipsDelta := db.idempotencyNegativeFilterSkips.Load() - skipsBefore
	if total := readsDelta + skipsDelta; total > 0 {
		b.ReportMetric(100*float64(readsDelta)/float64(total), "point-read-%")
	}
}
