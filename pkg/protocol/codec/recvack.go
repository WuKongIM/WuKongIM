package codec

import (
	"sync"
	"sync/atomic"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/pkg/errors"
)

type pooledRecvack struct {
	pkt   frame.RecvackPacket
	inUse atomic.Bool
}

var pooledRecvackPool = sendSlabBucket[pooledRecvack]{max: 256}

func (h *pooledRecvack) ReleaseFrame() {
	if h.inUse.CompareAndSwap(true, false) {
		h.pkt = frame.RecvackPacket{}
		pooledRecvackPool.release(h)
	}
}

func decodeRecvackFramerPooled(framer frame.Framer, data []byte, version uint8) (*frame.RecvackPacket, SendPacketSlabReleaser, error) {
	dec := Decoder{p: data}
	messageID, err := dec.Int64()
	if err != nil {
		return nil, nil, errors.Wrap(err, "解码MessageId失败！")
	}
	messageSeq, err := decodeMessageSeq(&dec, version)
	if err != nil {
		return nil, nil, errors.Wrap(err, "解码MessageSeq失败！")
	}
	h := pooledRecvackPool.acquire()
	h.pkt = frame.RecvackPacket{
		Framer:     framer,
		MessageID:  messageID,
		MessageSeq: messageSeq,
	}
	h.inUse.Store(true)
	return &h.pkt, h, nil
}

// 51 * 40B + 8B = 2048B exact size class (zero internal fragmentation).
const recvackSlabSize = 51

// recvackSlab packs pointer-free RecvackPacket values so inbound RECVACK
// bursts amortize heap allocations across 64 distinct, immutable packet
// addresses without pinning any referenced payloads.
type recvackSlab struct {
	items [recvackSlabSize]frame.RecvackPacket
	next  int
}

var recvackSlabPool sync.Pool

func allocRecvackPacket(framer frame.Framer, messageID int64, messageSeq uint64) *frame.RecvackPacket {
	var slab *recvackSlab
	if v := recvackSlabPool.Get(); v != nil {
		slab = v.(*recvackSlab)
	}
	if slab == nil || slab.next >= len(slab.items) {
		slab = &recvackSlab{}
	}
	pkt := &slab.items[slab.next]
	slab.next++
	pkt.Framer = framer
	pkt.MessageID = messageID
	pkt.MessageSeq = messageSeq
	if slab.next < len(slab.items) {
		recvackSlabPool.Put(slab)
	}
	return pkt
}

func decodeRecvack(f frame.Frame, data []byte, version uint8) (frame.Frame, error) {
	return decodeRecvackFramer(f.(frame.Framer), data, version)
}

func decodeRecvackFramer(framer frame.Framer, data []byte, version uint8) (frame.Frame, error) {
	dec := Decoder{p: data}
	// 消息唯一ID
	messageID, err := dec.Int64()
	if err != nil {
		return nil, errors.Wrap(err, "解码MessageId失败！")
	}
	// 消息唯序列号
	messageSeq, err := decodeMessageSeq(&dec, version)
	if err != nil {
		return nil, errors.Wrap(err, "解码MessageSeq失败！")
	}
	return allocRecvackPacket(framer, messageID, messageSeq), nil
}

func encodeRecvack(recvackPacket *frame.RecvackPacket, enc *Encoder, version uint8) error {
	enc.WriteInt64(recvackPacket.MessageID)
	return encodeMessageSeq(enc, version, recvackPacket.MessageSeq)
}

func encodeRecvackSize(_ *frame.RecvackPacket, version uint8) int {
	return frame.MessageIDByteSize + messageSeqSize(version)
}
