package codec

import (
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/pkg/errors"
)

func decodeRecv(f frame.Frame, data []byte, version uint8) (frame.Frame, error) {
	return decodeRecvFramer(f.(frame.Framer), data, version)
}

func decodeRecvFramer(framer frame.Framer, data []byte, version uint8) (frame.Frame, error) {
	dec := Decoder{p: data}
	recvPacket := &frame.RecvPacket{}
	recvPacket.Framer = framer
	var err error
	setting, err := dec.Uint8()
	if err != nil {
		return nil, errors.Wrap(err, "解码消息设置失败！")
	}
	recvPacket.Setting = frame.Setting(setting)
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
	if recvPacket.ChannelType, err = dec.Uint8(); err != nil {
		return nil, errors.Wrap(err, "解码ChannelType失败！")
	}
	if version >= 3 {
		var expire uint32
		if expire, err = dec.Uint32(); err != nil {
			return nil, errors.Wrap(err, "解码Expire失败！")
		}
		recvPacket.Expire = expire
	}
	// 客户端唯一标示
	clientMsgNoRaw, err := dec.Binary()
	if err != nil {
		return nil, errors.Wrap(err, "解码ClientMsgNo失败！")
	}
	// 流消息
	var streamNoRaw []byte
	if version < 5 { // 5版本后不再支持recv里不再需要streamNo和streamId
		if version >= 2 && recvPacket.Setting.IsSet(frame.SettingStream) {
			var streamFlag uint8
			if streamFlag, err = dec.Uint8(); err != nil {
				return nil, errors.Wrap(err, "解码StreamFlag失败！")
			}
			recvPacket.StreamFlag = frame.StreamFlag(streamFlag)

			if streamNoRaw, err = dec.Binary(); err != nil {
				return nil, errors.Wrap(err, "解码StreamNo失败！")
			}
			if recvPacket.StreamId, err = dec.Uint64(); err != nil {
				return nil, errors.Wrap(err, "解码StreamId失败！")
			}
		}
	}
	// 消息全局唯一ID
	if recvPacket.MessageID, err = dec.Int64(); err != nil {
		return nil, errors.Wrap(err, "解码MessageId失败！")
	}
	// 消息序列号 （用户唯一，有序递增）
	if recvPacket.MessageSeq, err = decodeMessageSeq(&dec, version); err != nil {
		return nil, errors.Wrap(err, "解码MessageSeq失败！")
	}
	// 消息时间
	if recvPacket.Timestamp, err = dec.Int32(); err != nil {
		return nil, errors.Wrap(err, "解码Timestamp失败！")
	}

	var topicRaw []byte
	if recvPacket.Setting.IsSet(frame.SettingTopic) {
		// topic
		if topicRaw, err = dec.Binary(); err != nil {
			return nil, errors.Wrap(err, "解密topic消息失败！")
		}
	}

	if recvPacket.Payload, err = dec.BinaryAll(); err != nil {
		return nil, errors.Wrap(err, "解码payload失败！")
	}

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
	// setting
	_ = enc.WriteByte(recvPacket.Setting.Uint8())
	// MsgKey
	enc.WriteString(recvPacket.MsgKey)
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
	size := 0
	size += frame.SettingByteSize
	size += len(packet.MsgKey) + frame.StringFixLenByteSize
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
