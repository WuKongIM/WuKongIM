package codec

import "github.com/WuKongIM/WuKongIM/pkg/protocol/frame"

const (
	MaxRemaingLength uint32 = 1024 * 1024
	PayloadMaxSize          = 1<<15 - 1
)

func ToFixHeaderUint8(f frame.Frame) uint8 {
	return toFixHeaderUint8FromFramer(f.GetFrameType(), f.GetDUP(), f.GetsyncOnce(), f.GetRedDot(), f.GetNoPersist(), f.GetHasServerVersion())
}

func toFixHeaderUint8FromFramer(frameType frame.FrameType, dup, syncOnce, redDot, noPersist, hasServerVersion bool) uint8 {
	typeAndFlags := encodeBool(dup)<<3 | encodeBool(syncOnce)<<2 | encodeBool(redDot)<<1 | encodeBool(noPersist)
	if frameType == frame.CONNACK {
		typeAndFlags = encodeBool(hasServerVersion)
	}
	return byte(int(frameType<<4) | typeAndFlags)
}

func FramerFromUint8(v uint8) frame.Framer {
	p := frame.Framer{}
	p.NoPersist = (v & 0x01) > 0
	p.RedDot = (v >> 1 & 0x01) > 0
	p.SyncOnce = (v >> 2 & 0x01) > 0
	p.DUP = (v >> 3 & 0x01) > 0
	p.FrameType = frame.FrameType(v >> 4)

	switch p.FrameType {
	case frame.CONNACK:
		p.HasServerVersion = (v & 0x01) > 0
	}

	return p
}
