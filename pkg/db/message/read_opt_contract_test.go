package message

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/rowcodec"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

// TestMessageHeaderDecodeFailureModesAndParity verifies that message header
// decoding rejects every malformed input class identically to rowcodec.Scanner
// and preserves field parity for valid envelopes including unknown columns.
func TestMessageHeaderDecodeFailureModesAndParity(t *testing.T) {
	baseRow := testMessageRow()
	baseRow.Payload = []byte(`{"type":1,"content":"hello world"}`)
	baseRow.PayloadSize = uint64(len(baseRow.Payload))
	baseRow.PayloadHash = hashPayload(baseRow.Payload)
	pubMeta, err := publication.EncodeAgentRouting(publication.AgentRouting{
		WakeUIDs: []string{"agent-1"},
		TraceID:  "trace-1",
		HopDepth: 1,
	})
	if err != nil {
		t.Fatalf("EncodeAgentRouting: %v", err)
	}
	baseRow.PublicationMetadata = pubMeta
	key := encodeMessageRowKey(ChannelKey("hdr-contract"), baseRow.MessageSeq, messageHeaderFamilyID)
	validHeader, err := encodeMessageHeader(key, baseRow)
	if err != nil {
		t.Fatalf("encodeMessageHeader: %v", err)
	}

	// Valid decode with matching and non-matching expectations.
	for _, tc := range []struct {
		name string
		ch   string
		from string
	}{
		{name: "no_hints"},
		{name: "matching_hints", ch: baseRow.ChannelID, from: baseRow.FromUID},
		{name: "mismatched_hints", ch: "other-ch", from: "other-uid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got messageRow
			if err := decodeMessageHeaderExpected(key, validHeader, &got, tc.ch, tc.from); err != nil {
				t.Fatalf("decodeMessageHeaderExpected: %v", err)
			}
			if got.MessageID != baseRow.MessageID || got.FramerFlags != baseRow.FramerFlags ||
				got.Setting != baseRow.Setting || got.StreamFlag != baseRow.StreamFlag ||
				got.MsgKey != baseRow.MsgKey || got.Expire != baseRow.Expire ||
				got.ClientSeq != baseRow.ClientSeq || got.ClientMsgNo != baseRow.ClientMsgNo ||
				got.StreamNo != baseRow.StreamNo || got.StreamID != baseRow.StreamID ||
				got.Timestamp != baseRow.Timestamp || got.ChannelID != baseRow.ChannelID ||
				got.ChannelType != baseRow.ChannelType || got.Topic != baseRow.Topic ||
				got.FromUID != baseRow.FromUID || got.PayloadHash != baseRow.PayloadHash ||
				got.PayloadSize != baseRow.PayloadSize || got.ServerTimestampMS != baseRow.ServerTimestampMS ||
				!bytes.Equal(got.Payload, baseRow.Payload) ||
				!bytes.Equal(got.PublicationMetadata, baseRow.PublicationMetadata) {
				t.Fatalf("decoded row mismatch:\ngot:  %+v\nwant: %+v", got, baseRow)
			}
		})
	}

	// Unknown future column and extended column delta (> 15) must decode cleanly.
	t.Run("unknown_future_columns_and_extended_delta", func(t *testing.T) {
		var w rowcodec.Writer
		_ = w.Uint64(messageColumnIDMessageID, 777)
		_ = w.String(messageColumnIDChannelID, "ch-ext")
		_ = w.String(messageColumnIDFromUID, "uid-ext")
		_ = w.RawBytes(messageColumnIDPayload, []byte("ok"))
		_ = w.Uint64(messageColumnIDPayloadHash, hashPayload([]byte("ok")))
		_ = w.Uint64(messageColumnIDPayloadSize, 2)
		_ = w.Uint64(100, 9999)
		_ = w.Bool(120, true)
		_ = w.String(140, "future-string")
		_ = w.Uint8(160, 7)
		_ = w.Int64(180, -42)
		env := rowcodec.Wrap(key, messageValueVersion, rowcodec.CodecColumns, rowcodec.FlagChecksum, w.Bytes())
		var got messageRow
		if err := decodeMessageHeader(key, env, &got); err != nil {
			t.Fatalf("decodeMessageHeader(unknown future cols): %v", err)
		}
		if got.MessageID != 777 || got.ChannelID != "ch-ext" || got.FromUID != "uid-ext" || string(got.Payload) != "ok" {
			t.Fatalf("got = %+v", got)
		}
	})

	// Failure modes: malformed envelopes, corrupt payloads, wrong column types, bad extended deltas.
	makeWrapped := func(payload []byte) []byte {
		return rowcodec.Wrap(key, messageValueVersion, rowcodec.CodecColumns, rowcodec.FlagChecksum, payload)
	}
	wrongTypeBuf := func() []byte {
		var w rowcodec.Writer
		_ = w.String(messageColumnIDMessageID, "not-a-uint64")
		return makeWrapped(w.Bytes())
	}()
	badExtDeltaZero := makeWrapped([]byte{byte(rowcodec.TypeUint64), 0x00, 0x01})
	badExtDeltaOverflow := func() []byte {
		b := []byte{byte(rowcodec.TypeUint64)}
		b = binary.AppendUvarint(b, 70000)
		return makeWrapped(b)
	}()
	truncatedBytesLen := makeWrapped([]byte{byte(1<<4) | byte(rowcodec.TypeBytes), 0x80})
	truncatedBytesBody := makeWrapped([]byte{byte(1<<4) | byte(rowcodec.TypeBytes), 0x10, 'a', 'b'})
	truncatedVarint := makeWrapped([]byte{byte(1<<4) | byte(rowcodec.TypeUint64), 0x80})
	truncatedUint8 := makeWrapped([]byte{byte(2<<4) | byte(rowcodec.TypeUint8)})
	truncatedBool := makeWrapped([]byte{byte(2<<4) | byte(rowcodec.TypeBool)})
	unsupportedType := makeWrapped([]byte{byte(1<<4) | 0x0f})
	zeroMsgID := func() []byte {
		var w rowcodec.Writer
		_ = w.Uint64(messageColumnIDMessageID, 0)
		return makeWrapped(w.Bytes())
	}()
	badPubMeta := func() []byte {
		var w rowcodec.Writer
		_ = w.Uint64(messageColumnIDMessageID, 1)
		_ = w.RawBytes(messageColumnIDPublicationMetadata, []byte{0xff, 0x01})
		return makeWrapped(w.Bytes())
	}()
	badVersion := rowcodec.Wrap(key, messageValueVersion+1, rowcodec.CodecColumns, rowcodec.FlagChecksum, nil)
	badCodec := rowcodec.Wrap(key, messageValueVersion, rowcodec.CodecRaw, rowcodec.FlagChecksum, nil)
	badChecksum := append([]byte(nil), validHeader...)
	badChecksum[len(badChecksum)-1] ^= 0xff

	for _, tc := range []struct {
		name    string
		raw     []byte
		wantErr error
	}{
		{name: "short_envelope", raw: []byte{1, 2, 3}, wantErr: dberrors.ErrCorruptValue},
		{name: "bad_version", raw: badVersion, wantErr: dberrors.ErrCorruptValue},
		{name: "bad_codec", raw: badCodec, wantErr: dberrors.ErrCorruptValue},
		{name: "bad_checksum", raw: badChecksum, wantErr: dberrors.ErrChecksumMismatch},
		{name: "wrong_column_type", raw: wrongTypeBuf, wantErr: dberrors.ErrCorruptValue},
		{name: "bad_ext_delta_zero", raw: badExtDeltaZero, wantErr: dberrors.ErrCorruptValue},
		{name: "bad_ext_delta_overflow", raw: badExtDeltaOverflow, wantErr: dberrors.ErrCorruptValue},
		{name: "truncated_bytes_len", raw: truncatedBytesLen, wantErr: dberrors.ErrCorruptValue},
		{name: "truncated_bytes_body", raw: truncatedBytesBody, wantErr: dberrors.ErrCorruptValue},
		{name: "truncated_varint", raw: truncatedVarint, wantErr: dberrors.ErrCorruptValue},
		{name: "truncated_uint8", raw: truncatedUint8, wantErr: dberrors.ErrCorruptValue},
		{name: "truncated_bool", raw: truncatedBool, wantErr: dberrors.ErrCorruptValue},
		{name: "unsupported_type", raw: unsupportedType, wantErr: dberrors.ErrCorruptValue},
		{name: "zero_message_id", raw: zeroMsgID, wantErr: dberrors.ErrCorruptValue},
		{name: "invalid_pub_metadata", raw: badPubMeta, wantErr: dberrors.ErrCorruptValue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got messageRow
			err := decodeMessageHeader(key, tc.raw, &got)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("decodeMessageHeader(%s) err = %v, want %v", tc.name, err, tc.wantErr)
			}
		})
	}
}

// TestMessageReadPathsOwnershipAlternatingSendersAndLargeBatches verifies
// mutation isolation (including append cap isolation on slab-backed payloads),
// alternating multi-sender FromUID accuracy, and zero-copy read parity across
// GetBySeq, Read, ReadReverse, GetLastVisibleMessage, GetByMessageID,
// ReadPersistedHeadsBatch (>64 channels), and ReadPersistedMessagesBatch.
func TestMessageReadPathsOwnershipAlternatingSendersAndLargeBatches(t *testing.T) {
	ctx := context.Background()
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	// 1. Single channel with 90 messages (> 4 KiB total payloads + strings),
	// alternating across 6 senders, with mix of small, empty, and >2 KiB payloads.
	chID := channel.ChannelID{ID: "chat-alternating", Type: 2}
	st := mustForChannel(t, eng, channel.ChannelKey("2:chat-alternating"), chID)
	log := st.log
	senders := []string{"alice", "bob", "charlie", "dave", "eve", "frank"}
	const msgCount = 90
	expectedPayloads := make([][]byte, msgCount)
	recs := make([]channel.Record, msgCount)
	for i := 0; i < msgCount; i++ {
		var payload []byte
		switch {
		case i%15 == 0:
			payload = nil
		case i%20 == 7:
			payload = bytes.Repeat([]byte{byte('A' + i%26)}, 2048)
		default:
			payload = []byte(fmt.Sprintf(`{"idx":%d,"body":"hello-%04d"}`, i, i))
		}
		expectedPayloads[i] = payload
		recs[i] = buildBenchCompatRecord(channel.Message{
			MessageID:   uint64(10000 + i + 1),
			ChannelID:   chID.ID,
			ChannelType: chID.Type,
			ClientMsgNo: fmt.Sprintf("cmn-%04d", i+1),
			FromUID:     senders[i%len(senders)],
			Payload:     payload,
		})
	}
	if _, err := st.Append(recs); err != nil {
		t.Fatalf("Append: %v", err)
	}

	// Verify GetBySeq, GetByMessageID, GetLastVisibleMessage.
	got1, ok, err := log.GetBySeq(ctx, 1)
	if err != nil || !ok || got1.FromUID != "alice" || got1.ClientMsgNo != "cmn-0001" {
		t.Fatalf("GetBySeq(1) = (%+v, %v, %v)", got1, ok, err)
	}
	gotByID, ok, err := log.GetByMessageID(ctx, 10002)
	if err != nil || !ok || gotByID.MessageSeq != 2 || gotByID.FromUID != "bob" || !bytes.Equal(gotByID.Payload, expectedPayloads[1]) {
		t.Fatalf("GetByMessageID(10002) = (%+v, %v, %v)", gotByID, ok, err)
	}
	lastVis, ok, err := log.GetLastVisibleMessage(ctx, 0)
	if err != nil || !ok || lastVis.MessageSeq != msgCount || lastVis.FromUID != senders[(msgCount-1)%len(senders)] || !bytes.Equal(lastVis.Payload, expectedPayloads[msgCount-1]) {
		t.Fatalf("GetLastVisibleMessage(0) = (%+v, %v, %v)", lastVis, ok, err)
	}
	_, ok, err = log.GetLastVisibleMessage(ctx, msgCount)
	if err != nil || ok {
		t.Fatalf("GetLastVisibleMessage(at tail) = (%v, %v), want (false, nil)", ok, err)
	}

	// Verify forward Read & ReadReverse ordering, sender accuracy, and payload append isolation.
	fwd, err := log.Read(ctx, 1, ReadOptions{Limit: msgCount})
	if err != nil || len(fwd) != msgCount {
		t.Fatalf("Read() = (%d, %v), want %d", len(fwd), err, msgCount)
	}
	rev, err := log.ReadReverse(ctx, msgCount, ReadOptions{Limit: msgCount})
	if err != nil || len(rev) != msgCount {
		t.Fatalf("ReadReverse() = (%d, %v), want %d", len(rev), err, msgCount)
	}
	for i := 0; i < msgCount; i++ {
		wantSender := senders[i%len(senders)]
		wantCMN := fmt.Sprintf("cmn-%04d", i+1)
		if fwd[i].MessageSeq != uint64(i+1) || fwd[i].FromUID != wantSender || fwd[i].ClientMsgNo != wantCMN || !bytes.Equal(fwd[i].Payload, expectedPayloads[i]) {
			t.Fatalf("fwd[%d] mismatch: got (%d, %q, %q, %q)", i, fwd[i].MessageSeq, fwd[i].FromUID, fwd[i].ClientMsgNo, fwd[i].Payload)
		}
		ri := msgCount - 1 - i
		if rev[ri].MessageSeq != uint64(i+1) || rev[ri].FromUID != wantSender || rev[ri].ClientMsgNo != wantCMN || !bytes.Equal(rev[ri].Payload, expectedPayloads[i]) {
			t.Fatalf("rev[%d] mismatch: got (%d, %q, %q, %q)", ri, rev[ri].MessageSeq, rev[ri].FromUID, rev[ri].ClientMsgNo, rev[ri].Payload)
		}
	}

	// Mutating and appending to every even message's Payload must NEVER corrupt odd messages.
	for i := 0; i < len(fwd); i += 2 {
		if len(fwd[i].Payload) > 0 {
			fwd[i].Payload[0] ^= 0xff
		}
		fwd[i].Payload = append(fwd[i].Payload, "MUTATED-APPEND-SHOULD-REALLOC"...)
	}
	for i := 1; i < len(fwd); i += 2 {
		if !bytes.Equal(fwd[i].Payload, expectedPayloads[i]) {
			t.Fatalf("fwd[%d].Payload corrupted by mutating/appending neighbor: got %q want %q", i, fwd[i].Payload, expectedPayloads[i])
		}
	}
	_ = st.Close()

	// 2. Large batch (> 64 channels = 100 channels) through ReadPersistedHeadsBatch
	// and ReadPersistedMessagesBatch crossing multiple 4 KiB slabs and pooling boundaries.
	const numChannels = 100
	headItems := make([]PersistedHeadBatchItem, numChannels)
	msgItems := make([]PersistedMessageBatchItem, numChannels)
	for i := 0; i < numChannels; i++ {
		cid := fmt.Sprintf("batch-ch-%03d", i)
		ckey := channel.ChannelKey("2:" + cid)
		cidObj := channel.ChannelID{ID: cid, Type: 2}
		chSt := mustForChannel(t, eng, ckey, cidObj)
		chRecs := make([]channel.Record, 4)
		for m := 0; m < 4; m++ {
			payload := []byte(fmt.Sprintf(`{"ch":%d,"m":%d,"text":"payload-content-%03d-%d"}`, i, m, i, m))
			if m == 3 && i%25 == 0 {
				payload = bytes.Repeat([]byte{'L'}, 2048)
			}
			chRecs[m] = buildBenchCompatRecord(channel.Message{
				MessageID:   uint64(100000 + (i+1)*100 + m + 1),
				ChannelID:   cid,
				ChannelType: 2,
				ClientMsgNo: fmt.Sprintf("b-cmn-%03d-%d", i, m),
				FromUID:     senders[(i+m)%len(senders)],
				Payload:     payload,
			})
		}
		if _, err := chSt.Append(chRecs); err != nil {
			t.Fatalf("Append(%d): %v", i, err)
		}
		if _, err := chSt.LoadRetentionState(); err != nil {
			t.Fatalf("LoadRetentionState(%d): %v", i, err)
		}
		if _, err := chSt.CountOrdinaryMessages(ctx, 0, 4); err != nil {
			t.Fatalf("CountOrdinaryMessages(%d): %v", i, err)
		}
		_ = chSt.Close()
		headItems[i] = PersistedHeadBatchItem{
			Key:             []byte(ckey),
			ID:              cidObj,
			SenderUID:       "alice",
			MaxMessageBytes: 1 << 20,
		}
		msgItems[i] = PersistedMessageBatchItem{
			Key:      []byte(ckey),
			ID:       cidObj,
			FromSeq:  4,
			Limit:    4,
			MaxBytes: 1 << 20,
			Reverse:  true,
		}
	}

	headOut := make([]PersistedHeadBatchOutcome, numChannels)
	if err := eng.ReadPersistedHeadsBatch(ctx, headItems, headOut); err != nil {
		t.Fatalf("ReadPersistedHeadsBatch: %v", err)
	}
	for i := 0; i < numChannels; i++ {
		if !headOut[i].Hit || !headOut[i].Found || headOut[i].Err != nil {
			t.Fatalf("headOut[%d] = %+v", i, headOut[i])
		}
		wantCMN := fmt.Sprintf("b-cmn-%03d-3", i)
		wantSender := senders[(i+3)%len(senders)]
		if headOut[i].Message.ClientMsgNo != wantCMN || headOut[i].Message.FromUID != wantSender || headOut[i].Message.MessageSeq != 4 {
			t.Fatalf("headOut[%d].Message = (%q, %q, %d), want (%q, %q, 4)",
				i, headOut[i].Message.ClientMsgNo, headOut[i].Message.FromUID, headOut[i].Message.MessageSeq, wantCMN, wantSender)
		}
	}
	// Verify head payload append isolation.
	for i := 0; i < numChannels; i += 2 {
		headOut[i].Message.Payload = append(headOut[i].Message.Payload, "MUTATED"...)
	}
	for i := 1; i < numChannels; i += 2 {
		var want []byte
		if i%25 == 0 {
			want = bytes.Repeat([]byte{'L'}, 2048)
		} else {
			want = []byte(fmt.Sprintf(`{"ch":%d,"m":3,"text":"payload-content-%03d-3"}`, i, i))
		}
		if !bytes.Equal(headOut[i].Message.Payload, want) {
			t.Fatalf("headOut[%d].Payload corrupted: len=%d want len=%d", i, len(headOut[i].Message.Payload), len(want))
		}
	}

	msgOut := make([]PersistedMessageBatchOutcome, numChannels)
	exceeded, err := eng.ReadPersistedMessagesBatch(ctx, msgItems, 8<<20, msgOut, nil)
	if err != nil || exceeded {
		t.Fatalf("ReadPersistedMessagesBatch: exceeded=%v err=%v", exceeded, err)
	}
	for i := 0; i < numChannels; i++ {
		if !msgOut[i].Hit || msgOut[i].Err != nil || len(msgOut[i].Messages) != 4 {
			t.Fatalf("msgOut[%d] = (hit=%v err=%v len=%d)", i, msgOut[i].Hit, msgOut[i].Err, len(msgOut[i].Messages))
		}
		for k, msg := range msgOut[i].Messages {
			m := 3 - k
			wantCMN := fmt.Sprintf("b-cmn-%03d-%d", i, m)
			wantSender := senders[(i+m)%len(senders)]
			if msg.ClientMsgNo != wantCMN || msg.FromUID != wantSender || msg.MessageSeq != uint64(m+1) {
				t.Fatalf("msgOut[%d][%d] = (%q, %q, %d), want (%q, %q, %d)",
					i, k, msg.ClientMsgNo, msg.FromUID, msg.MessageSeq, wantCMN, wantSender, m+1)
			}
		}
	}
}

func BenchmarkReadScanAlternatingTwoSenders100(b *testing.B) {
	ctx := context.Background()
	eng, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer eng.Close()
	chID := channel.ChannelID{ID: "u_alice@u_bob", Type: 1}
	st := mustForChannel(b, eng, channel.ChannelKey("1:u_alice@u_bob"), chID)
	defer st.Close()
	log := st.log
	payload := []byte(`{"type":1,"content":"hello alternating person chat message"}`)
	recs := make([]channel.Record, 100)
	for i := 0; i < 100; i++ {
		from := "u_alice"
		if i%2 == 1 {
			from = "u_bob"
		}
		recs[i] = buildBenchCompatRecord(channel.Message{
			MessageID:   uint64(i + 1),
			ChannelID:   chID.ID,
			ChannelType: chID.Type,
			ClientMsgNo: fmt.Sprintf("cmn-%04d", i+1),
			FromUID:     from,
			Payload:     payload,
		})
	}
	if _, err := st.Append(recs); err != nil {
		b.Fatalf("Append: %v", err)
	}
	b.Run("ReadReverse100", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			msgs, err := log.ReadReverse(ctx, 100, ReadOptions{Limit: 100})
			if err != nil || len(msgs) != 100 {
				b.Fatalf("ReadReverse = (%d, %v)", len(msgs), err)
			}
		}
	})
	b.Run("GetLastVisibleMessage", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			msg, ok, err := log.GetLastVisibleMessage(ctx, 0)
			if err != nil || !ok || msg.MessageSeq != 100 {
				b.Fatalf("GetLastVisibleMessage = (%d, %v, %v)", msg.MessageSeq, ok, err)
			}
		}
	})
}
