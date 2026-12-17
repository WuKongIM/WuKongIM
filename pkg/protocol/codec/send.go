package codec

import (
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/pkg/errors"
)

// Size-classed combined SendPacket + payload slabs aligned to Go's 64-bit
// mallocgc size classes (sizeof(frame.SendPacket) == 160B -> total slab sizes
// 192, 288, 416, 512, 576, 704, 896, 1024, 1280, 1408, 1792, 2304, 3072, 4096,
// 6144, 8192, 9216 bytes) so small, medium, and 8 KiB payloads avoid both
// rounding waste and secondary payload allocations.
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
	detachedSend352 struct {
		pkt     frame.SendPacket
		payload [352]byte
	}
	detachedSend416 struct {
		pkt     frame.SendPacket
		payload [416]byte
	}
	detachedSend544 struct {
		pkt     frame.SendPacket
		payload [544]byte
	}
	detachedSend736 struct {
		pkt     frame.SendPacket
		payload [736]byte
	}
	detachedSend864 struct {
		pkt     frame.SendPacket
		payload [864]byte
	}
	detachedSend1120 struct {
		pkt     frame.SendPacket
		payload [1120]byte
	}
	detachedSend1248 struct {
		pkt     frame.SendPacket
		payload [1248]byte
	}
	detachedSend1632 struct {
		pkt     frame.SendPacket
		payload [1632]byte
	}
	detachedSend2144 struct {
		pkt     frame.SendPacket
		payload [2144]byte
	}
	detachedSend2912 struct {
		pkt     frame.SendPacket
		payload [2912]byte
	}
	detachedSend3936 struct {
		pkt     frame.SendPacket
		payload [3936]byte
	}
	detachedSend5984 struct {
		pkt     frame.SendPacket
		payload [5984]byte
	}
	detachedSend8032 struct {
		pkt     frame.SendPacket
		payload [8032]byte
	}
	detachedSend9056 struct {
		pkt     frame.SendPacket
		payload [9056]byte
	}
)

// RawSendFrame holds parsed SEND wire fields borrowing byte slices directly
// from the inbound frame buffer without heap allocations.
type RawSendFrame struct {
	Framer         frame.Framer
	Setting        frame.Setting
	ClientSeq      uint64
	ChannelType    uint8
	Expire         uint32
	ClientMsgNoRaw []byte
	StreamNoRaw    []byte
	ChannelIDRaw   []byte
	MsgKeyRaw      []byte
	TopicRaw       []byte
	PayloadRaw     []byte
}

// AllocSendPacketSlab allocates a SendPacket paired with a contiguous payload
// backing slice up to 9,056 bytes (covering 8 KiB encrypted payloads plus base64
// and PKCS7 headroom) in a single size-class-aligned heap allocation so callers
// can decrypt or copy payload bytes directly into the returned buffer without a
// second allocation. When payloadCap == 0 or exceeds 9,056 bytes, it returns a
// standalone SendPacket and nil backing buffer.
func AllocSendPacketSlab(payloadCap int) (*frame.SendPacket, []byte) {
	switch {
	case payloadCap <= 0:
		return &frame.SendPacket{}, nil
	case payloadCap <= 32:
		h := &detachedSend32{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 128:
		h := &detachedSend128{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 256:
		h := &detachedSend256{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 352:
		h := &detachedSend352{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 416:
		h := &detachedSend416{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 544:
		h := &detachedSend544{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 736:
		h := &detachedSend736{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 864:
		h := &detachedSend864{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 1120:
		h := &detachedSend1120{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 1248:
		h := &detachedSend1248{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 1632:
		h := &detachedSend1632{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 2144:
		h := &detachedSend2144{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 2912:
		h := &detachedSend2912{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 3936:
		h := &detachedSend3936{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 5984:
		h := &detachedSend5984{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 8032:
		h := &detachedSend8032{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 9056:
		h := &detachedSend9056{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	default:
		return &frame.SendPacket{}, nil
	}
}

// allocSendPacketWithDetachedPayload allocates a SendPacket and copies payload
// into a single combined allocation for common sizes up to 9,056 bytes, capping
// slice capacity to len(payload).
func allocSendPacketWithDetachedPayload(payload []byte) *frame.SendPacket {
	n := len(payload)
	if n == 0 {
		return &frame.SendPacket{}
	}
	pkt, dst := AllocSendPacketSlab(n)
	if dst != nil {
		copy(dst, payload)
		pkt.Payload = dst[:n:n]
		return pkt
	}
	p := make([]byte, n)
	copy(p, payload)
	pkt.Payload = p
	return pkt
}

// MaterializeDetached allocates a SendPacket with a detached copy of PayloadRaw
// and populates all header and string fields.
func (r *RawSendFrame) MaterializeDetached() *frame.SendPacket {
	pkt := allocSendPacketWithDetachedPayload(r.PayloadRaw)
	r.PopulateSendPacket(pkt, pkt.Payload)
	return pkt
}

// PopulateSendPacket copies all header fields, payload, and packed string fields
// from r into dst using at most one string arena allocation.
func (r *RawSendFrame) PopulateSendPacket(dst *frame.SendPacket, payload []byte) {
	dst.Framer = r.Framer
	dst.Setting = r.Setting
	dst.ClientSeq = r.ClientSeq
	dst.ChannelType = r.ChannelType
	dst.Expire = r.Expire
	dst.Payload = payload

	totalStr := len(r.ClientMsgNoRaw) + len(r.StreamNoRaw) + len(r.ChannelIDRaw) + len(r.MsgKeyRaw) + len(r.TopicRaw)
	if totalStr == 0 {
		return
	}
	var stackBuf [256]byte
	var buf []byte
	if totalStr <= len(stackBuf) {
		buf = stackBuf[:totalStr]
	} else {
		buf = make([]byte, totalStr)
	}
	off := 0
	nClientMsgNo := copy(buf[off:], r.ClientMsgNoRaw)
	off += nClientMsgNo
	nStreamNo := copy(buf[off:], r.StreamNoRaw)
	off += nStreamNo
	nChannelID := copy(buf[off:], r.ChannelIDRaw)
	off += nChannelID
	nMsgKey := copy(buf[off:], r.MsgKeyRaw)
	off += nMsgKey
	nTopic := copy(buf[off:], r.TopicRaw)

	arena := string(buf)
	pos := 0
	if nClientMsgNo > 0 {
		dst.ClientMsgNo = arena[pos : pos+nClientMsgNo]
		pos += nClientMsgNo
	}
	if nStreamNo > 0 {
		dst.StreamNo = arena[pos : pos+nStreamNo]
		pos += nStreamNo
	}
	if nChannelID > 0 {
		dst.ChannelID = arena[pos : pos+nChannelID]
		pos += nChannelID
	}
	if nMsgKey > 0 {
		dst.MsgKey = arena[pos : pos+nMsgKey]
		pos += nMsgKey
	}
	if nTopic > 0 {
		dst.Topic = arena[pos : pos+nTopic]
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

func parseRawSendFramer(framer frame.Framer, data []byte, version uint8) (RawSendFrame, error) {
	dec := Decoder{p: data}

	settingRaw, err := dec.Uint8()
	if err != nil {
		return RawSendFrame{}, errors.Wrap(err, "解码消息设置失败！")
	}
	setting := frame.Setting(settingRaw)

	// 消息序列号(客户端维护)
	clientSeq, err := dec.Uint32()
	if err != nil {
		return RawSendFrame{}, errors.Wrap(err, "解码ClientSeq失败！")
	}
	// 客户端唯一标示
	clientMsgNoRaw, err := dec.Binary()
	if err != nil {
		return RawSendFrame{}, errors.Wrap(err, "解码ClientMsgNo失败！")
	}

	// 是否开启了stream
	var streamNoRaw []byte
	if version < 5 { // 5版本后不再支持send里不再需要streamNo
		if version >= 2 && setting.IsSet(frame.SettingStream) {
			// 流式编号
			if streamNoRaw, err = dec.Binary(); err != nil {
				return RawSendFrame{}, errors.Wrap(err, "解码StreamNo失败！")
			}
		}
	}

	// 频道ID
	channelIDRaw, err := dec.Binary()
	if err != nil {
		return RawSendFrame{}, errors.Wrap(err, "解码ChannelId失败！")
	}
	// 频道类型
	channelType, err := dec.Uint8()
	if err != nil {
		return RawSendFrame{}, errors.Wrap(err, "解码ChannelType失败！")
	}
	// 消息过期时间
	var expire uint32
	if version >= 3 {
		if expire, err = dec.Uint32(); err != nil {
			return RawSendFrame{}, errors.Wrap(err, "解码Expire失败！")
		}
	}

	// msg key
	msgKeyRaw, err := dec.Binary()
	if err != nil {
		return RawSendFrame{}, errors.Wrap(err, "解码MsgKey失败！")
	}
	var topicRaw []byte
	if setting.IsSet(frame.SettingTopic) {
		// topic
		if topicRaw, err = dec.Binary(); err != nil {
			return RawSendFrame{}, errors.Wrap(err, "解密topic消息失败！")
		}
	}
	payloadRaw, err := dec.BinaryAll()
	if err != nil {
		return RawSendFrame{}, errors.Wrap(err, "解码payload失败！")
	}

	return RawSendFrame{
		Framer:         framer,
		Setting:        setting,
		ClientSeq:      uint64(clientSeq),
		ChannelType:    channelType,
		Expire:         expire,
		ClientMsgNoRaw: clientMsgNoRaw,
		StreamNoRaw:    streamNoRaw,
		ChannelIDRaw:   channelIDRaw,
		MsgKeyRaw:      msgKeyRaw,
		TopicRaw:       topicRaw,
		PayloadRaw:     payloadRaw,
	}, nil
}

func decodeSendFramerWithDetach(framer frame.Framer, data []byte, version uint8, detachPayload bool) (frame.Frame, error) {
	raw, err := parseRawSendFramer(framer, data, version)
	if err != nil {
		return nil, err
	}
	if detachPayload {
		return raw.MaterializeDetached(), nil
	}
	sendPacket := &frame.SendPacket{}
	raw.PopulateSendPacket(sendPacket, raw.PayloadRaw)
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
