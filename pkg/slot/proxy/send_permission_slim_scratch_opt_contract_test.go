package proxy

import (
	"context"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

type flakyOnceSendPermCluster struct {
	*sendPermissionTestCluster
	failIdx   int
	failedOne atomic.Bool
}

func (c *flakyOnceSendPermCluster) SendPermissionRoutesInto(dst []SendPermissionRoute, keys []string) []SendPermissionRoute {
	out := dst[:0]
	for i, k := range keys {
		hs := c.HashSlotForKey(k)
		slot := c.SlotForKey(k)
		if i == c.failIdx && c.failedOne.CompareAndSwap(false, true) {
			out = append(out, SendPermissionRoute{
				HashSlot: hs,
				Err:      ErrReadStaleRoute,
			})
			continue
		}
		out = append(out, SendPermissionRoute{
			HashSlot:            hs,
			LocalAuthorityEpoch: 1,
			Fence: SendPermissionFence{
				SlotID:       uint64(slot),
				LeaderNodeID: uint64(c.node),
				LeaderTerm:   1,
				ConfigEpoch:  1,
			},
		})
	}
	return out
}

func (c *flakyOnceSendPermCluster) SendPermissionRoutes(keys []string) []SendPermissionRoute {
	return c.SendPermissionRoutesInto(make([]SendPermissionRoute, 0, len(keys)), keys)
}

// TestSendPermissionSlimScratchAndPow2SlotServeOptContract enforces Round 26
// memory and allocation contracts across pkg/slot/proxy send-permission hot paths:
//  1. readSendPermissionMetadataProgressInto with completed != nil tracks only
//     per-item errors (sc.errs []error, 16B/item) without allocating a duplicate
//     ~450B/item []PermissionMetadataReadResult scratch slice (cap(sc.results) == 0),
//     while preserving exact single-publication and stale-route retry behavior.
//  2. readSendPermissionSlotInto grows sc.allKeys, sc.flatReads, sc.facts (passed
//     to ReadPermissionSnapshotInto), and reply values to power-of-2 capacities so
//     stepping single-Slot group sizes from 17 to 32 allocates 0 new backing arrays.
//  3. decodeSendPermissionReplyBinaryInto pre-grows valuesBuf to power-of-2
//     capacities instead of element-by-element append ladders and keeps all
//     decoded group Results slices backed by the returned valuesBuf array.
//  4. newSendPermCohortRunScratch defers map/slice allocation to borrowSendPermCohortRunScratch
//     at the requested power-of-2 inputCap so a 96-read cohort performs 0 map rehashes.
func TestSendPermissionSlimScratchAndPow2SlotServeOptContract(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	seedCluster := &sendPermissionTestCluster{node: 2}
	wb := db.NewWriteBatch()
	for i := 0; i < 64; i++ {
		uid := "u-" + strconv.Itoa(i)
		_, err = wb.ApplySendBan(seedCluster.HashSlotForKey(uid), metadb.SendBanMutation{UID: uid, SendBan: int64(i % 2)})
		require.NoError(t, err)
	}
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())

	t.Run("callback_mode_skips_results_slice_and_preserves_stale_retry", func(t *testing.T) {
		flaky := &flakyOnceSendPermCluster{
			sendPermissionTestCluster: &sendPermissionTestCluster{node: 2},
			failIdx:                   5,
		}
		store := New(flaky, db)
		defer store.CloseSendPermissionReads()

		reads := make([]PermissionMetadataRead, 20)
		for i := range reads {
			reads[i] = PermissionMetadataRead{
				Kind: PermissionMetadataReadUserSendPolicy,
				UID:  "u-" + strconv.Itoa(i),
			}
		}
		// Include one invalid read to verify immediate error publication without retry.
		reads[19] = PermissionMetadataRead{Kind: PermissionMetadataReadUserSendPolicy, UID: ""}

		var calls [20]int
		var got [20]PermissionMetadataReadResult
		ret := store.readSendPermissionMetadataProgressInto(context.Background(), reads, nil, func(idx int, res PermissionMetadataReadResult) {
			calls[idx]++
			got[idx] = res
		})
		require.Nil(t, ret)
		for i := 0; i < 19; i++ {
			require.Equal(t, 1, calls[i], "index %d must publish exactly once", i)
			require.NoError(t, got[i].Err)
			require.Equal(t, int64(i%2), got[i].UserPolicy.SendBan)
		}
		require.Equal(t, 1, calls[19])
		require.ErrorIs(t, got[19].Err, metadb.ErrInvalidArgument)

		store.permissionRouteScratchMu.Lock()
		require.Len(t, store.permissionRouteScratchFree, 1)
		sc := store.permissionRouteScratchFree[0]
		resultsCap := cap(sc.results)
		publishedCap := cap(sc.published)
		store.permissionRouteScratchMu.Unlock()

		require.Equal(t, 0, resultsCap, "callback mode must not allocate ~450B/item sc.results slice")
		require.GreaterOrEqual(t, publishedCap, 32)
	})

	t.Run("single_slot_serve_pow2_growth_eliminates_plus_one_reallocations", func(t *testing.T) {
		baseCluster := &sendPermissionTestCluster{node: 2}
		store := New(baseCluster, db)
		defer store.CloseSendPermissionReads()

		// Drain serve scratch freelist so we deterministically observe one scratch instance.
		var drained []*sendPermServeScratch
		for i := 0; i < sendPermScratchFreelistSlots; i++ {
			drained = append(drained, borrowSendPermServeScratch())
		}
		for _, d := range drained {
			releaseSendPermServeScratch(d)
		}

		allGroupReads := make([]sendPermissionRead, 32)
		for i := range allGroupReads {
			uid := "u-" + strconv.Itoa(i)
			allGroupReads[i] = sendPermissionRead{
				Index:    i,
				HashSlot: baseCluster.HashSlotForKey(uid),
				Read: PermissionMetadataRead{
					Kind: PermissionMetadataReadUserSendPolicy,
					UID:  uid,
				},
			}
		}
		slotID := baseCluster.SlotForKey("u-0")
		fence := SendPermissionFence{
			SlotID:       uint64(slotID),
			LeaderNodeID: 2,
			LeaderTerm:   1,
			ConfigEpoch:  1,
		}

		replySc := borrowSendPermReplyDecodeScratch()
		defer releaseSendPermReplyDecodeScratch(replySc)

		// Step 17 (> 16) must immediately jump sc.facts, sc.allKeys, sc.flatReads, and replySc.values to cap >= 32.
		grp17 := sendPermissionGroup{Fence: fence, Reads: allGroupReads[:17]}
		rep17, vals17 := store.readSendPermissionSlotInto(context.Background(), grp17, replySc.values[:0])
		replySc.values = vals17
		require.Equal(t, "ok", rep17.Status)
		require.Len(t, rep17.Results, 17)
		require.GreaterOrEqual(t, cap(replySc.values), 32, "single-Slot reply values must grow to pow2 >= 32 on 17 reads")

		serveSc := borrowSendPermServeScratch()
		factsCap17 := cap(serveSc.facts)
		keysCap17 := cap(serveSc.allKeys)
		flatCap17 := cap(serveSc.flatReads)
		require.GreaterOrEqual(t, factsCap17, 32, "serveSc.facts must grow to pow2 >= 32 on 17 reads so ReadPermissionSnapshotInto does not allocate exact sizes")
		require.GreaterOrEqual(t, keysCap17, 32)
		require.GreaterOrEqual(t, flatCap17, 32)
		factsElem0 := &serveSc.facts[:1][0]
		valsElem0 := &replySc.values[:1][0]
		releaseSendPermServeScratch(serveSc)

		// Stepping 18..32 must reuse the exact same facts & values backing arrays with 0 reallocations.
		for n := 18; n <= 32; n++ {
			grpN := sendPermissionGroup{Fence: fence, Reads: allGroupReads[:n]}
			repN, valsN := store.readSendPermissionSlotInto(context.Background(), grpN, replySc.values[:0])
			replySc.values = valsN
			require.Equal(t, "ok", repN.Status)
			require.Len(t, repN.Results, n)
			require.Same(t, valsElem0, &replySc.values[:1][0], "values backing array reallocated at n=%d", n)
		}
		serveScAfter := borrowSendPermServeScratch()
		factsElem0After := &serveScAfter.facts[:1][0]
		releaseSendPermServeScratch(serveScAfter)
		require.Same(t, factsElem0, factsElem0After, "serveSc.facts backing array reallocated while stepping 18..32")
	})

	t.Run("binary_reply_decode_presizes_values_and_keeps_single_backing_array", func(t *testing.T) {
		orig := sendPermissionReply{
			Format: 1,
			Groups: make([]sendPermissionGroupReply, 4),
		}
		idx := 0
		for gi := 0; gi < 4; gi++ {
			vals := make([]sendPermissionValue, 10)
			for vi := 0; vi < 10; vi++ {
				vals[vi] = sendPermissionValue{
					Kind:  PermissionMetadataReadUserSendPolicy,
					Index: idx,
					Fact: metadb.PermissionFact{
						Found:      true,
						UserPolicy: metadb.SendBanResult{Status: "ok", SendBan: int64(idx % 2), Version: uint64(idx + 1)},
					},
				}
				idx++
			}
			orig.Groups[gi] = sendPermissionGroupReply{
				Fence:   SendPermissionFence{SlotID: uint64(multiraft.SlotID(gi + 1)), LeaderNodeID: 2, LeaderTerm: 1, ConfigEpoch: 1},
				Status:  "ok",
				Results: vals,
			}
		}
		raw, err := encodeSendPermissionReplyBinary(orig)
		require.NoError(t, err)

		var decoded sendPermissionReply
		groupsBuf, valuesBuf, err := decodeSendPermissionReplyBinaryInto(raw, &decoded, nil, nil)
		require.NoError(t, err)
		require.GreaterOrEqual(t, cap(valuesBuf), 64, "40 decoded values must grow valuesBuf to pow2 >= 64")
		require.GreaterOrEqual(t, cap(groupsBuf), 4)

		for gi, g := range decoded.Groups {
			require.Len(t, g.Results, 10)
			require.Same(t, &valuesBuf[gi*10], &g.Results[0],
				"group %d Results does not alias final valuesBuf backing array (orphaned mid-decode allocation)", gi)
		}
		require.Equal(t, orig, decoded)
	})

	t.Run("cohort_run_scratch_right_sizes_map_without_rehash", func(t *testing.T) {
		store := New(&sendPermissionTestCluster{node: 2}, db)
		defer store.CloseSendPermissionReads()

		sc := store.borrowSendPermCohortRunScratch(96, 24)
		defer store.releaseSendPermCohortRunScratch(sc)

		require.GreaterOrEqual(t, cap(sc.unique), 128)
		require.GreaterOrEqual(t, cap(sc.destNodes), 128)
		require.GreaterOrEqual(t, cap(sc.destHeads), 128)

		keys := make([]PermissionMetadataRead, 96)
		for i := range keys {
			keys[i] = PermissionMetadataRead{
				Kind: PermissionMetadataReadUserSendPolicy,
				UID:  "uid-" + strconv.Itoa(i),
			}
		}

		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for i, k := range keys {
			sc.indexes[k] = i
		}
		runtime.ReadMemStats(&after)
		require.Equal(t, uint64(0), after.Mallocs-before.Mallocs, "inserting 96 unique reads into borrowed scratch(96, 24) must trigger 0 map bucket allocations")
	})
}
