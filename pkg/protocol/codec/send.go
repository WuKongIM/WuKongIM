package codec

import (
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/pkg/errors"
)

type (
	detachedSend32 struct {
		pkt     frame.SendPacket
		payload [32]byte
	}
	detachedSend128 struct {
		pkt     frame.SendPacket
		payload [128]byte
	}
	detachedSend256 struct {
		pkt     frame.SendPacket
		payload [256]byte
	}
	detachedSend512 struct {
		pkt     frame.SendPacket
		payload [512]byte
	}
	detachedSend1024 struct {
		pkt     frame.SendPacket
		payload [1024]byte
	}
)

// allocSendPacketWithDetachedPayload allocates a SendPacket and copies payload
// into a single combined allocation for common sizes up to 1 KiB, capping
// slice capacity to len(payload).
func allocSendPacketWithDetachedPayload(payload []byte) *frame.SendPacket {
	n := len(payload)
	switch {
	case n == 0:
		return &frame.SendPacket{}
	case n <= 32:
		h := &detachedSend32{}
		copy(h.payload[:n], payload)
		h.pkt.Payload = h.payload[:n:n]
		return &h.pkt
	case n <= 128:
		h := &detachedSend128{}
		copy(h.payload[:n], payload)
		h.pkt.Payload = h.payload[:n:n]
		return &h.pkt
	case n <= 256:
		h := &detachedSend256{}
		copy(h.payload[:n], payload)
		h.pkt.Payload = h.payload[:n:n]
		return &h.pkt
	case n <= 512:
		h := &detachedSend512{}
		copy(h.payload[:n], payload)
		h.pkt.Payload = h.payload[:n:n]
		return &h.pkt
	case n <= 1024:
		h := &detachedSend1024{}
		copy(h.payload[:n], payload)
		h.pkt.Payload = h.payload[:n:n]
		return &h.pkt
	default:
		p := make([]byte, n)
		copy(p, payload)
		return &frame.SendPacket{Payload: p}
	}
}

func decodeSend(f frame.Frame, data []byte, version uint8) (frame.Frame, error) {
	return decodeSendFramer(f.(frame.Framer), data, version)
}

func decodeSendFramer(framer frame.Framer, data []byte, version uint8) (frame.Frame, error) {
	return decodeSendFramerWithDetach(framer, data, version, false)
}

func decodeSendFramerDetached(framer frame.Framer, data []byte, version uint8) (frame.Frame, error) {
	return decodeSendFramerWithDetach(framer, data, version, true)
}

func decodeSendFramerWithDetach(framer frame.Framer, data []byte, version uint8, detachPayload bool) (frame.Frame, error) {
	dec := Decoder{p: data}

	settingRaw, err := dec.Uint8()
	if err != nil {
		return nil, errors.Wrap(err, "解码消息设置失败！")
	}
	setting := frame.Setting(settingRaw)

	// 消息序列号(客户端维护)
	clientSeq, err := dec.Uint32()
	if err != nil {
		return nil, errors.Wrap(err, "解码ClientSeq失败！")
	}
	// 客户端唯一标示
	clientMsgNoRaw, err := dec.Binary()
	if err != nil {
		return nil, errors.Wrap(err, "解码ClientMsgNo失败！")
	}

	// 是否开启了stream
	var streamNoRaw []byte
	if version < 5 { // 5版本后不再支持send里不再需要streamNo
		if version >= 2 && setting.IsSet(frame.SettingStream) {
			// 流式编号
			if streamNoRaw, err = dec.Binary(); err != nil {
				return nil, errors.Wrap(err, "解码StreamNo失败！")
			}
		}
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
	// 消息过期时间
	var expire uint32
	if version >= 3 {
		if expire, err = dec.Uint32(); err != nil {
			return nil, errors.Wrap(err, "解码Expire失败！")
		}
	}

	// msg key
	msgKeyRaw, err := dec.Binary()
	if err != nil {
		return nil, errors.Wrap(err, "解码MsgKey失败！")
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

	var sendPacket *frame.SendPacket
	if detachPayload {
		sendPacket = allocSendPacketWithDetachedPayload(payloadRaw)
	} else {
		sendPacket = &frame.SendPacket{Payload: payloadRaw}
	}
	sendPacket.Framer = framer
	sendPacket.Setting = setting
	sendPacket.ClientSeq = uint64(clientSeq)
	sendPacket.ChannelType = channelType
	sendPacket.Expire = expire

	totalStr := len(clientMsgNoRaw) + len(streamNoRaw) + len(channelIDRaw) + len(msgKeyRaw) + len(topicRaw)
	if totalStr > 0 {
		var stackBuf [256]byte
		var buf []byte
		if totalStr <= len(stackBuf) {
			buf = stackBuf[:totalStr]
		} else {
			buf = make([]byte, totalStr)
		}
		off := 0
		nClientMsgNo := copy(buf[off:], clientMsgNoRaw)
		off += nClientMsgNo
		nStreamNo := copy(buf[off:], streamNoRaw)
		off += nStreamNo
		nChannelID := copy(buf[off:], channelIDRaw)
		off += nChannelID
		nMsgKey := copy(buf[off:], msgKeyRaw)
		off += nMsgKey
		nTopic := copy(buf[off:], topicRaw)

		arena := string(buf)
		pos := 0
		if nClientMsgNo > 0 {
			sendPacket.ClientMsgNo = arena[pos : pos+nClientMsgNo]
			pos += nClientMsgNo
		}
		if nStreamNo > 0 {
			sendPacket.StreamNo = arena[pos : pos+nStreamNo]
			pos += nStreamNo
		}
		if nChannelID > 0 {
			sendPacket.ChannelID = arena[pos : pos+nChannelID]
			pos += nChannelID
		}
		if nMsgKey > 0 {
			sendPacket.MsgKey = arena[pos : pos+nMsgKey]
			pos += nMsgKey
		}
		if nTopic > 0 {
			sendPacket.Topic = arena[pos : pos+nTopic]
		}
	}
	return sendPacket, nil
}

func encodeSend(sendPacket *frame.SendPacket, enc *Encoder, version uint8) error {
	_ = enc.WriteByte(sendPacket.Setting.Uint8())
	// 消息序列号(客户端维护)
	enc.WriteUint32(uint32(sendPacket.ClientSeq))
	// 客户端唯一标示
	enc.WriteString(sendPacket.ClientMsgNo)
	// 是否开启了stream
	if version < 5 { // 5版本后不再支持send里不再需要streamNo
		if version >= 2 && sendPacket.Setting.IsSet(frame.SettingStream) {
			// 流式编号
			enc.WriteString(sendPacket.StreamNo)
		}
	}

	// 频道ID
	enc.WriteString(sendPacket.ChannelID)
	// 频道类型
	enc.WriteUint8(sendPacket.ChannelType)
	// 消息过期时间
	if version >= 3 {
		enc.WriteUint32(sendPacket.Expire)
	}
	// msgKey
	enc.WriteString(sendPacket.MsgKey)

	if sendPacket.Setting.IsSet(frame.SettingTopic) {
		enc.WriteString(sendPacket.Topic)
	}
	// 消息内容
	enc.WriteBytes(sendPacket.Payload)

	return nil
}

func encodeSendSize(sendPacket *frame.SendPacket, version uint8) int {
	size := 0
	size += frame.SettingByteSize
	size += frame.ClientSeqByteSize
	size += len(sendPacket.ClientMsgNo) + frame.StringFixLenByteSize
	if version < 5 && version >= 2 && sendPacket.Setting.IsSet(frame.SettingStream) {
		size += len(sendPacket.StreamNo) + frame.StringFixLenByteSize
	}
	size += len(sendPacket.ChannelID) + frame.StringFixLenByteSize
	size += frame.ChannelTypeByteSize
	if version >= 3 {
		size += frame.ExpireByteSize
	}
	size += len(sendPacket.MsgKey) + frame.StringFixLenByteSize
	if sendPacket.Setting.IsSet(frame.SettingTopic) {
		size += len(sendPacket.Topic) + frame.StringFixLenByteSize
	}
	size += len(sendPacket.Payload)
	return size
}
