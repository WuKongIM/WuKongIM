package codec

import (
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/pkg/errors"
)

type (
	detachedRecv32 struct {
		pkt     frame.RecvPacket
		payload [32]byte
	}
	detachedRecv128 struct {
		pkt     frame.RecvPacket
		payload [128]byte
	}
	detachedRecv256 struct {
		pkt     frame.RecvPacket
		payload [256]byte
	}
	detachedRecv512 struct {
		pkt     frame.RecvPacket
		payload [512]byte
	}
	detachedRecv1024 struct {
		pkt     frame.RecvPacket
		payload [1024]byte
	}
)

// allocRecvPacketWithDetachedPayload allocates a RecvPacket and copies payload
// into a single combined allocation for common sizes up to 1 KiB, capping
// slice capacity to len(payload) so caller appends cannot overwrite neighbors.
func allocRecvPacketWithDetachedPayload(payload []byte) *frame.RecvPacket {
	n := len(payload)
	switch {
	case n == 0:
		return &frame.RecvPacket{}
	case n <= 32:
		h := &detachedRecv32{}
		copy(h.payload[:n], payload)
		h.pkt.Payload = h.payload[:n:n]
		return &h.pkt
	case n <= 128:
		h := &detachedRecv128{}
		copy(h.payload[:n], payload)
		h.pkt.Payload = h.payload[:n:n]
		return &h.pkt
	case n <= 256:
		h := &detachedRecv256{}
		copy(h.payload[:n], payload)
		h.pkt.Payload = h.payload[:n:n]
		return &h.pkt
	case n <= 512:
		h := &detachedRecv512{}
		copy(h.payload[:n], payload)
		h.pkt.Payload = h.payload[:n:n]
		return &h.pkt
	case n <= 1024:
		h := &detachedRecv1024{}
		copy(h.payload[:n], payload)
		h.pkt.Payload = h.payload[:n:n]
		return &h.pkt
	default:
		p := make([]byte, n)
		copy(p, payload)
		return &frame.RecvPacket{Payload: p}
	}
}

func decodeRecv(f frame.Frame, data []byte, version uint8) (frame.Frame, error) {
	return decodeRecvFramer(f.(frame.Framer), data, version)
}

func decodeRecvFramer(framer frame.Framer, data []byte, version uint8) (frame.Frame, error) {
	return decodeRecvFramerWithDetach(framer, data, version, false)
}

func decodeRecvFramerDetached(framer frame.Framer, data []byte, version uint8) (frame.Frame, error) {
	return decodeRecvFramerWithDetach(framer, data, version, true)
}

func decodeRecvFramerWithDetach(framer frame.Framer, data []byte, version uint8, detachPayload bool) (frame.Frame, error) {
	dec := Decoder{p: data}
	settingRaw, err := dec.Uint8()
	if err != nil {
		return nil, errors.Wrap(err, "解码消息设置失败！")
	}
	setting := frame.Setting(settingRaw)
	// MsgKey
	msgKeyRaw, err := dec.Binary()
	if err != nil {
		return nil, errors.Wrap(err, "解码MsgKey失败！")
	}
	// 发送者
	fromUIDRaw, err := dec.Binary()
	if err != nil {
		return nil, errors.Wrap(err, "解码FromUID失败！")
	}
	// 频道ID
	channelIDRaw, err := dec.Binary()
	if err != nil {
		return nil, errors.Wrap(err, "解码ChannelId失败！")
	}
	// 频道类型
	channelType, err := dec.Uint8()
	if err != nil {
		return nil, errors.Wrap(err, "解码ChannelType失败！")
	}
	var expire uint32
	if version >= 3 {
		if expire, err = dec.Uint32(); err != nil {
			return nil, errors.Wrap(err, "解码Expire失败！")
		}
	}
	// 客户端唯一标示
	clientMsgNoRaw, err := dec.Binary()
	if err != nil {
		return nil, errors.Wrap(err, "解码ClientMsgNo失败！")
	}
	// 流消息
	var (
		streamNoRaw []byte
		streamFlag  frame.StreamFlag
		streamID    uint64
	)
	if version < 5 { // 5版本后不再支持recv里不再需要streamNo和streamId
		if version >= 2 && setting.IsSet(frame.SettingStream) {
			var sf uint8
			if sf, err = dec.Uint8(); err != nil {
				return nil, errors.Wrap(err, "解码StreamFlag失败！")
			}
			streamFlag = frame.StreamFlag(sf)

			if streamNoRaw, err = dec.Binary(); err != nil {
				return nil, errors.Wrap(err, "解码StreamNo失败！")
			}
			if streamID, err = dec.Uint64(); err != nil {
				return nil, errors.Wrap(err, "解码StreamId失败！")
			}
		}
	}
	// 消息全局唯一ID
	messageID, err := dec.Int64()
	if err != nil {
		return nil, errors.Wrap(err, "解码MessageId失败！")
	}
	// 消息序列号 （用户唯一，有序递增）
	messageSeq, err := decodeMessageSeq(&dec, version)
	if err != nil {
		return nil, errors.Wrap(err, "解码MessageSeq失败！")
	}
	// 消息时间
	timestamp, err := dec.Int32()
	if err != nil {
		return nil, errors.Wrap(err, "解码Timestamp失败！")
	}

	var topicRaw []byte
	if setting.IsSet(frame.SettingTopic) {
		// topic
		if topicRaw, err = dec.Binary(); err != nil {
			return nil, errors.Wrap(err, "解密topic消息失败！")
		}
	}

	payloadRaw, err := dec.BinaryAll()
	if err != nil {
		return nil, errors.Wrap(err, "解码payload失败！")
	}

	var recvPacket *frame.RecvPacket
	if detachPayload {
		recvPacket = allocRecvPacketWithDetachedPayload(payloadRaw)
	} else {
		recvPacket = &frame.RecvPacket{Payload: payloadRaw}
	}
	recvPacket.Framer = framer
	recvPacket.Setting = setting
	recvPacket.ChannelType = channelType
	recvPacket.Expire = expire
	recvPacket.StreamFlag = streamFlag
	recvPacket.StreamId = streamID
	recvPacket.MessageID = messageID
	recvPacket.MessageSeq = messageSeq
	recvPacket.Timestamp = timestamp

	totalStr := len(msgKeyRaw) + len(fromUIDRaw) + len(channelIDRaw) + len(clientMsgNoRaw) + len(streamNoRaw) + len(topicRaw)
	if totalStr > 0 {
		var stackBuf [256]byte
		var buf []byte
		if totalStr <= len(stackBuf) {
			buf = stackBuf[:totalStr]
		} else {
			buf = make([]byte, totalStr)
		}
		off := 0
		nMsgKey := copy(buf[off:], msgKeyRaw)
		off += nMsgKey
		nFromUID := copy(buf[off:], fromUIDRaw)
		off += nFromUID
		nChannelID := copy(buf[off:], channelIDRaw)
		off += nChannelID
		nClientMsgNo := copy(buf[off:], clientMsgNoRaw)
		off += nClientMsgNo
		nStreamNo := copy(buf[off:], streamNoRaw)
		off += nStreamNo
		nTopic := copy(buf[off:], topicRaw)

		arena := string(buf)
		pos := 0
		if nMsgKey > 0 {
			recvPacket.MsgKey = arena[pos : pos+nMsgKey]
			pos += nMsgKey
		}
		if nFromUID > 0 {
			recvPacket.FromUID = arena[pos : pos+nFromUID]
			pos += nFromUID
		}
		if nChannelID > 0 {
			recvPacket.ChannelID = arena[pos : pos+nChannelID]
			pos += nChannelID
		}
		if nClientMsgNo > 0 {
			recvPacket.ClientMsgNo = arena[pos : pos+nClientMsgNo]
			pos += nClientMsgNo
		}
		if nStreamNo > 0 {
			recvPacket.StreamNo = arena[pos : pos+nStreamNo]
			pos += nStreamNo
		}
		if nTopic > 0 {
			recvPacket.Topic = arena[pos : pos+nTopic]
		}
	}
	return recvPacket, nil
}

func encodeRecv(recvPacket *frame.RecvPacket, enc *Encoder, version uint8) error {
	return encodeRecvWithMsgKey(recvPacket, nil, false, enc, version)
}

func encodeRecvWithMsgKey(recvPacket *frame.RecvPacket, msgKey []byte, overrideMsgKey bool, enc *Encoder, version uint8) error {
	// setting
	_ = enc.WriteByte(recvPacket.Setting.Uint8())
	// MsgKey
	if overrideMsgKey {
		enc.WriteBinary(msgKey)
	} else {
		enc.WriteString(recvPacket.MsgKey)
	}
	// 发送者
	enc.WriteString(recvPacket.FromUID)
	// 频道ID
	enc.WriteString(recvPacket.ChannelID)
	// 频道类型
	enc.WriteUint8(recvPacket.ChannelType)
	if version >= 3 {
		enc.WriteUint32(recvPacket.Expire)
	}
	// 客户端唯一标示
	enc.WriteString(recvPacket.ClientMsgNo)
	// 流消息
	if version < 5 { // 5版本后不再支持recv里不再需要streamNo和streamId
		if version >= 2 && recvPacket.Setting.IsSet(frame.SettingStream) {
			enc.WriteUint8(uint8(recvPacket.StreamFlag))
			enc.WriteString(recvPacket.StreamNo)
			enc.WriteUint64(recvPacket.StreamId)
		}
	}

	// 消息唯一ID
	enc.WriteInt64(recvPacket.MessageID)
	// 消息有序ID
	if err := encodeMessageSeq(enc, version, recvPacket.MessageSeq); err != nil {
		return err
	}
	// 消息时间戳
	enc.WriteInt32(recvPacket.Timestamp)

	if recvPacket.Setting.IsSet(frame.SettingTopic) {
		enc.WriteString(recvPacket.Topic)
	}
	// 消息内容
	enc.WriteBytes(recvPacket.Payload)
	return nil
}

func encodeRecvSize(packet *frame.RecvPacket, version uint8) int {
	return encodeRecvSizeWithMsgKeyLen(packet, len(packet.MsgKey), version)
}

func encodeRecvSizeWithMsgKeyLen(packet *frame.RecvPacket, msgKeyLen int, version uint8) int {
	size := 0
	size += frame.SettingByteSize
	size += msgKeyLen + frame.StringFixLenByteSize
	size += len(packet.FromUID) + frame.StringFixLenByteSize
	size += len(packet.ChannelID) + frame.StringFixLenByteSize
	size += frame.ChannelTypeByteSize
	if version >= 3 {
		size += frame.ExpireByteSize
	}
	size += len(packet.ClientMsgNo) + frame.StringFixLenByteSize
	if version < 5 { // 5版本后不再支持recv里不再需要streamNo和streamId
		if version >= 2 && packet.Setting.IsSet(frame.SettingStream) {
			size += frame.StreamFlagByteSize
			size += len(packet.StreamNo) + frame.StringFixLenByteSize
			size += frame.StreamIdByteSize
		}
	}
	size += frame.MessageIDByteSize
	size += messageSeqSize(version)
	size += frame.TimestampByteSize
	if packet.Setting.IsSet(frame.SettingTopic) {
		size += len(packet.Topic) + frame.StringFixLenByteSize
	}
	size += len(packet.Payload)
	return size
}
