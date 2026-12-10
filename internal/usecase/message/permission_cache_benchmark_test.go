package message

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

type stubPermBatchReader struct {
	calls atomic.Int64
}

func (s *stubPermBatchReader) ReadPermissionsBatch(_ context.Context, reads []PermissionRead) []PermissionReadResult {
	s.calls.Add(1)
	out := make([]PermissionReadResult, len(reads))
	for i, q := range reads {
		switch q.Kind {
		case PermissionReadUserSendPolicy:
			out[i] = PermissionReadResult{Found: true, UserPolicy: metadb.SendBanResult{Status: "ok"}}
		case PermissionReadChannel:
			out[i] = PermissionReadResult{Found: true, Channel: metadb.Channel{ChannelID: q.ChannelID, ChannelType: q.ChannelType}}
		case PermissionReadSubscriberContains:
			out[i] = PermissionReadResult{Value: true}
		case PermissionReadSubscriberHasAny:
			out[i] = PermissionReadResult{Value: false}
		}
	}
	return out
}

type noopPermStore struct{}

func (noopPermStore) GetChannelForPermission(_ context.Context, _ string, _ int64) (metadb.Channel, error) {
	return metadb.Channel{}, nil
}
func (noopPermStore) ContainsChannelSubscriber(_ context.Context, _ string, _ int64, _ string) (bool, error) {
	return true, nil
}
func (noopPermStore) HasChannelSubscribers(_ context.Context, _ string, _ int64) (bool, error) {
	return false, nil
}

func TestPermissionCacheConcurrentReadWriteAndRestoreInvalidation(t *testing.T) {
	nowUnix := atomic.Int64{}
	nowUnix.Store(1_000)
	base := &stubPermBatchReader{}
	cache := newPermissionCache(noopPermStore{}, 5*time.Second, func() time.Time {
		return time.Unix(nowUnix.Load(), 0)
	}).(*permissionCache)

	app := &App{
		permissions:     cache,
		permissionBatch: base,
	}

	reads := make([]PermissionRead, 0, 64)
	for i := 0; i < 16; i++ {
		cid := "group-" + strconv.Itoa(i)
		uid := "user-" + strconv.Itoa(i)
		reads = append(reads,
			PermissionRead{Kind: PermissionReadUserSendPolicy, UID: uid},
			PermissionRead{Kind: PermissionReadChannel, ChannelID: cid, ChannelType: 2},
			PermissionRead{Kind: PermissionReadSubscriberContains, ChannelID: cid, ChannelType: 2, UID: uid},
			PermissionRead{Kind: PermissionReadSubscriberHasAny, ChannelID: cid, ChannelType: 2},
		)
	}

	// Warm cache.
	got := app.readPermissionFacts(context.Background(), reads)
	if len(got) != len(reads) {
		t.Fatalf("warm len = %d, want %d", len(got), len(reads))
	}

	// Concurrent reads + restore resets must remain race-free and accurate.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for r := 0; r < 64; r++ {
				if id == 0 && r%16 == 0 {
					cache.resetAfterRestore()
				}
				res := app.readPermissionFacts(context.Background(), reads)
				if len(res) != len(reads) {
					t.Errorf("len(res) = %d, want %d", len(res), len(reads))
					return
				}
			}
		}(g)
	}
	wg.Wait()

	// Expire entries past TTL and ensure cache misses refill cleanly.
	nowUnix.Store(1_010)
	beforeCalls := base.calls.Load()
	res := app.readPermissionFacts(context.Background(), reads)
	if len(res) != len(reads) {
		t.Fatalf("post-TTL len = %d, want %d", len(res), len(reads))
	}
	if base.calls.Load() <= beforeCalls {
		t.Fatalf("expected batch reload after TTL expiry")
	}
}

func BenchmarkPermissionCacheBatchReadParallel(b *testing.B) {
	now := time.Unix(1_000, 0)
	base := &stubPermBatchReader{}
	cache := newPermissionCache(noopPermStore{}, time.Hour, func() time.Time { return now }).(*permissionCache)
	app := &App{
		permissions:     cache,
		permissionBatch: base,
	}

	reads := make([]PermissionRead, 0, 128)
	for i := 0; i < 32; i++ {
		cid := "group-" + strconv.Itoa(i)
		uid := "user-" + strconv.Itoa(i)
		reads = append(reads,
			PermissionRead{Kind: PermissionReadUserSendPolicy, UID: uid},
			PermissionRead{Kind: PermissionReadChannel, ChannelID: cid, ChannelType: 2},
			PermissionRead{Kind: PermissionReadSubscriberContains, ChannelID: cid, ChannelType: 2, UID: uid},
			PermissionRead{Kind: PermissionReadSubscriberHasAny, ChannelID: cid, ChannelType: 2},
		)
	}
	// Warm the contains/hasAny cache entries.
	_ = app.readPermissionFacts(context.Background(), reads)

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		ctx := context.Background()
		for pb.Next() {
			res := app.readPermissionFacts(ctx, reads)
			if len(res) != len(reads) {
				b.Fatalf("len(res) = %d, want %d", len(res), len(reads))
			}
		}
	})
}
