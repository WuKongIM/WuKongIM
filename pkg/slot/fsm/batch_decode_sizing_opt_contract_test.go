package fsm

import (
	"fmt"
	"strings"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/stretchr/testify/require"
)

func TestBatchDecodeSizingAndCanonicalOptContract(t *testing.T) {
	t.Run("create_channel_runtime_meta_batch_sizing_and_failures", func(t *testing.T) {
		one := []CreateChannelRuntimeMetaBatchItem{
			{
				HashSlot: 7,
				Meta: metadb.ChannelRuntimeMeta{
					ChannelID:   "g-1",
					ChannelType: 2,
				},
			},
		}
		rawOne, err := EncodeCreateChannelRuntimeMetaBatchCommandChecked(one)
		require.NoError(t, err)
		cmd, err := decodeCreateChannelRuntimeMeta(rawOne[headerSize:])
		require.NoError(t, err)
		decoded := cmd.(*createChannelRuntimeMetaBatchCmd)
		require.Len(t, decoded.items, 1)
		require.Equal(t, 1, cap(decoded.items), "single-item decode should not over-allocate to MaxCreateChannelRuntimeMetaBatchItems")

		// Duplicate (ChannelType, ChannelID) across different hash slots must still be rejected.
		dupCrossSlot := []CreateChannelRuntimeMetaBatchItem{
			{HashSlot: 1, Meta: metadb.ChannelRuntimeMeta{ChannelID: "g-dup", ChannelType: 2}},
			{HashSlot: 2, Meta: metadb.ChannelRuntimeMeta{ChannelID: "g-dup", ChannelType: 2}},
		}
		_, err = EncodeCreateChannelRuntimeMetaBatchCommandChecked(dupCrossSlot)
		require.Error(t, err)

		// > 8 items duplicate across different hash slots exercises map fallback.
		largeDup := make([]CreateChannelRuntimeMetaBatchItem, 0, 11)
		for i := 0; i < 10; i++ {
			largeDup = append(largeDup, CreateChannelRuntimeMetaBatchItem{
				HashSlot: uint16(i),
				Meta:     metadb.ChannelRuntimeMeta{ChannelID: fmt.Sprintf("g-%02d", i), ChannelType: 2},
			})
		}
		largeValidRaw, err := EncodeCreateChannelRuntimeMetaBatchCommandChecked(largeDup)
		require.NoError(t, err)
		largeCmd, err := decodeCreateChannelRuntimeMeta(largeValidRaw[headerSize:])
		require.NoError(t, err)
		require.Len(t, largeCmd.(*createChannelRuntimeMetaBatchCmd).items, 10)
		require.Equal(t, 10, cap(largeCmd.(*createChannelRuntimeMetaBatchCmd).items))

		largeDup = append(largeDup, CreateChannelRuntimeMetaBatchItem{
			HashSlot: 99,
			Meta:     metadb.ChannelRuntimeMeta{ChannelID: "g-05", ChannelType: 2},
		})
		_, err = EncodeCreateChannelRuntimeMetaBatchCommandChecked(largeDup)
		require.Error(t, err)

		// Unsorted non-canonical wire order must be rejected by decode.
		twoA := []CreateChannelRuntimeMetaBatchItem{{HashSlot: 1, Meta: metadb.ChannelRuntimeMeta{ChannelID: "a", ChannelType: 2}}}
		twoB := []CreateChannelRuntimeMetaBatchItem{{HashSlot: 2, Meta: metadb.ChannelRuntimeMeta{ChannelID: "b", ChannelType: 2}}}
		rawA, err := EncodeCreateChannelRuntimeMetaBatchCommandChecked(twoA)
		require.NoError(t, err)
		rawB, err := EncodeCreateChannelRuntimeMetaBatchCommandChecked(twoB)
		require.NoError(t, err)
		nonCanonical := append(append([]byte(nil), rawB[headerSize:]...), rawA[headerSize:]...)
		_, err = decodeCreateChannelRuntimeMeta(nonCanonical)
		require.Error(t, err)

		// Truncated TLV and over-limit (> MaxCreateChannelRuntimeMetaBatchItems) must be rejected.
		_, err = decodeCreateChannelRuntimeMeta(rawOne[headerSize : len(rawOne)-1])
		require.Error(t, err)

		oversized := make([]byte, 0, (MaxCreateChannelRuntimeMetaBatchItems+1)*len(rawOne))
		for i := 0; i < MaxCreateChannelRuntimeMetaBatchItems+1; i++ {
			itemRaw, encErr := EncodeCreateChannelRuntimeMetaBatchCommandChecked([]CreateChannelRuntimeMetaBatchItem{
				{HashSlot: uint16(i), Meta: metadb.ChannelRuntimeMeta{ChannelID: fmt.Sprintf("ov-%03d", i), ChannelType: 2}},
			})
			require.NoError(t, encErr)
			oversized = append(oversized, itemRaw[headerSize:]...)
		}
		_, err = decodeCreateChannelRuntimeMeta(oversized)
		require.Error(t, err)
	})

	t.Run("person_directory_membership_admission_completion_sizing_and_failures", func(t *testing.T) {
		chID := runtimechannelid.EncodePersonChannel("u1", "u2")

		// Membership batch (1 item -> cap == 1).
		memOne := []UserChannelMembershipBatchItem{
			{
				HashSlot: 5,
				Membership: metadb.UserChannelMembership{
					UID:         "u1",
					ChannelID:   chID,
					ChannelType: 1,
					JoinSeq:     1,
				},
			},
		}
		rawMem, err := EncodeEnsureUserChannelMembershipBatchCommandChecked(memOne)
		require.NoError(t, err)
		decodedMemItems, err := decodeMembershipBatchEntries(rawMem[headerSize:])
		require.NoError(t, err)
		require.Len(t, decodedMemItems, 1)
		require.Equal(t, 1, cap(decodedMemItems), "single-item membership decode must not allocate MaxPersonDirectoryBatchItems")

		memCmd, err := decodeEnsureUserChannelMembershipBatch(rawMem[headerSize:])
		require.NoError(t, err)
		require.Len(t, memCmd.(*ensureUserChannelMembershipBatchCmd).items, 1)

		// Duplicate membership rejected.
		_, err = EncodeEnsureUserChannelMembershipBatchCommandChecked([]UserChannelMembershipBatchItem{memOne[0], memOne[0]})
		require.Error(t, err)

		// Truncated membership rejected.
		_, err = decodeMembershipBatchEntries(rawMem[headerSize : len(rawMem)-1])
		require.Error(t, err)

		// Admission batch (1 item -> cap == 1).
		admOne := []PersonDirectoryAdmissionBatchItem{
			{
				HashSlot: 5,
				Task: metadb.PersonDirectoryTask{
					ChannelID:     chID,
					ChannelType:   1,
					CommittedTail: 10,
					CreatedAt:     1000,
				},
				RuntimeMeta: metadb.ChannelRuntimeMeta{
					ChannelID:   chID,
					ChannelType: 1,
				},
			},
		}
		rawAdm, err := EncodeAdmitPersonDirectoryTaskBatchCommandChecked(admOne)
		require.NoError(t, err)
		admCmd, err := decodeAdmitPersonDirectoryTaskBatch(rawAdm[headerSize:])
		require.NoError(t, err)
		require.Len(t, admCmd.(*admitPersonDirectoryTaskBatchCmd).items, 1)
		require.Equal(t, 1, cap(admCmd.(*admitPersonDirectoryTaskBatchCmd).items))

		// Duplicate admission across different hash slots rejected (same ChannelID+ChannelType).
		admDup := []PersonDirectoryAdmissionBatchItem{
			admOne[0],
			{
				HashSlot:    6,
				Task:        admOne[0].Task,
				RuntimeMeta: admOne[0].RuntimeMeta,
			},
		}
		_, err = EncodeAdmitPersonDirectoryTaskBatchCommandChecked(admDup)
		require.Error(t, err)

		// Completion batch (1 item -> cap == 1).
		compOne := []PersonDirectoryCompletionBatchItem{
			{
				HashSlot:    5,
				ChannelID:   chID,
				ChannelType: 1,
				Generation:  2,
			},
		}
		rawComp, err := EncodeCompletePersonDirectoryTaskBatchCommandChecked(compOne)
		require.NoError(t, err)
		compCmd, err := decodeCompletePersonDirectoryTaskBatch(rawComp[headerSize:])
		require.NoError(t, err)
		require.Len(t, compCmd.(*completePersonDirectoryTaskBatchCmd).items, 1)
		require.Equal(t, 1, cap(compCmd.(*completePersonDirectoryTaskBatchCmd).items))

		// Zero generation and duplicate completion rejected.
		_, err = EncodeCompletePersonDirectoryTaskBatchCommandChecked([]PersonDirectoryCompletionBatchItem{
			{HashSlot: 5, ChannelID: chID, ChannelType: 1, Generation: 0},
		})
		require.Error(t, err)
		_, err = EncodeCompletePersonDirectoryTaskBatchCommandChecked([]PersonDirectoryCompletionBatchItem{compOne[0], compOne[0]})
		require.Error(t, err)
	})

	t.Run("validate_subscriber_command_limits_fast_paths", func(t *testing.T) {
		require.NoError(t, ValidateSubscriberCommandLimits(nil))
		require.NoError(t, ValidateSubscriberCommandLimits([]string{"u1"}))
		require.NoError(t, ValidateSubscriberCommandLimits([]string{"u1", "u1"}))
		require.NoError(t, ValidateSubscriberCommandLimits([]string{"u1", "u2"}))

		huge := strings.Repeat("x", MaxSubscriberCommandUIDBytes+1)
		require.Error(t, ValidateSubscriberCommandLimits([]string{huge}))

		half := strings.Repeat("a", MaxSubscriberCommandUIDBytes/2+1)
		// Duplicate halves deduplicate to <= limit.
		require.NoError(t, ValidateSubscriberCommandLimits([]string{half, half}))
		// Distinct halves exceed limit (len(a) + 1 + len(b) > max).
		otherHalf := strings.Repeat("b", MaxSubscriberCommandUIDBytes/2+1)
		require.Error(t, ValidateSubscriberCommandLimits([]string{half, otherHalf}))
	})
}
