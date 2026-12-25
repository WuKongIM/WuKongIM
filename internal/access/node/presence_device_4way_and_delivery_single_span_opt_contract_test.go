package node

import (
	"fmt"
	"testing"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	"github.com/stretchr/testify/require"
)

// TestPresenceDeviceIntern4WayAndSingleSpanDeliveryBatchOptContract defines all
// failure modes for:
//  1. 4-way set-associative presenceDeviceInternTable with 64-bit hash
//     avalanche finalizer: 2,048 sequential online DeviceIDs incur 0 steady-state
//     collision allocations per full sweep.
//  2. Single-uninterned-span fast path in decodeOnlineDeliveryPushBatchRequestInto:
//     a warm single-item WKVB1 push batch materializes its sole uninterned
//     ClientMsgNo directly from item wire bytes without copying through
//     scratch.arena first, while preserving wire-mutation safety.
func TestPresenceDeviceIntern4WayAndSingleSpanDeliveryBatchOptContract(t *testing.T) {
	t.Run("presence_device_4way_zero_collision_sweep_2048_devices", func(t *testing.T) {
		const deviceCount = 2048
		raws := make([][]byte, deviceCount)
		wants := make([]string, deviceCount)
		for i := 0; i < deviceCount; i++ {
			s := fmt.Sprintf("bench-device-%04d", i)
			wants[i] = s
			raws[i] = []byte(s)
		}
		// Warm the table once.
		for i, raw := range raws {
			got, ok := internPresenceDeviceID(raw)
			require.True(t, ok)
			require.Equal(t, wants[i], got)
		}

		if !raceEnabled {
			allocs := testing.AllocsPerRun(10, func() {
				for i, raw := range raws {
					got, ok := internPresenceDeviceID(raw)
					if !ok || got != wants[i] {
						t.Fatalf("internPresenceDeviceID(%q) = (%q, %v)", wants[i], got, ok)
					}
				}
			})
			require.Equal(t, 0.0, allocs,
				"steady-state sweep across 2,048 active DeviceIDs must incur 0 collision allocations")
		}
	})

	t.Run("single_span_delivery_batch_skips_scratch_arena_double_copy", func(t *testing.T) {
		push := onlinedelivery.OwnerPush{
			OwnerNodeID: 2,
			Event: channelappendcontract.CommittedEnvelope{
				MessageID:   9001,
				MessageSeq:  42,
				ChannelID:   "g-r27-single-span-ch",
				ChannelType: 2,
				FromUID:     "u-r27-single-span-sender",
				ClientMsgNo: "cmsg-r27-unique-00001",
				RedDot:      true,
				Payload:     []byte("hello-r27"),
			},
			Routes: []onlinedelivery.Route{
				{
					UID:         "u-r27-single-span-recip1",
					OwnerNodeID: 2,
					OwnerBootID: 11,
					OwnerSeq:    3,
					SessionID:   77,
					DeviceID:    "dev-r27-single-span-1",
					DeviceFlag:  1,
					DeviceLevel: 1,
				},
			},
		}

		// Warm 2-hit interner for ChannelID, FromUID, Route.UID, Route.DeviceID.
		for range 3 {
			_, _ = internNodeRPCBytes([]byte(push.Event.ChannelID))
			_, _ = internNodeRPCBytes([]byte(push.Event.FromUID))
			_, _ = internNodeRPCBytes([]byte(push.Routes[0].UID))
			_, _ = internNodeRPCBytes([]byte(push.Routes[0].DeviceID))
		}

		wire, err := encodeOnlineDeliveryPushBatchRequest([]onlinedelivery.OwnerPush{push})
		require.NoError(t, err)
		wireCopy := append([]byte(nil), wire...)

		scratch := deliveryBatchDecodeScratchPool.Get().(*deliveryBatchDecodeScratch)
		defer putDeliveryBatchDecodeScratch(scratch)

		n, err := decodeOnlineDeliveryPushBatchRequestInto(wireCopy, scratch, true, true)
		require.NoError(t, err)
		require.Equal(t, 1, n)
		require.Equal(t, 0, len(scratch.arena),
			"single-uninterned-span batch decode must materialize ClientMsgNo directly without copying into scratch.arena")
		require.Equal(t, push.Event.ClientMsgNo, scratch.pushes[0].Event.ClientMsgNo)
		require.Equal(t, push.Event.FromUID, scratch.pushes[0].Event.FromUID)
		require.Equal(t, push.Routes[0].DeviceID, scratch.pushes[0].Routes[0].DeviceID)

		// Mutate wire bytes (except borrowed Payload) to verify ClientMsgNo is detached.
		for i := range wireCopy {
			wireCopy[i] = 'X'
		}
		require.Equal(t, "cmsg-r27-unique-00001", scratch.pushes[0].Event.ClientMsgNo)
	})
}
