package proxy

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// TestSendPermissionInternOptContract defines failure modes for Hotspot 16
// Group 4 in pkg/slot/proxy before implementation:
//  1. Warm repeated UID and ChannelID strings in clonePermissionReadsInto hit
//     the bounded 2-hit intern table and incur 0 allocations.
//  2. Cold one-shot strings stay <= 1 allocation per batch and do not evict an
//     already-promoted warm string in the same hash bucket.
//  3. Oversized caller string backing buffers (e.g. 4 MiB) are strictly
//     detached on promotion and fallback so GC reclaims them immediately.
//  4. Concurrent cloning under -race preserves exact field parity.
func TestSendPermissionInternOptContract(t *testing.T) {
	t.Run("warm_zero_alloc_and_one_shot_protection", func(t *testing.T) {
		uid := "u-hot-perm-intern-001"
		chID := "g-hot-perm-intern-001"
		reads := []PermissionMetadataRead{
			{Kind: PermissionMetadataReadUserSendPolicy, UID: uid},
			{Kind: PermissionMetadataReadChannel, ChannelID: chID, ChannelType: 2},
			{Kind: PermissionMetadataReadSubscriberContains, ChannelID: chID, ChannelType: 2, UID: uid},
		}
		dst := make([]PermissionMetadataRead, len(reads))

		// Promote via 2-hit admission.
		clonePermissionReadsInto(dst, reads)
		clonePermissionReadsInto(dst, reads)

		// Interleave a cold one-shot channel that shares no repetition; must not evict hot entries.
		coldReads := []PermissionMetadataRead{
			{Kind: PermissionMetadataReadChannel, ChannelID: "g-cold-one-shot-never-seen-before", ChannelType: 2},
		}
		coldDst := make([]PermissionMetadataRead, 1)
		clonePermissionReadsInto(coldDst, coldReads)
		if coldDst[0].ChannelID != coldReads[0].ChannelID {
			t.Fatalf("cold parity mismatch: got=%q want=%q", coldDst[0].ChannelID, coldReads[0].ChannelID)
		}

		allocs := testing.AllocsPerRun(200, func() {
			clonePermissionReadsInto(dst, reads)
		})
		for i := range reads {
			if dst[i] != reads[i] {
				t.Fatalf("read[%d] mismatch: got=%+v want=%+v", i, dst[i], reads[i])
			}
		}
		if allocs != 0 {
			t.Fatalf("clonePermissionReadsInto(warm) allocs=%.1f, want 0", allocs)
		}
	})

	t.Run("derived_allowlist_denylist_ids_up_to_256_bytes_intern_zero_alloc_while_oversized_bypasses", func(t *testing.T) {
		// Realistic derived member-list channel IDs exceed 96 bytes whenever the
		// raw channel ID is >= 46 bytes (35-byte prefix + base64(channelID)).
		allowID := "__wk_internal_memberlist__/allow/2/dGhyZWUtbm9kZS1maXhlZC0yNTBjaC0wMDQwMDAtcXBzLXRob3VzYW5kLWdyb3Vwcy0yNDk"
		denyID := "__wk_internal_memberlist__/deny/2/dGhyZWUtbm9kZS1maXhlZC0yNTBjaC0wMDQwMDAtcXBzLXRob3VzYW5kLWdyb3Vwcy0yNDk"
		if len(allowID) <= 96 || len(allowID) > 256 || len(denyID) <= 96 || len(denyID) > 256 {
			t.Fatalf("test setup lengths out of expected (96, 256] range: allow=%d deny=%d", len(allowID), len(denyID))
		}
		uid := "bench004000-u0000999"
		reads := []PermissionMetadataRead{
			{Kind: PermissionMetadataReadSubscriberContains, ChannelID: denyID, ChannelType: 2, UID: uid},
			{Kind: PermissionMetadataReadSubscriberHasAny, ChannelID: allowID, ChannelType: 2},
			{Kind: PermissionMetadataReadSubscriberContains, ChannelID: allowID, ChannelType: 2, UID: uid},
		}
		dst := make([]PermissionMetadataRead, len(reads))
		// 2-hit admission.
		clonePermissionReadsInto(dst, reads)
		clonePermissionReadsInto(dst, reads)

		allocs := testing.AllocsPerRun(200, func() {
			clonePermissionReadsInto(dst, reads)
		})
		for i := range reads {
			if dst[i] != reads[i] {
				t.Fatalf("derived read[%d] mismatch: got=%+v want=%+v", i, dst[i], reads[i])
			}
		}
		if allocs != 0 {
			t.Fatalf("clonePermissionReadsInto(derived allow/deny >96B) allocs=%.1f, want 0", allocs)
		}

		// Oversized (>256B) strings must still bypass the intern table and detach cleanly.
		oversized := strings.Repeat("z", 300)
		if _, ok := internPermissionReadString(oversized); ok {
			t.Fatal("oversized (>256B) string was unexpectedly interned")
		}
		if _, ok := internPermissionReadString(oversized); ok {
			t.Fatal("oversized (>256B) string was unexpectedly interned on 2nd hit")
		}
	})

	t.Run("detaches_oversized_backing_buffers", func(t *testing.T) {
		const slabBytes = 4 << 20
		runtime.GC()
		runtime.GC()
		var before runtime.MemStats
		runtime.ReadMemStats(&before)

		retained := make([]PermissionMetadataRead, 0, 16)
		for i := 0; i < 8; i++ {
			big := strings.Repeat(fmt.Sprintf("%x", i), slabBytes)
			s := big[:24]
			src := []PermissionMetadataRead{{Kind: PermissionMetadataReadUserSendPolicy, UID: s}}
			dst := make([]PermissionMetadataRead, 1)
			// Promote twice so the intern table itself stores the detached copy.
			clonePermissionReadsInto(dst, src)
			clonePermissionReadsInto(dst, src)
			retained = append(retained, dst[0])
		}

		runtime.GC()
		runtime.GC()
		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		runtime.KeepAlive(retained)

		if int64(after.HeapAlloc)-int64(before.HeapAlloc) > 4<<20 {
			t.Fatalf("intern table or clone pinned oversized caller buffer: delta=%d bytes",
				int64(after.HeapAlloc)-int64(before.HeapAlloc))
		}
	})

	t.Run("concurrent_exact_parity", func(t *testing.T) {
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				uid := fmt.Sprintf("u-conc-%d", id)
				chID := fmt.Sprintf("g-conc-%d", id)
				longID := strings.Repeat("x", 128) + fmt.Sprintf("-%d", id)
				src := []PermissionMetadataRead{
					{Kind: PermissionMetadataReadUserSendPolicy, UID: uid},
					{Kind: PermissionMetadataReadChannel, ChannelID: chID, ChannelType: 2},
					{Kind: PermissionMetadataReadChannel, ChannelID: longID, ChannelType: 2},
				}
				dst := make([]PermissionMetadataRead, len(src))
				for i := 0; i < 128; i++ {
					clonePermissionReadsInto(dst, src)
					for j := range src {
						if dst[j] != src[j] {
							t.Errorf("g=%d i=%d j=%d mismatch got=%+v want=%+v", id, i, j, dst[j], src[j])
							return
						}
					}
				}
			}(g)
		}
		wg.Wait()
	})
}
