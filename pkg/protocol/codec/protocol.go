package codec

import (
	"bytes"
	"fmt"
	"io"
	"sync"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/pkg/errors"
)

var (
	// 长度不够
	errDecodeLength = errors.New("decode length error")
)

// Protocol Protocol
type Protocol interface {
	// DecodeFrame 解码消息 返回frame 和 数据大小 和 error
	DecodeFrame(data []byte, version uint8) (frame.Frame, int, error)
	// EncodeFrame 编码消息
	EncodeFrame(packet frame.Frame, version uint8) ([]byte, error)

	// WriteFrame 编码报文，并写入writer
	WriteFrame(w Writer, packet frame.Frame, version uint8) error
}

// WKroto 悟空IM协议对象
type WKProto struct {
	sync.RWMutex
}

// New 创建wukong协议对象
func New() *WKProto {
	return &WKProto{}
}

// PacketDecodeFunc 包解码函数
type PacketDecodeFunc func(f frame.Frame, remainingBytes []byte, version uint8) (frame.Frame, error)

// PacketEncodeFunc 包编码函数
type PacketEncodeFunc func(f frame.Frame, version uint8) ([]byte, error)

var packetDecodeMap = map[frame.FrameType]PacketDecodeFunc{
	frame.CONNECT:    decodeConnect,
	frame.CONNACK:    decodeConnack,
	frame.SEND:       decodeSend,
	frame.SENDACK:    decodeSendack,
	frame.RECV:       decodeRecv,
	frame.RECVACK:    decodeRecvack,
	frame.DISCONNECT: decodeDisConnect,
	frame.SUB:        decodeSub,
	frame.SUBACK:     decodeSuback,
	frame.EVENT:      decodeEvent,
}

// var packetEncodeMap = map[PacketType]PacketEncodeFunc{
// 	CONNECT:    encodeConnect,
// 	CONNACK:    encodeConnack,
// 	SEND:       encodeSend,
// 	SENDACK:    encodeSendack,
// 	RECV:       encodeRecv,
// 	RECVACK:    encodeRecvack,
// 	DISCONNECT: encodeDisConnect,
// }

type framerDecodeFunc func(framer frame.Framer, remainingBytes []byte, version uint8) (frame.Frame, error)

var packetFramerDecodeTable = [16]framerDecodeFunc{
	frame.CONNECT:    decodeConnectFramer,
	frame.CONNACK:    decodeConnackFramer,
	frame.SEND:       decodeSendFramer,
	frame.SENDACK:    decodeSendackFramer,
	frame.RECV:       decodeRecvFramer,
	frame.RECVACK:    decodeRecvackFramer,
	frame.DISCONNECT: decodeDisConnectFramer,
	frame.SUB:        decodeSubFramer,
	frame.SUBACK:     decodeSubackFramer,
	frame.EVENT:      decodeEventFramer,
}

// DecodePacketWithConn 解码包
func (l *WKProto) DecodePacketWithConn(conn io.Reader, version uint8) (frame.Frame, error) {
	framer, err := l.decodeFramerWithConn(conn)
	if err != nil {
		return nil, err
	}
	// l.Debug("解码消息！", zap.String("framer", framer.String()))
	if framer.GetFrameType() == frame.PING {
		return &frame.PingPacket{}, nil
	}
	if framer.GetFrameType() == frame.PONG {
		return &frame.PongPacket{}, nil
	}

	if framer.RemainingLength > MaxRemaingLength {
		return nil, errors.New(fmt.Sprintf("消息超出最大限制[%d]！", MaxRemaingLength))
		// panic(errors.New(fmt.Sprintf("消息超出最大限制[%d]！", MaxRemaingLength)))
	}

	body := make([]byte, framer.RemainingLength)
	_, err = io.ReadFull(conn, body)
	if err != nil {
		return nil, err
	}
	var decodeFunc framerDecodeFunc
	if ft := framer.GetFrameType(); int(ft) < len(packetFramerDecodeTable) {
		decodeFunc = packetFramerDecodeTable[ft]
	}
	if decodeFunc == nil {
		return nil, errors.New(fmt.Sprintf("不支持对[%s]包的解码！", framer.GetFrameType()))
	}

	f, err := decodeFunc(framer, body, version)
	if err != nil {
		return nil, errors.Wrap(err, fmt.Sprintf("解码包[%s]失败！", framer.GetFrameType()))
	}
	return f, nil
}

// DecodePacket 解码包
func (l *WKProto) DecodeFrame(data []byte, version uint8) (frame.Frame, int, error) {
	return l.decodeFrame(data, version, false)
}

// DecodeFrameDetached decodes one WKProto frame while copying SEND/RECV/EVENT
// payload bytes away from data so callers own immutable payload slices without
// a separate detachment allocation pass.
func (l *WKProto) DecodeFrameDetached(data []byte, version uint8) (frame.Frame, int, error) {
	return l.decodeFrame(data, version, true)
}

var (
	// Immutable singletons returned for canonical zero-flag 1-byte PING/PONG frames.
	canonicalPingPacket = frame.PingPacket{Framer: frame.Framer{FrameType: frame.PING, FrameSize: 1}}
	canonicalPongPacket = frame.PongPacket{Framer: frame.Framer{FrameType: frame.PONG, FrameSize: 1}}
)

func (l *WKProto) decodeFrame(data []byte, version uint8, detachPayload bool) (frame.Frame, int, error) {
	if len(data) > 0 {
		switch data[0] {
		case byte(frame.PING) << 4:
			return &canonicalPingPacket, 1, nil
		case byte(frame.PONG) << 4:
			return &canonicalPongPacket, 1, nil
		}
	}
	framer, remainingLengthLength, err := l.decodeFramer(data)
	if err != nil {
		return nil, 0, nil
	}
	frameType := framer.GetFrameType()
	if frameType == frame.UNKNOWN {
		return nil, 0, nil
	}
	if frameType == frame.PING {
		return &frame.PingPacket{
			Framer: framer,
		}, 1, nil
	}
	if frameType == frame.PONG {
		return &frame.PongPacket{
			Framer: framer,
		}, 1, nil
	}

	if framer.RemainingLength > MaxRemaingLength {
		return nil, 0, fmt.Errorf("消息超出最大限制[%d]！", MaxRemaingLength)
	}
	msgLen := int(framer.RemainingLength) + 1 + remainingLengthLength
	if len(data) < msgLen {
		return nil, 0, nil
	}
	body := data[1+remainingLengthLength : msgLen]
	if detachPayload {
		switch frameType {
		case frame.RECV:
			f, err := decodeRecvFramerDetached(framer, body, version)
			if err != nil {
				return nil, 0, errors.Wrap(err, fmt.Sprintf("解码包[%s]失败！", frameType))
			}
			return f, msgLen, nil
		case frame.SEND:
			f, err := decodeSendFramerDetached(framer, body, version)
			if err != nil {
				return nil, 0, errors.Wrap(err, fmt.Sprintf("解码包[%s]失败！", frameType))
			}
			return f, msgLen, nil
		}
	}
	var decodeFunc framerDecodeFunc
	if int(frameType) < len(packetFramerDecodeTable) {
		decodeFunc = packetFramerDecodeTable[frameType]
	}
	if decodeFunc == nil {
		return nil, 0, errors.New(fmt.Sprintf("不支持对[%s]包的解码！", frameType))
	}

	f, err := decodeFunc(framer, body, version)
	if err != nil {
		return nil, 0, errors.Wrap(err, fmt.Sprintf("解码包[%s]失败！", frameType))
	}
	if detachPayload {
		if ev, ok := f.(*frame.EventPacket); ok && len(ev.Data) > 0 {
			ev.Data = append([]byte(nil), ev.Data...)
		}
	}
	return f, msgLen, nil
}

// DecodeSendackInto decodes a leading SENDACK frame directly into dst without
// heap-allocating a SendackPacket. When data starts with a non-SENDACK frame,
// it reports matched=false so the caller can dispatch to DecodeFrame.
func (l *WKProto) DecodeSendackInto(dst *frame.SendackPacket, data []byte, version uint8) (int, bool, error) {
	if len(data) == 0 || frame.FrameType(data[0]>>4) != frame.SENDACK {
		return 0, false, nil
	}
	framer, remainingLengthLength, err := l.decodeFramer(data)
	if err != nil {
		return 0, true, nil
	}
	if framer.GetFrameType() != frame.SENDACK {
		return 0, true, nil
	}
	if framer.RemainingLength > MaxRemaingLength {
		return 0, true, fmt.Errorf("消息超出最大限制[%d]！", MaxRemaingLength)
	}
	msgLen := int(framer.RemainingLength) + 1 + remainingLengthLength
	if len(data) < msgLen {
		return 0, true, nil
	}
	body := data[1+remainingLengthLength : msgLen]
	if err := decodeSendackFramerInto(dst, framer, body, version); err != nil {
		return 0, true, errors.Wrap(err, fmt.Sprintf("解码包[%s]失败！", frame.SENDACK))
	}
	return msgLen, true, nil
}

// DecodeRecvackPooled decodes a leading RECVACK frame into a pooled
// RecvackPacket paired with an idempotent GC-surviving releaser. Callers that
// never call ReleaseFrame leave the packet safely owned by GC. When data does
// not start with a RECVACK frame, matched=false is returned.
func (l *WKProto) DecodeRecvackPooled(data []byte, version uint8) (*frame.RecvackPacket, int, bool, SendPacketSlabReleaser, error) {
	if len(data) == 0 || frame.FrameType(data[0]>>4) != frame.RECVACK {
		return nil, 0, false, nil, nil
	}
	framer, remainingLengthLength, err := l.decodeFramer(data)
	if err != nil {
		return nil, 0, true, nil, nil
	}
	if framer.GetFrameType() != frame.RECVACK {
		return nil, 0, true, nil, nil
	}
	if framer.RemainingLength > MaxRemaingLength {
		return nil, 0, true, nil, fmt.Errorf("消息超出最大限制[%d]！", MaxRemaingLength)
	}
	msgLen := int(framer.RemainingLength) + 1 + remainingLengthLength
	if len(data) < msgLen {
		return nil, 0, true, nil, nil
	}
	body := data[1+remainingLengthLength : msgLen]
	pkt, rel, err := decodeRecvackFramerPooled(framer, body, version)
	if err != nil {
		return nil, 0, true, nil, errors.Wrap(err, fmt.Sprintf("解码包[%s]失败！", frame.RECVACK))
	}
	return pkt, msgLen, true, rel, nil
}

// DecodeSendRaw decodes a leading SEND frame into a stack-allocated RawSendFrame
// borrowing byte slices directly from data with zero heap allocations. Callers
// can validate MsgKey before allocating and materialize a fused SendPacket plus
// decrypted/detached payload in one combined slab. When data does not start with
// a SEND frame, matched=false is returned.
func (l *WKProto) DecodeSendRaw(data []byte, version uint8) (RawSendFrame, int, bool, error) {
	if len(data) == 0 || frame.FrameType(data[0]>>4) != frame.SEND {
		return RawSendFrame{}, 0, false, nil
	}
	framer, remainingLengthLength, err := l.decodeFramer(data)
	if err != nil {
		return RawSendFrame{}, 0, true, nil
	}
	if framer.GetFrameType() != frame.SEND {
		return RawSendFrame{}, 0, true, nil
	}
	if framer.RemainingLength > MaxRemaingLength {
		return RawSendFrame{}, 0, true, fmt.Errorf("消息超出最大限制[%d]！", MaxRemaingLength)
	}
	msgLen := int(framer.RemainingLength) + 1 + remainingLengthLength
	if len(data) < msgLen {
		return RawSendFrame{}, 0, true, nil
	}
	body := data[1+remainingLengthLength : msgLen]
	raw, err := parseRawSendFramer(framer, body, version)
	if err != nil {
		return RawSendFrame{}, 0, true, errors.Wrap(err, fmt.Sprintf("解码包[%s]失败！", frame.SEND))
	}
	return raw, msgLen, true, nil
}

// EncodeFrame encodes a WKProto frame into an exact-sized newly allocated byte slice.
func (l *WKProto) EncodeFrame(f frame.Frame, version uint8) ([]byte, error) {
	return l.EncodeFrameInto(nil, f, version)
}

func nextPooledEncodeCap(size int) int {
	if size <= 512 {
		return 512
	}
	if size > 4096 {
		return size
	}
	n := 512
	for n < size {
		n *= 2
	}
	return n
}

// EncodeFrameInto encodes a WKProto frame into dst when dst has sufficient
// capacity, or into a newly allocated byte slice otherwise (rounding capacity
// to power-of-2 buckets up to 4 KiB when a non-nil reusable dst grows).
func (l *WKProto) EncodeFrameInto(dst []byte, f frame.Frame, version uint8) ([]byte, error) {
	var enc Encoder
	size := encodedFrameSize(f, version)
	if cap(dst) >= size {
		enc.buf = dst[:0]
	} else if dst != nil {
		enc.buf = make([]byte, 0, nextPooledEncodeCap(size))
	} else {
		enc.buf = make([]byte, 0, size)
	}
	if err := l.encodeFrameWithEncoder(&enc, f, version); err != nil {
		return nil, err
	}
	return enc.buf, nil
}

// EncodeRecvWithMsgKeyInto encodes recvPacket into dst using msgKey as the
// wire MsgKey field instead of recvPacket.MsgKey, avoiding a string conversion
// when the caller holds the MsgKey bytes on the stack.
func (l *WKProto) EncodeRecvWithMsgKeyInto(dst []byte, recvPacket *frame.RecvPacket, msgKey []byte, version uint8) ([]byte, error) {
	if recvPacket == nil {
		return nil, errors.New("RecvPacket不能为空！")
	}
	bodySize := encodeRecvSizeWithMsgKeyLen(recvPacket, len(msgKey), version)
	size := 1 + encodedVariableSize(uint32(bodySize)) + bodySize
	var enc Encoder
	if cap(dst) >= size {
		enc.buf = dst[:0]
	} else if dst != nil {
		enc.buf = make([]byte, 0, nextPooledEncodeCap(size))
	} else {
		enc.buf = make([]byte, 0, size)
	}
	l.encodeFrame(recvPacket, &enc, uint32(bodySize))
	if err := encodeRecvWithMsgKey(recvPacket, msgKey, true, &enc, version); err != nil {
		return nil, err
	}
	enc.End()
	return enc.buf, nil
}

// encodeFrameWithWriter encodes a WKProto frame directly into w without
// allocating an intermediate bytes.Buffer or per-field byte slices.
func (l *WKProto) encodeFrameWithWriter(w Writer, f frame.Frame, version uint8) error {
	var enc Encoder
	enc.w = w
	if bb, ok := w.(*bytes.Buffer); ok {
		enc.bb = bb
	}
	return l.encodeFrameWithEncoder(&enc, f, version)
}

func (l *WKProto) encodeFrameWithEncoder(enc *Encoder, f frame.Frame, version uint8) error {
	frameType := f.GetFrameType()
	defer enc.End()

	if frameType == frame.PING || frameType == frame.PONG {
		_ = enc.WriteByte(byte(int(frameType) << 4))
		return nil
	}

	var err error
	switch frameType {
	case frame.CONNECT:
		packet := f.(*frame.ConnectPacket)
		l.encodeFrame(packet, enc, uint32(encodeConnectSize(packet, version)))
		err = encodeConnect(packet, enc, version)
	case frame.CONNACK:
		packet := f.(*frame.ConnackPacket)
		l.encodeFrame(packet, enc, uint32(encodeConnackSize(packet, version)))
		err = encodeConnack(packet, enc, version)
	case frame.SEND:
		packet := f.(*frame.SendPacket)
		if len(packet.Payload) > PayloadMaxSize {
			return errors.New(fmt.Sprintf("消息负载超出最大限制[%d]！", PayloadMaxSize))
		}
		l.encodeFrame(packet, enc, uint32(encodeSendSize(packet, version)))
		err = encodeSend(packet, enc, version)
	case frame.SENDACK:
		packet := f.(*frame.SendackPacket)
		l.encodeFrame(packet, enc, uint32(encodeSendackSize(packet, version)))
		err = encodeSendack(packet, enc, version)
	case frame.RECV:
		packet := f.(*frame.RecvPacket)
		l.encodeFrame(packet, enc, uint32(encodeRecvSize(packet, version)))
		err = encodeRecv(packet, enc, version)
	case frame.RECVACK:
		packet := f.(*frame.RecvackPacket)
		l.encodeFrame(packet, enc, uint32(encodeRecvackSize(packet, version)))
		err = encodeRecvack(packet, enc, version)
	case frame.DISCONNECT:
		packet := f.(*frame.DisconnectPacket)
		l.encodeFrame(packet, enc, uint32(encodeDisConnectSize(packet, version)))
		err = encodeDisConnect(packet, enc, version)
	case frame.SUB:
		packet := f.(*frame.SubPacket)
		l.encodeFrame(packet, enc, uint32(encodeSubSize(packet, version)))
		err = encodeSub(packet, enc, version)
	case frame.SUBACK:
		packet := f.(*frame.SubackPacket)
		l.encodeFrame(packet, enc, uint32(encodeSubackSize(packet, version)))
		err = encodeSuback(packet, enc, version)
	case frame.EVENT:
		packet := f.(*frame.EventPacket)
		l.encodeFrame(packet, enc, uint32(encodeEventSize(packet, version)))
		err = encodeEvent(packet, enc, version)
	default:
		return fmt.Errorf("不支持对[%s]包的编码！", frameType)
	}
	if err != nil {
		return err
	}
	return nil
}

func encodedFrameSize(f frame.Frame, version uint8) int {
	frameType := f.GetFrameType()
	if frameType == frame.PING || frameType == frame.PONG {
		return 1
	}
	bodySize, ok := encodedFrameBodySize(f, version)
	if !ok {
		return 0
	}
	return 1 + encodedVariableSize(uint32(bodySize)) + bodySize
}

func encodedFrameBodySize(f frame.Frame, version uint8) (int, bool) {
	switch f.GetFrameType() {
	case frame.CONNECT:
		return encodeConnectSize(f.(*frame.ConnectPacket), version), true
	case frame.CONNACK:
		return encodeConnackSize(f.(*frame.ConnackPacket), version), true
	case frame.SEND:
		packet := f.(*frame.SendPacket)
		if len(packet.Payload) > PayloadMaxSize {
			return 0, false
		}
		return encodeSendSize(packet, version), true
	case frame.SENDACK:
		return encodeSendackSize(f.(*frame.SendackPacket), version), true
	case frame.RECV:
		return encodeRecvSize(f.(*frame.RecvPacket), version), true
	case frame.RECVACK:
		return encodeRecvackSize(f.(*frame.RecvackPacket), version), true
	case frame.DISCONNECT:
		return encodeDisConnectSize(f.(*frame.DisconnectPacket), version), true
	case frame.SUB:
		return encodeSubSize(f.(*frame.SubPacket), version), true
	case frame.SUBACK:
		return encodeSubackSize(f.(*frame.SubackPacket), version), true
	case frame.EVENT:
		return encodeEventSize(f.(*frame.EventPacket), version), true
	default:
		return 0, false
	}
}

func encodedVariableSize(size uint32) int {
	n := 0
	for size > 0 {
		n++
		size /= 0x80
	}
	return n
}

func (l *WKProto) WriteFrame(w Writer, packet frame.Frame, version uint8) error {

	return l.encodeFrameWithWriter(w, packet, version)
}

func toFixHeaderUint8FromFramer(frameType frame.FrameType, dup, syncOnce, redDot, noPersist, hasServerVersion bool) uint8 {
	typeAndFlags := encodeBool(dup)<<3 | encodeBool(syncOnce)<<2 | encodeBool(redDot)<<1 | encodeBool(noPersist)
	if frameType == frame.CONNACK {
		typeAndFlags = encodeBool(hasServerVersion)
	}
	return byte(int(frameType<<4) | typeAndFlags)
}

// WriteSendPacket encodes a concrete SendPacket directly into w without
// interface boxing so callers can build temporary packets on the stack.
func (l *WKProto) WriteSendPacket(w Writer, packet *frame.SendPacket, version uint8) error {
	if len(packet.Payload) > PayloadMaxSize {
		return errors.New(fmt.Sprintf("消息负载超出最大限制[%d]！", PayloadMaxSize))
	}
	var enc Encoder
	enc.w = w
	if bb, ok := w.(*bytes.Buffer); ok {
		enc.bb = bb
	}
	defer enc.End()
	_ = enc.WriteByte(toFixHeaderUint8FromFramer(frame.SEND, packet.DUP, packet.SyncOnce, packet.RedDot, packet.NoPersist, packet.HasServerVersion))
	encodeVariable2(uint32(encodeSendSize(packet, version)), &enc)
	return encodeSend(packet, &enc, version)
}

// WriteRecvackPacket encodes a concrete RecvackPacket directly into w without
// interface boxing.
func (l *WKProto) WriteRecvackPacket(w Writer, packet *frame.RecvackPacket, version uint8) error {
	var enc Encoder
	enc.w = w
	if bb, ok := w.(*bytes.Buffer); ok {
		enc.bb = bb
	}
	defer enc.End()
	_ = enc.WriteByte(toFixHeaderUint8FromFramer(frame.RECVACK, packet.DUP, packet.SyncOnce, packet.RedDot, packet.NoPersist, packet.HasServerVersion))
	encodeVariable2(uint32(encodeRecvackSize(packet, version)), &enc)
	return encodeRecvack(packet, &enc, version)
}

func (l *WKProto) encodeFrame(f frame.Frame, enc *Encoder, remainingLength uint32) {

	_ = enc.WriteByte(ToFixHeaderUint8(f))

	encodeVariable2(remainingLength, enc)
}

// func (l *WKProto) encodeFramer(f Frame, remainingLength uint32) ([]byte, error) {

// 	if f.GetFrameType() == PING || f.GetFrameType() == PONG {
// 		return []byte{byte(int(f.GetFrameType() << 4))}, nil
// 	}

// 	header := []byte{ToFixHeaderUint8(f)}

// 	if f.GetFrameType() == SEND {
// 		return []byte{1}, nil
// 	}

// 	varHeader := encodeVariable(remainingLength)

//		return append(header, varHeader...), nil
//	}
func (l *WKProto) decodeFramer(data []byte) (frame.Framer, int, error) {
	if len(data) == 0 {
		return frame.Framer{}, 0, errDecodeLength
	}
	typeAndFlags := data[0]
	p := FramerFromUint8(typeAndFlags)
	var remainingLengthLength uint32 = 0 // 剩余长度的长度
	var err error
	if p.FrameType != frame.PING && p.FrameType != frame.PONG {
		p.RemainingLength, remainingLengthLength, err = decodeLength(data[1:])
		if err != nil {
			if errors.Is(err, errDecodeLength) {
				return frame.Framer{}, 0, nil
			}
			return frame.Framer{}, 0, err
		}
	}
	p.FrameSize = int64(len(data))
	return p, int(remainingLengthLength), nil
}

func (l *WKProto) decodeFramerWithConn(conn io.Reader) (frame.Framer, error) {
	b := make([]byte, 1)
	_, err := io.ReadFull(conn, b)
	if err != nil {
		return frame.Framer{}, err
	}
	typeAndFlags := b[0]
	p := FramerFromUint8(typeAndFlags)
	if p.FrameType != frame.PING && p.FrameType != frame.PONG {
		remainingLength, err := decodeLengthWithConn(conn)
		if err != nil {
			return frame.Framer{}, err
		}
		p.RemainingLength = uint32(remainingLength)
	}
	return p, nil
}

func encodeVariable(size uint32) []byte {
	ret := make([]byte, 0, 10)
	for size > 0 {
		digit := byte(size % 0x80)
		size /= 0x80
		if size > 0 {
			digit |= 0x80
		}
		ret = append(ret, digit)
	}
	return ret
}

func encodeVariable2(size uint32, enc *Encoder) {
	// ret := make([]byte, 0, 10)
	for size > 0 {
		digit := byte(size % 0x80)
		size /= 0x80
		if size > 0 {
			digit |= 0x80
		}
		_ = enc.WriteByte(digit)
	}
}
func decodeLength(data []byte) (uint32, uint32, error) {
	var rLength uint32
	var multiplier uint32
	offset := 0
	for multiplier < 27 { //fix: Infinite '(digit & 128) == 1' will cause the dead loop
		if offset >= len(data) {
			return 0, 0, errDecodeLength
		}
		digit := data[offset]
		rLength |= uint32(digit&127) << multiplier
		if (digit & 128) == 0 {
			break
		}
		multiplier += 7
		offset++
	}
	return rLength, uint32(offset + 1), nil
}
func decodeLengthWithConn(r io.Reader) (int, error) {
	var rLength uint32
	var multiplier uint32
	for multiplier < 27 { //fix: Infinite '(digit & 128) == 1' will cause the dead loop
		b := make([]byte, 1)
		if _, err := io.ReadFull(r, b); err != nil {
			return 0, err
		}
		digit := b[0]
		rLength |= uint32(digit&127) << multiplier
		if (digit & 128) == 0 {
			break
		}
		multiplier += 7
	}
	return int(rLength), nil
}

func encodeBool(b bool) (i int) {
	if b {
		i = 1
	}
	return
}
