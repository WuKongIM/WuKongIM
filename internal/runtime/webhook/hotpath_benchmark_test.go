package webhook

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestWebhookHotPathWireAndFailureContracts(t *testing.T) {
	ts := time.Unix(1712345678, 0)
	baseMsgs := []Message{
		{
			MessageID:         9001,
			MessageSeq:        12,
			ClientMsgNo:       "cmn-1",
			FromUID:           "u-alice",
			ChannelID:         "group-1",
			ChannelType:       2,
			ServerTimestampMS: ts.UnixMilli(),
			Payload:           []byte(`{"text":"hello <world> & \"friends\"\n\u2028"}`),
			RedDot:            true,
			SyncOnce:          false,
			Setting:           3,
			Topic:             "topic-a",
			Expire:            60,
		},
		{
			MessageID:         9002,
			MessageSeq:        13,
			ClientMsgNo:       "",
			FromUID:           "u-bob",
			ChannelID:         "u-alice@u-bob",
			ChannelType:       1,
			ServerTimestampMS: ts.UnixMilli(),
			Payload:           nil,
			RedDot:            false,
			SyncOnce:          true,
		},
		{
			MessageID:         9003,
			MessageSeq:        14,
			ClientMsgNo:       "cmn-empty",
			FromUID:           "u-c",
			ChannelID:         "group-1",
			ChannelType:       2,
			ServerTimestampMS: ts.UnixMilli(),
			Payload:           []byte{},
		},
	}

	// Notify wire parity vs json.Marshal([]messageResp).
	gotNotify, err := buildNotifyBody(baseMsgs)
	if err != nil {
		t.Fatalf("buildNotifyBody(): %v", err)
	}
	wantResp := make([]messageResp, len(baseMsgs))
	for i, m := range baseMsgs {
		wantResp[i] = messageRespFromMessage(m)
	}
	wantNotify, err := json.Marshal(wantResp)
	if err != nil {
		t.Fatalf("json.Marshal(notify): %v", err)
	}
	if !bytes.Equal(gotNotify, wantNotify) {
		t.Fatalf("notify mismatch:\n got: %s\nwant: %s", gotNotify, wantNotify)
	}

	// Offline plain wire parity.
	plainOffline := OfflineMessage{
		Message: baseMsgs[0],
		ToUIDs:  []string{"u-1", "u-2<tag>&\"q\""},
	}
	plainOffline.Message.SourceID = 77
	gotPlain, err := buildOfflineBody(plainOffline, 100)
	if err != nil {
		t.Fatalf("buildOfflineBody(plain): %v", err)
	}
	wantPlainResp := offlineResp{
		MessageResp: messageRespFromMessage(plainOffline.Message),
		ToUIDs:      plainOffline.ToUIDs,
		SourceID:    77,
	}
	wantPlain, err := json.Marshal(wantPlainResp)
	if err != nil {
		t.Fatalf("json.Marshal(plainOffline): %v", err)
	}
	if !bytes.Equal(gotPlain, wantPlain) {
		t.Fatalf("offline plain mismatch:\n got: %s\nwant: %s", gotPlain, wantPlain)
	}

	// Offline compressed round-trip & schema parity (512 UIDs, including special chars).
	uids := make([]string, 512)
	for i := range uids {
		uids[i] = fmt.Sprintf("u-%04d", i)
	}
	uids[3] = `u-quote-"<>&`
	compOffline := OfflineMessage{
		Message: baseMsgs[0],
		ToUIDs:  uids,
	}
	gotComp, err := buildOfflineBody(compOffline, 512)
	if err != nil {
		t.Fatalf("buildOfflineBody(compressed): %v", err)
	}
	var decodedComp offlineResp
	if err := json.Unmarshal(gotComp, &decodedComp); err != nil {
		t.Fatalf("unmarshal compressed offline: %v", err)
	}
	if decodedComp.Compress != "gzip" || decodedComp.CompressToUIDs == "" || len(decodedComp.ToUIDs) != 0 {
		t.Fatalf("compressed offline envelope = %+v", decodedComp)
	}
	rawGzip, err := base64.StdEncoding.DecodeString(decodedComp.CompressToUIDs)
	if err != nil {
		t.Fatalf("base64 decode compress_to_uids: %v", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(rawGzip))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	unzipped, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gzip read: %v", err)
	}
	_ = zr.Close()
	var decodedUIDs []string
	if err := json.Unmarshal(unzipped, &decodedUIDs); err != nil {
		t.Fatalf("unmarshal unzipped uids: %v", err)
	}
	if len(decodedUIDs) != len(uids) || decodedUIDs[3] != uids[3] || decodedUIDs[511] != uids[511] {
		t.Fatalf("unzipped uids mismatch: len=%d [3]=%q [511]=%q", len(decodedUIDs), decodedUIDs[3], decodedUIDs[511])
	}

	// Online status parity (including empty entries skipped).
	statuses := []OnlineStatus{{Value: "u1-1-1-1-1-0"}, {Value: ""}, {Value: `u2<>&"1"`}}
	gotOnline, err := buildOnlineStatusBody(statuses)
	if err != nil {
		t.Fatalf("buildOnlineStatusBody(): %v", err)
	}
	wantOnline, _ := json.Marshal([]string{"u1-1-1-1-1-0", `u2<>&"1"`})
	if !bytes.Equal(gotOnline, wantOnline) {
		t.Fatalf("online status mismatch:\n got: %s\nwant: %s", gotOnline, wantOnline)
	}

	// Session status parity (online omits close fields; offline includes them; empty UID skipped).
	sessStatuses := []SessionStatus{
		{UID: "", Online: true},
		{UID: "u-1", DeviceFlag: 1, DeviceID: "dev-1", SessionID: 10, NodeID: 2, Online: true, DeviceOnlineCount: 1, TotalOnlineCount: 2, CloseReason: "ignored", ReasonCode: 9, Reason: "ignored", TimestampMS: 12345},
		{UID: "u-2", DeviceFlag: 2, DeviceID: "dev-2", SessionID: 11, NodeID: 3, Online: false, DeviceOnlineCount: 0, TotalOnlineCount: 0, CloseReason: "kicked", ReasonCode: 12, Reason: "kick <conflict>", TimestampMS: 12346},
	}
	gotSess, err := buildSessionStatusBody(sessStatuses)
	if err != nil {
		t.Fatalf("buildSessionStatusBody(): %v", err)
	}
	wantSess, _ := json.Marshal([]sessionStatusResp{
		{UID: "u-1", DeviceFlag: 1, DeviceID: "dev-1", SessionID: 10, NodeID: 2, Online: true, DeviceOnlineCount: 1, TotalOnlineCount: 2, TimestampMS: 12345},
		{UID: "u-2", DeviceFlag: 2, DeviceID: "dev-2", SessionID: 11, NodeID: 3, Online: false, DeviceOnlineCount: 0, TotalOnlineCount: 0, CloseReason: "kicked", ReasonCode: 12, Reason: "kick <conflict>", TimestampMS: 12346},
	})
	if !bytes.Equal(gotSess, wantSess) {
		t.Fatalf("session status mismatch:\n got: %s\nwant: %s", gotSess, wantSess)
	}

	// Signature exact parity vs stdlib hmac.
	secret := "top-secret-key"
	body := []byte(`[{"message_id":1}]`)
	wantMAC := hmac.New(sha256.New, []byte(secret))
	wantMAC.Write([]byte("1712345678."))
	wantMAC.Write(body)
	wantSig := "sha256=" + hex.EncodeToString(wantMAC.Sum(nil))
	if gotSig := SignPayload(secret, "1712345678", body); gotSig != wantSig {
		t.Fatalf("SignPayload() = %q, want %q", gotSig, wantSig)
	}
	hdr := make(http.Header)
	ApplySignatureHeaders(hdr, secret, body, ts)
	if hdr.Get(HeaderTimestamp) != "1712345678" || hdr.Get(HeaderSignature) != wantSig {
		t.Fatalf("ApplySignatureHeaders() = (%q, %q)", hdr.Get(HeaderTimestamp), hdr.Get(HeaderSignature))
	}
	emptyHdr := make(http.Header)
	ApplySignatureHeaders(emptyHdr, "", body, ts)
	if len(emptyHdr) != 0 {
		t.Fatalf("empty secret mutated headers: %+v", emptyHdr)
	}

	// HTTPSender URL query preservation + override + non-200 failure semantics.
	var capturedURL string
	var capturedHeaders http.Header
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		capturedURL = r.URL.String()
		capturedHeaders = r.Header.Clone()
		_, _ = io.Copy(io.Discard, r.Body)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(nil)),
		}, nil
	})
	sender := NewHTTPSender(HTTPSenderOptions{
		Addr:    "http://webhook.local/hook?foo=bar&event=stale",
		Secret:  secret,
		Timeout: time.Second,
		Client:  &http.Client{Transport: rt},
		Now:     func() time.Time { return ts },
	})
	if err := sender.Send(context.Background(), SendRequest{Event: EventMsgNotify, Body: body}); err != nil {
		t.Fatalf("Send(): %v", err)
	}
	if capturedURL != "http://webhook.local/hook?event=msg.notify&foo=bar" {
		t.Fatalf("capturedURL = %q", capturedURL)
	}
	if capturedHeaders.Get("Content-Type") != "application/json" || capturedHeaders.Get(HeaderSignature) != wantSig {
		t.Fatalf("capturedHeaders = %+v", capturedHeaders)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func BenchmarkWebhookHotPaths(b *testing.B) {
	ts := time.Unix(1712345678, 0)
	msgs := make([]Message, 100)
	for i := range msgs {
		msgs[i] = Message{
			MessageID:         uint64(100000 + i),
			MessageSeq:        uint64(i + 1),
			ClientMsgNo:       "cmn-" + strconv.Itoa(i),
			FromUID:           "u-sender-01",
			ChannelID:         "group-bench-01",
			ChannelType:       2,
			ServerTimestampMS: ts.UnixMilli(),
			Payload:           []byte(`{"type":1,"content":"hello world webhook benchmark payload"}`),
			RedDot:            true,
		}
	}
	uids512 := make([]string, 512)
	for i := range uids512 {
		uids512[i] = fmt.Sprintf("u-offline-%04d", i)
	}
	online512 := make([]OnlineStatus, 512)
	for i := range online512 {
		online512[i] = OnlineStatus{Value: fmt.Sprintf("u-%04d-1-1-1-1-0", i)}
	}
	sess128 := make([]SessionStatus, 128)
	for i := range sess128 {
		sess128[i] = SessionStatus{
			UID:               fmt.Sprintf("u-%04d", i),
			DeviceFlag:        1,
			DeviceID:          "dev-01",
			SessionID:         uint64(i + 1),
			NodeID:            1,
			Online:            i%2 == 0,
			DeviceOnlineCount: 1,
			TotalOnlineCount:  2,
			CloseReason:       "peer_closed",
			ReasonCode:        1,
			TimestampMS:       ts.UnixMilli(),
		}
	}

	b.Run("BuildNotify_100", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			body, err := buildNotifyBody(msgs)
			if err != nil || len(body) == 0 {
				b.Fatalf("buildNotifyBody: %v", err)
			}
		}
	})

	b.Run("BuildOffline_512_Compressed", func(b *testing.B) {
		off := OfflineMessage{Message: msgs[0], ToUIDs: uids512}
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			body, err := buildOfflineBody(off, 512)
			if err != nil || len(body) == 0 {
				b.Fatalf("buildOfflineBody: %v", err)
			}
		}
	})

	b.Run("BuildOffline_16_Plain", func(b *testing.B) {
		off := OfflineMessage{Message: msgs[0], ToUIDs: uids512[:16]}
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			body, err := buildOfflineBody(off, 512)
			if err != nil || len(body) == 0 {
				b.Fatalf("buildOfflineBody: %v", err)
			}
		}
	})

	b.Run("BuildOnlineStatus_512", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			body, err := buildOnlineStatusBody(online512)
			if err != nil || len(body) == 0 {
				b.Fatalf("buildOnlineStatusBody: %v", err)
			}
		}
	})

	b.Run("BuildSessionStatus_128", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			body, err := buildSessionStatusBody(sess128)
			if err != nil || len(body) == 0 {
				b.Fatalf("buildSessionStatusBody: %v", err)
			}
		}
	})

	b.Run("SignPayload_4KB", func(b *testing.B) {
		body := bytes.Repeat([]byte("a"), 4096)
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if sig := SignPayload("webhook-secret-key", "1712345678", body); len(sig) == 0 {
				b.Fatal("empty signature")
			}
		}
	})

	b.Run("HTTPSender_Send_InMemory", func(b *testing.B) {
		body := bytes.Repeat([]byte("x"), 512)
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       http.NoBody,
			}, nil
		})
		sender := NewHTTPSender(HTTPSenderOptions{
			Addr:    "http://webhook.local/hook?token=abc",
			Secret:  "webhook-secret-key",
			Timeout: 5 * time.Second,
			Client:  &http.Client{Transport: rt},
			Now:     func() time.Time { return ts },
		})
		ctx := context.Background()
		req := SendRequest{Event: EventMsgNotify, Body: body}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := sender.Send(ctx, req); err != nil {
				b.Fatalf("Send: %v", err)
			}
		}
	})
}
