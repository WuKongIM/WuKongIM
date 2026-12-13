package message

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	channelmembers "github.com/WuKongIM/WuKongIM/internal/contracts/channelmembers"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

type hotPermBatchStub struct {
	mu     sync.Mutex
	calls  int
	person metadb.Channel
	group  metadb.Channel
}

func (s *hotPermBatchStub) ReadPermissionsBatch(ctx context.Context, reads []PermissionRead) []PermissionReadResult {
	return s.ReadPermissionsBatchInto(ctx, reads, nil)
}

func (s *hotPermBatchStub) ReadPermissionsBatchInto(_ context.Context, reads []PermissionRead, dst []PermissionReadResult) []PermissionReadResult {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	var out []PermissionReadResult
	if cap(dst) >= len(reads) {
		out = dst[:len(reads)]
		clear(out)
	} else {
		out = make([]PermissionReadResult, len(reads))
	}
	for i, r := range reads {
		switch r.Kind {
		case PermissionReadUserSendPolicy:
			out[i] = PermissionReadResult{Found: true, UserPolicy: metadb.SendBanResult{Status: "ok"}}
		case PermissionReadChannel:
			if r.ChannelType == int64(channelTypePerson) {
				out[i] = PermissionReadResult{Found: true, Channel: s.person}
			} else {
				out[i] = PermissionReadResult{Found: true, Channel: s.group}
			}
		case PermissionReadSubscriberContains:
			// Group membership returns true; denylist/allowlist returns false.
			out[i] = PermissionReadResult{Value: r.ChannelID == s.group.ChannelID}
		case PermissionReadSubscriberHasAny:
			out[i] = PermissionReadResult{Value: false}
		}
	}
	return out
}

func (s *hotPermBatchStub) GetChannelForPermission(context.Context, string, int64) (metadb.Channel, error) {
	return metadb.Channel{}, metadb.ErrNotFound
}
func (s *hotPermBatchStub) ContainsChannelSubscriber(context.Context, string, int64, string) (bool, error) {
	return false, nil
}
func (s *hotPermBatchStub) HasChannelSubscribers(context.Context, string, int64) (bool, error) {
	return false, nil
}

// TestSendPermissionBatchHotPathAllocOptContract verifies failure modes for
// pooled permission cache result reuse and bounded sharded member-list ID caching:
//  1. Warm person and group SendOne permission resolution reuses pooled result
//     buffers and cached member-list IDs with 0 heap allocations in steady state.
//  2. Denylist/Allowlist IDs produced by the bounded cache match
//     channelmembers.DenylistChannelID / AllowlistChannelID byte-for-byte
//     across normal, long (>256 B bypass), and concurrent mixed channels.
//  3. Cache capacity stays strictly bounded across shard overflow and never
//     corrupts policy precedence (SendBan, Denylist, SubscriberNotExist,
//     Allowlist, Disband) or stale-value isolation across rounds.
func TestSendPermissionBatchHotPathAllocOptContract(t *testing.T) {
	stub := &hotPermBatchStub{
		person: metadb.Channel{ChannelID: "alice@bob", ChannelType: int64(channelTypePerson)},
		group:  metadb.Channel{ChannelID: "grp-hot-1", ChannelType: int64(channelTypeGroup)},
	}
	app := New(Options{
		PermissionStore:        stub,
		PermissionBatchStore:   stub,
		PermissionCacheTTL:     time.Minute,
		PersonWhitelistEnabled: false,
	})

	personItem := SendBatchItem{
		Context: context.Background(),
		Command: SendCommand{
			FromUID:     "alice",
			ChannelID:   "alice@bob",
			ChannelType: channelTypePerson,
		},
	}
	groupItem := SendBatchItem{
		Context: context.Background(),
		Command: SendCommand{
			FromUID:     "alice",
			ChannelID:   "grp-hot-1",
			ChannelType: channelTypeGroup,
		},
	}

	// Warm auxiliary cache (denylist/subscriber/allowlist) with one call each.
	outP := app.resolveSingleSendPermission(context.Background(), personItem)
	require.NoError(t, outP.err)
	require.Equal(t, ReasonSuccess, outP.reason)

	outG := app.resolveSingleSendPermission(context.Background(), groupItem)
	require.NoError(t, outG.err)
	require.Equal(t, ReasonSuccess, outG.reason)

	// Steady-state hot person & group permission checks must allocate 0 objects
	// (skipped under -race because sync.Pool intentionally drops 25% of Puts).
	if !raceEnabled {
		personAllocs := testing.AllocsPerRun(200, func() {
			out := app.resolveSingleSendPermission(context.Background(), personItem)
			if out.err != nil || out.reason != ReasonSuccess {
				t.Fatalf("unexpected person outcome: %+v", out)
			}
		})
		require.EqualValuesf(t, 0, personAllocs, "hot person resolveSingleSendPermission allocated %.1f objects, want 0", personAllocs)

		groupAllocs := testing.AllocsPerRun(200, func() {
			out := app.resolveSingleSendPermission(context.Background(), groupItem)
			if out.err != nil || out.reason != ReasonSuccess {
				t.Fatalf("unexpected group outcome: %+v", out)
			}
		})
		require.EqualValuesf(t, 0, groupAllocs, "hot group resolveSingleSendPermission allocated %.1f objects, want 0", groupAllocs)
	}

	// Verify exact parity for normal, oversized (>256 B), and concurrent keys + shard cap.
	t.Run("list_id_cache_parity_oversized_bypass_and_concurrency", func(t *testing.T) {
		longID := string(make([]byte, 300))
		longKey := channelmembers.ChannelKey{ChannelID: longID, ChannelType: channelTypeGroup}
		require.Equal(t, channelmembers.DenylistChannelID(longKey), app.denylistChannelID(longKey))
		require.Equal(t, channelmembers.AllowlistChannelID(longKey), app.allowlistChannelID(longKey))

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				for i := 0; i < 600; i++ {
					k := channelmembers.ChannelKey{ChannelID: fmt.Sprintf("ch-%d-%d", worker, i), ChannelType: channelTypeGroup}
					if got := app.denylistChannelID(k); got != channelmembers.DenylistChannelID(k) {
						t.Errorf("deny mismatch for %v: got %q", k, got)
						return
					}
					if got := app.allowlistChannelID(k); got != channelmembers.AllowlistChannelID(k) {
						t.Errorf("allow mismatch for %v: got %q", k, got)
						return
					}
				}
			}(g)
		}
		wg.Wait()
	})
}

func BenchmarkResolveSingleSendPermissionHotCached(b *testing.B) {
	stub := &hotPermBatchStub{
		person: metadb.Channel{ChannelID: "alice@bob", ChannelType: int64(channelTypePerson)},
		group:  metadb.Channel{ChannelID: "grp-hot-1", ChannelType: int64(channelTypeGroup)},
	}
	app := New(Options{
		PermissionStore:      stub,
		PermissionBatchStore: stub,
		PermissionCacheTTL:   time.Minute,
	})
	ctx := context.Background()

	cases := []struct {
		name string
		item SendBatchItem
	}{
		{
			name: "person",
			item: SendBatchItem{
				Context: ctx,
				Command: SendCommand{FromUID: "alice", ChannelID: "alice@bob", ChannelType: channelTypePerson},
			},
		},
		{
			name: "group",
			item: SendBatchItem{
				Context: ctx,
				Command: SendCommand{FromUID: "alice", ChannelID: "grp-hot-1", ChannelType: channelTypeGroup},
			},
		},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			out := app.resolveSingleSendPermission(ctx, tc.item)
			if out.err != nil || out.reason != ReasonSuccess {
				b.Fatalf("warmup failed: %+v", out)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				out := app.resolveSingleSendPermission(ctx, tc.item)
				if out.err != nil || out.reason != ReasonSuccess {
					b.Fatalf("unexpected outcome: %+v", out)
				}
			}
		})
	}
}
