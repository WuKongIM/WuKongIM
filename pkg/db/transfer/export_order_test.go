package transfer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/inspect"
	msgdb "github.com/WuKongIM/WuKongIM/pkg/db/message"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// findSameSlotPair finds a shorter lexically-larger channel ID and a longer
// lexically-smaller channel ID that map to the same hash slot, exposing
// length-prefixed versus lexical ordering divergence within one slot.
func findSameSlotPair(t *testing.T, slots uint16) (shortHi, longLo string, slot uint16) {
	t.Helper()
	shortHi = "z1"
	slot = testHashSlot(shortHi, slots)
	for i := 0; i < 10000; i++ {
		candidate := fmt.Sprintf("alpha-%04d", i)
		if testHashSlot(candidate, slots) == slot {
			return shortHi, candidate, slot
		}
	}
	t.Fatalf("failed to find same-slot channel pair for slot %d", slot)
	return "", "", 0
}

func TestExportBundleOrdersMixedLengthSubscribersAndMessageChannels(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const slots uint16 = 16

	shortCh, longCh, sharedSlot := findSameSlotPair(t, slots)
	seedStore, seedOpts := openExportNodeStore(t, t.TempDir())

	// Seed a high-bit subscriber sequence and mixed-length UIDs (e.g. "u1" vs "new",
	// "z" vs "alpha-001") in both channels sharing the same hash slot.
	shard := seedStore.Meta().HashSlot(sharedSlot)
	if err := shard.ImportSubscriberSequence(ctx, 9007199254740993); err != nil {
		t.Fatalf("ImportSubscriberSequence(): %v", err)
	}
	for _, chID := range []string{shortCh, longCh} {
		if err := shard.UpsertChannel(ctx, metadb.Channel{ChannelID: chID, ChannelType: 2}); err != nil {
			t.Fatalf("UpsertChannel(%q): %v", chID, err)
		}
		if err := shard.AddSubscribers(ctx, chID, 2, []string{"u1", "new", "z", "alpha-001", "m"}, 0); err != nil {
			t.Fatalf("AddSubscribers(%q): %v", chID, err)
		}
	}
	// Remove and rejoin "new" in longCh so it receives a distinct incarnation.
	if err := shard.RemoveSubscribers(ctx, longCh, 2, []string{"new"}, 0); err != nil {
		t.Fatalf("RemoveSubscribers(): %v", err)
	}
	if err := shard.AddSubscribers(ctx, longCh, 2, []string{"new"}, 0); err != nil {
		t.Fatalf("re-AddSubscribers(): %v", err)
	}

	// Seed message channels whose length-prefixed order ("z1:2" before "alpha-0000:2")
	// disagrees with lexical order ("alpha-0000:2" before "z1:2").
	for idx, chID := range []string{shortCh, longCh, "m:2x", "beta-room"} {
		key := msgdb.ChannelKey(fmt.Sprintf("%s:2", chID))
		log, err := seedStore.Messages().Channel(key, msgdb.ChannelID{ID: chID, Type: 2})
		if err != nil {
			t.Fatalf("Channel(%q): %v", key, err)
		}
		baseID := uint64((idx + 1) * 1000)
		if _, err := log.Append(ctx, []msgdb.Record{
			{ID: baseID + 1, ClientMsgNo: fmt.Sprintf("c-%d-1", idx), FromUID: "u1", Payload: []byte("one-" + chID), ServerTimestampMS: 1001},
			{ID: baseID + 2, ClientMsgNo: fmt.Sprintf("c-%d-2", idx), FromUID: "new", Payload: []byte("two-" + chID), ServerTimestampMS: 1002},
		}, msgdb.AppendOptions{}); err != nil {
			_ = log.Close()
			t.Fatalf("Append(%q): %v", key, err)
		}
		if err := log.Close(); err != nil {
			t.Fatalf("Close(%q): %v", key, err)
		}
	}
	if err := seedStore.Close(); err != nil {
		t.Fatalf("Close seed store: %v", err)
	}

	readStore, err := inspect.OpenStore(inspect.Options{
		MetaPath:      seedOpts.MetaPath,
		MessagePath:   seedOpts.MessagePath,
		HashSlotCount: slots,
		DefaultLimit:  100,
		MaxLimit:      10000,
	})
	if err != nil {
		t.Fatalf("OpenStore(): %v", err)
	}
	defer readStore.Close()

	bundleRoot := filepath.Join(t.TempDir(), "bundle")
	if _, err := ExportBundle(ctx, bundleRoot, readStore, ExportOptions{
		HashSlotCount:   slots,
		PageSize:        2,
		MessageFileRows: 3,
	}); err != nil {
		t.Fatalf("ExportBundle(): %v", err)
	}
	if _, err := ValidateBundle(ctx, bundleRoot, ImportOptions{HashSlotCount: slots}); err != nil {
		t.Fatalf("ValidateBundle(exported): %v", err)
	}

	target, targetOpts := openExportNodeStore(t, t.TempDir())
	if _, err := ImportBundle(ctx, bundleRoot, target, ImportOptions{
		HashSlotCount:       slots,
		RequireEmpty:        true,
		SubscriberBatchSize: 2,
		MessageBatchSize:    2,
	}); err != nil {
		t.Fatalf("ImportBundle(exported): %v", err)
	}
	if err := target.Close(); err != nil {
		t.Fatalf("Close target store: %v", err)
	}

	dstStore, err := inspect.OpenStore(inspect.Options{
		MetaPath:      targetOpts.MetaPath,
		MessagePath:   targetOpts.MessagePath,
		HashSlotCount: slots,
		DefaultLimit:  100,
		MaxLimit:      10000,
	})
	if err != nil {
		t.Fatalf("OpenStore(target): %v", err)
	}
	defer dstStore.Close()

	for _, mode := range []VerifyMode{VerifyModeSummary, VerifyModeFull} {
		report, err := VerifyStores(ctx, readStore, dstStore, VerifyOptions{HashSlotCount: slots, Mode: mode, PageSize: 2})
		if err != nil || !report.Equal {
			t.Fatalf("VerifyStores(%s) equal=%v err=%v mismatches=%+v", mode, report.Equal, err, report.Mismatches)
		}
	}
}

func TestExportBundleOrdersMixedLengthMessageChannelsAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const slots uint16 = 16

	seedStore, seedOpts := openExportNodeStore(t, t.TempDir())
	for idx, chID := range []string{"z1", "alpha-room", "b9", "aardvark"} {
		key := msgdb.ChannelKey(fmt.Sprintf("%s:2", chID))
		log, err := seedStore.Messages().Channel(key, msgdb.ChannelID{ID: chID, Type: 2})
		if err != nil {
			t.Fatalf("Channel(%q): %v", key, err)
		}
		if _, err := log.Append(ctx, []msgdb.Record{
			{ID: uint64(idx + 1), ClientMsgNo: fmt.Sprintf("msg-%d", idx), FromUID: "u1", Payload: []byte(chID), ServerTimestampMS: 2000},
		}, msgdb.AppendOptions{}); err != nil {
			_ = log.Close()
			t.Fatalf("Append(%q): %v", key, err)
		}
		if err := log.Close(); err != nil {
			t.Fatalf("Close(%q): %v", key, err)
		}
	}
	if err := seedStore.Close(); err != nil {
		t.Fatalf("Close seed store: %v", err)
	}

	readStore, err := inspect.OpenStore(inspect.Options{
		MetaPath:      seedOpts.MetaPath,
		MessagePath:   seedOpts.MessagePath,
		HashSlotCount: slots,
		DefaultLimit:  100,
		MaxLimit:      10000,
	})
	if err != nil {
		t.Fatalf("OpenStore(): %v", err)
	}
	defer readStore.Close()

	bundleRoot := filepath.Join(t.TempDir(), "bundle")
	if _, err := ExportBundle(ctx, bundleRoot, readStore, ExportOptions{HashSlotCount: slots, PageSize: 1}); err != nil {
		t.Fatalf("ExportBundle(): %v", err)
	}
	if _, err := ValidateBundle(ctx, bundleRoot, ImportOptions{HashSlotCount: slots}); err != nil {
		t.Fatalf("ValidateBundle(exported): %v", err)
	}
}

func TestExportBundleSpillAndMultiPassMerge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const slots uint16 = 16

	shortCh, longCh, sharedSlot := findSameSlotPair(t, slots)
	seedStore, seedOpts := openExportNodeStore(t, t.TempDir())
	shard := seedStore.Meta().HashSlot(sharedSlot)
	if err := shard.ImportSubscriberSequence(ctx, 9007199254741200); err != nil {
		t.Fatalf("ImportSubscriberSequence(): %v", err)
	}

	uids := make([]string, 0, 24)
	for i := 0; i < 8; i++ {
		uids = append(uids,
			fmt.Sprintf("z%d", i),
			fmt.Sprintf("mid-%02d", i),
			fmt.Sprintf("alpha-member-%04d", i),
		)
	}
	for _, chID := range []string{shortCh, longCh} {
		if err := shard.UpsertChannel(ctx, metadb.Channel{ChannelID: chID, ChannelType: 2}); err != nil {
			t.Fatalf("UpsertChannel(%q): %v", chID, err)
		}
		if err := shard.AddSubscribers(ctx, chID, 2, uids, 0); err != nil {
			t.Fatalf("AddSubscribers(%q): %v", chID, err)
		}
	}

	msgChannels := []string{"z1", "y2", "x3", "w4", "v5", "alpha-001", "beta-002", "gamma-003", "delta-004", "epsilon-005"}
	for idx, chID := range msgChannels {
		key := msgdb.ChannelKey(fmt.Sprintf("%s:2", chID))
		log, err := seedStore.Messages().Channel(key, msgdb.ChannelID{ID: chID, Type: 2})
		if err != nil {
			t.Fatalf("Channel(%q): %v", key, err)
		}
		if _, err := log.Append(ctx, []msgdb.Record{
			{ID: uint64(100 + idx), ClientMsgNo: fmt.Sprintf("spill-%d", idx), FromUID: "z0", Payload: []byte("body-" + chID), ServerTimestampMS: 3000 + int64(idx)},
		}, msgdb.AppendOptions{}); err != nil {
			_ = log.Close()
			t.Fatalf("Append(%q): %v", key, err)
		}
		if err := log.Close(); err != nil {
			t.Fatalf("Close(%q): %v", key, err)
		}
	}
	if err := seedStore.Close(); err != nil {
		t.Fatalf("Close seed store: %v", err)
	}

	readStore, err := inspect.OpenStore(inspect.Options{
		MetaPath:      seedOpts.MetaPath,
		MessagePath:   seedOpts.MessagePath,
		HashSlotCount: slots,
		DefaultLimit:  100,
		MaxLimit:      10000,
	})
	if err != nil {
		t.Fatalf("OpenStore(): %v", err)
	}
	defer readStore.Close()

	bundleRoot := filepath.Join(t.TempDir(), "bundle")
	stats, err := exportBundle(ctx, bundleRoot, readStore, ExportOptions{
		HashSlotCount:   slots,
		PageSize:        3,
		MessageFileRows: 4,
	}, exportSortLimits{maxBytes: 128, maxFanIn: 2})
	if err != nil {
		t.Fatalf("exportBundle(spill): %v", err)
	}
	if stats.SubscribersExported != int64(len(uids)*2) || stats.MessagesExported != int64(len(msgChannels)) {
		t.Fatalf("stats = %+v, want subscribers=%d messages=%d", stats, len(uids)*2, len(msgChannels))
	}
	if _, err := ValidateBundle(ctx, bundleRoot, ImportOptions{HashSlotCount: slots}); err != nil {
		t.Fatalf("ValidateBundle(spilled): %v", err)
	}

	target, targetOpts := openExportNodeStore(t, t.TempDir())
	if _, err := ImportBundle(ctx, bundleRoot, target, ImportOptions{
		HashSlotCount:       slots,
		RequireEmpty:        true,
		SubscriberBatchSize: 5,
		MessageBatchSize:    3,
	}); err != nil {
		t.Fatalf("ImportBundle(spilled): %v", err)
	}
	if err := target.Close(); err != nil {
		t.Fatalf("Close target store: %v", err)
	}
	dstStore, err := inspect.OpenStore(inspect.Options{
		MetaPath:      targetOpts.MetaPath,
		MessagePath:   targetOpts.MessagePath,
		HashSlotCount: slots,
		DefaultLimit:  100,
		MaxLimit:      10000,
	})
	if err != nil {
		t.Fatalf("OpenStore(target): %v", err)
	}
	defer dstStore.Close()

	report, err := VerifyStores(ctx, readStore, dstStore, VerifyOptions{HashSlotCount: slots, Mode: VerifyModeFull, PageSize: 3})
	if err != nil || !report.Equal {
		t.Fatalf("VerifyStores(full) equal=%v err=%v mismatches=%+v", report.Equal, err, report.Mismatches)
	}
}

func TestExportSorterSpillMultiPassCancelAndCleanup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("small dataset stays in memory without temp dir", func(t *testing.T) {
		sorter := newExportSorter(defaultExportSortLimits(), compareSubscriberRecord, subscriberRecordApproxBytes)
		defer func() { _ = sorter.Close() }()

		for _, uid := range []string{"u1", "new", "a"} {
			if err := sorter.Add(ctx, SubscriberRecord{HashSlot: 1, ChannelID: "g1", ChannelType: 2, UID: uid}); err != nil {
				t.Fatalf("Add(%q): %v", uid, err)
			}
		}
		if sorter.tmpDir != "" || len(sorter.runs) != 0 {
			t.Fatalf("unexpected spill tmpDir=%q runs=%d", sorter.tmpDir, len(sorter.runs))
		}
		var got []string
		if err := sorter.Drain(ctx, func(r SubscriberRecord) error {
			got = append(got, r.UID)
			return nil
		}); err != nil {
			t.Fatalf("Drain(): %v", err)
		}
		want := []string{"a", "new", "u1"}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("got=%v want=%v", got, want)
		}
	})

	t.Run("spill multi-pass merge cleans temp dir and preserves high-bit incarnation", func(t *testing.T) {
		sorter := newExportSorter(exportSortLimits{maxBytes: 120, maxFanIn: 2}, compareSubscriberRecord, subscriberRecordApproxBytes)
		inputs := []SubscriberRecord{
			{HashSlot: 3, ChannelID: "z1", ChannelType: 2, UID: "u2", Incarnation: 9007199254740995},
			{HashSlot: 3, ChannelID: "z1", ChannelType: 2, UID: "new", Incarnation: 9007199254740994},
			{HashSlot: 3, ChannelID: "alpha", ChannelType: 2, UID: "z", Incarnation: 12},
			{HashSlot: 3, ChannelID: "alpha", ChannelType: 2, UID: "a-long-uid", Incarnation: 11},
			{HashSlot: 3, ChannelID: "beta", ChannelType: 2, UID: "u1", Incarnation: 7},
			{HashSlot: 3, ChannelID: "beta", ChannelType: 2, UID: "m", Incarnation: 8},
			{HashSlot: 3, ChannelID: "gamma", ChannelType: 2, UID: "x", Incarnation: 9},
		}
		for _, rec := range inputs {
			if err := sorter.Add(ctx, rec); err != nil {
				t.Fatalf("Add(%+v): %v", rec, err)
			}
		}
		tmpDir := sorter.tmpDir
		if tmpDir == "" || len(sorter.runs) < 3 {
			t.Fatalf("expected multi-run spill, got tmpDir=%q runs=%d", tmpDir, len(sorter.runs))
		}
		var got []SubscriberRecord
		if err := sorter.Drain(ctx, func(r SubscriberRecord) error {
			got = append(got, r)
			return nil
		}); err != nil {
			t.Fatalf("Drain(): %v", err)
		}
		if err := sorter.Close(); err != nil {
			t.Fatalf("Close(): %v", err)
		}
		if _, err := os.Stat(tmpDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("temp dir %q still exists after Close: %v", tmpDir, err)
		}
		if len(got) != len(inputs) {
			t.Fatalf("len(got)=%d want=%d", len(got), len(inputs))
		}
		for i := 1; i < len(got); i++ {
			if compareSubscriberRecord(got[i-1], got[i]) > 0 {
				t.Fatalf("out of order at %d: prev=%+v cur=%+v", i, got[i-1], got[i])
			}
		}
		// Verify exact high-bit incarnation round-trip through JSONL spill files.
		found := false
		for _, rec := range got {
			if rec.ChannelID == "z1" && rec.UID == "u2" {
				found = true
				if rec.Incarnation != 9007199254740995 {
					t.Fatalf("incarnation=%d want 9007199254740995", rec.Incarnation)
				}
			}
		}
		if !found {
			t.Fatal("missing z1/u2 record after spill merge")
		}
	})

	t.Run("cancellation and visitor error clean up temp dir", func(t *testing.T) {
		sorter := newExportSorter(exportSortLimits{maxBytes: 100, maxFanIn: 2}, compareSubscriberRecord, subscriberRecordApproxBytes)
		for i := 0; i < 6; i++ {
			if err := sorter.Add(ctx, SubscriberRecord{HashSlot: 1, ChannelID: "g1", ChannelType: 2, UID: fmt.Sprintf("member-%d", i)}); err != nil {
				t.Fatalf("Add(): %v", err)
			}
		}
		tmpDir := sorter.tmpDir
		if tmpDir == "" {
			t.Fatal("expected spilled temp dir")
		}
		visitErr := errors.New("stop drain")
		if err := sorter.Drain(ctx, func(SubscriberRecord) error { return visitErr }); !errors.Is(err, visitErr) {
			t.Fatalf("Drain(visitorErr) = %v, want %v", err, visitErr)
		}
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		if err := sorter.Drain(canceledCtx, func(SubscriberRecord) error { return nil }); !errors.Is(err, context.Canceled) {
			t.Fatalf("Drain(canceled) = %v, want context.Canceled", err)
		}
		if err := sorter.Add(canceledCtx, SubscriberRecord{HashSlot: 1, ChannelID: "g1", ChannelType: 2, UID: "late"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("Add(canceled) = %v, want context.Canceled", err)
		}
		if err := sorter.Close(); err != nil {
			t.Fatalf("Close(): %v", err)
		}
		if _, err := os.Stat(tmpDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("temp dir %q still exists after error Close: %v", tmpDir, err)
		}
	})
}
