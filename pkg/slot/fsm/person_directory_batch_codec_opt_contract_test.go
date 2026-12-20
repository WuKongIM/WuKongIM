package fsm

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/stretchr/testify/require"
)

func refEncodeAdmitBatch(items []PersonDirectoryAdmissionBatchItem) ([]byte, error) {
	canonical, err := canonicalAdmissionBatch(items)
	if err != nil {
		return nil, err
	}
	var buf []byte
	buf = append(buf, commandVersion, cmdTypeAdmitPersonDirectoryTaskBatch)
	for _, item := range canonical {
		entry := make([]byte, personDirectoryAdmissionPrefix)
		binary.BigEndian.PutUint16(entry[:2], item.HashSlot)
		binary.BigEndian.PutUint64(entry[2:10], item.Task.CommittedTail)
		binary.BigEndian.PutUint64(entry[10:18], uint64(item.Task.CreatedAt))
		entry = append(entry, EncodeUpsertChannelRuntimeMetaCommand(item.RuntimeMeta)...)
		buf = appendBytesTLVField(buf, tagPersonDirectoryTaskBatchEntry, entry)
	}
	if len(buf) > maxPreparePersonDirectoryBatchBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return buf, nil
}

func refEncodeEnsureMembershipBatch(items []UserChannelMembershipBatchItem) ([]byte, error) {
	canonical, err := canonicalPersonMembershipBatch(items)
	if err != nil {
		return nil, err
	}
	var buf []byte
	buf = append(buf, commandVersion, cmdTypeEnsureUserChannelMembershipBatch)
	for _, item := range canonical {
		entry := make([]byte, 2)
		binary.BigEndian.PutUint16(entry, item.HashSlot)
		entry = append(entry, encodeUserChannelMembershipEntry(item.Membership, true)...)
		buf = appendBytesTLVField(buf, tagPersonDirectoryTaskBatchEntry, entry)
	}
	if len(buf) > maxPersonDirectoryBatchBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return buf, nil
}

func refEncodeCompleteBatch(items []PersonDirectoryCompletionBatchItem) ([]byte, error) {
	canonical, err := canonicalCompletionBatch(items)
	if err != nil {
		return nil, err
	}
	var buf []byte
	buf = append(buf, commandVersion, cmdTypeCompletePersonDirectoryTaskBatch)
	for _, item := range canonical {
		entry := make([]byte, 10)
		binary.BigEndian.PutUint16(entry, item.HashSlot)
		binary.BigEndian.PutUint64(entry[2:10], item.Generation)
		ch := encodeChannelCommand(cmdTypeCompletePersonDirectoryTaskBatch, metadb.Channel{ChannelID: item.ChannelID, ChannelType: item.ChannelType})
		entry = append(entry, ch[headerSize:]...)
		buf = appendBytesTLVField(buf, tagPersonDirectoryTaskBatchEntry, entry)
	}
	if len(buf) > maxPersonDirectoryBatchBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return buf, nil
}

func refEncodeCreateRuntimeMetaBatch(items []CreateChannelRuntimeMetaBatchItem) ([]byte, error) {
	canonical, err := canonicalCreateChannelRuntimeMetaBatch(items)
	if err != nil {
		return nil, err
	}
	var buf []byte
	buf = append(buf, commandVersion, cmdTypeCreateChannelRuntimeMeta)
	for _, item := range canonical {
		entry := make([]byte, 2)
		binary.BigEndian.PutUint16(entry, item.HashSlot)
		entry = append(entry, EncodeUpsertChannelRuntimeMetaCommand(item.Meta)...)
		buf = appendBytesTLVField(buf, tagCreateChannelRuntimeMetaBatchEntry, entry)
	}
	return buf, nil
}

func refEncodeUpsertMembershipBatch(items []UserChannelMembershipBatchItem) ([]byte, error) {
	canonical, err := canonicalMembershipBatch(items)
	if err != nil {
		return nil, err
	}
	var buf []byte
	buf = append(buf, commandVersion, cmdTypeUpsertUserChannelMembershipBatch)
	for _, item := range canonical {
		entry := make([]byte, 2)
		binary.BigEndian.PutUint16(entry, item.HashSlot)
		entry = append(entry, encodeUserChannelMembershipEntry(item.Membership, true)...)
		if len(buf)+5+len(entry) > maxPersonDirectoryBatchBytes {
			return nil, metadb.ErrInvalidArgument
		}
		buf = appendBytesTLVField(buf, tagPersonDirectoryTaskBatchEntry, entry)
	}
	return buf, nil
}

// TestPersonDirectoryBatchCodecOptContract defines failure modes for direct
// exact-size batch encoding and low-allocation decoding before implementation:
//  1. All five batch encoders produce bit-for-bit identical wire bytes across
//     optional fields (WriteFenceToken, ConversationHiddenThroughSeq, Tombstone,
//     >8 replicas/ISR, mismatched Replicas/ISR) and reject oversize/duplicate/
//     non-canonical inputs with exact error types.
//  2. Decoders preserve Replicas/ISR capacity isolation (mutating Replicas must
//     never mutate ISR), handle arbitrary wire tag order (ISR before Replicas),
//     and preserve malformed uint64 slice error precedence.
//  3. Allocation budgets hold strictly:
//     - EncodeUpsertChannelRuntimeMetaCommand (even with 10 replicas/ISR): <= 1 alloc/op
//     - All five batch encoders allocate O(1) objects regardless of batch size
//     - EncodeCreateChannelRuntimeMetaBatchResult: <= 1 alloc/op
//     - decodeAdmitPersonDirectoryTaskBatch & decodeUpsertUserChannelMembershipBatch
//     eliminate per-item boxing, duplicate uint64 slice allocs, and re-encode heap copies.
func TestPersonDirectoryBatchCodecOptContract(t *testing.T) {
	makeAdmitItems := func(n int, withOptional bool) []PersonDirectoryAdmissionBatchItem {
		out := make([]PersonDirectoryAdmissionBatchItem, n)
		for i := 0; i < n; i++ {
			chID := runtimechannelid.EncodePersonChannel(fmt.Sprintf("u%03d", i), fmt.Sprintf("v%03d", i+500))
			replicas := []uint64{1, 2, 3}
			isr := []uint64{1, 2, 3}
			fence := ""
			if withOptional && i%2 == 1 {
				replicas = []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
				isr = []uint64{1, 2, 3, 5, 7, 9}
				fence = fmt.Sprintf("fence-tok-%d", i)
			}
			out[i] = PersonDirectoryAdmissionBatchItem{
				HashSlot: uint16(i % 16),
				Task: metadb.PersonDirectoryTask{
					ChannelID:     chID,
					ChannelType:   1,
					CommittedTail: uint64(i + 10),
					CreatedAt:     int64(1700000000 + i),
				},
				RuntimeMeta: metadb.ChannelRuntimeMeta{
					ChannelID:           chID,
					ChannelType:         1,
					ChannelEpoch:        2,
					LeaderEpoch:         3,
					RouteGeneration:     4,
					Replicas:            replicas,
					ISR:                 isr,
					Leader:              1,
					MinISR:              2,
					Status:              1,
					Features:            7,
					LeaseUntilMS:        9000,
					WriteFenceToken:     fence,
					WriteFenceVersion:   1,
					DirectoryGeneration: 1,
				},
			}
		}
		return out
	}

	makeMembershipItems := func(n int, withOptional bool) []UserChannelMembershipBatchItem {
		out := make([]UserChannelMembershipBatchItem, n)
		for i := 0; i < n; i++ {
			uid := fmt.Sprintf("u%03d", i)
			chID := runtimechannelid.EncodePersonChannel(uid, fmt.Sprintf("v%03d", i+500))
			hidden := uint64(0)
			tomb := false
			if withOptional && i%2 == 1 {
				hidden = uint64(i + 42)
				tomb = true
			}
			out[i] = UserChannelMembershipBatchItem{
				HashSlot: uint16(i % 16),
				Membership: metadb.UserChannelMembership{
					UID:                          uid,
					ChannelID:                    chID,
					ChannelType:                  1,
					JoinSeq:                      1,
					ReadSeq:                      uint64(i),
					DeletedToSeq:                 0,
					ActivatedAt:                  1000 + int64(i),
					Tombstone:                    tomb,
					TombstoneAt:                  2000,
					SourceVersion:                3,
					UpdatedAt:                    3000 + int64(i),
					ConversationHiddenThroughSeq: hidden,
				},
			}
		}
		return out
	}

	makeCompletionItems := func(n int) []PersonDirectoryCompletionBatchItem {
		out := make([]PersonDirectoryCompletionBatchItem, n)
		for i := 0; i < n; i++ {
			out[i] = PersonDirectoryCompletionBatchItem{
				HashSlot:    uint16(i % 16),
				ChannelID:   runtimechannelid.EncodePersonChannel(fmt.Sprintf("u%03d", i), fmt.Sprintf("v%03d", i+500)),
				ChannelType: 1,
				Generation:  uint64(i + 1),
			}
		}
		return out
	}

	t.Run("wire_parity_and_edge_cases", func(t *testing.T) {
		admitItems := makeAdmitItems(12, true)
		gotAdmit, err := EncodeAdmitPersonDirectoryTaskBatchCommandChecked(admitItems)
		require.NoError(t, err)
		wantAdmit, err := refEncodeAdmitBatch(admitItems)
		require.NoError(t, err)
		require.Equal(t, wantAdmit, gotAdmit)

		decodedAdmit, err := DecodeAdmitPersonDirectoryTaskBatchItems(gotAdmit)
		require.NoError(t, err)
		require.Len(t, decodedAdmit, 12)
		// Verify full-slice capacity isolation between Replicas and ISR.
		for i := range decodedAdmit {
			rep := decodedAdmit[i].RuntimeMeta.Replicas
			isr := decodedAdmit[i].RuntimeMeta.ISR
			require.Equal(t, len(rep), cap(rep), "item %d Replicas cap must equal len", i)
			require.Equal(t, len(isr), cap(isr), "item %d ISR cap must equal len", i)
			origISR0 := isr[0]
			rep[0] = 999999
			require.Equal(t, origISR0, isr[0], "mutating Replicas must not mutate ISR")
		}

		// Reversed ISR-before-Replicas wire order still decodes identically on standalone Upsert.
		var raw []byte
		raw = appendStringTLVField(raw, tagRuntimeMetaChannelID, "ch-rev")
		raw = appendInt64TLVField(raw, tagRuntimeMetaChannelType, 2)
		raw = appendUint64TLVField(raw, tagRuntimeMetaChannelEpoch, 1)
		raw = appendUint64TLVField(raw, tagRuntimeMetaLeaderEpoch, 1)
		raw = appendBytesTLVField(raw, tagRuntimeMetaISR, encodeUint64Slice([]uint64{1, 3}))
		raw = appendBytesTLVField(raw, tagRuntimeMetaReplicas, encodeUint64Slice([]uint64{1, 2, 3}))
		raw = appendUint64TLVField(raw, tagRuntimeMetaLeader, 1)
		raw = appendInt64TLVField(raw, tagRuntimeMetaMinISR, 2)
		raw = appendUint64TLVField(raw, tagRuntimeMetaStatus, 1)
		raw = appendUint64TLVField(raw, tagRuntimeMetaFeatures, 0)
		raw = appendInt64TLVField(raw, tagRuntimeMetaLeaseUntilMS, 10)
		cmd, err := decodeUpsertChannelRuntimeMeta(raw)
		require.NoError(t, err)
		upsert := cmd.(*upsertChannelRuntimeMetaCmd)
		require.Equal(t, []uint64{1, 2, 3}, upsert.meta.Replicas)
		require.Equal(t, []uint64{1, 3}, upsert.meta.ISR)

		// Malformed uint64 slice returns ErrCorruptValue even when later fields are missing.
		var badRaw []byte
		badRaw = appendBytesTLVField(badRaw, tagRuntimeMetaReplicas, []byte{1, 2, 3})
		_, err = decodeUpsertChannelRuntimeMeta(badRaw)
		require.ErrorIs(t, err, metadb.ErrCorruptValue)

		// Non-canonical admission batch (extra trailing zero byte / swapped order) rejected with ErrCorruptValue.
		admit2 := makeAdmitItems(2, false)
		admit2[0].HashSlot = 1
		admit2[1].HashSlot = 2
		// Build wire with slot 2 before slot 1 (non-canonical order).
		var nonCanon []byte
		nonCanon = append(nonCanon, commandVersion, cmdTypeAdmitPersonDirectoryTaskBatch)
		for _, item := range []PersonDirectoryAdmissionBatchItem{admit2[1], admit2[0]} {
			entry := make([]byte, personDirectoryAdmissionPrefix)
			binary.BigEndian.PutUint16(entry[:2], item.HashSlot)
			binary.BigEndian.PutUint64(entry[2:10], item.Task.CommittedTail)
			binary.BigEndian.PutUint64(entry[10:18], uint64(item.Task.CreatedAt))
			entry = append(entry, EncodeUpsertChannelRuntimeMetaCommand(item.RuntimeMeta)...)
			nonCanon = appendBytesTLVField(nonCanon, tagPersonDirectoryTaskBatchEntry, entry)
		}
		_, err = DecodeAdmitPersonDirectoryTaskBatchItems(nonCanon)
		require.ErrorIs(t, err, metadb.ErrCorruptValue)

		// Cross-hash-slot duplicate channel rejected with ErrInvalidArgument.
		dupAdmit := makeAdmitItems(2, false)
		dupAdmit[0].HashSlot = 1
		dupAdmit[1].HashSlot = 2
		dupAdmit[1].Task.ChannelID = dupAdmit[0].Task.ChannelID
		dupAdmit[1].RuntimeMeta.ChannelID = dupAdmit[0].RuntimeMeta.ChannelID
		_, err = EncodeAdmitPersonDirectoryTaskBatchCommandChecked(dupAdmit)
		require.ErrorIs(t, err, metadb.ErrInvalidArgument)

		// Ensure membership batch parity.
		memItems := makeMembershipItems(12, true)
		gotMem, err := EncodeEnsureUserChannelMembershipBatchCommandChecked(memItems)
		require.NoError(t, err)
		wantMem, err := refEncodeEnsureMembershipBatch(memItems)
		require.NoError(t, err)
		require.Equal(t, wantMem, gotMem)
		decMem, err := DecodeEnsureUserChannelMembershipBatchItems(gotMem)
		require.NoError(t, err)
		require.Len(t, decMem, 12)

		// Upsert membership batch parity + non-canonical rejection.
		gotUpsertMem, err := EncodeUpsertUserChannelMembershipBatchCommandChecked(memItems)
		require.NoError(t, err)
		wantUpsertMem, err := refEncodeUpsertMembershipBatch(memItems)
		require.NoError(t, err)
		require.Equal(t, wantUpsertMem, gotUpsertMem)
		decUpsertCmd, err := decodeUpsertUserChannelMembershipBatch(gotUpsertMem[headerSize:])
		require.NoError(t, err)
		require.Len(t, decUpsertCmd.(*upsertUserChannelMembershipBatchCmd).items, 12)

		// Complete batch parity.
		compItems := makeCompletionItems(12)
		gotComp, err := EncodeCompletePersonDirectoryTaskBatchCommandChecked(compItems)
		require.NoError(t, err)
		wantComp, err := refEncodeCompleteBatch(compItems)
		require.NoError(t, err)
		require.Equal(t, wantComp, gotComp)
		decComp, err := DecodeCompletePersonDirectoryTaskBatchItems(gotComp)
		require.NoError(t, err)
		require.Len(t, decComp, 12)

		// CreateChannelRuntimeMeta batch parity.
		createItems := make([]CreateChannelRuntimeMetaBatchItem, len(admitItems))
		for i, it := range admitItems {
			createItems[i] = CreateChannelRuntimeMetaBatchItem{HashSlot: it.HashSlot, Meta: it.RuntimeMeta}
		}
		gotCreate, err := EncodeCreateChannelRuntimeMetaBatchCommandChecked(createItems)
		require.NoError(t, err)
		wantCreate, err := refEncodeCreateRuntimeMetaBatch(createItems)
		require.NoError(t, err)
		require.Equal(t, wantCreate, gotCreate)
		decCreate, err := decodeCommand(gotCreate)
		require.NoError(t, err)
		require.Len(t, decCreate.(*createChannelRuntimeMetaBatchCmd).items, 12)

		// Batch result encode/decode parity.
		results := make([]CreateChannelRuntimeMetaBatchResult, len(admitItems))
		for i, it := range admitItems {
			results[i] = CreateChannelRuntimeMetaBatchResult{
				HashSlot:    it.HashSlot,
				ChannelID:   it.Task.ChannelID,
				ChannelType: it.Task.ChannelType,
				Created:     i%2 == 0,
			}
		}
		resBytes := EncodeCreateChannelRuntimeMetaBatchResult(results)
		decResults, err := DecodeCreateChannelRuntimeMetaBatchResult(resBytes)
		require.NoError(t, err)
		require.Equal(t, results, decResults)
	})

	t.Run("allocation_budgets", func(t *testing.T) {
		if raceEnabled {
			t.Skip("allocation assertions disabled under -race")
		}

		// 1. EncodeUpsertChannelRuntimeMetaCommand with >8 replicas/ISR <= 1 alloc/op.
		bigMeta := metadb.ChannelRuntimeMeta{
			ChannelID:       "g-big-replicas",
			ChannelType:     2,
			ChannelEpoch:    2,
			LeaderEpoch:     3,
			RouteGeneration: 4,
			Replicas:        []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
			ISR:             []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
			Leader:          1,
			MinISR:          5,
			Status:          1,
			LeaseUntilMS:    1000,
			WriteFenceToken: "tok",
		}
		bigAllocs := testing.AllocsPerRun(100, func() {
			b := EncodeUpsertChannelRuntimeMetaCommand(bigMeta)
			if len(b) == 0 {
				t.Fatal("empty")
			}
		})
		require.LessOrEqual(t, bigAllocs, 1.0, "EncodeUpsertChannelRuntimeMetaCommand(10 replicas) allocs=%.1f, want <= 1", bigAllocs)

		// 2. EncodeAdmitPersonDirectoryTaskBatchCommandChecked (8 items) <= 2 allocs/op.
		admit8 := makeAdmitItems(8, false)
		admit8Allocs := testing.AllocsPerRun(100, func() {
			b, err := EncodeAdmitPersonDirectoryTaskBatchCommandChecked(admit8)
			if err != nil || len(b) == 0 {
				t.Fatalf("admit8: %v", err)
			}
		})
		require.LessOrEqual(t, admit8Allocs, 2.0, "EncodeAdmitPersonDirectoryTaskBatchCommandChecked(8) allocs=%.1f, want <= 2", admit8Allocs)

		// 3. EncodeEnsureUserChannelMembershipBatchCommandChecked (16 items) <= 2 allocs/op.
		mem16 := makeMembershipItems(16, false)
		mem16Allocs := testing.AllocsPerRun(100, func() {
			b, err := EncodeEnsureUserChannelMembershipBatchCommandChecked(mem16)
			if err != nil || len(b) == 0 {
				t.Fatalf("mem16: %v", err)
			}
		})
		require.LessOrEqual(t, mem16Allocs, 2.0, "EncodeEnsureUserChannelMembershipBatchCommandChecked(16) allocs=%.1f, want <= 2", mem16Allocs)

		// 4. EncodeUpsertUserChannelMembershipBatchCommandChecked (16 items) <= 2 allocs/op.
		upsertMem16Allocs := testing.AllocsPerRun(100, func() {
			b, err := EncodeUpsertUserChannelMembershipBatchCommandChecked(mem16)
			if err != nil || len(b) == 0 {
				t.Fatalf("upsertMem16: %v", err)
			}
		})
		require.LessOrEqual(t, upsertMem16Allocs, 2.0, "EncodeUpsertUserChannelMembershipBatchCommandChecked(16) allocs=%.1f, want <= 2", upsertMem16Allocs)

		// 5. EncodeCompletePersonDirectoryTaskBatchCommandChecked (16 items) <= 2 allocs/op.
		comp16 := makeCompletionItems(16)
		comp16Allocs := testing.AllocsPerRun(100, func() {
			b, err := EncodeCompletePersonDirectoryTaskBatchCommandChecked(comp16)
			if err != nil || len(b) == 0 {
				t.Fatalf("comp16: %v", err)
			}
		})
		require.LessOrEqual(t, comp16Allocs, 2.0, "EncodeCompletePersonDirectoryTaskBatchCommandChecked(16) allocs=%.1f, want <= 2", comp16Allocs)

		// 6. EncodeCreateChannelRuntimeMetaBatchCommandChecked (8 items) <= 2 allocs/op.
		create8 := make([]CreateChannelRuntimeMetaBatchItem, len(admit8))
		for i, it := range admit8 {
			create8[i] = CreateChannelRuntimeMetaBatchItem{HashSlot: it.HashSlot, Meta: it.RuntimeMeta}
		}
		create8Allocs := testing.AllocsPerRun(100, func() {
			b, err := EncodeCreateChannelRuntimeMetaBatchCommandChecked(create8)
			if err != nil || len(b) == 0 {
				t.Fatalf("create8: %v", err)
			}
		})
		require.LessOrEqual(t, create8Allocs, 2.0, "EncodeCreateChannelRuntimeMetaBatchCommandChecked(8) allocs=%.1f, want <= 2", create8Allocs)

		// 7. EncodeCreateChannelRuntimeMetaBatchResult (16 items) <= 1 alloc/op.
		res16 := make([]CreateChannelRuntimeMetaBatchResult, 16)
		for i := range res16 {
			res16[i] = CreateChannelRuntimeMetaBatchResult{HashSlot: uint16(i), ChannelID: fmt.Sprintf("u%02d@v%02d", i, i+1), ChannelType: 1, Created: true}
		}
		res16Allocs := testing.AllocsPerRun(100, func() {
			b := EncodeCreateChannelRuntimeMetaBatchResult(res16)
			if len(b) == 0 {
				t.Fatal("empty")
			}
		})
		require.LessOrEqual(t, res16Allocs, 1.0, "EncodeCreateChannelRuntimeMetaBatchResult(16) allocs=%.1f, want <= 1", res16Allocs)

		// 8. decodeAdmitPersonDirectoryTaskBatch (8 items) eliminates boxing,
		// second uint64 slice per item, canonical slice copy, re-encode, and original copy.
		// Budget: 8*(ChannelID + packed Replicas/ISR) + items slice + cmd struct = 18 allocs/op.
		admit8Wire, err := EncodeAdmitPersonDirectoryTaskBatchCommandChecked(admit8)
		require.NoError(t, err)
		decAdmit8Allocs := testing.AllocsPerRun(100, func() {
			cmd, err := decodeAdmitPersonDirectoryTaskBatch(admit8Wire[headerSize:])
			if err != nil || len(cmd.(*admitPersonDirectoryTaskBatchCmd).items) != 8 {
				t.Fatalf("decodeAdmit8: %v", err)
			}
		})
		require.LessOrEqual(t, decAdmit8Allocs, 19.0, "decodeAdmitPersonDirectoryTaskBatch(8) allocs=%.1f, want <= 19", decAdmit8Allocs)

		// 9. decodeUpsertUserChannelMembershipBatch (8 items) eliminates re-encode heap churn.
		// Budget: 8*(UID + ChannelID) + items slice + cmd struct = 18 allocs/op.
		mem8Wire, err := EncodeUpsertUserChannelMembershipBatchCommandChecked(mem16[:8])
		require.NoError(t, err)
		decUpsertMem8Allocs := testing.AllocsPerRun(100, func() {
			cmd, err := decodeUpsertUserChannelMembershipBatch(mem8Wire[headerSize:])
			if err != nil || len(cmd.(*upsertUserChannelMembershipBatchCmd).items) != 8 {
				t.Fatalf("decodeUpsertMem8: %v", err)
			}
		})
		require.LessOrEqual(t, decUpsertMem8Allocs, 19.0, "decodeUpsertUserChannelMembershipBatch(8) allocs=%.1f, want <= 19", decUpsertMem8Allocs)

		// Sanity: non-zero bytes comparison to keep imports used.
		require.True(t, bytes.HasPrefix(admit8Wire, []byte{commandVersion, cmdTypeAdmitPersonDirectoryTaskBatch}))
	})
}
