package wkproto

import (
	"encoding/base64"
	"sync"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/protocol"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/wkprotoenc"
	codec "github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

const Name = "wkproto"

const (
	maxPooledEncodeBufferCap    = 64 << 10
	maxFreelistEncodeBufferCap  = 4096
	encodeBufferFreelistCap     = 256
	initialPooledEncodeBufBytes = 512
	maxFreelistSealedRecvCap    = 4096
	sealedRecvFreelistCap       = 32
)

type pooledEncodeBuffer struct {
	buf []byte
}

var encodeBufferPool = sync.Pool{
	New: func() any {
		return &pooledEncodeBuffer{}
	},
}

var encodeBufferFreelist struct {
	mu    sync.Mutex
	items [encodeBufferFreelistCap]*pooledEncodeBuffer
	count int
}

func acquireEncodeBuffer() *pooledEncodeBuffer {
	encodeBufferFreelist.mu.Lock()
	if encodeBufferFreelist.count > 0 {
		encodeBufferFreelist.count--
		b := encodeBufferFreelist.items[encodeBufferFreelist.count]
		encodeBufferFreelist.items[encodeBufferFreelist.count] = nil
		encodeBufferFreelist.mu.Unlock()
		return b
	}
	encodeBufferFreelist.mu.Unlock()
	return encodeBufferPool.Get().(*pooledEncodeBuffer)
}

// pooledSealedRecv holds a temporary encrypted RecvPacket header, 32-byte ASCII
// hex MsgKey, and base64 ciphertext buffer for the duration of one synchronous
// Encode/EncodeOwned call.
type pooledSealedRecv struct {
	packet  frame.RecvPacket
	payload []byte
	msgKey  [32]byte
}

var sealedRecvPool = sync.Pool{
	New: func() any {
		return &pooledSealedRecv{}
	},
}

var sealedRecvFreelist struct {
	mu    sync.Mutex
	items [sealedRecvFreelistCap]*pooledSealedRecv
	count int
}

func acquireSealedRecv() *pooledSealedRecv {
	sealedRecvFreelist.mu.Lock()
	if sealedRecvFreelist.count > 0 {
		sealedRecvFreelist.count--
		s := sealedRecvFreelist.items[sealedRecvFreelist.count]
		sealedRecvFreelist.items[sealedRecvFreelist.count] = nil
		sealedRecvFreelist.mu.Unlock()
		return s
	}
	sealedRecvFreelist.mu.Unlock()
	return sealedRecvPool.Get().(*pooledSealedRecv)
}

func (s *pooledSealedRecv) release() {
	if s == nil {
		return
	}
	clear(s.payload)
	s.packet = frame.RecvPacket{}
	s.msgKey = [32]byte{}
	if cap(s.payload) > maxPooledEncodeBufferCap {
		s.payload = nil
		return
	}
	s.payload = s.payload[:0]
	if cap(s.payload) <= maxFreelistSealedRecvCap {
		sealedRecvFreelist.mu.Lock()
		if sealedRecvFreelist.count < sealedRecvFreelistCap {
			sealedRecvFreelist.items[sealedRecvFreelist.count] = s
			sealedRecvFreelist.count++
			sealedRecvFreelist.mu.Unlock()
			return
		}
		sealedRecvFreelist.mu.Unlock()
	}
	sealedRecvPool.Put(s)
}

func (b *pooledEncodeBuffer) ReleasePayload() {
	if b == nil {
		return
	}
	if cap(b.buf) > maxPooledEncodeBufferCap {
		return
	}
	b.buf = b.buf[:0]
	if cap(b.buf) <= maxFreelistEncodeBufferCap {
		encodeBufferFreelist.mu.Lock()
		if encodeBufferFreelist.count < encodeBufferFreelistCap {
			encodeBufferFreelist.items[encodeBufferFreelist.count] = b
			encodeBufferFreelist.count++
			encodeBufferFreelist.mu.Unlock()
			return
		}
		encodeBufferFreelist.mu.Unlock()
	}
	encodeBufferPool.Put(b)
}

type Adapter struct {
	codec *codec.WKProto
}

var _ protocol.DecodedFrameOwner = (*Adapter)(nil)
var _ protocol.ConnectAuthenticationPolicy = (*Adapter)(nil)

func New() *Adapter {
	return &Adapter{
		codec: codec.New(),
	}
}

func (a *Adapter) Name() string {
	if a == nil {
		return ""
	}
	return Name
}

// OwnsDecodedFrames reports that WKProto Decode detaches payload bytes used by async dispatch.
func (a *Adapter) OwnsDecodedFrames() bool {
	return a != nil
}

// ConnectAuthenticationRequired reports that WKProto starts with CONNECT.
func (a *Adapter) ConnectAuthenticationRequired(session.Session) (bool, bool) {
	return a != nil, a != nil
}

func (a *Adapter) Decode(sess session.Session, in []byte) ([]frame.Frame, int, error) {
	return a.DecodeInto(sess, in, nil)
}

// DecodeIntoWithReleasers decodes complete frames from in into dst and records
// optional pooled-slab releasers aligned with frames in relDst. Only gateway
// core paths that track fail-safe release call this method; Decode and
// DecodeInto keep returning unpooled heap-owned frames.
func (a *Adapter) DecodeIntoWithReleasers(sess session.Session, in []byte, dst []frame.Frame, relDst []gatewaytypes.FrameReleaser) ([]frame.Frame, []gatewaytypes.FrameReleaser, int, error) {
	if a == nil || len(in) == 0 {
		return nil, nil, 0, nil
	}

	frames := dst[:0]
	if cap(frames) == 0 {
		frames = make([]frame.Frame, 0, 1)
	}
	releasers := relDst[:0]
	if cap(releasers) == 0 {
		releasers = make([]gatewaytypes.FrameReleaser, 0, cap(frames))
	}
	releaseAll := func() {
		for _, r := range releasers {
			if r != nil {
				r.ReleaseFrame()
			}
		}
		clear(releasers)
		clear(frames)
	}
	consumed := 0
	version := uint8(frame.LatestVersion)
	if sessVersion, ok := sessionVersion(sess, false); ok {
		version = sessVersion
	}
	encryptedSession := wkprotoenc.SessionEncryptionEnabled(sess)
	for consumed < len(in) {
		var (
			f   frame.Frame
			rel gatewaytypes.FrameReleaser
			n   int
			err error
		)
		if raw, rawLen, matched, rawErr := a.codec.DecodeSendRaw(in[consumed:], version); matched {
			if rawErr != nil {
				releaseAll()
				return nil, nil, 0, rawErr
			}
			if rawLen == 0 {
				break
			}
			if !encryptedSession || raw.Setting.IsSet(frame.SettingNoEncrypt) {
				f, rel = raw.MaterializePooled()
			} else {
				send, sendRel, decErr := decodeEncryptedRawSendForSessionPooled(sess, &raw)
				if decErr != nil {
					releaseAll()
					return nil, nil, 0, decErr
				}
				f = send
				rel = sendRel
			}
			n = rawLen
		} else if ack, ackLen, ackMatched, ackRel, ackErr := a.codec.DecodeRecvackPooled(in[consumed:], version); ackMatched {
			if ackErr != nil {
				releaseAll()
				return nil, nil, 0, ackErr
			}
			if ackLen == 0 {
				break
			}
			f = ack
			rel = ackRel
			n = ackLen
		} else if !encryptedSession {
			f, n, err = a.codec.DecodeFrameDetached(in[consumed:], version)
			if err != nil {
				releaseAll()
				return nil, nil, 0, err
			}
			if f == nil || n == 0 {
				break
			}
		} else {
			f, n, err = a.codec.DecodeFrame(in[consumed:], version)
			if err != nil {
				releaseAll()
				return nil, nil, 0, err
			}
			if f == nil || n == 0 {
				break
			}
			if send, ok := f.(*frame.SendPacket); ok {
				decrypted := false
				if !send.Setting.IsSet(frame.SettingNoEncrypt) {
					if err := decryptSendPacketForSession(sess, send); err != nil {
						releaseAll()
						return nil, nil, 0, err
					}
					decrypted = true
				}
				if !decrypted {
					detachSendPayload(send)
				}
			}
		}
		frames = append(frames, f)
		releasers = append(releasers, rel)
		consumed += n
	}

	return frames, releasers, consumed, nil
}

// DecodeInto decodes complete frames from in into dst, avoiding a per-call
// slice allocation when the caller supplies a reusable or stack-backed buffer.
func (a *Adapter) DecodeInto(sess session.Session, in []byte, dst []frame.Frame) ([]frame.Frame, int, error) {
	if a == nil || len(in) == 0 {
		return nil, 0, nil
	}

	frames := dst[:0]
	if cap(frames) == 0 {
		frames = make([]frame.Frame, 0, 1)
	}
	consumed := 0
	version := uint8(frame.LatestVersion)
	if sessVersion, ok := sessionVersion(sess, false); ok {
		version = sessVersion
	}
	encryptedSession := wkprotoenc.SessionEncryptionEnabled(sess)
	for consumed < len(in) {
		var (
			f   frame.Frame
			n   int
			err error
		)
		if !encryptedSession {
			f, n, err = a.codec.DecodeFrameDetached(in[consumed:], version)
			if err != nil {
				return nil, 0, err
			}
			if f == nil || n == 0 {
				break
			}
		} else if raw, rawLen, matched, rawErr := a.codec.DecodeSendRaw(in[consumed:], version); matched {
			if rawErr != nil {
				return nil, 0, rawErr
			}
			if rawLen == 0 {
				break
			}
			send, decErr := decodeEncryptedRawSendForSession(sess, &raw)
			if decErr != nil {
				return nil, 0, decErr
			}
			f = send
			n = rawLen
		} else {
			f, n, err = a.codec.DecodeFrame(in[consumed:], version)
			if err != nil {
				return nil, 0, err
			}
			if f == nil || n == 0 {
				break
			}
			if send, ok := f.(*frame.SendPacket); ok {
				decrypted := false
				if !send.Setting.IsSet(frame.SettingNoEncrypt) {
					if err := decryptSendPacketForSession(sess, send); err != nil {
						return nil, 0, err
					}
					decrypted = true
				}
				if !decrypted {
					detachSendPayload(send)
				}
			}
		}
		frames = append(frames, f)
		consumed += n
	}

	return frames, consumed, nil
}

func detachSendPayload(send *frame.SendPacket) {
	if send == nil || len(send.Payload) == 0 {
		return
	}
	send.Payload = append([]byte(nil), send.Payload...)
}

func (a *Adapter) Encode(sess session.Session, f frame.Frame, _ session.OutboundMeta) ([]byte, error) {
	if a == nil {
		return nil, nil
	}
	var sealedEntry *pooledSealedRecv
	if recv, ok := f.(*frame.RecvPacket); ok && !recv.Setting.IsSet(frame.SettingNoEncrypt) && wkprotoenc.SessionEncryptionEnabled(sess) {
		if sessionCrypto, hasCrypto := wkprotoenc.SessionCryptoFromSession(sess); hasCrypto {
			sealedEntry = acquireSealedRecv()
			encrypted, msgKeyHex, err := wkprotoenc.SealRecvPacketWithCryptoHexInto(&sealedEntry.packet, recv, sessionCrypto, sealedEntry.payload[:0])
			if err != nil {
				sealedEntry.release()
				return nil, err
			}
			sealedEntry.payload = encrypted
			sealedEntry.msgKey = msgKeyHex
			f = &sealedEntry.packet
		} else {
			sealed, err := sealRecvPacketForSession(sess, recv)
			if err != nil {
				return nil, err
			}
			f = sealed
		}
	}
	version, ok := sessionVersion(sess, true)
	if !ok {
		version = uint8(frame.LegacyMessageSeqVersion)
	}
	var (
		encoded []byte
		err     error
	)
	if sealedEntry != nil {
		encoded, err = a.codec.EncodeRecvWithMsgKeyInto(nil, &sealedEntry.packet, sealedEntry.msgKey[:], version)
		sealedEntry.release()
	} else {
		encoded, err = a.codec.EncodeFrame(f, version)
	}
	return encoded, err
}

// EncodeOwned encodes f into a pooled buffer whose ownership transfers to an
// OwnedWriter transport until ReleasePayload is invoked after write completion.
func (a *Adapter) EncodeOwned(sess session.Session, f frame.Frame, _ session.OutboundMeta) ([]byte, transport.OwnedPayloadReleaser, error) {
	if a == nil {
		return nil, nil, nil
	}
	var sealedEntry *pooledSealedRecv
	if recv, ok := f.(*frame.RecvPacket); ok && !recv.Setting.IsSet(frame.SettingNoEncrypt) && wkprotoenc.SessionEncryptionEnabled(sess) {
		if sessionCrypto, hasCrypto := wkprotoenc.SessionCryptoFromSession(sess); hasCrypto {
			sealedEntry = acquireSealedRecv()
			encrypted, msgKeyHex, err := wkprotoenc.SealRecvPacketWithCryptoHexInto(&sealedEntry.packet, recv, sessionCrypto, sealedEntry.payload[:0])
			if err != nil {
				sealedEntry.release()
				return nil, nil, err
			}
			sealedEntry.payload = encrypted
			sealedEntry.msgKey = msgKeyHex
			f = &sealedEntry.packet
		} else {
			sealedPkt, err := sealRecvPacketForSession(sess, recv)
			if err != nil {
				return nil, nil, err
			}
			f = sealedPkt
		}
	}
	version, ok := sessionVersion(sess, true)
	if !ok {
		version = uint8(frame.LegacyMessageSeqVersion)
	}
	entry := acquireEncodeBuffer()
	if cap(entry.buf) == 0 {
		entry.buf = make([]byte, 0, initialPooledEncodeBufBytes)
	}
	var (
		encoded []byte
		err     error
	)
	if sealedEntry != nil {
		encoded, err = a.codec.EncodeRecvWithMsgKeyInto(entry.buf, &sealedEntry.packet, sealedEntry.msgKey[:], version)
		sealedEntry.release()
	} else {
		encoded, err = a.codec.EncodeFrameInto(entry.buf, f, version)
	}
	if err != nil {
		entry.ReleasePayload()
		return nil, nil, err
	}
	entry.buf = encoded
	return encoded, entry, nil
}

func sealRecvPacketForSession(sess session.Session, recv *frame.RecvPacket) (*frame.RecvPacket, error) {
	if sessionCrypto, ok := wkprotoenc.SessionCryptoFromSession(sess); ok {
		return wkprotoenc.SealRecvPacketWithCrypto(recv, sessionCrypto)
	}
	keys, ok := wkprotoenc.SessionKeysFromSession(sess)
	if !ok {
		return nil, wkprotoenc.ErrMissingSessionKey
	}
	return wkprotoenc.SealRecvPacket(recv, keys)
}

func decodeEncryptedRawSendForSessionPooled(sess session.Session, raw *codec.RawSendFrame) (*frame.SendPacket, gatewaytypes.FrameReleaser, error) {
	if raw.Setting.IsSet(frame.SettingNoEncrypt) {
		pkt, rel := raw.MaterializePooled()
		return pkt, rel, nil
	}
	sessionCrypto, ok := wkprotoenc.SessionCryptoFromSession(sess)
	if !ok {
		keys, hasKeys := wkprotoenc.SessionKeysFromSession(sess)
		if !hasKeys {
			return nil, nil, wkprotoenc.ErrMissingSessionKey
		}
		var err error
		sessionCrypto, err = wkprotoenc.NewSessionCrypto(keys)
		if err != nil {
			return nil, nil, err
		}
	}
	if err := wkprotoenc.ValidateRawSendWithCrypto(
		raw.ClientSeq,
		raw.ClientMsgNoRaw,
		raw.ChannelIDRaw,
		raw.ChannelType,
		raw.PayloadRaw,
		raw.MsgKeyRaw,
		sessionCrypto,
	); err != nil {
		return nil, nil, err
	}
	pkt, slabBuf, rel := codec.AcquirePooledSendPacketSlab(base64.StdEncoding.DecodedLen(len(raw.PayloadRaw)))
	plain, err := wkprotoenc.DecryptPayloadWithCryptoInto(slabBuf, raw.PayloadRaw, sessionCrypto)
	if err != nil {
		if rel != nil {
			rel.ReleaseFrame()
		}
		return nil, nil, err
	}
	// ValidateRawSendWithCrypto already verified raw.MsgKeyRaw; omit copying
	// MsgKey on the internal pooled gateway path where no downstream consumer reads it.
	raw.PopulateSendPacketWithoutMsgKey(pkt, plain)
	return pkt, rel, nil
}

func decodeEncryptedRawSendForSession(sess session.Session, raw *codec.RawSendFrame) (*frame.SendPacket, error) {
	if raw.Setting.IsSet(frame.SettingNoEncrypt) {
		return raw.MaterializeDetached(), nil
	}
	sessionCrypto, ok := wkprotoenc.SessionCryptoFromSession(sess)
	if !ok {
		keys, hasKeys := wkprotoenc.SessionKeysFromSession(sess)
		if !hasKeys {
			return nil, wkprotoenc.ErrMissingSessionKey
		}
		var err error
		sessionCrypto, err = wkprotoenc.NewSessionCrypto(keys)
		if err != nil {
			return nil, err
		}
	}
	if err := wkprotoenc.ValidateRawSendWithCrypto(
		raw.ClientSeq,
		raw.ClientMsgNoRaw,
		raw.ChannelIDRaw,
		raw.ChannelType,
		raw.PayloadRaw,
		raw.MsgKeyRaw,
		sessionCrypto,
	); err != nil {
		return nil, err
	}
	pkt, slabBuf := codec.AllocSendPacketSlab(base64.StdEncoding.DecodedLen(len(raw.PayloadRaw)))
	plain, err := wkprotoenc.DecryptPayloadWithCryptoInto(slabBuf, raw.PayloadRaw, sessionCrypto)
	if err != nil {
		return nil, err
	}
	raw.PopulateSendPacket(pkt, plain)
	return pkt, nil
}

func decryptSendPacketForSession(sess session.Session, send *frame.SendPacket) error {
	if sessionCrypto, ok := wkprotoenc.SessionCryptoFromSession(sess); ok {
		if err := wkprotoenc.ValidateSendPacketWithCrypto(send, sessionCrypto); err != nil {
			return err
		}
		plain, err := wkprotoenc.DecryptPayloadWithCrypto(send.Payload, sessionCrypto)
		if err != nil {
			return err
		}
		send.Payload = plain
		return nil
	}
	keys, ok := wkprotoenc.SessionKeysFromSession(sess)
	if !ok {
		return wkprotoenc.ErrMissingSessionKey
	}
	if err := wkprotoenc.ValidateSendPacket(send, keys); err != nil {
		return err
	}
	plain, err := wkprotoenc.DecryptPayload(send.Payload, keys)
	if err != nil {
		return err
	}
	send.Payload = plain
	return nil
}

func (a *Adapter) OnOpen(session.Session) error {
	return nil
}

func (a *Adapter) OnClose(session.Session) error {
	return nil
}

func sessionVersion(sess session.Session, outbound bool) (uint8, bool) {
	if sess == nil {
		if outbound {
			return 0, false
		}
		return frame.LatestVersion, true
	}
	value := sess.Value(gatewaytypes.SessionValueProtocolVersion)
	version, ok := value.(uint8)
	if !ok || version == 0 {
		if outbound {
			return 0, false
		}
		return frame.LatestVersion, true
	}
	return version, true
}
