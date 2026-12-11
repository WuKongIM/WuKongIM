package message

import (
	"encoding/binary"
	"fmt"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/rowcodec"
)

const messageValueVersion byte = 1

func encodeMessageHeader(key []byte, row messageRow) ([]byte, error) {
	row = normalizeMessageRow(row)
	if err := row.validate(); err != nil {
		return nil, err
	}
	var w rowcodec.Writer
	if err := w.Uint64(messageColumnIDMessageID, row.MessageID); err != nil {
		return nil, err
	}
	if err := w.Uint8(messageColumnIDFramerFlags, row.FramerFlags); err != nil {
		return nil, err
	}
	if err := w.Uint8(messageColumnIDSetting, row.Setting); err != nil {
		return nil, err
	}
	if err := w.Uint8(messageColumnIDStreamFlag, row.StreamFlag); err != nil {
		return nil, err
	}
	if err := w.String(messageColumnIDMsgKey, row.MsgKey); err != nil {
		return nil, err
	}
	if err := w.Uint64(messageColumnIDExpire, row.Expire); err != nil {
		return nil, err
	}
	if err := w.Uint64(messageColumnIDClientSeq, row.ClientSeq); err != nil {
		return nil, err
	}
	if err := w.String(messageColumnIDClientMsgNo, row.ClientMsgNo); err != nil {
		return nil, err
	}
	if err := w.String(messageColumnIDStreamNo, row.StreamNo); err != nil {
		return nil, err
	}
	if err := w.Uint64(messageColumnIDStreamID, row.StreamID); err != nil {
		return nil, err
	}
	if err := w.Int64(messageColumnIDTimestamp, row.Timestamp); err != nil {
		return nil, err
	}
	if err := w.String(messageColumnIDChannelID, row.ChannelID); err != nil {
		return nil, err
	}
	if err := w.Uint8(messageColumnIDChannelType, row.ChannelType); err != nil {
		return nil, err
	}
	if err := w.String(messageColumnIDTopic, row.Topic); err != nil {
		return nil, err
	}
	if err := w.String(messageColumnIDFromUID, row.FromUID); err != nil {
		return nil, err
	}
	if err := w.Uint64(messageColumnIDPayloadHash, row.PayloadHash); err != nil {
		return nil, err
	}
	if err := w.Uint64(messageColumnIDPayloadSize, row.PayloadSize); err != nil {
		return nil, err
	}
	if err := w.RawBytes(messageColumnIDPayload, row.Payload); err != nil {
		return nil, err
	}
	if err := w.Int64(messageColumnIDServerTimestampMS, row.ServerTimestampMS); err != nil {
		return nil, err
	}
	if len(row.PublicationMetadata) != 0 {
		if err := w.RawBytes(messageColumnIDPublicationMetadata, row.PublicationMetadata); err != nil {
			return nil, err
		}
	}
	return rowcodec.Wrap(key, messageValueVersion, rowcodec.CodecColumns, rowcodec.FlagChecksum, w.Bytes()), nil
}

func encodedMessageHeaderLen(row messageRow) int {
	row = normalizeMessageRow(row)
	payloadLen := 0
	var last uint16
	payloadLen += encodedUint64ColumnLen(&last, messageColumnIDMessageID, row.MessageID)
	payloadLen += encodedUint8ColumnLen(&last, messageColumnIDFramerFlags, row.FramerFlags)
	payloadLen += encodedUint8ColumnLen(&last, messageColumnIDSetting, row.Setting)
	payloadLen += encodedUint8ColumnLen(&last, messageColumnIDStreamFlag, row.StreamFlag)
	payloadLen += encodedStringColumnLen(&last, messageColumnIDMsgKey, row.MsgKey)
	payloadLen += encodedUint64ColumnLen(&last, messageColumnIDExpire, row.Expire)
	payloadLen += encodedUint64ColumnLen(&last, messageColumnIDClientSeq, row.ClientSeq)
	payloadLen += encodedStringColumnLen(&last, messageColumnIDClientMsgNo, row.ClientMsgNo)
	payloadLen += encodedStringColumnLen(&last, messageColumnIDStreamNo, row.StreamNo)
	payloadLen += encodedUint64ColumnLen(&last, messageColumnIDStreamID, row.StreamID)
	payloadLen += encodedInt64ColumnLen(&last, messageColumnIDTimestamp, row.Timestamp)
	payloadLen += encodedStringColumnLen(&last, messageColumnIDChannelID, row.ChannelID)
	payloadLen += encodedUint8ColumnLen(&last, messageColumnIDChannelType, row.ChannelType)
	payloadLen += encodedStringColumnLen(&last, messageColumnIDTopic, row.Topic)
	payloadLen += encodedStringColumnLen(&last, messageColumnIDFromUID, row.FromUID)
	payloadLen += encodedUint64ColumnLen(&last, messageColumnIDPayloadHash, row.PayloadHash)
	payloadLen += encodedUint64ColumnLen(&last, messageColumnIDPayloadSize, row.PayloadSize)
	payloadLen += encodedBytesColumnLen(&last, messageColumnIDPayload, row.Payload)
	payloadLen += encodedInt64ColumnLen(&last, messageColumnIDServerTimestampMS, row.ServerTimestampMS)
	if len(row.PublicationMetadata) != 0 {
		payloadLen += encodedBytesColumnLen(&last, messageColumnIDPublicationMetadata, row.PublicationMetadata)
	}
	return rowcodec.EnvelopeLen(payloadLen)
}

func encodeMessageHeaderTo(dst []byte, key []byte, row messageRow) error {
	row = normalizeMessageRow(row)
	if err := row.validate(); err != nil {
		return err
	}
	if len(dst) != encodedMessageHeaderLen(row) {
		return dberrors.ErrInvalidArgument
	}
	payload := dst[rowcodec.EnvelopeLen(0):]
	pos := 0
	var last uint16
	pos = putUint64Column(payload, pos, &last, messageColumnIDMessageID, row.MessageID)
	pos = putUint8Column(payload, pos, &last, messageColumnIDFramerFlags, row.FramerFlags)
	pos = putUint8Column(payload, pos, &last, messageColumnIDSetting, row.Setting)
	pos = putUint8Column(payload, pos, &last, messageColumnIDStreamFlag, row.StreamFlag)
	pos = putStringColumn(payload, pos, &last, messageColumnIDMsgKey, row.MsgKey)
	pos = putUint64Column(payload, pos, &last, messageColumnIDExpire, row.Expire)
	pos = putUint64Column(payload, pos, &last, messageColumnIDClientSeq, row.ClientSeq)
	pos = putStringColumn(payload, pos, &last, messageColumnIDClientMsgNo, row.ClientMsgNo)
	pos = putStringColumn(payload, pos, &last, messageColumnIDStreamNo, row.StreamNo)
	pos = putUint64Column(payload, pos, &last, messageColumnIDStreamID, row.StreamID)
	pos = putInt64Column(payload, pos, &last, messageColumnIDTimestamp, row.Timestamp)
	pos = putStringColumn(payload, pos, &last, messageColumnIDChannelID, row.ChannelID)
	pos = putUint8Column(payload, pos, &last, messageColumnIDChannelType, row.ChannelType)
	pos = putStringColumn(payload, pos, &last, messageColumnIDTopic, row.Topic)
	pos = putStringColumn(payload, pos, &last, messageColumnIDFromUID, row.FromUID)
	pos = putUint64Column(payload, pos, &last, messageColumnIDPayloadHash, row.PayloadHash)
	pos = putUint64Column(payload, pos, &last, messageColumnIDPayloadSize, row.PayloadSize)
	pos = putBytesColumn(payload, pos, &last, messageColumnIDPayload, row.Payload)
	pos = putInt64Column(payload, pos, &last, messageColumnIDServerTimestampMS, row.ServerTimestampMS)
	if len(row.PublicationMetadata) != 0 {
		pos = putBytesColumn(payload, pos, &last, messageColumnIDPublicationMetadata, row.PublicationMetadata)
	}
	if pos != len(payload) {
		return dberrors.ErrInvalidArgument
	}
	return rowcodec.WrapTo(dst, key, messageValueVersion, rowcodec.CodecColumns, rowcodec.FlagChecksum, payload)
}

func decodeMessageHeader(key []byte, value []byte, row *messageRow) error {
	return decodeMessageHeaderExpected(key, value, row, "", "")
}

func decodeMessageHeaderExpected(key []byte, value []byte, row *messageRow, expectedChannelID, expectedFromUID string) error {
	_, err := decodeMessageHeaderFast(key, value, row, expectedChannelID, expectedFromUID, nil, nil, false, false)
	return err
}

// deferredRowStrings holds borrowed slices into a Pebble ValueView when batch
// callers defer ClientMsgNo and/or FromUID string materialization into a shared
// 4 KiB stringChunkPool.
type deferredRowStrings struct {
	clientMsgNo []byte
	fromUID     []byte
}

// decodeMessageHeaderFast decodes one durable message header envelope directly
// without per-column rowcodec.Scanner overhead. When deferClientMsgNo or
// deferFromUID is true and PublicationMetadata is empty, unmatched slices are
// returned borrowed into value so batch callers can pack them into 4 KiB chunks.
func decodeMessageHeaderFast(
	key []byte,
	value []byte,
	row *messageRow,
	expectedChannelID string,
	expectedFromUID string,
	senders *senderCache,
	byteArena *readByteArena,
	deferClientMsgNo bool,
	deferFromUID bool,
) (deferredRowStrings, error) {
	if row == nil {
		return deferredRowStrings{}, dberrors.ErrInvalidArgument
	}
	env, err := rowcodec.UnwrapBorrowed(key, value)
	if err != nil {
		return deferredRowStrings{}, err
	}
	if env.Version != messageValueVersion || env.Codec != rowcodec.CodecColumns {
		return deferredRowStrings{}, fmt.Errorf("%w: invalid message header envelope", dberrors.ErrCorruptValue)
	}

	data := env.Payload
	var (
		colID          uint16
		rawMsgKey      []byte
		rawClientMsgNo []byte
		rawStreamNo    []byte
		rawChannelID   []byte
		rawTopic       []byte
		rawFromUID     []byte
		rawCount       int
		rawBytes       int
	)
	for len(data) > 0 {
		tag := data[0]
		data = data[1:]
		delta := uint16(tag >> 4)
		typ := rowcodec.Type(tag & 0x0f)
		if delta == 0 {
			ext, rest, ok := fastReadUvarint(data)
			if !ok || ext == 0 || ext > uint64(^uint16(0)) {
				return deferredRowStrings{}, fmt.Errorf("%w: invalid extended column delta", dberrors.ErrCorruptValue)
			}
			delta = uint16(ext)
			data = rest
		}
		colID += delta

		var (
			valBytes []byte
			valU64   uint64
			valU8    uint8
		)
		switch typ {
		case rowcodec.TypeString, rowcodec.TypeBytes:
			length, rest, ok := fastReadUvarint(data)
			if !ok {
				return deferredRowStrings{}, fmt.Errorf("%w: invalid bytes length", dberrors.ErrCorruptValue)
			}
			if uint64(len(rest)) < length {
				return deferredRowStrings{}, fmt.Errorf("%w: bytes payload truncated", dberrors.ErrCorruptValue)
			}
			valBytes = rest[:length]
			data = rest[length:]
		case rowcodec.TypeInt64, rowcodec.TypeUint64:
			v, rest, ok := fastReadUvarint(data)
			if !ok {
				return deferredRowStrings{}, fmt.Errorf("%w: invalid varint", dberrors.ErrCorruptValue)
			}
			valU64 = v
			data = rest
		case rowcodec.TypeBool:
			if len(data) < 1 {
				return deferredRowStrings{}, fmt.Errorf("%w: bool payload truncated", dberrors.ErrCorruptValue)
			}
			data = data[1:]
		case rowcodec.TypeUint8:
			if len(data) < 1 {
				return deferredRowStrings{}, fmt.Errorf("%w: uint8 payload truncated", dberrors.ErrCorruptValue)
			}
			valU8 = data[0]
			data = data[1:]
		default:
			return deferredRowStrings{}, fmt.Errorf("%w: unsupported value type %d", dberrors.ErrCorruptValue, typ)
		}

		switch colID {
		case messageColumnIDMessageID:
			if typ != rowcodec.TypeUint64 {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeUint64)
			}
			row.MessageID = valU64
		case messageColumnIDFramerFlags:
			if typ != rowcodec.TypeUint8 {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeUint8)
			}
			row.FramerFlags = valU8
		case messageColumnIDSetting:
			if typ != rowcodec.TypeUint8 {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeUint8)
			}
			row.Setting = valU8
		case messageColumnIDStreamFlag:
			if typ != rowcodec.TypeUint8 {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeUint8)
			}
			row.StreamFlag = valU8
		case messageColumnIDMsgKey:
			if typ != rowcodec.TypeString {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeString)
			}
			if len(valBytes) == 0 {
				row.MsgKey = ""
			} else {
				rawMsgKey = valBytes
				rawCount++
				rawBytes += len(valBytes)
			}
		case messageColumnIDExpire:
			if typ != rowcodec.TypeUint64 {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeUint64)
			}
			row.Expire = valU64
		case messageColumnIDClientSeq:
			if typ != rowcodec.TypeUint64 {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeUint64)
			}
			row.ClientSeq = valU64
		case messageColumnIDClientMsgNo:
			if typ != rowcodec.TypeString {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeString)
			}
			if len(valBytes) == 0 {
				row.ClientMsgNo = ""
			} else {
				rawClientMsgNo = valBytes
				rawCount++
				rawBytes += len(valBytes)
			}
		case messageColumnIDStreamNo:
			if typ != rowcodec.TypeString {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeString)
			}
			if len(valBytes) == 0 {
				row.StreamNo = ""
			} else {
				rawStreamNo = valBytes
				rawCount++
				rawBytes += len(valBytes)
			}
		case messageColumnIDStreamID:
			if typ != rowcodec.TypeUint64 {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeUint64)
			}
			row.StreamID = valU64
		case messageColumnIDTimestamp:
			if typ != rowcodec.TypeInt64 {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeInt64)
			}
			row.Timestamp = decodeZigZagInt64(valU64)
		case messageColumnIDChannelID:
			if typ != rowcodec.TypeString {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeString)
			}
			if len(valBytes) == 0 {
				row.ChannelID = ""
			} else if len(expectedChannelID) == len(valBytes) && string(valBytes) == expectedChannelID {
				row.ChannelID = expectedChannelID
			} else {
				rawChannelID = valBytes
				rawCount++
				rawBytes += len(valBytes)
			}
		case messageColumnIDChannelType:
			if typ != rowcodec.TypeUint8 {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeUint8)
			}
			row.ChannelType = valU8
		case messageColumnIDTopic:
			if typ != rowcodec.TypeString {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeString)
			}
			if len(valBytes) == 0 {
				row.Topic = ""
			} else {
				rawTopic = valBytes
				rawCount++
				rawBytes += len(valBytes)
			}
		case messageColumnIDFromUID:
			if typ != rowcodec.TypeString {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeString)
			}
			if len(valBytes) == 0 {
				row.FromUID = ""
			} else if len(expectedFromUID) == len(valBytes) && string(valBytes) == expectedFromUID {
				row.FromUID = expectedFromUID
			} else if senders != nil {
				if matched, ok := senders.match(valBytes); ok {
					row.FromUID = matched
				} else {
					rawFromUID = valBytes
					rawCount++
					rawBytes += len(valBytes)
				}
			} else {
				rawFromUID = valBytes
				rawCount++
				rawBytes += len(valBytes)
			}
		case messageColumnIDPayloadHash:
			if typ != rowcodec.TypeUint64 {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeUint64)
			}
			row.PayloadHash = valU64
		case messageColumnIDPayloadSize:
			if typ != rowcodec.TypeUint64 {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeUint64)
			}
			row.PayloadSize = valU64
		case messageColumnIDPayload:
			if typ != rowcodec.TypeBytes {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeBytes)
			}
			if byteArena != nil {
				row.Payload = byteArena.copyBytes(valBytes)
			} else if len(valBytes) > 0 {
				row.Payload = append([]byte(nil), valBytes...)
			} else {
				row.Payload = nil
			}
		case messageColumnIDPublicationMetadata:
			if typ != rowcodec.TypeBytes {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeBytes)
			}
			if byteArena != nil {
				row.PublicationMetadata = byteArena.copyBytes(valBytes)
			} else if len(valBytes) > 0 {
				row.PublicationMetadata = append([]byte(nil), valBytes...)
			} else {
				row.PublicationMetadata = nil
			}
		case messageColumnIDServerTimestampMS:
			if typ != rowcodec.TypeInt64 {
				return deferredRowStrings{}, fmt.Errorf("%w: column %d type %d is not %d", dberrors.ErrCorruptValue, colID, typ, rowcodec.TypeInt64)
			}
			row.ServerTimestampMS = decodeZigZagInt64(valU64)
		}
	}

	var deferred deferredRowStrings
	if len(row.PublicationMetadata) == 0 {
		if deferClientMsgNo && len(rawClientMsgNo) > 0 {
			deferred.clientMsgNo = rawClientMsgNo
			rawBytes -= len(rawClientMsgNo)
			rawClientMsgNo = nil
			rawCount--
		}
		if deferFromUID && len(rawFromUID) > 0 {
			deferred.fromUID = rawFromUID
			rawBytes -= len(rawFromUID)
			rawFromUID = nil
			rawCount--
		}
	}
	if rawCount > 0 {
		materializeRowStrings(row, rawMsgKey, rawClientMsgNo, rawStreamNo, rawChannelID, rawTopic, rawFromUID, rawCount, rawBytes)
	}
	if senders != nil && row.FromUID != "" {
		senders.add(row.FromUID)
	}
	if err := row.validate(); err != nil {
		return deferredRowStrings{}, fmt.Errorf("%w: invalid message header", dberrors.ErrCorruptValue)
	}
	return deferred, nil
}

func materializeRowStrings(
	row *messageRow,
	rawMsgKey, rawClientMsgNo, rawStreamNo, rawChannelID, rawTopic, rawFromUID []byte,
	rawCount, rawBytes int,
) {
	if rawCount == 1 {
		switch {
		case len(rawClientMsgNo) > 0:
			row.ClientMsgNo = string(rawClientMsgNo)
		case len(rawFromUID) > 0:
			row.FromUID = string(rawFromUID)
		case len(rawChannelID) > 0:
			row.ChannelID = string(rawChannelID)
		case len(rawMsgKey) > 0:
			row.MsgKey = string(rawMsgKey)
		case len(rawStreamNo) > 0:
			row.StreamNo = string(rawStreamNo)
		case len(rawTopic) > 0:
			row.Topic = string(rawTopic)
		}
		return
	}
	// Pack all non-matched strings for this row into a single immutable string allocation.
	var stackBuf [512]byte
	var buf []byte
	if rawBytes <= len(stackBuf) {
		buf = stackBuf[:0]
	} else {
		buf = make([]byte, 0, rawBytes)
	}
	appendPart := func(p []byte) (int, int) {
		if len(p) == 0 {
			return 0, 0
		}
		s := len(buf)
		buf = append(buf, p...)
		return s, len(buf)
	}
	mkS, mkE := appendPart(rawMsgKey)
	cmS, cmE := appendPart(rawClientMsgNo)
	snS, snE := appendPart(rawStreamNo)
	chS, chE := appendPart(rawChannelID)
	tpS, tpE := appendPart(rawTopic)
	frS, frE := appendPart(rawFromUID)
	packed := string(buf)
	if mkE > mkS {
		row.MsgKey = packed[mkS:mkE]
	}
	if cmE > cmS {
		row.ClientMsgNo = packed[cmS:cmE]
	}
	if snE > snS {
		row.StreamNo = packed[snS:snE]
	}
	if chE > chS {
		row.ChannelID = packed[chS:chE]
	}
	if tpE > tpS {
		row.Topic = packed[tpS:tpE]
	}
	if frE > frS {
		row.FromUID = packed[frS:frE]
	}
}

func fastReadUvarint(src []byte) (uint64, []byte, bool) {
	if len(src) == 0 {
		return 0, nil, false
	}
	if b := src[0]; b < 0x80 {
		return uint64(b), src[1:], true
	}
	v, n := binary.Uvarint(src)
	if n <= 0 {
		return 0, nil, false
	}
	return v, src[n:], true
}

func decodeZigZagInt64(value uint64) int64 {
	return int64(value>>1) ^ -int64(value&1)
}

func encodeMessagePayload(key []byte, row messageRow) ([]byte, error) {
	row = normalizeMessageRow(row)
	if err := row.validate(); err != nil {
		return nil, err
	}
	var w rowcodec.Writer
	if err := w.RawBytes(messageColumnIDPayload, row.Payload); err != nil {
		return nil, err
	}
	return rowcodec.Wrap(key, messageValueVersion, rowcodec.CodecColumns, rowcodec.FlagChecksum, w.Bytes()), nil
}

func encodedMessagePayloadLen(row messageRow) int {
	payloadLen := encodedMessagePayloadColumnLen(len(row.Payload))
	return rowcodec.EnvelopeLen(payloadLen)
}

func encodedMessagePayloadColumnLen(payloadLen int) int {
	return 1 + uvarintLen(uint64(messageColumnIDPayload)) + uvarintLen(uint64(payloadLen)) + payloadLen
}

func encodeMessagePayloadTo(dst []byte, key []byte, row messageRow) error {
	row = normalizeMessageRow(row)
	if err := row.validate(); err != nil {
		return err
	}
	if len(dst) != encodedMessagePayloadLen(row) {
		return dberrors.ErrInvalidArgument
	}
	payload := dst[rowcodec.EnvelopeLen(0):]
	payload[0] = byte(rowcodec.TypeBytes)
	pos := 1
	pos += binary.PutUvarint(payload[pos:], uint64(messageColumnIDPayload))
	pos += binary.PutUvarint(payload[pos:], uint64(len(row.Payload)))
	copy(payload[pos:], row.Payload)
	return rowcodec.WrapTo(dst, key, messageValueVersion, rowcodec.CodecColumns, rowcodec.FlagChecksum, payload)
}

func uvarintLen(value uint64) int {
	var buf [binary.MaxVarintLen64]byte
	return binary.PutUvarint(buf[:], value)
}

func encodedColumnBeginLen(last *uint16, columnID uint16) int {
	delta := columnID - *last
	*last = columnID
	if delta <= 15 {
		return 1
	}
	return 1 + uvarintLen(uint64(delta))
}

func encodedStringColumnLen(last *uint16, columnID uint16, value string) int {
	return encodedColumnBeginLen(last, columnID) + uvarintLen(uint64(len(value))) + len(value)
}

func encodedUint64ColumnLen(last *uint16, columnID uint16, value uint64) int {
	return encodedColumnBeginLen(last, columnID) + uvarintLen(value)
}

func encodedInt64ColumnLen(last *uint16, columnID uint16, value int64) int {
	return encodedColumnBeginLen(last, columnID) + uvarintLen(encodeZigZagInt64(value))
}

func encodedBytesColumnLen(last *uint16, columnID uint16, value []byte) int {
	return encodedColumnBeginLen(last, columnID) + uvarintLen(uint64(len(value))) + len(value)
}

func encodedUint8ColumnLen(last *uint16, columnID uint16, value uint8) int {
	return encodedColumnBeginLen(last, columnID) + 1
}

func putColumnBegin(dst []byte, pos int, last *uint16, columnID uint16, typ rowcodec.Type) int {
	delta := columnID - *last
	*last = columnID
	if delta <= 15 {
		dst[pos] = byte(delta<<4) | byte(typ)
		return pos + 1
	}
	dst[pos] = byte(typ)
	pos++
	return pos + binary.PutUvarint(dst[pos:], uint64(delta))
}

func putStringColumn(dst []byte, pos int, last *uint16, columnID uint16, value string) int {
	pos = putColumnBegin(dst, pos, last, columnID, rowcodec.TypeString)
	pos += binary.PutUvarint(dst[pos:], uint64(len(value)))
	copy(dst[pos:], value)
	return pos + len(value)
}

func putUint64Column(dst []byte, pos int, last *uint16, columnID uint16, value uint64) int {
	pos = putColumnBegin(dst, pos, last, columnID, rowcodec.TypeUint64)
	return pos + binary.PutUvarint(dst[pos:], value)
}

func putInt64Column(dst []byte, pos int, last *uint16, columnID uint16, value int64) int {
	pos = putColumnBegin(dst, pos, last, columnID, rowcodec.TypeInt64)
	return pos + binary.PutUvarint(dst[pos:], encodeZigZagInt64(value))
}

func putBytesColumn(dst []byte, pos int, last *uint16, columnID uint16, value []byte) int {
	pos = putColumnBegin(dst, pos, last, columnID, rowcodec.TypeBytes)
	pos += binary.PutUvarint(dst[pos:], uint64(len(value)))
	copy(dst[pos:], value)
	return pos + len(value)
}

func putUint8Column(dst []byte, pos int, last *uint16, columnID uint16, value uint8) int {
	pos = putColumnBegin(dst, pos, last, columnID, rowcodec.TypeUint8)
	dst[pos] = value
	return pos + 1
}

func encodeZigZagInt64(value int64) uint64 {
	return uint64(value<<1) ^ uint64(value>>63)
}

func decodeMessagePayload(key []byte, value []byte, row *messageRow) error {
	if row == nil {
		return dberrors.ErrInvalidArgument
	}
	env, err := rowcodec.UnwrapBorrowed(key, value)
	if err != nil {
		return err
	}
	if env.Version != messageValueVersion || env.Codec != rowcodec.CodecColumns {
		return fmt.Errorf("%w: invalid message payload envelope", dberrors.ErrCorruptValue)
	}
	s := rowcodec.BorrowedScanner(env.Payload)
	for s.Next() {
		if s.ColumnID() != messageColumnIDPayload {
			continue
		}
		payload, err := s.Bytes()
		if err != nil {
			return err
		}
		row.Payload = payload
	}
	return s.Err()
}
