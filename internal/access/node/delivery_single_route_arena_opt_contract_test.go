package node

import (
	"testing"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	"github.com/stretchr/testify/require"
)

// TestDeliveryPushSingleRouteArenaOptContract defines all failure modes for
// packing single-route ChannelID and Route.UID into the shared delivery string
// arena in decodeOnlineDeliveryPushRequestInto:
//  1. Single-route pushes (routeCount == 1) decode bit-for-bit identically to
//     the full wire payload while collapsing ChannelID + Route.UID + metadata
//     into 1 single string allocation (allocs <= 1 when reusing scratch +
//     borrowing payload).
//  2. Multi-route pushes (routeCount > 1) keep exact decoded parity and keep
//     ChannelID and per-route UIDs detached from the batch-wide arena so
//     AckTracker entries never pin unrelated sessions.
//  3. Truncated/malformed frames still fail closed with an error.
func TestDeliveryPushSingleRouteArenaOptContract(t *testing.T) {
	singlePush := onlinedelivery.OwnerPush{
		OwnerNodeID: 2,
		Event: channelappendcontract.CommittedEnvelope{
			MessageID:         123456,
			MessageSeq:        78,
			ChannelID:         "u-alice@u-bob",
			ChannelType:       1,
			FromUID:           "u-alice",
			SenderNodeID:      1,
			SenderSessionID:   99,
			ClientMsgNo:       "cmn-single-001",
			RedDot:            true,
			Payload:           []byte("hello single route"),
			Setting:           1,
			Topic:             "chat",
			Expire:            60,
			ServerTimestampMS: 1700000000000,
			SyncOnce:          false,
		},
		Routes: []onlinedelivery.Route{
			{
				UID:         "u-bob",
				OwnerNodeID: 2,
				OwnerBootID: 7,
				OwnerSeq:    11,
				SessionID:   22,
				DeviceID:    "dev-iphone-1",
				DeviceFlag:  0,
				DeviceLevel: 1,
			},
		},
	}
	encodedSingle, err := encodeOnlineDeliveryPushRequest(singlePush)
	require.NoError(t, err)

	scratch := deliveryDecodeScratchPool.Get().(*deliveryDecodeScratch)
	defer putDeliveryDecodeScratch(scratch)

	// 1. Exact parity + single arena allocation for single-route borrowed decode.
	scratch.arena = scratch.arena[:0]
	gotSingle, err := decodeOnlineDeliveryPushRequestInto(encodedSingle, scratch, true, true)
	require.NoError(t, err)
	require.Equal(t, singlePush, gotSingle)

	allocs := testing.AllocsPerRun(100, func() {
		scratch.arena = scratch.arena[:0]
		got, err := decodeOnlineDeliveryPushRequestInto(encodedSingle, scratch, true, true)
		if err != nil || got.Event.ChannelID != singlePush.Event.ChannelID || got.Routes[0].UID != "u-bob" {
			t.Fatalf("unexpected (%+v, %v)", got, err)
		}
	})
	if allocs > 1 {
		t.Fatalf("single-route decodeOnlineDeliveryPushRequestInto allocs = %.1f, want <= 1", allocs)
	}

	// 2. Multi-route push preserves exact parity across all fields.
	multiPush := singlePush
	multiPush.Event.ChannelID = "grp-42"
	multiPush.Event.ChannelType = 2
	multiPush.Routes = []onlinedelivery.Route{
		singlePush.Routes[0],
		{
			UID:         "u-charlie",
			OwnerNodeID: 2,
			OwnerBootID: 7,
			OwnerSeq:    12,
			SessionID:   23,
			DeviceID:    "dev-mac-2",
			DeviceFlag:  2,
			DeviceLevel: 1,
		},
	}
	encodedMulti, err := encodeOnlineDeliveryPushRequest(multiPush)
	require.NoError(t, err)
	scratch.arena = scratch.arena[:0]
	gotMulti, err := decodeOnlineDeliveryPushRequestInto(encodedMulti, scratch, true, true)
	require.NoError(t, err)
	require.Equal(t, multiPush, gotMulti)

	// 3. Truncated body fails closed.
	scratch.arena = scratch.arena[:0]
	_, err = decodeOnlineDeliveryPushRequestInto(encodedSingle[:len(encodedSingle)-5], scratch, true, true)
	require.Error(t, err)
}
