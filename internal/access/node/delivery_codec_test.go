package node

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
)

func TestDeliveryCodecRequestRoundTrip(t *testing.T) {
	req := deliveryPushRequest{Command: testDeliveryPushCommand()}

	body, err := encodeDeliveryPushRequest(req)
	if err != nil {
		t.Fatalf("encodeDeliveryPushRequest() error = %v", err)
	}
	again, err := encodeDeliveryPushRequest(req)
	if err != nil {
		t.Fatalf("second encodeDeliveryPushRequest() error = %v", err)
	}
	if !bytes.Equal(body, again) {
		t.Fatal("encodeDeliveryPushRequest() is not deterministic")
	}

	got, err := decodeDeliveryPushRequest(body)
	if err != nil {
		t.Fatalf("decodeDeliveryPushRequest() error = %v", err)
	}
	if !reflect.DeepEqual(got, req) {
		t.Fatalf("decodeDeliveryPushRequest() = %#v, want %#v", got, req)
	}

	body[0] = 'X'
	body[len(body)-1] ^= 0xff
	if !reflect.DeepEqual(got, req) {
		t.Fatalf("decoded request changed after body mutation: %#v", got)
	}
}

func TestDeliveryCodecResponseRoundTrip(t *testing.T) {
	resp := deliveryPushResponse{
		Status: rpcStatusOK,
		Result: runtimedelivery.PushResult{
			Accepted:  []runtimedelivery.Route{testDeliveryRoute("u1", 101)},
			Retryable: []runtimedelivery.Route{testDeliveryRoute("u2", 202)},
			Dropped:   []runtimedelivery.Route{testDeliveryRoute("u3", 303)},
		},
	}

	body, err := encodeDeliveryPushResponse(resp)
	if err != nil {
		t.Fatalf("encodeDeliveryPushResponse() error = %v", err)
	}
	again, err := encodeDeliveryPushResponse(resp)
	if err != nil {
		t.Fatalf("second encodeDeliveryPushResponse() error = %v", err)
	}
	if !bytes.Equal(body, again) {
		t.Fatal("encodeDeliveryPushResponse() is not deterministic")
	}

	got, err := decodeDeliveryPushResponse(body)
	if err != nil {
		t.Fatalf("decodeDeliveryPushResponse() error = %v", err)
	}
	if !reflect.DeepEqual(got, resp) {
		t.Fatalf("decodeDeliveryPushResponse() = %#v, want %#v", got, resp)
	}
}

func TestDeliveryCodecRejectsBadMagicTruncatedAndTrailingBytes(t *testing.T) {
	reqBody, err := encodeDeliveryPushRequest(deliveryPushRequest{Command: testDeliveryPushCommand()})
	if err != nil {
		t.Fatalf("encodeDeliveryPushRequest() error = %v", err)
	}
	respBody, err := encodeDeliveryPushResponse(deliveryPushResponse{Status: rpcStatusOK})
	if err != nil {
		t.Fatalf("encodeDeliveryPushResponse() error = %v", err)
	}

	badReqMagic := append([]byte(nil), reqBody...)
	badReqMagic[0] = 'X'
	if _, err := decodeDeliveryPushRequest(badReqMagic); err == nil {
		t.Fatal("decodeDeliveryPushRequest() accepted bad magic")
	}
	if _, err := decodeDeliveryPushRequest(reqBody[:len(reqBody)-1]); err == nil {
		t.Fatal("decodeDeliveryPushRequest() accepted truncated body")
	}
	if _, err := decodeDeliveryPushRequest(append(append([]byte(nil), reqBody...), 0)); err == nil {
		t.Fatal("decodeDeliveryPushRequest() accepted trailing bytes")
	}

	badRespMagic := append([]byte(nil), respBody...)
	badRespMagic[0] = 'X'
	if _, err := decodeDeliveryPushResponse(badRespMagic); err == nil {
		t.Fatal("decodeDeliveryPushResponse() accepted bad magic")
	}
	if _, err := decodeDeliveryPushResponse(respBody[:len(respBody)-1]); err == nil {
		t.Fatal("decodeDeliveryPushResponse() accepted truncated body")
	}
	if _, err := decodeDeliveryPushResponse(append(append([]byte(nil), respBody...), 0)); err == nil {
		t.Fatal("decodeDeliveryPushResponse() accepted trailing bytes")
	}
}

func testDeliveryPushCommand() runtimedelivery.PushCommand {
	return runtimedelivery.PushCommand{
		OwnerNodeID: 13,
		Envelope: runtimedelivery.Envelope{
			MessageID:         1001,
			MessageSeq:        7,
			ChannelID:         "channel-1",
			ChannelType:       2,
			FromUID:           "sender",
			SenderNodeID:      3,
			SenderSessionID:   33,
			ClientMsgNo:       "client-1",
			RedDot:            true,
			Payload:           []byte{1, 2, 3, 4},
			MessageScopedUIDs: []string{"u1", "u2"},
		},
		Routes: []runtimedelivery.Route{
			testDeliveryRoute("u1", 101),
			testDeliveryRoute("u2", 202),
		},
	}
}

func testDeliveryRoute(uid string, sessionID uint64) runtimedelivery.Route {
	return runtimedelivery.Route{
		UID:         uid,
		OwnerNodeID: 13,
		OwnerBootID: 23,
		OwnerSeq:    sessionID + 1000,
		SessionID:   sessionID,
		DeviceID:    "device-" + uid,
		DeviceFlag:  1,
		DeviceLevel: 2,
	}
}

func TestOnlineDeliveryCodecByteParityAndMutationIsolation(t *testing.T) {
	v1Legacy := testDeliveryPushCommand()
	v1Online := onlineDeliveryPushFromLegacy(v1Legacy)

	v2Legacy := testDeliveryPushCommand()
	v2Legacy.Envelope.Setting = 0x35
	v2Legacy.Envelope.Topic = "alerts"
	v2Legacy.Envelope.Expire = 7200
	v2Legacy.Envelope.ServerTimestampMS = 1700000123456
	v2Legacy.Envelope.SyncOnce = true
	v2Online := onlineDeliveryPushFromLegacy(v2Legacy)

	for _, tc := range []struct {
		name   string
		legacy runtimedelivery.PushCommand
		online onlinedelivery.OwnerPush
	}{
		{name: "v1", legacy: v1Legacy, online: v1Online},
		{name: "v2", legacy: v2Legacy, online: v2Online},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantBytes, err := encodeDeliveryPushRequest(deliveryPushRequest{Command: tc.legacy})
			if err != nil {
				t.Fatalf("encodeDeliveryPushRequest() error = %v", err)
			}
			gotBytes, err := encodeOnlineDeliveryPushRequest(tc.online)
			if err != nil {
				t.Fatalf("encodeOnlineDeliveryPushRequest() error = %v", err)
			}
			if !bytes.Equal(gotBytes, wantBytes) {
				t.Fatalf("online request wire bytes differ from legacy:\ngot:  %x\nwant: %x", gotBytes, wantBytes)
			}
			decoded, err := decodeOnlineDeliveryPushRequest(gotBytes)
			if err != nil {
				t.Fatalf("decodeOnlineDeliveryPushRequest() error = %v", err)
			}
			wantPush := tc.online.Clone()
			if !reflect.DeepEqual(decoded, wantPush) {
				t.Fatalf("decodeOnlineDeliveryPushRequest() = %#v, want %#v", decoded, wantPush)
			}
			clear(gotBytes)
			if !reflect.DeepEqual(decoded, wantPush) {
				t.Fatalf("decoded online request mutated after wire buffer cleared")
			}
		})
	}

	legacyResp := deliveryPushResponse{
		Status: rpcStatusOK,
		Result: runtimedelivery.PushResult{
			Accepted:  []runtimedelivery.Route{testDeliveryRoute("u1", 101)},
			Retryable: []runtimedelivery.Route{testDeliveryRoute("u2", 202)},
			Dropped:   []runtimedelivery.Route{testDeliveryRoute("u3", 303)},
		},
	}
	onlineResp := onlineDeliveryResultFromLegacy(legacyResp.Result)
	wantRespBytes, err := encodeDeliveryPushResponse(legacyResp)
	if err != nil {
		t.Fatalf("encodeDeliveryPushResponse() error = %v", err)
	}
	gotRespBytes, err := encodeOnlineDeliveryPushResponse(rpcStatusOK, onlineResp)
	if err != nil {
		t.Fatalf("encodeOnlineDeliveryPushResponse() error = %v", err)
	}
	if !bytes.Equal(gotRespBytes, wantRespBytes) {
		t.Fatalf("online response wire bytes differ from legacy:\ngot:  %x\nwant: %x", gotRespBytes, wantRespBytes)
	}
	status, decodedResp, err := decodeOnlineDeliveryPushResponse(gotRespBytes)
	if err != nil {
		t.Fatalf("decodeOnlineDeliveryPushResponse() error = %v", err)
	}
	if status != rpcStatusOK || !reflect.DeepEqual(decodedResp, onlineResp) {
		t.Fatalf("decodeOnlineDeliveryPushResponse() = (%q, %#v), want (%q, %#v)", status, decodedResp, rpcStatusOK, onlineResp)
	}
	clear(gotRespBytes)
	if !reflect.DeepEqual(decodedResp, onlineResp) {
		t.Fatalf("decoded online response mutated after wire buffer cleared")
	}
}
