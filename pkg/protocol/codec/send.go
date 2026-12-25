package codec

import (
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/pkg/errors"
)

// Size-classed combined SendPacket + payload slabs aligned to Go's 64-bit
// mallocgc size classes (sizeof(frame.SendPacket) == 168B, plus Go's 8B malloc
// header for pointer-bearing objects > 512B -> exact span slots 208, 288, 416,
// 448, 512, 576, 704, 896, 1024, 1280, 1408, 1792, 2304, 3072, 4096, 4864,
// 6144, 8192, 9472, 12288, 16384, 18432 bytes) so 256B, 1 KiB, 4 KiB, 8 KiB,
// and 16 KiB encrypted payloads avoid both rounding waste and secondary
// payload allocations.
type (
	detachedSend40 struct {
		pkt     frame.SendPacket
		payload [40]byte
	}
	detachedSend120 struct {
		pkt     frame.SendPacket
		payload [120]byte
	}
	detachedSend248 struct {
		pkt     frame.SendPacket
		payload [248]byte
	}
	detachedSend280 struct {
		pkt     frame.SendPacket
		payload [280]byte
	}
	detachedSend344 struct {
		pkt     frame.SendPacket
		payload [344]byte
	}
	detachedSend400 struct {
		pkt     frame.SendPacket
		payload [400]byte
	}
	detachedSend528 struct {
		pkt     frame.SendPacket
		payload [528]byte
	}
	detachedSend720 struct {
		pkt     frame.SendPacket
		payload [720]byte
	}
	detachedSend848 struct {
		pkt     frame.SendPacket
		payload [848]byte
	}
	detachedSend1104 struct {
		pkt     frame.SendPacket
		payload [1104]byte
	}
	detachedSend1232 struct {
		pkt     frame.SendPacket
		payload [1232]byte
	}
	detachedSend1616 struct {
		pkt     frame.SendPacket
		payload [1616]byte
	}
	detachedSend2128 struct {
		pkt     frame.SendPacket
		payload [2128]byte
	}
	detachedSend2896 struct {
		pkt     frame.SendPacket
		payload [2896]byte
	}
	detachedSend3920 struct {
		pkt     frame.SendPacket
		payload [3920]byte
	}
	detachedSend4688 struct {
		pkt     frame.SendPacket
		payload [4688]byte
	}
	detachedSend5968 struct {
		pkt     frame.SendPacket
		payload [5968]byte
	}
	detachedSend8016 struct {
		pkt     frame.SendPacket
		payload [8016]byte
	}
	detachedSend9296 struct {
		pkt     frame.SendPacket
		payload [9296]byte
	}
	detachedSend12112 struct {
		pkt     frame.SendPacket
		payload [12112]byte
	}
	detachedSend16208 struct {
		pkt     frame.SendPacket
		payload [16208]byte
	}
	detachedSend18256 struct {
		pkt     frame.SendPacket
		payload [18256]byte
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
// backing slice up to 18,256 bytes (covering 16 KiB encrypted payloads plus
// base64 and PKCS7 headroom) in a single size-class-aligned heap allocation so
// callers can decrypt or copy payload bytes directly into the returned buffer
// without a second allocation. When payloadCap == 0 or exceeds 18,256 bytes, it
// returns a standalone SendPacket and nil backing buffer.
func AllocSendPacketSlab(payloadCap int) (*frame.SendPacket, []byte) {
	switch {
	case payloadCap <= 0:
		return &frame.SendPacket{}, nil
	case payloadCap <= 40:
		h := &detachedSend40{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 120:
		h := &detachedSend120{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 248:
		h := &detachedSend248{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 280:
		h := &detachedSend280{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 344:
		h := &detachedSend344{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 400:
		h := &detachedSend400{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 528:
		h := &detachedSend528{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 720:
		h := &detachedSend720{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 848:
		h := &detachedSend848{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 1104:
		h := &detachedSend1104{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 1232:
		h := &detachedSend1232{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 1616:
		h := &detachedSend1616{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 2128:
		h := &detachedSend2128{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 2896:
		h := &detachedSend2896{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 3920:
		h := &detachedSend3920{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 4688:
		h := &detachedSend4688{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 5968:
		h := &detachedSend5968{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 8016:
		h := &detachedSend8016{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 9296:
		h := &detachedSend9296{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 12112:
		h := &detachedSend12112{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 16208:
		h := &detachedSend16208{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	case payloadCap <= 18256:
		h := &detachedSend18256{}
		return &h.pkt, h.payload[:payloadCap:payloadCap]
	default:
		return &frame.SendPacket{}, nil
	}
}

// allocSendPacketWithDetachedPayload allocates a SendPacket and copies payload
// into a single combined allocation for common sizes up to 18,256 bytes, capping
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
// from r into dst, interning repeated ChannelID and Topic values and packing any
// remaining dynamic strings into at most one string arena allocation.
func (r *RawSendFrame) PopulateSendPacket(dst *frame.SendPacket, payload []byte) {
	r.populateSendPacket(dst, payload, true)
}

// PopulateSendPacketWithoutMsgKey behaves identically to PopulateSendPacket
// except it omits copying MsgKeyRaw after the caller has already verified the
// wire MsgKey, shrinking the packed string arena allocation on encrypted SENDs.
func (r *RawSendFrame) PopulateSendPacketWithoutMsgKey(dst *frame.SendPacket, payload []byte) {
	r.populateSendPacket(dst, payload, false)
}

func (r *RawSendFrame) populateSendPacket(dst *frame.SendPacket, payload []byte, includeMsgKey bool) {
	dst.Framer = r.Framer
	dst.Setting = r.Setting
	dst.ClientSeq = r.ClientSeq
	dst.ChannelType = r.ChannelType
	dst.Expire = r.Expire
	dst.Payload = payload
	dst.ClientMsgNo = ""
	dst.StreamNo = ""
	dst.ChannelID = ""
	dst.MsgKey = ""
	dst.Topic = ""

	var chInterned, topicInterned bool
	if len(r.ChannelIDRaw) > 0 {
		dst.ChannelID, chInterned = sendPacketStringInterner.lookupOrAdmit(r.ChannelIDRaw)
	}
	if len(r.TopicRaw) > 0 {
		dst.Topic, topicInterned = sendPacketStringInterner.lookupOrAdmit(r.TopicRaw)
	}

	totalStr := len(r.ClientMsgNoRaw) + len(r.StreamNoRaw)
	if includeMsgKey {
		totalStr += len(r.MsgKeyRaw)
	}
	if !chInterned {
		totalStr += len(r.ChannelIDRaw)
	}
	if !topicInterned {
		totalStr += len(r.TopicRaw)
	}
	if totalStr == 0 {
		return
	}
	if totalStr == len(r.ClientMsgNoRaw) {
		dst.ClientMsgNo = string(r.ClientMsgNoRaw)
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
	nChannelID := 0
	if !chInterned {
		nChannelID = copy(buf[off:], r.ChannelIDRaw)
		off += nChannelID
	}
	nMsgKey := 0
	if includeMsgKey {
		nMsgKey = copy(buf[off:], r.MsgKeyRaw)
		off += nMsgKey
	}
	nTopic := 0
	if !topicInterned {
		nTopic = copy(buf[off:], r.TopicRaw)
	}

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
