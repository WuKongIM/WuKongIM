package message

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

func TestChannelWarmReacquireStrictTwoAllocBudget(t *testing.T) {
	store := openTestMessageStore(t)
	defer store.close(t)
	id := ChannelID{ID: "conversation-qps-cohort-0-channel-100", Type: 2}
	key := ChannelKey("2:" + id.ID)
	lease := mustAcquireChannel(t, store.db, key, id)
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	allocations := testing.AllocsPerRun(100, func() {
		lease, err := store.db.Channel(key, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := lease.Close(); err != nil {
			t.Fatal(err)
		}
	})
	// Intrusive warm LRU plus warm-node reuse leaves only the contractually
	// fresh mutable channelEntry and independently closable ChannelLog lease.
	if allocations > 2 {
		t.Fatalf("warm reacquisition allocated %.0f objects, want at most 2", allocations)
	}
}

func TestPersistedViewWarmActiveFallbackLifecycleAndRace(t *testing.T) {
	store := openTestMessageStore(t)
	defer store.close(t)
	ctx := context.Background()
	id := ChannelID{ID: "persisted-view-chan", Type: 2}
	key := ChannelKey("2:" + id.ID)
	keyBytes := []byte(key)

	// 1. Cold channel misses without acquiring a lease.
	before := store.db.ChannelEntryMetricsSnapshot()
	if view, ok, err := store.db.TryOpenPersistedViewBytes(keyBytes, id); err != nil || ok || view.active {
		t.Fatalf("cold TryOpenPersistedViewBytes() = (%+v, %v, %v), want miss", view, ok, err)
	}
	if after := store.db.ChannelEntryMetricsSnapshot(); after != before {
		t.Fatalf("cold miss mutated registry metrics: before=%+v after=%+v", before, after)
	}

	// 2. Append two ordinary messages and warm LEO, retention, and ordinary-index proof.
	lease := mustAcquireChannel(t, store.db, key, id)
	records := []Record{
		{ID: 101, FromUID: "alice", ClientMsgNo: "c1", ServerTimestampMS: 1000, Payload: []byte("hello-1")},
		{ID: 102, FromUID: "bob", ClientMsgNo: "c2", ServerTimestampMS: 2000, Payload: []byte("hello-2")},
	}
	if _, err := lease.Append(ctx, records, AppendOptions{Mode: AppendStrict}); err != nil {
		t.Fatalf("Append(): %v", err)
	}
	if _, _, err := lease.LoadRetentionState(ctx); err != nil {
		t.Fatalf("LoadRetentionState(): %v", err)
	}
	if count, err := lease.CountOrdinaryMessages(ctx, 0, 2); err != nil || count != 2 {
		t.Fatalf("CountOrdinaryMessages() = (%d, %v), want (2, nil)", count, err)
	}

	// 3. Active channel hits directly and rejects identity conflict.
	if _, _, err := store.db.TryOpenPersistedViewBytes(keyBytes, ChannelID{ID: "wrong", Type: 2}); !errors.Is(err, dberrors.ErrConflict) {
		t.Fatalf("active identity mismatch err = %v, want ErrConflict", err)
	}
	activeView, ok, err := store.db.TryOpenPersistedViewBytes(keyBytes, id)
	if err != nil || !ok {
		t.Fatalf("active TryOpenPersistedViewBytes() = (%v, %v), want hit", ok, err)
	}
	if activeView.LEO() != 2 {
		t.Fatalf("activeView.LEO() = %d, want 2", activeView.LEO())
	}
	if seq, found, err := activeView.GetLastSenderMessageSeq(ctx, "alice", 2); err != nil || !found || seq != 1 {
		t.Fatalf("activeView.GetLastSenderMessageSeq(alice) = (%d, %v, %v), want (1, true, nil)", seq, found, err)
	}
	if count, err := activeView.CountOrdinaryMessages(ctx, 1, 2); err != nil || count != 1 {
		t.Fatalf("activeView.CountOrdinaryMessages(1,2) = (%d, %v), want (1, nil)", count, err)
	}
	msg, found, err := activeView.ReadLastOrdinaryMessage(ctx, 2, 1, 1<<20)
	if err != nil || !found || msg.MessageSeq != 2 || !bytes.Equal(msg.Payload, []byte("hello-2")) {
		t.Fatalf("activeView.ReadLastOrdinaryMessage() = (%+v, %v, %v), want seq=2 payload=hello-2", msg, found, err)
	}
	// Mutating caller-owned payload must not affect subsequent reads.
	msg.Payload[0] ^= 0xff
	activeView.Close()

	// 4. Close lease -> warm cache hit with zero registry churn and zero view-open allocs.
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	before = store.db.ChannelEntryMetricsSnapshot()
	warmView, ok, err := store.db.TryOpenPersistedViewBytes(keyBytes, id)
	if err != nil || !ok {
		t.Fatalf("warm TryOpenPersistedViewBytes() = (%v, %v), want hit", ok, err)
	}
	msg2, found, err := warmView.ReadLastOrdinaryMessage(ctx, 2, 1, 1<<20)
	if err != nil || !found || msg2.MessageSeq != 2 || !bytes.Equal(msg2.Payload, []byte("hello-2")) {
		t.Fatalf("warmView.ReadLastOrdinaryMessage() = (%+v, %v, %v), want seq=2 payload=hello-2", msg2, found, err)
	}
	warmView.Close()
	if after := store.db.ChannelEntryMetricsSnapshot(); after != before {
		t.Fatalf("warm persisted view mutated registry metrics: before=%+v after=%+v", before, after)
	}

	openAllocs := testing.AllocsPerRun(100, func() {
		v, hit, openErr := store.db.TryOpenPersistedViewBytes(keyBytes, id)
		if openErr != nil || !hit {
			t.Fatalf("warm TryOpenPersistedViewBytes() = (%v, %v)", hit, openErr)
		}
		if v.LEO() != 2 {
			t.Fatalf("LEO = %d", v.LEO())
		}
		v.Close()
	})
	if openAllocs != 0 {
		t.Fatalf("TryOpenPersistedViewBytes+Close allocated %.0f objects, want 0", openAllocs)
	}

	// 5. Retention mutation invalidates cached retention generation until re-warmed.
	lease = mustAcquireChannel(t, store.db, key, id)
	if err := lease.StoreRetentionState(ctx, RetentionState{LocalRetentionThroughSeq: 1, RetainedMaxSeq: 2}); err != nil {
		t.Fatalf("StoreRetentionState(): %v", err)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.db.TryOpenPersistedViewBytes(keyBytes, id); err != nil || ok {
		t.Fatalf("after StoreRetentionState TryOpenPersistedViewBytes() = (%v, %v), want miss", ok, err)
	}
	// Re-warm retention state.
	lease = mustAcquireChannel(t, store.db, key, id)
	if ret, present, err := lease.LoadRetentionState(ctx); err != nil || !present || ret.LocalRetentionThroughSeq != 1 {
		t.Fatalf("LoadRetentionState() = (%+v, %v, %v)", ret, present, err)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	warmView, ok, err = store.db.TryOpenPersistedViewBytes(keyBytes, id)
	if err != nil || !ok {
		t.Fatalf("re-warmed TryOpenPersistedViewBytes() = (%v, %v), want hit", ok, err)
	}
	if ret, present := warmView.RetentionState(); !present || ret.LocalRetentionThroughSeq != 1 {
		t.Fatalf("warmView.RetentionState() = (%+v, %v), want through=1", ret, present)
	}
	warmView.Close()

	// 6. Appending a SyncOnce record invalidates ordinaryIndexProof so persisted view falls back.
	lease = mustAcquireChannel(t, store.db, key, id)
	appendBadgeRows(t, lease, 3, false, true)
	if _, ok, err := store.db.TryOpenPersistedViewBytes(keyBytes, id); err != nil || ok {
		t.Fatalf("SyncOnce channel TryOpenPersistedViewBytes() = (%v, %v), want fallback miss", ok, err)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}

	// 7. Identity mismatch on warm entry evicts stale warm state and misses.
	id2 := ChannelID{ID: "warm-id-mismatch", Type: 2}
	key2 := ChannelKey("2:" + id2.ID)
	l2 := mustAcquireChannel(t, store.db, key2, id2)
	if _, err := l2.LEO(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := l2.LoadRetentionState(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l2.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.db.TryOpenPersistedViewBytes([]byte(key2), ChannelID{ID: "different", Type: 2}); err != nil || ok {
		t.Fatalf("warm identity mismatch = (%v, %v), want (false, nil)", ok, err)
	}

	// 8. Concurrent read/write stress under -race.
	idRace := ChannelID{ID: "persisted-race", Type: 2}
	keyRace := ChannelKey("2:" + idRace.ID)
	lRace := mustAcquireChannel(t, store.db, keyRace, idRace)
	if _, err := lRace.Append(ctx, []Record{{ID: 500, FromUID: "u1", ClientMsgNo: "r0", ServerTimestampMS: 1, Payload: []byte("init")}}, AppendOptions{Mode: AppendStrict}); err != nil {
		t.Fatal(err)
	}
	_, _, _ = lRace.LoadRetentionState(ctx)
	_, _ = lRace.CountOrdinaryMessages(ctx, 0, 1)
	_ = lRace.Close()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			l, err := store.db.Channel(keyRace, idRace)
			if err != nil {
				return
			}
			_, _ = l.Append(ctx, []Record{{ID: uint64(600 + i), FromUID: "u1", ClientMsgNo: "rw" + string(rune('a'+i%26)) + string(rune('0'+i/26)), ServerTimestampMS: int64(10 + i), Payload: []byte("msg")}}, AppendOptions{Mode: AppendStrict})
			_, _, _ = l.LoadRetentionState(ctx)
			_ = l.Close()
		}
	}()
	go func() {
		defer wg.Done()
		kb := []byte(keyRace)
		for i := 0; i < 120; i++ {
			v, hit, err := store.db.TryOpenPersistedViewBytes(kb, idRace)
			if err != nil {
				t.Errorf("concurrent TryOpenPersistedViewBytes: %v", err)
				return
			}
			if !hit {
				continue
			}
			leo := v.LEO()
			if leo > 0 {
				_, _, _ = v.GetLastSenderMessageSeq(ctx, "u1", leo)
				_, _ = v.CountOrdinaryMessages(ctx, 0, leo)
				_, _, _ = v.ReadLastOrdinaryMessage(ctx, leo, 1, 1<<20)
			}
			v.Close()
		}
	}()
	wg.Wait()

	// 9. Open PersistedChannelView blocks db.Close() until released, and closed DB rejects new views.
	idDrain := ChannelID{ID: "persisted-drain", Type: 2}
	keyDrain := ChannelKey("2:" + idDrain.ID)
	lDrain := mustAcquireChannel(t, store.db, keyDrain, idDrain)
	_, _ = lDrain.LEO(ctx)
	_, _, _ = lDrain.LoadRetentionState(ctx)
	_ = lDrain.Close()
	drainView, ok, err := store.db.TryOpenPersistedViewBytes([]byte(keyDrain), idDrain)
	if err != nil || !ok {
		t.Fatalf("drainView open = (%v, %v), want hit", ok, err)
	}
	closeDone := make(chan error, 1)
	go func() { closeDone <- store.db.Close() }()
	select {
	case err := <-closeDone:
		t.Fatalf("Close() finished while PersistedChannelView was still open: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	drainView.Close()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close() error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close() did not unblock after PersistedChannelView.Close()")
	}
	if _, _, err := store.db.TryOpenPersistedViewBytes([]byte(keyDrain), idDrain); !errors.Is(err, dberrors.ErrClosed) {
		t.Fatalf("closed TryOpenPersistedViewBytes() = %v, want ErrClosed", err)
	}
}

func BenchmarkPersistedViewHeadRead(b *testing.B) {
	eng, err := engine.Open(b.TempDir(), engine.Options{DisableSync: true})
	if err != nil {
		b.Fatal(err)
	}
	db := NewDB(eng)
	defer db.Close()
	ctx := context.Background()
	id := ChannelID{ID: "conversation-qps-cohort-0-channel-100", Type: 2}
	key := ChannelKey("2:" + id.ID)
	keyBytes := []byte(key)
	l, err := db.Channel(key, id)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := l.Append(ctx, []Record{
		{ID: 1, FromUID: "u1", ClientMsgNo: "c1", ServerTimestampMS: 1000, Payload: []byte(`{"type":1,"content":"hello world conversation preview"}`)},
		{ID: 2, FromUID: "u2", ClientMsgNo: "c2", ServerTimestampMS: 2000, Payload: []byte(`{"type":1,"content":"latest message payload for benchmark"}`)},
	}, AppendOptions{Mode: AppendStrict}); err != nil {
		b.Fatal(err)
	}
	if _, _, err := l.LoadRetentionState(ctx); err != nil {
		b.Fatal(err)
	}
	if _, err := l.CountOrdinaryMessages(ctx, 0, 2); err != nil {
		b.Fatal(err)
	}
	if err := l.Close(); err != nil {
		b.Fatal(err)
	}

	b.Run("Lease", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			lease, err := db.Channel(key, id)
			if err != nil {
				b.Fatal(err)
			}
			leo, err := lease.LEO(ctx)
			if err != nil {
				b.Fatal(err)
			}
			_, _, err = lease.LoadRetentionState(ctx)
			if err != nil {
				b.Fatal(err)
			}
			_, _, err = lease.GetLastSenderMessageSeq(ctx, "u1", leo)
			if err != nil {
				b.Fatal(err)
			}
			_, err = lease.CountOrdinaryMessages(ctx, 1, leo)
			if err != nil {
				b.Fatal(err)
			}
			_, err = lease.ReadReverse(ctx, leo, ReadOptions{Limit: 1, MaxBytes: 1 << 20})
			if err != nil {
				b.Fatal(err)
			}
			if err := lease.Close(); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("PersistedView", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			v, ok, err := db.TryOpenPersistedViewBytes(keyBytes, id)
			if err != nil || !ok {
				b.Fatalf("TryOpenPersistedViewBytes() = (%v, %v)", ok, err)
			}
			leo := v.LEO()
			_, _ = v.RetentionState()
			_, _, err = v.GetLastSenderMessageSeq(ctx, "u1", leo)
			if err != nil {
				b.Fatal(err)
			}
			_, err = v.CountOrdinaryMessages(ctx, 1, leo)
			if err != nil {
				b.Fatal(err)
			}
			_, _, err = v.ReadLastOrdinaryMessage(ctx, leo, 1, 1<<20)
			if err != nil {
				b.Fatal(err)
			}
			v.Close()
		}
	})
}
